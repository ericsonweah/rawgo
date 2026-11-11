package journal

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var activeJournalDirs sync.Map // map[string]int (canonical dir -> pid)

// Options configures a Journal instance opened via Open.
type Options struct {
	// DurabilityPolicy sets the persistence guarantee for Append and AppendBatch.
	// Defaults to DurabilitySyncEveryAppend (safe synchronous durability).
	DurabilityPolicy DurabilityPolicy

	// BatchSyncMaxDelay is the coalescing window when DurabilityPolicy is DurabilitySyncBatch.
	// Defaults to 2ms when DurabilitySyncBatch is selected.
	BatchSyncMaxDelay time.Duration
	// BatchSyncMaxRecords is the maximum number of records coalesced before an immediate sync in DurabilitySyncBatch.
	BatchSyncMaxRecords int
	// BatchSyncMaxBytes is the maximum framed bytes coalesced before an immediate sync in DurabilitySyncBatch.
	BatchSyncMaxBytes int

	// AutoSyncInterval optionally starts a periodic background sync ticker when > 0
	// (useful with DurabilitySyncOnDemand). When <= 0 (default), no background goroutines are started.
	AutoSyncInterval time.Duration

	// MaxRecordBytes bounds a single Entry.Payload size. Defaults to DefaultMaxRecordBytes (4 MiB).
	MaxRecordBytes int
	// MaxBatchRecords bounds the number of entries in a single AppendBatch call. Defaults to DefaultMaxBatchRecords (1024).
	MaxBatchRecords int
	// MaxBatchBytes bounds the total framed byte size of a single AppendBatch call. Defaults to DefaultMaxBatchBytes (16 MiB).
	MaxBatchBytes int
	// MaxKeyBytes bounds Entry.Key length. Defaults to DefaultMaxKeyBytes (4 KiB).
	MaxKeyBytes int
	// MaxKindBytes bounds Entry.Kind length. Defaults to DefaultMaxKindBytes (256 bytes).
	MaxKindBytes int
	// MaxHeadersBytes bounds encoded Entry.Headers length. Defaults to DefaultMaxHeadersBytes (16 KiB).
	MaxHeadersBytes int
	// MaxHeaderCount bounds the number of keys in Entry.Headers. Defaults to DefaultMaxHeaderCount (64).
	MaxHeaderCount int

	// MaxSegmentBytes triggers automatic segment rotation when an append would cause the active segment
	// (already containing >= 1 record) to exceed this size. Defaults to DefaultMaxSegmentBytes (16 MiB).
	MaxSegmentBytes int64
	// MaxSegmentRecords triggers automatic segment rotation when the active segment reaches this record count (0 = unlimited).
	MaxSegmentRecords int
	// MaxTotalBytes caps total journal bytes across all segments on disk (0 = unlimited).
	// When reached, AutoRetention is attempted if configured; otherwise Append returns ErrStorageLimitReached.
	MaxTotalBytes int64
	// AutoRetention optionally reclaims old sealed segments automatically upon segment rotation or storage pressure.
	AutoRetention *RetentionPolicy

	// AdmissionPolicy governs behavior when MaxPendingWrites or MaxPendingBytes is reached.
	// Defaults to AdmissionBlockWithContext.
	AdmissionPolicy AdmissionPolicy
	// MaxPendingWrites bounds concurrent in-flight Append/AppendBatch calls. Defaults to DefaultMaxPendingWrites (256).
	MaxPendingWrites int
	// MaxPendingBytes bounds concurrent in-flight write bytes. Defaults to DefaultMaxPendingBytes (32 MiB).
	MaxPendingBytes int64

	// MaxOpenSegmentFiles bounds the number of cached read file descriptors for sealed segments.
	// Defaults to DefaultMaxOpenSegmentFiles (16).
	MaxOpenSegmentFiles int

	// StrictRejectIncompleteTail causes Open to fail with ErrIncompleteTail if the active segment
	// ends with an uncommitted torn frame or incomplete atomic batch, rather than auto-truncating the uncommitted tail.
	StrictRejectIncompleteTail bool

	// Observer receives operational lifecycle and error events (without payloads or secrets).
	Observer ObserverFunc
	// FaultInjector enables deterministic fault injection in tests.
	FaultInjector FaultInjector
}

func normalizeOptions(opts Options) (Options, error) {
	switch opts.DurabilityPolicy {
	case "", DurabilitySyncEveryAppend:
		opts.DurabilityPolicy = DurabilitySyncEveryAppend
	case DurabilitySyncBatch, DurabilitySyncOnDemand:
	default:
		return opts, fmt.Errorf("%w: unsupported DurabilityPolicy %q", ErrInvalidArgument, opts.DurabilityPolicy)
	}

	switch opts.AdmissionPolicy {
	case "", AdmissionBlockWithContext:
		opts.AdmissionPolicy = AdmissionBlockWithContext
	case AdmissionRejectImmediate:
	default:
		return opts, fmt.Errorf("%w: unsupported AdmissionPolicy %q", ErrInvalidArgument, opts.AdmissionPolicy)
	}

	if opts.BatchSyncMaxDelay <= 0 {
		opts.BatchSyncMaxDelay = 2 * time.Millisecond
	}
	if opts.BatchSyncMaxRecords <= 0 {
		opts.BatchSyncMaxRecords = 64
	}
	if opts.BatchSyncMaxBytes <= 0 {
		opts.BatchSyncMaxBytes = 1024 * 1024
	}
	if opts.MaxRecordBytes <= 0 {
		opts.MaxRecordBytes = DefaultMaxRecordBytes
	}
	if opts.MaxBatchRecords <= 0 {
		opts.MaxBatchRecords = DefaultMaxBatchRecords
	}
	if opts.MaxBatchBytes <= 0 {
		opts.MaxBatchBytes = DefaultMaxBatchBytes
	}
	if opts.MaxKeyBytes <= 0 {
		opts.MaxKeyBytes = DefaultMaxKeyBytes
	}
	if opts.MaxKindBytes <= 0 {
		opts.MaxKindBytes = DefaultMaxKindBytes
	}
	if opts.MaxHeadersBytes <= 0 {
		opts.MaxHeadersBytes = DefaultMaxHeadersBytes
	}
	if opts.MaxHeaderCount <= 0 {
		opts.MaxHeaderCount = DefaultMaxHeaderCount
	}
	if opts.MaxSegmentBytes <= 0 {
		opts.MaxSegmentBytes = DefaultMaxSegmentBytes
	}
	if opts.MaxPendingWrites <= 0 {
		opts.MaxPendingWrites = DefaultMaxPendingWrites
	}
	if opts.MaxPendingBytes <= 0 {
		opts.MaxPendingBytes = DefaultMaxPendingBytes
	}
	if opts.MaxOpenSegmentFiles <= 0 {
		opts.MaxOpenSegmentFiles = DefaultMaxOpenSegmentFiles
	}
	return opts, nil
}

type segmentState struct {
	id          uint64
	baseSeq     uint64
	lastSeq     uint64
	recordCount int
	byteSize    int64
	firstTime   time.Time
	lastTime    time.Time
	sealed      bool
	index       []indexEntry
}

func (s *segmentState) manifestEntry() segmentManifestEntry {
	return segmentManifestEntry{
		SegmentID:    s.id,
		BaseSeq:      s.baseSeq,
		LastSeq:      s.lastSeq,
		RecordCount:  s.recordCount,
		ByteSize:     s.byteSize,
		FirstTimeUTC: s.firstTime,
		LastTimeUTC:  s.lastTime,
		Sealed:       s.sealed,
	}
}

type preparedEntry struct {
	kind       string
	key        []byte
	headersRaw []byte
	payload    []byte
	timestamp  time.Time
	framedSize int
}

type writeRequest struct {
	ctx        context.Context
	isBatch    bool
	entries    []preparedEntry
	totalBytes int64

	assigned    atomic.Bool
	batchID     uint64
	firstSeq    uint64
	lastSeq     uint64
	segID       uint64
	firstOffset int64
	firstCRC    uint32
	durable     atomic.Bool
	durableSeq  atomic.Uint64
	err         error
	done        chan struct{}
}

type groupCommitBatch struct {
	reqs []*writeRequest
	done chan struct{}
}

// Journal is a durable, segmented append-and-replay record log with single-writer ownership
// and concurrent reader support.
type Journal struct {
	dir          string
	segmentsDir  string
	canonicalDir string
	opts         Options
	lockFile     *os.File

	// State mutex protecting segment metadata, watermarks, checkpoints, and reader pins.
	mu              sync.RWMutex
	segments        []*segmentState
	activeSeg       *segmentState
	activeFile      *os.File
	activeIdxFile   *os.File
	minRetainedSeq  uint64
	firstSeq        uint64
	acceptedSeq     uint64
	visibleSeq      uint64
	durableSeq      uint64
	nextBatchID     uint64
	checkpoints     map[string]Checkpoint
	lastRecovery    RecoveryReport

	// Write pipeline & group-commit coordination.
	commitMu         sync.Mutex
	queueMu          sync.Mutex
	pendingBatch     *groupCommitBatch
	admissionCond    *sync.Cond
	inFlightWrites   int
	inFlightBytes    int64
	admissionClosed  atomic.Bool
	unhealthy        atomic.Bool
	closed           atomic.Bool

	// Read handle cache & active reader pins.
	handlePool *segmentHandlePool
	pinMu      sync.Mutex
	nextPinID  uint64
	readerPins map[uint64]uint64 // pinID -> floorSeq

	// Live followers woken when visibleSeq or durableSeq advances.
	followMu  sync.Mutex
	followers map[uint64]*Follower
	nextSubID uint64

	// Optional background auto-sync worker.
	bgStopCh chan struct{}
	bgWG     sync.WaitGroup

	// Fault injection & observer hooks.
	hookMu        sync.RWMutex
	faultInjector FaultInjector
	observer      ObserverFunc

	// Atomic telemetry counters.
	statsRecordsAppended      atomic.Int64
	statsBatchesAppended      atomic.Int64
	statsBytesAppended        atomic.Int64
	statsRecordsRead          atomic.Int64
	statsSyncCalls            atomic.Int64
	statsDirSyncCalls         atomic.Int64
	statsSyncFailures         atomic.Int64
	statsWriteNanos           atomic.Int64
	statsSyncNanos            atomic.Int64
	statsGroupCommitBatches   atomic.Int64
	statsGroupCommitCoalesced atomic.Int64
	statsCapacityRejections   atomic.Int64
	statsSegmentsRotated      atomic.Int64
	statsSegmentsReclaimed    atomic.Int64
	statsBytesReclaimed       atomic.Int64
	statsCorruptionErrors     atomic.Int64
	statsUncertainCommits     atomic.Int64
}

// Open opens or initializes a durable Journal rooted at dir, acquiring the single-writer
// lock and recovering committed segments, derived indexes, and checkpoints from disk.
//
// No background goroutines are started unless opts.AutoSyncInterval > 0 is explicitly set.
func Open(dir string, opts ...Options) (*Journal, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return nil, fmt.Errorf("%w: journal directory path cannot be empty", ErrInvalidArgument)
	}
	cleanDir = filepath.Clean(cleanDir)

	var rawOpts Options
	if len(opts) > 0 {
		rawOpts = opts[0]
	}
	normOpts, err := normalizeOptions(rawOpts)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("journal: create directory %q: %w", cleanDir, err)
	}
	segDir := filepath.Join(cleanDir, "segments")
	if err := os.MkdirAll(segDir, 0o700); err != nil {
		return nil, fmt.Errorf("journal: create segments directory %q: %w", segDir, err)
	}

	j := &Journal{
		dir:           cleanDir,
		segmentsDir:   segDir,
		opts:          normOpts,
		checkpoints:   make(map[string]Checkpoint),
		readerPins:    make(map[uint64]uint64),
		followers:     make(map[uint64]*Follower),
		faultInjector: normOpts.FaultInjector,
		observer:      normOpts.Observer,
	}
	j.admissionCond = sync.NewCond(&j.queueMu)
	j.handlePool = newSegmentHandlePool(normOpts.MaxOpenSegmentFiles)

	if err := j.acquireLock(); err != nil {
		return nil, err
	}

	if err := j.recoverFromDisk(); err != nil {
		_ = j.handlePool.closeAll()
		j.releaseLock()
		return nil, err
	}

	if normOpts.AutoSyncInterval > 0 {
		j.bgStopCh = make(chan struct{})
		j.bgWG.Add(1)
		go j.runAutoSyncLoop(normOpts.AutoSyncInterval, j.bgStopCh)
	}

	j.emitEvent(JournalEvent{
		Type:      "journal.opened",
		Timestamp: time.Now().UTC(),
		Seq:       j.durableSeq,
		SegmentID: j.activeSegmentIDLocked(),
	})

	return j, nil
}

func (j *Journal) acquireLock() error {
	canonical := j.dir
	if abs, err := filepath.Abs(canonical); err == nil {
		canonical = abs
	}
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = resolved
	}
	if holderPID, loaded := activeJournalDirs.LoadOrStore(canonical, os.Getpid()); loaded {
		return fmt.Errorf("%w: %q is already open in-process (pid=%v)", ErrJournalLocked, j.dir, holderPID)
	}
	j.canonicalDir = canonical

	lockPath := filepath.Join(j.dir, "journal.lock")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		activeJournalDirs.Delete(canonical)
		j.canonicalDir = ""
		return fmt.Errorf("journal: open lock file %q: %w", lockPath, err)
	}
	if err := tryLockFile(lf); err != nil {
		holderRaw, _ := os.ReadFile(lockPath)
		_ = lf.Close()
		activeJournalDirs.Delete(canonical)
		j.canonicalDir = ""
		holderInfo := strings.TrimSpace(string(holderRaw))
		if holderInfo == "" {
			holderInfo = err.Error()
		}
		return fmt.Errorf("%w: %q (%s)", ErrJournalLocked, j.dir, holderInfo)
	}
	_ = lf.Truncate(0)
	_, _ = lf.Seek(0, io.SeekStart)
	_, _ = fmt.Fprintf(lf, "pid=%d opened_at=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
	_ = lf.Sync()
	j.lockFile = lf
	return nil
}

func (j *Journal) releaseLock() {
	if j.lockFile != nil {
		_ = unlockFile(j.lockFile)
		_ = j.lockFile.Close()
		j.lockFile = nil
	}
	if j.canonicalDir != "" {
		activeJournalDirs.Delete(j.canonicalDir)
		j.canonicalDir = ""
	}
}

func (j *Journal) activeSegmentIDLocked() uint64 {
	if j.activeSeg != nil {
		return j.activeSeg.id
	}
	return 0
}

func (j *Journal) limits() frameLimits {
	return frameLimits{
		maxRecordBytes:  j.opts.MaxRecordBytes,
		maxKeyBytes:     j.opts.MaxKeyBytes,
		maxKindBytes:    j.opts.MaxKindBytes,
		maxHeadersBytes: j.opts.MaxHeadersBytes,
		maxHeaderCount:  j.opts.MaxHeaderCount,
	}
}

// SetFaultInjector installs or clears a deterministic FaultInjector for testing.
func (j *Journal) SetFaultInjector(fn FaultInjector) {
	j.hookMu.Lock()
	j.faultInjector = fn
	j.hookMu.Unlock()
}

// SetObserver installs or clears the operational ObserverFunc callback.
func (j *Journal) SetObserver(fn ObserverFunc) {
	j.hookMu.Lock()
	j.observer = fn
	j.hookMu.Unlock()
}

func (j *Journal) injectFault(op FaultOp, segID, seq uint64) error {
	j.hookMu.RLock()
	fn := j.faultInjector
	j.hookMu.RUnlock()
	if fn != nil {
		return fn(op, segID, seq)
	}
	return nil
}

func (j *Journal) emitEvent(ev JournalEvent) {
	j.hookMu.RLock()
	obs := j.observer
	j.hookMu.RUnlock()
	if obs != nil {
		if ev.Err != nil && ev.ErrorText == "" {
			ev.ErrorText = ev.Err.Error()
		}
		obs(ev)
	}
}

// Watermarks returns a point-in-time snapshot of the journal's sequence boundaries.
func (j *Journal) Watermarks() Watermarks {
	j.mu.RLock()
	defer j.mu.RUnlock()
	var activeID uint64
	if j.activeSeg != nil {
		activeID = j.activeSeg.id
	}
	return Watermarks{
		FirstSeq:        j.firstSeq,
		AcceptedSeq:     j.acceptedSeq,
		VisibleSeq:      j.visibleSeq,
		DurableSeq:      j.durableSeq,
		NextSeq:         j.acceptedSeq + 1,
		ActiveSegmentID: activeID,
	}
}

// DurableSeq returns the highest sequence number confirmed by a successful file.Sync().
func (j *Journal) DurableSeq() uint64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.durableSeq
}

// VisibleSeq returns the highest sequence number currently visible to default readers.
func (j *Journal) VisibleSeq() uint64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.visibleSeq
}

// AcceptedSeq returns the highest sequence number written to the active segment file descriptor.
func (j *Journal) AcceptedSeq() uint64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.acceptedSeq
}

// Stats returns a point-in-time snapshot of operational and recovery metrics.
func (j *Journal) Stats() JournalStats {
	j.mu.RLock()
	var totalBytes, activeBytes int64
	for _, seg := range j.segments {
		totalBytes += seg.byteSize
	}
	if j.activeSeg != nil {
		activeBytes = j.activeSeg.byteSize
	}
	segCount := len(j.segments)
	activeID := j.activeSegmentIDLocked()
	firstSeq := j.firstSeq
	acceptedSeq := j.acceptedSeq
	visibleSeq := j.visibleSeq
	durableSeq := j.durableSeq
	recReport := j.lastRecovery
	j.mu.RUnlock()

	j.queueMu.Lock()
	pendingW := j.inFlightWrites
	pendingB := j.inFlightBytes
	j.queueMu.Unlock()

	j.pinMu.Lock()
	activeReaders := len(j.readerPins)
	j.pinMu.Unlock()

	j.followMu.Lock()
	activeFollowers := len(j.followers)
	j.followMu.Unlock()

	return JournalStats{
		FirstSeq:             firstSeq,
		AcceptedSeq:          acceptedSeq,
		VisibleSeq:           visibleSeq,
		DurableSeq:           durableSeq,
		ActiveSegmentID:      activeID,
		SegmentCount:         segCount,
		TotalStorageBytes:    totalBytes,
		ActiveSegmentBytes:   activeBytes,
		DurabilityPolicy:     j.opts.DurabilityPolicy,
		RecordsAppended:      j.statsRecordsAppended.Load(),
		BatchesAppended:      j.statsBatchesAppended.Load(),
		BytesAppended:        j.statsBytesAppended.Load(),
		RecordsRead:          j.statsRecordsRead.Load(),
		SyncCalls:            j.statsSyncCalls.Load(),
		DirSyncCalls:         j.statsDirSyncCalls.Load(),
		SyncFailures:         j.statsSyncFailures.Load(),
		WriteNanos:           j.statsWriteNanos.Load(),
		SyncNanos:            j.statsSyncNanos.Load(),
		GroupCommitBatches:   j.statsGroupCommitBatches.Load(),
		GroupCommitCoalesced: j.statsGroupCommitCoalesced.Load(),
		PendingWrites:        pendingW,
		PendingBytes:         pendingB,
		ActiveReaders:        activeReaders,
		ActiveFollowers:      activeFollowers,
		CapacityRejections:   j.statsCapacityRejections.Load(),
		SegmentsRotated:      j.statsSegmentsRotated.Load(),
		SegmentsReclaimed:    j.statsSegmentsReclaimed.Load(),
		BytesReclaimed:       j.statsBytesReclaimed.Load(),
		CorruptionErrors:     j.statsCorruptionErrors.Load(),
		UncertainCommits:     j.statsUncertainCommits.Load(),
		AdmissionClosed:      j.admissionClosed.Load(),
		Unhealthy:            j.unhealthy.Load(),
		Closed:               j.closed.Load(),
		LastRecovery:         recReport,
	}
}

// ============================================================================
// Entry Validation, Preparation & Admission Control
// ============================================================================

func (j *Journal) prepareSingleEntry(e Entry, now time.Time) (preparedEntry, error) {
	kind := strings.TrimSpace(e.Kind)
	if len(kind) > j.opts.MaxKindBytes {
		return preparedEntry{}, fmt.Errorf("%w: kind length %d exceeds max %d bytes", ErrRecordTooLarge, len(kind), j.opts.MaxKindBytes)
	}
	if !utf8.ValidString(kind) {
		return preparedEntry{}, fmt.Errorf("%w: kind must be valid UTF-8", ErrInvalidArgument)
	}
	if len(e.Key) > j.opts.MaxKeyBytes {
		return preparedEntry{}, fmt.Errorf("%w: key length %d exceeds max %d bytes", ErrRecordTooLarge, len(e.Key), j.opts.MaxKeyBytes)
	}
	if len(e.Payload) > j.opts.MaxRecordBytes {
		return preparedEntry{}, fmt.Errorf("%w: payload length %d exceeds max %d bytes", ErrRecordTooLarge, len(e.Payload), j.opts.MaxRecordBytes)
	}
	hdrRaw, err := encodeHeaders(e.Headers, j.opts.MaxHeaderCount, j.opts.MaxHeadersBytes)
	if err != nil {
		return preparedEntry{}, err
	}

	var keyCopy []byte
	if len(e.Key) > 0 {
		keyCopy = make([]byte, len(e.Key))
		copy(keyCopy, e.Key)
	}
	var payloadCopy []byte
	if len(e.Payload) > 0 {
		payloadCopy = make([]byte, len(e.Payload))
		copy(payloadCopy, e.Payload)
	}

	framedSize := FrameHeaderSize + len(kind) + len(keyCopy) + len(hdrRaw) + len(payloadCopy) + FrameTrailerSize
	return preparedEntry{
		kind:       kind,
		key:        keyCopy,
		headersRaw: hdrRaw,
		payload:    payloadCopy,
		timestamp:  now,
		framedSize: framedSize,
	}, nil
}

func (j *Journal) acquireAdmission(ctx context.Context, bytesNeeded int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if j.closed.Load() {
		return ErrJournalClosed
	}
	if j.admissionClosed.Load() {
		return ErrAdmissionClosed
	}
	if j.unhealthy.Load() {
		return ErrJournalUnhealthy
	}

	j.queueMu.Lock()
	defer j.queueMu.Unlock()

	for {
		if j.closed.Load() {
			return ErrJournalClosed
		}
		if j.admissionClosed.Load() {
			return ErrAdmissionClosed
		}
		if j.unhealthy.Load() {
			return ErrJournalUnhealthy
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		fitsWrites := j.inFlightWrites < j.opts.MaxPendingWrites
		fitsBytes := j.inFlightBytes+bytesNeeded <= j.opts.MaxPendingBytes || j.inFlightWrites == 0
		if fitsWrites && fitsBytes {
			j.inFlightWrites++
			j.inFlightBytes += bytesNeeded
			return nil
		}

		if j.opts.AdmissionPolicy == AdmissionRejectImmediate {
			j.statsCapacityRejections.Add(1)
			return ErrCapacityExceeded
		}

		// Wait with context cancellation awareness.
		doneWake := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				j.queueMu.Lock()
				j.admissionCond.Broadcast()
				j.queueMu.Unlock()
			case <-doneWake:
			}
		}()
		j.admissionCond.Wait()
		close(doneWake)
	}
}

func (j *Journal) releaseAdmission(bytesUsed int64) {
	j.queueMu.Lock()
	j.inFlightWrites--
	if j.inFlightWrites < 0 {
		j.inFlightWrites = 0
	}
	j.inFlightBytes -= bytesUsed
	if j.inFlightBytes < 0 {
		j.inFlightBytes = 0
	}
	j.admissionCond.Broadcast()
	j.queueMu.Unlock()
}

// Append appends a single Entry to the journal and returns its assigned sequence number,
// physical segment position, CRC32, and durability status.
func (j *Journal) Append(ctx context.Context, entry Entry) (AppendResult, error) {
	if err := ctx.Err(); err != nil {
		return AppendResult{}, err
	}
	now := time.Now().UTC()
	prep, err := j.prepareSingleEntry(entry, now)
	if err != nil {
		return AppendResult{}, err
	}

	req := &writeRequest{
		ctx:        ctx,
		isBatch:    false,
		entries:    []preparedEntry{prep},
		totalBytes: int64(prep.framedSize),
		done:       make(chan struct{}),
	}
	if err := j.executeWriteRequest(req); err != nil {
		if req.assigned.Load() {
			return AppendResult{
				Seq:        req.firstSeq,
				Position:   Position{SegmentID: req.segID, Offset: req.firstOffset, Length: prep.framedSize},
				Timestamp:  now,
				CRC:        req.firstCRC,
				Durable:    req.durable.Load(),
				DurableSeq: req.durableSeq.Load(),
			}, err
		}
		return AppendResult{Timestamp: now}, err
	}
	return AppendResult{
		Seq:        req.firstSeq,
		Position:   Position{SegmentID: req.segID, Offset: req.firstOffset, Length: prep.framedSize},
		Timestamp:  now,
		CRC:        req.firstCRC,
		Durable:    req.durable.Load(),
		DurableSeq: req.durableSeq.Load(),
	}, nil
}

// AppendBytes is a convenience helper that appends an opaque byte slice payload.
func (j *Journal) AppendBytes(ctx context.Context, payload []byte) (AppendResult, error) {
	return j.Append(ctx, Entry{Payload: payload})
}

// AppendBatch atomically appends a slice of entries as an indivisible batch.
// Either all entries in the batch are committed with contiguous sequence numbers
// (FirstSeq..LastSeq) and become visible together, or none are exposed on recovery.
func (j *Journal) AppendBatch(ctx context.Context, entries []Entry) (BatchAppendResult, error) {
	if err := ctx.Err(); err != nil {
		return BatchAppendResult{}, err
	}
	if len(entries) == 0 {
		return BatchAppendResult{}, fmt.Errorf("%w: AppendBatch requires at least 1 entry", ErrInvalidArgument)
	}
	if len(entries) > j.opts.MaxBatchRecords {
		return BatchAppendResult{}, fmt.Errorf("%w: batch has %d records (max %d)", ErrBatchTooLarge, len(entries), j.opts.MaxBatchRecords)
	}

	now := time.Now().UTC()
	prepped := make([]preparedEntry, len(entries))
	var totalBytes int64
	for i, e := range entries {
		p, err := j.prepareSingleEntry(e, now)
		if err != nil {
			return BatchAppendResult{}, fmt.Errorf("batch index %d: %w", i, err)
		}
		prepped[i] = p
		totalBytes += int64(p.framedSize)
	}
	if totalBytes > int64(j.opts.MaxBatchBytes) {
		return BatchAppendResult{}, fmt.Errorf("%w: batch framed size %d exceeds max %d bytes", ErrBatchTooLarge, totalBytes, j.opts.MaxBatchBytes)
	}
	if j.opts.MaxSegmentBytes > 0 && totalBytes+SegmentHeaderSize > j.opts.MaxSegmentBytes {
		return BatchAppendResult{}, fmt.Errorf("%w: batch framed size %d exceeds MaxSegmentBytes (%d)", ErrBatchTooLarge, totalBytes, j.opts.MaxSegmentBytes)
	}

	req := &writeRequest{
		ctx:        ctx,
		isBatch:    true,
		entries:    prepped,
		totalBytes: totalBytes,
		done:       make(chan struct{}),
	}
	if err := j.executeWriteRequest(req); err != nil {
		if req.assigned.Load() {
			return BatchAppendResult{
				BatchID:     req.batchID,
				FirstSeq:    req.firstSeq,
				LastSeq:     req.lastSeq,
				Count:       len(entries),
				SegmentID:   req.segID,
				FirstOffset: req.firstOffset,
				TotalBytes:  int(totalBytes),
				Durable:     req.durable.Load(),
				DurableSeq:  req.durableSeq.Load(),
			}, err
		}
		return BatchAppendResult{Count: len(entries), TotalBytes: int(totalBytes)}, err
	}
	return BatchAppendResult{
		BatchID:     req.batchID,
		FirstSeq:    req.firstSeq,
		LastSeq:     req.lastSeq,
		Count:       len(entries),
		SegmentID:   req.segID,
		FirstOffset: req.firstOffset,
		TotalBytes:  int(totalBytes),
		Durable:     req.durable.Load(),
		DurableSeq:  req.durableSeq.Load(),
	}, nil
}

func (j *Journal) executeWriteRequest(req *writeRequest) error {
	if err := j.acquireAdmission(req.ctx, req.totalBytes); err != nil {
		return err
	}
	defer j.releaseAdmission(req.totalBytes)

	j.queueMu.Lock()
	if err := req.ctx.Err(); err != nil {
		j.queueMu.Unlock()
		return err
	}
	if j.pendingBatch == nil {
		j.pendingBatch = &groupCommitBatch{
			done: make(chan struct{}),
		}
	}
	batch := j.pendingBatch
	batch.reqs = append(batch.reqs, req)
	j.queueMu.Unlock()

	// Try to become the commit leader or wait for our batch to finish.
	committedCh := make(chan struct{})
	go func() {
		j.ensureBatchCommitted(batch)
		close(committedCh)
	}()

	select {
	case <-batch.done:
		return req.err
	case <-req.ctx.Done():
		// If our request was already assigned sequence numbers and entered the disk write/sync stage,
		// context cancellation cannot roll back bytes that may already be persisted!
		if req.assigned.Load() {
			j.statsUncertainCommits.Add(1)
			return &UncertainCommitError{
				FirstSeq:  req.firstSeq,
				LastSeq:   req.lastSeq,
				SegmentID: req.segID,
				Offset:    req.firstOffset,
				Reason:    "context expired while write/sync commit was in flight on disk",
				Cause:     req.ctx.Err(),
			}
		}
		<-committedCh
		if req.assigned.Load() && req.err == nil {
			// The commit completed concurrently just as ctx expired; report uncertain or actual outcome.
			j.statsUncertainCommits.Add(1)
			return &UncertainCommitError{
				FirstSeq:  req.firstSeq,
				LastSeq:   req.lastSeq,
				SegmentID: req.segID,
				Offset:    req.firstOffset,
				Reason:    "context expired concurrently with disk commit completion",
				Cause:     req.ctx.Err(),
			}
		}
		if req.err != nil {
			return req.err
		}
		return req.ctx.Err()
	}
}

func (j *Journal) ensureBatchCommitted(batch *groupCommitBatch) {
	select {
	case <-batch.done:
		return
	default:
	}

	j.commitMu.Lock()
	defer j.commitMu.Unlock()

	select {
	case <-batch.done:
		return
	default:
	}

	// If DurabilitySyncBatch is configured, allow a brief coalescing window if batch isn't full yet.
	if j.opts.DurabilityPolicy == DurabilitySyncBatch && j.opts.BatchSyncMaxDelay > 0 {
		deadline := time.Now().Add(j.opts.BatchSyncMaxDelay)
		for time.Now().Before(deadline) {
			j.queueMu.Lock()
			recCount := 0
			var byteCount int64
			for _, r := range batch.reqs {
				recCount += len(r.entries)
				byteCount += r.totalBytes
			}
			j.queueMu.Unlock()
			if recCount >= j.opts.BatchSyncMaxRecords || byteCount >= int64(j.opts.BatchSyncMaxBytes) {
				break
			}
			time.Sleep(200 * time.Microsecond)
		}
	}

	j.queueMu.Lock()
	if j.pendingBatch == batch {
		j.pendingBatch = nil
	}
	reqs := batch.reqs
	j.queueMu.Unlock()

	j.commitReqsLocked(reqs)
	close(batch.done)
}

func (j *Journal) commitReqsLocked(reqs []*writeRequest) {
	if len(reqs) == 0 {
		return
	}

	// Filter out requests whose context was cancelled before entering commit.
	activeReqs := make([]*writeRequest, 0, len(reqs))
	for _, r := range reqs {
		if j.closed.Load() {
			r.err = ErrJournalClosed
			continue
		}
		if j.unhealthy.Load() {
			r.err = ErrJournalUnhealthy
			continue
		}
		if err := r.ctx.Err(); err != nil {
			r.err = err
			continue
		}
		activeReqs = append(activeReqs, r)
	}
	if len(activeReqs) == 0 {
		return
	}

	j.mu.Lock()
	// Group requests into segment-sized runs so rotation happens cleanly between requests when needed.
	runStart := 0
	for runStart < len(activeReqs) {
		firstReq := activeReqs[runStart]

		// Check total storage cap before writing.
		if j.opts.MaxTotalBytes > 0 {
			if err := j.enforceTotalBytesCapLocked(firstReq.totalBytes); err != nil {
				firstReq.err = err
				runStart++
				continue
			}
		}

		// Rotate active segment if it already has records and adding firstReq would exceed segment limits.
		if j.activeSeg != nil && j.activeSeg.recordCount > 0 {
			exceedsBytes := j.opts.MaxSegmentBytes > 0 && j.activeSeg.byteSize+firstReq.totalBytes > j.opts.MaxSegmentBytes
			exceedsRecs := j.opts.MaxSegmentRecords > 0 && j.activeSeg.recordCount+len(firstReq.entries) > j.opts.MaxSegmentRecords
			if exceedsBytes || exceedsRecs {
				if rotErr := j.rotateSegmentLocked(); rotErr != nil {
					for i := runStart; i < len(activeReqs); i++ {
						activeReqs[i].err = rotErr
					}
					j.mu.Unlock()
					return
				}
			}
		}

		if j.activeSeg == nil || j.activeFile == nil {
			if openErr := j.openNewActiveSegmentLocked(j.acceptedSeq + 1); openErr != nil {
				for i := runStart; i < len(activeReqs); i++ {
					activeReqs[i].err = openErr
				}
				j.mu.Unlock()
				return
			}
		}

		// Greedily include subsequent requests in the same segment write batch if they fit in the current segment and storage cap.
		runEnd := runStart + 1
		runBytes := firstReq.totalBytes
		runRecs := len(firstReq.entries)
		for runEnd < len(activeReqs) {
			nextR := activeReqs[runEnd]
			if j.opts.MaxTotalBytes > 0 && j.totalStorageBytesLocked()+runBytes+nextR.totalBytes > j.opts.MaxTotalBytes {
				break
			}
			if j.opts.MaxSegmentBytes > 0 && j.activeSeg.byteSize+runBytes+nextR.totalBytes > j.opts.MaxSegmentBytes {
				break
			}
			if j.opts.MaxSegmentRecords > 0 && j.activeSeg.recordCount+runRecs+len(nextR.entries) > j.opts.MaxSegmentRecords {
				break
			}
			runBytes += nextR.totalBytes
			runRecs += len(nextR.entries)
			runEnd++
		}

		j.executeSegmentRunLocked(activeReqs[runStart:runEnd], int(runBytes), runRecs)
		runStart = runEnd
	}
	j.mu.Unlock()
}

func (j *Journal) totalStorageBytesLocked() int64 {
	var total int64
	for _, s := range j.segments {
		total += s.byteSize
	}
	return total
}

func (j *Journal) enforceTotalBytesCapLocked(incomingBytes int64) error {
	if j.opts.MaxTotalBytes <= 0 {
		return nil
	}
	if j.totalStorageBytesLocked()+incomingBytes <= j.opts.MaxTotalBytes {
		return nil
	}
	if j.opts.AutoRetention != nil {
		pol := *j.opts.AutoRetention
		if pol.MaxBytes <= 0 || pol.MaxBytes > j.opts.MaxTotalBytes-incomingBytes {
			pol.MaxBytes = j.opts.MaxTotalBytes - incomingBytes
			if pol.MaxBytes < 0 {
				pol.MaxBytes = 0
			}
		}
		_, _ = j.applyRetentionLocked(pol)
	}
	if j.totalStorageBytesLocked()+incomingBytes > j.opts.MaxTotalBytes {
		j.statsCapacityRejections.Add(1)
		return fmt.Errorf("%w: current=%d incoming=%d max=%d", ErrStorageLimitReached, j.totalStorageBytesLocked(), incomingBytes, j.opts.MaxTotalBytes)
	}
	return nil
}

func (j *Journal) executeSegmentRunLocked(run []*writeRequest, totalBytes int, totalRecs int) {
	seg := j.activeSeg
	preWriteOffset := seg.byteSize
	preIdxCount := len(seg.index)
	preAcceptedSeq := j.acceptedSeq
	preNextBatchID := j.nextBatchID
	preSegLastSeq := seg.lastSeq
	preSegRecCount := seg.recordCount
	preSegFirstTime := seg.firstTime
	preSegLastTime := seg.lastTime

	frameBuf := make([]byte, 0, totalBytes)
	idxBuf := make([]byte, 0, totalRecs*IndexEntrySize)
	newIdxEntries := make([]indexEntry, 0, totalRecs)

	curOffset := preWriteOffset
	curSeq := preAcceptedSeq
	var runRecords int64
	var runBatches int64

	for _, req := range run {
		var batchID uint64
		if req.isBatch {
			j.nextBatchID++
			batchID = j.nextBatchID
			runBatches++
		}
		req.batchID = batchID
		req.segID = seg.id
		req.firstOffset = curOffset
		req.firstSeq = curSeq + 1
		req.lastSeq = curSeq + uint64(len(req.entries))

		batchCount := uint32(len(req.entries))
		for idx, pe := range req.entries {
			curSeq++
			frameBytes, crc := encodeRecordFrame(frameSpec{
				seq:        curSeq,
				timestamp:  pe.timestamp,
				kind:       pe.kind,
				key:        pe.key,
				headersRaw: pe.headersRaw,
				payload:    pe.payload,
				batchID:    batchID,
				batchIndex: uint32(idx),
				batchCount: batchCount,
			})
			if idx == 0 {
				req.firstCRC = crc
			}
			ie := indexEntry{
				seq:    curSeq,
				offset: curOffset,
				length: len(frameBytes),
			}
			newIdxEntries = append(newIdxEntries, ie)
			encIdx := encodeIndexEntry(ie)
			idxBuf = append(idxBuf, encIdx[:]...)
			frameBuf = append(frameBuf, frameBytes...)
			curOffset += int64(len(frameBytes))
			runRecords++
		}
		req.assigned.Store(true)
	}

	// Fault injection: short write at the tail of the active segment.
	if faultErr := j.injectFault(FaultSegmentShortWrite, seg.id, curSeq); faultErr != nil {
		half := len(frameBuf) / 2
		if half == 0 && len(frameBuf) > 1 {
			half = 1
		}
		if half > 0 {
			_, _ = j.activeFile.Write(frameBuf[:half])
			_ = j.activeFile.Sync()
		}
		j.acceptedSeq = preAcceptedSeq
		j.nextBatchID = preNextBatchID
		j.unhealthy.Store(true)
		j.statsUncertainCommits.Add(int64(len(run)))
		for _, req := range run {
			req.err = &UncertainCommitError{
				FirstSeq:  req.firstSeq,
				LastSeq:   req.lastSeq,
				SegmentID: seg.id,
				Offset:    req.firstOffset,
				Reason:    "short write left incomplete frame bytes in active segment",
				Cause:     faultErr,
			}
		}
		return
	}

	// Fault injection: pre-write error (no bytes written to segment file).
	if faultErr := j.injectFault(FaultSegmentWrite, seg.id, curSeq); faultErr != nil {
		j.acceptedSeq = preAcceptedSeq
		j.nextBatchID = preNextBatchID
		for _, req := range run {
			req.assigned.Store(false)
			req.err = faultErr
		}
		return
	}

	tWrite := time.Now()
	n, writeErr := j.activeFile.Write(frameBuf)
	j.statsWriteNanos.Add(time.Since(tWrite).Nanoseconds())
	if writeErr != nil || n != len(frameBuf) {
		if writeErr == nil {
			writeErr = io.ErrShortWrite
		}
		// Attempt to revert partial write back to preWriteOffset.
		if truncErr := j.activeFile.Truncate(preWriteOffset); truncErr == nil {
			_, _ = j.activeFile.Seek(preWriteOffset, io.SeekStart)
			j.acceptedSeq = preAcceptedSeq
			j.nextBatchID = preNextBatchID
			for _, req := range run {
				req.assigned.Store(false)
				req.err = writeErr
			}
			return
		}
		// Truncation failed; partial bytes remain on disk. Mark fail-closed and report uncertain outcome.
		j.unhealthy.Store(true)
		j.statsUncertainCommits.Add(int64(len(run)))
		for _, req := range run {
			req.err = &UncertainCommitError{
				FirstSeq:  req.firstSeq,
				LastSeq:   req.lastSeq,
				SegmentID: seg.id,
				Offset:    req.firstOffset,
				Reason:    "write failed and segment truncation rollback failed",
				Cause:     writeErr,
			}
		}
		return
	}

	if j.activeIdxFile != nil && len(idxBuf) > 0 {
		_, _ = j.activeIdxFile.Write(idxBuf)
	}

	// Update segment metadata and AcceptedSeq.
	if seg.baseSeq == 0 && len(newIdxEntries) > 0 {
		seg.baseSeq = newIdxEntries[0].seq
	}
	seg.lastSeq = curSeq
	seg.recordCount += len(newIdxEntries)
	seg.byteSize = curOffset
	nowUTC := time.Now().UTC()
	if seg.firstTime.IsZero() {
		seg.firstTime = nowUTC
	}
	seg.lastTime = nowUTC
	seg.index = append(seg.index, newIdxEntries...)
	if j.firstSeq == 0 {
		j.firstSeq = newIdxEntries[0].seq
	}
	j.acceptedSeq = curSeq

	// Handle DurabilitySyncOnDemand (no immediate fsync).
	if j.opts.DurabilityPolicy == DurabilitySyncOnDemand {
		j.visibleSeq = curSeq
		j.statsRecordsAppended.Add(runRecords)
		j.statsBatchesAppended.Add(runBatches)
		j.statsBytesAppended.Add(int64(len(frameBuf)))
		for _, req := range run {
			req.durable.Store(false)
			req.durableSeq.Store(j.durableSeq)
			req.err = nil
		}
		j.notifyFollowers()
		return
	}

	// Synchronous durability policies (DurabilitySyncEveryAppend and DurabilitySyncBatch).
	if ambigErr := j.injectFault(FaultSegmentSyncAmbiguous, seg.id, curSeq); ambigErr != nil {
		// Complete frame(s) have reached the OS file buffer and Sync failed without reverting them.
		j.unhealthy.Store(true)
		j.statsSyncFailures.Add(1)
		j.statsUncertainCommits.Add(int64(len(run)))
		for _, req := range run {
			req.durable.Store(false)
			req.durableSeq.Store(j.durableSeq)
			req.err = &UncertainCommitError{
				FirstSeq:  req.firstSeq,
				LastSeq:   req.lastSeq,
				SegmentID: seg.id,
				Offset:    req.firstOffset,
				Reason:    "complete record frame(s) written to segment file before synchronization failed; outcome is uncertain until reopened",
				Cause:     fmt.Errorf("%w: %v", ErrSyncFailed, ambigErr),
			}
		}
		j.emitEvent(JournalEvent{
			Type:      "journal.sync_ambiguous",
			Timestamp: nowUTC,
			Seq:       curSeq,
			SegmentID: seg.id,
			Err:       ambigErr,
		})
		return
	}

	tSync := time.Now()
	syncErr := j.injectFault(FaultSegmentSync, seg.id, curSeq)
	if syncErr == nil {
		syncErr = j.activeFile.Sync()
	}
	j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	if syncErr != nil {
		j.statsSyncFailures.Add(1)
		// Try clean rollback truncation; if truncation fails, fail closed with ErrUncertainCommit.
		if truncErr := j.activeFile.Truncate(preWriteOffset); truncErr == nil {
			_, _ = j.activeFile.Seek(preWriteOffset, io.SeekStart)
			if j.activeIdxFile != nil {
				_ = j.activeIdxFile.Truncate(int64(IndexHeaderSize + preIdxCount*IndexEntrySize))
			}
			seg.lastSeq = preSegLastSeq
			seg.recordCount = preSegRecCount
			seg.byteSize = preWriteOffset
			seg.firstTime = preSegFirstTime
			seg.lastTime = preSegLastTime
			seg.index = seg.index[:preIdxCount]
			j.acceptedSeq = preAcceptedSeq
			j.nextBatchID = preNextBatchID
			if j.acceptedSeq == 0 {
				j.firstSeq = 0
			}
			wrapped := fmt.Errorf("%w: %v", ErrSyncFailed, syncErr)
			for _, req := range run {
				req.assigned.Store(false)
				req.err = wrapped
			}
			return
		}

		j.unhealthy.Store(true)
		j.statsUncertainCommits.Add(int64(len(run)))
		for _, req := range run {
			req.durable.Store(false)
			req.durableSeq.Store(j.durableSeq)
			req.err = &UncertainCommitError{
				FirstSeq:  req.firstSeq,
				LastSeq:   req.lastSeq,
				SegmentID: seg.id,
				Offset:    req.firstOffset,
				Reason:    "segment synchronization failed and rollback truncation could not be confirmed",
				Cause:     fmt.Errorf("%w: %v", ErrSyncFailed, syncErr),
			}
		}
		return
	}

	j.statsSyncCalls.Add(1)
	j.statsGroupCommitBatches.Add(1)
	if len(run) > 1 {
		j.statsGroupCommitCoalesced.Add(int64(len(run) - 1))
	}
	j.statsRecordsAppended.Add(runRecords)
	j.statsBatchesAppended.Add(runBatches)
	j.statsBytesAppended.Add(int64(len(frameBuf)))

	j.durableSeq = curSeq
	j.visibleSeq = curSeq
	for _, req := range run {
		req.durable.Store(true)
		req.durableSeq.Store(curSeq)
		req.err = nil
	}
	j.notifyFollowers()
}

// Sync explicitly flushes and synchronizes the active segment file and manifest to disk,
// advancing DurableSeq up to AcceptedSeq and returning the new DurableSeq.
func (j *Journal) Sync(ctx context.Context) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if j.closed.Load() {
		return 0, ErrJournalClosed
	}
	if j.unhealthy.Load() {
		return j.DurableSeq(), ErrJournalUnhealthy
	}

	j.commitMu.Lock()
	defer j.commitMu.Unlock()

	j.mu.Lock()
	defer j.mu.Unlock()

	if j.closed.Load() {
		return 0, ErrJournalClosed
	}
	if j.unhealthy.Load() {
		return j.durableSeq, ErrJournalUnhealthy
	}
	if j.activeFile == nil {
		return j.durableSeq, nil
	}

	targetSeq := j.acceptedSeq
	segID := j.activeSegmentIDLocked()

	if ambigErr := j.injectFault(FaultSegmentSyncAmbiguous, segID, targetSeq); ambigErr != nil {
		j.unhealthy.Store(true)
		j.statsSyncFailures.Add(1)
		j.statsUncertainCommits.Add(1)
		return j.durableSeq, &UncertainCommitError{
			FirstSeq:  j.durableSeq + 1,
			LastSeq:   targetSeq,
			SegmentID: segID,
			Reason:    "explicit Sync failed after records were written to segment file",
			Cause:     fmt.Errorf("%w: %v", ErrSyncFailed, ambigErr),
		}
	}

	tSync := time.Now()
	syncErr := j.injectFault(FaultSegmentSync, segID, targetSeq)
	if syncErr == nil {
		syncErr = j.activeFile.Sync()
	}
	j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	if syncErr != nil {
		j.statsSyncFailures.Add(1)
		if j.acceptedSeq > j.durableSeq {
			j.unhealthy.Store(true)
			j.statsUncertainCommits.Add(1)
			return j.durableSeq, &UncertainCommitError{
				FirstSeq:  j.durableSeq + 1,
				LastSeq:   targetSeq,
				SegmentID: segID,
				Reason:    "explicit Sync failed with unsynced accepted records in active segment",
				Cause:     fmt.Errorf("%w: %v", ErrSyncFailed, syncErr),
			}
		}
		return j.durableSeq, fmt.Errorf("%w: %v", ErrSyncFailed, syncErr)
	}
	if j.activeIdxFile != nil {
		_ = j.activeIdxFile.Sync()
	}
	j.statsSyncCalls.Add(1)
	j.durableSeq = targetSeq
	if j.visibleSeq < targetSeq {
		j.visibleSeq = targetSeq
	}
	_ = j.writeManifestLocked()
	j.notifyFollowers()
	return j.durableSeq, nil
}

// Rotate explicitly seals and synchronizes the current active segment, opens a new active
// segment file, updates the manifest, and returns the new active segment ID.
func (j *Journal) Rotate(ctx context.Context) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if j.closed.Load() {
		return 0, ErrJournalClosed
	}
	if j.unhealthy.Load() {
		return 0, ErrJournalUnhealthy
	}

	j.commitMu.Lock()
	defer j.commitMu.Unlock()

	j.mu.Lock()
	defer j.mu.Unlock()

	if j.closed.Load() {
		return 0, ErrJournalClosed
	}
	if j.unhealthy.Load() {
		return 0, ErrJournalUnhealthy
	}
	if err := j.rotateSegmentLocked(); err != nil {
		return 0, err
	}
	return j.activeSegmentIDLocked(), nil
}

func (j *Journal) rotateSegmentLocked() error {
	if j.activeSeg != nil && j.activeFile != nil {
		tSync := time.Now()
		if err := j.injectFault(FaultSegmentSync, j.activeSeg.id, j.acceptedSeq); err != nil {
			j.statsSyncFailures.Add(1)
			return fmt.Errorf("%w: %v", ErrSyncFailed, err)
		}
		if err := j.activeFile.Sync(); err != nil {
			j.statsSyncFailures.Add(1)
			return fmt.Errorf("%w: %v", ErrSyncFailed, err)
		}
		j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
		j.statsSyncCalls.Add(1)
		_ = j.activeFile.Close()
		j.activeFile = nil
		if j.activeIdxFile != nil {
			_ = j.activeIdxFile.Sync()
			_ = j.activeIdxFile.Close()
			j.activeIdxFile = nil
		}
		j.activeSeg.sealed = true
		j.durableSeq = j.acceptedSeq
		if j.visibleSeq < j.acceptedSeq {
			j.visibleSeq = j.acceptedSeq
		}
	}

	if err := j.openNewActiveSegmentLocked(j.acceptedSeq + 1); err != nil {
		return err
	}
	j.statsSegmentsRotated.Add(1)
	if j.opts.AutoRetention != nil {
		_, _ = j.applyRetentionLocked(*j.opts.AutoRetention)
	}
	if err := j.writeManifestLocked(); err != nil {
		return err
	}
	j.emitEvent(JournalEvent{
		Type:      "journal.segment_rotated",
		Timestamp: time.Now().UTC(),
		Seq:       j.durableSeq,
		SegmentID: j.activeSeg.id,
	})
	return nil
}

func (j *Journal) openNewActiveSegmentLocked(baseSeq uint64) error {
	if err := j.injectFault(FaultSegmentRotateOpen, 0, baseSeq); err != nil {
		return err
	}
	var nextID uint64 = 1
	if len(j.segments) > 0 {
		nextID = j.segments[len(j.segments)-1].id + 1
	}
	if baseSeq == 0 {
		baseSeq = 1
	}

	segPath := j.segmentFilePath(nextID)
	f, err := os.OpenFile(segPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("journal: create segment %q: %w", segPath, err)
	}
	hdr := encodeSegmentHeader(nextID, baseSeq)
	if _, err := f.Write(hdr[:]); err != nil {
		_ = f.Close()
		return fmt.Errorf("journal: write segment header %q: %w", segPath, err)
	}
	tSync := time.Now()
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("journal: sync new segment %q: %w", segPath, err)
	}
	j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	j.statsSyncCalls.Add(1)

	idxPath := j.indexFilePath(nextID)
	idxF, err := os.OpenFile(idxPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err == nil {
		idxHdr := encodeIndexHeader(nextID)
		_, _ = idxF.Write(idxHdr[:])
		_ = idxF.Sync()
	}

	j.syncDir(j.segmentsDir)

	seg := &segmentState{
		id:          nextID,
		baseSeq:     baseSeq,
		lastSeq:     baseSeq - 1,
		recordCount: 0,
		byteSize:    SegmentHeaderSize,
		sealed:      false,
	}
	j.segments = append(j.segments, seg)
	j.activeSeg = seg
	j.activeFile = f
	j.activeIdxFile = idxF
	return nil
}

func (j *Journal) segmentFilePath(segID uint64) string {
	return filepath.Join(j.segmentsDir, fmt.Sprintf("seg-%020d.jnl", segID))
}

func (j *Journal) indexFilePath(segID uint64) string {
	return filepath.Join(j.segmentsDir, fmt.Sprintf("seg-%020d.idx", segID))
}

func (j *Journal) syncDir(dirPath string) {
	if err := j.injectFault(FaultDirSync, 0, j.acceptedSeq); err != nil {
		return
	}
	df, err := os.Open(dirPath)
	if err != nil {
		return
	}
	tSync := time.Now()
	_ = df.Sync()
	j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	j.statsDirSyncCalls.Add(1)
	_ = df.Close()
}

func (j *Journal) runAutoSyncLoop(interval time.Duration, stopCh <-chan struct{}) {
	defer j.bgWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			if j.closed.Load() || j.unhealthy.Load() {
				return
			}
			if j.AcceptedSeq() > j.DurableSeq() {
				_, _ = j.Sync(context.Background())
			}
		}
	}
}

// ============================================================================
// Admission Shutdown, Draining & Explicit Close Lifecycle
// ============================================================================

// ShutdownAdmission closes write admission so any subsequent Append or AppendBatch calls
// fail immediately with ErrAdmissionClosed, while allowing already-admitted in-flight writes
// and all read/sync operations to proceed.
func (j *Journal) ShutdownAdmission() {
	j.admissionClosed.Store(true)
	j.queueMu.Lock()
	j.admissionCond.Broadcast()
	j.queueMu.Unlock()
}

// Drain stops accepting new writes (ShutdownAdmission), waits for all currently admitted
// in-flight writes to finish (or until ctx expires), and performs a final Sync.
func (j *Journal) Drain(ctx context.Context) error {
	j.ShutdownAdmission()

	ticker := time.NewTicker(500 * time.Microsecond)
	defer ticker.Stop()
	for {
		j.queueMu.Lock()
		inFlight := j.inFlightWrites
		j.queueMu.Unlock()
		if inFlight == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	if j.closed.Load() {
		return nil
	}
	if j.unhealthy.Load() {
		return ErrJournalUnhealthy
	}
	_, err := j.Sync(ctx)
	return err
}

// Shutdown gracefully drains in-flight writes within ctx, stops any background auto-sync
// worker, synchronizes the active segment and manifest (unless unhealthy), closes all open
// segment handles and follower channels, and releases the advisory file lock.
func (j *Journal) Shutdown(ctx context.Context) error {
	if j.closed.Load() {
		return nil
	}
	j.ShutdownAdmission()

	// Wait for in-flight writes to drain up to ctx deadline.
	drainErr := func() error {
		ticker := time.NewTicker(500 * time.Microsecond)
		defer ticker.Stop()
		for {
			j.queueMu.Lock()
			inFlight := j.inFlightWrites
			j.queueMu.Unlock()
			if inFlight == 0 {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
	}()

	if j.bgStopCh != nil {
		select {
		case <-j.bgStopCh:
		default:
			close(j.bgStopCh)
		}
		j.bgWG.Wait()
	}

	j.commitMu.Lock()
	defer j.commitMu.Unlock()

	j.mu.Lock()
	if j.closed.Load() {
		j.mu.Unlock()
		return drainErr
	}
	j.closed.Store(true)

	var syncErr error
	if !j.unhealthy.Load() && j.activeFile != nil {
		tSync := time.Now()
		if err := j.activeFile.Sync(); err != nil {
			syncErr = fmt.Errorf("%w: %v", ErrSyncFailed, err)
		} else {
			j.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
			j.statsSyncCalls.Add(1)
			j.durableSeq = j.acceptedSeq
			if j.visibleSeq < j.acceptedSeq {
				j.visibleSeq = j.acceptedSeq
			}
		}
		if j.activeIdxFile != nil {
			_ = j.activeIdxFile.Sync()
		}
		if syncErr == nil {
			_ = j.writeManifestLocked()
		}
	}

	if j.activeFile != nil {
		_ = j.activeFile.Close()
		j.activeFile = nil
	}
	if j.activeIdxFile != nil {
		_ = j.activeIdxFile.Close()
		j.activeIdxFile = nil
	}
	j.mu.Unlock()

	j.closeAllFollowers()
	_ = j.handlePool.closeAll()
	j.releaseLock()

	j.queueMu.Lock()
	j.admissionCond.Broadcast()
	j.queueMu.Unlock()

	j.emitEvent(JournalEvent{
		Type:      "journal.closed",
		Timestamp: time.Now().UTC(),
		Seq:       j.durableSeq,
	})

	if drainErr != nil {
		return drainErr
	}
	return syncErr
}

// Close performs a graceful synchronous Shutdown with a background context.
func (j *Journal) Close() error {
	return j.Shutdown(context.Background())
}
