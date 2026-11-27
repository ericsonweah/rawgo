package concurrency

import (
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"time"
)

// Sentinel errors returned by budgets, executors, task groups, and pipelines.
var (
	ErrInvalidConfig            = errors.New("concurrency: invalid configuration")
	ErrInvalidWeight            = errors.New("concurrency: reservation weight must be greater than zero")
	ErrWeightExceedsCapacity    = errors.New("concurrency: requested weight exceeds total budget capacity")
	ErrArithmeticOverflow       = errors.New("concurrency: integer arithmetic overflow in reservation weight")
	ErrOverloaded               = errors.New("concurrency: resource overloaded")
	ErrInsufficientCapacity     = fmt.Errorf("%w: insufficient budget capacity", ErrOverloaded)
	ErrWaiterQueueFull          = fmt.Errorf("%w: waiter queue is full", ErrOverloaded)
	ErrQueueFull                = fmt.Errorf("%w: task queue is full", ErrOverloaded)
	ErrNoIdleWorker             = fmt.Errorf("%w: no idle worker available for direct handoff", ErrOverloaded)
	ErrRateLimited              = fmt.Errorf("%w: rate budget exceeded", ErrOverloaded)
	ErrBudgetClosed             = errors.New("concurrency: budget is closed")
	ErrExecutorClosed           = errors.New("concurrency: executor is closed to new admissions")
	ErrGroupClosed              = errors.New("concurrency: task group is closed to new submissions")
	ErrWaitAbandoned            = errors.New("concurrency: caller abandoned wait before tasks terminated")
	ErrResultLimitExceeded      = errors.New("concurrency: retained result limit exceeded")
	ErrNestedSubmissionDeadlock = errors.New("concurrency: nested submission to saturated executor would deadlock")
	ErrLeaseAlreadyReleased     = errors.New("concurrency: reservation lease is already released or transferred")
	ErrShutdownTimeout          = errors.New("concurrency: shutdown deadline expired before all tasks terminated")
	ErrTaskPanicked             = errors.New("concurrency: task panicked during execution")
)

// ImpossibleReservationError is returned immediately when a caller requests a weight
// strictly greater than the total capacity of a Budget or RateBudget.
type ImpossibleReservationError struct {
	BudgetName string
	Requested  int64
	Capacity   int64
}

func (e *ImpossibleReservationError) Error() string {
	name := e.BudgetName
	if name == "" {
		name = "unnamed"
	}
	return fmt.Sprintf("concurrency: requested weight %d exceeds total capacity %d of budget %q", e.Requested, e.Capacity, name)
}

func (e *ImpossibleReservationError) Unwrap() error {
	return ErrWeightExceedsCapacity
}

// OverloadError describes a rejected admission or reservation attempt with operational context.
type OverloadError struct {
	Component string
	Cause     error
	Active    int64
	Queued    int64
	Capacity  int64
}

func (e *OverloadError) Error() string {
	comp := e.Component
	if comp == "" {
		comp = "concurrency"
	}
	return fmt.Sprintf("%s overloaded (active=%d queued=%d capacity=%d): %v", comp, e.Active, e.Queued, e.Capacity, e.Cause)
}

func (e *OverloadError) Unwrap() error {
	if e.Cause != nil {
		return e.Cause
	}
	return ErrOverloaded
}

func (e *OverloadError) Is(target error) bool {
	if target == ErrOverloaded {
		return true
	}
	return errors.Is(e.Cause, target)
}

// PanicError wraps an unhandled panic recovered at a user callback boundary,
// preserving the panic value and stack trace so failures never disappear silently.
type PanicError struct {
	TaskName string
	Value    any
	Stack    []byte
}

func newPanicError(taskName string, val any) *PanicError {
	return &PanicError{
		TaskName: taskName,
		Value:    val,
		Stack:    debug.Stack(),
	}
}

func (e *PanicError) Error() string {
	if e.TaskName != "" {
		return fmt.Sprintf("concurrency: task %q panicked: %v", e.TaskName, e.Value)
	}
	return fmt.Sprintf("concurrency: task panicked: %v", e.Value)
}

func (e *PanicError) Unwrap() error {
	return ErrTaskPanicked
}

// ExecutorState represents the lifecycle phase of an Executor.
type ExecutorState uint32

const (
	// StateRunning accepts new submissions and executes tasks up to MaxWorkers.
	StateRunning ExecutorState = iota
	// StateDraining rejects new submissions while allowing accepted queued and active tasks to finish.
	StateDraining
	// StateCancelling rejects new submissions, cancels queued tasks without running them,
	// and cancels the execution context of all active tasks.
	StateCancelling
	// StateTerminated indicates all accepted tasks and worker goroutines have exited.
	StateTerminated
)

func (s ExecutorState) String() string {
	switch s {
	case StateRunning:
		return "running"
	case StateDraining:
		return "draining"
	case StateCancelling:
		return "cancelling"
	case StateTerminated:
		return "terminated"
	default:
		return "unknown"
	}
}

// TaskOutcome represents the terminal status of an accepted task.
type TaskOutcome uint8

const (
	OutcomePending TaskOutcome = iota
	OutcomeSucceeded
	OutcomeFailed
	OutcomePanicked
	OutcomeCancelled
)

func (o TaskOutcome) String() string {
	switch o {
	case OutcomePending:
		return "pending"
	case OutcomeSucceeded:
		return "succeeded"
	case OutcomeFailed:
		return "failed"
	case OutcomePanicked:
		return "panicked"
	case OutcomeCancelled:
		return "cancelled"
	default:
		return "unknown"
	}
}

// PanicPolicy defines how an Executor or TaskGroup responds after recovering a user callback panic.
type PanicPolicy uint8

const (
	// PanicRecoverAsError recovers the panic into a *PanicError, releases owned reservations,
	// preserves worker capacity, and delivers the error to the caller/hooks.
	PanicRecoverAsError PanicPolicy = iota
	// PanicRecoverAndStopExecutor recovers the panic into a *PanicError and immediately transitions
	// the Executor to StateCancelling so no further tasks are admitted or dequeued.
	PanicRecoverAndStopExecutor
)

// NestedSubmissionPolicy defines how an Executor handles a submission made by a task
// currently executing on one of that same Executor's worker goroutines.
type NestedSubmissionPolicy uint8

const (
	// NestedPolicyInlineOnSaturation runs the child task inline on the calling worker goroutine
	// when the executor cannot immediately hand off or queue the child task without blocking,
	// preventing N-worker pool self-deadlocks on nested synchronous waits.
	NestedPolicyInlineOnSaturation NestedSubmissionPolicy = iota
	// NestedPolicyRejectOnSaturation rejects the nested submission with ErrNestedSubmissionDeadlock
	// when all workers are busy and the submission would otherwise block the calling worker.
	NestedPolicyRejectOnSaturation
	// NestedPolicyRejectAlways forbids any task running inside the executor from submitting work
	// back to the same executor, returning ErrNestedSubmissionDeadlock immediately.
	NestedPolicyRejectAlways
)

// FairnessPolicy controls waiter wake-up order in a weighted Budget.
type FairnessPolicy uint8

const (
	// FairnessFIFO enforces strict FIFO ordering: the head waiter must be satisfied before any
	// subsequent waiter can acquire capacity, preventing starvation of large-weight reservations.
	FairnessFIFO FairnessPolicy = iota
	// FairnessOpportunistic allows smaller-weight waiters behind a blocked large-weight head waiter
	// to acquire residual capacity up to MaxHeadSkips times before enforcing strict FIFO for the head waiter.
	FairnessOpportunistic
)

// TaskTiming captures high-resolution lifecycle timestamps and durations for an accepted task.
type TaskTiming struct {
	SubmittedAt       time.Time     `json:"submitted_at"`
	AcceptedAt        time.Time     `json:"accepted_at"`
	StartedAt         time.Time     `json:"started_at,omitempty"`
	CompletedAt       time.Time     `json:"completed_at,omitempty"`
	AdmissionWait     time.Duration `json:"admission_wait"`
	QueueWait         time.Duration `json:"queue_wait"`
	ExecutionDuration time.Duration `json:"execution_duration"`
}

// TaskEvent is passed to observability Hooks outside internal locks.
type TaskEvent struct {
	ExecutorName string      `json:"executor_name,omitempty"`
	TaskID       uint64      `json:"task_id"`
	TaskName     string      `json:"task_name,omitempty"`
	Weight       int64       `json:"weight"`
	Outcome      TaskOutcome `json:"outcome"`
	Err          error       `json:"-"`
	Timing       TaskTiming  `json:"timing"`
}

// Hooks provides optional, non-blocking observability callbacks invoked outside internal locks.
// Panics inside hook callbacks are recovered and ignored so instrumentation never crashes workers
// or leaks reservations.
type Hooks struct {
	OnAccept      func(ev TaskEvent)
	OnReject      func(ev TaskEvent, err error)
	OnStart       func(ev TaskEvent)
	OnComplete    func(ev TaskEvent)
	OnPanic       func(ev TaskEvent, panicErr *PanicError)
	OnStateChange func(from, to ExecutorState)
}

func (h Hooks) emitAccept(ev TaskEvent) {
	if h.OnAccept == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnAccept(ev)
}

func (h Hooks) emitReject(ev TaskEvent, err error) {
	if h.OnReject == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnReject(ev, err)
}

func (h Hooks) emitStart(ev TaskEvent) {
	if h.OnStart == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnStart(ev)
}

func (h Hooks) emitComplete(ev TaskEvent) {
	if h.OnComplete == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnComplete(ev)
}

func (h Hooks) emitPanic(ev TaskEvent, pErr *PanicError) {
	if h.OnPanic == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnPanic(ev, pErr)
}

func (h Hooks) emitStateChange(from, to ExecutorState) {
	if h.OnStateChange == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnStateChange(from, to)
}

// ShutdownReport summarizes the state of an Executor when Shutdown or StopAndCancel returns.
type ShutdownReport struct {
	State                ExecutorState `json:"state"`
	ActiveTasks          int           `json:"active_tasks"`
	StuckTasks           int           `json:"stuck_tasks"`
	QueuedTasks          int           `json:"queued_tasks"`
	CancelledQueuedTasks int           `json:"cancelled_queued_tasks"`
	CompletedTasks       uint64        `json:"completed_tasks"`
	Clean                bool          `json:"clean"`
}

// ShutdownTimeoutError is returned when a Shutdown or StopAndCancel deadline expires
// while one or more uncooperative tasks are still running.
type ShutdownTimeoutError struct {
	Cause  error
	Report ShutdownReport
}

func (e *ShutdownTimeoutError) Error() string {
	return fmt.Sprintf("concurrency: shutdown timed out with %d active (%d stuck) and %d queued tasks: %v",
		e.Report.ActiveTasks, e.Report.StuckTasks, e.Report.QueuedTasks, e.Cause)
}

func (e *ShutdownTimeoutError) Unwrap() []error {
	if e.Cause != nil {
		return []error{ErrShutdownTimeout, e.Cause}
	}
	return []error{ErrShutdownTimeout}
}

func checkedAddInt64(a, b int64) (int64, error) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, ErrArithmeticOverflow
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, ErrArithmeticOverflow
	}
	return a + b, nil
}
