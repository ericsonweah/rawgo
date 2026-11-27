package twopc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Version identifies the primitives/twopc release version.
const Version = "0.2.0"

var (
	// ErrTransactionWounded is returned when an older transaction preempts a younger lock holder or waiter.
	ErrTransactionWounded = errors.New("twopc: transaction wounded by older transaction (wound-wait)")
	// ErrUnknownTransaction is returned when Acquire is called for an unregistered transaction.
	ErrUnknownTransaction = errors.New("twopc: transaction not registered in wound-wait lock manager")
	// ErrCorruptWALRecord indicates an invalid WAL header or checksum mismatch.
	ErrCorruptWALRecord = errors.New("twopc: corrupt WAL record")
	// ErrPreCommitFailed indicates a cohort failed or timed out during Phase 2 PreCommit of 3PC.
	ErrPreCommitFailed = errors.New("twopc: one or more participants failed during 3PC pre-commit phase")
)

const (
	// StateUncertain represents a 3PC cohort that voted YES to CanCommit but has not yet received PreCommit.
	StateUncertain TxState = "UNCERTAIN"
	// StatePreCommitted represents a 3PC coordinator/cohort that completed the PreCommit barrier.
	StatePreCommitted TxState = "PRECOMMITTED"
)

// ============================================================================
// 1. Presumed-Abort 2PC with Durable Binary/JSON WAL & 1PC / Read-Only Opts
// ============================================================================

// WALFormat selects the wire serialization format for WALLogStore implementations.
type WALFormat uint8

const (
	// WALFormatBinary encodes compact "RGWL" length-prefixed records protected by IEEE CRC-32.
	WALFormatBinary WALFormat = iota
	// WALFormatJSON encodes newline-delimited JSON records protected by a CRC-32 field.
	WALFormatJSON
)

// WALRecordType classifies coordinator write-ahead log records under Presumed-Abort 2PC.
type WALRecordType uint8

const (
	WALRecordPrepared WALRecordType = 1 // Unforced in-doubt cohort record prior to commit decision
	WALRecordCommit   WALRecordType = 2 // Forced durable COMMIT decision record
	WALRecordEnd      WALRecordType = 3 // Unforced completion/forget record after Phase 2 ACKs
)

func (t WALRecordType) String() string {
	switch t {
	case WALRecordPrepared:
		return "PREPARED"
	case WALRecordCommit:
		return "COMMIT"
	case WALRecordEnd:
		return "END"
	default:
		return "UNKNOWN"
	}
}

// WALRecord represents a single coordinator WAL entry.
type WALRecord struct {
	Type         WALRecordType `json:"type"`
	TxID         string        `json:"tx_id"`
	Participants []string      `json:"participants,omitempty"`
	TimestampNS  int64         `json:"timestamp_ns"`
}

// WALLogStore abstracts durable coordinator write-ahead storage.
type WALLogStore interface {
	Append(rec WALRecord, syncForce bool) error
	ReadAll() ([]WALRecord, error)
	ForcedSyncCount() int
	TotalRecordCount() int
	Close() error
}

const walBinaryMagic uint32 = 0x5247574C // "RGWL"

func encodeBinaryWALRecord(rec WALRecord) ([]byte, error) {
	if len(rec.TxID) > 65535 || len(rec.Participants) > 65535 {
		return nil, fmt.Errorf("%w: record field exceeds uint16 limit", ErrCorruptWALRecord)
	}
	bodyLen := 1 + 8 + 2 + len(rec.TxID) + 2
	for _, p := range rec.Participants {
		if len(p) > 65535 {
			return nil, fmt.Errorf("%w: participant ID exceeds uint16 limit", ErrCorruptWALRecord)
		}
		bodyLen += 2 + len(p)
	}
	// Frame: 4B magic + 4B bodyLen + body + 4B CRC32(body)
	buf := make([]byte, 8+bodyLen+4)
	binary.BigEndian.PutUint32(buf[0:4], walBinaryMagic)
	binary.BigEndian.PutUint32(buf[4:8], uint32(bodyLen))

	off := 8
	buf[off] = byte(rec.Type)
	off++
	binary.BigEndian.PutUint64(buf[off:off+8], uint64(rec.TimestampNS))
	off += 8
	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(rec.TxID)))
	off += 2
	copy(buf[off:off+len(rec.TxID)], rec.TxID)
	off += len(rec.TxID)
	binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(rec.Participants)))
	off += 2
	for _, p := range rec.Participants {
		binary.BigEndian.PutUint16(buf[off:off+2], uint16(len(p)))
		off += 2
		copy(buf[off:off+len(p)], p)
		off += len(p)
	}
	crc := crc32.ChecksumIEEE(buf[8 : 8+bodyLen])
	binary.BigEndian.PutUint32(buf[8+bodyLen:12+bodyLen], crc)
	return buf, nil
}

func decodeBinaryWALStream(raw []byte) ([]WALRecord, error) {
	var out []WALRecord
	off := 0
	for off < len(raw) {
		// Tolerate torn/incomplete trailing record caused by sudden coordinator crash.
		if len(raw)-off < 12 {
			break
		}
		magic := binary.BigEndian.Uint32(raw[off : off+4])
		if magic != walBinaryMagic {
			return out, ErrCorruptWALRecord
		}
		bodyLen := int(binary.BigEndian.Uint32(raw[off+4 : off+8]))
		if bodyLen < 13 || off+8+bodyLen+4 > len(raw) {
			// Torn tail write during crash: ignore incomplete tail record.
			break
		}
		body := raw[off+8 : off+8+bodyLen]
		gotCRC := binary.BigEndian.Uint32(raw[off+8+bodyLen : off+12+bodyLen])
		if crc32.ChecksumIEEE(body) != gotCRC {
			// Torn/corrupted tail record: stop replay cleanly at last valid record.
			break
		}
		boff := 0
		rType := WALRecordType(body[boff])
		boff++
		ts := int64(binary.BigEndian.Uint64(body[boff : boff+8]))
		boff += 8
		txLen := int(binary.BigEndian.Uint16(body[boff : boff+2]))
		boff += 2
		if boff+txLen+2 > len(body) {
			break
		}
		txID := string(body[boff : boff+txLen])
		boff += txLen
		pCount := int(binary.BigEndian.Uint16(body[boff : boff+2]))
		boff += 2
		var parts []string
		valid := true
		for i := 0; i < pCount; i++ {
			if boff+2 > len(body) {
				valid = false
				break
			}
			pLen := int(binary.BigEndian.Uint16(body[boff : boff+2]))
			boff += 2
			if boff+pLen > len(body) {
				valid = false
				break
			}
			parts = append(parts, string(body[boff:boff+pLen]))
			boff += pLen
		}
		if !valid {
			break
		}
		out = append(out, WALRecord{
			Type:         rType,
			TxID:         txID,
			Participants: parts,
			TimestampNS:  ts,
		})
		off += 12 + bodyLen
	}
	return out, nil
}

type jsonWALEnvelope struct {
	Record WALRecord `json:"record"`
	CRC32  uint32    `json:"crc32"`
}

func encodeJSONWALRecord(rec WALRecord) ([]byte, error) {
	recBytes, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	env := jsonWALEnvelope{
		Record: rec,
		CRC32:  crc32.ChecksumIEEE(recBytes),
	}
	line, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}

func decodeJSONWALStream(raw []byte) ([]WALRecord, error) {
	var out []WALRecord
	lines := bytes.Split(raw, []byte{'\n'})
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var env jsonWALEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			// Torn tail line at crash boundary: ignore incomplete tail.
			break
		}
		recBytes, err := json.Marshal(env.Record)
		if err != nil || crc32.ChecksumIEEE(recBytes) != env.CRC32 {
			break
		}
		out = append(out, env.Record)
	}
	return out, nil
}

// MemoryWALStore is an in-memory binary or JSON WALLogStore supporting crash/torn-write simulation.
type MemoryWALStore struct {
	mu          sync.Mutex
	format      WALFormat
	buf         bytes.Buffer
	forcedSyncs int
	totalRecs   int
}

// NewMemoryWALStore creates an in-memory WAL store using WALFormatBinary or WALFormatJSON.
func NewMemoryWALStore(format WALFormat) *MemoryWALStore {
	return &MemoryWALStore{format: format}
}

// Append serializes and appends a WAL record, tracking forced fsync operations.
func (m *MemoryWALStore) Append(rec WALRecord, syncForce bool) error {
	if rec.TimestampNS == 0 {
		rec.TimestampNS = time.Now().UTC().UnixNano()
	}
	var encoded []byte
	var err error
	if m.format == WALFormatJSON {
		encoded, err = encodeJSONWALRecord(rec)
	} else {
		encoded, err = encodeBinaryWALRecord(rec)
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _ = m.buf.Write(encoded)
	m.totalRecs++
	if syncForce {
		m.forcedSyncs++
	}
	return nil
}

// ReadAll decodes all valid durable WAL records from the stream, ignoring any torn tail record.
func (m *MemoryWALStore) ReadAll() ([]WALRecord, error) {
	m.mu.Lock()
	snapshot := append([]byte(nil), m.buf.Bytes()...)
	format := m.format
	m.mu.Unlock()
	if format == WALFormatJSON {
		return decodeJSONWALStream(snapshot)
	}
	return decodeBinaryWALStream(snapshot)
}

// InjectTornTail appends raw corrupted/truncated bytes to simulate an interrupted write during power loss.
func (m *MemoryWALStore) InjectTornTail(partial []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _ = m.buf.Write(partial)
}

// Bytes returns a copy of the underlying serialized WAL byte stream.
func (m *MemoryWALStore) Bytes() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]byte(nil), m.buf.Bytes()...)
}

// ForcedSyncCount returns the number of forced WAL flushes executed.
func (m *MemoryWALStore) ForcedSyncCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.forcedSyncs
}

// TotalRecordCount returns the total number of WAL records appended (forced + unforced).
func (m *MemoryWALStore) TotalRecordCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totalRecs
}

// Close satisfies WALLogStore.
func (m *MemoryWALStore) Close() error { return nil }

// FileWALStore persists WAL records to an OS file in binary or JSON format with explicit fsync on forced writes.
type FileWALStore struct {
	mu          sync.Mutex
	path        string
	format      WALFormat
	file        *os.File
	forcedSyncs int
	totalRecs   int
}

// OpenFileWALStore opens or creates a file-backed WALLogStore.
func OpenFileWALStore(path string, format WALFormat) (*FileWALStore, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &FileWALStore{
		path:   path,
		format: format,
		file:   f,
	}, nil
}

// Append writes a serialized record to disk and calls f.Sync() iff syncForce is true.
func (s *FileWALStore) Append(rec WALRecord, syncForce bool) error {
	if rec.TimestampNS == 0 {
		rec.TimestampNS = time.Now().UTC().UnixNano()
	}
	var encoded []byte
	var err error
	if s.format == WALFormatJSON {
		encoded, err = encodeJSONWALRecord(rec)
	} else {
		encoded, err = encodeBinaryWALRecord(rec)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.file.Write(encoded); err != nil {
		return err
	}
	s.totalRecs++
	if syncForce {
		if err := s.file.Sync(); err != nil {
			return err
		}
		s.forcedSyncs++
	}
	return nil
}

// ReadAll reads the entire WAL file from offset 0 and decodes all valid records.
func (s *FileWALStore) ReadAll() ([]WALRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rf, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	defer rf.Close()
	raw, err := io.ReadAll(rf)
	if err != nil {
		return nil, err
	}
	if s.format == WALFormatJSON {
		return decodeJSONWALStream(raw)
	}
	return decodeBinaryWALStream(raw)
}

// ForcedSyncCount returns the number of forced fsync calls issued on this WAL file.
func (s *FileWALStore) ForcedSyncCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forcedSyncs
}

// TotalRecordCount returns the total number of records appended to this WAL file.
func (s *FileWALStore) TotalRecordCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalRecs
}

// Close closes the underlying OS file handle.
func (s *FileWALStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}

// VoteOutcome represents a cohort's Phase 1 Prepare response under Presumed-Abort 2PC.
type VoteOutcome uint8

const (
	// VoteNo aborts the transaction immediately; cohort performs local rollback.
	VoteNo VoteOutcome = iota
	// VoteYes indicates the cohort durably prepared and awaits Phase 2 Commit/Abort.
	VoteYes
	// VoteReadOnly indicates the cohort performed no mutations, released its locks in Phase 1, and needs no Phase 2 message.
	VoteReadOnly
)

// DurableParticipant represents a cohort resource manager supporting Presumed-Abort, Read-Only, and 1PC optimizations.
type DurableParticipant struct {
	ID             string
	Prepare        func(ctx context.Context, txID string) (VoteOutcome, error)
	Commit         func(ctx context.Context, txID string) error
	Abort          func(ctx context.Context, txID string) error
	OnePhaseCommit func(ctx context.Context, txID string) error
}

// DurableTxResult summarizes the execution and WAL optimizations of a Presumed-Abort 2PC transaction.
type DurableTxResult struct {
	TxID                 string   `json:"tx_id"`
	State                TxState  `json:"state"`
	MutatingParticipants []string `json:"mutating_participants,omitempty"`
	ReadOnlyParticipants []string `json:"read_only_participants,omitempty"`
	OnePhaseOptimized    bool     `json:"one_phase_optimized"`
	ReadOnlyOptimized    bool     `json:"read_only_optimized"`
	ForcedWALWrites      int      `json:"forced_wal_writes"`
}

// DurableCoordinatorOption configures a DurableCoordinator.
type DurableCoordinatorOption func(*DurableCoordinator)

// WithOnePhaseCommit enables or disables single-cohort 1PC fast-path execution (enabled by default).
func WithOnePhaseCommit(enabled bool) DurableCoordinatorOption {
	return func(dc *DurableCoordinator) {
		dc.enableOnePhase = enabled
	}
}

// WithUnforcedPreparedLog enables writing an unforced PREPARED cohort list record prior to the forced COMMIT record
// so post-crash recovery can proactively notify prepared cohorts to abort rather than waiting for cohort inquiry.
func WithUnforcedPreparedLog(enabled bool) DurableCoordinatorOption {
	return func(dc *DurableCoordinator) {
		dc.logPreparedUnforced = enabled
	}
}

// DurableCoordinator implements Mohan-Lindsay Presumed-Abort 2PC with Read-Only and One-Phase Commit optimizations.
type DurableCoordinator struct {
	mu                  sync.Mutex
	store               WALLogStore
	enableOnePhase      bool
	logPreparedUnforced bool
	committedDecisions  map[string]bool
	inDoubtActive       map[string][]string
}

// NewDurableCoordinator constructs a Presumed-Abort 2PC coordinator backed by store.
func NewDurableCoordinator(store WALLogStore, opts ...DurableCoordinatorOption) *DurableCoordinator {
	if store == nil {
		store = NewMemoryWALStore(WALFormatBinary)
	}
	dc := &DurableCoordinator{
		store:               store,
		enableOnePhase:      true,
		logPreparedUnforced: true,
		committedDecisions:  make(map[string]bool),
		inDoubtActive:       make(map[string][]string),
	}
	for _, opt := range opts {
		opt(dc)
	}
	return dc
}

// Execute runs Presumed-Abort 2PC (with automatic 1PC and Read-Only optimizations).
func (dc *DurableCoordinator) Execute(ctx context.Context, txID string, cohorts []DurableParticipant) (DurableTxResult, error) {
	if len(cohorts) == 0 {
		return DurableTxResult{TxID: txID, State: StateCommitted, ReadOnlyOptimized: true}, nil
	}

	// Optimization 1: Single-Cohort One-Phase Commit (1PC) — skips Phase 1 Prepare and coordinator WAL force-writes.
	if dc.enableOnePhase && len(cohorts) == 1 {
		p := cohorts[0]
		if p.OnePhaseCommit != nil {
			if err := p.OnePhaseCommit(ctx, txID); err != nil {
				return DurableTxResult{
					TxID:              txID,
					State:             StateAborted,
					OnePhaseOptimized: true,
				}, err
			}
			return DurableTxResult{
				TxID:                 txID,
				State:                StateCommitted,
				MutatingParticipants: []string{p.ID},
				OnePhaseOptimized:    true,
				ForcedWALWrites:      0,
			}, nil
		}
	}

	var mutatingCohorts []DurableParticipant
	var mutatingIDs []string
	var readOnlyIDs []string
	aborted := false
	var abortErr error

	// Phase 1: Voting (Prepare)
	for _, p := range cohorts {
		if err := ctx.Err(); err != nil {
			aborted = true
			abortErr = err
			break
		}
		vote := VoteYes
		var err error
		if p.Prepare != nil {
			vote, err = p.Prepare(ctx, txID)
		}
		if err != nil || vote == VoteNo {
			aborted = true
			if err != nil {
				abortErr = err
			} else {
				abortErr = ErrParticipantAborted
			}
			break
		}
		if vote == VoteReadOnly {
			readOnlyIDs = append(readOnlyIDs, p.ID)
		} else {
			mutatingCohorts = append(mutatingCohorts, p)
			mutatingIDs = append(mutatingIDs, p.ID)
		}
	}

	// Presumed-Abort Rollback Path:
	// Abort ONLY cohorts that voted VoteYes, write NO forced abort record to WAL, and forget txID immediately!
	if aborted {
		for i := len(mutatingCohorts) - 1; i >= 0; i-- {
			if mutatingCohorts[i].Abort != nil {
				_ = mutatingCohorts[i].Abort(ctx, txID)
			}
		}
		return DurableTxResult{
			TxID:                 txID,
			State:                StateAborted,
			MutatingParticipants: mutatingIDs,
			ReadOnlyParticipants: readOnlyIDs,
			ForcedWALWrites:      0,
		}, abortErr
	}

	// Optimization 2: 100% Read-Only Transaction — all cohorts voted VoteReadOnly!
	// Zero Phase 2 messages and zero coordinator WAL writes.
	if len(mutatingCohorts) == 0 {
		return DurableTxResult{
			TxID:                 txID,
			State:                StateCommitted,
			ReadOnlyParticipants: readOnlyIDs,
			ReadOnlyOptimized:    true,
			ForcedWALWrites:      0,
		}, nil
	}

	// Optional unforced PREPARED record (no fsync) to track in-doubt cohort membership across crashes.
	if dc.logPreparedUnforced {
		if err := dc.store.Append(WALRecord{
			Type:         WALRecordPrepared,
			TxID:         txID,
			Participants: mutatingIDs,
		}, false); err != nil {
			for i := len(mutatingCohorts) - 1; i >= 0; i-- {
				if mutatingCohorts[i].Abort != nil {
					_ = mutatingCohorts[i].Abort(ctx, txID)
				}
			}
			return DurableTxResult{TxID: txID, State: StateAborted}, err
		}
	}

	dc.mu.Lock()
	dc.inDoubtActive[txID] = mutatingIDs
	dc.mu.Unlock()

	// Durable Commit Decision Point: single forced WAL write containing ONLY mutating (VoteYes) cohorts.
	if err := dc.store.Append(WALRecord{
		Type:         WALRecordCommit,
		TxID:         txID,
		Participants: mutatingIDs,
	}, true); err != nil {
		dc.mu.Lock()
		delete(dc.inDoubtActive, txID)
		dc.mu.Unlock()
		for i := len(mutatingCohorts) - 1; i >= 0; i-- {
			if mutatingCohorts[i].Abort != nil {
				_ = mutatingCohorts[i].Abort(ctx, txID)
			}
		}
		return DurableTxResult{TxID: txID, State: StateAborted}, err
	}

	dc.mu.Lock()
	dc.committedDecisions[txID] = true
	dc.mu.Unlock()

	// Phase 2: Send Commit ONLY to VoteYes cohorts (VoteReadOnly cohorts are skipped!).
	allAcked := true
	for _, p := range mutatingCohorts {
		if p.Commit != nil {
			if err := p.Commit(ctx, txID); err != nil {
				allAcked = false
			}
		}
	}

	if allAcked {
		// Unforced END record forgets the transaction from active in-doubt state.
		_ = dc.store.Append(WALRecord{
			Type: WALRecordEnd,
			TxID: txID,
		}, false)
		dc.mu.Lock()
		delete(dc.inDoubtActive, txID)
		delete(dc.committedDecisions, txID)
		dc.mu.Unlock()
	}

	return DurableTxResult{
		TxID:                 txID,
		State:                StateCommitted,
		MutatingParticipants: mutatingIDs,
		ReadOnlyParticipants: readOnlyIDs,
		ReadOnlyOptimized:    len(readOnlyIDs) > 0,
		ForcedWALWrites:      1,
	}, nil
}

// PresumedAbortInquiry answers a cohort status inquiry for txID:
// under Presumed Abort, any transaction without an active durable COMMIT record is presumed ABORTED!
func (dc *DurableCoordinator) PresumedAbortInquiry(txID string) TxState {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.committedDecisions[txID] {
		return StateCommitted
	}
	return StateAborted
}

// InDoubtRecoveryReport summarizes crash recovery over a coordinator WALLogStore.
type InDoubtRecoveryReport struct {
	RecommittedTxIDs     []string `json:"recommitted_tx_ids"`
	PresumedAbortedTxIDs []string `json:"presumed_aborted_tx_ids"`
	AlreadyCompletedCount int     `json:"already_completed_count"`
}

// RecoverInDoubtTransactions replays store deterministically after a coordinator crash:
// - Transactions with a COMMIT record and no END record have Commit re-driven idempotently on their cohorts.
// - Transactions with only a PREPARED record and no COMMIT record are rolled back via Presumed-Abort without forced abort-log writes.
func RecoverInDoubtTransactions(
	ctx context.Context,
	store WALLogStore,
	cohortDirectory map[string]DurableParticipant,
) (InDoubtRecoveryReport, error) {
	records, err := store.ReadAll()
	if err != nil {
		return InDoubtRecoveryReport{}, err
	}

	type txRecoveryState struct {
		txID         string
		order        int
		participants []string
		hasPrepared  bool
		hasCommit    bool
		hasEnd       bool
	}

	states := make(map[string]*txRecoveryState)
	var orderSeq int
	getOrCreate := func(txID string) *txRecoveryState {
		st, ok := states[txID]
		if !ok {
			st = &txRecoveryState{txID: txID, order: orderSeq}
			orderSeq++
			states[txID] = st
		}
		return st
	}

	for _, rec := range records {
		st := getOrCreate(rec.TxID)
		switch rec.Type {
		case WALRecordPrepared:
			st.hasPrepared = true
			if len(rec.Participants) > 0 {
				st.participants = append([]string(nil), rec.Participants...)
			}
		case WALRecordCommit:
			st.hasCommit = true
			if len(rec.Participants) > 0 {
				st.participants = append([]string(nil), rec.Participants...)
			}
		case WALRecordEnd:
			st.hasEnd = true
		}
	}

	ordered := make([]*txRecoveryState, 0, len(states))
	for _, st := range states {
		ordered = append(ordered, st)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].order < ordered[j].order
	})

	var report InDoubtRecoveryReport
	for _, st := range ordered {
		if st.hasEnd {
			report.AlreadyCompletedCount++
			continue
		}
		if st.hasCommit {
			for _, pid := range st.participants {
				if p, ok := cohortDirectory[pid]; ok && p.Commit != nil {
					if err := p.Commit(ctx, st.txID); err != nil {
						return report, err
					}
				}
			}
			_ = store.Append(WALRecord{Type: WALRecordEnd, TxID: st.txID}, false)
			report.RecommittedTxIDs = append(report.RecommittedTxIDs, st.txID)
		} else if st.hasPrepared {
			// Presumed-Abort: no COMMIT record exists in WAL -> abort cohorts without forced abort WAL write!
			for i := len(st.participants) - 1; i >= 0; i-- {
				pid := st.participants[i]
				if p, ok := cohortDirectory[pid]; ok && p.Abort != nil {
					if err := p.Abort(ctx, st.txID); err != nil {
						return report, err
					}
				}
			}
			_ = store.Append(WALRecord{Type: WALRecordEnd, TxID: st.txID}, false)
			report.PresumedAbortedTxIDs = append(report.PresumedAbortedTxIDs, st.txID)
		}
	}
	return report, nil
}

// ============================================================================
// 2. Non-Blocking Three-Phase Commit (3PC — CanCommit / PreCommit / DoCommit)
// ============================================================================

// ThreePCParticipant represents a cohort in Skeen's Non-Blocking Three-Phase Commit protocol.
type ThreePCParticipant struct {
	ID        string
	CanCommit func(ctx context.Context, txID string) (bool, error)
	PreCommit func(ctx context.Context, txID string) error
	DoCommit  func(ctx context.Context, txID string) error
	Abort     func(ctx context.Context, txID string) error
}

// ThreePCResult captures the phase progression and final state of a 3PC transaction.
type ThreePCResult struct {
	TxID                 string            `json:"tx_id"`
	State                TxState           `json:"state"`
	CanCommitVotedYes    []string          `json:"can_commit_voted_yes,omitempty"`
	PreCommittedCohorts  []string          `json:"pre_committed_cohorts,omitempty"`
	CommittedCohorts     []string          `json:"committed_cohorts,omitempty"`
	CohortStates         map[string]TxState `json:"cohort_states"`
	AutonomousTerminated bool              `json:"autonomous_terminated"`
}

// ThreePCCoordinator coordinates Skeen's Non-Blocking Three-Phase Commit with per-phase timeouts
// and backup-coordinator autonomous termination on coordinator failure.
type ThreePCCoordinator struct {
	mu           sync.Mutex
	phaseTimeout time.Duration
	wal          []LogEntry
}

// NewThreePCCoordinator creates a 3PC coordinator with the specified per-phase timeout.
func NewThreePCCoordinator(phaseTimeout time.Duration) *ThreePCCoordinator {
	if phaseTimeout <= 0 {
		phaseTimeout = 2 * time.Second
	}
	return &ThreePCCoordinator{
		phaseTimeout: phaseTimeout,
	}
}

func (c *ThreePCCoordinator) logEvent(txID string, state TxState, detail string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wal = append(c.wal, LogEntry{
		TxID:      txID,
		State:     state,
		Timestamp: time.Now().UTC(),
		Detail:    detail,
	})
}

// Execute runs Phase 1 (CanCommit), Phase 2 (PreCommit), and Phase 3 (DoCommit).
func (c *ThreePCCoordinator) Execute(ctx context.Context, txID string, cohorts []ThreePCParticipant) (ThreePCResult, error) {
	res := ThreePCResult{
		TxID:         txID,
		State:        StateInitiated,
		CohortStates: make(map[string]TxState, len(cohorts)),
	}
	for _, p := range cohorts {
		res.CohortStates[p.ID] = StateInitiated
	}
	c.logEvent(txID, StateInitiated, "begin 3PC")

	// Phase 1: CanCommit?
	p1Ctx, cancel1 := context.WithTimeout(ctx, c.phaseTimeout)
	var votedYes []ThreePCParticipant
	var p1Err error
	allYes := true
	for _, p := range cohorts {
		vote := true
		var err error
		if p.CanCommit != nil {
			vote, err = p.CanCommit(p1Ctx, txID)
		}
		if err != nil || !vote {
			allYes = false
			if err != nil {
				p1Err = err
			} else {
				p1Err = ErrParticipantAborted
			}
			res.CohortStates[p.ID] = StateAborted
			break
		}
		votedYes = append(votedYes, p)
		res.CanCommitVotedYes = append(res.CanCommitVotedYes, p.ID)
		res.CohortStates[p.ID] = StateUncertain
	}
	cancel1()

	if !allYes {
		c.logEvent(txID, StateAborted, "3PC CanCommit failed; aborting uncertain cohorts")
		for i := len(votedYes) - 1; i >= 0; i-- {
			if votedYes[i].Abort != nil {
				_ = votedYes[i].Abort(context.Background(), txID)
			}
			res.CohortStates[votedYes[i].ID] = StateAborted
		}
		res.State = StateAborted
		return res, p1Err
	}

	// Phase 2: PreCommit (introduces the non-blocking buffer state!)
	c.logEvent(txID, StatePreCommitted, "all cohorts voted YES; entering PreCommit phase")
	p2Ctx, cancel2 := context.WithTimeout(ctx, c.phaseTimeout)
	var p2Err error
	allPreCommitted := true
	for _, p := range cohorts {
		if p.PreCommit != nil {
			if err := p.PreCommit(p2Ctx, txID); err != nil {
				allPreCommitted = false
				p2Err = fmt.Errorf("%w: %v", ErrPreCommitFailed, err)
				break
			}
		}
		res.PreCommittedCohorts = append(res.PreCommittedCohorts, p.ID)
		res.CohortStates[p.ID] = StatePreCommitted
	}
	cancel2()

	if !allPreCommitted {
		// Safe to abort because NO cohort can receive DoCommit until ALL cohorts ACK PreCommit!
		c.logEvent(txID, StateAborted, "3PC PreCommit interrupted; aborting all cohorts")
		for i := len(cohorts) - 1; i >= 0; i-- {
			if cohorts[i].Abort != nil {
				_ = cohorts[i].Abort(context.Background(), txID)
			}
			res.CohortStates[cohorts[i].ID] = StateAborted
		}
		res.State = StateAborted
		return res, p2Err
	}

	// Phase 3: DoCommit
	c.logEvent(txID, StateCommitted, "all cohorts pre-committed; broadcasting DoCommit")
	p3Ctx, cancel3 := context.WithTimeout(ctx, c.phaseTimeout)
	defer cancel3()
	for _, p := range cohorts {
		if p.DoCommit != nil {
			if err := p.DoCommit(p3Ctx, txID); err != nil {
				return res, err
			}
		}
		res.CommittedCohorts = append(res.CommittedCohorts, p.ID)
		res.CohortStates[p.ID] = StateCommitted
	}
	res.State = StateCommitted
	return res, nil
}

// TerminateAutonomous3PC executes Skeen's timeout-driven non-blocking termination protocol
// across surviving cohorts when the primary 3PC coordinator crashes mid-protocol:
//   - Any cohort ABORTED      -> unanimously Abort all cohorts (impossible for any cohort to have committed).
//   - Any cohort COMMITTED    -> unanimously DoCommit all cohorts.
//   - Any cohort PRECOMMITTED -> advance any UNCERTAIN cohorts through PreCommit and unanimously DoCommit
//                                (every cohort already voted YES in Phase 1).
//   - All cohorts UNCERTAIN   -> unanimously Abort all cohorts (no cohort could have committed without all ACKing PreCommit).
func TerminateAutonomous3PC(
	ctx context.Context,
	txID string,
	survivingStates map[string]TxState,
	cohorts []ThreePCParticipant,
) (ThreePCResult, error) {
	res := ThreePCResult{
		TxID:                 txID,
		CohortStates:         make(map[string]TxState, len(survivingStates)),
		AutonomousTerminated: true,
	}
	hasAborted := false
	hasCommitted := false
	hasPreCommitted := false
	for id, st := range survivingStates {
		res.CohortStates[id] = st
		switch st {
		case StateAborted, StateCompensated:
			hasAborted = true
		case StateCommitted:
			hasCommitted = true
		case StatePreCommitted:
			hasPreCommitted = true
		}
	}

	shouldCommit := !hasAborted && (hasCommitted || hasPreCommitted)
	if shouldCommit {
		// Ensure every surviving cohort passes through PreCommit before DoCommit.
		for _, p := range cohorts {
			st := res.CohortStates[p.ID]
			if st == StateCommitted {
				res.CommittedCohorts = append(res.CommittedCohorts, p.ID)
				continue
			}
			if st != StatePreCommitted && p.PreCommit != nil {
				if err := p.PreCommit(ctx, txID); err != nil {
					return res, err
				}
				res.CohortStates[p.ID] = StatePreCommitted
			}
			res.PreCommittedCohorts = append(res.PreCommittedCohorts, p.ID)
		}
		for _, p := range cohorts {
			if res.CohortStates[p.ID] != StateCommitted {
				if p.DoCommit != nil {
					if err := p.DoCommit(ctx, txID); err != nil {
						return res, err
					}
				}
				res.CohortStates[p.ID] = StateCommitted
			}
			res.CommittedCohorts = append(res.CommittedCohorts, p.ID)
		}
		res.State = StateCommitted
		return res, nil
	}

	// Otherwise all cohorts are UNCERTAIN / INITIATED or at least one cohort ABORTED -> safe autonomous ABORT!
	for i := len(cohorts) - 1; i >= 0; i-- {
		p := cohorts[i]
		if res.CohortStates[p.ID] != StateAborted {
			if p.Abort != nil {
				if err := p.Abort(ctx, txID); err != nil {
					return res, err
				}
			}
			res.CohortStates[p.ID] = StateAborted
		}
	}
	res.State = StateAborted
	return res, nil
}

// ============================================================================
// 3. Wound-Wait Distributed Deadlock Prevention Lock Manager
// ============================================================================

// LockMode specifies Shared (read) or Exclusive (write) lock access.
type LockMode uint8

const (
	// LockShared allows concurrent readers when no exclusive holder or older exclusive waiter conflicts.
	LockShared LockMode = iota
	// LockExclusive grants sole ownership of a resource.
	LockExclusive
)

type wwWaiter struct {
	txID string
	ts   uint64
	mode LockMode
	ch   chan error // buffered(1): nil = lock granted, ErrTransactionWounded = wounded
}

type wwResource struct {
	mode    LockMode
	holders map[string]LockMode // txID -> held LockMode
	waiters []*wwWaiter         // kept sorted by ascending timestamp ts (oldest first)
}

// WoundWaitStats reports operational counters of a WoundWaitLockManager.
type WoundWaitStats struct {
	ActiveTransactions int    `json:"active_transactions"`
	HeldResources      int    `json:"held_resources"`
	WaitingRequests    int    `json:"waiting_requests"`
	WoundsIssued       uint64 `json:"wounds_issued"`
}

// WoundWaitLockManager implements Rosenkrantz-Stearns-Lewis timestamp-ordered Wound-Wait
// deadlock prevention:
//   - Older requester (ts_req < ts_holder) preempts ("wounds") younger conflicting holder(s).
//   - Younger requester (ts_req > ts_holder) waits for older conflicting holder(s).
//   - Wait-for edges strictly satisfy ts(waiter) > ts(holder), guaranteeing 0 deadlock cycles!
type WoundWaitLockManager struct {
	mu           sync.Mutex
	clock        atomic.Uint64
	txTimestamps map[string]uint64          // txID -> birth timestamp (preserved across wound restarts)
	wounded      map[string]bool            // txID -> true if preempted before ReleaseAll
	txHeld       map[string]map[string]bool // txID -> set of held resourceIDs
	resources    map[string]*wwResource     // resourceID -> lock state
	woundsIssued uint64
}

// NewWoundWaitLockManager constructs a Wound-Wait deadlock-free lock manager.
func NewWoundWaitLockManager() *WoundWaitLockManager {
	return &WoundWaitLockManager{
		txTimestamps: make(map[string]uint64),
		wounded:      make(map[string]bool),
		txHeld:       make(map[string]map[string]bool),
		resources:    make(map[string]*wwResource),
	}
}

// BeginTx registers txID with a fresh strictly monotonic timestamp (or clears wounded status
// while preserving an existing birth timestamp if BeginTxWithTimestamp / RestartTx is used).
func (m *WoundWaitLockManager) BeginTx(txID string) uint64 {
	ts := m.clock.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.txTimestamps[txID]; ok {
		delete(m.wounded, txID)
		return existing
	}
	m.txTimestamps[txID] = ts
	delete(m.wounded, txID)
	return ts
}

// RestartTx clears the wounded flag of txID after rollback while preserving its original birth timestamp
// to guarantee starvation freedom.
func (m *WoundWaitLockManager) RestartTx(txID string, originalTS uint64) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if originalTS == 0 {
		if existing, ok := m.txTimestamps[txID]; ok {
			originalTS = existing
		} else {
			originalTS = m.clock.Add(1)
		}
	}
	m.txTimestamps[txID] = originalTS
	delete(m.wounded, txID)
	return originalTS
}

func locksConflict(reqMode LockMode, res *wwResource, reqTx string) bool {
	if len(res.holders) == 0 {
		return false
	}
	if reqMode == LockShared {
		for hTx, hMode := range res.holders {
			if hTx != reqTx && hMode == LockExclusive {
				return true
			}
		}
		return false
	}
	// reqMode == LockExclusive: conflicts with any holder other than reqTx itself.
	for hTx := range res.holders {
		if hTx != reqTx {
			return true
		}
	}
	return false
}

// Acquire acquires resourceID in LockShared or LockExclusive mode under Wound-Wait rules.
func (m *WoundWaitLockManager) Acquire(ctx context.Context, txID, resourceID string, mode LockMode) error {
	m.mu.Lock()
	reqTS, ok := m.txTimestamps[txID]
	if !ok {
		m.mu.Unlock()
		return ErrUnknownTransaction
	}
	if m.wounded[txID] {
		m.mu.Unlock()
		return ErrTransactionWounded
	}

	res := m.getOrCreateResourceLocked(resourceID)

	// Re-entrant check: already holds sufficient lock mode.
	if curMode, held := res.holders[txID]; held {
		if curMode == LockExclusive || mode == LockShared {
			m.mu.Unlock()
			return nil
		}
	}

	// Identify conflicting holders and wound any that are YOUNGER (ts_holder > reqTS).
	// Suppress premature promotion on resourceID until txID has either claimed the lock or enqueued,
	// and loop until zero conflicting holders are younger than reqTS.
	for locksConflict(mode, res, txID) {
		woundedAny := false
		for hTx := range res.holders {
			if hTx == txID {
				continue
			}
			if m.txTimestamps[hTx] > reqTS {
				m.woundTransactionSkipPromoteLocked(hTx, resourceID)
				// Re-fetch res in case releaseHeldLocks cleaned up an empty entry.
				res = m.getOrCreateResourceLocked(resourceID)
				woundedAny = true
				break
			}
		}
		if !woundedAny {
			break
		}
	}

	// Can reqTx be granted immediately now?
	if !locksConflict(mode, res, txID) && !m.hasOlderConflictingWaiterLocked(res, reqTS, mode) {
		m.grantLocked(txID, resourceID, res, mode)
		m.promoteWaitersLocked(resourceID, res)
		m.mu.Unlock()
		return nil
	}

	// Remaining conflicting holders (or older conflicting waiters) are strictly OLDER than txID (ts < reqTS).
	// Under Wound-Wait, younger txID WAITS for older transactions!
	w := &wwWaiter{
		txID: txID,
		ts:   reqTS,
		mode: mode,
		ch:   make(chan error, 1),
	}
	m.enqueueWaiterLocked(res, w)
	m.promoteWaitersLocked(resourceID, res)
	m.mu.Unlock()

	select {
	case err := <-w.ch:
		return err
	case <-ctx.Done():
		m.mu.Lock()
		m.removeWaiterLocked(res, w)
		m.promoteWaitersLocked(resourceID, res)
		m.mu.Unlock()
		return ctx.Err()
	}
}

func (m *WoundWaitLockManager) getOrCreateResourceLocked(resourceID string) *wwResource {
	res, ok := m.resources[resourceID]
	if !ok {
		res = &wwResource{
			holders: make(map[string]LockMode),
		}
		m.resources[resourceID] = res
	}
	return res
}

func (m *WoundWaitLockManager) hasOlderConflictingWaiterLocked(res *wwResource, reqTS uint64, reqMode LockMode) bool {
	for _, w := range res.waiters {
		if w.ts >= reqTS {
			break
		}
		if reqMode == LockExclusive || w.mode == LockExclusive {
			return true
		}
	}
	return false
}

func (m *WoundWaitLockManager) enqueueWaiterLocked(res *wwResource, w *wwWaiter) {
	idx := sort.Search(len(res.waiters), func(i int) bool {
		return res.waiters[i].ts > w.ts
	})
	res.waiters = append(res.waiters, nil)
	copy(res.waiters[idx+1:], res.waiters[idx:])
	res.waiters[idx] = w
}

func (m *WoundWaitLockManager) removeWaiterLocked(res *wwResource, target *wwWaiter) {
	for i, w := range res.waiters {
		if w == target {
			res.waiters = append(res.waiters[:i], res.waiters[i+1:]...)
			return
		}
	}
}

func (m *WoundWaitLockManager) grantLocked(txID, resourceID string, res *wwResource, mode LockMode) {
	if prev, held := res.holders[txID]; !held || mode == LockExclusive || prev == LockShared {
		if prev == LockExclusive {
			mode = LockExclusive
		}
		res.holders[txID] = mode
	}
	res.mode = LockShared
	for _, hm := range res.holders {
		if hm == LockExclusive {
			res.mode = LockExclusive
			break
		}
	}
	if m.txHeld[txID] == nil {
		m.txHeld[txID] = make(map[string]bool)
	}
	m.txHeld[txID][resourceID] = true
}

func (m *WoundWaitLockManager) woundTransactionLocked(victimTx string) {
	m.woundTransactionSkipPromoteLocked(victimTx, "")
}

func (m *WoundWaitLockManager) woundTransactionSkipPromoteLocked(victimTx string, skipResID string) {
	if m.wounded[victimTx] {
		return
	}
	m.wounded[victimTx] = true
	m.woundsIssued++

	// Wake and remove victim from any wait queues it is currently blocked on.
	for resID, res := range m.resources {
		changed := false
		filtered := res.waiters[:0]
		for _, w := range res.waiters {
			if w.txID == victimTx {
				select {
				case w.ch <- ErrTransactionWounded:
				default:
				}
				changed = true
			} else {
				filtered = append(filtered, w)
			}
		}
		res.waiters = filtered
		if changed && resID != skipResID {
			m.promoteWaitersLocked(resID, res)
		}
	}

	// Release all locks currently held by victim and promote eligible waiters (except on skipResID).
	m.releaseHeldLocksSkipPromoteLocked(victimTx, skipResID)
}

func (m *WoundWaitLockManager) releaseHeldLocksLocked(txID string) {
	m.releaseHeldLocksSkipPromoteLocked(txID, "")
}

func (m *WoundWaitLockManager) releaseHeldLocksSkipPromoteLocked(txID string, skipResID string) {
	heldSet := m.txHeld[txID]
	delete(m.txHeld, txID)
	for resID := range heldSet {
		res, ok := m.resources[resID]
		if !ok {
			continue
		}
		delete(res.holders, txID)
		if resID != skipResID {
			m.promoteWaitersLocked(resID, res)
			if len(res.holders) == 0 && len(res.waiters) == 0 {
				delete(m.resources, resID)
			}
		}
	}
}

func (m *WoundWaitLockManager) promoteWaitersLocked(resID string, res *wwResource) {
	for len(res.waiters) > 0 {
		head := res.waiters[0]
		if m.wounded[head.txID] {
			res.waiters = res.waiters[1:]
			continue
		}
		if locksConflict(head.mode, res, head.txID) {
			// Check whether oldest waiter is OLDER than any current holder (can happen on lock upgrade or multi-resource release):
			var youngerHolders []string
			for hTx := range res.holders {
				if hTx != head.txID && m.txTimestamps[hTx] > head.ts {
					youngerHolders = append(youngerHolders, hTx)
				}
			}
			for _, yh := range youngerHolders {
				m.woundTransactionSkipPromoteLocked(yh, resID)
			}
			if locksConflict(head.mode, res, head.txID) {
				break
			}
		}
		res.waiters = res.waiters[1:]
		m.grantLocked(head.txID, resID, res, head.mode)
		select {
		case head.ch <- nil:
		default:
		}
		// If we just granted an exclusive lock, no subsequent waiter can also be granted now.
		if head.mode == LockExclusive {
			break
		}
	}
}

// ReleaseAll releases all locks held by txID (on commit or abort) and removes txID if completed.
// Pass keepTimestamp=true when rolling back to restart after a wound; false when committed/finished.
func (m *WoundWaitLockManager) ReleaseAll(txID string, keepTimestamp ...bool) {
	retain := len(keepTimestamp) > 0 && keepTimestamp[0]
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseHeldLocksLocked(txID)
	for resID, res := range m.resources {
		filtered := res.waiters[:0]
		removed := false
		for _, w := range res.waiters {
			if w.txID == txID {
				removed = true
			} else {
				filtered = append(filtered, w)
			}
		}
		res.waiters = filtered
		if removed {
			m.promoteWaitersLocked(resID, res)
		}
	}
	delete(m.wounded, txID)
	if !retain {
		delete(m.txTimestamps, txID)
	}
}

// VerifyDeadlockFreeInvariant inspects all live wait-for edges (waiter -> holder) and verifies:
//  1. Every wait-for edge satisfies ts(waiter) > ts(holder) (strict timestamp monotonicity).
//  2. The directed wait-for graph contains zero cycles.
func (m *WoundWaitLockManager) VerifyDeadlockFreeInvariant() (ok bool, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	adj := make(map[string]map[string]bool)
	for resID, res := range m.resources {
		for _, w := range res.waiters {
			for hTx, hMode := range res.holders {
				if hTx == w.txID {
					continue
				}
				if w.mode == LockExclusive || hMode == LockExclusive {
					hTS := m.txTimestamps[hTx]
					if w.ts <= hTS {
						return false, fmt.Sprintf("monotonicity violated on %s: waiter %s(ts=%d) <= holder %s(ts=%d)",
							resID, w.txID, w.ts, hTx, hTS)
					}
					if adj[w.txID] == nil {
						adj[w.txID] = make(map[string]bool)
					}
					adj[w.txID][hTx] = true
				}
			}
		}
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := make(map[string]int)
	var dfs func(u string) bool
	dfs = func(u string) bool {
		color[u] = visiting
		for v := range adj[u] {
			if color[v] == visiting {
				return true
			}
			if color[v] == unvisited && dfs(v) {
				return true
			}
		}
		color[u] = visited
		return false
	}
	for u := range adj {
		if color[u] == unvisited && dfs(u) {
			return false, "cycle detected in wait-for graph"
		}
	}
	return true, ""
}

// Stats returns a snapshot of current locks, waiters, and wounds issued.
func (m *WoundWaitLockManager) Stats() WoundWaitStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	waiting := 0
	for _, r := range m.resources {
		waiting += len(r.waiters)
	}
	return WoundWaitStats{
		ActiveTransactions: len(m.txTimestamps),
		HeldResources:      len(m.resources),
		WaitingRequests:    waiting,
		WoundsIssued:       m.woundsIssued,
	}
}
