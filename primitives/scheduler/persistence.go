package scheduler

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	persistedStateVersion = 1
	snapshotFileName      = "scheduler.snapshot.json"
	walFileName           = "scheduler.wal"
	lockFileName          = "scheduler.lock"
)

var (
	crc32cTable       = crc32.MakeTable(crc32.Castagnoli)
	activeDirsMu      sync.Mutex
	activeStorageDirs = make(map[string]struct{})
)

// StorageFaultInjector allows deterministic fault injection into durable storage
// operations during failure-path and crash-consistency verification.
type StorageFaultInjector struct {
	mu                 sync.Mutex
	FailNextWALWrite   bool
	FailNextWALSync    bool
	FailNextCompaction bool
	WritePartialTail   bool
}

func (fi *StorageFaultInjector) consumeWALWriteFault() bool {
	if fi == nil {
		return false
	}
	fi.mu.Lock()
	defer fi.mu.Unlock()
	if fi.FailNextWALWrite {
		fi.FailNextWALWrite = false
		return true
	}
	return false
}

func (fi *StorageFaultInjector) consumeWALSyncFault() bool {
	if fi == nil {
		return false
	}
	fi.mu.Lock()
	defer fi.mu.Unlock()
	if fi.FailNextWALSync {
		fi.FailNextWALSync = false
		return true
	}
	return false
}

func (fi *StorageFaultInjector) consumeCompactionFault() bool {
	if fi == nil {
		return false
	}
	fi.mu.Lock()
	defer fi.mu.Unlock()
	if fi.FailNextCompaction {
		fi.FailNextCompaction = false
		return true
	}
	return false
}

func (fi *StorageFaultInjector) consumePartialTailFault() bool {
	if fi == nil {
		return false
	}
	fi.mu.Lock()
	defer fi.mu.Unlock()
	if fi.WritePartialTail {
		fi.WritePartialTail = false
		return true
	}
	return false
}

type persistedScheduleRecord struct {
	Definition              Definition     `json:"definition"`
	Version                 uint64         `json:"version"`
	Status                  ScheduleStatus `json:"status"`
	Sequence                uint64         `json:"sequence"`
	NextRunAt               time.Time      `json:"next_run_at,omitempty"`
	LastNominalAt           time.Time      `json:"last_nominal_at,omitempty"`
	LastRunAt               time.Time      `json:"last_run_at,omitempty"`
	LastCompletedAt         time.Time      `json:"last_completed_at,omitempty"`
	LastDuration            time.Duration  `json:"last_duration,omitempty"`
	LastSchedulingLag       time.Duration  `json:"last_scheduling_lag,omitempty"`
	LastOutcome             AttemptOutcome `json:"last_outcome,omitempty"`
	LastError               string         `json:"last_error,omitempty"`
	ScheduledCount          int64          `json:"scheduled_count"`
	StartedCount            int64          `json:"started_count"`
	CompletedCount          int64          `json:"completed_count"`
	DispatchedCount         int64          `json:"dispatched_count"`
	FailedCount             int64          `json:"failed_count"`
	PanickedCount           int64          `json:"panicked_count"`
	CanceledCount           int64          `json:"canceled_count"`
	TimedOutCount           int64          `json:"timed_out_count"`
	RetryAttemptsCount      int64          `json:"retry_attempts_count"`
	SkippedOverlapCount     int64          `json:"skipped_overlap_count"`
	DeferredOverlapCount    int64          `json:"deferred_overlap_count"`
	CoalescedOverlapCount   int64          `json:"coalesced_overlap_count"`
	ReplacedOverlapCount    int64          `json:"replaced_overlap_count"`
	SkippedMisfireCount     int64          `json:"skipped_misfire_count"`
	CoalescedMisfireCount   int64          `json:"coalesced_misfire_count"`
	CatchUpCount            int64          `json:"catch_up_count"`
	RejectedCapacityCount   int64          `json:"rejected_capacity_count"`
	UncertainCount          int64          `json:"uncertain_count"`
	UnregisteredHandlerHits int64          `json:"unregistered_handler_hits"`
	RecentOccurrences       []Occurrence   `json:"recent_occurrences,omitempty"`
	RecentAttempts          []Attempt      `json:"recent_attempts,omitempty"`
}

type persistedInFlightAttempt struct {
	Occurrence Occurrence `json:"occurrence"`
	Attempt    Attempt    `json:"attempt"`
}

type persistedSnapshot struct {
	Version   int                                 `json:"version"`
	Checksum  uint32                              `json:"checksum"`
	CreatedAt time.Time                           `json:"created_at"`
	Schedules map[string]*persistedScheduleRecord `json:"schedules"`
	InFlight  map[string]persistedInFlightAttempt `json:"in_flight,omitempty"`
}

type persistedSnapshotPayload struct {
	Version   int                                 `json:"version"`
	CreatedAt time.Time                           `json:"created_at"`
	Schedules map[string]*persistedScheduleRecord `json:"schedules"`
	InFlight  map[string]persistedInFlightAttempt `json:"in_flight,omitempty"`
}

type walOp string

const (
	walOpUpsertSchedule walOp = "upsert_schedule"
	walOpRemoveSchedule walOp = "remove_schedule"
	walOpAttemptStart   walOp = "attempt_start"
	walOpAttemptFinish  walOp = "attempt_finish"
)

type walEntry struct {
	Version    int                       `json:"version"`
	Op         walOp                     `json:"op"`
	Timestamp  time.Time                 `json:"timestamp"`
	ScheduleID string                    `json:"schedule_id"`
	Schedule   *persistedScheduleRecord  `json:"schedule,omitempty"`
	InFlight   *persistedInFlightAttempt `json:"in_flight,omitempty"`
	AttemptID  string                    `json:"attempt_id,omitempty"`
}

type durableStore struct {
	mu                  sync.Mutex
	dir                 string
	canonicalDir        string
	lockFile            *os.File
	walFile             *os.File
	walOpsSinceCompact  int
	compactionThreshold int
	syncWrites          bool
	recoveryMode        RecoveryMode
	faults              *StorageFaultInjector
	closed              bool
}

func openDurableStore(dirOrFile string, syncWrites bool, compactionThreshold int, recoveryMode RecoveryMode, faults *StorageFaultInjector) (*durableStore, *persistedSnapshot, RecoveryReport, error) {
	clean := filepath.Clean(strings.TrimSpace(dirOrFile))
	if clean == "" || clean == "." {
		return nil, nil, RecoveryReport{}, fmt.Errorf("%w: empty durable storage path", ErrInvalidDefinition)
	}
	// Support passing either a directory path or a file path (e.g. ".../scheduler.json")
	ext := strings.ToLower(filepath.Ext(clean))
	if ext == ".json" || ext == ".wal" || ext == ".db" || ext == ".state" {
		clean = filepath.Dir(clean)
	}
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return nil, nil, RecoveryReport{}, fmt.Errorf("scheduler: mkdir storage dir %q: %w", clean, err)
	}
	absDir, err := filepath.Abs(clean)
	if err != nil {
		absDir = clean
	}
	if eval, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = eval
	}

	activeDirsMu.Lock()
	if _, busy := activeStorageDirs[absDir]; busy {
		activeDirsMu.Unlock()
		return nil, nil, RecoveryReport{}, fmt.Errorf("%w: %s", ErrStorageLocked, absDir)
	}
	lockPath := filepath.Join(absDir, lockFileName)
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		activeDirsMu.Unlock()
		return nil, nil, RecoveryReport{}, fmt.Errorf("scheduler: open lock file %q: %w", lockPath, err)
	}
	if err := tryLockFile(lf); err != nil {
		_ = lf.Close()
		activeDirsMu.Unlock()
		return nil, nil, RecoveryReport{}, fmt.Errorf("%w: %s (%v)", ErrStorageLocked, absDir, err)
	}
	activeStorageDirs[absDir] = struct{}{}
	activeDirsMu.Unlock()

	if compactionThreshold <= 0 {
		compactionThreshold = 500
	}
	if recoveryMode == "" {
		recoveryMode = RecoveryTolerateTruncatedTail
	}

	ds := &durableStore{
		dir:                 absDir,
		canonicalDir:        absDir,
		lockFile:            lf,
		compactionThreshold: compactionThreshold,
		syncWrites:          syncWrites,
		recoveryMode:        recoveryMode,
		faults:              faults,
	}

	snap, report, err := ds.recoverState()
	if err != nil {
		_ = ds.Close()
		return nil, nil, report, err
	}

	walPath := filepath.Join(absDir, walFileName)
	wf, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		_ = ds.Close()
		return nil, nil, report, fmt.Errorf("scheduler: open wal file %q: %w", walPath, err)
	}
	ds.walFile = wf
	return ds, snap, report, nil
}

func (ds *durableStore) recoverState() (*persistedSnapshot, RecoveryReport, error) {
	report := RecoveryReport{
		StorageDir: ds.dir,
	}
	state := &persistedSnapshot{
		Version:   persistedStateVersion,
		Schedules: make(map[string]*persistedScheduleRecord),
		InFlight:  make(map[string]persistedInFlightAttempt),
	}

	snapPath := filepath.Join(ds.dir, snapshotFileName)
	if raw, err := os.ReadFile(snapPath); err == nil {
		if len(bytes.TrimSpace(raw)) > 0 {
			var loaded persistedSnapshot
			if err := json.Unmarshal(raw, &loaded); err != nil {
				return nil, report, fmt.Errorf("%w: snapshot json decode failed: %v", ErrCorruptState, err)
			}
			if loaded.Version > persistedStateVersion || loaded.Version <= 0 {
				return nil, report, fmt.Errorf("%w: snapshot version %d (supported: %d)", ErrUnsupportedStateVersion, loaded.Version, persistedStateVersion)
			}
			expectedSum, err := computeSnapshotChecksum(loaded.Version, loaded.CreatedAt, loaded.Schedules, loaded.InFlight)
			if err != nil {
				return nil, report, err
			}
			if loaded.Checksum != expectedSum {
				return nil, report, fmt.Errorf("%w: snapshot checksum mismatch (got %08x, want %08x)", ErrCorruptState, loaded.Checksum, expectedSum)
			}
			if loaded.Schedules != nil {
				state.Schedules = loaded.Schedules
			}
			if loaded.InFlight != nil {
				state.InFlight = loaded.InFlight
			}
			report.SnapshotLoaded = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, report, fmt.Errorf("scheduler: read snapshot: %w", err)
	}

	walPath := filepath.Join(ds.dir, walFileName)
	rawWAL, err := os.ReadFile(walPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, report, fmt.Errorf("scheduler: read wal: %w", err)
	}

	if len(rawWAL) > 0 {
		lines := bytes.Split(rawWAL, []byte("\n"))
		validOffset := 0
		for i, line := range lines {
			lineLenWithNewline := len(line)
			if i < len(lines)-1 {
				lineLenWithNewline++
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				validOffset += lineLenWithNewline
				continue
			}

			isLastNonEmpty := true
			for j := i + 1; j < len(lines); j++ {
				if len(bytes.TrimSpace(lines[j])) > 0 {
					isLastNonEmpty = false
					break
				}
			}

			entry, decErr := decodeWALLine(trimmed)
			if decErr != nil {
				if errors.Is(decErr, ErrUnsupportedStateVersion) {
					return nil, report, decErr
				}
				if isLastNonEmpty && ds.recoveryMode == RecoveryTolerateTruncatedTail {
					// Truncate torn tail record caused by interrupted crash write
					if truncErr := os.Truncate(walPath, int64(validOffset)); truncErr != nil {
						return nil, report, fmt.Errorf("scheduler: truncate torn wal tail: %w", truncErr)
					}
					report.CorruptTailRepaired = true
					break
				}
				return nil, report, fmt.Errorf("%w: wal line %d: %v", ErrCorruptState, i+1, decErr)
			}

			applyWALEntry(state, entry)
			report.WALRecordsReplayed++
			validOffset += lineLenWithNewline
		}
	}

	return state, report, nil
}

func applyWALEntry(state *persistedSnapshot, entry walEntry) {
	switch entry.Op {
	case walOpUpsertSchedule:
		if entry.Schedule != nil && entry.ScheduleID != "" {
			state.Schedules[entry.ScheduleID] = entry.Schedule
		}
	case walOpRemoveSchedule:
		delete(state.Schedules, entry.ScheduleID)
		for k, inf := range state.InFlight {
			if inf.Attempt.ScheduleID == entry.ScheduleID {
				delete(state.InFlight, k)
			}
		}
	case walOpAttemptStart:
		if entry.InFlight != nil && entry.AttemptID != "" {
			state.InFlight[entry.AttemptID] = *entry.InFlight
		}
		if entry.Schedule != nil && entry.ScheduleID != "" {
			state.Schedules[entry.ScheduleID] = entry.Schedule
		}
	case walOpAttemptFinish:
		if entry.AttemptID != "" {
			delete(state.InFlight, entry.AttemptID)
		}
		if entry.Schedule != nil && entry.ScheduleID != "" {
			state.Schedules[entry.ScheduleID] = entry.Schedule
		}
	}
}

func encodeWALLine(entry walEntry) ([]byte, error) {
	entry.Version = persistedStateVersion
	payload, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	sum := crc32.Checksum(payload, crc32cTable)
	b64 := base64.StdEncoding.EncodeToString(payload)
	line := fmt.Sprintf("v1|%08x|%s\n", sum, b64)
	return []byte(line), nil
}

func decodeWALLine(line []byte) (walEntry, error) {
	parts := strings.SplitN(string(line), "|", 3)
	if len(parts) != 3 {
		return walEntry{}, errors.New("malformed wal frame (expected v<N>|<crc32c>|<base64>)")
	}
	if parts[0] != "v1" {
		if strings.HasPrefix(parts[0], "v") {
			if vNum, err := strconv.Atoi(parts[0][1:]); err == nil && vNum > persistedStateVersion {
				return walEntry{}, fmt.Errorf("%w: wal record version %d", ErrUnsupportedStateVersion, vNum)
			}
		}
		return walEntry{}, fmt.Errorf("invalid wal frame prefix %q", parts[0])
	}
	wantSum, err := strconv.ParseUint(parts[1], 16, 32)
	if err != nil {
		return walEntry{}, fmt.Errorf("invalid wal crc32c hex: %v", err)
	}
	payload, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return walEntry{}, fmt.Errorf("invalid wal base64 payload: %v", err)
	}
	gotSum := crc32.Checksum(payload, crc32cTable)
	if gotSum != uint32(wantSum) {
		return walEntry{}, fmt.Errorf("wal crc32c mismatch (got %08x, want %08x)", gotSum, uint32(wantSum))
	}
	var entry walEntry
	if err := json.Unmarshal(payload, &entry); err != nil {
		return walEntry{}, fmt.Errorf("invalid wal json: %v", err)
	}
	if entry.Version > persistedStateVersion || entry.Version <= 0 {
		return walEntry{}, fmt.Errorf("%w: wal payload version %d", ErrUnsupportedStateVersion, entry.Version)
	}
	return entry, nil
}

func computeSnapshotChecksum(version int, createdAt time.Time, schedules map[string]*persistedScheduleRecord, inFlight map[string]persistedInFlightAttempt) (uint32, error) {
	// Deterministic key ordering via encoding/json map sorting
	p := persistedSnapshotPayload{
		Version:   version,
		CreatedAt: createdAt.UTC(),
		Schedules: schedules,
		InFlight:  inFlight,
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return 0, err
	}
	return crc32.Checksum(raw, crc32cTable), nil
}

func (ds *durableStore) appendEntry(entry walEntry, fullState func() (map[string]*persistedScheduleRecord, map[string]persistedInFlightAttempt)) error {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.closed || ds.walFile == nil {
		return ErrSchedulerClosed
	}
	if ds.faults.consumeWALWriteFault() {
		return errors.New("scheduler: injected wal write failure")
	}

	line, err := encodeWALLine(entry)
	if err != nil {
		return err
	}
	if ds.faults.consumePartialTailFault() {
		// Write only half the line to simulate an interrupted write on crash
		half := len(line) / 2
		if half < 4 {
			half = len(line) - 1
		}
		_, _ = ds.walFile.Write(line[:half])
		_ = ds.walFile.Sync()
		return errors.New("scheduler: injected torn wal tail write")
	}

	if _, err := ds.walFile.Write(line); err != nil {
		return err
	}
	if ds.syncWrites {
		if ds.faults.consumeWALSyncFault() {
			return errors.New("scheduler: injected wal sync failure")
		}
		if err := ds.walFile.Sync(); err != nil {
			return err
		}
	}

	ds.walOpsSinceCompact++
	if ds.walOpsSinceCompact >= ds.compactionThreshold && fullState != nil {
		scheds, inflight := fullState()
		_ = ds.compactLocked(scheds, inflight)
	}
	return nil
}

func (ds *durableStore) Compact(schedules map[string]*persistedScheduleRecord, inFlight map[string]persistedInFlightAttempt) error {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.closed {
		return ErrSchedulerClosed
	}
	return ds.compactLocked(schedules, inFlight)
}

func (ds *durableStore) compactLocked(schedules map[string]*persistedScheduleRecord, inFlight map[string]persistedInFlightAttempt) error {
	if ds.faults.consumeCompactionFault() {
		return errors.New("scheduler: injected snapshot compaction failure")
	}
	createdAt := time.Now().UTC()
	sum, err := computeSnapshotChecksum(persistedStateVersion, createdAt, schedules, inFlight)
	if err != nil {
		return err
	}
	snap := persistedSnapshot{
		Version:   persistedStateVersion,
		Checksum:  sum,
		CreatedAt: createdAt,
		Schedules: schedules,
		InFlight:  inFlight,
	}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}

	tmpPath := filepath.Join(ds.dir, snapshotFileName+".tmp")
	finalPath := filepath.Join(ds.dir, snapshotFileName)

	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := tf.Write(raw); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if ds.syncWrites {
		if err := tf.Sync(); err != nil {
			_ = tf.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if ds.syncWrites {
		if dirHandle, err := os.Open(ds.dir); err == nil {
			_ = dirHandle.Sync()
			_ = dirHandle.Close()
		}
	}

	// Truncate and reset WAL now that snapshot is durably replaced
	if ds.walFile != nil {
		_ = ds.walFile.Close()
		ds.walFile = nil
	}
	walPath := filepath.Join(ds.dir, walFileName)
	wf, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if ds.syncWrites {
		_ = wf.Sync()
	}
	ds.walFile = wf
	ds.walOpsSinceCompact = 0
	return nil
}

func (ds *durableStore) Close() error {
	ds.mu.Lock()
	if ds.closed {
		ds.mu.Unlock()
		return nil
	}
	ds.closed = true
	var errs []error
	if ds.walFile != nil {
		if ds.syncWrites {
			_ = ds.walFile.Sync()
		}
		if err := ds.walFile.Close(); err != nil {
			errs = append(errs, err)
		}
		ds.walFile = nil
	}
	if ds.lockFile != nil {
		_ = unlockFile(ds.lockFile)
		if err := ds.lockFile.Close(); err != nil {
			errs = append(errs, err)
		}
		ds.lockFile = nil
	}
	canonical := ds.canonicalDir
	ds.mu.Unlock()

	if canonical != "" {
		activeDirsMu.Lock()
		delete(activeStorageDirs, canonical)
		activeDirsMu.Unlock()
	}
	return errors.Join(errs...)
}

// InspectPersistedDirectory reads and validates a durable scheduler directory
// without modifying files or acquiring the active writer lock.
func InspectPersistedDirectory(dir string) (RecoveryReport, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	ds := &durableStore{
		dir:          clean,
		recoveryMode: RecoveryStrict,
	}
	snap, report, err := ds.recoverState()
	if err != nil {
		return report, err
	}
	report.RestoredSchedules = len(snap.Schedules)
	report.UncertainExecutions = len(snap.InFlight)
	for _, inf := range snap.InFlight {
		report.UncertainScheduleIDs = append(report.UncertainScheduleIDs, inf.Attempt.ScheduleID)
	}
	sort.Strings(report.UncertainScheduleIDs)
	return report, nil
}

// ScanWALRecords streams decoded WAL entries for diagnostics without loading all into memory.
func ScanWALRecords(r io.Reader, fn func(lineNum int, op string, scheduleID string) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		trimmed := bytes.TrimSpace(scanner.Bytes())
		if len(trimmed) == 0 {
			continue
		}
		entry, err := decodeWALLine(trimmed)
		if err != nil {
			return fmt.Errorf("line %d: %w", lineNum, err)
		}
		if err := fn(lineNum, string(entry.Op), entry.ScheduleID); err != nil {
			return err
		}
	}
	return scanner.Err()
}
