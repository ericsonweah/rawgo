package concurrency

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

type executorCtxKey struct{}

// workerExecContext wraps a context.Context on the stack/taskItem to attach the owning *Executor
// without calling context.WithValue (saving 1 heap allocation per task).
type workerExecContext struct {
	context.Context
	exec *Executor
}

func (w workerExecContext) Value(key any) any {
	if key == (executorCtxKey{}) {
		return w.exec
	}
	return w.Context.Value(key)
}

func isCurrentExecutorWorker(ctx context.Context, e *Executor) bool {
	if ctx == nil || e == nil {
		return false
	}
	cur, ok := ctx.Value(executorCtxKey{}).(*Executor)
	return ok && cur == e
}

// TaskFunc is a unit of work executed by an Executor.
type TaskFunc func(ctx context.Context) error

// ValueTaskFunc is a typed unit of work returning (T, error).
type ValueTaskFunc[T any] func(ctx context.Context) (T, error)

// TaskOptions configures an individual task submission.
type TaskOptions struct {
	Name             string
	Weight           int64
	Timeout          time.Duration
	ExecutionContext context.Context
}

// TaskOption mutates TaskOptions for a single submission.
type TaskOption func(*TaskOptions)

// WithTaskName attaches a diagnostic name to the task for telemetry and PanicError reporting.
func WithTaskName(name string) TaskOption {
	return func(o *TaskOptions) {
		o.Name = name
	}
}

// WithTaskWeight sets the reservation weight acquired from the Executor's shared Budget (defaults to 1).
func WithTaskWeight(weight int64) TaskOption {
	return func(o *TaskOptions) {
		o.Weight = weight
	}
}

// WithTaskTimeout sets a per-task execution timeout applied once a worker starts executing the task.
func WithTaskTimeout(d time.Duration) TaskOption {
	return func(o *TaskOptions) {
		o.Timeout = d
	}
}

// WithExecutionContext specifies a separate context governing task execution after admission completes.
func WithExecutionContext(execCtx context.Context) TaskOption {
	return func(o *TaskOptions) {
		o.ExecutionContext = execCtx
	}
}

// Future represents the asynchronous outcome and result of an accepted task.
// Future is safe for concurrent callers and never blocks the executing worker if
// the caller abandons Wait() or drops its reference to the Future.
type Future[T any] struct {
	item    taskItem
	done    chan struct{}
	val     T
	err     error
	outcome TaskOutcome
	timing  TaskTiming
}

func (f *Future[T]) complete(val T, err error, outcome TaskOutcome, timing TaskTiming) {
	f.val = val
	f.err = err
	f.outcome = outcome
	f.timing = timing
	close(f.done)
}

// TaskID returns the unique monotonic identifier assigned to the accepted task.
func (f *Future[T]) TaskID() uint64 {
	return f.item.id
}

// Done returns a channel that is closed when the task reaches a terminal state.
func (f *Future[T]) Done() <-chan struct{} {
	return f.done
}

// Cancel requests cooperative cancellation of this task.
// If the task is still queued, it will be skipped without executing when dequeued.
// If the task is running, its execution context is cancelled with context.Canceled.
func (f *Future[T]) Cancel() {
	f.CancelWithCause(context.Canceled)
}

// CancelWithCause requests cooperative cancellation of this task with an explicit cause error.
func (f *Future[T]) CancelWithCause(cause error) {
	if cause == nil {
		cause = context.Canceled
	}
	f.item.requestCancel(cause)
}

// Wait blocks until the task completes or waitCtx expires.
// If waitCtx expires before the task finishes, Wait returns the zero value and waitCtx's cause
// without cancelling the underlying task (use Future.Cancel() to cancel the task).
func (f *Future[T]) Wait(waitCtx context.Context) (T, error) {
	if waitCtx == nil {
		waitCtx = context.Background()
	}
	select {
	case <-f.done:
		return f.val, f.err
	default:
	}
	select {
	case <-f.done:
		return f.val, f.err
	case <-waitCtx.Done():
		var zero T
		return zero, context.Cause(waitCtx)
	}
}

// Result returns (value, Outcome, TaskTiming, error) once the task has completed,
// or waits until waitCtx expires.
func (f *Future[T]) Result(waitCtx context.Context) (T, TaskOutcome, TaskTiming, error) {
	if waitCtx == nil {
		waitCtx = context.Background()
	}
	select {
	case <-f.done:
		return f.val, f.outcome, f.timing, f.err
	default:
	}
	select {
	case <-f.done:
		return f.val, f.outcome, f.timing, f.err
	case <-waitCtx.Done():
		var zero T
		return zero, OutcomePending, TaskTiming{}, context.Cause(waitCtx)
	}
}

// ExecutorConfig configures a bounded Executor.
type ExecutorConfig struct {
	// Name identifies the executor in telemetry and error reports.
	Name string
	// MaxWorkers is the maximum number of concurrently executing tasks and module-owned worker goroutines.
	// Defaults to runtime.NumCPU() when 0. Negative values return ErrInvalidConfig.
	MaxWorkers int
	// QueueCapacity bounds the number of accepted tasks waiting in the internal ring buffer.
	//   - QueueCapacity == 0 enables direct handoff mode: a task is accepted only when a worker
	//     can immediately take it (no passive queue buffering).
	//   - QueueCapacity > 0 buffers up to QueueCapacity accepted tasks in a preallocated ring buffer.
	//   - QueueCapacity < 0 returns ErrInvalidConfig.
	QueueCapacity int
	// MaxWaiters bounds the number of caller goroutines allowed to block waiting for queue/handoff admission.
	//   - MaxWaiters == 0 allows unlimited caller goroutines to wait on their own stacks.
	//   - MaxWaiters > 0 rejects additional waiting callers with ErrWaiterQueueFull.
	//   - MaxWaiters < 0 disables blocking admission (Submit behaves like TrySubmit).
	MaxWaiters int
	// DefaultTaskTimeout sets an optional per-task execution timeout once a worker starts the task.
	DefaultTaskTimeout time.Duration
	// Budget attaches an optional shared weighted Budget enforced on task admission.
	Budget *Budget
	// PanicPolicy controls whether a recovered task panic only fails that task (PanicRecoverAsError, default)
	// or also transitions the Executor into StateCancelling (PanicRecoverAndStopExecutor).
	PanicPolicy PanicPolicy
	// NestedPolicy controls how synchronous/blocking submissions from inside a worker of the same Executor
	// behave when all workers are saturated (defaults to NestedPolicyInlineOnSaturation).
	NestedPolicy NestedSubmissionPolicy
	// Hooks registers optional panic-isolated telemetry callbacks invoked outside internal locks.
	Hooks Hooks
}

// ExecutorStats is a concurrency-safe point-in-time snapshot of an Executor's state, counters, and latency metrics.
type ExecutorStats struct {
	Name                   string        `json:"name"`
	State                  ExecutorState `json:"state"`
	MaxWorkers             int           `json:"max_workers"`
	QueueCapacity          int           `json:"queue_capacity"`
	MaxWaiters             int           `json:"max_waiters"`
	AliveWorkers           int           `json:"alive_workers"`
	IdleWorkers            int           `json:"idle_workers"`
	ActiveTasks            int           `json:"active_tasks"`
	StuckTasks             int           `json:"stuck_tasks"`
	QueuedTasks            int           `json:"queued_tasks"`
	WaitingCallers         int           `json:"waiting_callers"`
	AcceptedTotal          uint64        `json:"accepted_total"`
	RejectedTotal          uint64        `json:"rejected_total"`
	CompletedTotal         uint64        `json:"completed_total"`
	SucceededTotal         uint64        `json:"succeeded_total"`
	FailedTotal            uint64        `json:"failed_total"`
	PanickedTotal          uint64        `json:"panicked_total"`
	CancelledTotal         uint64        `json:"cancelled_total"`
	CancelledInQueueTotal  uint64        `json:"cancelled_in_queue_total"`
	InlineNestedTotal      uint64        `json:"inline_nested_total"`
	AdmissionWaitNanos     uint64        `json:"admission_wait_nanos"`
	QueueWaitNanos         uint64        `json:"queue_wait_nanos"`
	ExecutionDurationNanos uint64        `json:"execution_duration_nanos"`
	MaxAdmissionWaitNanos  uint64        `json:"max_admission_wait_nanos"`
	MaxQueueWaitNanos      uint64        `json:"max_queue_wait_nanos"`
	MaxExecutionNanos      uint64        `json:"max_execution_nanos"`
}

const (
	taskPhaseQueued  uint32 = 0
	taskPhaseRunning uint32 = 1
	taskPhaseAborted uint32 = 2
	taskPhaseDone    uint32 = 3
)

type taskItem struct {
	id          uint64
	name        string
	weight      int64
	timeout     time.Duration
	exec        *Executor
	taskCtx     context.Context
	taskCancel  func(error)
	cancelDone  chan struct{}
	cancelClsed bool
	fn          TaskFunc
	lease       *Lease
	submittedAt time.Time
	acceptedAt  time.Time
	phase       atomic.Uint32
	cancelled   atomic.Bool
	cancelCause atomic.Value // stores error
	voidFut     *Future[struct{}]
	onFinish    func(err error, outcome TaskOutcome, timing TaskTiming)
	runPrev     *taskItem
	runNext     *taskItem
}

func (ti *taskItem) finish(err error, outcome TaskOutcome, timing TaskTiming) {
	if vf := ti.voidFut; vf != nil {
		vf.err = err
		vf.outcome = outcome
		vf.timing = timing
		close(vf.done)
		return
	}
	if ti.onFinish != nil {
		ti.onFinish(err, outcome, timing)
	}
}

func (ti *taskItem) Deadline() (time.Time, bool) {
	return ti.taskCtx.Deadline()
}

func (ti *taskItem) Done() <-chan struct{} {
	e := ti.exec
	e.mu.Lock()
	if ti.cancelDone == nil {
		ti.cancelDone = make(chan struct{})
		if ti.cancelled.Load() || e.state == StateCancelling {
			ti.cancelClsed = true
			close(ti.cancelDone)
		}
	}
	ch := ti.cancelDone
	e.mu.Unlock()
	return ch
}

func (ti *taskItem) Err() error {
	if ti.cancelled.Load() {
		return ti.getCancelCause()
	}
	if err := ti.exec.execCtx.Err(); err != nil {
		return err
	}
	return ti.taskCtx.Err()
}

func (ti *taskItem) Value(key any) any {
	if key == (executorCtxKey{}) {
		return ti.exec
	}
	return ti.taskCtx.Value(key)
}

func (ti *taskItem) requestCancel(cause error) {
	if cause == nil {
		cause = context.Canceled
	}
	if ti.cancelled.CompareAndSwap(false, true) {
		ti.cancelCause.Store(cause)
	}
	if ti.exec != nil {
		ti.exec.mu.Lock()
		fn := ti.taskCancel
		if ti.cancelDone != nil && !ti.cancelClsed {
			ti.cancelClsed = true
			close(ti.cancelDone)
		}
		ti.exec.mu.Unlock()
		if fn != nil {
			fn(cause)
		}
	} else if ti.taskCancel != nil {
		ti.taskCancel(cause)
	}
}

func (ti *taskItem) getCancelCause() error {
	if v := ti.cancelCause.Load(); v != nil {
		if err, ok := v.(error); ok && err != nil {
			return err
		}
	}
	if ti.taskCtx != nil && ti.taskCtx.Err() != nil {
		return context.Cause(ti.taskCtx)
	}
	return context.Canceled
}

type workerNode struct {
	ch   chan *taskItem
	next *workerNode
}

type submitWaiter struct {
	item         *taskItem
	admissionCtx context.Context
	granted      bool
	err          error
	ready        chan struct{}
	prev         *submitWaiter
	next         *submitWaiter
}

// Executor provides bounded task execution with explicit limits on active workers,
// queued tasks (including QueueCapacity == 0 direct handoff), and waiting callers.
type Executor struct {
	name           string
	maxWorkers     int
	queueCap       int
	maxWaiters     int
	defaultTimeout time.Duration
	budget         *Budget
	panicPolicy    PanicPolicy
	nestedPolicy   NestedSubmissionPolicy
	hooks          Hooks

	mu             sync.Mutex
	state          ExecutorState
	atomicState    atomic.Uint32
	workersSpawned int
	idleCount      int
	idleHead       *workerNode
	activeTasks    int
	runHead        *taskItem
	runTail        *taskItem

	// Preallocated circular buffer for QueueCapacity > 0
	ring   []*taskItem
	qHead  int
	qTail  int
	qCount int

	// Intrusive doubly-linked queue for callers waiting for admission
	subWaitHead  *submitWaiter
	subWaitTail  *submitWaiter
	subWaitCount int

	// Lifecycle coordination
	execCtx      context.Context
	execCancel   context.CancelCauseFunc
	terminatedCh chan struct{}
	termOnce     sync.Once

	nextTaskID            atomic.Uint64
	acceptedTotal         atomic.Uint64
	rejectedTotal         atomic.Uint64
	completedTotal        atomic.Uint64
	succeededTotal        atomic.Uint64
	failedTotal           atomic.Uint64
	panickedTotal         atomic.Uint64
	cancelledTotal        atomic.Uint64
	cancelledInQueueTotal atomic.Uint64
	inlineNestedTotal     atomic.Uint64
	stuckTasks            atomic.Int64

	admissionWaitNanos atomic.Uint64
	queueWaitNanos     atomic.Uint64
	execDurationNanos  atomic.Uint64
	maxAdmissionNanos  atomic.Uint64
	maxQueueNanos      atomic.Uint64
	maxExecNanos       atomic.Uint64
}

// NewExecutor validates cfg and constructs a bounded Executor without starting any goroutines.
// Worker goroutines are spawned on demand as tasks are accepted (up to MaxWorkers) or when
// PrestartWorkers() is explicitly called.
func NewExecutor(cfg ExecutorConfig) (*Executor, error) {
	if cfg.MaxWorkers < 0 || cfg.QueueCapacity < 0 || cfg.DefaultTaskTimeout < 0 {
		return nil, ErrInvalidConfig
	}
	maxWorkers := cfg.MaxWorkers
	if maxWorkers == 0 {
		maxWorkers = runtime.NumCPU()
		if maxWorkers < 1 {
			maxWorkers = 1
		}
	}
	execCtx, execCancel := context.WithCancelCause(context.Background())
	var ring []*taskItem
	if cfg.QueueCapacity > 0 {
		ring = make([]*taskItem, cfg.QueueCapacity)
	}
	ex := &Executor{
		name:           cfg.Name,
		maxWorkers:     maxWorkers,
		queueCap:       cfg.QueueCapacity,
		maxWaiters:     cfg.MaxWaiters,
		defaultTimeout: cfg.DefaultTaskTimeout,
		budget:         cfg.Budget,
		panicPolicy:    cfg.PanicPolicy,
		nestedPolicy:   cfg.NestedPolicy,
		hooks:          cfg.Hooks,
		state:          StateRunning,
		ring:           ring,
		execCtx:        execCtx,
		execCancel:     execCancel,
		terminatedCh:   make(chan struct{}),
	}
	ex.atomicState.Store(uint32(StateRunning))
	return ex, nil
}

// Name returns the executor's configured name.
func (e *Executor) Name() string {
	return e.name
}

// MaxWorkers returns the maximum number of concurrent workers.
func (e *Executor) MaxWorkers() int {
	return e.maxWorkers
}

// QueueCapacity returns the configured queue capacity (0 indicates direct handoff mode).
func (e *Executor) QueueCapacity() int {
	return e.queueCap
}

// Budget returns the optional shared Budget attached to this Executor.
func (e *Executor) Budget() *Budget {
	return e.budget
}

// State returns the current ExecutorState.
func (e *Executor) State() ExecutorState {
	return ExecutorState(e.atomicState.Load())
}

// PrestartWorkers explicitly starts up to n idle worker goroutines (capped at MaxWorkers).
func (e *Executor) PrestartWorkers(n int) error {
	if n <= 0 {
		return nil
	}
	e.mu.Lock()
	if e.state != StateRunning {
		e.mu.Unlock()
		return ErrExecutorClosed
	}
	if n > e.maxWorkers {
		n = e.maxWorkers
	}
	toSpawn := n - e.workersSpawned
	if toSpawn <= 0 {
		e.mu.Unlock()
		return nil
	}
	e.workersSpawned += toSpawn
	e.mu.Unlock()

	for i := 0; i < toSpawn; i++ {
		go e.workerLoop(nil)
	}
	return nil
}

// Stats returns a point-in-time snapshot of the Executor's utilization, counters, and latency totals.
func (e *Executor) Stats() ExecutorStats {
	e.mu.Lock()
	state := e.state
	alive := e.workersSpawned
	idle := e.idleCount
	active := e.activeTasks
	queued := e.qCount
	waiting := e.subWaitCount
	e.mu.Unlock()

	return ExecutorStats{
		Name:                   e.name,
		State:                  state,
		MaxWorkers:             e.maxWorkers,
		QueueCapacity:          e.queueCap,
		MaxWaiters:             e.maxWaiters,
		AliveWorkers:           alive,
		IdleWorkers:            idle,
		ActiveTasks:            active,
		StuckTasks:             int(e.stuckTasks.Load()),
		QueuedTasks:            queued,
		WaitingCallers:         waiting,
		AcceptedTotal:          e.acceptedTotal.Load(),
		RejectedTotal:          e.rejectedTotal.Load(),
		CompletedTotal:         e.completedTotal.Load(),
		SucceededTotal:         e.succeededTotal.Load(),
		FailedTotal:            e.failedTotal.Load(),
		PanickedTotal:          e.panickedTotal.Load(),
		CancelledTotal:         e.cancelledTotal.Load(),
		CancelledInQueueTotal:  e.cancelledInQueueTotal.Load(),
		InlineNestedTotal:      e.inlineNestedTotal.Load(),
		AdmissionWaitNanos:     e.admissionWaitNanos.Load(),
		QueueWaitNanos:         e.queueWaitNanos.Load(),
		ExecutionDurationNanos: e.execDurationNanos.Load(),
		MaxAdmissionWaitNanos:  e.maxAdmissionNanos.Load(),
		MaxQueueWaitNanos:      e.maxQueueNanos.Load(),
		MaxExecutionNanos:      e.maxExecNanos.Load(),
	}
}

// TrySubmit attempts to accept fn for execution immediately without waiting for admission.
// If the executor is closed, the shared budget has insufficient capacity, or no worker/queue slot
// is immediately available, TrySubmit rejects the submission and fn is guaranteed never to execute.
func (e *Executor) TrySubmit(taskCtx context.Context, fn TaskFunc, opts ...TaskOption) (*Future[struct{}], error) {
	if e == nil || fn == nil {
		return nil, ErrInvalidConfig
	}
	if taskCtx == nil {
		taskCtx = context.Background()
	}
	tOpts := resolveTaskOptions(taskCtx, opts)
	submittedAt := time.Now()

	if err := e.validateSubmission(taskCtx, tOpts); err != nil {
		e.recordReject(tOpts, submittedAt, err)
		return nil, err
	}

	var lease *Lease
	if e.budget != nil {
		var err error
		lease, err = e.budget.TryAcquire(tOpts.Weight)
		if err != nil {
			e.recordReject(tOpts, submittedAt, err)
			return nil, err
		}
	}

	item, fut := buildVoidTaskItem(e, tOpts, submittedAt, lease, fn)
	if err := e.tryAdmitBuiltItem(tOpts, submittedAt, lease, item); err != nil {
		return nil, err
	}
	return fut, nil
}

// Submit waits until fn is admitted (governed by ctx) and schedules it for execution (also governed by ctx
// unless WithExecutionContext is provided).
func (e *Executor) Submit(ctx context.Context, fn TaskFunc, opts ...TaskOption) (*Future[struct{}], error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(opts) == 0 {
		return e.SubmitWithAdmission(ctx, ctx, fn)
	}
	tOpts := resolveTaskOptions(ctx, opts)
	return e.SubmitWithAdmission(ctx, tOpts.ExecutionContext, fn, opts...)
}

// SubmitWithAdmission separates admissionCtx (governing how long the caller waits for budget and queue/worker admission)
// from taskCtx (governing the task's execution lifetime after admission).
func (e *Executor) SubmitWithAdmission(admissionCtx, taskCtx context.Context, fn TaskFunc, opts ...TaskOption) (*Future[struct{}], error) {
	if e == nil || fn == nil {
		return nil, ErrInvalidConfig
	}
	if admissionCtx == nil {
		admissionCtx = context.Background()
	}
	if taskCtx == nil {
		taskCtx = admissionCtx
	}
	var tOpts TaskOptions
	if len(opts) == 0 {
		tOpts = TaskOptions{Weight: 1, ExecutionContext: taskCtx}
	} else {
		tOpts = resolveTaskOptions(taskCtx, opts)
		tOpts.ExecutionContext = taskCtx
	}
	submittedAt := time.Now()

	if err := admissionCtx.Err(); err != nil {
		cErr := context.Cause(admissionCtx)
		e.recordReject(tOpts, submittedAt, cErr)
		return nil, cErr
	}
	if err := e.validateSubmission(admissionCtx, tOpts); err != nil {
		e.recordReject(tOpts, submittedAt, err)
		return nil, err
	}

	isNested := isCurrentExecutorWorker(admissionCtx, e) || (taskCtx != admissionCtx && isCurrentExecutorWorker(taskCtx, e))
	if isNested && e.nestedPolicy == NestedPolicyRejectAlways {
		e.recordReject(tOpts, submittedAt, ErrNestedSubmissionDeadlock)
		return nil, ErrNestedSubmissionDeadlock
	}

	var lease *Lease
	if e.budget != nil {
		var err error
		if isNested {
			lease, err = e.budget.TryAcquire(tOpts.Weight)
			if err != nil && errors.Is(err, ErrOverloaded) {
				if e.nestedPolicy == NestedPolicyRejectOnSaturation {
					e.recordReject(tOpts, submittedAt, ErrNestedSubmissionDeadlock)
					return nil, ErrNestedSubmissionDeadlock
				}
				item, fut := buildVoidTaskItem(e, tOpts, submittedAt, nil, fn)
				e.runInlineNestedTyped(tOpts, submittedAt, nil, item)
				return fut, nil
			}
		} else {
			lease, err = e.budget.Acquire(admissionCtx, tOpts.Weight)
		}
		if err != nil {
			e.recordReject(tOpts, submittedAt, err)
			return nil, err
		}
	}

	item, fut := buildVoidTaskItem(e, tOpts, submittedAt, lease, fn)
	if err := e.admitBuiltItem(admissionCtx, tOpts, submittedAt, isNested, lease, item); err != nil {
		return nil, err
	}
	return fut, nil
}

// Exec submits fn and waits for its completion (or wait/execution context cancellation).
func (e *Executor) Exec(ctx context.Context, fn TaskFunc, opts ...TaskOption) error {
	fut, err := e.Submit(ctx, fn, opts...)
	if err != nil {
		return err
	}
	_, err = fut.Wait(ctx)
	return err
}

// TrySubmitValue attempts to admit a typed ValueTaskFunc[T] without blocking.
func TrySubmitValue[T any](e *Executor, taskCtx context.Context, fn ValueTaskFunc[T], opts ...TaskOption) (*Future[T], error) {
	if e == nil || fn == nil {
		return nil, ErrInvalidConfig
	}
	if taskCtx == nil {
		taskCtx = context.Background()
	}
	tOpts := resolveTaskOptions(taskCtx, opts)
	submittedAt := time.Now()

	if err := e.validateSubmission(taskCtx, tOpts); err != nil {
		e.recordReject(tOpts, submittedAt, err)
		return nil, err
	}

	var lease *Lease
	if e.budget != nil {
		var err error
		lease, err = e.budget.TryAcquire(tOpts.Weight)
		if err != nil {
			e.recordReject(tOpts, submittedAt, err)
			return nil, err
		}
	}

	item, fut := buildTypedTaskItem(e, tOpts, submittedAt, lease, fn)
	if err := e.tryAdmitBuiltItem(tOpts, submittedAt, lease, item); err != nil {
		return nil, err
	}
	return fut, nil
}

func (e *Executor) tryAdmitBuiltItem(tOpts TaskOptions, submittedAt time.Time, lease *Lease, item *taskItem) error {
	e.mu.Lock()
	if e.state != StateRunning {
		e.mu.Unlock()
		if lease != nil {
			lease.Release()
		}
		e.recordReject(tOpts, submittedAt, ErrExecutorClosed)
		return ErrExecutorClosed
	}

	// Fast path 1: hand directly to an already-idle worker.
	if wn := e.popIdleWorkerLocked(); wn != nil {
		item.acceptedAt = submittedAt
		e.mu.Unlock()
		e.recordAccept(item)
		wn.ch <- item
		return nil
	}

	// Fast path 2: spawn a new worker up to maxWorkers.
	if e.workersSpawned < e.maxWorkers {
		e.workersSpawned++
		item.acceptedAt = submittedAt
		e.mu.Unlock()
		e.recordAccept(item)
		go e.workerLoop(item)
		return nil
	}

	// Fast path 3: enqueue in bounded ring buffer if space is available and no waiters are ahead.
	if e.queueCap > 0 && e.qCount < e.queueCap && e.subWaitHead == nil {
		item.acceptedAt = submittedAt
		e.enqueueRingLocked(item)
		e.mu.Unlock()
		e.recordAccept(item)
		return nil
	}

	active := int64(e.activeTasks)
	queued := int64(e.qCount)
	e.mu.Unlock()
	if lease != nil {
		lease.Release()
	}

	cause := ErrQueueFull
	capVal := int64(e.queueCap)
	if e.queueCap == 0 {
		cause = ErrNoIdleWorker
		capVal = int64(e.maxWorkers)
	}
	overErr := &OverloadError{
		Component: "executor:" + e.name,
		Cause:     cause,
		Active:    active,
		Queued:    queued,
		Capacity:  capVal,
	}
	e.recordReject(tOpts, submittedAt, overErr)
	return overErr
}

// SubmitValue admits a typed ValueTaskFunc[T], waiting on ctx for admission if necessary.
func SubmitValue[T any](e *Executor, ctx context.Context, fn ValueTaskFunc[T], opts ...TaskOption) (*Future[T], error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(opts) == 0 {
		return SubmitValueWithAdmission(e, ctx, ctx, fn)
	}
	tOpts := resolveTaskOptions(ctx, opts)
	return SubmitValueWithAdmission(e, ctx, tOpts.ExecutionContext, fn, opts...)
}

// SubmitValueWithAdmission admits a typed ValueTaskFunc[T] using admissionCtx to bound waiting for admission
// and taskCtx to govern execution once admitted.
func SubmitValueWithAdmission[T any](e *Executor, admissionCtx, taskCtx context.Context, fn ValueTaskFunc[T], opts ...TaskOption) (*Future[T], error) {
	if e == nil || fn == nil {
		return nil, ErrInvalidConfig
	}
	if admissionCtx == nil {
		admissionCtx = context.Background()
	}
	if taskCtx == nil {
		taskCtx = admissionCtx
	}
	var tOpts TaskOptions
	if len(opts) == 0 {
		tOpts = TaskOptions{Weight: 1, ExecutionContext: taskCtx}
	} else {
		tOpts = resolveTaskOptions(taskCtx, opts)
		tOpts.ExecutionContext = taskCtx
	}
	submittedAt := time.Now()

	if err := admissionCtx.Err(); err != nil {
		cErr := context.Cause(admissionCtx)
		e.recordReject(tOpts, submittedAt, cErr)
		return nil, cErr
	}
	if err := e.validateSubmission(admissionCtx, tOpts); err != nil {
		e.recordReject(tOpts, submittedAt, err)
		return nil, err
	}

	isNested := isCurrentExecutorWorker(admissionCtx, e) || (taskCtx != admissionCtx && isCurrentExecutorWorker(taskCtx, e))
	if isNested && e.nestedPolicy == NestedPolicyRejectAlways {
		e.recordReject(tOpts, submittedAt, ErrNestedSubmissionDeadlock)
		return nil, ErrNestedSubmissionDeadlock
	}

	// Acquire shared budget reservation first (unless nested inline fallback is triggered on saturation).
	var lease *Lease
	if e.budget != nil {
		var err error
		if isNested {
			lease, err = e.budget.TryAcquire(tOpts.Weight)
			if err != nil && errors.Is(err, ErrOverloaded) {
				if e.nestedPolicy == NestedPolicyRejectOnSaturation {
					e.recordReject(tOpts, submittedAt, ErrNestedSubmissionDeadlock)
					return nil, ErrNestedSubmissionDeadlock
				}
				// NestedPolicyInlineOnSaturation: run inline using the parent worker's execution context
				// without deadlocking on the saturated shared budget.
				item, fut := buildTypedTaskItem(e, tOpts, submittedAt, nil, fn)
				e.runInlineNestedTyped(tOpts, submittedAt, nil, item)
				return fut, nil
			}
		} else {
			lease, err = e.budget.Acquire(admissionCtx, tOpts.Weight)
		}
		if err != nil {
			e.recordReject(tOpts, submittedAt, err)
			return nil, err
		}
	}

	item, fut := buildTypedTaskItem(e, tOpts, submittedAt, lease, fn)
	if err := e.admitBuiltItem(admissionCtx, tOpts, submittedAt, isNested, lease, item); err != nil {
		return nil, err
	}
	return fut, nil
}

func (e *Executor) admitBuiltItem(admissionCtx context.Context, tOpts TaskOptions, submittedAt time.Time, isNested bool, lease *Lease, item *taskItem) error {
	nowAccept := submittedAt
	if e.budget != nil {
		nowAccept = time.Now()
	}
	e.mu.Lock()
	if e.state != StateRunning {
		e.mu.Unlock()
		if lease != nil {
			lease.Release()
		}
		e.recordReject(tOpts, submittedAt, ErrExecutorClosed)
		return ErrExecutorClosed
	}

	// Fast path 1: hand directly to an idle worker.
	if wn := e.popIdleWorkerLocked(); wn != nil {
		item.acceptedAt = nowAccept
		e.mu.Unlock()
		e.recordAccept(item)
		wn.ch <- item
		return nil
	}

	// Fast path 2: spawn a new worker up to maxWorkers.
	if e.workersSpawned < e.maxWorkers {
		e.workersSpawned++
		item.acceptedAt = nowAccept
		e.mu.Unlock()
		e.recordAccept(item)
		go e.workerLoop(item)
		return nil
	}

	// Fast path 3: enqueue in ring buffer if space is available and no waiters are ahead.
	if e.queueCap > 0 && e.qCount < e.queueCap && e.subWaitHead == nil {
		item.acceptedAt = nowAccept
		e.enqueueRingLocked(item)
		e.mu.Unlock()
		e.recordAccept(item)
		return nil
	}

	// Executor is saturated (all workers busy and queue full or QueueCapacity == 0).
	// Check if this is a nested submission from one of our own workers!
	if isNested {
		e.mu.Unlock()
		if e.nestedPolicy == NestedPolicyRejectOnSaturation {
			if lease != nil {
				lease.Release()
			}
			e.recordReject(tOpts, submittedAt, ErrNestedSubmissionDeadlock)
			return ErrNestedSubmissionDeadlock
		}
		// NestedPolicyInlineOnSaturation: execute inline on the calling worker goroutine
		// so N parent tasks waiting on N child tasks can never deadlock the pool.
		e.runInlineNestedTyped(tOpts, submittedAt, lease, item)
		return nil
	}

	// Check MaxWaiters policy.
	if e.maxWaiters < 0 {
		active := int64(e.activeTasks)
		queued := int64(e.qCount)
		e.mu.Unlock()
		if lease != nil {
			lease.Release()
		}
		cause := ErrQueueFull
		capVal := int64(e.queueCap)
		if e.queueCap == 0 {
			cause = ErrNoIdleWorker
			capVal = int64(e.maxWorkers)
		}
		overErr := &OverloadError{
			Component: "executor:" + e.name,
			Cause:     cause,
			Active:    active,
			Queued:    queued,
			Capacity:  capVal,
		}
		e.recordReject(tOpts, submittedAt, overErr)
		return overErr
	}
	if e.maxWaiters > 0 && e.subWaitCount >= e.maxWaiters {
		active := int64(e.activeTasks)
		queued := int64(e.qCount)
		e.mu.Unlock()
		if lease != nil {
			lease.Release()
		}
		overErr := &OverloadError{
			Component: "executor:" + e.name,
			Cause:     ErrWaiterQueueFull,
			Active:    active,
			Queued:    queued,
			Capacity:  int64(e.maxWaiters),
		}
		e.recordReject(tOpts, submittedAt, overErr)
		return overErr
	}

	// Slow path: wait on caller's own goroutine stack via intrusive submitWaiter.
	sw := &submitWaiter{
		item:         item,
		admissionCtx: admissionCtx,
		ready:        make(chan struct{}),
	}
	e.enqueueSubmitWaiterLocked(sw)
	e.mu.Unlock()

	select {
	case <-sw.ready:
		if sw.err != nil {
			if lease != nil {
				lease.Release()
			}
			e.recordReject(tOpts, submittedAt, sw.err)
			return sw.err
		}
		e.recordAccept(item)
		return nil

	case <-admissionCtx.Done():
		cErr := context.Cause(admissionCtx)
		e.mu.Lock()
		if !sw.granted {
			if sw.err == nil {
				e.removeSubmitWaiterLocked(sw)
			}
			e.mu.Unlock()
			if lease != nil {
				lease.Release()
			}
			e.recordReject(tOpts, submittedAt, cErr)
			return cErr
		}
		e.mu.Unlock()

		// sw.granted was set concurrently just as admissionCtx.Done() fired.
		// Attempt to atomically transition item from taskPhaseQueued -> taskPhaseAborted
		// so that if no worker has started it yet, it is cleanly aborted and never executes.
		if item.phase.CompareAndSwap(taskPhaseQueued, taskPhaseAborted) {
			if lease != nil {
				lease.Release()
			}
			e.recordReject(tOpts, submittedAt, cErr)
			return cErr
		}
		// A worker already started executing the task before admissionCtx expired;
		// admission succeeded in time, so return nil.
		e.recordAccept(item)
		return nil
	}
}

func resolveTaskOptions(defaultExecCtx context.Context, opts []TaskOption) TaskOptions {
	tOpts := TaskOptions{
		Weight:           1,
		ExecutionContext: defaultExecCtx,
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&tOpts)
		}
	}
	if tOpts.ExecutionContext == nil {
		tOpts.ExecutionContext = context.Background()
	}
	return tOpts
}

func (e *Executor) validateSubmission(ctx context.Context, tOpts TaskOptions) error {
	if tOpts.Weight <= 0 {
		return ErrInvalidWeight
	}
	if tOpts.Timeout < 0 {
		return ErrInvalidConfig
	}
	if e.State() != StateRunning {
		return ErrExecutorClosed
	}
	if e.budget != nil && tOpts.Weight > e.budget.Capacity() {
		return &ImpossibleReservationError{
			BudgetName: e.budget.Name(),
			Requested:  tOpts.Weight,
			Capacity:   e.budget.Capacity(),
		}
	}
	return nil
}

func buildTypedTaskItem[T any](e *Executor, tOpts TaskOptions, submittedAt time.Time, lease *Lease, fn ValueTaskFunc[T]) (*taskItem, *Future[T]) {
	id := e.nextTaskID.Add(1)
	fut := &Future[T]{
		done: make(chan struct{}),
	}
	fut.item = taskItem{
		id:          id,
		name:        tOpts.Name,
		weight:      tOpts.Weight,
		timeout:     tOpts.Timeout,
		exec:        e,
		taskCtx:     tOpts.ExecutionContext,
		lease:       lease,
		submittedAt: submittedAt,
		fn: func(runCtx context.Context) error {
			v, err := fn(runCtx)
			if err == nil {
				fut.val = v
			}
			return err
		},
		onFinish: func(err error, outcome TaskOutcome, timing TaskTiming) {
			if outcome != OutcomeSucceeded {
				var zero T
				fut.val = zero
			}
			fut.err = err
			fut.outcome = outcome
			fut.timing = timing
			close(fut.done)
		},
	}
	return &fut.item, fut
}

func buildVoidTaskItem(e *Executor, tOpts TaskOptions, submittedAt time.Time, lease *Lease, fn TaskFunc) (*taskItem, *Future[struct{}]) {
	id := e.nextTaskID.Add(1)
	fut := &Future[struct{}]{
		done: make(chan struct{}),
	}
	fut.item = taskItem{
		id:          id,
		name:        tOpts.Name,
		weight:      tOpts.Weight,
		timeout:     tOpts.Timeout,
		exec:        e,
		taskCtx:     tOpts.ExecutionContext,
		lease:       lease,
		submittedAt: submittedAt,
		fn:          fn,
		voidFut:     fut,
	}
	return &fut.item, fut
}

func (e *Executor) runInlineNestedTyped(tOpts TaskOptions, submittedAt time.Time, lease *Lease, item *taskItem) {
	item.acceptedAt = time.Now()
	e.inlineNestedTotal.Add(1)
	e.recordAccept(item)
	e.executeTaskItem(item)
}

func (e *Executor) recordAccept(item *taskItem) {
	e.acceptedTotal.Add(1)
	admWait := item.acceptedAt.Sub(item.submittedAt)
	if admWait > 0 {
		ns := uint64(admWait.Nanoseconds())
		e.admissionWaitNanos.Add(ns)
		updateMaxUint64(&e.maxAdmissionNanos, ns)
	}
	if e.hooks.OnAccept != nil {
		e.hooks.emitAccept(TaskEvent{
			ExecutorName: e.name,
			TaskID:       item.id,
			TaskName:     item.name,
			Weight:       item.weight,
			Outcome:      OutcomePending,
			Timing: TaskTiming{
				SubmittedAt:   item.submittedAt,
				AcceptedAt:    item.acceptedAt,
				AdmissionWait: admWait,
			},
		})
	}
}

func (e *Executor) recordReject(tOpts TaskOptions, submittedAt time.Time, err error) {
	e.rejectedTotal.Add(1)
	if e.hooks.OnReject != nil {
		e.hooks.emitReject(TaskEvent{
			ExecutorName: e.name,
			TaskName:     tOpts.Name,
			Weight:       tOpts.Weight,
			Outcome:      OutcomePending,
			Err:          err,
			Timing: TaskTiming{
				SubmittedAt: submittedAt,
			},
		}, err)
	}
}

func (e *Executor) workerLoop(initial *taskItem) {
	wn := &workerNode{
		ch: make(chan *taskItem, 1),
	}
	cur := initial
	for {
		if cur != nil {
			next, hasDecision := e.executeTaskItemFromWorker(cur, wn)
			cur = nil
			if hasDecision {
				if next != nil {
					cur = next
					continue
				}
				// Worker was atomically parked onto e.idleHead inside the completion lock.
				item, ok := <-wn.ch
				if !ok || item == nil {
					wn.ch = make(chan *taskItem, 1)
					continue
				}
				cur = item
				continue
			}
		}

		next, keepAlive := e.acquireNextWorkOrPark(wn)
		if !keepAlive {
			return
		}
		if next != nil {
			cur = next
			continue
		}

		// Parked in idleHead; wait for direct wakeup or shutdown signal.
		item, ok := <-wn.ch
		if !ok || item == nil {
			// Re-create channel in case it was closed by wakeAllIdleWorkersLocked,
			// then loop back into acquireNextWorkOrPark so draining/termination accounting
			// happens in one canonical place under e.mu.
			wn.ch = make(chan *taskItem, 1)
			continue
		}
		cur = item
	}
}

func (e *Executor) popNextWorkWhileRunningLocked() *taskItem {
	for e.qCount > 0 {
		item := e.dequeueRingLocked()
		if sw := e.popValidSubmitWaiterLocked(); sw != nil {
			sw.item.acceptedAt = time.Now()
			e.enqueueRingLocked(sw.item)
			sw.granted = true
			close(sw.ready)
		}
		if item.phase.Load() == taskPhaseAborted {
			continue
		}
		return item
	}
	for {
		sw := e.popValidSubmitWaiterLocked()
		if sw == nil {
			return nil
		}
		sw.item.acceptedAt = time.Now()
		sw.granted = true
		close(sw.ready)
		if sw.item.phase.Load() == taskPhaseAborted {
			continue
		}
		return sw.item
	}
}

func (e *Executor) acquireNextWorkOrPark(wn *workerNode) (*taskItem, bool) {
	e.mu.Lock()
	for {
		if e.state == StateCancelling {
			e.drainAndCancelLocked(ErrExecutorClosed)
			e.workersSpawned--
			if e.workersSpawned == 0 && e.activeTasks == 0 {
				e.transitionToTerminatedLocked()
			}
			e.mu.Unlock()
			return nil, false
		}

		// 1. Dequeue from ring buffer if non-empty.
		if e.qCount > 0 {
			item := e.dequeueRingLocked()
			// Refill the freed ring slot from waiting submitters if running.
			if e.state == StateRunning {
				if sw := e.popValidSubmitWaiterLocked(); sw != nil {
					sw.item.acceptedAt = time.Now()
					e.enqueueRingLocked(sw.item)
					sw.granted = true
					close(sw.ready)
				}
			}
			if item.phase.Load() == taskPhaseAborted {
				continue
			}
			e.mu.Unlock()
			return item, true
		}

		// 2. Direct handoff from waiting submitters if running.
		if e.state == StateRunning {
			if sw := e.popValidSubmitWaiterLocked(); sw != nil {
				sw.item.acceptedAt = time.Now()
				sw.granted = true
				close(sw.ready)
				if sw.item.phase.Load() == taskPhaseAborted {
					continue
				}
				e.mu.Unlock()
				return sw.item, true
			}
		}

		// 3. If draining and no queued work remains, exit this worker.
		if e.state != StateRunning {
			e.workersSpawned--
			if e.workersSpawned == 0 && e.activeTasks == 0 {
				e.transitionToTerminatedLocked()
			}
			e.mu.Unlock()
			return nil, false
		}

		// 4. Park worker in idle stack.
		wn.next = e.idleHead
		e.idleHead = wn
		e.idleCount++
		e.mu.Unlock()
		return nil, true
	}
}

func callTaskSafely(fn TaskFunc, runCtx context.Context, name string) (taskErr error, panicErr *PanicError) {
	defer func() {
		if r := recover(); r != nil {
			panicErr = newPanicError(name, r)
			taskErr = panicErr
		}
	}()
	return fn(runCtx), nil
}

func (e *Executor) executeTaskItem(item *taskItem) {
	_, _ = e.executeTaskItemFromWorker(item, nil)
}

func (e *Executor) executeTaskItemFromWorker(item *taskItem, wn *workerNode) (*taskItem, bool) {
	// If the task was aborted during an admission race before starting, skip completely.
	if item.phase.Load() == taskPhaseAborted {
		return nil, false
	}

	now := time.Now()
	admWait := item.acceptedAt.Sub(item.submittedAt)
	if admWait < 0 {
		admWait = 0
	}
	queueWait := now.Sub(item.acceptedAt)
	if queueWait < 0 {
		queueWait = 0
	}

	// Lock-free check whether the task or executor was cancelled while sitting in the queue.
	execCancelling := ExecutorState(e.atomicState.Load()) == StateCancelling
	if execCancelling || item.cancelled.Load() || item.taskCtx.Err() != nil {
		if !item.phase.CompareAndSwap(taskPhaseQueued, taskPhaseDone) {
			return nil, false
		}
		if item.lease != nil {
			item.lease.Release()
		}
		var cause error
		if execCancelling {
			cause = context.Cause(e.execCtx)
			if cause == nil {
				cause = ErrExecutorClosed
			}
		} else {
			cause = item.getCancelCause()
		}
		timing := TaskTiming{
			SubmittedAt:   item.submittedAt,
			AcceptedAt:    item.acceptedAt,
			CompletedAt:   now,
			AdmissionWait: admWait,
			QueueWait:     queueWait,
		}
		e.cancelledTotal.Add(1)
		e.cancelledInQueueTotal.Add(1)
		e.completedTotal.Add(1)
		item.finish(cause, OutcomeCancelled, timing)
		if e.hooks.OnComplete != nil {
			e.hooks.emitComplete(TaskEvent{
				ExecutorName: e.name,
				TaskID:       item.id,
				TaskName:     item.name,
				Weight:       item.weight,
				Outcome:      OutcomeCancelled,
				Err:          cause,
				Timing:       timing,
			})
		}
		return nil, false
	}

	// Claim task for execution.
	if !item.phase.CompareAndSwap(taskPhaseQueued, taskPhaseRunning) {
		return nil, false
	}

	if queueWait > 0 {
		qNs := uint64(queueWait.Nanoseconds())
		e.queueWaitNanos.Add(qNs)
		updateMaxUint64(&e.maxQueueNanos, qNs)
	}

	// Build cooperative execution context.
	timeout := item.timeout
	if timeout <= 0 {
		timeout = e.defaultTimeout
	}
	var (
		runCtx        context.Context
		runCancel     context.CancelCauseFunc
		timeoutCancel context.CancelFunc
	)
	if timeout > 0 || item.taskCtx.Done() != nil {
		runCtx, runCancel = context.WithCancelCause(item.taskCtx)
		if timeout > 0 {
			runCtx, timeoutCancel = context.WithTimeout(runCtx, timeout)
		}
		runCtx = workerExecContext{Context: runCtx, exec: e}
	} else {
		// Fast path: item.taskCtx has no Done channel (e.g., context.Background()) and no timeout;
		// item itself implements context.Context with lazy Done() allocation on demand.
		runCtx = item
	}

	// Register active task in intrusive running list under e.mu so Future.Cancel() or StopAndCancel()
	// can signal the active execution context without data races or map allocations.
	e.mu.Lock()
	item.taskCancel = runCancel
	if e.state == StateCancelling {
		if runCancel != nil {
			runCancel(context.Cause(e.execCtx))
		}
		if item.cancelDone != nil && !item.cancelClsed {
			item.cancelClsed = true
			close(item.cancelDone)
		}
	} else if item.cancelled.Load() {
		if runCancel != nil {
			runCancel(item.getCancelCause())
		}
		if item.cancelDone != nil && !item.cancelClsed {
			item.cancelClsed = true
			close(item.cancelDone)
		}
	}
	e.activeTasks++
	e.enqueueRunningLocked(item)
	e.mu.Unlock()

	if e.hooks.OnStart != nil {
		e.hooks.emitStart(TaskEvent{
			ExecutorName: e.name,
			TaskID:       item.id,
			TaskName:     item.name,
			Weight:       item.weight,
			Outcome:      OutcomePending,
			Timing: TaskTiming{
				SubmittedAt:   item.submittedAt,
				AcceptedAt:    item.acceptedAt,
				StartedAt:     now,
				AdmissionWait: admWait,
				QueueWait:     queueWait,
			},
		})
	}

	taskErr, panicErr := callTaskSafely(item.fn, runCtx, item.name)
	var outcome TaskOutcome

	if timeoutCancel != nil {
		timeoutCancel()
	}
	if runCancel != nil {
		runCancel(nil)
	}

	completedAt := time.Now()
	execDur := completedAt.Sub(now)
	if execDur > 0 {
		eNs := uint64(execDur.Nanoseconds())
		e.execDurationNanos.Add(eNs)
		updateMaxUint64(&e.maxExecNanos, eNs)
	}

	if panicErr != nil {
		outcome = OutcomePanicked
		e.panickedTotal.Add(1)
		if e.panicPolicy == PanicRecoverAndStopExecutor {
			e.CancelWithCause(panicErr)
		}
	} else if taskErr != nil {
		if errors.Is(taskErr, context.Canceled) || errors.Is(taskErr, context.DeadlineExceeded) || item.cancelled.Load() || runCtx.Err() != nil {
			outcome = OutcomeCancelled
			e.cancelledTotal.Add(1)
		} else {
			outcome = OutcomeFailed
			e.failedTotal.Add(1)
		}
	} else {
		outcome = OutcomeSucceeded
		e.succeededTotal.Add(1)
	}

	// Release budget lease ONLY after the user callback has actually returned!
	if item.lease != nil {
		item.lease.Release()
	}

	item.phase.Store(taskPhaseDone)
	e.completedTotal.Add(1)

	var (
		nextItem    *taskItem
		hasDecision bool
	)
	e.mu.Lock()
	e.removeRunningLocked(item)
	e.activeTasks--
	if wn != nil && e.state == StateRunning {
		nextItem = e.popNextWorkWhileRunningLocked()
		if nextItem == nil {
			wn.next = e.idleHead
			e.idleHead = wn
			e.idleCount++
		}
		hasDecision = true
	} else if e.workersSpawned == 0 && e.activeTasks == 0 && e.state != StateRunning {
		e.transitionToTerminatedLocked()
	}
	e.mu.Unlock()

	timing := TaskTiming{
		SubmittedAt:       item.submittedAt,
		AcceptedAt:        item.acceptedAt,
		StartedAt:         now,
		CompletedAt:       completedAt,
		AdmissionWait:     admWait,
		QueueWait:         queueWait,
		ExecutionDuration: execDur,
	}

	item.finish(taskErr, outcome, timing)

	if (panicErr != nil && e.hooks.OnPanic != nil) || e.hooks.OnComplete != nil {
		ev := TaskEvent{
			ExecutorName: e.name,
			TaskID:       item.id,
			TaskName:     item.name,
			Weight:       item.weight,
			Outcome:      outcome,
			Err:          taskErr,
			Timing:       timing,
		}
		if panicErr != nil && e.hooks.OnPanic != nil {
			e.hooks.emitPanic(ev, panicErr)
		}
		if e.hooks.OnComplete != nil {
			e.hooks.emitComplete(ev)
		}
	}
	return nextItem, hasDecision
}

// StopAccepting transitions the Executor from StateRunning to StateDraining:
// new submissions are rejected with ErrExecutorClosed, waiting admission callers are woken
// with ErrExecutorClosed, and already-accepted queued and active tasks continue to completion.
func (e *Executor) StopAccepting() {
	var prev, next ExecutorState
	changed := false

	e.mu.Lock()
	if e.state == StateRunning {
		prev = e.state
		e.state = StateDraining
		e.atomicState.Store(uint32(StateDraining))
		next = e.state
		changed = true
		e.rejectWaitingSubmittersLocked(ErrExecutorClosed)
		e.wakeAllIdleWorkersLocked()
		if e.workersSpawned == 0 && e.activeTasks == 0 && e.qCount == 0 {
			e.transitionToTerminatedLocked()
			next = e.state
		}
	}
	e.mu.Unlock()

	if changed {
		e.hooks.emitStateChange(prev, next)
	}
}

// Cancel transitions the Executor to StateCancelling, rejecting new submissions,
// cancelling all queued tasks without running them, and cancelling the context of all active tasks.
func (e *Executor) Cancel() {
	e.CancelWithCause(ErrExecutorClosed)
}

// CancelWithCause transitions the Executor to StateCancelling with an explicit cancellation cause.
func (e *Executor) CancelWithCause(cause error) {
	if cause == nil {
		cause = ErrExecutorClosed
	}
	var prev, next ExecutorState
	var cancelledQueued []*taskItem
	changed := false

	e.mu.Lock()
	if e.state != StateTerminated && e.state != StateCancelling {
		prev = e.state
		e.state = StateCancelling
		e.atomicState.Store(uint32(StateCancelling))
		next = e.state
		changed = true
		e.execCancel(cause)
		e.rejectWaitingSubmittersLocked(ErrExecutorClosed)
		cancelledQueued = e.popAllQueuedLocked()
		for cur := e.runHead; cur != nil; cur = cur.runNext {
			cur.cancelled.CompareAndSwap(false, true)
			cur.cancelCause.Store(cause)
			if cur.taskCancel != nil {
				cur.taskCancel(cause)
			}
			if cur.cancelDone != nil && !cur.cancelClsed {
				cur.cancelClsed = true
				close(cur.cancelDone)
			}
		}
		e.wakeAllIdleWorkersLocked()
		if e.workersSpawned == 0 && e.activeTasks == 0 {
			e.transitionToTerminatedLocked()
			next = e.state
		}
	}
	e.mu.Unlock()

	now := time.Now()
	for _, item := range cancelledQueued {
		if item.phase.CompareAndSwap(taskPhaseQueued, taskPhaseDone) {
			if item.lease != nil {
				item.lease.Release()
			}
			admWait := item.acceptedAt.Sub(item.submittedAt)
			qWait := now.Sub(item.acceptedAt)
			timing := TaskTiming{
				SubmittedAt:   item.submittedAt,
				AcceptedAt:    item.acceptedAt,
				CompletedAt:   now,
				AdmissionWait: admWait,
				QueueWait:     qWait,
			}
			e.cancelledTotal.Add(1)
			e.cancelledInQueueTotal.Add(1)
			e.completedTotal.Add(1)
			item.finish(cause, OutcomeCancelled, timing)
			if e.hooks.OnComplete != nil {
				e.hooks.emitComplete(TaskEvent{
					ExecutorName: e.name,
					TaskID:       item.id,
					TaskName:     item.name,
					Weight:       item.weight,
					Outcome:      OutcomeCancelled,
					Err:          cause,
					Timing:       timing,
				})
			}
		}
	}

	if changed {
		e.hooks.emitStateChange(prev, next)
	}
}

// Shutdown stops new admissions, drains accepted queued and active work, and waits until
// all workers terminate or ctx expires.
// If ctx expires before all tasks finish, Shutdown does NOT falsely report clean termination;
// it returns a *ShutdownTimeoutError containing an honest ShutdownReport.
func (e *Executor) Shutdown(ctx context.Context) (ShutdownReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	e.StopAccepting()
	return e.waitTermination(ctx, false)
}

// StopAndCancel immediately rejects new admissions, cancels queued tasks without running them,
// cancels the execution context of active tasks, and waits until all active tasks exit or ctx expires.
func (e *Executor) StopAndCancel(ctx context.Context) (ShutdownReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	e.CancelWithCause(ErrExecutorClosed)
	return e.waitTermination(ctx, true)
}

func (e *Executor) waitTermination(ctx context.Context, cancelled bool) (ShutdownReport, error) {
	select {
	case <-e.terminatedCh:
		return ShutdownReport{
			State:                StateTerminated,
			ActiveTasks:          0,
			StuckTasks:           0,
			QueuedTasks:          0,
			CancelledQueuedTasks: int(e.cancelledInQueueTotal.Load()),
			CompletedTasks:       e.completedTotal.Load(),
			Clean:                true,
		}, nil
	default:
	}

	select {
	case <-e.terminatedCh:
		return ShutdownReport{
			State:                StateTerminated,
			ActiveTasks:          0,
			StuckTasks:           0,
			QueuedTasks:          0,
			CancelledQueuedTasks: int(e.cancelledInQueueTotal.Load()),
			CompletedTasks:       e.completedTotal.Load(),
			Clean:                true,
		}, nil
	case <-ctx.Done():
		e.mu.Lock()
		state := e.state
		active := e.activeTasks
		queued := e.qCount
		stuck := 0
		if cancelled || state == StateCancelling {
			stuck = active
		} else {
			for it := e.runHead; it != nil; it = it.runNext {
				if it.cancelled.Load() || it.taskCtx.Err() != nil {
					stuck++
				}
			}
			if stuck == 0 && active > 0 {
				stuck = active
			}
		}
		e.mu.Unlock()
		e.stuckTasks.Store(int64(stuck))

		rep := ShutdownReport{
			State:                state,
			ActiveTasks:          active,
			StuckTasks:           stuck,
			QueuedTasks:          queued,
			CancelledQueuedTasks: int(e.cancelledInQueueTotal.Load()),
			CompletedTasks:       e.completedTotal.Load(),
			Clean:                false,
		}
		return rep, &ShutdownTimeoutError{
			Cause:  context.Cause(ctx),
			Report: rep,
		}
	}
}

func (e *Executor) transitionToTerminatedLocked() {
	prev := e.state
	e.state = StateTerminated
	e.atomicState.Store(uint32(StateTerminated))
	e.termOnce.Do(func() {
		close(e.terminatedCh)
	})
	if prev != StateTerminated && e.hooks.OnStateChange != nil {
		go e.hooks.emitStateChange(prev, StateTerminated)
	}
}

func (e *Executor) popIdleWorkerLocked() *workerNode {
	wn := e.idleHead
	if wn == nil {
		return nil
	}
	e.idleHead = wn.next
	wn.next = nil
	e.idleCount--
	return wn
}

func (e *Executor) wakeAllIdleWorkersLocked() {
	for e.idleHead != nil {
		wn := e.popIdleWorkerLocked()
		close(wn.ch)
	}
}

func (e *Executor) enqueueRingLocked(item *taskItem) {
	e.ring[e.qTail] = item
	e.qTail = (e.qTail + 1) % e.queueCap
	e.qCount++
}

func (e *Executor) dequeueRingLocked() *taskItem {
	item := e.ring[e.qHead]
	e.ring[e.qHead] = nil // zero reference immediately to prevent memory retention
	e.qHead = (e.qHead + 1) % e.queueCap
	e.qCount--
	return item
}

func (e *Executor) popAllQueuedLocked() []*taskItem {
	if e.qCount == 0 {
		return nil
	}
	out := make([]*taskItem, 0, e.qCount)
	for e.qCount > 0 {
		out = append(out, e.dequeueRingLocked())
	}
	return out
}

func (e *Executor) drainAndCancelLocked(cause error) {
	items := e.popAllQueuedLocked()
	if len(items) == 0 {
		return
	}
	now := time.Now()
	go func(cancelled []*taskItem) {
		for _, item := range cancelled {
			if item.phase.CompareAndSwap(taskPhaseQueued, taskPhaseDone) {
				if item.lease != nil {
					item.lease.Release()
				}
				admWait := item.acceptedAt.Sub(item.submittedAt)
				qWait := now.Sub(item.acceptedAt)
				timing := TaskTiming{
					SubmittedAt:   item.submittedAt,
					AcceptedAt:    item.acceptedAt,
					CompletedAt:   now,
					AdmissionWait: admWait,
					QueueWait:     qWait,
				}
				e.cancelledTotal.Add(1)
				e.cancelledInQueueTotal.Add(1)
				e.completedTotal.Add(1)
				item.finish(cause, OutcomeCancelled, timing)
				if e.hooks.OnComplete != nil {
					e.hooks.emitComplete(TaskEvent{
						ExecutorName: e.name,
						TaskID:       item.id,
						TaskName:     item.name,
						Weight:       item.weight,
						Outcome:      OutcomeCancelled,
						Err:          cause,
						Timing:       timing,
					})
				}
			}
		}
	}(items)
}

func (e *Executor) enqueueRunningLocked(item *taskItem) {
	item.runPrev = e.runTail
	item.runNext = nil
	if e.runTail != nil {
		e.runTail.runNext = item
	} else {
		e.runHead = item
	}
	e.runTail = item
}

func (e *Executor) removeRunningLocked(item *taskItem) {
	if item.runPrev != nil {
		item.runPrev.runNext = item.runNext
	} else if e.runHead == item {
		e.runHead = item.runNext
	}
	if item.runNext != nil {
		item.runNext.runPrev = item.runPrev
	} else if e.runTail == item {
		e.runTail = item.runPrev
	}
	item.runPrev = nil
	item.runNext = nil
}

func (e *Executor) enqueueSubmitWaiterLocked(sw *submitWaiter) {
	sw.prev = e.subWaitTail
	sw.next = nil
	if e.subWaitTail != nil {
		e.subWaitTail.next = sw
	} else {
		e.subWaitHead = sw
	}
	e.subWaitTail = sw
	e.subWaitCount++
}

func (e *Executor) removeSubmitWaiterLocked(sw *submitWaiter) {
	if sw.prev != nil {
		sw.prev.next = sw.next
	} else if e.subWaitHead == sw {
		e.subWaitHead = sw.next
	}
	if sw.next != nil {
		sw.next.prev = sw.prev
	} else if e.subWaitTail == sw {
		e.subWaitTail = sw.prev
	}
	sw.prev = nil
	sw.next = nil
	e.subWaitCount--
}

func (e *Executor) popValidSubmitWaiterLocked() *submitWaiter {
	for e.subWaitHead != nil {
		sw := e.subWaitHead
		e.removeSubmitWaiterLocked(sw)
		if sw.admissionCtx != nil && sw.admissionCtx.Err() != nil {
			sw.err = context.Cause(sw.admissionCtx)
			close(sw.ready)
			continue
		}
		return sw
	}
	return nil
}

func (e *Executor) rejectWaitingSubmittersLocked(err error) {
	for e.subWaitHead != nil {
		sw := e.subWaitHead
		e.removeSubmitWaiterLocked(sw)
		sw.err = err
		close(sw.ready)
	}
}

func updateMaxUint64(target *atomic.Uint64, val uint64) {
	for {
		cur := target.Load()
		if val <= cur {
			return
		}
		if target.CompareAndSwap(cur, val) {
			return
		}
	}
}
