// Package queue provides rawgo-queue and rawgo-jobs: a high-performance, durable
// and in-memory priority background job queue, generic typed job dispatcher,
// sequential job chains, fan-out/fan-in job batches, job interceptor middleware,
// Dead-Letter Queue (DLQ) replay control plane, and a 5-field POSIX cron scheduler
// using only the Go standard library.
package queue

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
)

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
	StatusPending   JobStatus = "pending"
	StatusRunning   JobStatus = "running"
	StatusCompleted JobStatus = "completed"
	StatusFailed    JobStatus = "failed"
	StatusCancelled JobStatus = "cancelled"
)

// Job represents a unit of background work.
type Job struct {
	ID              string            `json:"id"`
	Type            string            `json:"type"`
	Queue           string            `json:"queue,omitempty"`
	Priority        int               `json:"priority,omitempty"`
	Payload         map[string]string `json:"payload,omitempty"`
	Data            json.RawMessage   `json:"data,omitempty"`
	DedupKey        string            `json:"dedup_key,omitempty"`
	Status          JobStatus         `json:"status"`
	Attempts        int               `json:"attempts"`
	MaxAttempts     int               `json:"max_attempts"`
	Timeout         time.Duration     `json:"timeout,omitempty"`
	LastError       string            `json:"last_error,omitempty"`
	Progress        int               `json:"progress,omitempty"`
	ProgressMessage string            `json:"progress_message,omitempty"`
	BatchID         string            `json:"batch_id,omitempty"`
	ChainID         string            `json:"chain_id,omitempty"`
	ChainSteps      []Job             `json:"chain_steps,omitempty"`
	Seq             uint64            `json:"seq,omitempty"`
	RunAt           time.Time         `json:"run_at"`
	HeartbeatAt     time.Time         `json:"heartbeat_at,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	CompletedAt     time.Time         `json:"completed_at,omitempty"`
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

// Options configures a Queue instance.
type Options struct {
	StoragePath        string
	MaxPending         int
	DefaultMaxRetries  int
	RetryBackoff       time.Duration
	ExponentialBackoff bool
	PollInterval       time.Duration
	JobTimeout         time.Duration
}

// ObserverFunc receives lifecycle and telemetry notifications from a Queue instance.
type ObserverFunc func(ctx context.Context, eventName string, meta map[string]any)

// QueueStats reports Horizon-style live metrics across all jobs and named queues.
type QueueStats struct {
	Pending        int            `json:"pending"`
	Scheduled      int            `json:"scheduled"`
	Running        int            `json:"running"`
	Completed      int            `json:"completed"`
	Failed         int            `json:"failed"`
	Cancelled      int            `json:"cancelled"`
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
	queue *Queue
	jobID string
}

// ReportProgress updates the running job's progress percentage (0..100) and status message from inside a HandlerFunc.
func ReportProgress(ctx context.Context, pct int, message string) {
	if h, ok := ctx.Value(jobContextKey{}).(activeJobHandle); ok && h.queue != nil {
		_ = h.queue.UpdateProgress(ctx, h.jobID, pct, message)
	}
}

// Touch updates the running job's heartbeat timestamp from inside a HandlerFunc.
func Touch(ctx context.Context) {
	if h, ok := ctx.Value(jobContextKey{}).(activeJobHandle); ok && h.queue != nil {
		_ = h.queue.TouchJob(h.jobID)
	}
}

// Queue manages job submission, priority ordering, durable persistence, chains, batches, middlewares, and worker execution.
type Queue struct {
	mu                 sync.Mutex
	storagePath        string
	maxPending         int
	defaultMaxRetries  int
	retryBackoff       time.Duration
	exponentialBackoff bool
	pollInterval       time.Duration
	jobTimeout         time.Duration

	handlers    map[string]HandlerFunc
	middlewares []JobMiddleware
	jobs        map[string]*Job
	pendingSet  map[string]*Job
	dedupActive map[string]string
	order       []string
	paused      map[string]bool
	batches     map[string]*batchRecord
	seq         atomic.Uint64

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

// New creates a new Queue. If opts.StoragePath is non-empty, jobs are persisted
// atomically to disk and any jobs left in "running" state from a prior crash are
// reset to "pending" on startup. No background workers start until StartWorkers is called.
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

	q := &Queue{
		storagePath:        opts.StoragePath,
		maxPending:         opts.MaxPending,
		defaultMaxRetries:  opts.DefaultMaxRetries,
		retryBackoff:       opts.RetryBackoff,
		exponentialBackoff: opts.ExponentialBackoff,
		pollInterval:       opts.PollInterval,
		jobTimeout:         opts.JobTimeout,
		handlers:           make(map[string]HandlerFunc),
		jobs:               make(map[string]*Job),
		pendingSet:         make(map[string]*Job),
		dedupActive:        make(map[string]string),
		paused:             make(map[string]bool),
		batches:            make(map[string]*batchRecord),
		wakeCh:             make(chan struct{}, 1),
	}

	if q.storagePath != "" {
		if err := os.MkdirAll(filepath.Dir(q.storagePath), 0o700); err != nil {
			return nil, fmt.Errorf("queue: create storage dir: %w", err)
		}
		if err := q.loadFromDiskLocked(); err != nil {
			return nil, err
		}
	}
	return q, nil
}

func (q *Queue) loadFromDiskLocked() error {
	raw, err := os.ReadFile(q.storagePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("queue: read storage: %w", err)
	}
	var list []*Job
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("queue: decode storage: %w", err)
	}
	recovered := false
	for _, j := range list {
		if j.Queue == "" {
			j.Queue = "default"
		}
		if j.Seq == 0 {
			j.Seq = q.seq.Add(1)
		} else if j.Seq > q.seq.Load() {
			q.seq.Store(j.Seq)
		}
		if j.Status == StatusRunning {
			j.Status = StatusPending
			j.UpdatedAt = time.Now().UTC()
			recovered = true
		}
		q.jobs[j.ID] = j
		q.order = append(q.order, j.ID)
		if j.Status == StatusPending {
			q.pendingSet[j.ID] = j
			if j.DedupKey != "" {
				q.dedupActive[j.DedupKey] = j.ID
			}
		}
	}
	if recovered {
		return q.persistLocked()
	}
	return nil
}

func (q *Queue) persistLocked() error {
	if q.storagePath == "" {
		return nil
	}
	list := make([]*Job, 0, len(q.order))
	for _, id := range q.order {
		if j, ok := q.jobs[id]; ok {
			list = append(list, j)
		}
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmp := q.storagePath + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, q.storagePath)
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
	q.mu.Lock()
	cloned, err := q.enqueueLocked(ctx, job)
	q.mu.Unlock()
	if err != nil {
		return Job{}, err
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

func (q *Queue) enqueueLocked(ctx context.Context, job Job) (Job, error) {
	if q.closed {
		return Job{}, ErrQueueClosed
	}
	jobType := strings.TrimSpace(job.Type)
	if jobType == "" {
		return Job{}, errors.New("queue: job Type is required")
	}
	queueName := strings.TrimSpace(job.Queue)
	if queueName == "" {
		queueName = "default"
	}

	if job.DedupKey != "" {
		if existingID, ok := q.dedupActive[job.DedupKey]; ok {
			if existing := q.jobs[existingID]; existing != nil && (existing.Status == StatusPending || existing.Status == StatusRunning) {
				return Job{}, ErrDuplicateJob
			}
			delete(q.dedupActive, job.DedupKey)
		}
	}
	if len(q.pendingSet) >= q.maxPending {
		return Job{}, ErrQueueCapacityExceeded
	}

	now := time.Now().UTC()
	if job.ID == "" {
		job.ID = newJobID()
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
	q.jobs[stored.ID] = &stored
	q.pendingSet[stored.ID] = &stored
	if stored.DedupKey != "" {
		q.dedupActive[stored.DedupKey] = stored.ID
	}
	q.order = append(q.order, stored.ID)
	if err := q.persistLocked(); err != nil {
		delete(q.jobs, stored.ID)
		delete(q.pendingSet, stored.ID)
		if stored.DedupKey != "" {
			delete(q.dedupActive, stored.DedupKey)
		}
		q.order = q.order[:len(q.order)-1]
		return Job{}, err
	}

	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	return stored.Clone(), nil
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
	now := time.Now().UTC()
	j.Progress = pct
	j.ProgressMessage = message
	j.HeartbeatAt = now
	j.UpdatedAt = now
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
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[jobID]
	if !ok {
		return ErrJobNotFound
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

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false, ErrQueueClosed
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
		if claimed == nil || isHigherPriorityCandidate(j, claimed) {
			claimed = j
		}
	}

	if claimed == nil {
		q.mu.Unlock()
		return false, nil
	}

	delete(q.pendingSet, claimed.ID)
	claimed.Status = StatusRunning
	claimed.Attempts++
	claimed.UpdatedAt = now
	claimed.HeartbeatAt = now
	baseHandler := q.handlers[claimed.Type]
	var mws []JobMiddleware
	if len(q.middlewares) > 0 {
		mws = append([]JobMiddleware(nil), q.middlewares...)
	}
	jobSnapshot := claimed.Clone()
	_ = q.persistLocked()
	q.mu.Unlock()

	var execErr error
	if baseHandler == nil {
		execErr = fmt.Errorf("%w: %s", ErrUnknownJobType, jobSnapshot.Type)
	} else {
		wrapped := baseHandler
		for i := len(mws) - 1; i >= 0; i-- {
			wrapped = mws[i](wrapped)
		}
		timeout := q.jobTimeout
		if jobSnapshot.Timeout > 0 {
			timeout = jobSnapshot.Timeout
		}
		jctx, cancel := context.WithTimeout(ctx, timeout)
		jctx = context.WithValue(jctx, jobContextKey{}, activeJobHandle{queue: q, jobID: jobSnapshot.ID})
		execErr = invokeJobSafe(jctx, wrapped, jobSnapshot)
		cancel()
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

	q.mu.Lock()
	current, exists := q.jobs[jobSnapshot.ID]
	if !exists {
		q.mu.Unlock()
		return true, nil
	}
	current.UpdatedAt = finishTime

	if execErr == nil {
		current.Status = StatusCompleted
		current.Progress = 100
		current.LastError = ""
		current.CompletedAt = finishTime
		delete(q.pendingSet, current.ID)
		if current.DedupKey != "" && q.dedupActive[current.DedupKey] == current.ID {
			delete(q.dedupActive, current.DedupKey)
		}
		q.totalProcessed.Add(1)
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
			enqStep, err := q.enqueueLocked(ctx, next)
			if err == nil {
				nextChainStep = &enqStep
			}
		} else if current.ChainID != "" {
			chainCompletedID = current.ChainID
		}

		// Handle Fan-Out/Fan-In Batch completion accounting
		if current.BatchID != "" {
			batchCallbackFn = q.recordBatchJobOutcomeLocked(ctx, current.BatchID, current.Clone(), true)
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
			q.pendingSet[current.ID] = current
			q.totalRetried.Add(1)
			outcomeEvent = "queue.job.retried"
		} else if !isPerm && current.Attempts < current.MaxAttempts {
			current.Status = StatusPending
			current.LastError = execErr.Error()
			backoff := q.computeBackoff(current.Attempts)
			current.RunAt = finishTime.Add(backoff)
			q.pendingSet[current.ID] = current
			q.totalRetried.Add(1)
			outcomeEvent = "queue.job.retried"
		} else {
			current.Status = StatusFailed
			current.LastError = execErr.Error()
			delete(q.pendingSet, current.ID)
			if current.DedupKey != "" && q.dedupActive[current.DedupKey] == current.ID {
				delete(q.dedupActive, current.DedupKey)
			}
			q.totalFailed.Add(1)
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
	_ = q.persistLocked()
	q.mu.Unlock()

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

// Shutdown stops background workers and waits for in-flight jobs to finish until ctx expires.
func (q *Queue) Shutdown(ctx context.Context) error {
	q.mu.Lock()
	if !q.workersRunning {
		q.closed = true
		q.mu.Unlock()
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
		return nil
	}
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
	for _, job := range b.jobs {
		job.BatchID = batchID
		if _, err := b.queue.enqueueLocked(ctx, job); err != nil {
			delete(b.queue.batches, batchID)
			b.queue.mu.Unlock()
			return BatchState{}, err
		}
	}
	b.queue.mu.Unlock()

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
	j.RunAt = now
	j.UpdatedAt = now
	j.Seq = q.seq.Add(1)
	q.pendingSet[j.ID] = j
	if j.DedupKey != "" {
		q.dedupActive[j.DedupKey] = j.ID
	}
	_ = q.persistLocked()
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
	cloned := j.Clone()
	q.mu.Unlock()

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
	for _, id := range q.order {
		j := q.jobs[id]
		if j != nil && j.Status == StatusFailed {
			j.Status = StatusPending
			j.Attempts = 0
			j.LastError = ""
			j.RunAt = now
			j.UpdatedAt = now
			j.Seq = q.seq.Add(1)
			q.pendingSet[j.ID] = j
			if j.DedupKey != "" {
				q.dedupActive[j.DedupKey] = j.ID
			}
			replayed++
		}
	}
	if replayed > 0 {
		_ = q.persistLocked()
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
	}
	q.mu.Unlock()
	if replayed > 0 {
		q.emitEvent(ctx, "queue.dlq.replayed_all", map[string]any{"count": replayed})
	}
	return replayed, nil
}

// CancelJob transitions a Pending job to StatusCancelled so it will not be executed.
func (q *Queue) CancelJob(ctx context.Context, jobID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	j, ok := q.jobs[jobID]
	if !ok {
		q.mu.Unlock()
		return ErrJobNotFound
	}
	if j.Status != StatusPending {
		q.mu.Unlock()
		return fmt.Errorf("queue: cannot cancel job in status %q", j.Status)
	}
	j.Status = StatusCancelled
	j.UpdatedAt = time.Now().UTC()
	delete(q.pendingSet, j.ID)
	if j.DedupKey != "" && q.dedupActive[j.DedupKey] == j.ID {
		delete(q.dedupActive, j.DedupKey)
	}
	_ = q.persistLocked()
	q.mu.Unlock()

	q.emitEvent(ctx, "queue.job.cancelled", map[string]any{"job_id": jobID})
	return nil
}

// PurgeCompleted removes completed jobs older than olderThan (pass 0 to remove all completed jobs).
func (q *Queue) PurgeCompleted(ctx context.Context, olderThan time.Duration) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	cutoff := time.Now().UTC().Add(-olderThan)
	q.mu.Lock()
	purged := 0
	keptOrder := make([]string, 0, len(q.order))
	for _, id := range q.order {
		j := q.jobs[id]
		if j == nil {
			continue
		}
		if j.Status == StatusCompleted && (olderThan <= 0 || !j.CompletedAt.After(cutoff)) {
			delete(q.jobs, id)
			purged++
			continue
		}
		keptOrder = append(keptOrder, id)
	}
	q.order = keptOrder
	if purged > 0 {
		_ = q.persistLocked()
	}
	q.mu.Unlock()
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
