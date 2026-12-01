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
	// ErrPayloadTooLarge indicates a job's Data or Payload exceeds MaxPayloadBytes.
	ErrPayloadTooLarge = errors.New("queue: job payload exceeds MaxPayloadBytes")
	// ErrMetadataLimitExceeded indicates a job's Metadata or Payload map exceeds MaxMetadataEntries, MaxMetadataKeyBytes, or MaxMetadataValueBytes.
	ErrMetadataLimitExceeded = errors.New("queue: job metadata exceeds configured limits")
	// ErrIdempotencyConflict indicates an IdempotencyKey was reused with a different job Type, PayloadVersion, Payload, or Data within its retention window.
	ErrIdempotencyConflict = errors.New("queue: idempotency key reused with conflicting job type or payload")
	// ErrJobExpired indicates a job's ExpiresAt deadline passed before execution or retry.
	ErrJobExpired = errors.New("queue: job expired before execution")
	// ErrUnsupportedPayloadVersion indicates a job's PayloadVersion is not in the registered schema versions for its Type.
	ErrUnsupportedPayloadVersion = errors.New("queue: unsupported job payload schema version")
	// ErrStorageQuotaExceeded indicates durable storage has reached MaxStorageBytes.
	ErrStorageQuotaExceeded = errors.New("queue: durable storage quota (MaxStorageBytes) exceeded")
	// ErrProducerBackpressureExceeded indicates the number of blocked Enqueue callers has reached MaxPendingProducers.
	ErrProducerBackpressureExceeded = errors.New("queue: maximum waiting producers (MaxPendingProducers) exceeded")
	// ErrUncooperativeHandlers indicates one or more running handlers did not exit before Shutdown's context deadline expired.
	ErrUncooperativeHandlers = errors.New("queue: one or more running handlers ignored cancellation beyond shutdown deadline")
	// ErrBackupCorrupt indicates a backup file failed framing, version, JSON, or CRC32 verification.
	ErrBackupCorrupt = errors.New("queue: backup archive failed framing or CRC32 verification")
	// ErrTenantQuotaExceeded indicates a tenant has reached its configured pending job admission quota.
	ErrTenantQuotaExceeded = errors.New("queue: tenant pending job quota exceeded")
	// ErrTenantAccessDenied indicates a caller attempted to access or mutate a job owned by another tenant.
	ErrTenantAccessDenied = errors.New("queue: cross-tenant job access denied")
)

const (
	// WALFormatVersion is the current schema version for WAL and snapshot records.
	WALFormatVersion = 1
	// DefaultMaxWALRecordBytes bounds per-line memory allocation when scanning a WAL/snapshot file.
	DefaultMaxWALRecordBytes = 16 * 1024 * 1024
	// DefaultCompactionThreshold is the default number of WAL mutations before automatic snapshot compaction.
	DefaultCompactionThreshold = 256
	// DefaultMaxPayloadBytes is the default maximum size for Job.Data + Job.Payload (4 MiB).
	DefaultMaxPayloadBytes = 4 * 1024 * 1024
	// DefaultMaxMetadataEntries is the default maximum number of keys in Job.Metadata or Job.Payload.
	DefaultMaxMetadataEntries = 64
	// DefaultMaxMetadataKeyBytes is the default maximum byte length for a metadata/payload key.
	DefaultMaxMetadataKeyBytes = 256
	// DefaultMaxMetadataValueBytes is the default maximum byte length for a metadata value.
	DefaultMaxMetadataValueBytes = 64 * 1024
	// DefaultMaxAttemptHistoryPerJob bounds per-job attempt history records retained on Job.AttemptHistory.
	DefaultMaxAttemptHistoryPerJob = 32
	// DefaultLeaseDuration is the default visibility lease duration for reserved/running jobs.
	DefaultLeaseDuration = 30 * time.Second
	// DefaultIdempotencyWindow is the default retention window for producer idempotency keys.
	DefaultIdempotencyWindow = 24 * time.Hour
)

var activeStorageWriters sync.Map // map[string]int (canonical path -> pid)

// Priority constants for priority-ordered job claiming.
const (
	PriorityLow      = -10
	PriorityDefault  = 0
	PriorityNormal   = 0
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
	StatusExpired    JobStatus = "expired"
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

// AdmissionPolicy governs how Enqueue behaves when pending jobs reach MaxPending.
type AdmissionPolicy string

const (
	// AdmissionReject immediately returns ErrQueueCapacityExceeded when pending jobs reach MaxPending.
	AdmissionReject AdmissionPolicy = "reject"
	// AdmissionBlock blocks Enqueue until pending capacity frees, the queue closes, or ctx is cancelled (bounded by MaxPendingProducers).
	AdmissionBlock AdmissionPolicy = "block"
)

// UnknownHandlerPolicy governs how Queue handles a job whose Type has no registered handler.
type UnknownHandlerPolicy string

const (
	// UnknownHandlerFailPermanent (or UnknownHandlerDeadLetter) marks the job StatusFailed (DLQ) immediately when claimed without a registered handler.
	UnknownHandlerFailPermanent UnknownHandlerPolicy = "fail_permanent"
	UnknownHandlerDeadLetter    UnknownHandlerPolicy = "fail_permanent"
	// UnknownHandlerRetryBackoff (or UnknownHandlerRetry) reschedules the job with backoff (consuming an attempt) so a rolling worker upgrade can register the handler.
	UnknownHandlerRetryBackoff UnknownHandlerPolicy = "retry_backoff"
	UnknownHandlerRetry        UnknownHandlerPolicy = "retry_backoff"
	// UnknownHandlerDefer defers the job via RetryAfterError without consuming an attempt.
	UnknownHandlerDefer UnknownHandlerPolicy = "defer"
	// UnknownHandlerRejectOnEnqueue rejects Enqueue immediately with ErrUnknownJobType if no handler is registered yet.
	UnknownHandlerRejectOnEnqueue UnknownHandlerPolicy = "reject_on_enqueue"
)

// UnknownSchemaPolicy governs how Queue handles a job whose PayloadVersion is not registered for its Type.
type UnknownSchemaPolicy string

const (
	// UnknownSchemaFailPermanent (or UnknownSchemaDeadLetter) marks the job StatusFailed (DLQ) immediately with ErrUnsupportedPayloadVersion.
	UnknownSchemaFailPermanent UnknownSchemaPolicy = "fail_permanent"
	UnknownSchemaDeadLetter    UnknownSchemaPolicy = "fail_permanent"
	// UnknownSchemaRetryBackoff (or UnknownSchemaRetry) reschedules the job with backoff so an upgraded worker can process the newer schema version.
	UnknownSchemaRetryBackoff UnknownSchemaPolicy = "retry_backoff"
	UnknownSchemaRetry        UnknownSchemaPolicy = "retry_backoff"
	// UnknownSchemaDefer defers the job via RetryAfterError without consuming an attempt.
	UnknownSchemaDefer UnknownSchemaPolicy = "defer"
	// UnknownSchemaRejectOnEnqueue (or UnknownSchemaRejectAtEnqueue) rejects Enqueue immediately with ErrUnsupportedPayloadVersion.
	UnknownSchemaRejectOnEnqueue UnknownSchemaPolicy = "reject_on_enqueue"
	UnknownSchemaRejectAtEnqueue UnknownSchemaPolicy = "reject_on_enqueue"
)

// JobAttemptRecord preserves immutable audit history for each processing attempt of a Job across retries and replays.
type JobAttemptRecord struct {
	Attempt       int       `json:"attempt"`
	ReplayCount   int       `json:"replay_count,omitempty"`
	LeaseEpoch    uint64    `json:"lease_epoch"`
	ResourceEpoch uint64    `json:"resource_epoch,omitempty"`
	LeaseToken    string    `json:"lease_token,omitempty"`
	Outcome       string    `json:"outcome"`
	Error         string    `json:"error,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	FinishedAt    time.Time `json:"finished_at"`
}

// Job represents a unit of background work.
type Job struct {
	ID                   string                 `json:"id"`
	Type                 string                 `json:"type"`
	Queue                string                 `json:"queue,omitempty"`
	TenantID             string                 `json:"tenant_id,omitempty"`
	ResourceKey          string                 `json:"resource_key,omitempty"`
	ConflictPolicy       ConflictPolicy         `json:"conflict_policy,omitempty"`
	CreatedBy            string                 `json:"created_by,omitempty"`
	CorrelationID        string                 `json:"correlation_id,omitempty"`
	Priority             int                    `json:"priority,omitempty"`
	PayloadVersion       int                    `json:"payload_version,omitempty"`
	Metadata             map[string]string      `json:"metadata,omitempty"`
	Payload              map[string]string      `json:"payload,omitempty"`
	Data                 json.RawMessage        `json:"data,omitempty"`
	DedupKey             string                 `json:"dedup_key,omitempty"`
	IdempotencyKey       string                 `json:"idempotency_key,omitempty"`
	IdempotencyWindow    time.Duration          `json:"idempotency_window,omitempty"`
	IdempotencyExpiresAt time.Time              `json:"idempotency_expires_at,omitempty"`
	PayloadFingerprint   string                 `json:"payload_fingerprint,omitempty"`
	Status               JobStatus              `json:"status"`
	Attempts             int                    `json:"attempts"`
	MaxAttempts          int                    `json:"max_attempts"`
	ReplayCount          int                    `json:"replay_count,omitempty"`
	ReplayedFromJobID    string                 `json:"replayed_from_job_id,omitempty"`
	AttemptHistory       []JobAttemptRecord     `json:"attempt_history,omitempty"`
	Timeout              time.Duration          `json:"timeout,omitempty"`
	LeaseDuration        time.Duration          `json:"lease_duration,omitempty"`
	LeaseExpiresAt       time.Time              `json:"lease_expires_at,omitempty"`
	ExpiresAt            time.Time              `json:"expires_at,omitempty"`
	ExpiredAt            time.Time              `json:"expired_at,omitempty"`
	LastError            string                 `json:"last_error,omitempty"`
	Progress             int                    `json:"progress,omitempty"`
	ProgressMessage      string                 `json:"progress_message,omitempty"`
	LeaseEpoch           uint64                 `json:"lease_epoch,omitempty"`
	ResourceEpoch        uint64                 `json:"resource_epoch,omitempty"`
	LeaseToken           string                 `json:"lease_token,omitempty"`
	CancelReason         string                 `json:"cancel_reason,omitempty"`
	CancelRequestedAt    time.Time              `json:"cancel_requested_at,omitempty"`
	CancelledAt          time.Time              `json:"cancelled_at,omitempty"`
	CancelAcknowledged   bool                   `json:"cancel_acknowledged,omitempty"`
	Steps                []JobStepRecord        `json:"steps,omitempty"`
	Effects              []ExternalEffectRecord `json:"effects,omitempty"`
	Events               []JobEvent             `json:"events,omitempty"`
	EventSeq             uint64                 `json:"event_seq,omitempty"`
	BatchID               string                  `json:"batch_id,omitempty"`
	ChainID               string                  `json:"chain_id,omitempty"`
	ChainSteps            []Job                   `json:"chain_steps,omitempty"`
	DAGID                 string                  `json:"dag_id,omitempty"`
	DependsOn             []string                `json:"depends_on,omitempty"`
	OnDependencyFailure   DependencyFailurePolicy `json:"on_dependency_failure,omitempty"`
	BlockedByDependencies bool                    `json:"blocked_by_dependencies,omitempty"`
	UnmetDependencies     int                     `json:"unmet_dependencies,omitempty"`
	Seq                   uint64                  `json:"seq,omitempty"`
	RunAt                 time.Time               `json:"run_at"`
	HeartbeatAt           time.Time               `json:"heartbeat_at,omitempty"`
	CreatedAt             time.Time               `json:"created_at"`
	UpdatedAt             time.Time               `json:"updated_at"`
	CompletedAt           time.Time               `json:"completed_at,omitempty"`
}

// Clone returns a deep copy of Job.
func (j Job) Clone() Job {
	cp := j
	if j.Metadata != nil {
		cp.Metadata = make(map[string]string, len(j.Metadata))
		for k, v := range j.Metadata {
			cp.Metadata[k] = v
		}
	}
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
	if len(j.AttemptHistory) > 0 {
		cp.AttemptHistory = make([]JobAttemptRecord, len(j.AttemptHistory))
		copy(cp.AttemptHistory, j.AttemptHistory)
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
	if len(j.DependsOn) > 0 {
		cp.DependsOn = make([]string, len(j.DependsOn))
		copy(cp.DependsOn, j.DependsOn)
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
	Broker                        DistributedBroker
	StoragePath                   string
	LegacyFullSnapshotPersistence bool
	CompactionThreshold           int
	DisableAutoCompaction         bool
	MaxWALRecordBytes             int
	StrictRejectTornTail          bool
	CompactionHook                CompactionHook
	FaultInjector                 StorageFaultInjector
	MaxPending                    int
	AdmissionPolicy               AdmissionPolicy
	MaxPendingProducers           int
	DefaultMaxRetries             int
	RetryBackoff                  time.Duration
	MaxBackoff                    time.Duration
	JitterFraction                float64
	ExponentialBackoff            bool
	PollInterval                  time.Duration
	JobTimeout                    time.Duration
	LeaseDuration                 time.Duration
	DefaultIdempotencyWindow      time.Duration
	MaxPayloadBytes               int
	MaxMetadataEntries            int
	MaxMetadataKeyBytes           int
	MaxMetadataValueBytes         int
	MaxAttemptHistoryPerJob       int
	MaxStorageBytes               int64
	MaxInFlight                   int
	MaxPrefetch                   int
	PriorityFairnessQuantum       int
	MaxStarvationWait             time.Duration
	UnknownHandlerPolicy          UnknownHandlerPolicy
	UnknownSchemaPolicy           UnknownSchemaPolicy
	ShutdownCancelInFlight        bool
	MaxEventsPerJob               int
	MaxEventBytesPerJob           int
	MaxConcurrentPerQueue         map[string]int
	MaxConcurrentPerTenant        int
	MaxPendingPerTenant           int
	TenantQuotas                  map[string]TenantQuota
	QueueRateLimits               map[string]QueueRateLimit
}

// ObserverFunc receives lifecycle and telemetry notifications from a Queue instance.
type ObserverFunc func(ctx context.Context, eventName string, meta map[string]any)

// QueueStats reports Horizon-style live metrics across all jobs and named queues.
type QueueStats struct {
	Pending              int            `json:"pending"`
	Scheduled            int            `json:"scheduled"`
	Running              int            `json:"running"`
	Cancelling           int            `json:"cancelling"`
	Completed            int            `json:"completed"`
	Failed               int            `json:"failed"`
	Cancelled            int            `json:"cancelled"`
	Expired              int            `json:"expired,omitempty"`
	Uncertain            int            `json:"uncertain"`
	Queues               map[string]int `json:"queues"`
	PausedQueues         []string       `json:"paused_queues,omitempty"`
	OldestPendingAge     time.Duration  `json:"oldest_pending_age,omitempty"`
	MaxScheduleLag       time.Duration  `json:"max_schedule_lag,omitempty"`
	ActiveWorkers        int            `json:"active_workers"`
	ConfiguredWorkers    int            `json:"configured_workers"`
	UncooperativeWorkers int            `json:"uncooperative_workers,omitempty"`
	WaitingProducers     int            `json:"waiting_producers,omitempty"`
	ExpiredLeasesPending int            `json:"expired_leases_pending,omitempty"`
	TotalProcessed       int64          `json:"total_processed"`
	TotalFailed          int64          `json:"total_failed"`
	TotalRetried         int64          `json:"total_retried"`
	TotalCancelled       int64          `json:"total_cancelled"`
	TotalExpired         int64          `json:"total_expired"`
	TotalLeaseExpiries   int64          `json:"total_lease_expiries"`
	LastRecoveryCount    int64          `json:"last_recovery_count"`
	StorageHealthy       bool           `json:"storage_healthy"`
	StorageAmbiguous     bool           `json:"storage_ambiguous,omitempty"`
	StorageBytes         int64          `json:"storage_bytes,omitempty"`
	ObserverPanics       int64          `json:"observer_panics,omitempty"`
	ObserverDrops        int64          `json:"observer_drops,omitempty"`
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
	attempt       int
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

type inFlightHandlerTrack struct {
	jobID       string
	queue       string
	tenantID    string
	leaseEpoch  uint64
	startedAt   time.Time
	deadlineAt  time.Time
	cancelReqAt time.Time
}

// Queue manages job submission, priority ordering, durable persistence, chains, batches, middlewares, and worker execution.
type Queue struct {
	mu                       sync.Mutex
	broker                   DistributedBroker
	storagePath              string
	canonicalStoragePath     string
	legacyFullSnapshot       bool
	compactionThreshold      int
	disableAutoCompaction    bool
	maxWALRecordBytes        int
	strictRejectTornTail     bool
	maxPending               int
	admissionPolicy          AdmissionPolicy
	maxPendingProducers      int
	defaultMaxRetries        int
	retryBackoff             time.Duration
	maxBackoff               time.Duration
	jitterFraction           float64
	exponentialBackoff       bool
	pollInterval             time.Duration
	jobTimeout               time.Duration
	leaseDuration            time.Duration
	defaultIdempotencyWindow time.Duration
	maxPayloadBytes          int
	maxMetadataEntries       int
	maxMetadataKeyBytes      int
	maxMetadataValueBytes    int
	maxAttemptHistoryPerJob  int
	maxStorageBytes          int64
	maxInFlight              int
	maxPrefetch              int
	priorityFairnessQuantum  int
	maxStarvationWait        time.Duration
	unknownHandlerPolicy     UnknownHandlerPolicy
	unknownSchemaPolicy      UnknownSchemaPolicy
	shutdownCancelInFlight   bool
	maxEventsPerJob          int
	maxEventBytesPerJob      int
	maxConcurrentPerQueue    map[string]int
	maxConcurrentPerTenant   int
	maxPendingPerTenant      int
	tenantQuotas             map[string]TenantQuota

	handlers                map[string]HandlerFunc
	schemaVersions          map[string]map[int]bool
	reconcilers             map[string]ReconcileFunc
	middlewares             []JobMiddleware
	jobs                  map[string]*Job
	pendingSet            map[string]*Job
	blockedSet            map[string]*Job
	dependents            map[string][]string
	activeSet             map[string]*Job
	dedupActive           map[string]string
	idempotencyIndex      map[string]string
	resourceEpochs        map[string]uint64
	activeCancels         map[string]context.CancelCauseFunc
	queueRateLimits       map[string]*queueRateBucket
	rateClockFn           func() time.Time
	rateWakeTimer         *time.Timer
	dagSeq                atomic.Uint64
	inFlightHandlers      atomic.Int64
	uncooperativeHandlers atomic.Int64
	highPriorityStreak    int
	order                 []string
	paused                  map[string]bool
	batches                 map[string]*batchRecord
	seq                     atomic.Uint64

	waitingProducers atomic.Int64
	capacityCh       chan struct{}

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

	totalProcessed     atomic.Int64
	totalFailed        atomic.Int64
	totalRetried       atomic.Int64
	totalCancelled     atomic.Int64
	totalExpired       atomic.Int64
	totalLeaseExpiries atomic.Int64
	lastRecoveryCount  atomic.Int64

	statsObserverPanics atomic.Int64
	statsObserverDrops  atomic.Int64

	observerMu  sync.RWMutex
	observer    ObserverFunc
	hasObserver atomic.Bool
	enqueueHook func(ctx context.Context, job *Job)

	configuredWorkers int
	workersRunning    bool
	stopCh            chan struct{}
	wakeCh            chan struct{}
	workerWG          sync.WaitGroup
	closed            bool
}

// SetObserver installs an optional observer hook invoked when jobs are enqueued, completed, retried, or failed.
func (q *Queue) SetObserver(fn ObserverFunc) {
	q.observerMu.Lock()
	q.observer = fn
	q.hasObserver.Store(fn != nil)
	q.observerMu.Unlock()
}

// SetEnqueueHook installs an optional hook invoked on Enqueue before a job is persisted,
// allowing distributed tracing (W3C traceparent / CorrelationID) metadata injection.
func (q *Queue) SetEnqueueHook(fn func(ctx context.Context, job *Job)) {
	q.observerMu.Lock()
	q.enqueueHook = fn
	q.observerMu.Unlock()
}

func (q *Queue) invokeEnqueueHook(ctx context.Context, job *Job) {
	q.observerMu.RLock()
	fn := q.enqueueHook
	q.observerMu.RUnlock()
	if fn != nil && job != nil {
		fn(ctx, job)
	}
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
		func() {
			defer func() {
				if recover() != nil {
					q.statsObserverPanics.Add(1)
				}
			}()
			obs(ctx, eventName, meta)
		}()
	}
}

func (q *Queue) notifyCapacityFreed() {
	if q.capacityCh == nil {
		return
	}
	select {
	case q.capacityCh <- struct{}{}:
	default:
	}
}

func (q *Queue) syncJobIndexesLocked(j *Job) {
	if j == nil || j.ID == "" {
		return
	}
	wasPending := q.pendingSet[j.ID] != nil || q.blockedSet[j.ID] != nil
	if j.Status == StatusPending {
		if j.BlockedByDependencies {
			delete(q.pendingSet, j.ID)
			q.blockedSet[j.ID] = j
		} else {
			delete(q.blockedSet, j.ID)
			q.pendingSet[j.ID] = j
		}
	} else {
		delete(q.pendingSet, j.ID)
		delete(q.blockedSet, j.ID)
		if wasPending {
			q.notifyCapacityFreed()
		}
	}
	if isJobActiveForResource(j.Status) {
		q.activeSet[j.ID] = j
	} else {
		delete(q.activeSet, j.ID)
	}
	if isJobActiveForDedup(j.Status) && j.DedupKey != "" {
		q.dedupActive[dedupScopeKey(j.TenantID, j.DedupKey)] = j.ID
	} else if j.DedupKey != "" && q.dedupActive[dedupScopeKey(j.TenantID, j.DedupKey)] == j.ID {
		delete(q.dedupActive, dedupScopeKey(j.TenantID, j.DedupKey))
	}
	if j.IdempotencyKey != "" {
		idemKey := idempotencyScopeKey(j.TenantID, j.Queue, j.IdempotencyKey)
		q.idempotencyIndex[idemKey] = j.ID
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
	if opts.AdmissionPolicy == "" {
		opts.AdmissionPolicy = AdmissionReject
	}
	if opts.MaxPendingProducers <= 0 {
		opts.MaxPendingProducers = 128
	}
	if opts.DefaultMaxRetries <= 0 {
		opts.DefaultMaxRetries = 3
	}
	if opts.RetryBackoff <= 0 {
		opts.RetryBackoff = 50 * time.Millisecond
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 5 * time.Minute
	}
	if opts.JitterFraction <= 0 {
		opts.JitterFraction = 0.25
	} else if opts.JitterFraction > 1.0 {
		opts.JitterFraction = 1.0
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 25 * time.Millisecond
	}
	if opts.JobTimeout <= 0 {
		opts.JobTimeout = 30 * time.Second
	}
	if opts.LeaseDuration <= 0 {
		opts.LeaseDuration = DefaultLeaseDuration
	}
	if opts.DefaultIdempotencyWindow <= 0 {
		opts.DefaultIdempotencyWindow = DefaultIdempotencyWindow
	}
	if opts.MaxPayloadBytes <= 0 {
		opts.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	if opts.MaxMetadataEntries <= 0 {
		opts.MaxMetadataEntries = DefaultMaxMetadataEntries
	}
	if opts.MaxMetadataKeyBytes <= 0 {
		opts.MaxMetadataKeyBytes = DefaultMaxMetadataKeyBytes
	}
	if opts.MaxMetadataValueBytes <= 0 {
		opts.MaxMetadataValueBytes = DefaultMaxMetadataValueBytes
	}
	if opts.MaxAttemptHistoryPerJob <= 0 {
		opts.MaxAttemptHistoryPerJob = DefaultMaxAttemptHistoryPerJob
	}
	if opts.MaxPrefetch <= 0 {
		opts.MaxPrefetch = 1
	}
	if opts.UnknownHandlerPolicy == "" {
		opts.UnknownHandlerPolicy = UnknownHandlerFailPermanent
	}
	if opts.UnknownSchemaPolicy == "" {
		opts.UnknownSchemaPolicy = UnknownSchemaFailPermanent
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

	if opts.Broker != nil {
		opts.StoragePath = ""
	}

	q := &Queue{
		broker:                   opts.Broker,
		storagePath:              opts.StoragePath,
		legacyFullSnapshot:       opts.LegacyFullSnapshotPersistence,
		compactionThreshold:      compactionThreshold,
		disableAutoCompaction:    opts.DisableAutoCompaction,
		maxWALRecordBytes:        maxWALRecordBytes,
		strictRejectTornTail:     opts.StrictRejectTornTail,
		compactionHook:           opts.CompactionHook,
		faultInjector:            opts.FaultInjector,
		maxPending:               opts.MaxPending,
		admissionPolicy:          opts.AdmissionPolicy,
		maxPendingProducers:      opts.MaxPendingProducers,
		defaultMaxRetries:        opts.DefaultMaxRetries,
		retryBackoff:             opts.RetryBackoff,
		maxBackoff:               opts.MaxBackoff,
		jitterFraction:           opts.JitterFraction,
		exponentialBackoff:       opts.ExponentialBackoff,
		pollInterval:             opts.PollInterval,
		jobTimeout:               opts.JobTimeout,
		leaseDuration:            opts.LeaseDuration,
		defaultIdempotencyWindow: opts.DefaultIdempotencyWindow,
		maxPayloadBytes:          opts.MaxPayloadBytes,
		maxMetadataEntries:       opts.MaxMetadataEntries,
		maxMetadataKeyBytes:      opts.MaxMetadataKeyBytes,
		maxMetadataValueBytes:    opts.MaxMetadataValueBytes,
		maxAttemptHistoryPerJob:  opts.MaxAttemptHistoryPerJob,
		maxStorageBytes:          opts.MaxStorageBytes,
		maxInFlight:              opts.MaxInFlight,
		maxPrefetch:              opts.MaxPrefetch,
		priorityFairnessQuantum:  opts.PriorityFairnessQuantum,
		maxStarvationWait:        opts.MaxStarvationWait,
		unknownHandlerPolicy:     opts.UnknownHandlerPolicy,
		unknownSchemaPolicy:      opts.UnknownSchemaPolicy,
		shutdownCancelInFlight:   opts.ShutdownCancelInFlight,
		maxEventsPerJob:          opts.MaxEventsPerJob,
		maxEventBytesPerJob:      opts.MaxEventBytesPerJob,
		maxConcurrentPerQueue:    perQueueLimits,
		maxConcurrentPerTenant:   opts.MaxConcurrentPerTenant,
		maxPendingPerTenant:      opts.MaxPendingPerTenant,
		tenantQuotas:             cloneTenantQuotas(opts.TenantQuotas),
		handlers:                 make(map[string]HandlerFunc),
		schemaVersions:           make(map[string]map[int]bool),
		reconcilers:              make(map[string]ReconcileFunc),
		jobs:                     make(map[string]*Job),
		pendingSet:               make(map[string]*Job),
		blockedSet:               make(map[string]*Job),
		dependents:               make(map[string][]string),
		activeSet:                make(map[string]*Job),
		dedupActive:              make(map[string]string),
		idempotencyIndex:         make(map[string]string),
		resourceEpochs:           make(map[string]uint64),
		activeCancels:            make(map[string]context.CancelCauseFunc),
		queueRateLimits:          make(map[string]*queueRateBucket),
		paused:                   make(map[string]bool),
		batches:                  make(map[string]*batchRecord),
		subscribers:              make(map[string]map[string]*JobSubscription),
		capacityCh:               make(chan struct{}, 1),
		wakeCh:                   make(chan struct{}, 1),
	}
	for qn, rl := range opts.QueueRateLimits {
		targetQ := qn
		if strings.TrimSpace(targetQ) == "" {
			targetQ = rl.Queue
		}
		if rl.RatePerSec > 0 {
			q.SetQueueRateLimit(targetQ, rl.RatePerSec, rl.Burst)
		}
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
			j.LeaseExpiresAt = time.Time{}
			if hasInFlightExternalEffect(j.Effects) {
				j.Status = StatusUncertain
				j.CancelAcknowledged = false
				j.LastError = ErrUncertainOutcome.Error()
				q.appendJobEventLocked(j, "job.uncertain", "interrupted during external effect; awaiting reconciliation", "", j.Progress, nil)
			} else if j.Status == StatusCancelling {
				j.Status = StatusCancelled
				j.CancelledAt = now
				j.CancelAcknowledged = false
				q.totalCancelled.Add(1)
				q.appendJobEventLocked(j, "job.cancelled", "cancelled during crash recovery (unacknowledged by worker)", "", j.Progress, nil)
			} else {
				j.Status = StatusPending
				q.appendJobEventLocked(j, "job.recovered", "reset from running to pending after restart", "", j.Progress, nil)
			}
			j.UpdatedAt = now
			recovered = true
			recoveredJobs = append(recoveredJobs, j)
			q.lastRecoveryCount.Add(1)
		}
		q.jobs[j.ID] = j
		q.order = append(q.order, j.ID)
		q.syncJobIndexesLocked(j)
	}
	if dagMutated := q.rebuildAndReconcileDAGDependenciesLocked(now); len(dagMutated) > 0 {
		recovered = true
		recoveredJobs = append(recoveredJobs, dagMutated...)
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
	q.invokeEnqueueHook(ctx, &job)
	if q.broker != nil {
		return q.enqueueViaBroker(ctx, job)
	}
	var (
		cloned  Job
		ticket  persistTicket
		cancels []context.CancelCauseFunc
		err     error
	)
	for {
		tLock := time.Now()
		q.mu.Lock()
		cloned, ticket, cancels, err = q.enqueuePrepareLocked(ctx, job, true)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		if err == nil {
			break
		}
		if errors.Is(err, ErrQueueCapacityExceeded) && q.admissionPolicy == AdmissionBlock {
			if q.maxPendingProducers > 0 && int(q.waitingProducers.Load()) >= q.maxPendingProducers {
				return Job{}, ErrProducerBackpressureExceeded
			}
			q.waitingProducers.Add(1)
			select {
			case <-ctx.Done():
				q.waitingProducers.Add(-1)
				return Job{}, ctx.Err()
			case <-q.capacityCh:
				q.waitingProducers.Add(-1)
			}
			if err := ctx.Err(); err != nil {
				return Job{}, err
			}
			continue
		}
		return Job{}, err
	}
	if err := q.commitPersistTicket(ticket); err != nil {
		q.mu.Lock()
		q.rollbackEnqueuedJobLocked(cloned.ID, cloned.DedupKey)
		q.restorePriorSnapshotsLocked(ticket.priorSnapshots)
		q.mu.Unlock()
		if errors.Is(err, ErrStorageSyncAmbiguous) || q.storageAmbiguous.Load() {
			return Job{}, &UncertainCommitError{
				JobID:          cloned.ID,
				IdempotencyKey: cloned.IdempotencyKey,
				DedupKey:       cloned.DedupKey,
				Cause:          err,
			}
		}
		return Job{}, err
	}
	if ticket.deferredPendingID != "" {
		q.mu.Lock()
		if j, ok := q.jobs[ticket.deferredPendingID]; ok && j.Status == StatusPending {
			q.syncJobIndexesLocked(j)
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
			"job_id":          cloned.ID,
			"job_type":        cloned.Type,
			"queue":           cloned.Queue,
			"priority":        cloned.Priority,
			"batch_id":        cloned.BatchID,
			"chain_id":        cloned.ChainID,
			"idempotency_key": cloned.IdempotencyKey,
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
	var tenantID string
	if existing, ok := q.jobs[jobID]; ok && existing != nil {
		tenantID = existing.TenantID
		if existing.IdempotencyKey != "" {
			iKey := idempotencyScopeKey(existing.TenantID, existing.Queue, existing.IdempotencyKey)
			if q.idempotencyIndex[iKey] == jobID {
				delete(q.idempotencyIndex, iKey)
			}
		}
		q.unregisterJobDependenciesLocked(jobID)
	}
	delete(q.jobs, jobID)
	delete(q.pendingSet, jobID)
	delete(q.blockedSet, jobID)
	delete(q.activeSet, jobID)
	dScope := dedupScopeKey(tenantID, dedupKey)
	if dScope != "" && q.dedupActive[dScope] == jobID {
		delete(q.dedupActive, dScope)
	}
	for i := len(q.order) - 1; i >= 0; i-- {
		if q.order[i] == jobID {
			q.order = append(q.order[:i], q.order[i+1:]...)
			break
		}
	}
	q.notifyCapacityFreed()
}

func (q *Queue) enqueueLocked(ctx context.Context, job Job) (Job, error) {
	cloned, ticket, cancels, err := q.enqueuePrepareLocked(ctx, job, false)
	if err != nil {
		return Job{}, err
	}
	if err := q.commitPersistTicket(ticket); err != nil {
		q.rollbackEnqueuedJobLocked(cloned.ID, cloned.DedupKey)
		q.restorePriorSnapshotsLocked(ticket.priorSnapshots)
		if errors.Is(err, ErrStorageSyncAmbiguous) || q.storageAmbiguous.Load() {
			return Job{}, &UncertainCommitError{
				JobID:          cloned.ID,
				IdempotencyKey: cloned.IdempotencyKey,
				DedupKey:       cloned.DedupKey,
				Cause:          err,
			}
		}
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
	job.Type = jobType
	job.Queue = queueName
	job.TenantID = strings.TrimSpace(job.TenantID)
	job.ResourceKey = strings.TrimSpace(job.ResourceKey)
	job.CreatedBy = strings.TrimSpace(job.CreatedBy)
	job.CorrelationID = strings.TrimSpace(job.CorrelationID)
	job.IdempotencyKey = strings.TrimSpace(job.IdempotencyKey)

	now := time.Now().UTC()
	idempotentExisting, err := q.validateJobAdmissionLocked(&job, now)
	if err != nil {
		return Job{}, persistTicket{}, nil, err
	}
	if idempotentExisting != nil {
		return idempotentExisting.Clone(), persistTicket{}, nil, nil
	}

	if job.DedupKey != "" {
		dScope := dedupScopeKey(job.TenantID, job.DedupKey)
		if existingID, ok := q.dedupActive[dScope]; ok {
			if existing := q.jobs[existingID]; existing != nil && isJobActiveForDedup(existing.Status) {
				return Job{}, persistTicket{}, nil, ErrDuplicateJob
			}
			delete(q.dedupActive, dScope)
		}
	}

	if job.ID == "" {
		job.ID = newJobID()
	}

	var failedDepParentID string
	if len(job.DependsOn) > 0 || job.OnDependencyFailure != "" {
		normDeps, normPol, unmet, failedPID, depErr := q.validateAndEvaluateJobDepsLocked(job.ID, job.DependsOn, job.OnDependencyFailure)
		if depErr != nil {
			return Job{}, persistTicket{}, nil, depErr
		}
		job.DependsOn = normDeps
		if len(normDeps) > 0 || job.OnDependencyFailure != "" {
			job.OnDependencyFailure = normPol
		}
		job.UnmetDependencies = unmet
		job.BlockedByDependencies = unmet > 0 && failedPID == ""
		failedDepParentID = failedPID
	} else {
		job.UnmetDependencies = 0
		job.BlockedByDependencies = false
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
					q.totalCancelled.Add(1)
					q.syncJobIndexesLocked(existing)
					q.appendJobEventLocked(existing, "job.cancelled", reason, "", existing.Progress, nil)
					mutatedJobs = append(mutatedJobs, existing)
					if depMut := q.resolveDependentsOnTerminalLocked(existing, now); len(depMut) > 0 {
						mutatedJobs = append(mutatedJobs, depMut...)
					}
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

	if q.pendingAdmissionCountLocked() >= q.maxPending {
		q.restorePriorSnapshotsLocked(priorSnapshots)
		return Job{}, persistTicket{}, nil, ErrQueueCapacityExceeded
	}
	if err := q.checkTenantPendingQuotaLocked(job.TenantID); err != nil {
		q.restorePriorSnapshotsLocked(priorSnapshots)
		return Job{}, persistTicket{}, nil, err
	}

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
	if failedDepParentID != "" {
		reason := "dependency_failed:" + failedDepParentID
		job.Status = StatusCancelled
		job.BlockedByDependencies = false
		job.CancelRequestedAt = now
		job.CancelledAt = now
		job.CancelReason = reason
		job.CancelAcknowledged = true
		job.LastError = reason
		q.totalCancelled.Add(1)
	}

	stored := job.Clone()
	if stored.Status == StatusCancelled {
		q.appendJobEventLocked(&stored, "job.cancelled", stored.CancelReason, "", 0, map[string]string{
			"reason":           stored.CancelReason,
			"failed_parent_id": failedDepParentID,
		})
	} else {
		q.appendJobEventLocked(&stored, "job.enqueued", "Job accepted into queue "+queueName, "", 0, nil)
	}
	q.jobs[stored.ID] = &stored
	if isJobActiveForResource(stored.Status) {
		q.activeSet[stored.ID] = &stored
	}
	if len(stored.DependsOn) > 0 {
		q.registerJobDependenciesLocked(stored.ID, stored.DependsOn)
	}
	holdPending := stored.Status == StatusPending && deferPendingUntilSync && q.storagePath != "" && !q.legacyFullSnapshot
	if !holdPending && stored.Status == StatusPending {
		if stored.BlockedByDependencies {
			q.blockedSet[stored.ID] = &stored
		} else {
			q.pendingSet[stored.ID] = &stored
		}
	}
	if isJobActiveForDedup(stored.Status) && stored.DedupKey != "" {
		q.dedupActive[dedupScopeKey(stored.TenantID, stored.DedupKey)] = stored.ID
	}
	if stored.IdempotencyKey != "" {
		q.idempotencyIndex[idempotencyScopeKey(stored.TenantID, stored.Queue, stored.IdempotencyKey)] = stored.ID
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
	if q.broker != nil {
		j, ok, err := q.broker.GetJob(context.Background(), id)
		return j, err == nil && ok
	}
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
	if q.broker != nil {
		out, _ := q.broker.ListJobs(context.Background(), statusFilter)
		return out
	}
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
// Ordering: Priority DESC -> RunAt ASC -> Seq ASC (with optional starvation promotion and priority fairness quantum).
func (q *Queue) ProcessNextFromQueues(ctx context.Context, queues ...string) (bool, error) {
	if q.broker != nil {
		return q.processNextViaBroker(ctx, queues...)
	}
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

	sweptMutated, sweepCancels := q.sweepExpiredLeasesAndPendingLocked(now)

	claimed := q.selectCandidateJobLocked(now, allowed)
	if claimed == nil {
		var sweepTicket persistTicket
		if len(sweptMutated) > 0 {
			sweepTicket, _ = q.preparePersistJobsLocked(sweptMutated...)
		}
		q.statsMutexHoldNanos.Add(time.Since(tClaimLock).Nanoseconds())
		q.mu.Unlock()
		if len(sweptMutated) > 0 {
			_ = q.commitPersistTicket(sweepTicket)
		}
		for _, cfn := range sweepCancels {
			cfn(ErrLeaseLost)
		}
		return false, nil
	}

	preClaimSnapshot := claimed.Clone()
	rateNow := q.rateClockNowLocked()
	rateUndo, hadRate := q.consumeQueueRateTokenLocked(claimed.Queue, rateNow)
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
	leaseDur := claimed.LeaseDuration
	if leaseDur <= 0 {
		leaseDur = q.leaseDuration
	}
	if leaseDur > 0 {
		claimed.LeaseDuration = leaseDur
		claimed.LeaseExpiresAt = now.Add(leaseDur)
	}
	claimed.UpdatedAt = now
	claimed.HeartbeatAt = now
	q.syncJobIndexesLocked(claimed)
	q.appendJobEventLocked(claimed, "job.started", fmt.Sprintf("Job execution started (attempt %d, lease epoch %d)", claimed.Attempts, claimed.LeaseEpoch), "", claimed.Progress, map[string]string{
		"attempt":        strconv.Itoa(claimed.Attempts),
		"lease_epoch":    strconv.FormatUint(claimed.LeaseEpoch, 10),
		"resource_epoch": strconv.FormatUint(claimed.ResourceEpoch, 10),
	})
	baseHandler := q.handlers[claimed.Type]
	schemaAllowed := q.isSchemaVersionAllowedLocked(claimed.Type, claimed.PayloadVersion)
	unknownSchemaPol := q.unknownSchemaPolicy
	unknownHandlerPol := q.unknownHandlerPolicy
	var mws []JobMiddleware
	if len(q.middlewares) > 0 {
		mws = append([]JobMiddleware(nil), q.middlewares...)
	}

	jobCancelCtx, cancelJobCause := context.WithCancelCause(ctx)
	q.activeCancels[claimed.ID] = cancelJobCause

	jobSnapshot := claimed.Clone()
	persistList := append(sweptMutated, claimed)
	claimTicket, claimPrepErr := q.preparePersistJobsLocked(persistList...)
	if claimPrepErr != nil {
		cancelJobCause(nil)
		delete(q.activeCancels, claimed.ID)
		*claimed = preClaimSnapshot
		q.restoreQueueRateTokenLocked(preClaimSnapshot.Queue, rateUndo, hadRate)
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
	for _, cfn := range sweepCancels {
		cfn(ErrLeaseLost)
	}
	if claimCommitErr := q.commitPersistTicket(claimTicket); claimCommitErr != nil {
		cancelJobCause(nil)
		q.mu.Lock()
		delete(q.activeCancels, jobSnapshot.ID)
		if cur, ok := q.jobs[jobSnapshot.ID]; ok && cur.LeaseEpoch == jobSnapshot.LeaseEpoch {
			*cur = preClaimSnapshot
			q.restoreQueueRateTokenLocked(preClaimSnapshot.Queue, rateUndo, hadRate)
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

	q.inFlightHandlers.Add(1)
	defer q.inFlightHandlers.Add(-1)

	var execErr error
	var jobCause error
	if !schemaAllowed {
		verErr := fmt.Errorf("%w: job %s type %q payload version %d", ErrUnsupportedPayloadVersion, jobSnapshot.ID, jobSnapshot.Type, jobSnapshot.PayloadVersion)
		switch unknownSchemaPol {
		case UnknownSchemaDefer:
			execErr = RetryAfterError(verErr, q.retryBackoff)
		case UnknownSchemaRetry:
			execErr = verErr
		default:
			execErr = PermanentError(verErr)
		}
		cancelJobCause(nil)
	} else if baseHandler == nil {
		unkErr := fmt.Errorf("%w: %s", ErrUnknownJobType, jobSnapshot.Type)
		switch unknownHandlerPol {
		case UnknownHandlerDefer:
			execErr = RetryAfterError(unkErr, q.retryBackoff)
		case UnknownHandlerRetry:
			execErr = unkErr
		default:
			execErr = PermanentError(unkErr)
		}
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
	_, wasStillTracked := q.activeCancels[jobSnapshot.ID]
	delete(q.activeCancels, jobSnapshot.ID)
	if !wasStillTracked {
		// This handler's lease was reaped or Shutdown timed out while it was still running.
		if q.uncooperativeHandlers.Load() > 0 {
			q.uncooperativeHandlers.Add(-1)
		}
		q.statsMutexHoldNanos.Add(time.Since(tFinishLock).Nanoseconds())
		q.mu.Unlock()
		return true, nil
	}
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
	current.LeaseExpiresAt = time.Time{}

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
		q.recordAttemptHistoryLocked(current, jobSnapshot.Attempts, jobSnapshot.LeaseEpoch, now, finishTime, "uncertain", errMsg)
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
		q.recordAttemptHistoryLocked(current, jobSnapshot.Attempts, jobSnapshot.LeaseEpoch, now, finishTime, "completed", "")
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
		q.totalCancelled.Add(1)
		q.recordAttemptHistoryLocked(current, jobSnapshot.Attempts, jobSnapshot.LeaseEpoch, now, finishTime, "cancelled", current.CancelReason)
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
		isPerm := errors.As(execErr, &permErr)
		expired := !current.ExpiresAt.IsZero() && !finishTime.Before(current.ExpiresAt)

		if expired {
			current.Status = StatusExpired
			current.ExpiredAt = finishTime
			current.LastError = execErr.Error()
			q.totalExpired.Add(1)
			q.recordAttemptHistoryLocked(current, jobSnapshot.Attempts, jobSnapshot.LeaseEpoch, now, finishTime, "expired", execErr.Error())
			q.syncJobIndexesLocked(current)
			q.appendJobEventLocked(current, "job.expired", "Job expired before retry could be scheduled: "+execErr.Error(), "", current.Progress, nil)
			outcomeEvent = "queue.job.expired"
			if current.ChainID != "" {
				chainFailedID = current.ChainID
			}
			if current.BatchID != "" {
				batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, current.BatchID, current.Clone(), false)
			}
		} else if errors.As(execErr, &retryAfter) {
			if retryAfter.deferAttempt && current.Attempts > 0 {
				current.Attempts--
			}
			current.Status = StatusPending
			current.LastError = retryAfter.Error()
			current.RunAt = finishTime.Add(retryAfter.delay)
			q.recordAttemptHistoryLocked(current, jobSnapshot.Attempts, jobSnapshot.LeaseEpoch, now, finishTime, "deferred", retryAfter.Error())
			q.syncJobIndexesLocked(current)
			q.totalRetried.Add(1)
			q.appendJobEventLocked(current, "job.retried", retryAfter.Error(), "", current.Progress, nil)
			outcomeEvent = "queue.job.retried"
		} else if !isPerm && current.Attempts < current.MaxAttempts {
			current.Status = StatusPending
			current.LastError = execErr.Error()
			backoff := q.computeBackoff(current.Attempts)
			current.RunAt = finishTime.Add(backoff)
			q.recordAttemptHistoryLocked(current, jobSnapshot.Attempts, jobSnapshot.LeaseEpoch, now, finishTime, "retried", execErr.Error())
			q.syncJobIndexesLocked(current)
			q.totalRetried.Add(1)
			q.appendJobEventLocked(current, "job.retried", execErr.Error(), "", current.Progress, nil)
			outcomeEvent = "queue.job.retried"
		} else {
			current.Status = StatusFailed
			current.LastError = execErr.Error()
			q.recordAttemptHistoryLocked(current, jobSnapshot.Attempts, jobSnapshot.LeaseEpoch, now, finishTime, "failed", execErr.Error())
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
	finishPersist := []*Job{current}
	if nextChainStep != nil {
		if ncj := q.jobs[nextChainStep.ID]; ncj != nil {
			finishPersist = append(finishPersist, ncj)
		}
	}
	if isTerminalStatus(current.Status) {
		if depMut := q.resolveDependentsOnTerminalLocked(current, finishTime); len(depMut) > 0 {
			finishPersist = append(finishPersist, depMut...)
		}
	}
	finishTicket, finishPrepErr := q.preparePersistJobsLocked(finishPersist...)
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
	var base time.Duration
	if !q.exponentialBackoff {
		base = q.retryBackoff * time.Duration(attempt)
	} else {
		shift := attempt - 1
		if shift > 10 {
			shift = 10
		}
		base = q.retryBackoff * time.Duration(1<<shift)
	}
	if q.maxBackoff > 0 && base > q.maxBackoff {
		base = q.maxBackoff
	}
	if q.jitterFraction > 0 && base > 0 {
		var b [4]byte
		_, _ = rand.Read(b[:])
		jitterMax := int64(float64(base) * q.jitterFraction)
		if jitterMax > 0 {
			jitter := int64(binary.LittleEndian.Uint32(b[:])) % jitterMax
			base += time.Duration(jitter)
			if q.maxBackoff > 0 && base > q.maxBackoff {
				base = q.maxBackoff
			}
		}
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
	q.configuredWorkers = n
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
						select {
						case <-stopCh:
							return
						case <-ctx.Done():
							return
						default:
						}
						ran, err := q.ProcessNext(ctx)
						if err != nil || !ran {
							break
						}
					}
				case <-ticker.C:
					for {
						select {
						case <-stopCh:
							return
						case <-ctx.Done():
							return
						default:
						}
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

// Shutdown stops background workers, applies configured in-flight cancellation, compacts uncompacted
// WAL mutations when all workers exit cleanly, releases the advisory writer lock, and waits for
// in-flight jobs to finish until ctx expires. If ctx expires while uncooperative handlers remain
// running, Shutdown closes storage without compacting over active WAL state and returns an error
// wrapping both ctx.Err() and ErrUncooperativeHandlers.
func (q *Queue) Shutdown(ctx context.Context) error {
	q.mu.Lock()
	q.closed = true
	q.stopRateWakeTimerLocked()
	q.notifyCapacityFreed()
	var shutdownCancels []context.CancelCauseFunc
	if q.shutdownCancelInFlight {
		for _, cfn := range q.activeCancels {
			if cfn != nil {
				shutdownCancels = append(shutdownCancels, cfn)
			}
		}
	}
	if !q.workersRunning {
		inFlight := int(q.inFlightHandlers.Load())
		if inFlight == 0 && q.storagePath != "" && !q.storageAmbiguous.Load() && !q.legacyFullSnapshot && !q.disableAutoCompaction && q.walRecordsSinceCompact > 0 {
			_ = q.compactSnapshotLocked()
		}
		q.mu.Unlock()
		for _, cfn := range shutdownCancels {
			cfn(ErrQueueClosed)
		}
		q.closeStorageFile()
		return nil
	}
	q.workersRunning = false
	close(q.stopCh)
	q.mu.Unlock()

	for _, cfn := range shutdownCancels {
		cfn(ErrQueueClosed)
	}

	done := make(chan struct{})
	go func() {
		q.workerWG.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		q.mu.Lock()
		var remainingCancels []context.CancelCauseFunc
		uncoop := 0
		for jobID, cfn := range q.activeCancels {
			if cfn != nil {
				remainingCancels = append(remainingCancels, cfn)
			}
			delete(q.activeCancels, jobID)
			uncoop++
		}
		if uncoop > 0 {
			q.uncooperativeHandlers.Add(int64(uncoop))
		}
		inFlight := int(q.inFlightHandlers.Load())
		if inFlight > uncoop {
			uncoop = inFlight
		}
		q.mu.Unlock()
		for _, cfn := range remainingCancels {
			cfn(ErrQueueClosed)
		}
		// Always close storage and release the writer flock on shutdown deadline expiry,
		// without compacting so that in-flight running jobs remain recoverable on restart.
		q.closeStorageFile()
		if uncoop > 0 {
			return &ShutdownTimeoutError{
				Cause:                 ctx.Err(),
				UncooperativeHandlers: uncoop,
			}
		}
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

// RetryJob resets a Failed, Cancelled, or Expired job back to StatusPending with 0 attempts so workers re-process it,
// while preserving prior AttemptHistory and incrementing ReplayCount.
func (q *Queue) RetryJob(ctx context.Context, jobID string) (Job, error) {
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	if q.broker != nil {
		cloned, err := q.broker.ReplayJob(ctx, jobID)
		if err == nil {
			select {
			case q.wakeCh <- struct{}{}:
			default:
			}
			q.emitEvent(ctx, "queue.job.replayed", map[string]any{
				"job_id":       cloned.ID,
				"job_type":     cloned.Type,
				"replay_count": cloned.ReplayCount,
			})
		}
		return cloned, err
	}
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.mu.Unlock()
		return Job{}, ErrJobNotFound
	}
	if j.Status != StatusFailed && j.Status != StatusCancelled && j.Status != StatusExpired {
		q.mu.Unlock()
		return Job{}, fmt.Errorf("queue: job %q is in status %q (only failed, cancelled, or expired jobs can be retried)", jobID, j.Status)
	}
	now := time.Now().UTC()
	if len(j.AttemptHistory) == 0 && j.Attempts > 0 {
		q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, j.CreatedAt, j.UpdatedAt, string(j.Status), j.LastError)
	}
	j.Status = StatusPending
	j.Attempts = 0
	j.ReplayCount++
	j.LastError = ""
	j.CancelRequestedAt = time.Time{}
	j.CancelledAt = time.Time{}
	j.CancelReason = ""
	j.CancelAcknowledged = false
	j.ExpiredAt = time.Time{}
	if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
		j.ExpiresAt = time.Time{}
	}
	j.RunAt = now
	j.UpdatedAt = now
	j.Seq = q.seq.Add(1)
	q.syncJobIndexesLocked(j)
	q.appendJobEventLocked(j, "job.replayed", "Job re-queued for execution", "", j.Progress, map[string]string{
		"replay_count": strconv.Itoa(j.ReplayCount),
	})
	ticket, _ := q.preparePersistJobsLocked(j)
	cloned := j.Clone()
	q.mu.Unlock()
	_ = q.commitPersistTicket(ticket)
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}

	q.emitEvent(ctx, "queue.job.replayed", map[string]any{
		"job_id":       cloned.ID,
		"job_type":     cloned.Type,
		"replay_count": cloned.ReplayCount,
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
			if len(j.AttemptHistory) == 0 && j.Attempts > 0 {
				q.recordAttemptHistoryLocked(j, j.Attempts, j.LeaseEpoch, j.CreatedAt, j.UpdatedAt, string(j.Status), j.LastError)
			}
			j.Status = StatusPending
			j.Attempts = 0
			j.ReplayCount++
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
		j.BlockedByDependencies = false
		j.CancelRequestedAt = now
		j.CancelledAt = now
		j.CancelReason = reason
		j.CancelAcknowledged = true
		j.UpdatedAt = now
		q.totalCancelled.Add(1)
		q.syncJobIndexesLocked(j)
		q.appendJobEventLocked(j, "job.cancelled", reason, "", j.Progress, map[string]string{"reason": reason})
		persistJobs := []*Job{j}
		if depMut := q.resolveDependentsOnTerminalLocked(j, now); len(depMut) > 0 {
			persistJobs = append(persistJobs, depMut...)
		}
		ticket, _ := q.preparePersistJobsLocked(persistJobs...)
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		_ = q.commitPersistTicket(ticket)
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}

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
		if j.Status == StatusCompleted && (olderThan <= 0 || !j.CompletedAt.After(cutoff)) && !q.hasNonTerminalDependentLocked(id) {
			if j.IdempotencyKey != "" {
				iKey := idempotencyScopeKey(j.TenantID, j.Queue, j.IdempotencyKey)
				if q.idempotencyIndex[iKey] == id {
					delete(q.idempotencyIndex, iKey)
				}
			}
			if j.DedupKey != "" && q.dedupActive[dedupScopeKey(j.TenantID, j.DedupKey)] == id {
				delete(q.dedupActive, dedupScopeKey(j.TenantID, j.DedupKey))
			}
			q.unregisterJobDependenciesLocked(id)
			delete(q.jobs, id)
			delete(q.activeSet, id)
			delete(q.pendingSet, id)
			delete(q.blockedSet, id)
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

// ReplayDeadLetter resets a Failed, Cancelled, or Expired job back to StatusPending for immediate re-execution.
func (q *Queue) ReplayDeadLetter(ctx context.Context, jobID string) (Job, error) {
	return q.RetryJob(ctx, jobID)
}

// ReplayAllDeadLetters replays all jobs currently in the Dead-Letter Queue (StatusFailed) back to StatusPending.
func (q *Queue) ReplayAllDeadLetters(ctx context.Context) (int, error) {
	return q.RetryAllFailed(ctx)
}

// PurgeDeadLetters removes permanently failed jobs (StatusFailed) older than olderThan (pass 0 to remove all failed jobs).
func (q *Queue) PurgeDeadLetters(ctx context.Context, olderThan time.Duration) (int, error) {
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
		if j.Status == StatusFailed && (olderThan <= 0 || !j.UpdatedAt.After(cutoff)) && !q.hasNonTerminalDependentLocked(id) {
			if j.IdempotencyKey != "" {
				iKey := idempotencyScopeKey(j.TenantID, j.Queue, j.IdempotencyKey)
				if q.idempotencyIndex[iKey] == id {
					delete(q.idempotencyIndex, iKey)
				}
			}
			if j.DedupKey != "" && q.dedupActive[dedupScopeKey(j.TenantID, j.DedupKey)] == id {
				delete(q.dedupActive, dedupScopeKey(j.TenantID, j.DedupKey))
			}
			q.unregisterJobDependenciesLocked(id)
			delete(q.jobs, id)
			delete(q.activeSet, id)
			delete(q.pendingSet, id)
			delete(q.blockedSet, id)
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

// ExtractDeadLetters atomically pops up to max failed jobs (or the specified jobIDs) from the Dead-Letter Queue
// so they can be replayed on another node across a cluster mesh.
func (q *Queue) ExtractDeadLetters(ctx context.Context, max int, jobIDs ...string) ([]Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var wanted map[string]bool
	if len(jobIDs) > 0 {
		wanted = make(map[string]bool, len(jobIDs))
		for _, id := range jobIDs {
			if clean := strings.TrimSpace(id); clean != "" {
				wanted[clean] = true
			}
		}
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, ErrQueueClosed
	}
	var extracted []Job
	var extractedIDs []string
	var extractedMap map[string]bool
	for i := len(q.order) - 1; i >= 0; i-- {
		if max > 0 && len(extracted) >= max {
			break
		}
		id := q.order[i]
		j := q.jobs[id]
		if j == nil || j.Status != StatusFailed {
			continue
		}
		if len(wanted) > 0 && !wanted[id] {
			continue
		}
		if extractedMap == nil {
			extractedMap = make(map[string]bool)
		}
		extractedMap[id] = true
		extractedIDs = append(extractedIDs, id)
		extracted = append(extracted, j.Clone())
	}

	if len(extracted) == 0 {
		q.mu.Unlock()
		return nil, nil
	}

	for _, id := range extractedIDs {
		j := q.jobs[id]
		if j != nil {
			if j.IdempotencyKey != "" {
				iKey := idempotencyScopeKey(j.TenantID, j.Queue, j.IdempotencyKey)
				if q.idempotencyIndex[iKey] == id {
					delete(q.idempotencyIndex, iKey)
				}
			}
			if j.DedupKey != "" && q.dedupActive[dedupScopeKey(j.TenantID, j.DedupKey)] == id {
				delete(q.dedupActive, dedupScopeKey(j.TenantID, j.DedupKey))
			}
		}
		delete(q.jobs, id)
		delete(q.activeSet, id)
		delete(q.pendingSet, id)
	}
	keptOrder := make([]string, 0, len(q.order)-len(extractedIDs))
	for _, id := range q.order {
		if !extractedMap[id] {
			keptOrder = append(keptOrder, id)
		}
	}
	q.order = keptOrder
	ticket, prepErr := q.preparePersistPurgeLocked(extractedIDs)
	q.mu.Unlock()
	if prepErr != nil {
		return nil, prepErr
	}
	if err := q.commitPersistTicket(ticket); err != nil {
		return nil, err
	}
	return extracted, nil
}

// ImportAndReplayDeadLetter imports a failed job (e.g. extracted from a remote cluster peer's DLQ)
// and enqueues it locally in StatusPending with ReplayCount incremented and AttemptHistory preserved.
func (q *Queue) ImportAndReplayDeadLetter(ctx context.Context, job Job) (Job, error) {
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	q.mu.Lock()
	if existing, ok := q.jobs[job.ID]; ok && existing != nil && existing.Status == StatusFailed {
		q.mu.Unlock()
		return q.RetryJob(ctx, job.ID)
	}
	q.mu.Unlock()

	now := time.Now().UTC()
	cp := job.Clone()
	if len(cp.AttemptHistory) == 0 && cp.Attempts > 0 {
		cp.AttemptHistory = append(cp.AttemptHistory, JobAttemptRecord{
			Attempt:     cp.Attempts,
			ReplayCount: cp.ReplayCount,
			LeaseEpoch:  cp.LeaseEpoch,
			Outcome:     string(cp.Status),
			Error:       cp.LastError,
			StartedAt:   cp.CreatedAt,
			FinishedAt:  cp.UpdatedAt,
		})
	}
	if cp.ReplayedFromJobID == "" {
		cp.ReplayedFromJobID = cp.ID
	}
	cp.ReplayCount++
	cp.Status = StatusPending
	cp.Attempts = 0
	cp.LastError = ""
	cp.RunAt = now
	if !cp.ExpiresAt.IsZero() && !now.Before(cp.ExpiresAt) {
		cp.ExpiresAt = time.Time{}
	}
	enq, err := q.AcceptStolenJobs(ctx, cp)
	if err != nil {
		return Job{}, err
	}
	if len(enq) == 0 {
		return Job{}, ErrJobNotFound
	}
	return enq[0], nil
}

// StealPending atomically claims and removes up to max ready StatusPending jobs from the queue
// (optionally filtered by named queues) so an idle peer node in a distributed cluster can execute them.
// Jobs belonging to paused queues, in-flight local batches, or serialized resources with active local runs are skipped.
func (q *Queue) StealPending(ctx context.Context, max int, queues ...string) ([]Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if max <= 0 {
		return nil, nil
	}
	var allowed map[string]bool
	if len(queues) > 0 {
		allowed = make(map[string]bool, len(queues))
		for _, qn := range queues {
			if clean := strings.TrimSpace(qn); clean != "" {
				allowed[clean] = true
			}
		}
	}

	now := time.Now().UTC()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, ErrQueueClosed
	}

	// Collect active running resource keys so we never steal a job that must serialize behind an in-flight local job.
	busyResources := make(map[string]bool)
	for _, aj := range q.activeSet {
		if aj != nil && (aj.Status == StatusRunning || aj.Status == StatusCancelling || aj.Status == StatusUncertain) && aj.ResourceKey != "" {
			busyResources[resourceScopeKey(aj.TenantID, aj.ResourceKey)] = true
		}
	}

	var candidates []*Job
	for _, j := range q.pendingSet {
		if j == nil || j.Status != StatusPending || j.BlockedByDependencies {
			continue
		}
		qName := j.Queue
		if qName == "" {
			qName = "default"
		}
		if q.paused[qName] {
			continue
		}
		if len(q.queueRateLimits) > 0 && q.queueRateLimits[qName] != nil {
			continue
		}
		if len(allowed) > 0 && !allowed[qName] {
			continue
		}
		if now.Before(j.RunAt) {
			continue
		}
		if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
			continue
		}
		if j.BatchID != "" && q.batches[j.BatchID] != nil {
			continue
		}
		if j.ResourceKey != "" && busyResources[resourceScopeKey(j.TenantID, j.ResourceKey)] {
			continue
		}
		candidates = append(candidates, j)
	}

	if len(candidates) == 0 {
		q.mu.Unlock()
		return nil, nil
	}

	// Sort candidates so work-stealing pops from the tail of the ready queue (newest Seq / lowest priority first)
	// or highest priority when priorities differ, avoiding head contention with local workers.
	sort.Slice(candidates, func(i, k int) bool {
		if candidates[i].Priority != candidates[k].Priority {
			return candidates[i].Priority > candidates[k].Priority
		}
		return candidates[i].Seq > candidates[k].Seq
	})

	if len(candidates) > max {
		candidates = candidates[:max]
	}

	stolen := make([]Job, 0, len(candidates))
	stolenIDs := make([]string, 0, len(candidates))
	stolenMap := make(map[string]bool, len(candidates))
	for _, j := range candidates {
		cp := j.Clone()
		if cp.Metadata == nil {
			cp.Metadata = make(map[string]string, 1)
		}
		cp.Metadata["stolen_at"] = now.Format(time.RFC3339Nano)
		stolen = append(stolen, cp)
		stolenIDs = append(stolenIDs, j.ID)
		stolenMap[j.ID] = true

		if j.IdempotencyKey != "" {
			iKey := idempotencyScopeKey(j.TenantID, j.Queue, j.IdempotencyKey)
			if q.idempotencyIndex[iKey] == j.ID {
				delete(q.idempotencyIndex, iKey)
			}
		}
		if j.DedupKey != "" && q.dedupActive[dedupScopeKey(j.TenantID, j.DedupKey)] == j.ID {
			delete(q.dedupActive, dedupScopeKey(j.TenantID, j.DedupKey))
		}
		delete(q.jobs, j.ID)
		delete(q.pendingSet, j.ID)
		delete(q.activeSet, j.ID)
		q.notifyCapacityFreed()
	}

	keptOrder := make([]string, 0, len(q.order)-len(stolenIDs))
	for _, id := range q.order {
		if !stolenMap[id] {
			keptOrder = append(keptOrder, id)
		}
	}
	q.order = keptOrder

	ticket, prepErr := q.preparePersistPurgeLocked(stolenIDs)
	q.mu.Unlock()
	if prepErr != nil {
		return nil, prepErr
	}
	if err := q.commitPersistTicket(ticket); err != nil {
		return nil, err
	}

	q.emitEvent(ctx, "queue.jobs.stolen", map[string]any{
		"count":   len(stolen),
		"job_ids": stolenIDs,
	})
	return stolen, nil
}

// AcceptStolenJobs enqueues one or more jobs stolen or forwarded from a remote cluster peer,
// preserving their original Job IDs, AttemptHistory, ReplayCount, and metadata.
func (q *Queue) AcceptStolenJobs(ctx context.Context, jobs ...Job) ([]Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	now := time.Now().UTC()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, ErrQueueClosed
	}

	accepted := make([]Job, 0, len(jobs))
	mutated := make([]*Job, 0, len(jobs))
	for _, incoming := range jobs {
		job := incoming.Clone()
		jobType := strings.TrimSpace(job.Type)
		if jobType == "" {
			continue
		}
		queueName := strings.TrimSpace(job.Queue)
		if queueName == "" {
			queueName = "default"
		}
		job.Type = jobType
		job.Queue = queueName
		if job.ID == "" {
			job.ID = newJobID()
		}
		if existing, exists := q.jobs[job.ID]; exists && existing != nil && existing.Status != StatusFailed && existing.Status != StatusCancelled && existing.Status != StatusExpired {
			accepted = append(accepted, existing.Clone())
			continue
		}
		if q.pendingAdmissionCountLocked() >= q.maxPending {
			break
		}
		job.Status = StatusPending
		if job.MaxAttempts <= 0 {
			job.MaxAttempts = q.defaultMaxRetries
		}
		if job.RunAt.IsZero() {
			job.RunAt = now
		}
		if job.CreatedAt.IsZero() {
			job.CreatedAt = now
		}
		job.UpdatedAt = now
		job.Seq = q.seq.Add(1)
		q.appendJobEventLocked(&job, "job.accepted_peer", "Job accepted into local queue from cluster peer", "", job.Progress, nil)

		stored := job.Clone()
		if _, existed := q.jobs[stored.ID]; !existed {
			q.order = append(q.order, stored.ID)
		}
		q.jobs[stored.ID] = &stored
		q.syncJobIndexesLocked(&stored)
		mutated = append(mutated, &stored)
		accepted = append(accepted, stored.Clone())
	}

	if len(mutated) == 0 {
		q.mu.Unlock()
		return accepted, nil
	}

	ticket, prepErr := q.preparePersistJobsLocked(mutated...)
	q.mu.Unlock()
	if prepErr != nil {
		return nil, prepErr
	}
	if err := q.commitPersistTicket(ticket); err != nil {
		return nil, err
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	return accepted, nil
}

// Stats returns a Horizon-style QueueStats snapshot across all jobs and named queues.
func (q *Queue) Stats() QueueStats {
	if q.broker != nil {
		return q.statsViaBroker()
	}
	now := time.Now().UTC()
	q.mu.Lock()
	st := QueueStats{
		Queues:               make(map[string]int),
		ConfiguredWorkers:    q.configuredWorkers,
		ActiveWorkers:        int(q.inFlightHandlers.Load()),
		UncooperativeWorkers: int(q.uncooperativeHandlers.Load()),
		WaitingProducers:     int(q.waitingProducers.Load()),
		TotalProcessed:       q.totalProcessed.Load(),
		TotalFailed:          q.totalFailed.Load(),
		TotalRetried:         q.totalRetried.Load(),
		TotalCancelled:       q.totalCancelled.Load(),
		TotalExpired:         q.totalExpired.Load(),
		TotalLeaseExpiries:   q.totalLeaseExpiries.Load(),
		LastRecoveryCount:    q.lastRecoveryCount.Load(),
		StorageAmbiguous:     q.storageAmbiguous.Load(),
		StorageHealthy:       !q.storageAmbiguous.Load(),
		ObserverPanics:       q.statsObserverPanics.Load(),
		ObserverDrops:        q.statsObserverDrops.Load(),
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
			if !j.CreatedAt.IsZero() {
				if age := now.Sub(j.CreatedAt); age > st.OldestPendingAge {
					st.OldestPendingAge = age
				}
			}
			if now.Before(j.RunAt) {
				st.Scheduled++
			} else {
				st.Pending++
				if !j.RunAt.IsZero() {
					if lag := now.Sub(j.RunAt); lag > st.MaxScheduleLag {
						st.MaxScheduleLag = lag
					}
				}
			}
		case StatusRunning:
			st.Running++
			if !j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt) {
				st.ExpiredLeasesPending++
			}
		case StatusCancelling:
			st.Cancelling++
			if !j.LeaseExpiresAt.IsZero() && !now.Before(j.LeaseExpiresAt) {
				st.ExpiredLeasesPending++
			}
		case StatusUncertain:
			st.Uncertain++
		case StatusCompleted:
			st.Completed++
		case StatusFailed:
			st.Failed++
		case StatusCancelled:
			st.Cancelled++
		case StatusExpired:
			st.Expired++
		}
	}
	for qn := range q.paused {
		st.PausedQueues = append(st.PausedQueues, qn)
	}
	sort.Strings(st.PausedQueues)
	storagePath := q.storagePath
	q.mu.Unlock()
	if storagePath != "" {
		if info, err := os.Stat(storagePath); err == nil {
			st.StorageBytes = info.Size()
		}
	}
	return st
}

// ============================================================================
// Cron Schedule Parser & Periodic Task Scheduler (Backward-Compatible Helper)
// Note: Dedicated full-featured scheduling (one-time, fixed-rate, fixed-delay,
// IANA time zones, DST policies, misfire recovery, cooperative replacement,
// and durable state recovery) lives in github.com/ericsonweah/rawgo/primitives/scheduler.
// ============================================================================

// CronSchedule represents a parsed 5-field POSIX cron schedule (minute hour dom month dow).
type CronSchedule struct {
	expr          string
	minutes       [60]bool
	hours         [24]bool
	dom           [32]bool
	domRestricted bool
	months        [13]bool
	dow           [7]bool
	dowRestricted bool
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
	cs.domRestricted = fields[2] != "*"
	if err := parseCronField(fields[3], 1, 12, cs.months[:], false); err != nil {
		return nil, fmt.Errorf("queue: cron month field: %w", err)
	}
	if err := parseCronField(fields[4], 0, 7, cs.dow[:], true); err != nil {
		return nil, fmt.Errorf("queue: cron dow field: %w", err)
	}
	cs.dowRestricted = fields[4] != "*"

	if cs.domRestricted {
		maxDays := [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
		satisfiable := false
		for m := 1; m <= 12; m++ {
			if !cs.months[m] {
				continue
			}
			for d := 1; d <= maxDays[m]; d++ {
				if cs.dom[d] {
					satisfiable = true
					break
				}
			}
			if satisfiable {
				break
			}
		}
		if !satisfiable {
			return nil, fmt.Errorf("queue: cron expression %q specifies an impossible calendar date", expr)
		}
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
	limit := t.AddDate(8, 0, 0)
	for t.Before(limit) {
		if !cs.months[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		var dayMatches bool
		if cs.domRestricted && cs.dowRestricted {
			dayMatches = cs.dom[t.Day()] || cs.dow[int(t.Weekday())]
		} else if cs.domRestricted {
			dayMatches = cs.dom[t.Day()]
		} else if cs.dowRestricted {
			dayMatches = cs.dow[int(t.Weekday())]
		} else {
			dayMatches = true
		}
		if !dayMatches {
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

// DistributedLockFunc acquires a distributed singleton lock for taskName (and slotKey) for up to ttl.
type DistributedLockFunc func(ctx context.Context, taskName, slotKey string, ttl time.Duration) (acquired bool, release func(), err error)

// ScheduledTask defines a periodic or cron-scheduled task managed by Scheduler.
type ScheduledTask struct {
	Name          string
	Interval      time.Duration
	Cron          string
	Jitter        time.Duration
	SkipIfRunning bool
	OnOneServer   bool
	LeaseTTL      time.Duration
	Timeout       time.Duration
	Fn            func(ctx context.Context) error
}

// WithOnOneServer returns a copy of ScheduledTask configured to execute on at most one server across a cluster per tick window.
func (t ScheduledTask) WithOnOneServer(ttl ...time.Duration) ScheduledTask {
	t.OnOneServer = true
	if len(ttl) > 0 && ttl[0] > 0 {
		t.LeaseTTL = ttl[0]
	}
	return t
}

// TaskStats reports execution metrics for a registered ScheduledTask.
type TaskStats struct {
	Name           string    `json:"name"`
	Interval       string    `json:"interval"`
	Cron           string    `json:"cron,omitempty"`
	OnOneServer    bool      `json:"on_one_server,omitempty"`
	Runs           int64     `json:"runs"`
	Failures       int64     `json:"failures"`
	SkippedOverlap int64     `json:"skipped_overlap"`
	SkippedCluster int64     `json:"skipped_cluster,omitempty"`
	LastRunAt      time.Time `json:"last_run_at,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
}

type taskState struct {
	def            ScheduledTask
	cronSched      *CronSchedule
	activeRuns     atomic.Int32
	mu             sync.Mutex
	nextRun        time.Time
	lastRun        time.Time
	lastError      string
	seq            uint64
	runs           int64
	failures       int64
	skippedOverlap int64
	skippedCluster int64
}

func (ts *taskState) computeNextRun(from time.Time) time.Time {
	var base time.Time
	if ts.cronSched != nil {
		base = ts.cronSched.Next(from)
		if base.IsZero() {
			return time.Time{}
		}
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
	locker  DistributedLockFunc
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

// SetDistributedLocker installs an optional DistributedLockFunc used by tasks marked OnOneServer.
func (s *Scheduler) SetDistributedLocker(fn DistributedLockFunc) {
	s.mu.Lock()
	s.locker = fn
	s.mu.Unlock()
}

// OnOneServer marks an existing registered task by name to execute on at most one server per scheduled slot.
func (s *Scheduler) OnOneServer(name string, ttl ...time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.tasks[strings.TrimSpace(name)]
	if !ok {
		return fmt.Errorf("queue: scheduled task %q not found", name)
	}
	st.mu.Lock()
	st.def.OnOneServer = true
	if len(ttl) > 0 && ttl[0] > 0 {
		st.def.LeaseTTL = ttl[0]
	}
	st.mu.Unlock()
	return nil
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
	locker := s.locker
	states := make([]*taskState, 0, len(s.tasks))
	for _, st := range s.tasks {
		states = append(states, st)
	}
	s.mu.Unlock()

	for _, st := range states {
		st.mu.Lock()
		due := !st.nextRun.IsZero() && !now.Before(st.nextRun)
		var slotSeq uint64
		if due {
			st.seq++
			slotSeq = st.seq
			st.nextRun = st.computeNextRun(now)
		}
		onOneServer := st.def.OnOneServer
		leaseTTL := st.def.LeaseTTL
		if leaseTTL <= 0 {
			leaseTTL = 30 * time.Second
		}
		taskName := st.def.Name
		st.mu.Unlock()
		if !due {
			continue
		}

		if st.def.SkipIfRunning {
			if !st.activeRuns.CompareAndSwap(0, 1) {
				st.mu.Lock()
				st.skippedOverlap++
				st.mu.Unlock()
				continue
			}
		} else {
			st.activeRuns.Add(1)
		}

		runFn := func(ts *taskState, seq uint64) {
			defer ts.activeRuns.Add(-1)
			defer s.wg.Done()

			if onOneServer && locker != nil {
				slotKey := fmt.Sprintf("occ-%s-%d", taskName, seq)
				acquired, release, lerr := locker(ctx, taskName, slotKey, leaseTTL)
				if lerr != nil || !acquired {
					ts.mu.Lock()
					ts.skippedCluster++
					ts.mu.Unlock()
					return
				}
				if release != nil {
					defer release()
				}
			}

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
			go runFn(st, slotSeq)
		} else {
			runFn(st, slotSeq)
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
			OnOneServer:    st.def.OnOneServer,
			Runs:           st.runs,
			Failures:       st.failures,
			SkippedOverlap: st.skippedOverlap,
			SkippedCluster: st.skippedCluster,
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
