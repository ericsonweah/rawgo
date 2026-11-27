package concurrency

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

type groupCtxKey struct{}

func withCurrentGroup(ctx context.Context, g *TaskGroup) context.Context {
	return context.WithValue(ctx, groupCtxKey{}, g)
}

func isCurrentGroupTask(ctx context.Context, g *TaskGroup) bool {
	if ctx == nil || g == nil {
		return false
	}
	cur, ok := ctx.Value(groupCtxKey{}).(*TaskGroup)
	return ok && cur == g
}

// GroupMode specifies how a TaskGroup handles individual task failures.
type GroupMode uint8

const (
	// CancelOnError cancels the group's shared context upon the first task error or panic.
	CancelOnError GroupMode = iota
	// CollectAll allows remaining tasks to continue running even if individual tasks fail.
	CollectAll
)

// GroupConfig configures a TaskGroup.
type GroupConfig struct {
	// Name identifies the group in diagnostics and PanicError messages.
	Name string
	// Mode selects CancelOnError (default) or CollectAll.
	Mode GroupMode
	// MaxConcurrency bounds the number of tasks in this group that may execute simultaneously.
	//   - 0 means bounded only by Executor/Budget (or unbounded if neither is set).
	//   - > 0 enforces at most MaxConcurrency active tasks without spawning goroutines merely to wait.
	//   - < 0 returns ErrInvalidConfig.
	MaxConcurrency int
	// MaxWaiters bounds the number of concurrent callers blocked in Go/Submit waiting for a concurrency slot.
	MaxWaiters int
	// MaxRecordedErrors bounds how many distinct task errors are retained in GroupReport.Errors (defaults to 64).
	MaxRecordedErrors int
	// Executor optionally delegates task execution to an existing bounded *Executor.
	Executor *Executor
	// Budget optionally acquires reservations from a shared *Budget for each task in the group.
	Budget *Budget
	// NestedPolicy controls how nested submissions from a task running inside the same group behave
	// when MaxConcurrency/Executor/Budget is saturated (defaults to NestedPolicyInlineOnSaturation).
	NestedPolicy NestedSubmissionPolicy
}

// GroupReport summarizes the state and outcomes of a TaskGroup.
type GroupReport struct {
	Name          string  `json:"name,omitempty"`
	Submitted     int     `json:"submitted"`
	Succeeded     int     `json:"succeeded"`
	Failed        int     `json:"failed"`
	Panicked      int     `json:"panicked"`
	Cancelled     int     `json:"cancelled"`
	Running       int     `json:"running"`
	Finished      bool    `json:"finished"`
	FirstError    error   `json:"-"`
	Errors        []error `json:"-"`
	DroppedErrors int     `json:"dropped_errors"`
}

// TaskGroup coordinates a scoped collection of related tasks with bounded concurrency,
// configurable failure propagation (CancelOnError vs CollectAll), bounded error collection,
// and explicit separation between caller wait abandonment and actual group termination.
type TaskGroup struct {
	name              string
	mode              GroupMode
	maxConcurrency    int
	maxRecordedErrors int
	executor          *Executor
	budget            *Budget
	nestedPolicy      NestedSubmissionPolicy

	parentCtx   context.Context
	groupCtx    context.Context
	groupCancel context.CancelCauseFunc

	localSem *Budget

	mu                sync.Mutex
	submissionsClosed bool
	submitted         int
	succeeded         int
	failed            int
	panicked          int
	cancelled         int
	activeTasks       int
	firstErr          error
	recordedErrors    []error
	droppedErrors     int
	doneCh            chan struct{}
	doneClosed        bool
}

// NewTaskGroup creates a scoped TaskGroup derived from parentCtx.
// Constructing a TaskGroup starts zero goroutines.
func NewTaskGroup(parentCtx context.Context, cfg GroupConfig) (*TaskGroup, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if cfg.MaxConcurrency < 0 || cfg.MaxRecordedErrors < 0 {
		return nil, ErrInvalidConfig
	}
	maxErrs := cfg.MaxRecordedErrors
	if maxErrs == 0 {
		maxErrs = 64
	}

	var localSem *Budget
	if cfg.MaxConcurrency > 0 {
		var err error
		localSem, err = NewBudget(BudgetConfig{
			Name:       "group:" + cfg.Name,
			Capacity:   int64(cfg.MaxConcurrency),
			MaxWaiters: cfg.MaxWaiters,
			Fairness:   FairnessFIFO,
		})
		if err != nil {
			return nil, err
		}
	}

	gCtx, gCancel := context.WithCancelCause(parentCtx)
	return &TaskGroup{
		name:              cfg.Name,
		mode:              cfg.Mode,
		maxConcurrency:    cfg.MaxConcurrency,
		maxRecordedErrors: maxErrs,
		executor:          cfg.Executor,
		budget:            cfg.Budget,
		nestedPolicy:      cfg.NestedPolicy,
		parentCtx:         parentCtx,
		groupCtx:          gCtx,
		groupCancel:       gCancel,
		localSem:          localSem,
		doneCh:            make(chan struct{}),
	}, nil
}

// Context returns the group's shared execution context.
func (g *TaskGroup) Context() context.Context {
	return g.groupCtx
}

// Cancel explicitly cancels the group's shared context with cause (or context.Canceled if nil).
func (g *TaskGroup) Cancel(cause error) {
	if cause == nil {
		cause = context.Canceled
	}
	g.groupCancel(cause)
}

// CloseSubmissions prevents any new top-level tasks from being submitted to the group.
// Tasks already admitted continue executing.
func (g *TaskGroup) CloseSubmissions() {
	g.mu.Lock()
	if !g.submissionsClosed {
		g.submissionsClosed = true
		if g.activeTasks == 0 && !g.doneClosed {
			g.doneClosed = true
			close(g.doneCh)
		}
	}
	g.mu.Unlock()
}

// Go submits fn to the group using the group's shared context for admission waiting.
// If the group is in CancelOnError mode and has already been cancelled by an earlier failure,
// Go records a cancelled task (or returns the cancellation cause if admission is aborted) without running fn.
func (g *TaskGroup) Go(fn TaskFunc, opts ...TaskOption) error {
	return g.Submit(g.groupCtx, fn, opts...)
}

// TryGo attempts to submit fn without blocking for concurrency permits or budget capacity.
// Returns (true, nil) if accepted, (false, nil) if concurrency/budget/executor capacity is currently full,
// or (false, err) on invalid configuration or closed group.
func (g *TaskGroup) TryGo(fn TaskFunc, opts ...TaskOption) (bool, error) {
	if fn == nil {
		return false, ErrInvalidConfig
	}
	tOpts := resolveTaskOptions(g.groupCtx, opts)
	if tOpts.Weight <= 0 {
		return false, ErrInvalidWeight
	}
	if g.budget != nil && tOpts.Weight > g.budget.Capacity() {
		return false, &ImpossibleReservationError{
			BudgetName: g.budget.Name(),
			Requested:  tOpts.Weight,
			Capacity:   g.budget.Capacity(),
		}
	}

	g.mu.Lock()
	if g.submissionsClosed {
		g.mu.Unlock()
		return false, ErrGroupClosed
	}
	g.mu.Unlock()

	// If the group context is already cancelled before admission, do not execute fn.
	if g.groupCtx.Err() != nil {
		g.mu.Lock()
		if g.submissionsClosed {
			g.mu.Unlock()
			return false, ErrGroupClosed
		}
		g.submitted++
		g.cancelled++
		g.recordErrorLocked(context.Cause(g.groupCtx))
		g.mu.Unlock()
		return true, nil
	}

	var semLease *Lease
	if g.localSem != nil {
		var err error
		semLease, err = g.localSem.TryAcquire(1)
		if err != nil {
			if errors.Is(err, ErrOverloaded) {
				return false, nil
			}
			return false, err
		}
	}

	var budgetLease *Lease
	if g.budget != nil {
		var err error
		budgetLease, err = g.budget.TryAcquire(tOpts.Weight)
		if err != nil {
			if semLease != nil {
				semLease.Release()
			}
			if errors.Is(err, ErrOverloaded) {
				return false, nil
			}
			return false, err
		}
	}

	g.mu.Lock()
	if g.submissionsClosed {
		g.mu.Unlock()
		if budgetLease != nil {
			budgetLease.Release()
		}
		if semLease != nil {
			semLease.Release()
		}
		return false, ErrGroupClosed
	}
	g.submitted++
	g.activeTasks++
	g.mu.Unlock()

	if g.executor != nil {
		execCtx := withCurrentGroup(g.groupCtx, g)
		_, err := g.executor.TrySubmit(execCtx, func(runCtx context.Context) error {
			defer g.finishTask(semLease, budgetLease)
			return g.invokeTask(runCtx, tOpts.Name, fn)
		}, WithTaskName(tOpts.Name), WithTaskTimeout(tOpts.Timeout))
		if err != nil {
			// Roll back active registration if executor rejected TrySubmit.
			g.mu.Lock()
			g.submitted--
			g.activeTasks--
			if g.submissionsClosed && g.activeTasks == 0 && !g.doneClosed {
				g.doneClosed = true
				close(g.doneCh)
			}
			g.mu.Unlock()
			if budgetLease != nil {
				budgetLease.Release()
			}
			if semLease != nil {
				semLease.Release()
			}
			if errors.Is(err, ErrOverloaded) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	}

	go func() {
		defer g.finishTask(semLease, budgetLease)
		runCtx := withCurrentGroup(g.groupCtx, g)
		_ = g.invokeTask(runCtx, tOpts.Name, fn)
	}()
	return true, nil
}

// Submit admits fn to the TaskGroup, waiting on admissionCtx for concurrency permits and budget capacity.
// Caller goroutines block on their own stack during admission without spawning per-submission waiter goroutines.
func (g *TaskGroup) Submit(admissionCtx context.Context, fn TaskFunc, opts ...TaskOption) error {
	if fn == nil {
		return ErrInvalidConfig
	}
	if admissionCtx == nil {
		admissionCtx = g.groupCtx
	}
	tOpts := resolveTaskOptions(g.groupCtx, opts)
	if tOpts.Weight <= 0 {
		return ErrInvalidWeight
	}
	if g.budget != nil && tOpts.Weight > g.budget.Capacity() {
		return &ImpossibleReservationError{
			BudgetName: g.budget.Name(),
			Requested:  tOpts.Weight,
			Capacity:   g.budget.Capacity(),
		}
	}

	isNested := isCurrentGroupTask(admissionCtx, g) || (g.executor != nil && isCurrentExecutorWorker(admissionCtx, g.executor))
	if isNested && g.nestedPolicy == NestedPolicyRejectAlways {
		return ErrNestedSubmissionDeadlock
	}

	g.mu.Lock()
	if !isNested && g.submissionsClosed {
		g.mu.Unlock()
		return ErrGroupClosed
	}
	if g.doneClosed {
		g.mu.Unlock()
		return ErrGroupClosed
	}
	g.mu.Unlock()

	// If the group context is already cancelled, record cancelled task without executing fn.
	if g.groupCtx.Err() != nil {
		g.mu.Lock()
		if !isNested && g.submissionsClosed {
			g.mu.Unlock()
			return ErrGroupClosed
		}
		g.submitted++
		g.cancelled++
		g.recordErrorLocked(context.Cause(g.groupCtx))
		g.mu.Unlock()
		return nil
	}

	if err := admissionCtx.Err(); err != nil {
		return context.Cause(admissionCtx)
	}

	// Acquire group-local concurrency permit (if MaxConcurrency > 0) and shared Budget lease.
	var semLease *Lease
	var budgetLease *Lease

	if isNested {
		// Check whether we can acquire non-blockingly; if saturated, handle according to NestedPolicy.
		saturated := false
		if g.localSem != nil {
			var err error
			semLease, err = g.localSem.TryAcquire(1)
			if err != nil {
				if errors.Is(err, ErrOverloaded) {
					saturated = true
				} else {
					return err
				}
			}
		}
		if !saturated && g.budget != nil {
			var err error
			budgetLease, err = g.budget.TryAcquire(tOpts.Weight)
			if err != nil {
				if semLease != nil {
					semLease.Release()
					semLease = nil
				}
				if errors.Is(err, ErrOverloaded) {
					saturated = true
				} else {
					return err
				}
			}
		}
		if saturated {
			if g.nestedPolicy == NestedPolicyRejectOnSaturation {
				return ErrNestedSubmissionDeadlock
			}
			// NestedPolicyInlineOnSaturation: run inline on the calling group worker goroutine
			// so nested group tasks cannot deadlock on MaxConcurrency or shared Budget.
			g.mu.Lock()
			g.submitted++
			g.activeTasks++
			g.mu.Unlock()
			defer g.finishTask(nil, nil)
			runCtx := withCurrentGroup(g.groupCtx, g)
			_ = g.invokeTask(runCtx, tOpts.Name, fn)
			return nil
		}
	} else {
		// Wait on caller goroutine for admission (also stop waiting if groupCtx is cancelled in CancelOnError mode).
		waitCtx := admissionCtx
		var waitCancel context.CancelFunc
		if g.mode == CancelOnError && admissionCtx != g.groupCtx {
			waitCtx, waitCancel = mergeCancelContexts(admissionCtx, g.groupCtx)
			defer waitCancel()
		}

		if g.localSem != nil {
			var err error
			semLease, err = g.localSem.Acquire(waitCtx, 1)
			if err != nil {
				if g.groupCtx.Err() != nil && admissionCtx.Err() == nil {
					g.mu.Lock()
					if !g.submissionsClosed {
						g.submitted++
						g.cancelled++
						g.recordErrorLocked(context.Cause(g.groupCtx))
					}
					g.mu.Unlock()
					return nil
				}
				return err
			}
		}
		if g.budget != nil {
			var err error
			budgetLease, err = g.budget.Acquire(waitCtx, tOpts.Weight)
			if err != nil {
				if semLease != nil {
					semLease.Release()
				}
				if g.groupCtx.Err() != nil && admissionCtx.Err() == nil {
					g.mu.Lock()
					if !g.submissionsClosed {
						g.submitted++
						g.cancelled++
						g.recordErrorLocked(context.Cause(g.groupCtx))
					}
					g.mu.Unlock()
					return nil
				}
				return err
			}
		}
	}

	g.mu.Lock()
	if !isNested && g.submissionsClosed {
		g.mu.Unlock()
		if budgetLease != nil {
			budgetLease.Release()
		}
		if semLease != nil {
			semLease.Release()
		}
		return ErrGroupClosed
	}
	g.submitted++
	g.activeTasks++
	g.mu.Unlock()

	if g.executor != nil {
		execCtx := withCurrentGroup(g.groupCtx, g)
		_, err := g.executor.SubmitWithAdmission(admissionCtx, execCtx, func(runCtx context.Context) error {
			defer g.finishTask(semLease, budgetLease)
			return g.invokeTask(runCtx, tOpts.Name, fn)
		}, WithTaskName(tOpts.Name), WithTaskTimeout(tOpts.Timeout))
		if err != nil {
			g.mu.Lock()
			g.submitted--
			g.activeTasks--
			if g.submissionsClosed && g.activeTasks == 0 && !g.doneClosed {
				g.doneClosed = true
				close(g.doneCh)
			}
			g.mu.Unlock()
			if budgetLease != nil {
				budgetLease.Release()
			}
			if semLease != nil {
				semLease.Release()
			}
			return err
		}
		return nil
	}

	go func() {
		defer g.finishTask(semLease, budgetLease)
		runCtx := withCurrentGroup(g.groupCtx, g)
		_ = g.invokeTask(runCtx, tOpts.Name, fn)
	}()
	return nil
}

func (g *TaskGroup) invokeTask(runCtx context.Context, taskName string, fn TaskFunc) error {
	if runCtx.Err() != nil {
		cErr := context.Cause(runCtx)
		g.mu.Lock()
		g.cancelled++
		g.recordErrorLocked(cErr)
		g.mu.Unlock()
		return cErr
	}

	var (
		taskErr  error
		panicked bool
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
				name := taskName
				if name == "" {
					name = g.name
				}
				taskErr = newPanicError(name, r)
			}
		}()
		taskErr = fn(runCtx)
	}()

	g.mu.Lock()
	if panicked {
		g.panicked++
		g.failed++
		g.recordErrorLocked(taskErr)
		if g.mode == CancelOnError {
			g.groupCancel(taskErr)
		}
	} else if taskErr != nil {
		isSiblingCancel := errors.Is(taskErr, context.Canceled) ||
			errors.Is(taskErr, context.DeadlineExceeded) ||
			(g.mode == CancelOnError && g.firstErr != nil && runCtx.Err() != nil)
		if isSiblingCancel {
			g.cancelled++
		} else {
			g.failed++
			g.recordErrorLocked(taskErr)
			if g.mode == CancelOnError {
				g.groupCancel(taskErr)
			}
		}
	} else {
		g.succeeded++
	}
	g.mu.Unlock()
	return taskErr
}

func (g *TaskGroup) finishTask(semLease, budgetLease *Lease) {
	if budgetLease != nil {
		budgetLease.Release()
	}
	if semLease != nil {
		semLease.Release()
	}
	g.mu.Lock()
	g.activeTasks--
	if g.submissionsClosed && g.activeTasks == 0 && !g.doneClosed {
		g.doneClosed = true
		close(g.doneCh)
	}
	g.mu.Unlock()
}

func (g *TaskGroup) recordErrorLocked(err error) {
	if err == nil {
		return
	}
	if g.firstErr == nil {
		g.firstErr = err
	}
	if len(g.recordedErrors) < g.maxRecordedErrors {
		g.recordedErrors = append(g.recordedErrors, err)
	} else {
		g.droppedErrors++
	}
}

// Done returns a channel that is closed only when submissions are closed AND all admitted
// tasks in the group have actually finished executing.
func (g *TaskGroup) Done() <-chan struct{} {
	return g.doneCh
}

// Report returns a point-in-time snapshot of the group's counters and errors.
func (g *TaskGroup) Report() GroupReport {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshotLocked()
}

func (g *TaskGroup) snapshotLocked() GroupReport {
	errs := make([]error, len(g.recordedErrors))
	copy(errs, g.recordedErrors)
	return GroupReport{
		Name:          g.name,
		Submitted:     g.submitted,
		Succeeded:     g.succeeded,
		Failed:        g.failed,
		Panicked:      g.panicked,
		Cancelled:     g.cancelled,
		Running:       g.activeTasks,
		Finished:      g.doneClosed,
		FirstError:    g.firstErr,
		Errors:        errs,
		DroppedErrors: g.droppedErrors,
	}
}

// Wait closes new top-level submissions and blocks until all admitted tasks terminate
// or waitCtx expires.
//
// Caller Abandonment vs. Actual Group Completion:
//   - If waitCtx expires before all running tasks terminate, Wait returns a GroupReport
//     with Finished=false and Running>0 alongside an error wrapping ErrWaitAbandoned and
//     waitCtx's cause. Running tasks continue until they cooperate with cancellation or finish,
//     and their budget reservations remain held until they actually exit.
//   - When all tasks have terminated, Wait returns the final GroupReport (Finished=true)
//     and FirstError (in CancelOnError mode) or errors.Join(Errors...) (in CollectAll mode).
func (g *TaskGroup) Wait(waitCtx context.Context) (GroupReport, error) {
	if waitCtx == nil {
		waitCtx = context.Background()
	}
	g.CloseSubmissions()

	select {
	case <-g.doneCh:
		return g.finalOutcome()
	default:
	}

	select {
	case <-g.doneCh:
		return g.finalOutcome()
	case <-waitCtx.Done():
		rep := g.Report()
		if rep.Finished {
			return g.finalOutcome()
		}
		return rep, fmt.Errorf("%w: %w", ErrWaitAbandoned, context.Cause(waitCtx))
	}
}

func (g *TaskGroup) finalOutcome() (GroupReport, error) {
	rep := g.Report()
	if g.mode == CancelOnError {
		return rep, rep.FirstError
	}
	if len(rep.Errors) > 0 {
		return rep, errors.Join(rep.Errors...)
	}
	return rep, rep.FirstError
}

func mergeCancelContexts(a, b context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(a)
	stopB := context.AfterFunc(b, func() {
		cancel(context.Cause(b))
	})
	return ctx, func() {
		stopB()
		cancel(nil)
	}
}

// ResultGroupConfig configures a typed ResultGroup[T] with bounded result storage or streaming delivery.
type ResultGroupConfig[T any] struct {
	GroupConfig
	// MaxRetainedResults bounds the number of results stored in memory (defaults to 4096 when 0).
	// When OnResult is provided and StreamOnly is true, zero results are retained in the slice,
	// allowing arbitrarily large task counts with O(1) result memory.
	MaxRetainedResults int
	// StreamOnly disables in-memory slice retention when OnResult is set.
	StreamOnly bool
	// OnResult is an optional streaming callback invoked as each task finishes.
	OnResult func(index int, val T, err error)
}

// IndexedResult holds the 0-based submission index, value, and error of a completed ResultGroup task.
type IndexedResult[T any] struct {
	Index int   `json:"index"`
	Value T     `json:"value"`
	Err   error `json:"-"`
}

// ResultGroup coordinates typed tasks returning (T, error) with bounded result storage.
type ResultGroup[T any] struct {
	group      *TaskGroup
	maxResults int
	streamOnly bool
	onResult   func(index int, val T, err error)

	nextIndex atomic.Int64
	resMu     sync.Mutex
	results   []IndexedResult[T]
}

// NewResultGroup constructs a typed ResultGroup[T] with bounded result retention.
func NewResultGroup[T any](parentCtx context.Context, cfg ResultGroupConfig[T]) (*ResultGroup[T], error) {
	if cfg.MaxRetainedResults < 0 {
		return nil, ErrInvalidConfig
	}
	if cfg.StreamOnly && cfg.OnResult == nil {
		return nil, ErrInvalidConfig
	}
	tg, err := NewTaskGroup(parentCtx, cfg.GroupConfig)
	if err != nil {
		return nil, err
	}
	maxRes := cfg.MaxRetainedResults
	if maxRes == 0 {
		maxRes = 4096
	}
	return &ResultGroup[T]{
		group:      tg,
		maxResults: maxRes,
		streamOnly: cfg.StreamOnly,
		onResult:   cfg.OnResult,
	}, nil
}

// Submit admits a typed task returning (T, error) to the ResultGroup.
func (rg *ResultGroup[T]) Submit(admissionCtx context.Context, fn ValueTaskFunc[T], opts ...TaskOption) error {
	if fn == nil {
		return ErrInvalidConfig
	}
	idx := int(rg.nextIndex.Add(1) - 1)
	if !rg.streamOnly && idx >= rg.maxResults && rg.onResult == nil {
		return ErrResultLimitExceeded
	}

	return rg.group.Submit(admissionCtx, func(runCtx context.Context) error {
		val, err := fn(runCtx)
		if rg.onResult != nil {
			func() {
				defer func() { _ = recover() }()
				rg.onResult(idx, val, err)
			}()
		}
		if !rg.streamOnly {
			rg.resMu.Lock()
			if len(rg.results) < rg.maxResults {
				rg.results = append(rg.results, IndexedResult[T]{
					Index: idx,
					Value: val,
					Err:   err,
				})
			}
			rg.resMu.Unlock()
		}
		return err
	}, opts...)
}

// Wait closes submissions, waits for all tasks to finish (or waitCtx to expire),
// and returns the retained results ordered by submission index alongside the GroupReport and error.
func (rg *ResultGroup[T]) Wait(waitCtx context.Context) ([]IndexedResult[T], GroupReport, error) {
	rep, err := rg.group.Wait(waitCtx)
	rg.resMu.Lock()
	out := make([]IndexedResult[T], len(rg.results))
	copy(out, rg.results)
	rg.resMu.Unlock()

	// Sort by submission index using shell/insertion sort (no extra allocs).
	for i := 1; i < len(out); i++ {
		cur := out[i]
		j := i - 1
		for j >= 0 && out[j].Index > cur.Index {
			out[j+1] = out[j]
			j--
		}
		out[j+1] = cur
	}
	return out, rep, err
}
