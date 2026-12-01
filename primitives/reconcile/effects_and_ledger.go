package reconcile

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// EffectStatus describes the lifecycle state of an external side-effect operation.
type EffectStatus string

const (
	EffectStatusInFlight          EffectStatus = "in_flight"
	EffectStatusCommitted         EffectStatus = "committed"
	EffectStatusAbortedAbsent     EffectStatus = "aborted_absent"
	EffectStatusUncertain         EffectStatus = "uncertain"
	EffectStatusResolvedConfirmed EffectStatus = "resolved_confirmed"
	EffectStatusResolvedAbsent    EffectStatus = "resolved_absent"
)

// IsBlockingUncertainty reports whether this status represents an unresolved in-flight or uncertain
// operation that must block blind retries of non-idempotent side effects.
func (s EffectStatus) IsBlockingUncertainty() bool {
	return s == EffectStatusInFlight || s == EffectStatusUncertain
}

// IsConfirmedCompleted reports whether the external effect is confirmed to have taken place
// (either directly committed or resolved as confirmed during uncertainty verification).
func (s EffectStatus) IsConfirmedCompleted() bool {
	return s == EffectStatusCommitted || s == EffectStatusResolvedConfirmed
}

// EffectResolution represents the outcome of inspecting external state for an uncertain effect.
type EffectResolution string

const (
	// ResolutionConfirmedApplied means external inspection proved the side effect succeeded.
	ResolutionConfirmedApplied EffectResolution = "confirmed_applied"
	// ResolutionConfirmedAbsent means external inspection proved the side effect did NOT occur
	// and is safe to execute or retry cleanly.
	ResolutionConfirmedAbsent EffectResolution = "confirmed_absent"
	// ResolutionStillUncertain means external inspection could not yet determine the outcome.
	ResolutionStillUncertain EffectResolution = "still_uncertain"
)

// EffectIntent describes an external side effect that an attempt is about to execute.
type EffectIntent struct {
	OperationID     string            `json:"operation_id"`
	Step            string            `json:"step"`
	Description     string            `json:"description,omitempty"`
	Incarnation     string            `json:"incarnation,omitempty"`
	DesiredRevision string            `json:"desired_revision,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

// EffectRecord stores the state of a tracked external side effect for a resource Key.
type EffectRecord struct {
	Key             Key               `json:"key"`
	OperationID     string            `json:"operation_id"`
	Step            string            `json:"step"`
	Description     string            `json:"description,omitempty"`
	Incarnation     string            `json:"incarnation,omitempty"`
	DesiredRevision string            `json:"desired_revision,omitempty"`
	FencingToken    uint64            `json:"fencing_token,omitempty"`
	Status          EffectStatus      `json:"status"`
	ExternalRef     string            `json:"external_ref,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
	StartedAt       time.Time         `json:"started_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	ErrorText       string            `json:"error_text,omitempty"`
	ResolutionNote  string            `json:"resolution_note,omitempty"`
}

// Clone returns a deep copy of the EffectRecord.
func (r EffectRecord) Clone() EffectRecord {
	cp := r
	if len(r.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(r.Metadata))
		for k, v := range r.Metadata {
			cp.Metadata[k] = v
		}
	}
	return cp
}

// UncertainEffectError wraps ErrUncertainEffectPending with the blocking EffectRecord.
type UncertainEffectError struct {
	Record EffectRecord
	Cause  error
}

func (e *UncertainEffectError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s (key=%s op_id=%s step=%s): %v",
			ErrUncertainEffectPending.Error(), e.Record.Key.String(), e.Record.OperationID, e.Record.Step, e.Cause)
	}
	return fmt.Sprintf("%s (key=%s op_id=%s step=%s status=%s)",
		ErrUncertainEffectPending.Error(), e.Record.Key.String(), e.Record.OperationID, e.Record.Step, e.Record.Status)
}

func (e *UncertainEffectError) Unwrap() error {
	if e.Cause != nil {
		return errors.Join(ErrUncertainEffectPending, e.Cause)
	}
	return ErrUncertainEffectPending
}

// EffectVerifierFunc inspects external state to determine whether an uncertain effect
// took place before a crashed, timed-out, or interrupted attempt.
type EffectVerifierFunc func(ctx context.Context, key Key, effect EffectRecord) (resolution EffectResolution, externalRef string, metadata map[string]string, err error)

// EffectLedger records operation intent before external mutations and outcome confirmation
// afterward so interrupted or timed-out operations can be detected and reconciled safely.
type EffectLedger interface {
	RecordBegin(ctx context.Context, rec EffectRecord) error
	RecordUpdate(ctx context.Context, rec EffectRecord) error
	GetActiveOrUncertain(key Key) (EffectRecord, bool)
	GetCompleted(key Key, opID string) (EffectRecord, bool)
	DeleteKey(ctx context.Context, key Key) error
	Recover(ctx context.Context) ([]EffectRecord, error)
	Close() error
}

// MemoryEffectLedger is the default bounded in-memory EffectLedger requiring zero disk storage.
type MemoryEffectLedger struct {
	mu           sync.RWMutex
	maxCompleted int
	active       map[Key]EffectRecord
	completed    map[string]EffectRecord // key.String() + "\x00" + opID
	completedOrder []string
}

// NewMemoryEffectLedger constructs a bounded in-memory EffectLedger.
func NewMemoryEffectLedger(maxCompleted int) *MemoryEffectLedger {
	if maxCompleted <= 0 {
		maxCompleted = 2048
	}
	return &MemoryEffectLedger{
		maxCompleted: maxCompleted,
		active:       make(map[Key]EffectRecord),
		completed:    make(map[string]EffectRecord),
	}
}

func completedCompositeKey(key Key, opID string) string {
	return key.String() + "\x00" + strings.TrimSpace(opID)
}

// RecordBegin records an in-flight external effect. If an unresolved uncertain/in-flight
// effect already exists for the key with a different operation ID, it returns *UncertainEffectError.
func (m *MemoryEffectLedger) RecordBegin(_ context.Context, rec EffectRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.active[rec.Key]; ok && existing.Status.IsBlockingUncertainty() {
		return &UncertainEffectError{Record: existing.Clone()}
	}
	rec.Status = EffectStatusInFlight
	m.active[rec.Key] = rec.Clone()
	return nil
}

// RecordUpdate updates the status of a recorded external effect.
func (m *MemoryEffectLedger) RecordUpdate(_ context.Context, rec EffectRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	switch rec.Status {
	case EffectStatusInFlight, EffectStatusUncertain:
		m.active[rec.Key] = rec.Clone()
	case EffectStatusCommitted, EffectStatusResolvedConfirmed:
		delete(m.active, rec.Key)
		ck := completedCompositeKey(rec.Key, rec.OperationID)
		if _, exists := m.completed[ck]; !exists {
			m.completedOrder = append(m.completedOrder, ck)
		}
		m.completed[ck] = rec.Clone()
		for len(m.completedOrder) > m.maxCompleted {
			oldest := m.completedOrder[0]
			m.completedOrder = m.completedOrder[1:]
			delete(m.completed, oldest)
		}
	case EffectStatusAbortedAbsent, EffectStatusResolvedAbsent:
		delete(m.active, rec.Key)
	default:
		m.active[rec.Key] = rec.Clone()
	}
	return nil
}

// GetActiveOrUncertain returns any currently in-flight or uncertain effect for key.
func (m *MemoryEffectLedger) GetActiveOrUncertain(key Key) (EffectRecord, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.active[key]
	if !ok {
		return EffectRecord{}, false
	}
	return rec.Clone(), true
}

// GetCompleted returns a previously confirmed completed effect for (key, opID), if retained.
func (m *MemoryEffectLedger) GetCompleted(key Key, opID string) (EffectRecord, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.completed[completedCompositeKey(key, opID)]
	if !ok {
		return EffectRecord{}, false
	}
	return rec.Clone(), true
}

// DeleteKey removes all tracked effect records for key.
func (m *MemoryEffectLedger) DeleteKey(_ context.Context, key Key) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, key)
	prefix := key.String() + "\x00"
	filtered := m.completedOrder[:0]
	for _, ck := range m.completedOrder {
		if strings.HasPrefix(ck, prefix) {
			delete(m.completed, ck)
		} else {
			filtered = append(filtered, ck)
		}
	}
	m.completedOrder = filtered
	return nil
}

// Recover converts any interrupted EffectStatusInFlight records to EffectStatusUncertain
// and returns all currently uncertain records.
func (m *MemoryEffectLedger) Recover(_ context.Context) ([]EffectRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []EffectRecord
	now := time.Now().UTC()
	for k, rec := range m.active {
		if rec.Status == EffectStatusInFlight {
			rec.Status = EffectStatusUncertain
			if rec.ErrorText == "" {
				rec.ErrorText = "effect was in_flight when recovery ran; external outcome is uncertain"
			}
			rec.UpdatedAt = now
			m.active[k] = rec
		}
		if rec.Status == EffectStatusUncertain {
			out = append(out, rec.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key.String() < out[j].Key.String()
	})
	return out, nil
}

// Close is a no-op for MemoryEffectLedger.
func (m *MemoryEffectLedger) Close() error {
	return nil
}

// FileEffectLedgerOptions configures a durable FileEffectLedger.
type FileEffectLedgerOptions struct {
	Path                string
	MaxCompletedRecords int
	CompactionThreshold int
	StrictTornTail      bool
	NoSync              bool // Optional: skip per-batch fsync for ephemeral/test workloads (default false = full fsync durability)
}

type walFrame struct {
	Version int           `json:"v"`
	Seq     uint64        `json:"seq"`
	Op      string        `json:"op"` // "record", "delete_key", "snapshot"
	CRC     uint32        `json:"crc"`
	Record  *EffectRecord `json:"record,omitempty"`
	Key     *Key          `json:"key,omitempty"`
	Snap    *walSnapshot  `json:"snap,omitempty"`
}

type walSnapshot struct {
	Active    []EffectRecord `json:"active"`
	Completed []EffectRecord `json:"completed"`
}

var inProcessLedgerLocks sync.Map // map[string]struct{}

type ledgerCommitWaiter struct {
	raw  []byte
	done chan error
}

// FileEffectLedger persists operation intents and confirmations to a CRC32-verified NDJSON
// write-ahead log protected by an exclusive OS file lock (`syscall.Flock`) and leader-follower group commit.
// On process restart after a crash between RecordBegin and RecordUpdate, Recover transitions
// interrupted in_flight effects to EffectStatusUncertain so they are never blindly re-executed.
type FileEffectLedger struct {
	mu                  sync.Mutex
	path                string
	lockPath            string
	lockFile            *os.File
	file                *os.File
	seq                 uint64
	opsSinceCompact     int
	compactionThreshold int
	strictTornTail      bool
	noSync              bool
	mem                 *MemoryEffectLedger
	pendingBeginKeys    map[Key]struct{}
	syncing             bool
	waiters             []*ledgerCommitWaiter
	batchBuf            bytes.Buffer
	closed              bool
}

// OpenFileEffectLedger opens or creates a durable FileEffectLedger at opts.Path.
func OpenFileEffectLedger(opts FileEffectLedgerOptions) (*FileEffectLedger, error) {
	rawPath := strings.TrimSpace(opts.Path)
	if rawPath == "" {
		return nil, fmt.Errorf("%w: FileEffectLedger Path must not be empty", ErrInvalidConfig)
	}
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return nil, err
	}

	lockPath := absPath + ".lock"
	if _, loaded := inProcessLedgerLocks.LoadOrStore(absPath, struct{}{}); loaded {
		return nil, fmt.Errorf("%w: %s is already open in this process", ErrLedgerLocked, absPath)
	}

	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		inProcessLedgerLocks.Delete(absPath)
		return nil, err
	}
	if err := tryLockFile(lf); err != nil {
		_ = lf.Close()
		inProcessLedgerLocks.Delete(absPath)
		return nil, fmt.Errorf("%w: %s (%v)", ErrLedgerLocked, absPath, err)
	}

	compThresh := opts.CompactionThreshold
	if compThresh <= 0 {
		compThresh = 256
	}
	ledger := &FileEffectLedger{
		path:                absPath,
		lockPath:            lockPath,
		lockFile:            lf,
		compactionThreshold: compThresh,
		strictTornTail:      opts.StrictTornTail,
		noSync:              opts.NoSync,
		mem:                 NewMemoryEffectLedger(opts.MaxCompletedRecords),
		pendingBeginKeys:    make(map[Key]struct{}),
	}

	if err := ledger.replayAndOpenLocked(); err != nil {
		_ = unlockFile(lf)
		_ = lf.Close()
		inProcessLedgerLocks.Delete(absPath)
		return nil, err
	}
	return ledger, nil
}

func computeFrameCRC(op string, seq uint64, rec *EffectRecord, key *Key, snap *walSnapshot) (uint32, error) {
	payload := struct {
		V    int           `json:"v"`
		Seq  uint64        `json:"seq"`
		Op   string        `json:"op"`
		Rec  *EffectRecord `json:"record,omitempty"`
		Key  *Key          `json:"key,omitempty"`
		Snap *walSnapshot  `json:"snap,omitempty"`
	}{
		V:    1,
		Seq:  seq,
		Op:   op,
		Rec:  rec,
		Key:  key,
		Snap: snap,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	return crc32.ChecksumIEEE(raw), nil
}

func (l *FileEffectLedger) replayAndOpenLocked() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}

	rawBytes, err := io.ReadAll(f)
	if err != nil {
		_ = f.Close()
		return err
	}

	var validOffset int64
	lines := bytes.Split(rawBytes, []byte{'\n'})
	for idx, line := range lines {
		isLastLine := idx == len(lines)-1
		if len(bytes.TrimSpace(line)) == 0 {
			if !isLastLine {
				validOffset += int64(len(line) + 1)
			}
			continue
		}
		hasNewline := !isLastLine
		var frame walFrame
		if err := json.Unmarshal(line, &frame); err != nil {
			if isLastLine && !l.strictTornTail {
				// Uncommitted torn tail at EOF: truncate back to validOffset
				if terr := f.Truncate(validOffset); terr != nil {
					_ = f.Close()
					return terr
				}
				_ = f.Sync()
				break
			}
			_ = f.Close()
			return fmt.Errorf("%w: malformed frame at line %d: %v", ErrCorruptLedger, idx+1, err)
		}
		if frame.Version != 1 {
			_ = f.Close()
			return fmt.Errorf("%w: unsupported frame version %d at line %d", ErrCorruptLedger, frame.Version, idx+1)
		}
		expectedCRC, err := computeFrameCRC(frame.Op, frame.Seq, frame.Record, frame.Key, frame.Snap)
		if err != nil || expectedCRC != frame.CRC {
			if isLastLine && !hasNewline && !l.strictTornTail {
				if terr := f.Truncate(validOffset); terr != nil {
					_ = f.Close()
					return terr
				}
				_ = f.Sync()
				break
			}
			_ = f.Close()
			return fmt.Errorf("%w: CRC mismatch at line %d", ErrCorruptLedger, idx+1)
		}

		switch frame.Op {
		case "record":
			if frame.Record == nil {
				_ = f.Close()
				return fmt.Errorf("%w: missing record payload at line %d", ErrCorruptLedger, idx+1)
			}
			rec := frame.Record.Clone()
			if rec.Status == EffectStatusInFlight {
				l.mem.active[rec.Key] = rec
			} else {
				_ = l.mem.RecordUpdate(context.Background(), rec)
			}
		case "delete_key":
			if frame.Key == nil {
				_ = f.Close()
				return fmt.Errorf("%w: missing key payload at line %d", ErrCorruptLedger, idx+1)
			}
			_ = l.mem.DeleteKey(context.Background(), *frame.Key)
		case "snapshot":
			if frame.Snap == nil {
				_ = f.Close()
				return fmt.Errorf("%w: missing snapshot payload at line %d", ErrCorruptLedger, idx+1)
			}
			l.mem = NewMemoryEffectLedger(l.mem.maxCompleted)
			for _, r := range frame.Snap.Active {
				l.mem.active[r.Key] = r.Clone()
			}
			for _, r := range frame.Snap.Completed {
				_ = l.mem.RecordUpdate(context.Background(), r)
			}
		default:
			_ = f.Close()
			return fmt.Errorf("%w: unknown frame op %q at line %d", ErrCorruptLedger, frame.Op, idx+1)
		}

		if frame.Seq > l.seq {
			l.seq = frame.Seq
		}
		if hasNewline {
			validOffset += int64(len(line) + 1)
		} else {
			validOffset += int64(len(line))
		}
	}

	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return err
	}
	l.file = f
	return nil
}

func encodeWALFrameLine(op string, seq uint64, rec *EffectRecord, key *Key, snap *walSnapshot) ([]byte, error) {
	var recRaw, keyRaw, snapRaw json.RawMessage
	var err error
	if rec != nil {
		if recRaw, err = json.Marshal(rec); err != nil {
			return nil, err
		}
	}
	if key != nil {
		if keyRaw, err = json.Marshal(key); err != nil {
			return nil, err
		}
	}
	if snap != nil {
		if snapRaw, err = json.Marshal(snap); err != nil {
			return nil, err
		}
	}
	crcPayload := struct {
		V    int             `json:"v"`
		Seq  uint64          `json:"seq"`
		Op   string          `json:"op"`
		Rec  json.RawMessage `json:"record,omitempty"`
		Key  json.RawMessage `json:"key,omitempty"`
		Snap json.RawMessage `json:"snap,omitempty"`
	}{
		V:    1,
		Seq:  seq,
		Op:   op,
		Rec:  recRaw,
		Key:  keyRaw,
		Snap: snapRaw,
	}
	crcBytes, err := json.Marshal(crcPayload)
	if err != nil {
		return nil, err
	}
	crc := crc32.ChecksumIEEE(crcBytes)

	framePayload := struct {
		V    int             `json:"v"`
		Seq  uint64          `json:"seq"`
		Op   string          `json:"op"`
		CRC  uint32          `json:"crc"`
		Rec  json.RawMessage `json:"record,omitempty"`
		Key  json.RawMessage `json:"key,omitempty"`
		Snap json.RawMessage `json:"snap,omitempty"`
	}{
		V:    1,
		Seq:  seq,
		Op:   op,
		CRC:  crc,
		Rec:  recRaw,
		Key:  keyRaw,
		Snap: snapRaw,
	}
	raw, err := json.Marshal(framePayload)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func (l *FileEffectLedger) appendFrameGroupCommit(op string, rec *EffectRecord, key *Key) error {
	l.mu.Lock()
	if l.closed || l.file == nil {
		l.mu.Unlock()
		return errors.New("reconcile: file effect ledger is closed")
	}
	l.seq++
	nextSeq := l.seq
	raw, err := encodeWALFrameLine(op, nextSeq, rec, key, nil)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	w := &ledgerCommitWaiter{
		raw:  raw,
		done: make(chan error, 1),
	}
	l.waiters = append(l.waiters, w)
	if l.syncing {
		l.mu.Unlock()
		return <-w.done
	}
	l.syncing = true
	l.driveGroupCommitLocked()
	return <-w.done
}

func (l *FileEffectLedger) driveGroupCommitLocked() {
	for len(l.waiters) > 0 {
		batch := l.waiters
		l.waiters = nil

		l.batchBuf.Reset()
		for _, w := range batch {
			_, _ = l.batchBuf.Write(w.raw)
		}
		f := l.file
		noSync := l.noSync
		payload := append([]byte(nil), l.batchBuf.Bytes()...)
		l.mu.Unlock()

		var ioErr error
		if f == nil {
			ioErr = errors.New("reconcile: file effect ledger is closed")
		} else {
			if _, wErr := f.Write(payload); wErr != nil {
				ioErr = wErr
			} else if !noSync {
				ioErr = f.Sync()
			}
		}

		l.mu.Lock()
		if ioErr == nil {
			l.opsSinceCompact += len(batch)
			if l.opsSinceCompact >= l.compactionThreshold && len(l.waiters) == 0 && !l.closed {
				_ = l.compactLocked()
			}
		}
		for _, w := range batch {
			w.done <- ioErr
		}
	}
	l.syncing = false
	l.mu.Unlock()
}

func (l *FileEffectLedger) appendFrameLocked(op string, rec *EffectRecord, key *Key) error {
	if l.closed || l.file == nil {
		return errors.New("reconcile: file effect ledger is closed")
	}
	nextSeq := l.seq + 1
	raw, err := encodeWALFrameLine(op, nextSeq, rec, key, nil)
	if err != nil {
		return err
	}
	if _, err := l.file.Write(raw); err != nil {
		return err
	}
	if !l.noSync {
		if err := l.file.Sync(); err != nil {
			return err
		}
	}
	l.seq = nextSeq
	l.opsSinceCompact++
	if l.opsSinceCompact >= l.compactionThreshold {
		_ = l.compactLocked()
	}
	return nil
}

func (l *FileEffectLedger) compactLocked() error {
	l.mem.mu.RLock()
	snap := &walSnapshot{
		Active:    make([]EffectRecord, 0, len(l.mem.active)),
		Completed: make([]EffectRecord, 0, len(l.mem.completedOrder)),
	}
	for _, r := range l.mem.active {
		snap.Active = append(snap.Active, r.Clone())
	}
	for _, ck := range l.mem.completedOrder {
		if r, ok := l.mem.completed[ck]; ok {
			snap.Completed = append(snap.Completed, r.Clone())
		}
	}
	l.mem.mu.RUnlock()

	sort.Slice(snap.Active, func(i, j int) bool {
		return snap.Active[i].Key.String() < snap.Active[j].Key.String()
	})

	nextSeq := l.seq + 1
	raw, err := encodeWALFrameLine("snapshot", nextSeq, nil, nil, snap)
	if err != nil {
		return err
	}

	tmpPath := l.path + ".tmp"
	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(tf)
	if _, err := bw.Write(raw); err != nil {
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

	_ = l.file.Close()
	if err := os.Rename(tmpPath, l.path); err != nil {
		reopen, _ := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
		l.file = reopen
		return err
	}
	nf, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	l.file = nf
	l.seq = nextSeq
	l.opsSinceCompact = 0
	return nil
}

// RecordBegin persists the in-flight effect intent before the external call is made.
func (l *FileEffectLedger) RecordBegin(ctx context.Context, rec EffectRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	if existing, ok := l.mem.GetActiveOrUncertain(rec.Key); ok && existing.Status.IsBlockingUncertainty() {
		l.mu.Unlock()
		return &UncertainEffectError{Record: existing}
	}
	if _, inflight := l.pendingBeginKeys[rec.Key]; inflight {
		l.mu.Unlock()
		return &UncertainEffectError{Record: EffectRecord{Key: rec.Key, Status: EffectStatusInFlight}}
	}
	l.pendingBeginKeys[rec.Key] = struct{}{}
	l.mu.Unlock()

	defer func() {
		l.mu.Lock()
		delete(l.pendingBeginKeys, rec.Key)
		l.mu.Unlock()
	}()

	rec.Status = EffectStatusInFlight
	cp := rec.Clone()
	if err := l.appendFrameGroupCommit("record", &cp, nil); err != nil {
		return err
	}
	return l.mem.RecordBegin(ctx, cp)
}

// RecordUpdate persists the updated status of an effect.
func (l *FileEffectLedger) RecordUpdate(ctx context.Context, rec EffectRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cp := rec.Clone()
	if err := l.appendFrameGroupCommit("record", &cp, nil); err != nil {
		return err
	}
	return l.mem.RecordUpdate(ctx, cp)
}

// GetActiveOrUncertain returns any in-flight or uncertain effect for key.
func (l *FileEffectLedger) GetActiveOrUncertain(key Key) (EffectRecord, bool) {
	return l.mem.GetActiveOrUncertain(key)
}

// GetCompleted returns a previously confirmed completed effect for (key, opID).
func (l *FileEffectLedger) GetCompleted(key Key, opID string) (EffectRecord, bool) {
	return l.mem.GetCompleted(key, opID)
}

// DeleteKey removes all tracked effect records for key from memory and the WAL.
func (l *FileEffectLedger) DeleteKey(ctx context.Context, key Key) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k := key
	if err := l.appendFrameGroupCommit("delete_key", nil, &k); err != nil {
		return err
	}
	return l.mem.DeleteKey(ctx, key)
}

// Recover transitions any interrupted in_flight effects to uncertain, persists those transitions,
// and returns all currently uncertain records.
func (l *FileEffectLedger) Recover(ctx context.Context) ([]EffectRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	records, err := l.mem.Recover(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		cp := r.Clone()
		if err := l.appendFrameLocked("record", &cp, nil); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// Compact forces an immediate atomic snapshot compaction of the ledger file.
func (l *FileEffectLedger) Compact() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.compactLocked()
}

// Close flushes and closes the ledger file and releases the advisory OS file lock.
func (l *FileEffectLedger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	var errs []error
	if l.file != nil {
		if err := l.file.Sync(); err != nil {
			errs = append(errs, err)
		}
		if err := l.file.Close(); err != nil {
			errs = append(errs, err)
		}
		l.file = nil
	}
	if l.lockFile != nil {
		_ = unlockFile(l.lockFile)
		if err := l.lockFile.Close(); err != nil {
			errs = append(errs, err)
		}
		l.lockFile = nil
	}
	inProcessLedgerLocks.Delete(l.path)
	return errors.Join(errs...)
}
