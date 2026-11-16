package reconcile

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Version is the semantic version of the rawgo-reconcile module.
const Version = "0.2.0"

// ErrEffectUncertain indicates that a step action failed after dispatch (for example,
// due to a network timeout, connection reset, or ambiguous transport error) leaving
// the external side effect's outcome unknown until verified out-of-band.
var ErrEffectUncertain = errors.New("reconcile: external step side effect outcome is uncertain")

// SagaStatusQuarantinedUncertain marks a durable saga execution whose in-flight
// non-idempotent step crashed or returned an uncertain transport error. While
// quarantined, the coordinator refuses both blind forward replay and premature
// reverse compensation until SweepUncertainSagas resolves the step via OracleInspector.
const SagaStatusQuarantinedUncertain SagaStatus = "quarantined_uncertain"

// DurableStepStatus represents the persisted lifecycle state of a step inside DurableSagaCoordinator.
type DurableStepStatus string

const (
	StepStatusPending            DurableStepStatus = "pending"
	StepStatusInFlight           DurableStepStatus = "in_flight"
	StepStatusCommitted          DurableStepStatus = "committed"
	StepStatusAbortedAbsent      DurableStepStatus = "aborted_absent"
	StepStatusUncertain          DurableStepStatus = "uncertain"
	StepStatusFailed             DurableStepStatus = "failed"
	StepStatusCompensating       DurableStepStatus = "compensating"
	StepStatusCompensated        DurableStepStatus = "compensated"
	StepStatusCompensationFailed DurableStepStatus = "compensation_failed"
	StepStatusSkipped            DurableStepStatus = "skipped"
)

var (
	crc32cTable             = crc32.MakeTable(crc32.Castagnoli)
	durableWALMagic         = [4]byte{'R', 'S', 'W', 0x01}
	inProcessDurableWALMap  sync.Map // map[string]struct{}
	merkleTreeIDAlloc       atomic.Uint64
)

const (
	maxDurableWALFrameBytes = 64 << 20 // 64 MiB defensive upper bound per frame
	DefaultMerkleFanout     = 256
	merkleGroupSpan         = 16
)

// ============================================================================
// 1. Durable CRC32C WAL-Backed Saga Coordinator & Uncertainty Oracle Sweeper
// ============================================================================

// DurableSagaConfig configures a DurableSagaCoordinator.
type DurableSagaConfig struct {
	// StoragePath specifies the file path for the CRC32C framed WAL.
	// When empty, the coordinator operates in purely in-memory mode.
	StoragePath string
	// CompactionThreshold is the number of WAL frame writes before automatic
	// atomic .tmp snapshot compaction triggers (defaults to 256 when <= 0).
	CompactionThreshold int
	// StrictTornTail causes OpenDurableSagaCoordinator to return ErrCorruptLedger
	// on an uncommitted trailing partial frame at EOF instead of truncating it.
	StrictTornTail bool
	// Clock supplies timestamps for deterministic testing (defaults to RealClock{}).
	Clock Clock
}

// DurableStepContext provides saga inputs, shared mutable state, prior step outputs,
// monotonic fencing token, and step idempotency key to Action, Compensate, and OracleInspector.
type DurableStepContext struct {
	SagaID         string                    `json:"saga_id"`
	SagaName       string                    `json:"saga_name"`
	StepIndex      int                       `json:"step_index"`
	StepName       string                    `json:"step_name"`
	Phase          string                    `json:"phase"` // "forward", "compensate", "inspect_external"
	Attempt        int                       `json:"attempt"`
	FencingToken   uint64                    `json:"fencing_token"`
	IdempotencyKey string                    `json:"idempotency_key"`
	Input          map[string]any            `json:"input"`
	State          map[string]any            `json:"state"`
	StepOutputs    map[string]map[string]any `json:"step_outputs"`

	mu          sync.RWMutex
	externalRef string
	auditNote   string
}

// Get retrieves a value from shared saga State, falling back to initial Input.
func (sc *DurableStepContext) Get(key string) (any, bool) {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if sc.State != nil {
		if v, ok := sc.State[key]; ok {
			return v, true
		}
	}
	if sc.Input != nil {
		if v, ok := sc.Input[key]; ok {
			return v, true
		}
	}
	return nil, false
}

// Set writes a key-value pair into shared saga State.
func (sc *DurableStepContext) Set(key string, val any) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.State == nil {
		sc.State = make(map[string]any)
	}
	sc.State[key] = val
}

// SetExternalRef attaches an external resource/transaction reference observed during Action or InspectExternal.
func (sc *DurableStepContext) SetExternalRef(ref string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.externalRef = strings.TrimSpace(ref)
}

// ExternalRef returns any external reference recorded on the step context.
func (sc *DurableStepContext) ExternalRef() string {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return sc.externalRef
}

// SetAuditNote attaches a diagnostic audit note to the step transition or oracle inspection.
func (sc *DurableStepContext) SetAuditNote(note string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.auditNote = sanitizeDiagnostic(note, 512)
}

// AuditNote returns any diagnostic audit note recorded on the step context.
func (sc *DurableStepContext) AuditNote() string {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return sc.auditNote
}

// DurableStepFunc executes a forward Action or reverse Compensate operation for a DurableSagaStep.
type DurableStepFunc func(ctx context.Context, sc *DurableStepContext) (map[string]any, error)

// OracleInspector inspects external system state out-of-band to resolve whether an uncertain
// in-flight step actually applied (ResolutionConfirmedApplied), definitely did not occur
// (ResolutionConfirmedAbsent), or remains ambiguous (ResolutionStillUncertain).
type OracleInspector func(ctx context.Context, sc *DurableStepContext) (EffectResolution, error)

// DurableSagaStep defines one step within a DurableSagaDef.
type DurableSagaStep struct {
	Name                     string
	Description              string
	IdempotencyKey           string
	IdempotencyKeyFunc       func(sc *DurableStepContext) string
	// Idempotent declares that Action is naturally idempotent on blind replay.
	// Defaults to false (non-idempotent), which enforces the pre-dispatch StepStatusInFlight
	// WAL barrier and quarantines interrupted runs into SagaStatusQuarantinedUncertain.
	Idempotent               bool
	MaxRetries               int
	RetryBackoff             time.Duration
	CompensationMaxRetries   int
	CompensationRetryBackoff time.Duration
	Action                   DurableStepFunc
	Compensate               DurableStepFunc
	InspectExternal          OracleInspector
}

// PivotStep returns a pointer to index for configuring DurableSagaDef.PivotStepIndex.
func PivotStep(index int) *int {
	v := index
	return &v
}

// DurableSagaDef defines an ordered multi-step durable saga state machine.
type DurableSagaDef struct {
	Name        string
	Description string
	Steps       []DurableSagaStep
	// PivotStepIndex optionally identifies the 0-based pivot step (point of no return).
	// Once the step at PivotStepIndex commits, prior steps are never compensated and
	// subsequent steps are forward-retried rather than rolled back. Nil means all steps
	// remain compensatable.
	PivotStepIndex *int
}

// Validate checks structural invariants of the DurableSagaDef.
func (d DurableSagaDef) Validate() error {
	name := strings.TrimSpace(d.Name)
	if name == "" {
		return fmt.Errorf("%w: durable saga Name must not be empty", ErrSagaInvalidDefinition)
	}
	if len(d.Steps) == 0 {
		return fmt.Errorf("%w: durable saga %q must declare at least one step", ErrSagaInvalidDefinition, name)
	}
	if d.PivotStepIndex != nil {
		if *d.PivotStepIndex < 0 || *d.PivotStepIndex >= len(d.Steps) {
			return fmt.Errorf("%w: PivotStepIndex %d out of range [0, %d)",
				ErrSagaInvalidDefinition, *d.PivotStepIndex, len(d.Steps))
		}
	}
	seen := make(map[string]struct{}, len(d.Steps))
	for i, st := range d.Steps {
		sName := strings.TrimSpace(st.Name)
		if sName == "" {
			return fmt.Errorf("%w: step %d in saga %q has empty Name", ErrSagaInvalidDefinition, i, name)
		}
		if _, dup := seen[sName]; dup {
			return fmt.Errorf("%w: step %q in saga %q", ErrSagaDuplicateStep, sName, name)
		}
		seen[sName] = struct{}{}
		if st.Action == nil {
			return fmt.Errorf("%w: step %q in saga %q must specify an Action", ErrSagaInvalidDefinition, sName, name)
		}
	}
	return nil
}

// DurableSagaAuditEntry records an immutable structured audit event in a saga run's lifecycle.
type DurableSagaAuditEntry struct {
	Seq            uint64            `json:"seq"`
	Timestamp      time.Time         `json:"timestamp"`
	Event          string            `json:"event"`
	StepIndex      int               `json:"step_index"`
	StepName       string            `json:"step_name,omitempty"`
	StepStatus     DurableStepStatus `json:"step_status,omitempty"`
	FencingToken   uint64            `json:"fencing_token,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Resolution     EffectResolution  `json:"resolution,omitempty"`
	ExternalRef    string            `json:"external_ref,omitempty"`
	Detail         string            `json:"detail,omitempty"`
}

// DurableStepRecord captures the persisted state of one step inside a DurableSagaRun.
type DurableStepRecord struct {
	Index                    int               `json:"index"`
	Name                     string            `json:"name"`
	Description              string            `json:"description,omitempty"`
	Idempotent               bool              `json:"idempotent,omitempty"`
	Pivot                    bool              `json:"pivot,omitempty"`
	Status                   DurableStepStatus `json:"status"`
	IdempotencyKey           string            `json:"idempotency_key"`
	CompensateIdempotencyKey string            `json:"compensate_idempotency_key,omitempty"`
	FencingToken             uint64            `json:"fencing_token,omitempty"`
	ForwardAttempts          int               `json:"forward_attempts"`
	CompensateAttempts       int               `json:"compensate_attempts,omitempty"`
	ExternalRef              string            `json:"external_ref,omitempty"`
	Output                   map[string]any    `json:"output,omitempty"`
	CompensateOutput         map[string]any    `json:"compensate_output,omitempty"`
	Error                    string            `json:"error,omitempty"`
	CompensateError          string            `json:"compensate_error,omitempty"`
	StartedAt                time.Time         `json:"started_at,omitempty"`
	UpdatedAt                time.Time         `json:"updated_at,omitempty"`
	CompletedAt              time.Time         `json:"completed_at,omitempty"`
	CompensatedAt            time.Time         `json:"compensated_at,omitempty"`
}

// DurableSagaRun represents the full persisted state machine and audit log of a saga execution.
type DurableSagaRun struct {
	SagaID               string                  `json:"saga_id"`
	SagaName             string                  `json:"saga_name"`
	Status               SagaStatus              `json:"status"`
	PivotIndex           int                     `json:"pivot_index"` // -1 when no pivot configured
	PivotPassed          bool                    `json:"pivot_passed"`
	CurrentStep          int                     `json:"current_step"`
	QuarantinedStepIndex int                     `json:"quarantined_step_index"` // -1 when not quarantined
	FailedStep           string                  `json:"failed_step,omitempty"`
	CompensationOrder    []string                `json:"compensation_order,omitempty"`
	Input                map[string]any          `json:"input,omitempty"`
	State                map[string]any          `json:"state,omitempty"`
	Steps                []DurableStepRecord     `json:"steps"`
	AuditTrail           []DurableSagaAuditEntry `json:"audit_trail,omitempty"`
	Error                string                  `json:"error,omitempty"`
	Version              uint64                  `json:"version"`
	CreatedAt            time.Time               `json:"created_at"`
	UpdatedAt            time.Time               `json:"updated_at"`
	CompletedAt          time.Time               `json:"completed_at,omitempty"`
}

// Clone returns a deep copy of the DurableSagaRun.
func (r DurableSagaRun) Clone() DurableSagaRun {
	cp := r
	cp.Input = cloneSagaMap(r.Input)
	cp.State = cloneSagaMap(r.State)
	if len(r.CompensationOrder) > 0 {
		cp.CompensationOrder = append([]string(nil), r.CompensationOrder...)
	}
	if len(r.Steps) > 0 {
		cp.Steps = make([]DurableStepRecord, len(r.Steps))
		for i, st := range r.Steps {
			stCopy := st
			stCopy.Output = cloneSagaMap(st.Output)
			stCopy.CompensateOutput = cloneSagaMap(st.CompensateOutput)
			cp.Steps[i] = stCopy
		}
	}
	if len(r.AuditTrail) > 0 {
		cp.AuditTrail = append([]DurableSagaAuditEntry(nil), r.AuditTrail...)
	}
	return cp
}

// UncertaintySweepReport summarizes a SweepUncertainSagas pass across quarantined sagas.
type UncertaintySweepReport struct {
	Inspected        int              `json:"inspected"`
	ConfirmedApplied int              `json:"confirmed_applied"`
	ConfirmedAbsent  int              `json:"confirmed_absent"`
	StillUncertain   int              `json:"still_uncertain"`
	CompletedSagas   []string         `json:"completed_sagas,omitempty"`
	CompensatedSagas []string         `json:"compensated_sagas,omitempty"`
	QuarantinedSagas []string         `json:"quarantined_sagas,omitempty"`
	Runs             []DurableSagaRun `json:"runs,omitempty"`
}

type durableWALPayload struct {
	Seq            uint64           `json:"seq"`
	Op             string           `json:"op"` // "upsert_run" or "snapshot"
	FencingCounter uint64           `json:"fencing_counter"`
	Run            *DurableSagaRun  `json:"run,omitempty"`
	Runs           []DurableSagaRun `json:"runs,omitempty"`
}

// DurableSagaCoordinator coordinates multi-step sagas backed by an optional exclusive-flocked,
// CRC32C-framed write-ahead log with atomic .tmp snapshot compaction, pre-dispatch in-flight
// fencing barriers, crash quarantine, and out-of-band OracleInspector sweeping.
type DurableSagaCoordinator struct {
	mu                  sync.Mutex
	cfg                 DurableSagaConfig
	clock               Clock
	durable             bool
	walPath             string
	lockPath            string
	lockFile            *os.File
	walFile             *os.File
	seq                 uint64
	fencingCounter      uint64
	opsSinceCompact     int
	compactionThreshold int
	closed              bool

	defs map[string]DurableSagaDef
	runs map[string]DurableSagaRun
	// Test-only hook invoked right after the pre-dispatch StepStatusInFlight WAL fsync
	// and before invoking step.Action; nil in normal production use.
	afterInFlightBarrierHook func(run DurableSagaRun, stepIndex int)
}

// OpenDurableSagaCoordinator opens or creates a DurableSagaCoordinator.
// When cfg.StoragePath == "", it operates purely in memory with zero filesystem usage.
// When cfg.StoragePath != "", it acquires an exclusive advisory file lock, replays and
// CRC32C-verifies existing WAL frames, and automatically transitions any interrupted
// non-idempotent StepStatusInFlight runs into SagaStatusQuarantinedUncertain.
func OpenDurableSagaCoordinator(cfg DurableSagaConfig) (*DurableSagaCoordinator, error) {
	clk := cfg.Clock
	if clk == nil {
		clk = RealClock{}
	}
	compThresh := cfg.CompactionThreshold
	if compThresh <= 0 {
		compThresh = 256
	}

	coord := &DurableSagaCoordinator{
		cfg:                 cfg,
		clock:               clk,
		compactionThreshold: compThresh,
		defs:                make(map[string]DurableSagaDef),
		runs:                make(map[string]DurableSagaRun),
	}

	rawPath := strings.TrimSpace(cfg.StoragePath)
	if rawPath == "" {
		return coord, nil
	}

	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return nil, err
	}

	if _, loaded := inProcessDurableWALMap.LoadOrStore(absPath, struct{}{}); loaded {
		return nil, fmt.Errorf("%w: durable saga WAL %s is already open in this process", ErrLedgerLocked, absPath)
	}

	lockPath := absPath + ".lock"
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		inProcessDurableWALMap.Delete(absPath)
		return nil, err
	}
	if err := tryLockFile(lf); err != nil {
		_ = lf.Close()
		inProcessDurableWALMap.Delete(absPath)
		return nil, fmt.Errorf("%w: durable saga WAL %s (%v)", ErrLedgerLocked, absPath, err)
	}

	coord.durable = true
	coord.walPath = absPath
	coord.lockPath = lockPath
	coord.lockFile = lf

	if err := coord.replayAndRecoverLocked(); err != nil {
		_ = unlockFile(lf)
		_ = lf.Close()
		inProcessDurableWALMap.Delete(absPath)
		return nil, err
	}
	return coord, nil
}

func (c *DurableSagaCoordinator) now() time.Time {
	return c.clock.Now().UTC()
}

func encodeCRC32CFrame(payload durableWALPayload) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(body) > maxDurableWALFrameBytes {
		return nil, fmt.Errorf("%w: WAL payload size %d exceeds maximum %d", ErrInvalidConfig, len(body), maxDurableWALFrameBytes)
	}
	frame := make([]byte, 12+len(body))
	copy(frame[0:4], durableWALMagic[:])
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(body)))
	copy(frame[12:], body)

	// Compute CRC32C (Castagnoli) over magic+version (4B) + length (4B) + body.
	crc := crc32.Update(0, crc32cTable, frame[0:8])
	crc = crc32.Update(crc, crc32cTable, frame[12:])
	binary.LittleEndian.PutUint32(frame[8:12], crc)
	return frame, nil
}

func (c *DurableSagaCoordinator) replayAndRecoverLocked() error {
	f, err := os.OpenFile(c.walPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		_ = f.Close()
		return err
	}

	var offset int64
	total := int64(len(raw))
	for offset < total {
		rem := total - offset
		if rem < 12 {
			// Incomplete trailing header from an interrupted crash write at EOF.
			if c.cfg.StrictTornTail {
				_ = f.Close()
				return fmt.Errorf("%w: torn WAL frame header at offset %d", ErrCorruptLedger, offset)
			}
			if terr := f.Truncate(offset); terr != nil {
				_ = f.Close()
				return terr
			}
			_ = f.Sync()
			break
		}

		hdr := raw[offset : offset+12]
		if hdr[0] != durableWALMagic[0] || hdr[1] != durableWALMagic[1] || hdr[2] != durableWALMagic[2] || hdr[3] != durableWALMagic[3] {
			_ = f.Close()
			return fmt.Errorf("%w: invalid WAL magic/version at offset %d", ErrCorruptLedger, offset)
		}

		bodyLen := int64(binary.LittleEndian.Uint32(hdr[4:8]))
		if bodyLen > maxDurableWALFrameBytes {
			_ = f.Close()
			return fmt.Errorf("%w: WAL frame length %d exceeds limit at offset %d", ErrCorruptLedger, bodyLen, offset)
		}
		expectedCRC := binary.LittleEndian.Uint32(hdr[8:12])

		if rem < 12+bodyLen {
			// Torn frame body truncated at EOF before full frame write completed.
			if c.cfg.StrictTornTail {
				_ = f.Close()
				return fmt.Errorf("%w: torn WAL frame payload at offset %d (have %d, want %d)",
					ErrCorruptLedger, offset, rem-12, bodyLen)
			}
			if terr := f.Truncate(offset); terr != nil {
				_ = f.Close()
				return terr
			}
			_ = f.Sync()
			break
		}

		body := raw[offset+12 : offset+12+bodyLen]
		actualCRC := crc32.Update(0, crc32cTable, hdr[0:8])
		actualCRC = crc32.Update(actualCRC, crc32cTable, body)
		if actualCRC != expectedCRC {
			_ = f.Close()
			return fmt.Errorf("%w: CRC32C checksum mismatch at offset %d (got 0x%08x, want 0x%08x)",
				ErrCorruptLedger, offset, actualCRC, expectedCRC)
		}

		var payload durableWALPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			_ = f.Close()
			return fmt.Errorf("%w: malformed JSON payload in CRC32C-valid frame at offset %d: %v",
				ErrCorruptLedger, offset, err)
		}

		switch payload.Op {
		case "upsert_run":
			if payload.Run == nil {
				_ = f.Close()
				return fmt.Errorf("%w: missing run in upsert_run frame at offset %d", ErrCorruptLedger, offset)
			}
			c.runs[payload.Run.SagaID] = payload.Run.Clone()
		case "snapshot":
			c.runs = make(map[string]DurableSagaRun, len(payload.Runs))
			for _, r := range payload.Runs {
				c.runs[r.SagaID] = r.Clone()
			}
		default:
			_ = f.Close()
			return fmt.Errorf("%w: unknown WAL op %q at offset %d", ErrCorruptLedger, payload.Op, offset)
		}

		if payload.Seq > c.seq {
			c.seq = payload.Seq
		}
		if payload.FencingCounter > c.fencingCounter {
			c.fencingCounter = payload.FencingCounter
		}
		offset += 12 + bodyLen
	}

	// Ensure fencingCounter >= any persisted step FencingToken.
	for _, r := range c.runs {
		for _, st := range r.Steps {
			if st.FencingToken > c.fencingCounter {
				c.fencingCounter = st.FencingToken
			}
		}
	}

	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return err
	}
	c.walFile = f

	// Crash recovery barrier check: any run whose step was left in StepStatusInFlight
	// when the previous process crashed must transition to SagaStatusQuarantinedUncertain
	// if the step is non-idempotent (so we NEVER blindly re-run or prematurely compensate!).
	sagaIDs := make([]string, 0, len(c.runs))
	for id := range c.runs {
		sagaIDs = append(sagaIDs, id)
	}
	sort.Strings(sagaIDs)

	now := c.now()
	for _, id := range sagaIDs {
		run := c.runs[id]
		modified := false
		for i := range run.Steps {
			st := &run.Steps[i]
			if st.Status == StepStatusInFlight {
				if !st.Idempotent {
					st.Status = StepStatusUncertain
					st.UpdatedAt = now
					if st.Error == "" {
						st.Error = "crashed while step was in_flight; external effect is uncertain"
					}
					run.Status = SagaStatusQuarantinedUncertain
					run.QuarantinedStepIndex = i
					run.FailedStep = st.Name
					run.Error = fmt.Sprintf("step %q recovered in_flight after crash; quarantined until oracle verification", st.Name)
					run.Version++
					run.UpdatedAt = now
					appendAudit(&run, now, "recovery.quarantined_in_flight", i, st.Name, StepStatusUncertain,
						st.FencingToken, st.IdempotencyKey, "", st.ExternalRef, st.Error)
					modified = true
				} else {
					st.Status = StepStatusPending
					st.UpdatedAt = now
					run.Version++
					run.UpdatedAt = now
					modified = true
				}
			}
		}
		if modified {
			if err := c.persistRunLocked(run); err != nil {
				return err
			}
		}
	}
	return nil
}

func appendAudit(
	run *DurableSagaRun,
	ts time.Time,
	event string,
	stepIdx int,
	stepName string,
	stepStatus DurableStepStatus,
	fencingToken uint64,
	idemKey string,
	resolution EffectResolution,
	extRef string,
	detail string,
) {
	nextSeq := uint64(len(run.AuditTrail) + 1)
	run.AuditTrail = append(run.AuditTrail, DurableSagaAuditEntry{
		Seq:            nextSeq,
		Timestamp:      ts,
		Event:          event,
		StepIndex:      stepIdx,
		StepName:       stepName,
		StepStatus:     stepStatus,
		FencingToken:   fencingToken,
		IdempotencyKey: idemKey,
		Resolution:     resolution,
		ExternalRef:    extRef,
		Detail:         sanitizeDiagnostic(detail, 512),
	})
}

func (c *DurableSagaCoordinator) persistRunLocked(run DurableSagaRun) error {
	if c.closed {
		return errors.New("reconcile: durable saga coordinator is closed")
	}
	cp := run.Clone()
	if !c.durable {
		c.runs[cp.SagaID] = cp
		return nil
	}
	if c.walFile == nil {
		return errors.New("reconcile: durable saga WAL file is not open")
	}
	nextSeq := c.seq + 1
	frame, err := encodeCRC32CFrame(durableWALPayload{
		Seq:            nextSeq,
		Op:             "upsert_run",
		FencingCounter: c.fencingCounter,
		Run:            &cp,
	})
	if err != nil {
		return err
	}
	if _, err := c.walFile.Write(frame); err != nil {
		return err
	}
	if err := c.walFile.Sync(); err != nil {
		return err
	}
	c.seq = nextSeq
	c.runs[cp.SagaID] = cp
	c.opsSinceCompact++
	if c.opsSinceCompact >= c.compactionThreshold {
		if err := c.compactLocked(); err != nil {
			return err
		}
	}
	return nil
}

// Compact atomically rewrites the durable WAL as a single CRC32C-framed snapshot via a
// temporary .tmp file, fsync, and atomic rename while retaining the exclusive flock.
func (c *DurableSagaCoordinator) Compact() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.durable {
		return nil
	}
	return c.compactLocked()
}

func (c *DurableSagaCoordinator) compactLocked() error {
	if !c.durable || c.walFile == nil {
		return nil
	}
	ids := make([]string, 0, len(c.runs))
	for id := range c.runs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	snapRuns := make([]DurableSagaRun, 0, len(ids))
	for _, id := range ids {
		snapRuns = append(snapRuns, c.runs[id].Clone())
	}

	nextSeq := c.seq + 1
	frame, err := encodeCRC32CFrame(durableWALPayload{
		Seq:            nextSeq,
		Op:             "snapshot",
		FencingCounter: c.fencingCounter,
		Runs:           snapRuns,
	})
	if err != nil {
		return err
	}

	tmpPath := c.walPath + ".tmp"
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(tf)
	if _, err := bw.Write(frame); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := bw.Flush(); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tf.Sync(); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	_ = c.walFile.Close()
	if err := os.Rename(tmpPath, c.walPath); err != nil {
		reopen, _ := os.OpenFile(c.walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
		c.walFile = reopen
		return err
	}
	nf, err := os.OpenFile(c.walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	c.walFile = nf
	c.seq = nextSeq
	c.opsSinceCompact = 0
	return nil
}

// Close flushes and closes the durable WAL and releases the advisory OS file lock.
func (c *DurableSagaCoordinator) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if !c.durable {
		return nil
	}
	var errs []error
	if c.walFile != nil {
		if err := c.walFile.Sync(); err != nil {
			errs = append(errs, err)
		}
		if err := c.walFile.Close(); err != nil {
			errs = append(errs, err)
		}
		c.walFile = nil
	}
	if c.lockFile != nil {
		_ = unlockFile(c.lockFile)
		if err := c.lockFile.Close(); err != nil {
			errs = append(errs, err)
		}
		c.lockFile = nil
	}
	inProcessDurableWALMap.Delete(c.walPath)
	return errors.Join(errs...)
}

// RegisterSaga validates and registers a DurableSagaDef on the coordinator.
func (c *DurableSagaCoordinator) RegisterSaga(def DurableSagaDef) error {
	if err := def.Validate(); err != nil {
		return err
	}
	def.Name = strings.TrimSpace(def.Name)
	stepsCopy := make([]DurableSagaStep, len(def.Steps))
	for i, st := range def.Steps {
		st.Name = strings.TrimSpace(st.Name)
		st.IdempotencyKey = strings.TrimSpace(st.IdempotencyKey)
		stepsCopy[i] = st
	}
	def.Steps = stepsCopy
	if def.PivotStepIndex != nil {
		idx := *def.PivotStepIndex
		def.PivotStepIndex = &idx
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.defs[def.Name] = def
	return nil
}

// GetRun returns a deep copy of a persisted DurableSagaRun by sagaID.
func (c *DurableSagaCoordinator) GetRun(sagaID string) (DurableSagaRun, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	run, ok := c.runs[strings.TrimSpace(sagaID)]
	if !ok {
		return DurableSagaRun{}, false
	}
	return run.Clone(), true
}

// ListRuns returns all persisted DurableSagaRuns optionally filtered by status, sorted by SagaID.
func (c *DurableSagaCoordinator) ListRuns(statusFilter SagaStatus) []DurableSagaRun {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]DurableSagaRun, 0, len(c.runs))
	for _, r := range c.runs {
		if statusFilter != "" && r.Status != statusFilter {
			continue
		}
		out = append(out, r.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SagaID < out[j].SagaID
	})
	return out
}

func isDurableStepUncertain(err error) bool {
	return errors.Is(err, ErrEffectUncertain) || IsUncertain(err)
}

// Execute starts or resumes a multi-step durable saga identified by sagaID.
//   - If sagaID already completed or compensated, Execute returns the terminal run idempotently.
//   - If sagaID is in SagaStatusQuarantinedUncertain, Execute refuses blind replay or compensation
//     and returns ErrUncertainEffectPending.
func (c *DurableSagaCoordinator) Execute(
	ctx context.Context,
	sagaID string,
	sagaName string,
	input map[string]any,
) (DurableSagaRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return DurableSagaRun{}, err
	}

	id := strings.TrimSpace(sagaID)
	if id == "" {
		id = generateSagaID()
	}
	name := strings.TrimSpace(sagaName)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return DurableSagaRun{}, errors.New("reconcile: durable saga coordinator is closed")
	}
	def, hasDef := c.defs[name]
	if !hasDef {
		c.mu.Unlock()
		return DurableSagaRun{}, fmt.Errorf("%w: %q", ErrSagaNotFound, name)
	}

	if existing, exists := c.runs[id]; exists {
		c.mu.Unlock()
		switch existing.Status {
		case SagaStatusCompleted, SagaStatusCompensated:
			return existing.Clone(), nil
		case SagaStatusQuarantinedUncertain:
			return existing.Clone(), fmt.Errorf("%w: saga %q is quarantined at uncertain step %q",
				ErrUncertainEffectPending, existing.SagaID, existing.FailedStep)
		default:
			return c.Resume(ctx, id)
		}
	}

	now := c.now()
	pivotIdx := -1
	if def.PivotStepIndex != nil {
		pivotIdx = *def.PivotStepIndex
	}

	steps := make([]DurableStepRecord, len(def.Steps))
	for i, st := range def.Steps {
		idemKey := st.IdempotencyKey
		if idemKey == "" {
			idemKey = fmt.Sprintf("%s:forward:%d:%s", id, i, st.Name)
		}
		steps[i] = DurableStepRecord{
			Index:                    i,
			Name:                     st.Name,
			Description:              st.Description,
			Idempotent:               st.Idempotent,
			Pivot:                    pivotIdx == i,
			Status:                   StepStatusPending,
			IdempotencyKey:           idemKey,
			CompensateIdempotencyKey: fmt.Sprintf("%s:compensate:%d:%s", id, i, st.Name),
		}
	}

	run := DurableSagaRun{
		SagaID:               id,
		SagaName:             def.Name,
		Status:               SagaStatusRunning,
		PivotIndex:           pivotIdx,
		PivotPassed:          false,
		CurrentStep:          0,
		QuarantinedStepIndex: -1,
		Input:                cloneSagaMap(input),
		State:                make(map[string]any),
		Steps:                steps,
		Version:              1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	appendAudit(&run, now, "saga.started", -1, "", "", 0, "", "", "", "saga execution initialized")
	if err := c.persistRunLocked(run); err != nil {
		c.mu.Unlock()
		return DurableSagaRun{}, err
	}
	c.mu.Unlock()

	return c.driveForward(ctx, def, id)
}

// Resume continues a non-terminal, non-quarantined durable saga execution.
// If the saga is in SagaStatusQuarantinedUncertain, Resume refuses blind execution
// and returns ErrUncertainEffectPending until SweepUncertainSagas resolves uncertainty.
func (c *DurableSagaCoordinator) Resume(ctx context.Context, sagaID string) (DurableSagaRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return DurableSagaRun{}, err
	}
	id := strings.TrimSpace(sagaID)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return DurableSagaRun{}, errors.New("reconcile: durable saga coordinator is closed")
	}
	run, exists := c.runs[id]
	if !exists {
		c.mu.Unlock()
		return DurableSagaRun{}, fmt.Errorf("%w: %q", ErrSagaNotFound, id)
	}
	switch run.Status {
	case SagaStatusCompleted, SagaStatusCompensated:
		cp := run.Clone()
		c.mu.Unlock()
		return cp, nil
	case SagaStatusQuarantinedUncertain:
		cp := run.Clone()
		c.mu.Unlock()
		return cp, fmt.Errorf("%w: saga %q is quarantined at uncertain step %q",
			ErrUncertainEffectPending, cp.SagaID, cp.FailedStep)
	}

	def, hasDef := c.defs[run.SagaName]
	if !hasDef {
		c.mu.Unlock()
		return DurableSagaRun{}, fmt.Errorf("%w: definition %q for saga %q", ErrSagaNotFound, run.SagaName, id)
	}
	if run.Status == SagaStatusCompensating || run.Status == SagaStatusCompensationFailed {
		c.mu.Unlock()
		return c.driveCompensation(ctx, def, id, len(def.Steps)-1)
	}
	if run.PivotPassed {
		run.Status = SagaStatusPivotPassed
	} else {
		run.Status = SagaStatusRunning
	}
	run.Error = ""
	run.Version++
	run.UpdatedAt = c.now()
	if err := c.persistRunLocked(run); err != nil {
		c.mu.Unlock()
		return DurableSagaRun{}, err
	}
	c.mu.Unlock()

	return c.driveForward(ctx, def, id)
}

func invokeDurableStepSafely(
	ctx context.Context,
	fn DurableStepFunc,
	sc *DurableStepContext,
) (out map[string]any, err error, panicked bool, panicVal any) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			panicVal = r
		}
	}()
	out, err = fn(ctx, sc)
	return out, err, false, nil
}

func invokeOracleSafely(
	ctx context.Context,
	fn OracleInspector,
	sc *DurableStepContext,
) (res EffectResolution, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = ResolutionStillUncertain
			err = fmt.Errorf("oracle panic recovered: %v", r)
		}
	}()
	return fn(ctx, sc)
}

func (c *DurableSagaCoordinator) driveForward(
	ctx context.Context,
	def DurableSagaDef,
	sagaID string,
) (DurableSagaRun, error) {
	for i := 0; i < len(def.Steps); i++ {
		if err := ctx.Err(); err != nil {
			c.mu.Lock()
			cp := c.runs[sagaID].Clone()
			c.mu.Unlock()
			return cp, err
		}

		stepDef := def.Steps[i]

		c.mu.Lock()
		run := c.runs[sagaID]
		if run.Steps[i].Status == StepStatusCommitted {
			if run.PivotIndex == i && !run.PivotPassed {
				run.PivotPassed = true
				run.Status = SagaStatusPivotPassed
				run.Version++
				run.UpdatedAt = c.now()
				_ = c.persistRunLocked(run)
			}
			c.mu.Unlock()
			continue
		}
		if run.Steps[i].Status == StepStatusUncertain || run.Status == SagaStatusQuarantinedUncertain {
			cp := run.Clone()
			c.mu.Unlock()
			return cp, fmt.Errorf("%w: step %q is uncertain", ErrUncertainEffectPending, stepDef.Name)
		}
		c.mu.Unlock()

		maxAttempts := 1
		if run.PivotPassed || stepDef.Idempotent {
			if stepDef.MaxRetries > 0 {
				maxAttempts = 1 + stepDef.MaxRetries
			}
		}

		var finalOut map[string]any
		var finalExtRef string
		var finalNote string
		var stepErr error
		var stepUncertain bool

		for attempt := 1; attempt <= maxAttempts; attempt++ {
			// 1. Pre-dispatch WAL barrier: allocate monotonic FencingToken and fsync StepStatusInFlight
			// BEFORE invoking stepDef.Action!
			c.mu.Lock()
			run = c.runs[sagaID]
			stepOutputs := make(map[string]map[string]any, len(run.Steps))
			for _, st := range run.Steps {
				if st.Status == StepStatusCommitted && st.Output != nil {
					stepOutputs[st.Name] = cloneSagaMap(st.Output)
				}
			}

			c.fencingCounter++
			token := c.fencingCounter
			now := c.now()

			sc := &DurableStepContext{
				SagaID:         run.SagaID,
				SagaName:       run.SagaName,
				StepIndex:      i,
				StepName:       stepDef.Name,
				Phase:          "forward",
				Attempt:        run.Steps[i].ForwardAttempts + 1,
				FencingToken:   token,
				IdempotencyKey: run.Steps[i].IdempotencyKey,
				Input:          cloneSagaMap(run.Input),
				State:          cloneSagaMap(run.State),
				StepOutputs:    stepOutputs,
			}
			if stepDef.IdempotencyKeyFunc != nil {
				if custom := strings.TrimSpace(stepDef.IdempotencyKeyFunc(sc)); custom != "" {
					sc.IdempotencyKey = custom
					run.Steps[i].IdempotencyKey = custom
				}
			}

			run.CurrentStep = i
			run.Steps[i].Status = StepStatusInFlight
			run.Steps[i].FencingToken = token
			run.Steps[i].ForwardAttempts++
			if run.Steps[i].StartedAt.IsZero() {
				run.Steps[i].StartedAt = now
			}
			run.Steps[i].UpdatedAt = now
			run.Version++
			run.UpdatedAt = now
			appendAudit(&run, now, "step.in_flight_barrier", i, stepDef.Name, StepStatusInFlight,
				token, sc.IdempotencyKey, "", "", fmt.Sprintf("pre-dispatch WAL barrier fsynced (attempt=%d)", sc.Attempt))

			if err := c.persistRunLocked(run); err != nil {
				c.mu.Unlock()
				return run.Clone(), err
			}
			hook := c.afterInFlightBarrierHook
			snapAfterBarrier := run.Clone()
			c.mu.Unlock()

			if hook != nil {
				hook(snapAfterBarrier, i)
			}

			// 2. Invoke forward Action outside coordinator lock
			out, actErr, panicked, pVal := invokeDurableStepSafely(ctx, stepDef.Action, sc)

			c.mu.Lock()
			run = c.runs[sagaID]
			run.State = cloneSagaMap(sc.State)
			c.runs[sagaID] = run
			c.mu.Unlock()

			if panicked {
				stepErr = fmt.Errorf("%w: step %q panicked after dispatch: %v", ErrEffectUncertain, stepDef.Name, pVal)
				stepUncertain = !stepDef.Idempotent
				break
			}
			if actErr == nil {
				finalOut = out
				finalExtRef = sc.ExternalRef()
				finalNote = sc.AuditNote()
				stepErr = nil
				stepUncertain = false
				break
			}

			stepErr = actErr
			if isDurableStepUncertain(actErr) && !stepDef.Idempotent {
				stepUncertain = true
				finalExtRef = sc.ExternalRef()
				finalNote = sc.AuditNote()
				break
			}

			if IsPermanent(actErr) || attempt >= maxAttempts {
				break
			}
			backoff := stepDef.RetryBackoff
			if backoff <= 0 {
				backoff = 5 * time.Millisecond
			}
			select {
			case <-ctx.Done():
				stepErr = ctx.Err()
				attempt = maxAttempts
			case <-time.After(backoff):
			}
		}

		if stepErr != nil {
			c.mu.Lock()
			run = c.runs[sagaID]
			now := c.now()
			st := &run.Steps[i]
			if finalExtRef != "" {
				st.ExternalRef = finalExtRef
			}

			if stepUncertain {
				// Transition to SagaStatusQuarantinedUncertain: NEVER blindly retry or compensate!
				st.Status = StepStatusUncertain
				st.Error = sanitizeDiagnostic(stepErr.Error(), 512)
				st.UpdatedAt = now
				run.Status = SagaStatusQuarantinedUncertain
				run.QuarantinedStepIndex = i
				run.FailedStep = stepDef.Name
				run.Error = fmt.Sprintf("step %q quarantined uncertain: %s", stepDef.Name, st.Error)
				run.Version++
				run.UpdatedAt = now
				detail := st.Error
				if finalNote != "" {
					detail = finalNote + "; " + detail
				}
				appendAudit(&run, now, "step.quarantined_uncertain", i, stepDef.Name, StepStatusUncertain,
					st.FencingToken, st.IdempotencyKey, "", st.ExternalRef, detail)
				if pErr := c.persistRunLocked(run); pErr != nil {
					c.mu.Unlock()
					return run.Clone(), errors.Join(stepErr, pErr)
				}
				cp := run.Clone()
				c.mu.Unlock()
				if errors.Is(stepErr, ErrEffectUncertain) {
					return cp, stepErr
				}
				return cp, fmt.Errorf("%w: %v", ErrEffectUncertain, stepErr)
			}

			// Definite failure (confirmed did not apply externally)
			st.Status = StepStatusFailed
			st.Error = sanitizeDiagnostic(stepErr.Error(), 512)
			st.UpdatedAt = now
			run.FailedStep = stepDef.Name
			run.Error = fmt.Sprintf("step %q failed: %s", stepDef.Name, st.Error)
			run.Version++
			run.UpdatedAt = now

			if run.PivotPassed {
				run.Status = SagaStatusFailedPostPivot
				appendAudit(&run, now, "saga.failed_post_pivot", i, stepDef.Name, StepStatusFailed,
					st.FencingToken, st.IdempotencyKey, "", st.ExternalRef, st.Error)
				_ = c.persistRunLocked(run)
				cp := run.Clone()
				c.mu.Unlock()
				return cp, fmt.Errorf("%w: %v", ErrSagaPostPivotFailed, stepErr)
			}

			appendAudit(&run, now, "step.failed_definite", i, stepDef.Name, StepStatusFailed,
				st.FencingToken, st.IdempotencyKey, "", st.ExternalRef, st.Error)
			_ = c.persistRunLocked(run)
			c.mu.Unlock()

			compRun, compErr := c.driveCompensation(ctx, def, sagaID, i-1)
			if compErr != nil {
				return compRun, errors.Join(stepErr, compErr)
			}
			return compRun, stepErr
		}

		// Step succeeded! Commit step record and advance pivot if applicable.
		c.mu.Lock()
		run = c.runs[sagaID]
		now := c.now()
		st := &run.Steps[i]
		st.Status = StepStatusCommitted
		st.Output = cloneSagaMap(finalOut)
		if finalExtRef != "" {
			st.ExternalRef = finalExtRef
		}
		st.Error = ""
		st.CompletedAt = now
		st.UpdatedAt = now
		for k, v := range finalOut {
			if run.State == nil {
				run.State = make(map[string]any)
			}
			run.State[k] = v
		}
		if run.PivotIndex == i {
			run.PivotPassed = true
			run.Status = SagaStatusPivotPassed
		}
		run.QuarantinedStepIndex = -1
		run.Version++
		run.UpdatedAt = now
		appendAudit(&run, now, "step.committed", i, stepDef.Name, StepStatusCommitted,
			st.FencingToken, st.IdempotencyKey, "", st.ExternalRef, finalNote)
		if err := c.persistRunLocked(run); err != nil {
			cp := run.Clone()
			c.mu.Unlock()
			return cp, err
		}
		c.mu.Unlock()
	}

	c.mu.Lock()
	run := c.runs[sagaID]
	now := c.now()
	run.Status = SagaStatusCompleted
	run.QuarantinedStepIndex = -1
	run.Error = ""
	run.CompletedAt = now
	run.UpdatedAt = now
	run.Version++
	appendAudit(&run, now, "saga.completed", -1, "", "", 0, "", "", "", "all forward steps committed")
	if err := c.persistRunLocked(run); err != nil {
		cp := run.Clone()
		c.mu.Unlock()
		return cp, err
	}
	cp := run.Clone()
	c.mu.Unlock()
	return cp, nil
}

func (c *DurableSagaCoordinator) driveCompensation(
	ctx context.Context,
	def DurableSagaDef,
	sagaID string,
	fromIndex int,
) (DurableSagaRun, error) {
	c.mu.Lock()
	run := c.runs[sagaID]
	if run.PivotPassed {
		cp := run.Clone()
		c.mu.Unlock()
		return cp, ErrSagaPivotPassed
	}
	now := c.now()
	run.Status = SagaStatusCompensating
	run.QuarantinedStepIndex = -1
	run.Version++
	run.UpdatedAt = now
	appendAudit(&run, now, "saga.compensating", fromIndex, "", "", 0, "", "", "", "starting LIFO reverse compensation")
	if err := c.persistRunLocked(run); err != nil {
		cp := run.Clone()
		c.mu.Unlock()
		return cp, err
	}
	c.mu.Unlock()

	if fromIndex >= len(def.Steps) {
		fromIndex = len(def.Steps) - 1
	}

	// Mark any trailing pending steps above fromIndex as skipped
	c.mu.Lock()
	run = c.runs[sagaID]
	for k := len(def.Steps) - 1; k > fromIndex && k >= 0; k-- {
		if run.Steps[k].Status == StepStatusPending {
			run.Steps[k].Status = StepStatusSkipped
		}
	}
	_ = c.persistRunLocked(run)
	c.mu.Unlock()

	for i := fromIndex; i >= 0; i-- {
		stepDef := def.Steps[i]

		c.mu.Lock()
		run = c.runs[sagaID]
		stStatus := run.Steps[i].Status
		if stStatus != StepStatusCommitted && stStatus != StepStatusCompensating && stStatus != StepStatusCompensationFailed {
			if stStatus == StepStatusPending {
				run.Steps[i].Status = StepStatusSkipped
				_ = c.persistRunLocked(run)
			}
			c.mu.Unlock()
			continue
		}

		if stepDef.Compensate == nil {
			compNow := c.now()
			run.Steps[i].Status = StepStatusCompensated
			run.Steps[i].CompensatedAt = compNow
			run.Steps[i].UpdatedAt = compNow
			run.Version++
			run.UpdatedAt = compNow
			appendAudit(&run, compNow, "step.compensated_noop", i, stepDef.Name, StepStatusCompensated,
				run.Steps[i].FencingToken, run.Steps[i].CompensateIdempotencyKey, "", "", "no-op compensation")
			_ = c.persistRunLocked(run)
			c.mu.Unlock()
			continue
		}

		stepOutputs := make(map[string]map[string]any, len(run.Steps))
		for _, s := range run.Steps {
			if s.Output != nil {
				stepOutputs[s.Name] = cloneSagaMap(s.Output)
			}
		}

		run.Steps[i].Status = StepStatusCompensating
		run.Steps[i].UpdatedAt = c.now()
		run.Version++
		run.UpdatedAt = run.Steps[i].UpdatedAt
		if err := c.persistRunLocked(run); err != nil {
			cp := run.Clone()
			c.mu.Unlock()
			return cp, err
		}
		c.mu.Unlock()

		maxAttempts := 1 + stepDef.CompensationMaxRetries
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		var compOut map[string]any
		var compNote string
		var compErr error

		for attempt := 1; attempt <= maxAttempts; attempt++ {
			c.mu.Lock()
			run = c.runs[sagaID]
			run.Steps[i].CompensateAttempts++
			attemptNum := run.Steps[i].CompensateAttempts
			sc := &DurableStepContext{
				SagaID:         run.SagaID,
				SagaName:       run.SagaName,
				StepIndex:      i,
				StepName:       stepDef.Name,
				Phase:          "compensate",
				Attempt:        attemptNum,
				FencingToken:   run.Steps[i].FencingToken,
				IdempotencyKey: run.Steps[i].CompensateIdempotencyKey,
				Input:          cloneSagaMap(run.Input),
				State:          cloneSagaMap(run.State),
				StepOutputs:    cloneStepOutputs(stepOutputs),
			}
			_ = c.persistRunLocked(run)
			c.mu.Unlock()

			out, err, panicked, pVal := invokeDurableStepSafely(ctx, stepDef.Compensate, sc)

			c.mu.Lock()
			run = c.runs[sagaID]
			run.State = cloneSagaMap(sc.State)
			c.runs[sagaID] = run
			c.mu.Unlock()

			if panicked {
				compErr = fmt.Errorf("compensation step %q panicked: %v", stepDef.Name, pVal)
				break
			}
			if err == nil {
				compOut = out
				compNote = sc.AuditNote()
				compErr = nil
				break
			}
			compErr = err
			if attempt < maxAttempts {
				backoff := stepDef.CompensationRetryBackoff
				if backoff <= 0 {
					backoff = 5 * time.Millisecond
				}
				select {
				case <-ctx.Done():
					compErr = ctx.Err()
					attempt = maxAttempts
				case <-time.After(backoff):
				}
			}
		}

		if compErr != nil {
			c.mu.Lock()
			run = c.runs[sagaID]
			failNow := c.now()
			run.Steps[i].Status = StepStatusCompensationFailed
			run.Steps[i].CompensateError = sanitizeDiagnostic(compErr.Error(), 512)
			run.Steps[i].UpdatedAt = failNow
			run.Status = SagaStatusCompensationFailed
			run.Version++
			run.UpdatedAt = failNow
			appendAudit(&run, failNow, "step.compensation_failed", i, stepDef.Name, StepStatusCompensationFailed,
				run.Steps[i].FencingToken, run.Steps[i].CompensateIdempotencyKey, "", "", run.Steps[i].CompensateError)
			_ = c.persistRunLocked(run)
			cp := run.Clone()
			c.mu.Unlock()
			return cp, fmt.Errorf("%w: step %q: %v", ErrSagaCompensationFailed, stepDef.Name, compErr)
		}

		c.mu.Lock()
		run = c.runs[sagaID]
		compNow := c.now()
		run.Steps[i].Status = StepStatusCompensated
		run.Steps[i].CompensateOutput = cloneSagaMap(compOut)
		run.Steps[i].CompensateError = ""
		run.Steps[i].CompensatedAt = compNow
		run.Steps[i].UpdatedAt = compNow
		if !containsString(run.CompensationOrder, stepDef.Name) {
			run.CompensationOrder = append(run.CompensationOrder, stepDef.Name)
		}
		run.Version++
		run.UpdatedAt = compNow
		appendAudit(&run, compNow, "step.compensated", i, stepDef.Name, StepStatusCompensated,
			run.Steps[i].FencingToken, run.Steps[i].CompensateIdempotencyKey, "", "", compNote)
		if err := c.persistRunLocked(run); err != nil {
			cp := run.Clone()
			c.mu.Unlock()
			return cp, err
		}
		c.mu.Unlock()
	}

	c.mu.Lock()
	run = c.runs[sagaID]
	doneNow := c.now()
	run.Status = SagaStatusCompensated
	run.CompletedAt = doneNow
	run.UpdatedAt = doneNow
	run.Version++
	appendAudit(&run, doneNow, "saga.compensated", -1, "", "", 0, "", "", "", "reverse LIFO compensation completed cleanly")
	if err := c.persistRunLocked(run); err != nil {
		cp := run.Clone()
		c.mu.Unlock()
		return cp, err
	}
	cp := run.Clone()
	c.mu.Unlock()
	return cp, nil
}

// SweepUncertainSagas inspects all sagas currently in SagaStatusQuarantinedUncertain using
// each uncertain step's configured OracleInspector:
//   - ResolutionConfirmedApplied: marks the uncertain step StepStatusCommitted and resumes
//     remaining forward steps to completion.
//   - ResolutionConfirmedAbsent: marks the uncertain step StepStatusAbortedAbsent and runs
//     reverse compensations in strict LIFO order to SagaStatusCompensated (or resumes forward
//     if the saga had already passed its PivotStepIndex).
//   - ResolutionStillUncertain: keeps the saga in SagaStatusQuarantinedUncertain and appends
//     a structured audit trail entry.
func (c *DurableSagaCoordinator) SweepUncertainSagas(ctx context.Context) (UncertaintySweepReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return UncertaintySweepReport{}, err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return UncertaintySweepReport{}, errors.New("reconcile: durable saga coordinator is closed")
	}
	var quarantinedIDs []string
	for id, run := range c.runs {
		if run.Status == SagaStatusQuarantinedUncertain {
			quarantinedIDs = append(quarantinedIDs, id)
		}
	}
	sort.Strings(quarantinedIDs)
	c.mu.Unlock()

	var report UncertaintySweepReport
	var sweepErrs []error

	for _, id := range quarantinedIDs {
		if err := ctx.Err(); err != nil {
			sweepErrs = append(sweepErrs, err)
			break
		}

		c.mu.Lock()
		run, ok := c.runs[id]
		if !ok || run.Status != SagaStatusQuarantinedUncertain {
			c.mu.Unlock()
			continue
		}
		def, hasDef := c.defs[run.SagaName]
		uncertainIdx := run.QuarantinedStepIndex
		if uncertainIdx < 0 || uncertainIdx >= len(run.Steps) || run.Steps[uncertainIdx].Status != StepStatusUncertain {
			uncertainIdx = -1
			for idx, st := range run.Steps {
				if st.Status == StepStatusUncertain {
					uncertainIdx = idx
					break
				}
			}
		}

		report.Inspected++

		if !hasDef || uncertainIdx < 0 || uncertainIdx >= len(def.Steps) || def.Steps[uncertainIdx].InspectExternal == nil {
			now := c.now()
			stepName := ""
			var token uint64
			var idemKey string
			if uncertainIdx >= 0 && uncertainIdx < len(run.Steps) {
				stepName = run.Steps[uncertainIdx].Name
				token = run.Steps[uncertainIdx].FencingToken
				idemKey = run.Steps[uncertainIdx].IdempotencyKey
			}
			appendAudit(&run, now, "oracle.still_uncertain", uncertainIdx, stepName, StepStatusUncertain,
				token, idemKey, ResolutionStillUncertain, "", "no OracleInspector registered for quarantined step")
			run.Version++
			run.UpdatedAt = now
			_ = c.persistRunLocked(run)
			cp := run.Clone()
			c.mu.Unlock()

			report.StillUncertain++
			report.QuarantinedSagas = append(report.QuarantinedSagas, id)
			report.Runs = append(report.Runs, cp)
			continue
		}

		stepDef := def.Steps[uncertainIdx]
		stepRec := run.Steps[uncertainIdx]
		stepOutputs := make(map[string]map[string]any, len(run.Steps))
		for _, s := range run.Steps {
			if s.Status == StepStatusCommitted && s.Output != nil {
				stepOutputs[s.Name] = cloneSagaMap(s.Output)
			}
		}
		sc := &DurableStepContext{
			SagaID:         run.SagaID,
			SagaName:       run.SagaName,
			StepIndex:      uncertainIdx,
			StepName:       stepDef.Name,
			Phase:          "inspect_external",
			Attempt:        stepRec.ForwardAttempts,
			FencingToken:   stepRec.FencingToken,
			IdempotencyKey: stepRec.IdempotencyKey,
			Input:          cloneSagaMap(run.Input),
			State:          cloneSagaMap(run.State),
			StepOutputs:    stepOutputs,
			externalRef:    stepRec.ExternalRef,
		}
		c.mu.Unlock()

		resolution, oracleErr := invokeOracleSafely(ctx, stepDef.InspectExternal, sc)
		if oracleErr != nil {
			c.mu.Lock()
			run = c.runs[id]
			now := c.now()
			appendAudit(&run, now, "oracle.error", uncertainIdx, stepDef.Name, StepStatusUncertain,
				stepRec.FencingToken, stepRec.IdempotencyKey, ResolutionStillUncertain, sc.ExternalRef(), oracleErr.Error())
			run.Version++
			run.UpdatedAt = now
			_ = c.persistRunLocked(run)
			cp := run.Clone()
			c.mu.Unlock()

			sweepErrs = append(sweepErrs, oracleErr)
			report.StillUncertain++
			report.QuarantinedSagas = append(report.QuarantinedSagas, id)
			report.Runs = append(report.Runs, cp)
			continue
		}

		switch resolution {
		case ResolutionConfirmedApplied:
			c.mu.Lock()
			run = c.runs[id]
			now := c.now()
			run.State = cloneSagaMap(sc.State)
			st := &run.Steps[uncertainIdx]
			st.Status = StepStatusCommitted
			st.Error = ""
			st.CompletedAt = now
			st.UpdatedAt = now
			if extRef := sc.ExternalRef(); extRef != "" {
				st.ExternalRef = extRef
			}
			if run.PivotIndex == uncertainIdx {
				run.PivotPassed = true
			}
			if run.PivotPassed {
				run.Status = SagaStatusPivotPassed
			} else {
				run.Status = SagaStatusRunning
			}
			run.QuarantinedStepIndex = -1
			run.FailedStep = ""
			run.Error = ""
			run.Version++
			run.UpdatedAt = now
			note := sc.AuditNote()
			if note == "" {
				note = "oracle confirmed external side effect applied"
			}
			appendAudit(&run, now, "oracle.confirmed_applied", uncertainIdx, stepDef.Name, StepStatusCommitted,
				st.FencingToken, st.IdempotencyKey, ResolutionConfirmedApplied, st.ExternalRef, note)
			if err := c.persistRunLocked(run); err != nil {
				c.mu.Unlock()
				sweepErrs = append(sweepErrs, err)
				continue
			}
			c.mu.Unlock()

			report.ConfirmedApplied++
			resumedRun, resumeErr := c.driveForward(ctx, def, id)
			if resumeErr != nil {
				sweepErrs = append(sweepErrs, resumeErr)
			}
			if resumedRun.Status == SagaStatusCompleted {
				report.CompletedSagas = append(report.CompletedSagas, id)
			} else if resumedRun.Status == SagaStatusCompensated {
				report.CompensatedSagas = append(report.CompensatedSagas, id)
			} else if resumedRun.Status == SagaStatusQuarantinedUncertain {
				report.QuarantinedSagas = append(report.QuarantinedSagas, id)
			}
			report.Runs = append(report.Runs, resumedRun)

		case ResolutionConfirmedAbsent:
			c.mu.Lock()
			run = c.runs[id]
			now := c.now()
			run.State = cloneSagaMap(sc.State)
			st := &run.Steps[uncertainIdx]
			st.Status = StepStatusAbortedAbsent
			st.UpdatedAt = now
			if extRef := sc.ExternalRef(); extRef != "" {
				st.ExternalRef = extRef
			}
			run.QuarantinedStepIndex = -1
			run.Version++
			run.UpdatedAt = now
			note := sc.AuditNote()
			if note == "" {
				note = "oracle confirmed external side effect did not occur"
			}
			appendAudit(&run, now, "oracle.confirmed_absent", uncertainIdx, stepDef.Name, StepStatusAbortedAbsent,
				st.FencingToken, st.IdempotencyKey, ResolutionConfirmedAbsent, st.ExternalRef, note)
			pivotPassed := run.PivotPassed
			if pivotPassed {
				run.Status = SagaStatusPivotPassed
				run.Error = ""
			}
			if err := c.persistRunLocked(run); err != nil {
				c.mu.Unlock()
				sweepErrs = append(sweepErrs, err)
				continue
			}
			c.mu.Unlock()

			report.ConfirmedAbsent++
			if pivotPassed {
				// Post-pivot step confirmed absent: backward compensation is forbidden past pivot,
				// so safely forward-resume starting from this absent post-pivot step.
				resumedRun, resumeErr := c.driveForward(ctx, def, id)
				if resumeErr != nil {
					sweepErrs = append(sweepErrs, resumeErr)
				}
				if resumedRun.Status == SagaStatusCompleted {
					report.CompletedSagas = append(report.CompletedSagas, id)
				} else if resumedRun.Status == SagaStatusQuarantinedUncertain {
					report.QuarantinedSagas = append(report.QuarantinedSagas, id)
				}
				report.Runs = append(report.Runs, resumedRun)
			} else {
				compRun, compErr := c.driveCompensation(ctx, def, id, uncertainIdx-1)
				if compErr != nil {
					sweepErrs = append(sweepErrs, compErr)
				}
				if compRun.Status == SagaStatusCompensated {
					report.CompensatedSagas = append(report.CompensatedSagas, id)
				}
				report.Runs = append(report.Runs, compRun)
			}

		default: // ResolutionStillUncertain
			c.mu.Lock()
			run = c.runs[id]
			now := c.now()
			note := sc.AuditNote()
			if note == "" {
				note = "external outcome remains uncertain; keeping saga quarantined"
			}
			appendAudit(&run, now, "oracle.still_uncertain", uncertainIdx, stepDef.Name, StepStatusUncertain,
				stepRec.FencingToken, stepRec.IdempotencyKey, ResolutionStillUncertain, sc.ExternalRef(), note)
			run.Version++
			run.UpdatedAt = now
			_ = c.persistRunLocked(run)
			cp := run.Clone()
			c.mu.Unlock()

			report.StillUncertain++
			report.QuarantinedSagas = append(report.QuarantinedSagas, id)
			report.Runs = append(report.Runs, cp)
		}
	}

	return report, errors.Join(sweepErrs...)
}

// ============================================================================
// 2. Hierarchical SHA-256 MerkleDriftTree Anti-Entropy Differ
// ============================================================================

type merkleLeafEntry struct {
	key    Key
	digest [32]byte
}

type merkleBucket struct {
	entries []merkleLeafEntry // sorted strictly by compareKeys
	hash    [32]byte
	dirty   bool
}

type merkleGroup struct {
	hash  [32]byte
	dirty bool
}

// MerkleDriftTree is a concurrency-safe 2-level hierarchical SHA-256 Merkle radix/bucket tree
// mapping Key -> RevisionDigest ([32]byte). Identical subtrees (root, internal group nodes, and
// leaf buckets) are skipped in O(1) during anti-entropy diffing.
type MerkleDriftTree struct {
	id        uint64
	fanout    int
	mu        sync.RWMutex
	buckets   []merkleBucket
	groups    []merkleGroup
	rootHash  [32]byte
	rootDirty bool
	totalKeys int
	hasher    hash.Hash
}

// DriftDiffResult reports the exact key-level differences and subtree pruning statistics
// between a desired and observed MerkleDriftTree.
type DriftDiffResult struct {
	DriftedKeys       []Key `json:"drifted_keys,omitempty"`
	MissingInObserved []Key `json:"missing_in_observed,omitempty"`
	ExtraInObserved   []Key `json:"extra_in_observed,omitempty"`
	BucketsSkipped    int   `json:"buckets_skipped"`
	BucketsInspected  int   `json:"buckets_inspected"`
}

// InSync reports whether desired and observed trees have zero drifted, missing, or extra keys.
func (r DriftDiffResult) InSync() bool {
	return len(r.DriftedKeys) == 0 && len(r.MissingInObserved) == 0 && len(r.ExtraInObserved) == 0
}

// TotalChanges returns the total count of drifted, missing, and extra keys.
func (r DriftDiffResult) TotalChanges() int {
	return len(r.DriftedKeys) + len(r.MissingInObserved) + len(r.ExtraInObserved)
}

// NewMerkleDriftTree constructs a hierarchical SHA-256 MerkleDriftTree with the specified
// leaf bucket fanout (defaults to DefaultMerkleFanout = 256 when fanout <= 0).
func NewMerkleDriftTree(fanout int) *MerkleDriftTree {
	if fanout <= 0 {
		fanout = DefaultMerkleFanout
	}
	numGroups := (fanout + merkleGroupSpan - 1) / merkleGroupSpan
	return &MerkleDriftTree{
		id:      merkleTreeIDAlloc.Add(1),
		fanout:  fanout,
		buckets: make([]merkleBucket, fanout),
		groups:  make([]merkleGroup, numGroups),
		hasher:  sha256.New(),
	}
}

// Fanout returns the leaf bucket fanout of the MerkleDriftTree.
func (t *MerkleDriftTree) Fanout() int {
	if t == nil {
		return 0
	}
	return t.fanout
}

// Len returns the number of keys currently stored in the MerkleDriftTree.
func (t *MerkleDriftTree) Len() int {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	n := t.totalKeys
	t.mu.RUnlock()
	return n
}

func compareKeys(a, b Key) int {
	if a.Namespace != b.Namespace {
		if a.Namespace < b.Namespace {
			return -1
		}
		return 1
	}
	if a.Kind != b.Kind {
		if a.Kind < b.Kind {
			return -1
		}
		return 1
	}
	if a.Name != b.Name {
		if a.Name < b.Name {
			return -1
		}
		return 1
	}
	return 0
}

func hashKeyFNV1a(k Key) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := 0; i < len(k.Namespace); i++ {
		h ^= uint64(k.Namespace[i])
		h *= prime64
	}
	h ^= 0
	h *= prime64
	for i := 0; i < len(k.Kind); i++ {
		h ^= uint64(k.Kind[i])
		h *= prime64
	}
	h ^= 0
	h *= prime64
	for i := 0; i < len(k.Name); i++ {
		h ^= uint64(k.Name[i])
		h *= prime64
	}
	return h
}

func (t *MerkleDriftTree) bucketIndex(k Key) int {
	return int(hashKeyFNV1a(k) % uint64(t.fanout))
}

// Upsert hashes specBytes with SHA-256 and inserts or updates key's RevisionDigest in the tree.
func (t *MerkleDriftTree) Upsert(key Key, specBytes []byte) {
	if t == nil || key.IsZero() {
		return
	}
	digest := sha256.Sum256(specBytes)
	t.UpsertDigest(key, digest)
}

// UpsertDigest inserts or updates key with a precomputed SHA-256 RevisionDigest.
func (t *MerkleDriftTree) UpsertDigest(key Key, digest [32]byte) {
	if t == nil || key.IsZero() {
		return
	}
	bIdx := t.bucketIndex(key)
	gIdx := bIdx / merkleGroupSpan

	t.mu.Lock()
	defer t.mu.Unlock()

	b := &t.buckets[bIdx]
	entries := b.entries
	pos := sort.Search(len(entries), func(i int) bool {
		return compareKeys(entries[i].key, key) >= 0
	})
	if pos < len(entries) && entries[pos].key == key {
		if entries[pos].digest == digest {
			return
		}
		entries[pos].digest = digest
	} else {
		entries = append(entries, merkleLeafEntry{})
		copy(entries[pos+1:], entries[pos:])
		entries[pos] = merkleLeafEntry{key: key, digest: digest}
		b.entries = entries
		t.totalKeys++
	}
	b.dirty = true
	t.groups[gIdx].dirty = true
	t.rootDirty = true
}

// Delete removes key from the MerkleDriftTree if present.
func (t *MerkleDriftTree) Delete(key Key) {
	if t == nil || key.IsZero() {
		return
	}
	bIdx := t.bucketIndex(key)
	gIdx := bIdx / merkleGroupSpan

	t.mu.Lock()
	defer t.mu.Unlock()

	b := &t.buckets[bIdx]
	entries := b.entries
	pos := sort.Search(len(entries), func(i int) bool {
		return compareKeys(entries[i].key, key) >= 0
	})
	if pos >= len(entries) || entries[pos].key != key {
		return
	}
	copy(entries[pos:], entries[pos+1:])
	entries[len(entries)-1] = merkleLeafEntry{}
	b.entries = entries[:len(entries)-1]
	t.totalKeys--
	b.dirty = true
	t.groups[gIdx].dirty = true
	t.rootDirty = true
}

// GetDigest returns the stored SHA-256 RevisionDigest for key, if present.
func (t *MerkleDriftTree) GetDigest(key Key) ([32]byte, bool) {
	if t == nil || key.IsZero() {
		return [32]byte{}, false
	}
	bIdx := t.bucketIndex(key)
	t.mu.RLock()
	defer t.mu.RUnlock()
	entries := t.buckets[bIdx].entries
	pos := sort.Search(len(entries), func(i int) bool {
		return compareKeys(entries[i].key, key) >= 0
	})
	if pos < len(entries) && entries[pos].key == key {
		return entries[pos].digest, true
	}
	return [32]byte{}, false
}

func (t *MerkleDriftTree) ensureCleanHashes() {
	if t == nil {
		return
	}
	t.mu.RLock()
	dirty := t.rootDirty
	t.mu.RUnlock()
	if !dirty {
		return
	}
	t.mu.Lock()
	if t.rootDirty {
		t.recomputeHashesLocked()
	}
	t.mu.Unlock()
}

func (t *MerkleDriftTree) recomputeHashesLocked() {
	var scratch [13]byte
	h := t.hasher

	for gIdx := range t.groups {
		if !t.groups[gIdx].dirty {
			continue
		}
		startB := gIdx * merkleGroupSpan
		endB := startB + merkleGroupSpan
		if endB > t.fanout {
			endB = t.fanout
		}

		anyNonEmpty := false
		for bIdx := startB; bIdx < endB; bIdx++ {
			b := &t.buckets[bIdx]
			if b.dirty {
				if len(b.entries) == 0 {
					b.hash = [32]byte{}
				} else {
					h.Reset()
					scratch[0] = 0x01 // domain: leaf bucket
					binary.LittleEndian.PutUint32(scratch[1:5], uint32(bIdx))
					_, _ = h.Write(scratch[:5])
					for i := range b.entries {
						ent := &b.entries[i]
						binary.LittleEndian.PutUint32(scratch[0:4], uint32(len(ent.key.Namespace)))
						binary.LittleEndian.PutUint32(scratch[4:8], uint32(len(ent.key.Kind)))
						binary.LittleEndian.PutUint32(scratch[8:12], uint32(len(ent.key.Name)))
						_, _ = h.Write(scratch[:12])
						if len(ent.key.Namespace) > 0 {
							_, _ = io.WriteString(h, ent.key.Namespace)
						}
						if len(ent.key.Kind) > 0 {
							_, _ = io.WriteString(h, ent.key.Kind)
						}
						if len(ent.key.Name) > 0 {
							_, _ = io.WriteString(h, ent.key.Name)
						}
						_, _ = h.Write(ent.digest[:])
					}
					_ = h.Sum(b.hash[:0])
				}
				b.dirty = false
			}
			if len(b.entries) > 0 {
				anyNonEmpty = true
			}
		}

		if !anyNonEmpty {
			t.groups[gIdx].hash = [32]byte{}
		} else {
			h.Reset()
			scratch[0] = 0x02 // domain: internal group node
			binary.LittleEndian.PutUint32(scratch[1:5], uint32(gIdx))
			_, _ = h.Write(scratch[:5])
			for bIdx := startB; bIdx < endB; bIdx++ {
				_, _ = h.Write(t.buckets[bIdx].hash[:])
			}
			_ = h.Sum(t.groups[gIdx].hash[:0])
		}
		t.groups[gIdx].dirty = false
	}

	if t.totalKeys == 0 {
		t.rootHash = [32]byte{}
	} else {
		h.Reset()
		scratch[0] = 0x03 // domain: Merkle root
		binary.LittleEndian.PutUint32(scratch[1:5], uint32(t.fanout))
		_, _ = h.Write(scratch[:5])
		for gIdx := range t.groups {
			_, _ = h.Write(t.groups[gIdx].hash[:])
		}
		_ = h.Sum(t.rootHash[:0])
	}
	t.rootDirty = false
}

// RootHash returns the 32-byte SHA-256 root hash of the MerkleDriftTree.
func (t *MerkleDriftTree) RootHash() [32]byte {
	if t == nil {
		return [32]byte{}
	}
	t.ensureCleanHashes()
	t.mu.RLock()
	root := t.rootHash
	t.mu.RUnlock()
	return root
}

func sortKeySlice(keys []Key) {
	if len(keys) > 1 {
		sort.Slice(keys, func(i, j int) bool {
			return compareKeys(keys[i], keys[j]) < 0
		})
	}
}

func diffSortedEntries(dEntries, oEntries []merkleLeafEntry, res *DriftDiffResult) {
	di, oi := 0, 0
	for di < len(dEntries) && oi < len(oEntries) {
		cmp := compareKeys(dEntries[di].key, oEntries[oi].key)
		if cmp == 0 {
			if dEntries[di].digest != oEntries[oi].digest {
				res.DriftedKeys = append(res.DriftedKeys, dEntries[di].key)
			}
			di++
			oi++
		} else if cmp < 0 {
			res.MissingInObserved = append(res.MissingInObserved, dEntries[di].key)
			di++
		} else {
			res.ExtraInObserved = append(res.ExtraInObserved, oEntries[oi].key)
			oi++
		}
	}
	for ; di < len(dEntries); di++ {
		res.MissingInObserved = append(res.MissingInObserved, dEntries[di].key)
	}
	for ; oi < len(oEntries); oi++ {
		res.ExtraInObserved = append(res.ExtraInObserved, oEntries[oi].key)
	}
}

func (t *MerkleDriftTree) collectAllEntriesLocked() []merkleLeafEntry {
	all := make([]merkleLeafEntry, 0, t.totalKeys)
	for i := range t.buckets {
		all = append(all, t.buckets[i].entries...)
	}
	sort.Slice(all, func(i, j int) bool {
		return compareKeys(all[i].key, all[j].key) < 0
	})
	return all
}

// DiffMerkleTrees compares desired and observed MerkleDriftTrees and returns drifted,
// missing, and extra keys while skipping identical root, internal group, and leaf bucket
// subtrees in O(1).
func DiffMerkleTrees(desired, observed *MerkleDriftTree) DriftDiffResult {
	if desired == nil && observed == nil {
		return DriftDiffResult{}
	}
	if desired != nil {
		desired.ensureCleanHashes()
	}
	if observed != nil && observed != desired {
		observed.ensureCleanHashes()
	}

	if desired == nil {
		observed.mu.RLock()
		defer observed.mu.RUnlock()
		if observed.totalKeys == 0 {
			return DriftDiffResult{BucketsSkipped: observed.fanout}
		}
		var res DriftDiffResult
		for i := range observed.buckets {
			if len(observed.buckets[i].entries) == 0 {
				res.BucketsSkipped++
				continue
			}
			res.BucketsInspected++
			for _, ent := range observed.buckets[i].entries {
				res.ExtraInObserved = append(res.ExtraInObserved, ent.key)
			}
		}
		sortKeySlice(res.ExtraInObserved)
		return res
	}

	if observed == nil {
		desired.mu.RLock()
		defer desired.mu.RUnlock()
		if desired.totalKeys == 0 {
			return DriftDiffResult{BucketsSkipped: desired.fanout}
		}
		var res DriftDiffResult
		for i := range desired.buckets {
			if len(desired.buckets[i].entries) == 0 {
				res.BucketsSkipped++
				continue
			}
			res.BucketsInspected++
			for _, ent := range desired.buckets[i].entries {
				res.MissingInObserved = append(res.MissingInObserved, ent.key)
			}
		}
		sortKeySlice(res.MissingInObserved)
		return res
	}

	if desired == observed {
		desired.mu.RLock()
		fanout := desired.fanout
		desired.mu.RUnlock()
		return DriftDiffResult{BucketsSkipped: fanout}
	}

	// Acquire read locks in deterministic tree ID order to prevent AB-BA deadlocks.
	if desired.id < observed.id {
		desired.mu.RLock()
		observed.mu.RLock()
		defer observed.mu.RUnlock()
		defer desired.mu.RUnlock()
	} else {
		observed.mu.RLock()
		desired.mu.RLock()
		defer desired.mu.RUnlock()
		defer observed.mu.RUnlock()
	}

	// Fallback if callers constructed trees with mismatched fanouts.
	if desired.fanout != observed.fanout {
		dAll := desired.collectAllEntriesLocked()
		oAll := observed.collectAllEntriesLocked()
		res := DriftDiffResult{BucketsInspected: desired.fanout}
		diffSortedEntries(dAll, oAll, &res)
		return res
	}

	// Level 0: O(1) RootHash equality check skips entire tree!
	if desired.rootHash == observed.rootHash {
		return DriftDiffResult{
			BucketsSkipped:   desired.fanout,
			BucketsInspected: 0,
		}
	}

	var res DriftDiffResult
	// Level 1: Internal group node equality check skips entire 16-bucket radix groups in O(1).
	for gIdx := range desired.groups {
		startB := gIdx * merkleGroupSpan
		endB := startB + merkleGroupSpan
		if endB > desired.fanout {
			endB = desired.fanout
		}
		if desired.groups[gIdx].hash == observed.groups[gIdx].hash {
			res.BucketsSkipped += endB - startB
			continue
		}
		// Level 2: Leaf bucket equality check skips unchanged buckets in O(1).
		for bIdx := startB; bIdx < endB; bIdx++ {
			if desired.buckets[bIdx].hash == observed.buckets[bIdx].hash {
				res.BucketsSkipped++
				continue
			}
			res.BucketsInspected++
			diffSortedEntries(desired.buckets[bIdx].entries, observed.buckets[bIdx].entries, &res)
		}
	}

	sortKeySlice(res.DriftedKeys)
	sortKeySlice(res.MissingInObserved)
	sortKeySlice(res.ExtraInObserved)
	return res
}

// TriggerMerkleDiff diffs desired and observed MerkleDriftTrees and triggers reconciliation
// on the Engine ONLY for drifted, missing-in-observed, and extra-in-observed keys.
// It returns the number of triggers accepted by the Engine.
func (e *Engine) TriggerMerkleDiff(
	ctx context.Context,
	desired, observed *MerkleDriftTree,
	opts ...TriggerOption,
) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	diff := DiffMerkleTrees(desired, observed)
	if diff.InSync() {
		return 0, nil
	}

	triggered := 0
	triggerGroup := func(keys []Key, defaultReason string, attachDesiredDigest bool) error {
		for _, k := range keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			callOpts := make([]TriggerOption, 0, len(opts)+3)
			callOpts = append(callOpts, WithSource("merkle_anti_entropy"), WithReason(defaultReason))
			if attachDesiredDigest && desired != nil {
				if dig, ok := desired.GetDigest(k); ok {
					callOpts = append(callOpts, WithTriggerDesiredRevision("sha256:"+hex.EncodeToString(dig[:8])))
				}
			}
			callOpts = append(callOpts, opts...)

			receipt, err := e.Trigger(ctx, k, callOpts...)
			if err != nil {
				return err
			}
			if receipt.Accepted {
				triggered++
			}
		}
		return nil
	}

	if err := triggerGroup(diff.DriftedKeys, "merkle_drift_detected", true); err != nil {
		return triggered, err
	}
	if err := triggerGroup(diff.MissingInObserved, "merkle_missing_observed", true); err != nil {
		return triggered, err
	}
	if err := triggerGroup(diff.ExtraInObserved, "merkle_extra_observed", false); err != nil {
		return triggered, err
	}
	return triggered, nil
}
