// Package queue provides a durable and in-memory background job queue, worker pool
// with retries and backoff, deduplication, capacity bounds, and an overlap-safe
// periodic task scheduler using only the Go standard library.
package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
)

// JobStatus represents the lifecycle state of a background job.
type JobStatus string

const (
	StatusPending   JobStatus = "pending"
	StatusRunning   JobStatus = "running"
	StatusCompleted JobStatus = "completed"
	StatusFailed    JobStatus = "failed"
)

// Job represents a unit of background work.
type Job struct {
	ID          string            `json:"id"`
	Type        string            `json:"type"`
	Payload     map[string]string `json:"payload,omitempty"`
	DedupKey    string            `json:"dedup_key,omitempty"`
	Status      JobStatus         `json:"status"`
	Attempts    int               `json:"attempts"`
	MaxAttempts int               `json:"max_attempts"`
	LastError   string            `json:"last_error,omitempty"`
	RunAt       time.Time         `json:"run_at"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	CompletedAt time.Time         `json:"completed_at,omitempty"`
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
	return cp
}

// HandlerFunc executes a queued Job.
type HandlerFunc func(ctx context.Context, job Job) error

// Options configures a Queue instance.
type Options struct {
	StoragePath       string
	MaxPending        int
	DefaultMaxRetries int
	RetryBackoff      time.Duration
	PollInterval      time.Duration
	JobTimeout        time.Duration
}

// Queue manages job submission, durable persistence, retries, and worker execution.
type Queue struct {
	mu                sync.Mutex
	storagePath       string
	maxPending        int
	defaultMaxRetries int
	retryBackoff      time.Duration
	pollInterval      time.Duration
	jobTimeout        time.Duration

	handlers map[string]HandlerFunc
	jobs     map[string]*Job
	order    []string

	workersRunning bool
	stopCh         chan struct{}
	wakeCh         chan struct{}
	workerWG       sync.WaitGroup
	closed         bool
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
		storagePath:       opts.StoragePath,
		maxPending:        opts.MaxPending,
		defaultMaxRetries: opts.DefaultMaxRetries,
		retryBackoff:      opts.RetryBackoff,
		pollInterval:      opts.PollInterval,
		jobTimeout:        opts.JobTimeout,
		handlers:          make(map[string]HandlerFunc),
		jobs:              make(map[string]*Job),
		wakeCh:            make(chan struct{}, 1),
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
		if j.Status == StatusRunning {
			j.Status = StatusPending
			j.UpdatedAt = time.Now().UTC()
			recovered = true
		}
		q.jobs[j.ID] = j
		q.order = append(q.order, j.ID)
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
	defer q.mu.Unlock()
	if q.closed {
		return Job{}, ErrQueueClosed
	}
	jobType := strings.TrimSpace(job.Type)
	if jobType == "" {
		return Job{}, errors.New("queue: job Type is required")
	}

	pendingCount := 0
	for _, existing := range q.jobs {
		if existing.Status == StatusPending || existing.Status == StatusRunning {
			if existing.Status == StatusPending {
				pendingCount++
			}
			if job.DedupKey != "" && existing.DedupKey == job.DedupKey {
				return Job{}, ErrDuplicateJob
			}
		}
	}
	if pendingCount >= q.maxPending {
		return Job{}, ErrQueueCapacityExceeded
	}

	now := time.Now().UTC()
	if job.ID == "" {
		job.ID = newJobID()
	}
	job.Type = jobType
	job.Status = StatusPending
	job.Attempts = 0
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = q.defaultMaxRetries
	}
	if job.RunAt.IsZero() {
		job.RunAt = now
	}
	job.CreatedAt = now
	job.UpdatedAt = now

	stored := job.Clone()
	q.jobs[stored.ID] = &stored
	q.order = append(q.order, stored.ID)
	if err := q.persistLocked(); err != nil {
		delete(q.jobs, stored.ID)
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

// ProcessNext claims and executes a single due pending job if one exists.
// It returns (true, nil) if a job was executed (even if the job itself failed and was retried/marked failed),
// or (false, nil) if no due job was ready.
func (q *Queue) ProcessNext(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	now := time.Now().UTC()

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false, ErrQueueClosed
	}
	var claimed *Job
	for _, id := range q.order {
		j := q.jobs[id]
		if j != nil && j.Status == StatusPending && !now.Before(j.RunAt) {
			claimed = j
			break
		}
	}
	if claimed == nil {
		q.mu.Unlock()
		return false, nil
	}
	claimed.Status = StatusRunning
	claimed.Attempts++
	claimed.UpdatedAt = now
	handler := q.handlers[claimed.Type]
	jobSnapshot := claimed.Clone()
	_ = q.persistLocked()
	q.mu.Unlock()

	var execErr error
	if handler == nil {
		execErr = fmt.Errorf("%w: %s", ErrUnknownJobType, jobSnapshot.Type)
	} else {
		jctx, cancel := context.WithTimeout(ctx, q.jobTimeout)
		execErr = invokeJobSafe(jctx, handler, jobSnapshot)
		cancel()
	}

	finishTime := time.Now().UTC()
	q.mu.Lock()
	defer q.mu.Unlock()
	current, exists := q.jobs[jobSnapshot.ID]
	if !exists {
		return true, nil
	}
	current.UpdatedAt = finishTime
	if execErr == nil {
		current.Status = StatusCompleted
		current.LastError = ""
		current.CompletedAt = finishTime
	} else {
		current.LastError = execErr.Error()
		if current.Attempts < current.MaxAttempts && !errors.Is(execErr, ErrUnknownJobType) {
			current.Status = StatusPending
			backoff := q.retryBackoff * time.Duration(current.Attempts)
			current.RunAt = finishTime.Add(backoff)
		} else {
			current.Status = StatusFailed
		}
	}
	_ = q.persistLocked()
	return true, nil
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

// ScheduledTask defines a periodic task managed by Scheduler.
type ScheduledTask struct {
	Name          string
	Interval      time.Duration
	SkipIfRunning bool
	Timeout       time.Duration
	Fn            func(ctx context.Context) error
}

// TaskStats reports execution metrics for a registered ScheduledTask.
type TaskStats struct {
	Name           string    `json:"name"`
	Interval       string    `json:"interval"`
	Runs           int64     `json:"runs"`
	Failures       int64     `json:"failures"`
	SkippedOverlap int64     `json:"skipped_overlap"`
	LastRunAt      time.Time `json:"last_run_at,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
}

type taskState struct {
	def            ScheduledTask
	running        atomic.Bool
	mu             sync.Mutex
	nextRun        time.Time
	lastRun        time.Time
	lastError      string
	runs           int64
	failures       int64
	skippedOverlap int64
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
	if name == "" || task.Interval <= 0 || task.Fn == nil {
		return errors.New("queue: invalid scheduled task definition")
	}
	if task.Timeout <= 0 {
		task.Timeout = 30 * time.Second
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[name] = &taskState{
		def:     task,
		nextRun: time.Now().UTC().Add(task.Interval),
	}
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
			st.nextRun = now.Add(st.def.Interval)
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
		out = append(out, TaskStats{
			Name:           st.def.Name,
			Interval:       st.def.Interval.String(),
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
