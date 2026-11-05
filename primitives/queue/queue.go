// Package queue provides rawgo-queue and rawgo-jobs: a high-performance, durable
// and in-memory priority background job queue, generic typed job dispatcher,
// sequential job chains, fan-out/fan-in job batches, job interceptor middleware,
// Dead-Letter Queue (DLQ) replay control plane, and a 5-field POSIX cron scheduler
// using only the Go standard library.
package queue

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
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
	"sync/atomic"
	"time"
)

var (
	// ErrQueueCapacityExceeded indicates the queue has reached MaxPending jobs.
	ErrQueueCapacityExceeded = errors.New("queue: pending job capacity exceeded")
	// ErrDuplicateJob indicates a job with the same DedupKey is already pending or running.
	ErrDuplicateJob = errors.New("queue: duplicate active job for dedup key")
	// ErrUnknownJobType indicates no handler is registered for the job's Type.
	ErrUnknownJobType = errors.New("queue: no handler registered for job type")
	// ErrQueueClosed indicates the queue has been shut down.
	ErrQueueClosed = errors.New("queue: queue is closed")
	// ErrJobNotFound indicates a requested job ID does not exist.
	ErrJobNotFound = errors.New("queue: job not found")
	// ErrConflictingJob indicates an active job already targets the same ResourceKey under ConflictReject.
	ErrConflictingJob = errors.New("queue: conflicting active job for target resource")
	// ErrLeaseLost indicates the worker's execution lease has expired or been superseded.
	ErrLeaseLost = errors.New("queue: worker execution lease lost or superseded")
	// ErrJobCancelled indicates job cancellation was explicitly requested.
	ErrJobCancelled = errors.New("queue: job cancellation requested")
	// ErrUncertainOutcome indicates a job was interrupted while an external side effect was in flight.
	ErrUncertainOutcome = errors.New("queue: job interrupted during external side effect; reconciliation required")
	// ErrStorageLocked indicates another Queue writer (in-process or OS process) already owns StoragePath.
	ErrStorageLocked = errors.New("queue: storage file is already locked by another active Queue writer")
	// ErrCorruptStorage indicates a durable WAL or snapshot record failed framing, version, JSON, or CRC32 validation.
	ErrCorruptStorage = errors.New("queue: corrupt storage log")
	// ErrStorageSyncAmbiguous indicates a complete WAL frame reached the underlying file before synchronization failed;
	// the current Queue writer fails closed on further mutations until the store is reopened and replayed from disk.
	ErrStorageSyncAmbiguous = errors.New("queue: WAL frame written to file but synchronization failed; storage state is ambiguous until reopened")
	// ErrRecordTooLarge indicates a serialized WAL record or compacted snapshot exceeds MaxWALRecordBytes.
	ErrRecordTooLarge = errors.New("queue: serialized record or snapshot exceeds MaxWALRecordBytes")
)

const (
	// WALFormatVersion is the current schema version for WAL and snapshot records.
	WALFormatVersion = 1
	// DefaultMaxWALRecordBytes bounds per-line memory allocation when scanning a WAL/snapshot file.
	DefaultMaxWALRecordBytes = 16 * 1024 * 1024
	// DefaultCompactionThreshold is the default number of WAL mutations before automatic snapshot compaction.
	DefaultCompactionThreshold = 256
)

var activeStorageWriters sync.Map // map[string]int (canonical path -> pid)

// Priority constants for priority-ordered job claiming.
const (
	PriorityLow      = -10
	PriorityDefault  = 0
	PriorityHigh     = 10
	PriorityCritical = 20
)

// JobStatus represents the lifecycle state of a background job.
type JobStatus string

const (
	StatusPending    JobStatus = "pending"
	StatusRunning    JobStatus = "running"
	StatusCancelling JobStatus = "cancelling"
	StatusCompleted  JobStatus = "completed"
	StatusFailed     JobStatus = "failed"
	StatusCancelled  JobStatus = "cancelled"
	StatusUncertain  JobStatus = "uncertain"
)

// ConflictPolicy governs how Enqueue and workers behave when multiple jobs target the same ResourceKey.
type ConflictPolicy string

const (
	ConflictAllow          ConflictPolicy = ""
	ConflictReject         ConflictPolicy = "reject"
	ConflictSerialize      ConflictPolicy = "serialize"
	ConflictCancelPrevious ConflictPolicy = "cancel_previous"
)

// Job represents a unit of background work.
type Job struct {
	ID                 string                 `json:"id"`
	Type               string                 `json:"type"`
	Queue              string                 `json:"queue,omitempty"`
	TenantID           string                 `json:"tenant_id,omitempty"`
	ResourceKey        string                 `json:"resource_key,omitempty"`
	ConflictPolicy     ConflictPolicy         `json:"conflict_policy,omitempty"`
	CreatedBy          string                 `json:"created_by,omitempty"`
	CorrelationID      string                 `json:"correlation_id,omitempty"`
	Priority           int                    `json:"priority,omitempty"`
	Payload            map[string]string      `json:"payload,omitempty"`
	Data               json.RawMessage        `json:"data,omitempty"`
	DedupKey           string                 `json:"dedup_key,omitempty"`
	Status             JobStatus              `json:"status"`
	Attempts           int                    `json:"attempts"`
	MaxAttempts        int                    `json:"max_attempts"`
	Timeout            time.Duration          `json:"timeout,omitempty"`
	LastError          string                 `json:"last_error,omitempty"`
	Progress           int                    `json:"progress,omitempty"`
	ProgressMessage    string                 `json:"progress_message,omitempty"`
	LeaseEpoch         uint64                 `json:"lease_epoch,omitempty"`
	ResourceEpoch      uint64                 `json:"resource_epoch,omitempty"`
	LeaseToken         string                 `json:"lease_token,omitempty"`
	CancelReason       string                 `json:"cancel_reason,omitempty"`
	CancelRequestedAt  time.Time              `json:"cancel_requested_at,omitempty"`
	CancelledAt        time.Time              `json:"cancelled_at,omitempty"`
	CancelAcknowledged bool                   `json:"cancel_acknowledged,omitempty"`
	Steps              []JobStepRecord        `json:"steps,omitempty"`
	Effects            []ExternalEffectRecord `json:"effects,omitempty"`
	Events             []JobEvent             `json:"events,omitempty"`
	EventSeq           uint64                 `json:"event_seq,omitempty"`
	BatchID            string                 `json:"batch_id,omitempty"`
	ChainID            string                 `json:"chain_id,omitempty"`
	ChainSteps         []Job                  `json:"chain_steps,omitempty"`
	Seq                uint64                 `json:"seq,omitempty"`
	RunAt              time.Time              `json:"run_at"`
	HeartbeatAt        time.Time              `json:"heartbeat_at,omitempty"`
	CreatedAt          time.Time              `json:"created_at"`
	UpdatedAt          time.Time              `json:"updated_at"`
	CompletedAt        time.Time              `json:"completed_at,omitempty"`
}

// Clone returns a deep copy of Job.
func (j Job) Clone() Job {
	cp := j
	if j.Payload != nil {
		cp.Payload = make(map[string]string, len(j.Payload))
		for k, v := range j.Payload {
			cp.Payload[k] = v
		}
	}
	if len(j.Data) > 0 {
		cp.Data = make(json.RawMessage, len(j.Data))
		copy(cp.Data, j.Data)
	}
	if len(j.Steps) > 0 {
		cp.Steps = make([]JobStepRecord, len(j.Steps))
		for i, s := range j.Steps {
			cp.Steps[i] = s.Clone()
		}
	}
	if len(j.Effects) > 0 {
		cp.Effects = make([]ExternalEffectRecord, len(j.Effects))
		for i, ef := range j.Effects {
			cp.Effects[i] = ef.Clone()
		}
	}
	if len(j.Events) > 0 {
		cp.Events = make([]JobEvent, len(j.Events))
		for i, ev := range j.Events {
			cp.Events[i] = ev.Clone()
		}
	}
	if len(j.ChainSteps) > 0 {
		cp.ChainSteps = make([]Job, len(j.ChainSteps))
		for i, step := range j.ChainSteps {
			cp.ChainSteps[i] = step.Clone()
		}
	}
	return cp
}

// permanentError wraps an error that should immediately fail a job without retrying.
type permanentError struct {
	err error
}

func (p *permanentError) Error() string { return p.err.Error() }
func (p *permanentError) Unwrap() error { return p.err }

// PermanentError wraps err so that Queue marks the job StatusFailed immediately without further retries.
func PermanentError(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// retryAfterError reschedules a job after a delay without consuming a failure attempt when DeferAttempt is true.
type retryAfterError struct {
	err          error
	delay        time.Duration
	deferAttempt bool
}

func (r *retryAfterError) Error() string { return r.err.Error() }
func (r *retryAfterError) Unwrap() error { return r.err }

// RetryAfterError wraps err so the job is rescheduled after delay without counting against MaxAttempts.
func RetryAfterError(err error, delay time.Duration) error {
	if err == nil {
		err = errors.New("job deferred")
	}
	return &retryAfterError{err: err, delay: delay, deferAttempt: true}
}

// HandlerFunc executes a queued Job.
type HandlerFunc func(ctx context.Context, job Job) error

// JobMiddleware intercepts job execution (for tracing, rate limiting, overlap locks, or logging).
type JobMiddleware func(next HandlerFunc) HandlerFunc

// CompactionStage identifies a specific step inside atomic snapshot compaction.
type CompactionStage string

const (
	CompactionAfterTempWriteBeforeSync CompactionStage = "after_temp_write_before_sync"
	CompactionAfterTempSyncBeforeRename CompactionStage = "after_temp_sync_before_rename"
	CompactionAfterRenameBeforeDirSync  CompactionStage = "after_rename_before_dir_sync"
	CompactionAfterReopen               CompactionStage = "after_reopen"
)

// CompactionHook is an optional hook invoked at each stage of snapshot compaction (for crash/fault testing).
type CompactionHook func(stage CompactionStage) error

// StorageFaultOp identifies a low-level storage I/O operation for deterministic fault injection.
type StorageFaultOp string

const (
	FaultOpWALOpen          StorageFaultOp = "wal_open"
	FaultOpWALWrite         StorageFaultOp = "wal_write"
	FaultOpWALShortWrite    StorageFaultOp = "wal_short_write"
	FaultOpWALSync          StorageFaultOp = "wal_sync"
	FaultOpWALSyncAmbiguous StorageFaultOp = "wal_sync_ambiguous"
	FaultOpTempOpen         StorageFaultOp = "temp_open"
	FaultOpTempWrite        StorageFaultOp = "temp_write"
	FaultOpTempSync         StorageFaultOp = "temp_sync"
	FaultOpRename           StorageFaultOp = "rename"
	FaultOpDirSync          StorageFaultOp = "dir_sync"
)

// StorageFaultInjector can be installed on a Queue to simulate disk full (ENOSPC), short writes, sync errors, or rename failures.
type StorageFaultInjector func(op StorageFaultOp, payload []byte) error

// Options configures a Queue instance.
type Options struct {
	StoragePath                   string
	LegacyFullSnapshotPersistence bool
	CompactionThreshold           int
	DisableAutoCompaction         bool
	MaxWALRecordBytes             int
	StrictRejectTornTail          bool
	CompactionHook                CompactionHook
	FaultInjector                 StorageFaultInjector
	MaxPending                    int
	DefaultMaxRetries             int
	RetryBackoff                  time.Duration
	ExponentialBackoff            bool
	PollInterval                  time.Duration
	JobTimeout                    time.Duration
	MaxEventsPerJob               int
	MaxEventBytesPerJob           int
	MaxConcurrentPerQueue         map[string]int
	MaxConcurrentPerTenant        int
}

// ObserverFunc receives lifecycle and telemetry notifications from a Queue instance.
type ObserverFunc func(ctx context.Context, eventName string, meta map[string]any)

// QueueStats reports Horizon-style live metrics across all jobs and named queues.
type QueueStats struct {
	Pending        int            `json:"pending"`
	Scheduled      int            `json:"scheduled"`
	Running        int            `json:"running"`
	Cancelling     int            `json:"cancelling"`
	Completed      int            `json:"completed"`
	Failed         int            `json:"failed"`
	Cancelled      int            `json:"cancelled"`
	Uncertain      int            `json:"uncertain"`
	Queues         map[string]int `json:"queues"`
	PausedQueues   []string       `json:"paused_queues,omitempty"`
	TotalProcessed int64          `json:"total_processed"`
	TotalFailed    int64          `json:"total_failed"`
	TotalRetried   int64          `json:"total_retried"`
}

// BatchState represents the live progress and outcome of a fan-out/fan-in job batch.
type BatchState struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	TotalJobs     int       `json:"total_jobs"`
	PendingJobs   int       `json:"pending_jobs"`
	CompletedJobs int       `json:"completed_jobs"`
	FailedJobs    int       `json:"failed_jobs"`
	ProgressPct   int       `json:"progress_pct"`
	Finished      bool      `json:"finished"`
	CreatedAt     time.Time `json:"created_at"`
	FinishedAt    time.Time `json:"finished_at,omitempty"`
}

type batchRecord struct {
	state      BatchState
	thenFn     func(ctx context.Context, b BatchState) error
	catchFn    func(ctx context.Context, b BatchState, failedJob Job) error
	finallyFn  func(ctx context.Context, b BatchState) error
	caughtOnce bool
}

type jobContextKey struct{}

type activeJobHandle struct {
	queue         *Queue
	jobID         string
	tenantID      string
	resourceKey   string
	leaseEpoch    uint64
	resourceEpoch uint64
	leaseToken    string
}

// ReportProgress updates the running job's progress percentage (0..100) and status message from inside a HandlerFunc.
func ReportProgress(ctx context.Context, pct int, message string) {
	if h, ok := ctx.Value(jobContextKey{}).(activeJobHandle); ok && h.queue != nil {
		_ = h.queue.updateProgressWithLease(ctx, h.jobID, h.leaseEpoch, h.leaseToken, pct, message)
	}
}

// Touch updates the running job's heartbeat timestamp from inside a HandlerFunc.
func Touch(ctx context.Context) {
	if h, ok := ctx.Value(jobContextKey{}).(activeJobHandle); ok && h.queue != nil {
		_ = h.queue.touchJobWithLease(h.jobID, h.leaseEpoch, h.leaseToken)
	}
}

type walRecord struct {
	Version int             `json:"v,omitempty"`
	Op      string          `json:"op"`
	Seq     uint64          `json:"seq,omitempty"`
	CRC     uint32          `json:"crc"`
	Data    json.RawMessage `json:"data"`
}

type walSnapshotPayload struct {
	Version        int               `json:"v"`
	SnapshotWALSeq uint64            `json:"snapshot_wal_seq"`
	ResourceEpochs map[string]uint64 `json:"resource_epochs,omitempty"`
	Jobs           []*Job            `json:"jobs"`
}

type walPendingEntry struct {
	seq  uint64
	line []byte
}

type walBatch struct {
	entries []walPendingEntry
	done    chan struct{}
	err     error
}

type persistTicket struct {
	seq               uint64
	batch             *walBatch
	deferredPendingID string
	legacyDone        bool
	priorSnapshots    []Job
}

// Queue manages job submission, priority ordering, durable persistence, chains, batches, middlewares, and worker execution.
type Queue struct {
	mu                     sync.Mutex
	storagePath            string
	canonicalStoragePath   string
	legacyFullSnapshot     bool
	compactionThreshold    int
	disableAutoCompaction  bool
	maxWALRecordBytes      int
	strictRejectTornTail   bool
	maxPending             int
	defaultMaxRetries      int
	retryBackoff           time.Duration
	exponentialBackoff     bool
	pollInterval           time.Duration
	jobTimeout             time.Duration
	maxEventsPerJob        int
	maxEventBytesPerJob    int
	maxConcurrentPerQueue  map[string]int
	maxConcurrentPerTenant int

	handlers       map[string]HandlerFunc
	reconcilers    map[string]ReconcileFunc
	middlewares    []JobMiddleware
	jobs           map[string]*Job
	pendingSet     map[string]*Job
	activeSet      map[string]*Job
	dedupActive    map[string]string
	resourceEpochs map[string]uint64
	activeCancels  map[string]context.CancelCauseFunc
	order          []string
	paused         map[string]bool
	batches        map[string]*batchRecord
	seq            atomic.Uint64

	persistMu              sync.Mutex
	walQueueMu             sync.Mutex
	walPendingBatch        *walBatch
	walNextSeq             uint64
	walSyncedSeq           uint64
	walRecordsSinceCompact int
	storageFile            *os.File
	lockFile               *os.File
	storageAmbiguous       atomic.Bool

	faultMu        sync.RWMutex
	compactionHook CompactionHook
	faultInjector  StorageFaultInjector

	statsPersistCalls       atomic.Int64
	statsSyncCalls          atomic.Int64
	statsDirSyncCalls       atomic.Int64
	statsBatchCoalesced     atomic.Int64
	statsCompactions        atomic.Int64
	statsBytesWritten       atomic.Int64
	statsSerializeNanos     atomic.Int64
	statsSyncNanos          atomic.Int64
	statsMutexHoldNanos     atomic.Int64
	statsTailRepairs        atomic.Int64
	statsTailBytesTruncated atomic.Int64

	subMu       sync.RWMutex
	subscribers map[string]map[string]*JobSubscription

	totalProcessed atomic.Int64
	totalFailed    atomic.Int64
	totalRetried   atomic.Int64

	observerMu  sync.RWMutex
	observer    ObserverFunc
	hasObserver atomic.Bool

	workersRunning bool
	stopCh         chan struct{}
	wakeCh         chan struct{}
	workerWG       sync.WaitGroup
	closed         bool
}

// SetObserver installs an optional observer hook invoked when jobs are enqueued, completed, retried, or failed.
func (q *Queue) SetObserver(fn ObserverFunc) {
	q.observerMu.Lock()
	q.observer = fn
	q.hasObserver.Store(fn != nil)
	q.observerMu.Unlock()
}

// SetCompactionHook installs or clears an optional CompactionHook invoked at each stage of snapshot compaction.
func (q *Queue) SetCompactionHook(fn CompactionHook) {
	q.faultMu.Lock()
	q.compactionHook = fn
	q.faultMu.Unlock()
}

// SetFaultInjector installs or clears a StorageFaultInjector for deterministic persistence fault testing.
func (q *Queue) SetFaultInjector(fn StorageFaultInjector) {
	q.faultMu.Lock()
	q.faultInjector = fn
	q.faultMu.Unlock()
}

func (q *Queue) invokeCompactionHook(stage CompactionStage) error {
	q.faultMu.RLock()
	fn := q.compactionHook
	q.faultMu.RUnlock()
	if fn != nil {
		return fn(stage)
	}
	return nil
}

func (q *Queue) injectStorageFault(op StorageFaultOp, payload []byte) error {
	q.faultMu.RLock()
	fn := q.faultInjector
	q.faultMu.RUnlock()
	if fn != nil {
		return fn(op, payload)
	}
	return nil
}

func (q *Queue) emitEvent(ctx context.Context, eventName string, meta map[string]any) {
	if !q.hasObserver.Load() {
		return
	}
	q.observerMu.RLock()
	obs := q.observer
	q.observerMu.RUnlock()
	if obs != nil {
		obs(ctx, eventName, meta)
	}
}

func (q *Queue) syncJobIndexesLocked(j *Job) {
	if j == nil || j.ID == "" {
		return
	}
	if j.Status == StatusPending {
		q.pendingSet[j.ID] = j
	} else {
		delete(q.pendingSet, j.ID)
	}
	if isJobActiveForResource(j.Status) {
		q.activeSet[j.ID] = j
	} else {
		delete(q.activeSet, j.ID)
	}
	if isJobActiveForDedup(j.Status) && j.DedupKey != "" {
		q.dedupActive[j.DedupKey] = j.ID
	} else if j.DedupKey != "" && q.dedupActive[j.DedupKey] == j.ID {
		delete(q.dedupActive, j.DedupKey)
	}
}

// New creates a new Queue. If opts.StoragePath is non-empty, jobs are persisted
// atomically to disk and any jobs left in "running" state from a prior crash are
// reset to "pending" (or "uncertain" if an external side effect was in flight) on startup.
// Single-writer topology is enforced across both in-process instances and OS processes via an advisory lock.
// No background workers start until StartWorkers is called.
func New(opts Options) (*Queue, error) {
	if opts.MaxPending <= 0 {
		opts.MaxPending = 1000
	}
	if opts.DefaultMaxRetries <= 0 {
		opts.DefaultMaxRetries = 3
	}
	if opts.RetryBackoff <= 0 {
		opts.RetryBackoff = 50 * time.Millisecond
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 25 * time.Millisecond
	}
	if opts.JobTimeout <= 0 {
		opts.JobTimeout = 30 * time.Second
	}
	if opts.MaxEventsPerJob <= 0 {
		opts.MaxEventsPerJob = 128
	}
	if opts.MaxEventBytesPerJob <= 0 {
		opts.MaxEventBytesPerJob = 64 * 1024
	}
	compactionThreshold := opts.CompactionThreshold
	if compactionThreshold <= 0 && !opts.DisableAutoCompaction {
		compactionThreshold = DefaultCompactionThreshold
	}
	maxWALRecordBytes := opts.MaxWALRecordBytes
	if maxWALRecordBytes <= 0 {
		maxWALRecordBytes = DefaultMaxWALRecordBytes
	}
	var perQueueLimits map[string]int
	if len(opts.MaxConcurrentPerQueue) > 0 {
		perQueueLimits = make(map[string]int, len(opts.MaxConcurrentPerQueue))
		for k, v := range opts.MaxConcurrentPerQueue {
			perQueueLimits[strings.TrimSpace(k)] = v
		}
	}

	q := &Queue{
		storagePath:            opts.StoragePath,
		legacyFullSnapshot:     opts.LegacyFullSnapshotPersistence,
		compactionThreshold:    compactionThreshold,
		disableAutoCompaction:  opts.DisableAutoCompaction,
		maxWALRecordBytes:      maxWALRecordBytes,
		strictRejectTornTail:   opts.StrictRejectTornTail,
		compactionHook:         opts.CompactionHook,
		faultInjector:          opts.FaultInjector,
		maxPending:             opts.MaxPending,
		defaultMaxRetries:      opts.DefaultMaxRetries,
		retryBackoff:           opts.RetryBackoff,
		exponentialBackoff:     opts.ExponentialBackoff,
		pollInterval:           opts.PollInterval,
		jobTimeout:             opts.JobTimeout,
		maxEventsPerJob:        opts.MaxEventsPerJob,
		maxEventBytesPerJob:    opts.MaxEventBytesPerJob,
		maxConcurrentPerQueue:  perQueueLimits,
		maxConcurrentPerTenant: opts.MaxConcurrentPerTenant,
		handlers:               make(map[string]HandlerFunc),
		reconcilers:            make(map[string]ReconcileFunc),
		jobs:                   make(map[string]*Job),
		pendingSet:             make(map[string]*Job),
		activeSet:              make(map[string]*Job),
		dedupActive:            make(map[string]string),
		resourceEpochs:         make(map[string]uint64),
		activeCancels:          make(map[string]context.CancelCauseFunc),
		paused:                 make(map[string]bool),
		batches:                make(map[string]*batchRecord),
		subscribers:            make(map[string]map[string]*JobSubscription),
		wakeCh:                 make(chan struct{}, 1),
	}

	if q.storagePath != "" {
		if err := os.MkdirAll(filepath.Dir(q.storagePath), 0o700); err != nil {
			return nil, fmt.Errorf("queue: create storage dir: %w", err)
		}
		if err := q.acquireStorageLock(); err != nil {
			return nil, err
		}
		if err := q.loadFromDiskLocked(); err != nil {
			q.releaseStorageLock()
			return nil, err
		}
		if !q.legacyFullSnapshot && q.storageFile == nil {
			if err := q.ensureStorageFileOpenLocked(); err != nil {
				q.releaseStorageLock()
				return nil, err
			}
		}
	}
	return q, nil
}

func (q *Queue) acquireStorageLock() error {
	if q.storagePath == "" {
		return nil
	}
	canonical := filepath.Clean(q.storagePath)
	if abs, err := filepath.Abs(canonical); err == nil {
		canonical = abs
	}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(canonical)); err == nil {
		canonical = filepath.Join(resolved, filepath.Base(canonical))
	}
	if holderPID, loaded := activeStorageWriters.LoadOrStore(canonical, os.Getpid()); loaded {
		return fmt.Errorf("%w: %q is already owned in-process by pid %v", ErrStorageLocked, q.storagePath, holderPID)
	}
	q.canonicalStoragePath = canonical

	lockPath := q.storagePath + ".lock"
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		activeStorageWriters.Delete(canonical)
		q.canonicalStoragePath = ""
		return fmt.Errorf("queue: open lock file %q: %w", lockPath, err)
	}
	if err := tryLockStorageFile(lf); err != nil {
		holderBytes, _ := os.ReadFile(lockPath)
		_ = lf.Close()
		activeStorageWriters.Delete(canonical)
		q.canonicalStoragePath = ""
		holderInfo := strings.TrimSpace(string(holderBytes))
		if holderInfo == "" {
			holderInfo = err.Error()
		}
		return fmt.Errorf("%w: %q (%s)", ErrStorageLocked, q.storagePath, holderInfo)
	}
	_ = lf.Truncate(0)
	_, _ = lf.Seek(0, 0)
	_, _ = fmt.Fprintf(lf, "pid=%d started=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
	_ = lf.Sync()
	q.lockFile = lf
	return nil
}

func (q *Queue) releaseStorageLock() {
	if q.lockFile != nil {
		_ = unlockStorageFile(q.lockFile)
		_ = q.lockFile.Close()
		q.lockFile = nil
	}
	if q.canonicalStoragePath != "" {
		activeStorageWriters.Delete(q.canonicalStoragePath)
		q.canonicalStoragePath = ""
	}
}

func (q *Queue) ensureStorageFileOpenLocked() error {
	if q.storagePath == "" || q.legacyFullSnapshot {
		return nil
	}
	if q.storageFile != nil {
		return nil
	}
	if err := q.injectStorageFault(FaultOpWALOpen, nil); err != nil {
		return err
	}
	_, statErr := os.Stat(q.storagePath)
	createdNew := errors.Is(statErr, os.ErrNotExist)
	f, err := os.OpenFile(q.storagePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("queue: open storage log %q: %w", q.storagePath, err)
	}
	q.storageFile = f
	if createdNew {
		if dirFile, err := os.Open(filepath.Dir(q.storagePath)); err == nil {
			tSync := time.Now()
			_ = dirFile.Sync()
			q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
			q.statsDirSyncCalls.Add(1)
			_ = dirFile.Close()
		}
	}
	return nil
}

func readBoundedWALFrame(r *bufio.Reader, maxBytes int) (frame []byte, hasNewline bool, eof bool, err error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxWALRecordBytes
	}
	for {
		chunk, sliceErr := r.ReadSlice('\n')
		if len(frame)+len(chunk) > maxBytes {
			return nil, false, false, fmt.Errorf("%w: WAL record exceeds max record size of %d bytes", ErrCorruptStorage, maxBytes)
		}
		if len(chunk) > 0 {
			frame = append(frame, chunk...)
		}
		if sliceErr == nil {
			return frame, true, false, nil
		}
		if errors.Is(sliceErr, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(sliceErr, io.EOF) {
			hasNL := len(frame) > 0 && frame[len(frame)-1] == '\n'
			return frame, hasNL, true, nil
		}
		return frame, false, false, sliceErr
	}
}

func (q *Queue) loadFromDiskLocked() error {
	f, err := os.Open(q.storagePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("queue: open storage: %w", err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("queue: stat storage: %w", err)
	}
	if info.Size() == 0 {
		return nil
	}

	br := bufio.NewReaderSize(f, 64*1024)
	firstNonWS := byte(0)
	for {
		b, peekErr := br.ReadByte()
		if peekErr != nil {
			if errors.Is(peekErr, io.EOF) {
				return nil
			}
			return fmt.Errorf("queue: read storage header: %w", peekErr)
		}
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			firstNonWS = b
			_ = br.UnreadByte()
			break
		}
	}

	var list []*Job
	var maxWALSeq uint64
	var recordsSinceSnapshot int
	var needsTailTruncate bool
	var tailTruncateOffset int64

	if firstNonWS == '[' {
		if info.Size() > int64(q.maxWALRecordBytes) {
			return fmt.Errorf("%w: legacy snapshot %q size %d exceeds max record bytes %d", ErrCorruptStorage, q.storagePath, info.Size(), q.maxWALRecordBytes)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("queue: seek storage: %w", err)
		}
		raw, err := io.ReadAll(io.LimitReader(f, int64(q.maxWALRecordBytes)+1))
		if err != nil {
			return fmt.Errorf("queue: read legacy storage: %w", err)
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return fmt.Errorf("%w: decode storage %q: %v", ErrCorruptStorage, q.storagePath, err)
		}
	} else {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("queue: seek storage: %w", err)
		}
		br.Reset(f)

		jobsByID := make(map[string]*Job)
		var orderIDs []string
		var snapshotWALSeq uint64
		var byteOffset int64
		var lastValidOffset int64
		var validRecords int
		lineNo := 0

		for {
			frame, hasNewline, eof, readErr := readBoundedWALFrame(br, q.maxWALRecordBytes)
			if readErr != nil {
				return fmt.Errorf("queue: read storage log %q line %d: %w", q.storagePath, lineNo+1, readErr)
			}
			if len(frame) == 0 && eof {
				break
			}
			lineNo++
			trimmedFrame := bytes.TrimSpace(frame)
			if len(trimmedFrame) == 0 {
				if hasNewline {
					byteOffset += int64(len(frame))
					lastValidOffset = byteOffset
					continue
				}
				if eof {
					break
				}
			}

			if !hasNewline && eof {
				// Incomplete trailing frame at EOF (missing '\n').
				// Only repairable as a torn tail write if preceded by >= 1 valid committed records
				// and StrictRejectTornTail is not enabled.
				if validRecords == 0 || q.strictRejectTornTail {
					return fmt.Errorf("%w: truncated storage log %q at line %d (offset %d, valid prior records=%d)", ErrCorruptStorage, q.storagePath, lineNo, byteOffset, validRecords)
				}
				needsTailTruncate = true
				tailTruncateOffset = lastValidOffset
				q.statsTailRepairs.Add(1)
				q.statsTailBytesTruncated.Add(int64(len(frame)))
				break
			}

			var rec walRecord
			if err := json.Unmarshal(trimmedFrame, &rec); err != nil {
				return fmt.Errorf("%w: decode storage log %q line %d: %v", ErrCorruptStorage, q.storagePath, lineNo, err)
			}
			if rec.Version < 0 || rec.Version > WALFormatVersion {
				return fmt.Errorf("%w: unsupported WAL record version %d in %q line %d", ErrCorruptStorage, rec.Version, q.storagePath, lineNo)
			}
			if len(rec.Data) == 0 {
				return fmt.Errorf("%w: empty WAL record data in %q line %d", ErrCorruptStorage, q.storagePath, lineNo)
			}
			if crc32.ChecksumIEEE(rec.Data) != rec.CRC {
				return fmt.Errorf("%w: storage log %q line %d CRC mismatch", ErrCorruptStorage, q.storagePath, lineNo)
			}
			if rec.Seq > maxWALSeq {
				maxWALSeq = rec.Seq
			}

			switch rec.Op {
			case "snapshot":
				trimmedData := bytes.TrimSpace(rec.Data)
				var snapList []*Job
				if len(trimmedData) > 0 && trimmedData[0] == '{' {
					var payload walSnapshotPayload
					if err := json.Unmarshal(rec.Data, &payload); err != nil {
						return fmt.Errorf("%w: decode snapshot payload in %q line %d: %v", ErrCorruptStorage, q.storagePath, lineNo, err)
					}
					if payload.Version < 0 || payload.Version > WALFormatVersion {
						return fmt.Errorf("%w: unsupported snapshot payload version %d in %q line %d", ErrCorruptStorage, payload.Version, q.storagePath, lineNo)
					}
					snapList = payload.Jobs
					snapshotWALSeq = payload.SnapshotWALSeq
					if payload.SnapshotWALSeq > maxWALSeq {
						maxWALSeq = payload.SnapshotWALSeq
					}
					for rk, ep := range payload.ResourceEpochs {
						if ep > q.resourceEpochs[rk] {
							q.resourceEpochs[rk] = ep
						}
					}
				} else {
					if err := json.Unmarshal(rec.Data, &snapList); err != nil {
						return fmt.Errorf("%w: decode snapshot in %q line %d: %v", ErrCorruptStorage, q.storagePath, lineNo, err)
					}
				}
				jobsByID = make(map[string]*Job, len(snapList))
				orderIDs = make([]string, 0, len(snapList))
				for _, sj := range snapList {
					if sj == nil || sj.ID == "" {
						return fmt.Errorf("%w: invalid job in snapshot %q line %d", ErrCorruptStorage, q.storagePath, lineNo)
					}
					jobsByID[sj.ID] = sj
					orderIDs = append(orderIDs, sj.ID)
				}
				recordsSinceSnapshot = 0

			case "upsert":
				if rec.Seq > 0 && snapshotWALSeq > 0 && rec.Seq <= snapshotWALSeq {
					// Already covered by the preceding snapshot; skip duplicate application.
					byteOffset += int64(len(frame))
					lastValidOffset = byteOffset
					validRecords++
					continue
				}
				var j Job
				if err := json.Unmarshal(rec.Data, &j); err != nil {
					return fmt.Errorf("%w: decode upsert in %q line %d: %v", ErrCorruptStorage, q.storagePath, lineNo, err)
				}
				if j.ID == "" {
					return fmt.Errorf("%w: empty job ID in %q line %d", ErrCorruptStorage, q.storagePath, lineNo)
				}
				if _, exists := jobsByID[j.ID]; !exists {
					orderIDs = append(orderIDs, j.ID)
				}
				jCopy := j
				jobsByID[j.ID] = &jCopy
				recordsSinceSnapshot++

			case "purge":
				if rec.Seq > 0 && snapshotWALSeq > 0 && rec.Seq <= snapshotWALSeq {
					byteOffset += int64(len(frame))
					lastValidOffset = byteOffset
					validRecords++
					continue
				}
				var ids []string
				if err := json.Unmarshal(rec.Data, &ids); err != nil {
					return fmt.Errorf("%w: decode purge in %q line %d: %v", ErrCorruptStorage, q.storagePath, lineNo, err)
				}
				if len(ids) > 0 {
					rm := make(map[string]bool, len(ids))
					for _, id := range ids {
						rm[id] = true
						delete(jobsByID, id)
					}
					kept := make([]string, 0, len(orderIDs))
					for _, id := range orderIDs {
						if !rm[id] {
							kept = append(kept, id)
						}
					}
					orderIDs = kept
				}
				recordsSinceSnapshot++

			default:
				return fmt.Errorf("%w: unknown op %q in %q line %d", ErrCorruptStorage, rec.Op, q.storagePath, lineNo)
			}

			byteOffset += int64(len(frame))
			lastValidOffset = byteOffset
			validRecords++
			if eof {
				break
			}
		}

		list = make([]*Job, 0, len(orderIDs))
		for _, id := range orderIDs {
			if j, ok := jobsByID[id]; ok {
				list = append(list, j)
			}
		}
	}

	_ = f.Close()
	if needsTailTruncate {
		if err := os.Truncate(q.storagePath, tailTruncateOffset); err != nil {
			return fmt.Errorf("queue: truncate torn WAL tail of %q to %d: %w", q.storagePath, tailTruncateOffset, err)
		}
		if tf, err := os.OpenFile(q.storagePath, os.O_WRONLY, 0o600); err == nil {
			tSync := time.Now()
			_ = tf.Sync()
			q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
			q.statsSyncCalls.Add(1)
			_ = tf.Close()
		}
	}

	q.walNextSeq = maxWALSeq
	q.walSyncedSeq = maxWALSeq
	q.walRecordsSinceCompact = recordsSinceSnapshot

	recovered := false
	var recoveredJobs []*Job
	now := time.Now().UTC()
	for _, j := range list {
		if j == nil {
			continue
		}
		if j.Queue == "" {
			j.Queue = "default"
		}
		if j.Seq == 0 {
			j.Seq = q.seq.Add(1)
		} else if j.Seq > q.seq.Load() {
			q.seq.Store(j.Seq)
		}
		if n := len(j.Events); n > 0 && j.Events[n-1].Seq > j.EventSeq {
			j.EventSeq = j.Events[n-1].Seq
		}
		if j.ResourceKey != "" {
			rKey := resourceScopeKey(j.TenantID, j.ResourceKey)
			if j.ResourceEpoch > q.resourceEpochs[rKey] {
				q.resourceEpochs[rKey] = j.ResourceEpoch
			}
		}
		if j.Status == StatusRunning || j.Status == StatusCancelling {
			j.LeaseToken = ""
			if hasInFlightExternalEffect(j.Effects) {
				j.Status = StatusUncertain
				j.CancelAcknowledged = false
				j.LastError = ErrUncertainOutcome.Error()
				q.appendJobEventLocked(j, "job.uncertain", "interrupted during external effect; awaiting reconciliation", "", j.Progress, nil)
			} else if j.Status == StatusCancelling {
				j.Status = StatusCancelled
				j.CancelledAt = now
				j.CancelAcknowledged = false
				q.appendJobEventLocked(j, "job.cancelled", "cancelled during crash recovery (unacknowledged by worker)", "", j.Progress, nil)
			} else {
				j.Status = StatusPending
				q.appendJobEventLocked(j, "job.recovered", "reset from running to pending after restart", "", j.Progress, nil)
			}
			j.UpdatedAt = now
			recovered = true
			recoveredJobs = append(recoveredJobs, j)
		}
		q.jobs[j.ID] = j
		q.order = append(q.order, j.ID)
		q.syncJobIndexesLocked(j)
	}
	if recovered || (!q.disableAutoCompaction && q.compactionThreshold > 0 && q.walRecordsSinceCompact >= q.compactionThreshold) {
		if err := q.compactSnapshotLocked(); err != nil {
			if errors.Is(err, ErrRecordTooLarge) && !q.legacyFullSnapshot {
				if len(recoveredJobs) > 0 {
					ticket, prepErr := q.preparePersistJobsLocked(recoveredJobs...)
					if prepErr != nil {
						return prepErr
					}
					return q.commitPersistTicket(ticket)
				}
				return nil
			}
			return err
		}
	}
	return nil
}

func encodeWALRecordLine(op string, seq uint64, payload any) ([]byte, error) {
	dataBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	rec := walRecord{
		Version: WALFormatVersion,
		Op:      op,
		Seq:     seq,
		CRC:     crc32.ChecksumIEEE(dataBytes),
		Data:    dataBytes,
	}
	lineBytes, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	return append(lineBytes, '\n'), nil
}

func (q *Queue) preparePersistJobsLocked(jobs ...*Job) (persistTicket, error) {
	if q.storagePath == "" {
		return persistTicket{}, nil
	}
	if q.storageAmbiguous.Load() {
		return persistTicket{}, ErrStorageSyncAmbiguous
	}
	if q.legacyFullSnapshot {
		if err := q.persistFullSnapshotLegacyLocked(); err != nil {
			return persistTicket{}, err
		}
		return persistTicket{legacyDone: true}, nil
	}
	tSer := time.Now()
	q.walQueueMu.Lock()
	var combined []byte
	var lastSeq uint64
	baseSeq := q.walNextSeq
	validCount := 0
	for _, j := range jobs {
		if j == nil {
			continue
		}
		nextSeq := baseSeq + uint64(validCount) + 1
		line, err := encodeWALRecordLine("upsert", nextSeq, j)
		if err != nil {
			q.walQueueMu.Unlock()
			return persistTicket{}, err
		}
		if q.maxWALRecordBytes > 0 && len(line) > q.maxWALRecordBytes {
			q.walQueueMu.Unlock()
			return persistTicket{}, fmt.Errorf("%w: WAL upsert record size %d bytes exceeds MaxWALRecordBytes (%d)", ErrRecordTooLarge, len(line), q.maxWALRecordBytes)
		}
		lastSeq = nextSeq
		validCount++
		combined = append(combined, line...)
	}
	q.statsSerializeNanos.Add(time.Since(tSer).Nanoseconds())
	if len(combined) == 0 {
		q.walQueueMu.Unlock()
		return persistTicket{}, nil
	}
	q.walNextSeq = lastSeq
	if q.walPendingBatch == nil {
		q.walPendingBatch = &walBatch{done: make(chan struct{})}
	}
	batch := q.walPendingBatch
	batch.entries = append(batch.entries, walPendingEntry{seq: lastSeq, line: combined})
	q.walRecordsSinceCompact += validCount
	q.walQueueMu.Unlock()
	q.statsPersistCalls.Add(1)
	return persistTicket{seq: lastSeq, batch: batch}, nil
}

func (q *Queue) preparePersistPurgeLocked(purgedIDs []string) (persistTicket, error) {
	if q.storagePath == "" || len(purgedIDs) == 0 {
		return persistTicket{}, nil
	}
	if q.storageAmbiguous.Load() {
		return persistTicket{}, ErrStorageSyncAmbiguous
	}
	if q.legacyFullSnapshot || (!q.disableAutoCompaction && q.compactionThreshold > 0 && q.walRecordsSinceCompact >= q.compactionThreshold) {
		if err := q.compactSnapshotLocked(); err == nil {
			return persistTicket{legacyDone: true}, nil
		} else if q.legacyFullSnapshot || !errors.Is(err, ErrRecordTooLarge) {
			return persistTicket{}, err
		}
	}
	tSer := time.Now()
	q.walQueueMu.Lock()
	nextSeq := q.walNextSeq + 1
	line, err := encodeWALRecordLine("purge", nextSeq, purgedIDs)
	q.statsSerializeNanos.Add(time.Since(tSer).Nanoseconds())
	if err != nil {
		q.walQueueMu.Unlock()
		return persistTicket{}, err
	}
	if q.maxWALRecordBytes > 0 && len(line) > q.maxWALRecordBytes {
		q.walQueueMu.Unlock()
		return persistTicket{}, fmt.Errorf("%w: WAL purge record size %d bytes exceeds MaxWALRecordBytes (%d)", ErrRecordTooLarge, len(line), q.maxWALRecordBytes)
	}
	q.walNextSeq = nextSeq
	if q.walPendingBatch == nil {
		q.walPendingBatch = &walBatch{done: make(chan struct{})}
	}
	batch := q.walPendingBatch
	batch.entries = append(batch.entries, walPendingEntry{seq: nextSeq, line: line})
	q.walRecordsSinceCompact++
	q.walQueueMu.Unlock()
	q.statsPersistCalls.Add(1)
	return persistTicket{seq: nextSeq, batch: batch}, nil
}

func (q *Queue) commitPersistTicket(ticket persistTicket) error {
	if q.storagePath == "" || ticket.legacyDone || ticket.seq == 0 || ticket.batch == nil {
		return nil
	}
	batch := ticket.batch
	select {
	case <-batch.done:
		return batch.err
	default:
	}

	q.persistMu.Lock()
	select {
	case <-batch.done:
		q.persistMu.Unlock()
		return batch.err
	default:
	}

	q.walQueueMu.Lock()
	if q.walPendingBatch == batch {
		q.walPendingBatch = nil
	}
	pending := batch.entries
	recordsSinceCompact := q.walRecordsSinceCompact
	q.walQueueMu.Unlock()

	if len(pending) == 0 {
		close(batch.done)
		q.persistMu.Unlock()
		return nil
	}

	if q.storageAmbiguous.Load() {
		batch.err = ErrStorageSyncAmbiguous
		close(batch.done)
		q.persistMu.Unlock()
		return ErrStorageSyncAmbiguous
	}

	totalBytes := 0
	var maxSeq uint64
	for _, e := range pending {
		totalBytes += len(e.line)
		if e.seq > maxSeq {
			maxSeq = e.seq
		}
	}
	buf := make([]byte, 0, totalBytes)
	for _, e := range pending {
		buf = append(buf, e.line...)
	}

	if q.storageFile == nil {
		if err := q.ensureStorageFileOpenLocked(); err != nil {
			batch.err = err
			close(batch.done)
			q.persistMu.Unlock()
			return err
		}
	}

	var preWriteOffset int64 = -1
	if info, statErr := q.storageFile.Stat(); statErr == nil {
		preWriteOffset = info.Size()
	}

	if err := q.injectStorageFault(FaultOpWALShortWrite, buf); err != nil {
		// Simulate an OS/filesystem torn tail write (incomplete frame without trailing newline).
		half := len(buf) / 2
		if half == 0 && len(buf) > 1 {
			half = 1
		}
		if half > 0 {
			_, _ = q.storageFile.Write(buf[:half])
			_ = q.storageFile.Sync()
		}
		batch.err = err
		close(batch.done)
		q.persistMu.Unlock()
		return err
	}

	if err := q.injectStorageFault(FaultOpWALWrite, buf); err != nil {
		batch.err = err
		close(batch.done)
		q.persistMu.Unlock()
		return err
	}

	n, writeErr := q.storageFile.Write(buf)
	if writeErr != nil || n != len(buf) {
		if writeErr == nil {
			writeErr = io.ErrShortWrite
		}
		if preWriteOffset >= 0 {
			_ = q.storageFile.Truncate(preWriteOffset)
		}
		batch.err = writeErr
		close(batch.done)
		q.persistMu.Unlock()
		return writeErr
	}

	if ambigErr := q.injectStorageFault(FaultOpWALSyncAmbiguous, buf); ambigErr != nil {
		// Complete WAL frame(s) have reached the underlying file, and synchronization then failed
		// without reverting the written bytes. Mark this Queue owner fail-closed until reopened.
		q.storageAmbiguous.Store(true)
		wrapped := fmt.Errorf("%w: %v", ErrStorageSyncAmbiguous, ambigErr)
		batch.err = wrapped
		close(batch.done)
		q.persistMu.Unlock()
		return wrapped
	}

	tSync := time.Now()
	syncErr := q.injectStorageFault(FaultOpWALSync, buf)
	if syncErr == nil {
		syncErr = q.storageFile.Sync()
	}
	q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	if syncErr != nil {
		if preWriteOffset < 0 || q.storageFile.Truncate(preWriteOffset) != nil {
			q.storageAmbiguous.Store(true)
			syncErr = fmt.Errorf("%w: %v", ErrStorageSyncAmbiguous, syncErr)
		}
		batch.err = syncErr
		close(batch.done)
		q.persistMu.Unlock()
		return syncErr
	}

	q.statsSyncCalls.Add(1)
	q.statsBytesWritten.Add(int64(len(buf)))
	if len(pending) > 1 {
		q.statsBatchCoalesced.Add(int64(len(pending) - 1))
	}
	q.walSyncedSeq = maxSeq
	batch.err = nil
	close(batch.done)
	shouldCompact := !q.disableAutoCompaction && q.compactionThreshold > 0 && recordsSinceCompact >= q.compactionThreshold
	q.persistMu.Unlock()

	if shouldCompact {
		q.mu.Lock()
		if !q.closed && !q.storageAmbiguous.Load() && !q.disableAutoCompaction && q.compactionThreshold > 0 && q.walRecordsSinceCompact >= q.compactionThreshold {
			_ = q.compactSnapshotLocked()
		}
		q.mu.Unlock()
	}
	return nil
}

func (q *Queue) persistFullSnapshotLegacyLocked() error {
	if q.storagePath == "" {
		return nil
	}
	if q.storageAmbiguous.Load() {
		return ErrStorageSyncAmbiguous
	}
	q.statsPersistCalls.Add(1)
	tSer := time.Now()
	list := make([]*Job, 0, len(q.order))
	for _, id := range q.order {
		if j, ok := q.jobs[id]; ok {
			list = append(list, j)
		}
	}
	encoded, err := json.Marshal(list)
	q.statsSerializeNanos.Add(time.Since(tSer).Nanoseconds())
	if err != nil {
		return err
	}
	if q.maxWALRecordBytes > 0 && len(encoded) > q.maxWALRecordBytes {
		return fmt.Errorf("%w: legacy snapshot size %d bytes exceeds MaxWALRecordBytes (%d)", ErrRecordTooLarge, len(encoded), q.maxWALRecordBytes)
	}
	if err := q.injectStorageFault(FaultOpTempOpen, encoded); err != nil {
		return err
	}
	tmp := q.storagePath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := q.injectStorageFault(FaultOpTempWrite, encoded); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		return err
	}
	tSync := time.Now()
	if err := q.injectStorageFault(FaultOpTempSync, encoded); err != nil {
		q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
		_ = f.Close()
		return err
	}
	q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	q.statsSyncCalls.Add(1)
	q.statsBytesWritten.Add(int64(len(encoded)))
	if err := f.Close(); err != nil {
		return err
	}
	if err := q.injectStorageFault(FaultOpRename, encoded); err != nil {
		return err
	}
	if err := os.Rename(tmp, q.storagePath); err != nil {
		return err
	}
	if dirFile, err := os.Open(filepath.Dir(q.storagePath)); err == nil {
		tDirSync := time.Now()
		_ = dirFile.Sync()
		q.statsSyncNanos.Add(time.Since(tDirSync).Nanoseconds())
		q.statsDirSyncCalls.Add(1)
		_ = dirFile.Close()
	}
	return nil
}

func (q *Queue) compactSnapshotLocked() error {
	if q.storagePath == "" {
		return nil
	}
	if q.storageAmbiguous.Load() {
		return ErrStorageSyncAmbiguous
	}
	if q.legacyFullSnapshot {
		return q.persistFullSnapshotLegacyLocked()
	}
	q.persistMu.Lock()
	defer q.persistMu.Unlock()

	q.walQueueMu.Lock()
	snapshotSeq := q.walNextSeq
	q.walQueueMu.Unlock()

	q.statsPersistCalls.Add(1)
	tSer := time.Now()
	list := make([]*Job, 0, len(q.order))
	for _, id := range q.order {
		if j, ok := q.jobs[id]; ok {
			list = append(list, j)
		}
	}
	var epochsCopy map[string]uint64
	if len(q.resourceEpochs) > 0 {
		epochsCopy = make(map[string]uint64, len(q.resourceEpochs))
		for rk, ep := range q.resourceEpochs {
			epochsCopy[rk] = ep
		}
	}
	snapPayload := walSnapshotPayload{
		Version:        WALFormatVersion,
		SnapshotWALSeq: snapshotSeq,
		ResourceEpochs: epochsCopy,
		Jobs:           list,
	}
	line, err := encodeWALRecordLine("snapshot", snapshotSeq, snapPayload)
	q.statsSerializeNanos.Add(time.Since(tSer).Nanoseconds())
	if err != nil {
		return err
	}
	if q.maxWALRecordBytes > 0 && len(line) > q.maxWALRecordBytes {
		return fmt.Errorf("%w: compacted snapshot size %d bytes exceeds MaxWALRecordBytes (%d); purge completed jobs or increase MaxWALRecordBytes", ErrRecordTooLarge, len(line), q.maxWALRecordBytes)
	}

	if err := q.injectStorageFault(FaultOpTempOpen, line); err != nil {
		return err
	}
	tmp := q.storagePath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := q.injectStorageFault(FaultOpTempWrite, line); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	if err := q.invokeCompactionHook(CompactionAfterTempWriteBeforeSync); err != nil {
		_ = f.Close()
		return err
	}
	tSync := time.Now()
	if err := q.injectStorageFault(FaultOpTempSync, line); err != nil {
		q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
		_ = f.Close()
		return err
	}
	q.statsSyncNanos.Add(time.Since(tSync).Nanoseconds())
	q.statsSyncCalls.Add(1)
	q.statsBytesWritten.Add(int64(len(line)))
	if err := f.Close(); err != nil {
		return err
	}
	if err := q.invokeCompactionHook(CompactionAfterTempSyncBeforeRename); err != nil {
		return err
	}
	if err := q.injectStorageFault(FaultOpRename, line); err != nil {
		return err
	}
	// Close the active append handle right before atomic rename so if temp write/sync/rename fails,
	// the existing WAL file and handle remain intact.
	if q.storageFile != nil {
		_ = q.storageFile.Close()
		q.storageFile = nil
	}
	if err := os.Rename(tmp, q.storagePath); err != nil {
		_ = q.ensureStorageFileOpenLocked()
		return err
	}
	q.statsCompactions.Add(1)
	q.walQueueMu.Lock()
	if q.walPendingBatch != nil {
		close(q.walPendingBatch.done)
		q.walPendingBatch = nil
	}
	q.walSyncedSeq = snapshotSeq
	q.walRecordsSinceCompact = 0
	q.walQueueMu.Unlock()

	if err := q.invokeCompactionHook(CompactionAfterRenameBeforeDirSync); err != nil {
		_ = q.ensureStorageFileOpenLocked()
		return err
	}
	if err := q.injectStorageFault(FaultOpDirSync, line); err != nil {
		_ = q.ensureStorageFileOpenLocked()
		return err
	}
	if dirFile, err := os.Open(filepath.Dir(q.storagePath)); err == nil {
		tDirSync := time.Now()
		_ = dirFile.Sync()
		q.statsSyncNanos.Add(time.Since(tDirSync).Nanoseconds())
		q.statsDirSyncCalls.Add(1)
		_ = dirFile.Close()
	}
	if err := q.ensureStorageFileOpenLocked(); err != nil {
		return err
	}
	return q.invokeCompactionHook(CompactionAfterReopen)
}

func (q *Queue) persistLocked() error {
	return q.compactSnapshotLocked()
}

// Register registers a handler for jobType.
func (q *Queue) Register(jobType string, fn HandlerFunc) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.handlers[strings.TrimSpace(jobType)] = fn
}

// Use registers one or more JobMiddleware interceptors applied to all executed jobs.
func (q *Queue) Use(mw ...JobMiddleware) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.middlewares = append(q.middlewares, mw...)
}

func newJobID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "job_" + hex.EncodeToString(b[:])
}

// Enqueue submits a new job to the queue.
func (q *Queue) Enqueue(ctx context.Context, job Job) (Job, error) {
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	tLock := time.Now()
	q.mu.Lock()
	cloned, ticket, cancels, err := q.enqueuePrepareLocked(ctx, job, true)
	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()
	if err != nil {
		return Job{}, err
	}
	if err := q.commitPersistTicket(ticket); err != nil {
		q.mu.Lock()
		q.rollbackEnqueuedJobLocked(cloned.ID, cloned.DedupKey)
		q.restorePriorSnapshotsLocked(ticket.priorSnapshots)
		q.mu.Unlock()
		return Job{}, err
	}
	if ticket.deferredPendingID != "" {
		q.mu.Lock()
		if j, ok := q.jobs[ticket.deferredPendingID]; ok && j.Status == StatusPending {
			q.pendingSet[j.ID] = j
		}
		q.mu.Unlock()
	}
	for _, cancelFn := range cancels {
		cancelFn(ErrJobCancelled)
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	if q.hasObserver.Load() {
		q.emitEvent(ctx, "queue.job.enqueued", map[string]any{
			"job_id":   cloned.ID,
			"job_type": cloned.Type,
			"queue":    cloned.Queue,
			"priority": cloned.Priority,
			"batch_id": cloned.BatchID,
			"chain_id": cloned.ChainID,
		})
	}
	return cloned, nil
}

func (q *Queue) restorePriorSnapshotsLocked(priors []Job) {
	for _, snap := range priors {
		if existing, ok := q.jobs[snap.ID]; ok && existing != nil {
			*existing = snap.Clone()
			q.syncJobIndexesLocked(existing)
		}
	}
}

func (q *Queue) rollbackEnqueuedJobLocked(jobID, dedupKey string) {
	delete(q.jobs, jobID)
	delete(q.pendingSet, jobID)
	delete(q.activeSet, jobID)
	if dedupKey != "" && q.dedupActive[dedupKey] == jobID {
		delete(q.dedupActive, dedupKey)
	}
	for i := len(q.order) - 1; i >= 0; i-- {
		if q.order[i] == jobID {
			q.order = append(q.order[:i], q.order[i+1:]...)
			break
		}
	}
}

func (q *Queue) enqueueLocked(ctx context.Context, job Job) (Job, error) {
	cloned, ticket, cancels, err := q.enqueuePrepareLocked(ctx, job, false)
	if err != nil {
		return Job{}, err
	}
	if err := q.commitPersistTicket(ticket); err != nil {
		q.rollbackEnqueuedJobLocked(cloned.ID, cloned.DedupKey)
		q.restorePriorSnapshotsLocked(ticket.priorSnapshots)
		return Job{}, err
	}
	for _, cancelFn := range cancels {
		cancelFn(ErrJobCancelled)
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	return cloned, nil
}

func (q *Queue) enqueuePrepareLocked(ctx context.Context, job Job, deferPendingUntilSync bool) (Job, persistTicket, []context.CancelCauseFunc, error) {
	if q.closed {
		return Job{}, persistTicket{}, nil, ErrQueueClosed
	}
	jobType := strings.TrimSpace(job.Type)
	if jobType == "" {
		return Job{}, persistTicket{}, nil, errors.New("queue: job Type is required")
	}
	queueName := strings.TrimSpace(job.Queue)
	if queueName == "" {
		queueName = "default"
	}

	job.TenantID = strings.TrimSpace(job.TenantID)
	job.ResourceKey = strings.TrimSpace(job.ResourceKey)
	job.CreatedBy = strings.TrimSpace(job.CreatedBy)
	job.CorrelationID = strings.TrimSpace(job.CorrelationID)

	if job.DedupKey != "" {
		if existingID, ok := q.dedupActive[job.DedupKey]; ok {
			if existing := q.jobs[existingID]; existing != nil && isJobActiveForDedup(existing.Status) {
				return Job{}, persistTicket{}, nil, ErrDuplicateJob
			}
			delete(q.dedupActive, job.DedupKey)
		}
	}

	now := time.Now().UTC()
	if job.ID == "" {
		job.ID = newJobID()
	}

	var cancelledRunningCancels []context.CancelCauseFunc
	var mutatedJobs []*Job
	var priorSnapshots []Job
	if job.ResourceKey != "" && job.ConflictPolicy != "" && job.ConflictPolicy != ConflictAllow {
		for _, existing := range q.activeSet {
			if existing == nil || existing.ResourceKey != job.ResourceKey || existing.TenantID != job.TenantID {
				continue
			}
			if !isJobActiveForResource(existing.Status) {
				continue
			}
			if existing.Status == StatusUncertain {
				return Job{}, persistTicket{}, nil, fmt.Errorf("%w: resource %q has unresolved uncertain job %s requiring reconciliation before new operations", ErrConflictingJob, job.ResourceKey, existing.ID)
			}
			if job.ConflictPolicy == ConflictReject {
				return Job{}, persistTicket{}, nil, fmt.Errorf("%w: resource %q already has active job %s (%s)", ErrConflictingJob, job.ResourceKey, existing.ID, existing.Status)
			}
		}
		if job.ConflictPolicy == ConflictCancelPrevious {
			for _, existing := range q.activeSet {
				if existing == nil || existing.ResourceKey != job.ResourceKey || existing.TenantID != job.TenantID {
					continue
				}
				if !isJobActiveForResource(existing.Status) {
					continue
				}
				reason := "superseded by job " + job.ID
				if existing.Status == StatusPending {
					priorSnapshots = append(priorSnapshots, existing.Clone())
					existing.Status = StatusCancelled
					existing.CancelRequestedAt = now
					existing.CancelledAt = now
					existing.CancelReason = reason
					existing.CancelAcknowledged = true
					existing.UpdatedAt = now
					q.syncJobIndexesLocked(existing)
					q.appendJobEventLocked(existing, "job.cancelled", reason, "", existing.Progress, nil)
					mutatedJobs = append(mutatedJobs, existing)
				} else if existing.Status == StatusRunning {
					priorSnapshots = append(priorSnapshots, existing.Clone())
					existing.Status = StatusCancelling
					existing.CancelRequestedAt = now
					existing.CancelReason = reason
					existing.UpdatedAt = now
					q.syncJobIndexesLocked(existing)
					q.appendJobEventLocked(existing, "job.cancelling", reason, "", existing.Progress, nil)
					if cancelFn, ok := q.activeCancels[existing.ID]; ok && cancelFn != nil {
						cancelledRunningCancels = append(cancelledRunningCancels, cancelFn)
					}
					mutatedJobs = append(mutatedJobs, existing)
				}
			}
		}
	}

	if len(q.pendingSet) >= q.maxPending {
		q.restorePriorSnapshotsLocked(priorSnapshots)
		return Job{}, persistTicket{}, nil, ErrQueueCapacityExceeded
	}

	job.Type = jobType
	job.Queue = queueName
	job.Status = StatusPending
	job.Attempts = 0
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = q.defaultMaxRetries
	}
	if job.RunAt.IsZero() {
		job.RunAt = now
	}
	job.Seq = q.seq.Add(1)
	job.CreatedAt = now
	job.UpdatedAt = now

	stored := job.Clone()
	q.appendJobEventLocked(&stored, "job.enqueued", "Job accepted into queue "+queueName, "", 0, nil)
	q.jobs[stored.ID] = &stored
	q.activeSet[stored.ID] = &stored
	holdPending := deferPendingUntilSync && q.storagePath != "" && !q.legacyFullSnapshot
	if !holdPending {
		q.pendingSet[stored.ID] = &stored
	}
	if stored.DedupKey != "" {
		q.dedupActive[stored.DedupKey] = stored.ID
	}
	q.order = append(q.order, stored.ID)
	mutatedJobs = append(mutatedJobs, &stored)
	ticket, err := q.preparePersistJobsLocked(mutatedJobs...)
	if err != nil {
		q.rollbackEnqueuedJobLocked(stored.ID, stored.DedupKey)
		q.restorePriorSnapshotsLocked(priorSnapshots)
		return Job{}, persistTicket{}, nil, err
	}
	ticket.priorSnapshots = priorSnapshots
	if holdPending {
		ticket.deferredPendingID = stored.ID
	}
	return stored.Clone(), ticket, cancelledRunningCancels, nil
}

// Get retrieves a job by ID.
func (q *Queue) Get(id string) (Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok {
		return Job{}, false
	}
	return j.Clone(), true
}

// UpdateProgress updates a job's progress percentage (0..100) and status message.
func (q *Queue) UpdateProgress(ctx context.Context, jobID string, pct int, message string) error {
	return q.updateProgressWithLease(ctx, jobID, 0, "", pct, message)
}

func (q *Queue) updateProgressWithLease(ctx context.Context, jobID string, leaseEpoch uint64, leaseToken string, pct int, message string) error {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.mu.Unlock()
		return ErrJobNotFound
	}
	if leaseEpoch > 0 || leaseToken != "" {
		if err := q.verifyJobLeaseLocked(j, leaseEpoch, leaseToken); err != nil {
			q.mu.Unlock()
			return err
		}
	}
	now := time.Now().UTC()
	j.Progress = pct
	j.ProgressMessage = message
	j.HeartbeatAt = now
	j.UpdatedAt = now
	q.appendJobEventLocked(j, "job.progress", message, "", pct, nil)
	q.mu.Unlock()

	q.emitEvent(ctx, "queue.job.progress", map[string]any{
		"job_id":   jobID,
		"progress": pct,
		"message":  message,
	})
	return nil
}

// TouchJob refreshes a running job's heartbeat timestamp so stale-lease reapers know it is alive.
func (q *Queue) TouchJob(jobID string) error {
	return q.touchJobWithLease(jobID, 0, "")
}

func (q *Queue) touchJobWithLease(jobID string, leaseEpoch uint64, leaseToken string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok {
		return ErrJobNotFound
	}
	if leaseEpoch > 0 || leaseToken != "" {
		if err := q.verifyJobLeaseLocked(j, leaseEpoch, leaseToken); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	j.HeartbeatAt = now
	j.UpdatedAt = now
	return nil
}

// List returns all jobs (optionally filtered by status), newest first.
func (q *Queue) List(statusFilter JobStatus) []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Job, 0, len(q.order))
	for i := len(q.order) - 1; i >= 0; i-- {
		if j, ok := q.jobs[q.order[i]]; ok {
			if statusFilter == "" || j.Status == statusFilter {
				out = append(out, j.Clone())
			}
		}
	}
	return out
}

// PauseQueue pauses worker claiming for a named queue (e.g. "exports").
func (q *Queue) PauseQueue(queueName string) {
	q.mu.Lock()
	q.paused[strings.TrimSpace(queueName)] = true
	q.mu.Unlock()
}

// ResumeQueue resumes worker claiming for a paused named queue.
func (q *Queue) ResumeQueue(queueName string) {
	q.mu.Lock()
	delete(q.paused, strings.TrimSpace(queueName))
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	q.mu.Unlock()
}

// ProcessNext claims and executes the highest-priority due pending job across all non-paused queues.
// It returns (true, nil) if a job was executed (even if the job itself failed and was retried/marked failed),
// or (false, nil) if no due job was ready.
func (q *Queue) ProcessNext(ctx context.Context) (bool, error) {
	return q.ProcessNextFromQueues(ctx)
}

// ProcessNextFromQueues claims and executes the highest-priority due pending job from the specified named queues
// (or any non-paused queue if queues is empty).
// Ordering: Priority DESC -> RunAt ASC -> Seq ASC.
func (q *Queue) ProcessNextFromQueues(ctx context.Context, queues ...string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	now := time.Now().UTC()

	var allowed map[string]bool
	if len(queues) > 0 {
		allowed = make(map[string]bool, len(queues))
		for _, qn := range queues {
			if trimmed := strings.TrimSpace(qn); trimmed != "" {
				allowed[trimmed] = true
			}
		}
	}

	tClaimLock := time.Now()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false, ErrQueueClosed
	}

	var runningByQueue map[string]int
	var runningByTenant map[string]int
	var activeResources map[string]bool

	if len(q.maxConcurrentPerQueue) > 0 || q.maxConcurrentPerTenant > 0 {
		runningByQueue = make(map[string]int)
		runningByTenant = make(map[string]int)
	}
	activeResources = make(map[string]bool)

	for _, existing := range q.activeSet {
		if existing == nil {
			continue
		}
		if existing.Status == StatusRunning || existing.Status == StatusCancelling {
			if runningByQueue != nil {
				qn := existing.Queue
				if qn == "" {
					qn = "default"
				}
				runningByQueue[qn]++
			}
			if runningByTenant != nil && existing.TenantID != "" {
				runningByTenant[existing.TenantID]++
			}
		}
		if existing.ResourceKey != "" && (existing.Status == StatusRunning || existing.Status == StatusCancelling || existing.Status == StatusUncertain) {
			activeResources[resourceScopeKey(existing.TenantID, existing.ResourceKey)] = true
		}
	}

	var claimed *Job
	for _, j := range q.pendingSet {
		if j == nil || j.Status != StatusPending || now.Before(j.RunAt) {
			continue
		}
		qName := j.Queue
		if qName == "" {
			qName = "default"
		}
		if len(q.paused) > 0 && q.paused[qName] {
			continue
		}
		if len(allowed) > 0 && !allowed[qName] {
			continue
		}
		if len(q.maxConcurrentPerQueue) > 0 {
			if limit := q.maxConcurrentPerQueue[qName]; limit > 0 && runningByQueue[qName] >= limit {
				continue
			}
		}
		if q.maxConcurrentPerTenant > 0 && j.TenantID != "" && runningByTenant[j.TenantID] >= q.maxConcurrentPerTenant {
			continue
		}
		if j.ResourceKey != "" && j.ConflictPolicy != "" && j.ConflictPolicy != ConflictAllow {
			if activeResources[resourceScopeKey(j.TenantID, j.ResourceKey)] {
				continue
			}
			if j.ConflictPolicy == ConflictSerialize && q.hasEarlierPendingOnResourceLocked(j) {
				continue
			}
		}
		if claimed == nil || isHigherPriorityCandidate(j, claimed) {
			claimed = j
		}
	}

	if claimed == nil {
		q.statsMutexHoldNanos.Add(time.Since(tClaimLock).Nanoseconds())
		q.mu.Unlock()
		return false, nil
	}

	preClaimSnapshot := claimed.Clone()
	var prevResourceEpoch uint64
	var claimedResourceScope string
	claimed.Status = StatusRunning
	claimed.Attempts++
	claimed.LeaseEpoch++
	if claimed.ResourceKey != "" {
		claimedResourceScope = resourceScopeKey(claimed.TenantID, claimed.ResourceKey)
		prevResourceEpoch = q.resourceEpochs[claimedResourceScope]
		q.resourceEpochs[claimedResourceScope]++
		claimed.ResourceEpoch = q.resourceEpochs[claimedResourceScope]
	}
	claimed.LeaseToken = newLeaseToken()
	claimed.UpdatedAt = now
	claimed.HeartbeatAt = now
	q.syncJobIndexesLocked(claimed)
	q.appendJobEventLocked(claimed, "job.started", fmt.Sprintf("Job execution started (attempt %d, lease epoch %d)", claimed.Attempts, claimed.LeaseEpoch), "", claimed.Progress, map[string]string{
		"attempt":        strconv.Itoa(claimed.Attempts),
		"lease_epoch":    strconv.FormatUint(claimed.LeaseEpoch, 10),
		"resource_epoch": strconv.FormatUint(claimed.ResourceEpoch, 10),
	})
	baseHandler := q.handlers[claimed.Type]
	var mws []JobMiddleware
	if len(q.middlewares) > 0 {
		mws = append([]JobMiddleware(nil), q.middlewares...)
	}

	jobCancelCtx, cancelJobCause := context.WithCancelCause(ctx)
	q.activeCancels[claimed.ID] = cancelJobCause

	jobSnapshot := claimed.Clone()
	claimTicket, claimPrepErr := q.preparePersistJobsLocked(claimed)
	if claimPrepErr != nil {
		cancelJobCause(nil)
		delete(q.activeCancels, claimed.ID)
		*claimed = preClaimSnapshot
		if claimedResourceScope != "" {
			if prevResourceEpoch == 0 {
				delete(q.resourceEpochs, claimedResourceScope)
			} else {
				q.resourceEpochs[claimedResourceScope] = prevResourceEpoch
			}
		}
		q.syncJobIndexesLocked(claimed)
		q.statsMutexHoldNanos.Add(time.Since(tClaimLock).Nanoseconds())
		q.mu.Unlock()
		return false, claimPrepErr
	}
	q.statsMutexHoldNanos.Add(time.Since(tClaimLock).Nanoseconds())
	q.mu.Unlock()
	if claimCommitErr := q.commitPersistTicket(claimTicket); claimCommitErr != nil {
		cancelJobCause(nil)
		q.mu.Lock()
		delete(q.activeCancels, jobSnapshot.ID)
		if cur, ok := q.jobs[jobSnapshot.ID]; ok && cur.LeaseEpoch == jobSnapshot.LeaseEpoch {
			*cur = preClaimSnapshot
			if claimedResourceScope != "" && q.resourceEpochs[claimedResourceScope] == jobSnapshot.ResourceEpoch {
				if prevResourceEpoch == 0 {
					delete(q.resourceEpochs, claimedResourceScope)
				} else {
					q.resourceEpochs[claimedResourceScope] = prevResourceEpoch
				}
			}
			q.syncJobIndexesLocked(cur)
		}
		q.mu.Unlock()
		return false, claimCommitErr
	}

	var execErr error
	var jobCause error
	if baseHandler == nil {
		execErr = fmt.Errorf("%w: %s", ErrUnknownJobType, jobSnapshot.Type)
		cancelJobCause(nil)
	} else {
		wrapped := baseHandler
		for i := len(mws) - 1; i >= 0; i-- {
			wrapped = mws[i](wrapped)
		}
		timeout := q.jobTimeout
		if jobSnapshot.Timeout > 0 {
			timeout = jobSnapshot.Timeout
		}
		jctx, cancelTimeout := context.WithTimeout(jobCancelCtx, timeout)
		jctx = context.WithValue(jctx, jobContextKey{}, activeJobHandle{
			queue:         q,
			jobID:         jobSnapshot.ID,
			tenantID:      jobSnapshot.TenantID,
			resourceKey:   jobSnapshot.ResourceKey,
			leaseEpoch:    jobSnapshot.LeaseEpoch,
			resourceEpoch: jobSnapshot.ResourceEpoch,
			leaseToken:    jobSnapshot.LeaseToken,
		})
		execErr = invokeJobSafe(jctx, wrapped, jobSnapshot)
		jobCause = context.Cause(jobCancelCtx)
		cancelTimeout()
		cancelJobCause(nil)
	}

	finishTime := time.Now().UTC()
	durMS := float64(finishTime.Sub(now).Microseconds()) / 1000.0
	hasObs := q.hasObserver.Load()
	var outcomeEvent string
	var outcomeMeta map[string]any

	var nextChainStep *Job
	var chainCompletedID string
	var chainFailedID string

	var batchCallbackFn func()

	tFinishLock := time.Now()
	q.mu.Lock()
	delete(q.activeCancels, jobSnapshot.ID)
	current, exists := q.jobs[jobSnapshot.ID]
	if !exists {
		q.statsMutexHoldNanos.Add(time.Since(tFinishLock).Nanoseconds())
		q.mu.Unlock()
		return true, nil
	}
	// Fenced worker lease verification: if the job's lease epoch or token moved on
	// (e.g. reaped and re-claimed while this worker was stalled), reject stale completion/failure writes.
	if current.LeaseEpoch != jobSnapshot.LeaseEpoch || current.LeaseToken != jobSnapshot.LeaseToken {
		q.statsMutexHoldNanos.Add(time.Since(tFinishLock).Nanoseconds())
		q.mu.Unlock()
		return true, nil
	}
	if errors.Is(execErr, ErrStorageSyncAmbiguous) || q.storageAmbiguous.Load() {
		q.statsMutexHoldNanos.Add(time.Since(tFinishLock).Nanoseconds())
		q.mu.Unlock()
		if execErr != nil {
			return false, execErr
		}
		return false, ErrStorageSyncAmbiguous
	}
	current.UpdatedAt = finishTime
	current.LeaseToken = ""

	var chainCancels []context.CancelCauseFunc
	wasCancelling := current.Status == StatusCancelling || errors.Is(jobCause, ErrJobCancelled) || errors.Is(execErr, ErrJobCancelled)
	if errors.Is(execErr, ErrUncertainOutcome) || hasInFlightExternalEffect(current.Effects) {
		current.Status = StatusUncertain
		current.CancelAcknowledged = false
		errMsg := ErrUncertainOutcome.Error()
		if execErr != nil {
			errMsg = execErr.Error()
		}
		current.LastError = errMsg
		q.syncJobIndexesLocked(current)
		q.appendJobEventLocked(current, "job.uncertain", "Job halted with uncertain external effect outcome: "+errMsg, "", current.Progress, nil)
		if hasObs {
			outcomeEvent = "queue.job.uncertain"
			outcomeMeta = map[string]any{
				"job_id":      current.ID,
				"job_type":    current.Type,
				"queue":       current.Queue,
				"error":       errMsg,
				"duration_ms": durMS,
			}
		}
	} else if execErr == nil {
		// Handler completed all work without error and with no in-flight external effects.
		// Even if a cancel request arrived concurrently (wasCancelling), the work actually finished,
		// so we record StatusCompleted with CancelAcknowledged = false while preserving CancelRequestedAt/CancelReason.
		current.Status = StatusCompleted
		current.Progress = 100
		current.LastError = ""
		current.CompletedAt = finishTime
		current.CancelAcknowledged = false
		q.syncJobIndexesLocked(current)
		q.totalProcessed.Add(1)
		if wasCancelling {
			q.appendJobEventLocked(current, "job.completed_despite_cancel_request", "Job completed before cancellation took effect", "", 100, map[string]string{
				"cancel_reason": current.CancelReason,
			})
		}
		q.appendJobEventLocked(current, "job.completed", "Job completed successfully", "", 100, nil)
		if hasObs {
			outcomeEvent = "queue.job.completed"
			outcomeMeta = map[string]any{
				"job_id":      current.ID,
				"job_type":    current.Type,
				"queue":       current.Queue,
				"attempts":    current.Attempts,
				"duration_ms": durMS,
			}
		}

		// Handle Sequential Job Chain continuation
		if len(current.ChainSteps) > 0 {
			next := current.ChainSteps[0].Clone()
			next.ChainID = current.ChainID
			if len(current.ChainSteps) > 1 {
				next.ChainSteps = current.ChainSteps[1:]
			} else {
				next.ChainSteps = nil
			}
			current.ChainSteps = nil
			enqStep, _, cc, err := q.enqueuePrepareLocked(ctx, next, false)
			if err == nil {
				nextChainStep = &enqStep
				chainCancels = cc
			}
		} else if current.ChainID != "" {
			chainCompletedID = current.ChainID
		}

		// Handle Fan-Out/Fan-In Batch completion accounting
		if current.BatchID != "" {
			batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, current.BatchID, current.Clone(), true)
		}
	} else if wasCancelling {
		current.Status = StatusCancelled
		current.CancelledAt = finishTime
		current.CancelAcknowledged = true
		if current.CancelRequestedAt.IsZero() {
			current.CancelRequestedAt = finishTime
		}
		if current.CancelReason == "" && execErr != nil {
			current.CancelReason = execErr.Error()
		}
		q.syncJobIndexesLocked(current)
		q.appendJobEventLocked(current, "job.cancelled", "Job cancelled and worker exited cleanly", "", current.Progress, map[string]string{
			"reason": current.CancelReason,
		})
		if hasObs {
			outcomeEvent = "queue.job.cancelled"
			outcomeMeta = map[string]any{
				"job_id":      current.ID,
				"job_type":    current.Type,
				"queue":       current.Queue,
				"reason":      current.CancelReason,
				"duration_ms": durMS,
			}
		}
		if current.ChainID != "" {
			chainFailedID = current.ChainID
		}
		if current.BatchID != "" {
			batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, current.BatchID, current.Clone(), false)
		}
	} else {
		var retryAfter *retryAfterError
		var permErr *permanentError
		isPerm := errors.As(execErr, &permErr) || errors.Is(execErr, ErrUnknownJobType)

		if errors.As(execErr, &retryAfter) {
			if retryAfter.deferAttempt && current.Attempts > 0 {
				current.Attempts--
			}
			current.Status = StatusPending
			current.LastError = retryAfter.Error()
			current.RunAt = finishTime.Add(retryAfter.delay)
			q.syncJobIndexesLocked(current)
			q.totalRetried.Add(1)
			q.appendJobEventLocked(current, "job.retried", retryAfter.Error(), "", current.Progress, nil)
			outcomeEvent = "queue.job.retried"
		} else if !isPerm && current.Attempts < current.MaxAttempts {
			current.Status = StatusPending
			current.LastError = execErr.Error()
			backoff := q.computeBackoff(current.Attempts)
			current.RunAt = finishTime.Add(backoff)
			q.syncJobIndexesLocked(current)
			q.totalRetried.Add(1)
			q.appendJobEventLocked(current, "job.retried", execErr.Error(), "", current.Progress, nil)
			outcomeEvent = "queue.job.retried"
		} else {
			current.Status = StatusFailed
			current.LastError = execErr.Error()
			q.syncJobIndexesLocked(current)
			q.totalFailed.Add(1)
			q.appendJobEventLocked(current, "job.failed", execErr.Error(), "", current.Progress, nil)
			outcomeEvent = "queue.job.failed"
			if current.ChainID != "" {
				chainFailedID = current.ChainID
			}
			if current.BatchID != "" {
				batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, current.BatchID, current.Clone(), false)
			}
		}
		if hasObs {
			outcomeMeta = map[string]any{
				"job_id":      current.ID,
				"job_type":    current.Type,
				"queue":       current.Queue,
				"attempts":    current.Attempts,
				"duration_ms": durMS,
				"error":       execErr.Error(),
			}
		}
	}
	finishTicket, finishPrepErr := q.preparePersistJobsLocked(current)
	q.statsMutexHoldNanos.Add(time.Since(tFinishLock).Nanoseconds())
	q.mu.Unlock()
	if finishPrepErr != nil && errors.Is(finishPrepErr, ErrStorageSyncAmbiguous) {
		return false, finishPrepErr
	}
	if finishCommitErr := q.commitPersistTicket(finishTicket); finishCommitErr != nil && errors.Is(finishCommitErr, ErrStorageSyncAmbiguous) {
		return false, finishCommitErr
	}
	for _, cancelFn := range chainCancels {
		cancelFn(ErrJobCancelled)
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}

	if hasObs && outcomeEvent != "" {
		q.emitEvent(ctx, outcomeEvent, outcomeMeta)
	}
	if nextChainStep != nil {
		q.emitEvent(ctx, "queue.job.enqueued", map[string]any{
			"job_id":   nextChainStep.ID,
			"job_type": nextChainStep.Type,
			"chain_id": nextChainStep.ChainID,
		})
	}
	if chainCompletedID != "" {
		q.emitEvent(ctx, "queue.chain.completed", map[string]any{"chain_id": chainCompletedID})
	}
	if chainFailedID != "" {
		q.emitEvent(ctx, "queue.chain.failed", map[string]any{"chain_id": chainFailedID})
	}
	if batchCallbackFn != nil {
		batchCallbackFn()
	}
	return true, nil
}

func isHigherPriorityCandidate(candidate, current *Job) bool {
	if candidate.Priority != current.Priority {
		return candidate.Priority > current.Priority
	}
	if !candidate.RunAt.Equal(current.RunAt) {
		return candidate.RunAt.Before(current.RunAt)
	}
	return candidate.Seq < current.Seq
}

func (q *Queue) computeBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if !q.exponentialBackoff {
		return q.retryBackoff * time.Duration(attempt)
	}
	shift := attempt - 1
	if shift > 10 {
		shift = 10
	}
	base := q.retryBackoff * time.Duration(1<<shift)
	var b [4]byte
	_, _ = rand.Read(b[:])
	jitterMax := int64(base) / 4
	if jitterMax > 0 {
		jitter := int64(binary.LittleEndian.Uint32(b[:])) % jitterMax
		base += time.Duration(jitter)
	}
	return base
}

func invokeJobSafe(ctx context.Context, fn HandlerFunc, job Job) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("job panic: %v", rec)
		}
	}()
	return fn(ctx, job)
}

// StartWorkers starts n background worker goroutines that poll and process due jobs.
func (q *Queue) StartWorkers(ctx context.Context, n int) {
	if n <= 0 {
		n = 2
	}
	q.mu.Lock()
	if q.workersRunning || q.closed {
		q.mu.Unlock()
		return
	}
	q.workersRunning = true
	q.stopCh = make(chan struct{})
	stopCh := q.stopCh
	poll := q.pollInterval
	q.mu.Unlock()

	for i := 0; i < n; i++ {
		q.workerWG.Add(1)
		go func() {
			defer q.workerWG.Done()
			ticker := time.NewTicker(poll)
			defer ticker.Stop()
			for {
				select {
				case <-stopCh:
					return
				case <-ctx.Done():
					return
				case <-q.wakeCh:
					for {
						ran, err := q.ProcessNext(ctx)
						if err != nil || !ran {
							break
						}
					}
				case <-ticker.C:
					for {
						ran, err := q.ProcessNext(ctx)
						if err != nil || !ran {
							break
						}
					}
				}
			}
		}()
	}
}

// Shutdown stops background workers, compacts any uncompacted WAL mutations into a clean snapshot,
// releases the advisory writer lock, and waits for in-flight jobs to finish until ctx expires.
func (q *Queue) Shutdown(ctx context.Context) error {
	q.mu.Lock()
	if !q.workersRunning {
		q.closed = true
		if q.storagePath != "" && !q.storageAmbiguous.Load() && !q.legacyFullSnapshot && !q.disableAutoCompaction && q.walRecordsSinceCompact > 0 {
			_ = q.compactSnapshotLocked()
		}
		q.mu.Unlock()
		q.closeStorageFile()
		return nil
	}
	q.workersRunning = false
	q.closed = true
	close(q.stopCh)
	q.mu.Unlock()

	done := make(chan struct{})
	go func() {
		q.workerWG.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		q.mu.Lock()
		if q.storagePath != "" && !q.storageAmbiguous.Load() && !q.legacyFullSnapshot && !q.disableAutoCompaction && q.walRecordsSinceCompact > 0 {
			_ = q.compactSnapshotLocked()
		}
		q.mu.Unlock()
		q.closeStorageFile()
		return nil
	}
}

func (q *Queue) closeStorageFile() {
	q.persistMu.Lock()
	defer q.persistMu.Unlock()
	if q.storageFile != nil {
		_ = q.storageFile.Close()
		q.storageFile = nil
	}
	q.releaseStorageLock()
}

// ============================================================================
// Pillar 2: Compile-Time Generic Typed Jobs (RegisterTyped, DispatchTyped, DispatchStruct)
// & Built-In Job Middlewares (WithoutOverlapping, RateLimitJobs)
// ============================================================================

// TypedJob can be implemented by domain structs so they self-identify their job type name.
type TypedJob interface {
	JobType() string
}

// JobOption configures a Job during DispatchTyped or DispatchStruct.
type JobOption func(*Job)

// WithQueue assigns the job to a named queue (e.g. "critical", "billing", "emails").
func WithQueue(queueName string) JobOption {
	return func(j *Job) {
		j.Queue = strings.TrimSpace(queueName)
	}
}

// WithPriority sets the job's execution priority (e.g. PriorityCritical, PriorityHigh, PriorityLow).
func WithPriority(priority int) JobOption {
	return func(j *Job) {
		j.Priority = priority
	}
}

// WithDelay schedules the job to run after delay from now.
func WithDelay(delay time.Duration) JobOption {
	return func(j *Job) {
		if delay > 0 {
			j.RunAt = time.Now().UTC().Add(delay)
		}
	}
}

// WithRunAt schedules the job to run at a specific UTC timestamp.
func WithRunAt(runAt time.Time) JobOption {
	return func(j *Job) {
		j.RunAt = runAt.UTC()
	}
}

// WithDedupKey sets a uniqueness deduplication key while the job is pending or running.
func WithDedupKey(key string) JobOption {
	return func(j *Job) {
		j.DedupKey = strings.TrimSpace(key)
	}
}

// WithMaxAttempts overrides the maximum retry attempts for this job.
func WithMaxAttempts(maxAttempts int) JobOption {
	return func(j *Job) {
		j.MaxAttempts = maxAttempts
	}
}

// WithTimeout overrides the execution timeout for this job.
func WithTimeout(timeout time.Duration) JobOption {
	return func(j *Job) {
		j.Timeout = timeout
	}
}

// RegisterTyped registers a strongly-typed JSON job handler for jobType.
func RegisterTyped[T any](q *Queue, jobType string, fn func(ctx context.Context, payload T, job Job) error) {
	q.Register(jobType, func(ctx context.Context, job Job) error {
		var payload T
		if len(job.Data) > 0 {
			if err := json.Unmarshal(job.Data, &payload); err != nil {
				return PermanentError(fmt.Errorf("queue: decode typed job %q payload: %w", jobType, err))
			}
		} else if rawPayload, ok := job.Payload["__json__"]; ok && rawPayload != "" {
			if err := json.Unmarshal([]byte(rawPayload), &payload); err != nil {
				return PermanentError(fmt.Errorf("queue: decode typed job %q payload: %w", jobType, err))
			}
		}
		return fn(ctx, payload, job)
	})
}

// NewTypedJob constructs a Job value from a strongly-typed struct payload and optional JobOptions.
func NewTypedJob[T any](jobType string, payload T, opts ...JobOption) (Job, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Job{}, fmt.Errorf("queue: encode typed job %q: %w", jobType, err)
	}
	j := Job{
		Type: strings.TrimSpace(jobType),
		Data: encoded,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&j)
		}
	}
	return j, nil
}

// DispatchTyped serializes payload as JSON and enqueues a typed job of jobType.
func DispatchTyped[T any](ctx context.Context, q *Queue, jobType string, payload T, opts ...JobOption) (Job, error) {
	j, err := NewTypedJob(jobType, payload, opts...)
	if err != nil {
		return Job{}, err
	}
	return q.Enqueue(ctx, j)
}

// DispatchStruct enqueues any struct implementing TypedJob (`JobType() string`).
func DispatchStruct[T TypedJob](ctx context.Context, q *Queue, payload T, opts ...JobOption) (Job, error) {
	return DispatchTyped(ctx, q, payload.JobType(), payload, opts...)
}

// WithoutOverlapping returns a JobMiddleware that prevents concurrent execution of jobs sharing
// the same lock key (returned by keyFn). Overlapping jobs are smoothly deferred via RetryAfterError.
func WithoutOverlapping(keyFn func(Job) string, retryDelay time.Duration) JobMiddleware {
	if retryDelay <= 0 {
		retryDelay = 20 * time.Millisecond
	}
	var mu sync.Mutex
	active := make(map[string]bool)

	return func(next HandlerFunc) HandlerFunc {
		return func(ctx context.Context, job Job) error {
			lockKey := ""
			if keyFn != nil {
				lockKey = strings.TrimSpace(keyFn(job))
			}
			if lockKey == "" {
				return next(ctx, job)
			}
			mu.Lock()
			if active[lockKey] {
				mu.Unlock()
				return RetryAfterError(fmt.Errorf("queue: overlap lock held for %q", lockKey), retryDelay)
			}
			active[lockKey] = true
			mu.Unlock()

			defer func() {
				mu.Lock()
				delete(active, lockKey)
				mu.Unlock()
			}()
			return next(ctx, job)
		}
	}
}

// RateLimitJobs returns a sliding-window JobMiddleware that allows at most limit job executions
// per window, deferring excess jobs via RetryAfterError without consuming failure attempts.
func RateLimitJobs(limit int, window time.Duration) JobMiddleware {
	if limit <= 0 {
		limit = 1
	}
	if window <= 0 {
		window = time.Second
	}
	var mu sync.Mutex
	var timestamps []time.Time

	return func(next HandlerFunc) HandlerFunc {
		return func(ctx context.Context, job Job) error {
			now := time.Now()
			cutoff := now.Add(-window)
			mu.Lock()
			valid := timestamps[:0]
			for _, ts := range timestamps {
				if !ts.Before(cutoff) {
					valid = append(valid, ts)
				}
			}
			timestamps = valid
			if len(timestamps) >= limit {
				wait := window / time.Duration(limit)
				if wait < 5*time.Millisecond {
					wait = 5 * time.Millisecond
				}
				mu.Unlock()
				return RetryAfterError(errors.New("queue: job rate limit reached"), wait)
			}
			timestamps = append(timestamps, now)
			mu.Unlock()
			return next(ctx, job)
		}
	}
}

// ============================================================================
// Pillar 3: Workflow Orchestration — Sequential Job Chains & Fan-Out/Fan-In Batches
// ============================================================================

// JobChain represents a sequential pipeline of jobs where step N+1 is enqueued only after step N succeeds.
type JobChain struct {
	queue *Queue
	steps []Job
}

// NewChain creates a sequential JobChain bound to q.
func (q *Queue) NewChain(steps ...Job) *JobChain {
	cloned := make([]Job, 0, len(steps))
	for _, s := range steps {
		cloned = append(cloned, s.Clone())
	}
	return &JobChain{
		queue: q,
		steps: cloned,
	}
}

// Add appends another job step to the sequential chain.
func (c *JobChain) Add(step Job) *JobChain {
	c.steps = append(c.steps, step.Clone())
	return c
}

// Dispatch enqueues the first job in the chain with the remaining steps attached.
func (c *JobChain) Dispatch(ctx context.Context) (Job, error) {
	if len(c.steps) == 0 {
		return Job{}, errors.New("queue: cannot dispatch an empty job chain")
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	chainID := "chain_" + hex.EncodeToString(b[:])

	first := c.steps[0].Clone()
	first.ChainID = chainID
	if len(c.steps) > 1 {
		first.ChainSteps = make([]Job, len(c.steps)-1)
		for i, step := range c.steps[1:] {
			cp := step.Clone()
			cp.ChainID = chainID
			first.ChainSteps[i] = cp
		}
	}
	return c.queue.Enqueue(ctx, first)
}

// JobBatch coordinates a fan-out/fan-in group of parallel jobs with Then, Catch, and Finally hooks.
type JobBatch struct {
	queue     *Queue
	name      string
	jobs      []Job
	thenFn    func(ctx context.Context, b BatchState) error
	catchFn   func(ctx context.Context, b BatchState, failedJob Job) error
	finallyFn func(ctx context.Context, b BatchState) error
}

// NewBatch creates a new fan-out/fan-in JobBatch builder.
func (q *Queue) NewBatch(name string, jobs ...Job) *JobBatch {
	cloned := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		cloned = append(cloned, j.Clone())
	}
	return &JobBatch{
		queue: q,
		name:  strings.TrimSpace(name),
		jobs:  cloned,
	}
}

// Then registers a callback invoked when all jobs in the batch complete with zero permanent failures.
func (b *JobBatch) Then(fn func(ctx context.Context, state BatchState) error) *JobBatch {
	b.thenFn = fn
	return b
}

// Catch registers a callback invoked when the first job in the batch permanently fails.
func (b *JobBatch) Catch(fn func(ctx context.Context, state BatchState, failedJob Job) error) *JobBatch {
	b.catchFn = fn
	return b
}

// Finally registers a callback invoked once all jobs in the batch have finished (succeeded or failed).
func (b *JobBatch) Finally(fn func(ctx context.Context, state BatchState) error) *JobBatch {
	b.finallyFn = fn
	return b
}

// Dispatch registers the batch and enqueues all constituent jobs in parallel.
func (b *JobBatch) Dispatch(ctx context.Context) (BatchState, error) {
	if len(b.jobs) == 0 {
		return BatchState{}, errors.New("queue: cannot dispatch an empty job batch")
	}
	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])
	batchID := "batch_" + hex.EncodeToString(idBytes[:])
	now := time.Now().UTC()

	state := BatchState{
		ID:          batchID,
		Name:        b.name,
		TotalJobs:   len(b.jobs),
		PendingJobs: len(b.jobs),
		CreatedAt:   now,
	}

	b.queue.mu.Lock()
	b.queue.batches[batchID] = &batchRecord{
		state:     state,
		thenFn:    b.thenFn,
		catchFn:   b.catchFn,
		finallyFn: b.finallyFn,
	}
	var lastTicket persistTicket
	var allCancels []context.CancelCauseFunc
	var enqueued []Job
	for _, job := range b.jobs {
		job.BatchID = batchID
		cloned, ticket, cancels, err := b.queue.enqueuePrepareLocked(ctx, job, false)
		if err != nil {
			for _, ej := range enqueued {
				b.queue.rollbackEnqueuedJobLocked(ej.ID, ej.DedupKey)
			}
			delete(b.queue.batches, batchID)
			b.queue.mu.Unlock()
			return BatchState{}, err
		}
		enqueued = append(enqueued, cloned)
		lastTicket = ticket
		allCancels = append(allCancels, cancels...)
	}
	b.queue.mu.Unlock()
	if err := b.queue.commitPersistTicket(lastTicket); err != nil {
		b.queue.mu.Lock()
		for _, ej := range enqueued {
			b.queue.rollbackEnqueuedJobLocked(ej.ID, ej.DedupKey)
		}
		delete(b.queue.batches, batchID)
		b.queue.mu.Unlock()
		return BatchState{}, err
	}
	for _, cancelFn := range allCancels {
		cancelFn(ErrJobCancelled)
	}
	select {
	case b.queue.wakeCh <- struct{}{}:
	default:
	}

	b.queue.emitEvent(ctx, "queue.batch.dispatched", map[string]any{
		"batch_id":   batchID,
		"batch_name": b.name,
		"total_jobs": len(b.jobs),
	})
	return state, nil
}

// GetBatch returns the current BatchState for batchID.
func (q *Queue) GetBatch(batchID string) (BatchState, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	rec, ok := q.batches[batchID]
	if !ok {
		return BatchState{}, false
	}
	return rec.state, true
}

func (q *Queue) recordBatchJobOutcomeLocked(ctx context.Context, batchID string, jobSnapshot Job, succeeded bool) func() {
	rec, ok := q.batches[batchID]
	if !ok || rec.state.Finished {
		return nil
	}
	if rec.state.PendingJobs > 0 {
		rec.state.PendingJobs--
	}
	var fireCatch bool
	if succeeded {
		rec.state.CompletedJobs++
	} else {
		rec.state.FailedJobs++
		if !rec.caughtOnce {
			rec.caughtOnce = true
			fireCatch = true
		}
	}
	doneCount := rec.state.CompletedJobs + rec.state.FailedJobs
	if rec.state.TotalJobs > 0 {
		rec.state.ProgressPct = (doneCount * 100) / rec.state.TotalJobs
	}
	var fireThen, fireFinally bool
	if rec.state.PendingJobs == 0 {
		rec.state.Finished = true
		rec.state.FinishedAt = time.Now().UTC()
		fireFinally = true
		if rec.state.FailedJobs == 0 {
			fireThen = true
		}
	}

	stateCopy := rec.state
	catchFn := rec.catchFn
	thenFn := rec.thenFn
	finallyFn := rec.finallyFn

	return func() {
		if fireCatch && catchFn != nil {
			_ = catchFn(ctx, stateCopy, jobSnapshot)
		}
		if fireThen && thenFn != nil {
			_ = thenFn(ctx, stateCopy)
		}
		if fireFinally {
			if finallyFn != nil {
				_ = finallyFn(ctx, stateCopy)
			}
			q.emitEvent(ctx, "queue.batch.finished", map[string]any{
				"batch_id":       stateCopy.ID,
				"batch_name":     stateCopy.Name,
				"completed_jobs": stateCopy.CompletedJobs,
				"failed_jobs":    stateCopy.FailedJobs,
			})
		}
	}
}

// ============================================================================
// Pillar 4: Dead-Letter Queue (DLQ) Management, Replay/Purge API & QueueStats
// ============================================================================

// DeadLetters returns all permanently failed jobs (StatusFailed), newest first.
func (q *Queue) DeadLetters() []Job {
	return q.List(StatusFailed)
}

// RetryJob resets a Failed or Cancelled job back to StatusPending with 0 attempts so workers re-process it.
func (q *Queue) RetryJob(ctx context.Context, jobID string) (Job, error) {
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.mu.Unlock()
		return Job{}, ErrJobNotFound
	}
	if j.Status != StatusFailed && j.Status != StatusCancelled {
		q.mu.Unlock()
		return Job{}, fmt.Errorf("queue: job %q is in status %q (only failed or cancelled jobs can be retried)", jobID, j.Status)
	}
	now := time.Now().UTC()
	j.Status = StatusPending
	j.Attempts = 0
	j.LastError = ""
	j.CancelRequestedAt = time.Time{}
	j.CancelledAt = time.Time{}
	j.CancelReason = ""
	j.CancelAcknowledged = false
	j.RunAt = now
	j.UpdatedAt = now
	j.Seq = q.seq.Add(1)
	q.syncJobIndexesLocked(j)
	q.appendJobEventLocked(j, "job.replayed", "Job re-queued for execution", "", j.Progress, nil)
	ticket, _ := q.preparePersistJobsLocked(j)
	cloned := j.Clone()
	q.mu.Unlock()
	_ = q.commitPersistTicket(ticket)
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}

	q.emitEvent(ctx, "queue.job.replayed", map[string]any{
		"job_id":   cloned.ID,
		"job_type": cloned.Type,
	})
	return cloned, nil
}

// RetryAllFailed replays all jobs currently in the Dead-Letter Queue (StatusFailed) back to StatusPending.
func (q *Queue) RetryAllFailed(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	q.mu.Lock()
	now := time.Now().UTC()
	replayed := 0
	var mutated []*Job
	for _, id := range q.order {
		j := q.jobs[id]
		if j != nil && j.Status == StatusFailed {
			j.Status = StatusPending
			j.Attempts = 0
			j.LastError = ""
			j.RunAt = now
			j.UpdatedAt = now
			j.Seq = q.seq.Add(1)
			q.syncJobIndexesLocked(j)
			mutated = append(mutated, j)
			replayed++
		}
	}
	var ticket persistTicket
	if replayed > 0 {
		ticket, _ = q.preparePersistJobsLocked(mutated...)
	}
	q.mu.Unlock()
	if replayed > 0 {
		_ = q.commitPersistTicket(ticket)
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
		q.emitEvent(ctx, "queue.dlq.replayed_all", map[string]any{"count": replayed})
	}
	return replayed, nil
}

// CancelJob cancels a Pending job immediately (transitioning to StatusCancelled) or requests active
// cancellation of a Running job (transitioning to StatusCancelling and cancelling its execution context
// until the worker finishes cleanup and transitions to StatusCancelled).
func (q *Queue) CancelJob(ctx context.Context, jobID string) error {
	return q.CancelJobWithReason(ctx, jobID, "cancelled by caller")
}

// CancelJobWithReason cancels a Pending job immediately or triggers active cooperative cancellation
// of a Running job with an explicit audit reason. Calling CancelJobWithReason on an already
// StatusCancelling job is idempotent and re-signals the active cancellation cause.
func (q *Queue) CancelJobWithReason(ctx context.Context, jobID, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "cancelled by caller"
	}
	now := time.Now().UTC()

	tLock := time.Now()
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return ErrJobNotFound
	}

	switch j.Status {
	case StatusPending:
		j.Status = StatusCancelled
		j.CancelRequestedAt = now
		j.CancelledAt = now
		j.CancelReason = reason
		j.CancelAcknowledged = true
		j.UpdatedAt = now
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.cancelled", reason, "", j.Progress, map[string]string{"reason": reason})
		ticket, _ := q.preparePersistJobsLocked(j)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		_ = q.commitPersistTicket(ticket)

		q.emitEvent(ctx, "queue.job.cancelled", map[string]any{
			"job_id": jobID,
			"reason": reason,
		})
		return nil

	case StatusRunning, StatusCancelling:
		var ticket persistTicket
		if j.Status == StatusRunning {
			j.Status = StatusCancelling
			j.CancelRequestedAt = now
			j.CancelReason = reason
			j.UpdatedAt = now
			q.syncJobIndexesLocked(j)
			q.appendJobEventLocked(j, "job.cancelling", reason, "", j.Progress, map[string]string{"reason": reason})
			ticket, _ = q.preparePersistJobsLocked(j)
		}
		cancelFn := q.activeCancels[jobID]
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		_ = q.commitPersistTicket(ticket)

		if cancelFn != nil {
			cancelFn(fmt.Errorf("%w: %s", ErrJobCancelled, reason))
		}
		q.emitEvent(ctx, "queue.job.cancelling", map[string]any{
			"job_id": jobID,
			"reason": reason,
		})
		return nil

	default:
		st := j.Status
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return fmt.Errorf("queue: cannot cancel job in status %q", st)
	}
}

// PurgeCompleted removes completed jobs older than olderThan (pass 0 to remove all completed jobs).
func (q *Queue) PurgeCompleted(ctx context.Context, olderThan time.Duration) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	cutoff := time.Now().UTC().Add(-olderThan)
	q.mu.Lock()
	purged := 0
	var purgedIDs []string
	keptOrder := make([]string, 0, len(q.order))
	for _, id := range q.order {
		j := q.jobs[id]
		if j == nil {
			continue
		}
		if j.Status == StatusCompleted && (olderThan <= 0 || !j.CompletedAt.After(cutoff)) {
			delete(q.jobs, id)
			delete(q.activeSet, id)
			delete(q.pendingSet, id)
			purgedIDs = append(purgedIDs, id)
			purged++
			continue
		}
		keptOrder = append(keptOrder, id)
	}
	q.order = keptOrder
	var ticket persistTicket
	if purged > 0 {
		ticket, _ = q.preparePersistPurgeLocked(purgedIDs)
	}
	q.mu.Unlock()
	if purged > 0 {
		_ = q.commitPersistTicket(ticket)
	}
	return purged, nil
}

// Stats returns a Horizon-style QueueStats snapshot across all jobs and named queues.
func (q *Queue) Stats() QueueStats {
	now := time.Now().UTC()
	q.mu.Lock()
	st := QueueStats{
		Queues:         make(map[string]int),
		TotalProcessed: q.totalProcessed.Load(),
		TotalFailed:    q.totalFailed.Load(),
		TotalRetried:   q.totalRetried.Load(),
	}
	for _, j := range q.jobs {
		if j == nil {
			continue
		}
		switch j.Status {
		case StatusPending:
			qName := j.Queue
			if qName == "" {
				qName = "default"
			}
			st.Queues[qName]++
			if now.Before(j.RunAt) {
				st.Scheduled++
			} else {
				st.Pending++
			}
		case StatusRunning:
			st.Running++
		case StatusCancelling:
			st.Cancelling++
		case StatusUncertain:
			st.Uncertain++
		case StatusCompleted:
			st.Completed++
		case StatusFailed:
			st.Failed++
		case StatusCancelled:
			st.Cancelled++
		}
	}
	for qn := range q.paused {
		st.PausedQueues = append(st.PausedQueues, qn)
	}
	sort.Strings(st.PausedQueues)
	q.mu.Unlock()
	return st
}

// ============================================================================
// Cron Schedule Parser & Periodic Task Scheduler
// ============================================================================

// CronSchedule represents a parsed 5-field POSIX cron schedule (minute hour dom month dow).
type CronSchedule struct {
	expr    string
	minutes [60]bool
	hours   [24]bool
	dom     [32]bool
	months  [13]bool
	dow     [7]bool
}

// ParseCron parses a standard 5-field cron expression ("min hour dom month dow")
// supporting *, */step, a-b, a-b/step, and comma-separated lists.
func ParseCron(expr string) (*CronSchedule, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("queue: cron expression %q must have 5 fields", expr)
	}
	cs := &CronSchedule{expr: strings.Join(fields, " ")}
	if err := parseCronField(fields[0], 0, 59, cs.minutes[:], false); err != nil {
		return nil, fmt.Errorf("queue: cron minute field: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, cs.hours[:], false); err != nil {
		return nil, fmt.Errorf("queue: cron hour field: %w", err)
	}
	if err := parseCronField(fields[2], 1, 31, cs.dom[:], false); err != nil {
		return nil, fmt.Errorf("queue: cron dom field: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, cs.months[:], false); err != nil {
		return nil, fmt.Errorf("queue: cron month field: %w", err)
	}
	if err := parseCronField(fields[4], 0, 7, cs.dow[:], true); err != nil {
		return nil, fmt.Errorf("queue: cron dow field: %w", err)
	}
	return cs, nil
}

func parseCronField(field string, minVal, maxVal int, target []bool, isDOW bool) error {
	parts := strings.Split(field, ",")
	matchedAny := false
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return errors.New("empty list item")
		}
		step := 1
		rangePart := part
		if slash := strings.IndexByte(part, '/'); slash >= 0 {
			rangePart = part[:slash]
			s, err := strconv.Atoi(part[slash+1:])
			if err != nil || s <= 0 {
				return fmt.Errorf("invalid step in %q", part)
			}
			step = s
		}
		var start, end int
		if rangePart == "*" {
			start = minVal
			end = maxVal
			if isDOW && end == 7 {
				end = 6
			}
		} else if dash := strings.IndexByte(rangePart, '-'); dash >= 0 {
			var err1, err2 error
			start, err1 = strconv.Atoi(rangePart[:dash])
			end, err2 = strconv.Atoi(rangePart[dash+1:])
			if err1 != nil || err2 != nil || start < minVal || end > maxVal || start > end {
				return fmt.Errorf("invalid range %q", rangePart)
			}
		} else {
			v, err := strconv.Atoi(rangePart)
			if err != nil || v < minVal || v > maxVal {
				return fmt.Errorf("value %q out of range [%d..%d]", rangePart, minVal, maxVal)
			}
			start = v
			if strings.Contains(part, "/") {
				end = maxVal
				if isDOW && end == 7 {
					end = 6
				}
			} else {
				end = v
			}
		}
		for v := start; v <= end; v += step {
			idx := v
			if isDOW && idx == 7 {
				idx = 0
			}
			target[idx] = true
			matchedAny = true
		}
	}
	if !matchedAny {
		return errors.New("no valid values in field")
	}
	return nil
}

// Next returns the earliest UTC time strictly after `after` (at minute granularity) matching the cron schedule.
func (cs *CronSchedule) Next(after time.Time) time.Time {
	t := after.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if !cs.months[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !cs.dom[t.Day()] || !cs.dow[int(t.Weekday())] {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !cs.hours[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
			continue
		}
		if !cs.minutes[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

// ScheduledTask defines a periodic or cron-scheduled task managed by Scheduler.
type ScheduledTask struct {
	Name          string
	Interval      time.Duration
	Cron          string
	Jitter        time.Duration
	SkipIfRunning bool
	Timeout       time.Duration
	Fn            func(ctx context.Context) error
}

// TaskStats reports execution metrics for a registered ScheduledTask.
type TaskStats struct {
	Name           string    `json:"name"`
	Interval       string    `json:"interval"`
	Cron           string    `json:"cron,omitempty"`
	Runs           int64     `json:"runs"`
	Failures       int64     `json:"failures"`
	SkippedOverlap int64     `json:"skipped_overlap"`
	LastRunAt      time.Time `json:"last_run_at,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
}

type taskState struct {
	def            ScheduledTask
	cronSched      *CronSchedule
	running        atomic.Bool
	mu             sync.Mutex
	nextRun        time.Time
	lastRun        time.Time
	lastError      string
	runs           int64
	failures       int64
	skippedOverlap int64
}

func (ts *taskState) computeNextRun(from time.Time) time.Time {
	var base time.Time
	if ts.cronSched != nil {
		base = ts.cronSched.Next(from)
	} else {
		base = from.Add(ts.def.Interval)
	}
	if ts.def.Jitter > 0 {
		var b [8]byte
		_, _ = rand.Read(b[:])
		jitterNs := int64(binary.LittleEndian.Uint64(b[:]) % uint64(ts.def.Jitter))
		base = base.Add(time.Duration(jitterNs))
	}
	return base
}

// Scheduler executes periodic tasks with overlap prevention and graceful shutdown.
type Scheduler struct {
	mu      sync.Mutex
	tasks   map[string]*taskState
	running bool
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

// NewScheduler creates a new Scheduler without starting any background goroutines.
func NewScheduler() *Scheduler {
	return &Scheduler{
		tasks: make(map[string]*taskState),
	}
}

// Register adds a ScheduledTask to the Scheduler.
func (s *Scheduler) Register(task ScheduledTask) error {
	name := strings.TrimSpace(task.Name)
	cronExpr := strings.TrimSpace(task.Cron)
	if name == "" || (task.Interval <= 0 && cronExpr == "") || task.Fn == nil {
		return errors.New("queue: invalid scheduled task definition")
	}
	var cronSched *CronSchedule
	if cronExpr != "" {
		var err error
		cronSched, err = ParseCron(cronExpr)
		if err != nil {
			return err
		}
		task.Cron = cronSched.expr
	}
	if task.Timeout <= 0 {
		task.Timeout = 30 * time.Second
	}
	st := &taskState{
		def:       task,
		cronSched: cronSched,
	}
	st.nextRun = st.computeNextRun(time.Now().UTC())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[name] = st
	return nil
}

// Tick evaluates all registered tasks against now and runs any due tasks.
// When async is true, due tasks run in tracked goroutines so slow tasks can be overlap-checked.
func (s *Scheduler) Tick(ctx context.Context, now time.Time, async bool) {
	s.mu.Lock()
	states := make([]*taskState, 0, len(s.tasks))
	for _, st := range s.tasks {
		states = append(states, st)
	}
	s.mu.Unlock()

	for _, st := range states {
		st.mu.Lock()
		due := !now.Before(st.nextRun)
		if due {
			st.nextRun = st.computeNextRun(now)
		}
		st.mu.Unlock()
		if !due {
			continue
		}

		if st.def.SkipIfRunning {
			if !st.running.CompareAndSwap(false, true) {
				st.mu.Lock()
				st.skippedOverlap++
				st.mu.Unlock()
				continue
			}
		} else {
			st.running.Store(true)
		}

		runFn := func(ts *taskState) {
			defer ts.running.Store(false)
			defer s.wg.Done()
			tctx, cancel := context.WithTimeout(ctx, ts.def.Timeout)
			err := invokeTaskSafe(tctx, ts.def.Fn)
			cancel()

			ts.mu.Lock()
			ts.runs++
			ts.lastRun = now
			if err != nil {
				ts.failures++
				ts.lastError = err.Error()
			} else {
				ts.lastError = ""
			}
			ts.mu.Unlock()
		}

		s.wg.Add(1)
		if async {
			go runFn(st)
		} else {
			runFn(st)
		}
	}
}

func invokeTaskSafe(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("scheduled task panic: %v", rec)
		}
	}()
	return fn(ctx)
}

// Start begins the background scheduler ticker loop.
func (s *Scheduler) Start(ctx context.Context, resolution time.Duration) {
	if resolution <= 0 {
		resolution = 25 * time.Millisecond
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.stopCh = make(chan struct{})
	stopCh := s.stopCh
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(resolution)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.Tick(ctx, now.UTC(), true)
			}
		}
	}()
}

// Shutdown stops the scheduler loop and waits for in-flight tasks until ctx expires.
func (s *Scheduler) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = false
	close(s.stopCh)
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

// Stats returns a sorted snapshot of all registered task statistics.
func (s *Scheduler) Stats() []TaskStats {
	s.mu.Lock()
	states := make([]*taskState, 0, len(s.tasks))
	for _, st := range s.tasks {
		states = append(states, st)
	}
	s.mu.Unlock()

	out := make([]TaskStats, 0, len(states))
	for _, st := range states {
		st.mu.Lock()
		intervalStr := st.def.Interval.String()
		if st.def.Cron != "" {
			intervalStr = st.def.Cron
		}
		out = append(out, TaskStats{
			Name:           st.def.Name,
			Interval:       intervalStr,
			Cron:           st.def.Cron,
			Runs:           st.runs,
			Failures:       st.failures,
			SkippedOverlap: st.skippedOverlap,
			LastRunAt:      st.lastRun,
			LastError:      st.lastError,
		})
		st.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}
