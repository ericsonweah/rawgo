package concurrency

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestImportAndConstructorsStartZeroGoroutines(t *testing.T) {
	runtime.GC()
	base := runtime.NumGoroutine()

	b, err := NewBudget(BudgetConfig{Name: "mem", Capacity: 1024, MaxWaiters: 16})
	if err != nil {
		t.Fatalf("NewBudget failed: %v", err)
	}
	rb, err := NewRateBudget(RateBudgetConfig{Name: "rps", RatePerSecond: 100, Burst: 10})
	if err != nil {
		t.Fatalf("NewRateBudget failed: %v", err)
	}
	exec, err := NewExecutor(ExecutorConfig{Name: "exec", MaxWorkers: 4, QueueCapacity: 8, Budget: b})
	if err != nil {
		t.Fatalf("NewExecutor failed: %v", err)
	}
	tg, err := NewTaskGroup(context.Background(), GroupConfig{Name: "tg", MaxConcurrency: 4, Budget: b})
	if err != nil {
		t.Fatalf("NewTaskGroup failed: %v", err)
	}
	rg, err := NewResultGroup(context.Background(), ResultGroupConfig[int]{
		GroupConfig:        GroupConfig{Name: "rg", MaxConcurrency: 2},
		MaxRetainedResults: 16,
	})
	if err != nil {
		t.Fatalf("NewResultGroup failed: %v", err)
	}

	_ = rb
	_ = exec
	_ = tg
	_ = rg

	after := runtime.NumGoroutine()
	if after > base {
		t.Fatalf("expected constructors to spawn 0 goroutines (base=%d, after=%d)", base, after)
	}
	if exec.Stats().AliveWorkers != 0 {
		t.Fatalf("expected 0 alive workers before submissions, got %d", exec.Stats().AliveWorkers)
	}
}

func TestBudgetWeightedReservationsFairnessAndImpossibleRequests(t *testing.T) {
	b, err := NewBudget(BudgetConfig{
		Name:         "bytes-budget",
		Capacity:     100,
		MaxWaiters:   2,
		Fairness:     FairnessFIFO,
		MaxHeadSkips: 2,
	})
	if err != nil {
		t.Fatalf("NewBudget failed: %v", err)
	}

	// 1. Invalid and impossible weights are rejected immediately without blocking.
	if _, err := b.TryAcquire(0); !errors.Is(err, ErrInvalidWeight) {
		t.Fatalf("expected ErrInvalidWeight for 0, got %v", err)
	}
	if _, err := b.Acquire(context.Background(), -5); !errors.Is(err, ErrInvalidWeight) {
		t.Fatalf("expected ErrInvalidWeight for -5, got %v", err)
	}
	impLease, err := b.Acquire(context.Background(), 101)
	if impLease != nil || !errors.Is(err, ErrWeightExceedsCapacity) {
		t.Fatalf("expected ErrWeightExceedsCapacity for 101 > 100, got lease=%v err=%v", impLease, err)
	}
	var impErr *ImpossibleReservationError
	if !errors.As(err, &impErr) || impErr.Requested != 101 || impErr.Capacity != 100 {
		t.Fatalf("unexpected ImpossibleReservationError details: %+v", impErr)
	}

	// 2. Acquire 60, Shrink to 40, Transfer ownership, and verify single-release semantics.
	l1, err := b.Acquire(context.Background(), 60)
	if err != nil {
		t.Fatalf("Acquire(60) failed: %v", err)
	}
	if b.Reserved() != 60 || b.Available() != 40 {
		t.Fatalf("unexpected reserved=%d avail=%d", b.Reserved(), b.Available())
	}
	if err := l1.Shrink(40); err != nil {
		t.Fatalf("Shrink(40) failed: %v", err)
	}
	if b.Reserved() != 40 || l1.Weight() != 40 {
		t.Fatalf("expected reserved=40 after shrink, got reserved=%d lease=%d", b.Reserved(), l1.Weight())
	}

	transferred, err := l1.Transfer()
	if err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}
	// Releasing the original lease after Transfer must be a no-op.
	if l1.Release() {
		t.Fatalf("expected Release on transferred source lease to return false")
	}
	if b.Reserved() != 40 {
		t.Fatalf("expected reserved=40 while transferred lease is active, got %d", b.Reserved())
	}

	// 3. Test FIFO fairness and MaxWaiters bound (MaxWaiters = 2).
	// Currently 40 reserved, 60 available.
	// Waiter 1 requests 80 (blocks at head of FIFO queue).
	w1Entered := make(chan struct{})
	w1Done := make(chan *Lease, 1)
	go func() {
		close(w1Entered)
		l, err := b.Acquire(context.Background(), 80)
		if err != nil {
			t.Errorf("Waiter 1 failed: %v", err)
		}
		w1Done <- l
	}()
	<-w1Entered
	waitUntil(t, 2*time.Second, func() bool { return b.Stats().WaitingCallers == 1 })

	// Under strict FairnessFIFO, a small TryAcquire(10) must not jump ahead of the waiting 80-weight head waiter.
	if _, err := b.TryAcquire(10); !errors.Is(err, ErrInsufficientCapacity) {
		t.Fatalf("expected FairnessFIFO to block TryAcquire(10) behind head waiter, got %v", err)
	}

	// Waiter 2 requests 20 (enters waiter queue as 2nd waiter, hitting MaxWaiters = 2).
	w2Done := make(chan *Lease, 1)
	go func() {
		l, err := b.Acquire(context.Background(), 20)
		if err != nil {
			t.Errorf("Waiter 2 failed: %v", err)
		}
		w2Done <- l
	}()
	waitUntil(t, 2*time.Second, func() bool { return b.Stats().WaitingCallers == 2 })

	// Waiter 3 must be rejected immediately with ErrWaiterQueueFull because MaxWaiters == 2.
	if _, err := b.Acquire(context.Background(), 10); !errors.Is(err, ErrWaiterQueueFull) {
		t.Fatalf("expected ErrWaiterQueueFull when MaxWaiters=2 is full, got %v", err)
	}

	// Release the initial 40-weight lease -> wakes Waiter 1 (80) and Waiter 2 (20) simultaneously (80 + 20 == 100)!
	if !transferred.Release() {
		t.Fatalf("expected first Release on transferred lease to return true")
	}
	if transferred.Release() {
		t.Fatalf("expected second Release on transferred lease to return false")
	}

	lW1 := <-w1Done
	lW2 := <-w2Done
	if b.Reserved() != 100 {
		t.Fatalf("expected 100 reserved by W1(80)+W2(20), got %d", b.Reserved())
	}
	lW1.Release()
	lW2.Release()
	if b.Reserved() != 0 {
		t.Fatalf("expected 0 reserved after all releases, got %d", b.Reserved())
	}
}

func TestBudgetCancellationRaceNeverLeaksOrStrandsWaiters(t *testing.T) {
	b, err := NewBudget(BudgetConfig{
		Name:     "race-budget",
		Capacity: 10,
		Fairness: FairnessFIFO,
	})
	if err != nil {
		t.Fatalf("NewBudget failed: %v", err)
	}

	for iter := 0; iter < 200; iter++ {
		holder, err := b.Acquire(context.Background(), 10)
		if err != nil {
			t.Fatalf("iter %d holder Acquire failed: %v", iter, err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)

		// Waiter A races cancellation with holder.Release().
		go func() {
			defer wg.Done()
			l, err := b.Acquire(ctx, 10)
			if err == nil && l != nil {
				l.Release()
			}
		}()

		// Waiter B waits behind Waiter A with a valid context.
		go func() {
			defer wg.Done()
			l, err := b.Acquire(context.Background(), 10)
			if err != nil {
				t.Errorf("Waiter B failed: %v", err)
				return
			}
			l.Release()
		}()

		waitUntil(t, time.Second, func() bool { return b.Stats().WaitingCallers == 2 })

		// Trigger cancellation and release concurrently.
		go cancel()
		holder.Release()

		wg.Wait()
		if b.Reserved() != 0 {
			t.Fatalf("iter %d leaked capacity: reserved=%d", iter, b.Reserved())
		}
	}
}

func TestCombinedReservationsDeadlockFreedomAndRollback(t *testing.T) {
	b1, _ := NewBudget(BudgetConfig{Name: "cpu-permits", Capacity: 4})
	b2, _ := NewBudget(BudgetConfig{Name: "mem-bytes", Capacity: 100})
	b3, _ := NewBudget(BudgetConfig{Name: "io-slots", Capacity: 2})

	// 1. Duplicate budget references are coalesced and checked against capacity.
	if _, err := TryAcquireAll(
		ReservationRequest{Budget: b1, Weight: 3},
		ReservationRequest{Budget: b1, Weight: 2},
	); !errors.Is(err, ErrWeightExceedsCapacity) {
		t.Fatalf("expected coalesced duplicate weight 3+2=5 > 4 to fail with ErrWeightExceedsCapacity, got %v", err)
	}

	// 2. Partial acquisition failure rolls back earlier budgets in the batch.
	holdB3, _ := b3.Acquire(context.Background(), 2)
	if _, err := TryAcquireAll(
		ReservationRequest{Budget: b1, Weight: 2},
		ReservationRequest{Budget: b2, Weight: 50},
		ReservationRequest{Budget: b3, Weight: 1}, // fails because b3 is full
	); !errors.Is(err, ErrInsufficientCapacity) {
		t.Fatalf("expected ErrInsufficientCapacity when b3 is full, got %v", err)
	}
	if b1.Reserved() != 0 || b2.Reserved() != 0 {
		t.Fatalf("expected b1 and b2 rollback to 0 reserved, got b1=%d b2=%d", b1.Reserved(), b2.Reserved())
	}
	holdB3.Release()

	// 3. Concurrent opposite-order AcquireAll calls never AB-BA deadlock.
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				var reqs []ReservationRequest
				if id%2 == 0 {
					reqs = []ReservationRequest{
						{Budget: b1, Weight: 1},
						{Budget: b2, Weight: 20},
						{Budget: b3, Weight: 1},
					}
				} else {
					reqs = []ReservationRequest{
						{Budget: b3, Weight: 1},
						{Budget: b2, Weight: 20},
						{Budget: b1, Weight: 1},
					}
				}
				cl, err := AcquireAll(context.Background(), reqs...)
				if err != nil {
					t.Errorf("AcquireAll failed: %v", err)
					return
				}
				runtime.Gosched()
				if !cl.Release() {
					t.Errorf("expected CombinedLease.Release() to return true")
				}
			}
		}(i)
	}
	wg.Wait()

	if b1.Reserved() != 0 || b2.Reserved() != 0 || b3.Reserved() != 0 {
		t.Fatalf("expected 0 reserved across all budgets, got b1=%d b2=%d b3=%d", b1.Reserved(), b2.Reserved(), b3.Reserved())
	}
}

func TestExecutorDirectHandoffAndBoundedQueueSemantics(t *testing.T) {
	// 1. Direct Handoff (QueueCapacity == 0)
	handoffExec, err := NewExecutor(ExecutorConfig{
		Name:          "handoff",
		MaxWorkers:    2,
		QueueCapacity: 0,
	})
	if err != nil {
		t.Fatalf("NewExecutor failed: %v", err)
	}

	blockCh := make(chan struct{})
	started := atomic.Int32{}
	for i := 0; i < 2; i++ {
		_, err := handoffExec.TrySubmit(context.Background(), func(ctx context.Context) error {
			started.Add(1)
			<-blockCh
			return nil
		})
		if err != nil {
			t.Fatalf("expected TrySubmit %d to succeed, got %v", i, err)
		}
	}
	waitUntil(t, time.Second, func() bool { return started.Load() == 2 })

	// 3rd TrySubmit must fail with ErrNoIdleWorker and NEVER execute.
	rejectedRan := atomic.Bool{}
	if _, err := handoffExec.TrySubmit(context.Background(), func(ctx context.Context) error {
		rejectedRan.Store(true)
		return nil
	}); !errors.Is(err, ErrNoIdleWorker) || !errors.Is(err, ErrOverloaded) {
		t.Fatalf("expected ErrNoIdleWorker/ErrOverloaded in direct handoff mode, got %v", err)
	}

	close(blockCh)
	rep, err := handoffExec.Shutdown(context.Background())
	if err != nil || !rep.Clean {
		t.Fatalf("Shutdown failed: rep=%+v err=%v", rep, err)
	}
	if rejectedRan.Load() {
		t.Fatalf("rejected task must never execute")
	}

	// 2. Bounded Queue (QueueCapacity == 2, MaxWorkers == 1, MaxWaiters == 1)
	qExec, err := NewExecutor(ExecutorConfig{
		Name:          "bounded-q",
		MaxWorkers:    1,
		QueueCapacity: 2,
		MaxWaiters:    1,
	})
	if err != nil {
		t.Fatalf("NewExecutor failed: %v", err)
	}

	gate := make(chan struct{})
	workerStarted := make(chan struct{})
	// Task 1 occupies the 1 worker.
	_, err = qExec.TrySubmit(context.Background(), func(ctx context.Context) error {
		close(workerStarted)
		<-gate
		return nil
	})
	if err != nil {
		t.Fatalf("Task 1 TrySubmit failed: %v", err)
	}
	<-workerStarted

	// Tasks 2 and 3 fill the QueueCapacity=2 ring buffer.
	f2, err := qExec.TrySubmit(context.Background(), func(ctx context.Context) error { return nil })
	if err != nil {
		t.Fatalf("Task 2 TrySubmit failed: %v", err)
	}
	ctx3, cancel3 := context.WithCancelCause(context.Background())
	f3, err := qExec.TrySubmit(ctx3, func(ctx context.Context) error {
		t.Errorf("Task 3 was cancelled in queue and should not execute")
		return nil
	})
	if err != nil {
		t.Fatalf("Task 3 TrySubmit failed: %v", err)
	}

	// Task 4 TrySubmit must fail with ErrQueueFull.
	if _, err := qExec.TrySubmit(context.Background(), func(ctx context.Context) error {
		t.Errorf("Rejected Task 4 must never execute")
		return nil
	}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull when ring buffer is full, got %v", err)
	}

	// Cancel Task 3 while it is still sitting in the queue!
	wantCause := errors.New("cancelled while queued")
	cancel3(wantCause)

	// Unblock Task 1 so worker processes queued tasks.
	close(gate)

	if _, err := f2.Wait(context.Background()); err != nil {
		t.Fatalf("Task 2 Wait failed: %v", err)
	}
	_, out3, _, err3 := f3.Result(context.Background())
	if out3 != OutcomeCancelled || !errors.Is(err3, wantCause) {
		t.Fatalf("expected Task 3 OutcomeCancelled with wantCause, got outcome=%v err=%v", out3, err3)
	}

	st := qExec.Stats()
	if st.CancelledInQueueTotal != 1 {
		t.Fatalf("expected CancelledInQueueTotal == 1, got %d", st.CancelledInQueueTotal)
	}
	if _, err := qExec.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestExecutorAdmissionCancellationRaceInvariant(t *testing.T) {
	budget, _ := NewBudget(BudgetConfig{Name: "shared", Capacity: 4})
	exec, err := NewExecutor(ExecutorConfig{
		Name:          "race-exec",
		MaxWorkers:    2,
		QueueCapacity: 2,
		Budget:        budget,
	})
	if err != nil {
		t.Fatalf("NewExecutor failed: %v", err)
	}

	// Verify invariant across 300 concurrent submissions with tight admission timeouts:
	// - Any submission returning err != nil NEVER executes its callback.
	// - Every callback that executes corresponds to a submission returning err == nil.
	var (
		acceptedCallbacks atomic.Int64
		illegalCallbacks  atomic.Int64
		wg                sync.WaitGroup
	)

	for i := 0; i < 300; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			admCtx, cancel := context.WithTimeout(context.Background(), time.Duration(idx%5)*100*time.Microsecond)
			defer cancel()

			var admitted atomic.Bool
			var executed atomic.Bool
			fut, err := exec.SubmitWithAdmission(admCtx, context.Background(), func(runCtx context.Context) error {
				executed.Store(true)
				time.Sleep(100 * time.Microsecond)
				return nil
			})
			if err == nil {
				admitted.Store(true)
				_, _ = fut.Wait(context.Background())
				if executed.Load() {
					acceptedCallbacks.Add(1)
				}
			} else {
				// Wait briefly and verify that a rejected task never ran or runs.
				if executed.Load() {
					illegalCallbacks.Add(1)
				}
			}
		}(i)
	}
	wg.Wait()

	rep, err := exec.Shutdown(context.Background())
	if err != nil || !rep.Clean {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if illegalCallbacks.Load() != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d rejected submissions executed!", illegalCallbacks.Load())
	}
	if budget.Reserved() != 0 {
		t.Fatalf("expected 0 reserved budget after shutdown, got %d", budget.Reserved())
	}
}

func TestExecutorNestedSubmissionsPreventSelfDeadlock(t *testing.T) {
	// 1. Default NestedPolicyInlineOnSaturation prevents N-worker pool deadlock.
	exec, err := NewExecutor(ExecutorConfig{
		Name:          "nested-inline",
		MaxWorkers:    2,
		QueueCapacity: 0,
		NestedPolicy:  NestedPolicyInlineOnSaturation,
	})
	if err != nil {
		t.Fatalf("NewExecutor failed: %v", err)
	}

	bothParentsRunning := make(chan struct{})
	var runningParents atomic.Int32
	parentTask := func(ctx context.Context) (int, error) {
		if runningParents.Add(1) == 2 {
			close(bothParentsRunning)
		}
		<-bothParentsRunning
		// Both workers are now occupied by parent tasks!
		// Submitting and awaiting a child task on the same Executor must NOT deadlock.
		childFut, err := SubmitValue(exec, ctx, func(cCtx context.Context) (int, error) {
			return 21, nil
		})
		if err != nil {
			return 0, err
		}
		v, err := childFut.Wait(ctx)
		return v * 2, err
	}

	f1, err := SubmitValue(exec, context.Background(), parentTask)
	if err != nil {
		t.Fatalf("f1 submit failed: %v", err)
	}
	f2, err := SubmitValue(exec, context.Background(), parentTask)
	if err != nil {
		t.Fatalf("f2 submit failed: %v", err)
	}

	v1, err := f1.Wait(context.Background())
	if err != nil || v1 != 42 {
		t.Fatalf("expected v1=42, got v1=%d err=%v", v1, err)
	}
	v2, err := f2.Wait(context.Background())
	if err != nil || v2 != 42 {
		t.Fatalf("expected v2=42, got v2=%d err=%v", v2, err)
	}
	if exec.Stats().InlineNestedTotal == 0 {
		t.Fatalf("expected InlineNestedTotal > 0 when saturated pool ran nested tasks inline")
	}
	_, _ = exec.Shutdown(context.Background())

	// 2. NestedPolicyRejectOnSaturation returns ErrNestedSubmissionDeadlock instead of deadlocking.
	rejectExec, _ := NewExecutor(ExecutorConfig{
		Name:          "nested-reject",
		MaxWorkers:    1,
		QueueCapacity: 0,
		NestedPolicy:  NestedPolicyRejectOnSaturation,
	})
	err = rejectExec.Exec(context.Background(), func(ctx context.Context) error {
		return rejectExec.Exec(ctx, func(cCtx context.Context) error {
			return nil
		})
	})
	if !errors.Is(err, ErrNestedSubmissionDeadlock) {
		t.Fatalf("expected ErrNestedSubmissionDeadlock under NestedPolicyRejectOnSaturation, got %v", err)
	}
	_, _ = rejectExec.Shutdown(context.Background())
}

func TestExecutorPanicPoliciesAndUncooperativeShutdown(t *testing.T) {
	budget, _ := NewBudget(BudgetConfig{Name: "uncoop-budget", Capacity: 10})
	var panicsObserved atomic.Int32

	exec, err := NewExecutor(ExecutorConfig{
		Name:          "uncoop-exec",
		MaxWorkers:    1,
		QueueCapacity: 4,
		Budget:        budget,
		PanicPolicy:   PanicRecoverAsError,
		Hooks: Hooks{
			OnPanic: func(ev TaskEvent, pErr *PanicError) {
				panicsObserved.Add(1)
			},
		},
	})
	if err != nil {
		t.Fatalf("NewExecutor failed: %v", err)
	}

	// 1. Panic recovery preserves diagnostic stack trace, releases budget, and keeps worker alive.
	pFut, err := exec.Submit(context.Background(), func(ctx context.Context) error {
		panic("boom in user callback")
	}, WithTaskName("exploding-task"), WithTaskWeight(4))
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	_, pOut, _, pErr := pFut.Result(context.Background())
	if pOut != OutcomePanicked || !errors.Is(pErr, ErrTaskPanicked) {
		t.Fatalf("expected OutcomePanicked / ErrTaskPanicked, got outcome=%v err=%v", pOut, pErr)
	}
	var typedPanic *PanicError
	if !errors.As(pErr, &typedPanic) || len(typedPanic.Stack) == 0 || typedPanic.TaskName != "exploding-task" {
		t.Fatalf("expected populated PanicError with stack trace, got %+v", typedPanic)
	}
	if budget.Reserved() != 0 {
		t.Fatalf("expected panic recovery to release budget lease (reserved=%d)", budget.Reserved())
	}
	if panicsObserved.Load() != 1 {
		t.Fatalf("expected OnPanic hook to fire once, got %d", panicsObserved.Load())
	}

	// 2. Submit an uncooperative task that ignores ctx.Done() until releaseStubborn is closed.
	stubbornStarted := make(chan struct{})
	releaseStubborn := make(chan struct{})
	_, err = exec.Submit(context.Background(), func(ctx context.Context) error {
		close(stubbornStarted)
		// Deliberately ignore ctx.Done() until releaseStubborn closes.
		<-releaseStubborn
		return ctx.Err()
	}, WithTaskName("stubborn-task"), WithTaskWeight(7))
	if err != nil {
		t.Fatalf("Submit stubborn failed: %v", err)
	}
	<-stubbornStarted

	// Also enqueue a queued task that should be cancelled when StopAndCancel is called.
	queuedFut, err := exec.Submit(context.Background(), func(ctx context.Context) error {
		return nil
	}, WithTaskWeight(2))
	if err != nil {
		t.Fatalf("Submit queued failed: %v", err)
	}

	// Call StopAndCancel with a short deadline while stubborn-task ignores cancellation.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer shortCancel()
	rep, err := exec.StopAndCancel(shortCtx)
	if !errors.Is(err, ErrShutdownTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected ErrShutdownTimeout + DeadlineExceeded, got %v", err)
	}
	if rep.Clean || rep.ActiveTasks != 1 || rep.StuckTasks != 1 {
		t.Fatalf("expected unclean report with 1 active/stuck task, got %+v", rep)
	}

	// Queued task must have been cancelled immediately and its 2-weight lease released,
	// while stubborn-task's 7-weight lease MUST STILL BE HELD because stubborn-task is still running!
	if _, qOut, _, _ := queuedFut.Result(context.Background()); qOut != OutcomeCancelled {
		t.Fatalf("expected queued task to be OutcomeCancelled, got %v", qOut)
	}
	if budget.Reserved() != 7 {
		t.Fatalf("CRITICAL: budget lease for still-running stubborn task must remain held (expected 7, got %d)", budget.Reserved())
	}

	// Now unblock stubborn-task and verify clean termination and budget release.
	close(releaseStubborn)
	cleanRep, err := exec.Shutdown(context.Background())
	if err != nil || !cleanRep.Clean || cleanRep.ActiveTasks != 0 {
		t.Fatalf("expected subsequent Shutdown to succeed cleanly once stubborn task exited: rep=%+v err=%v", cleanRep, err)
	}
	if budget.Reserved() != 0 {
		t.Fatalf("expected budget reserved=0 after stubborn task exited, got %d", budget.Reserved())
	}
}

func TestTaskGroupModesBoundedErrorsNestedAndAbandonedWait(t *testing.T) {
	// 1. CancelOnError cancels siblings and preserves FirstError.
	tg, err := NewTaskGroup(context.Background(), GroupConfig{
		Name:           "cancel-on-err",
		Mode:           CancelOnError,
		MaxConcurrency: 4,
	})
	if err != nil {
		t.Fatalf("NewTaskGroup failed: %v", err)
	}

	rootErr := errors.New("primary failure")
	siblingStarted := make(chan struct{})
	siblingCancelled := atomic.Bool{}

	_ = tg.Go(func(ctx context.Context) error {
		<-siblingStarted
		return rootErr
	})
	_ = tg.Go(func(ctx context.Context) error {
		close(siblingStarted)
		<-ctx.Done()
		siblingCancelled.Store(true)
		return context.Cause(ctx)
	})

	rep, err := tg.Wait(context.Background())
	if !errors.Is(err, rootErr) || !rep.Finished || !siblingCancelled.Load() {
		t.Fatalf("expected rootErr and sibling cancellation: rep=%+v err=%v", rep, err)
	}

	// 2. CollectAll with bounded MaxRecordedErrors and abandoned Wait vs actual completion.
	holdTask := make(chan struct{})
	taskEntered := make(chan struct{})
	cg, err := NewTaskGroup(context.Background(), GroupConfig{
		Name:              "collect-all",
		Mode:              CollectAll,
		MaxConcurrency:    4,
		MaxRecordedErrors: 3,
	})
	if err != nil {
		t.Fatalf("NewTaskGroup failed: %v", err)
	}

	for i := 0; i < 6; i++ {
		idx := i
		_ = cg.Go(func(ctx context.Context) error {
			if idx == 0 {
				close(taskEntered)
				<-holdTask
				return nil
			}
			return fmt.Errorf("err-%d", idx)
		})
	}
	<-taskEntered

	// Caller abandons Wait after 15ms while task 0 is still running.
	shortCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	abandonedRep, err := cg.Wait(shortCtx)
	if !errors.Is(err, ErrWaitAbandoned) || abandonedRep.Finished || abandonedRep.Running == 0 {
		t.Fatalf("expected ErrWaitAbandoned and Finished=false, got rep=%+v err=%v", abandonedRep, err)
	}

	// Unblock task 0 and wait again for actual termination.
	close(holdTask)
	finalRep, err := cg.Wait(context.Background())
	if err == nil || !finalRep.Finished || finalRep.Failed != 5 || len(finalRep.Errors) != 3 || finalRep.DroppedErrors != 2 {
		t.Fatalf("unexpected final CollectAll report: rep=%+v err=%v", finalRep, err)
	}

	// 3. ResultGroup[int] ordered results and MaxRetainedResults bound.
	rg, err := NewResultGroup(context.Background(), ResultGroupConfig[int]{
		GroupConfig:        GroupConfig{Name: "squares", Mode: CancelOnError, MaxConcurrency: 3},
		MaxRetainedResults: 5,
	})
	if err != nil {
		t.Fatalf("NewResultGroup failed: %v", err)
	}
	for i := 0; i < 5; i++ {
		val := i + 1
		if err := rg.Submit(context.Background(), func(ctx context.Context) (int, error) {
			// Nested submission check inside ResultGroup/TaskGroup:
			return val * val, nil
		}); err != nil {
			t.Fatalf("ResultGroup.Submit(%d) failed: %v", i, err)
		}
	}
	// 6th submission exceeds MaxRetainedResults=5 when OnResult is nil.
	if err := rg.Submit(context.Background(), func(ctx context.Context) (int, error) {
		return 36, nil
	}); !errors.Is(err, ErrResultLimitExceeded) {
		t.Fatalf("expected ErrResultLimitExceeded on 6th submission, got %v", err)
	}

	results, rgRep, err := rg.Wait(context.Background())
	if err != nil || !rgRep.Finished || len(results) != 5 {
		t.Fatalf("ResultGroup.Wait failed: len=%d rep=%+v err=%v", len(results), rgRep, err)
	}
	for i, r := range results {
		want := (i + 1) * (i + 1)
		if r.Index != i || r.Value != want {
			t.Fatalf("at %d expected index=%d val=%d, got %+v", i, i, want, r)
		}
	}
}

func TestConcurrentPipelineOrderingBackpressureEarlyExitAndSharedBudget(t *testing.T) {
	budget, _ := NewBudget(BudgetConfig{Name: "pipe-budget", Capacity: 8})

	// 1. OrderPreserveInput with out-of-order execution times and bounded MaxReorderBuffer.
	const itemCount = 40
	inputs := make([]int, itemCount)
	for i := 0; i < itemCount; i++ {
		inputs[i] = i
	}

	src := SourceFromSlice(context.Background(), inputs, 4)
	var maxObservedReorder atomic.Int64
	outCh, handle, err := RunStage(context.Background(), src, StageConfig{
		Name:             "ordered-double",
		Workers:          4,
		OutputBuffer:     2,
		Order:            OrderPreserveInput,
		MaxReorderBuffer: 6,
		Budget:           budget,
		ItemWeight:       2,
	}, func(ctx context.Context, v int) (int, error) {
		// Even items take longer than odd items to force out-of-order completion.
		if v%2 == 0 {
			time.Sleep(2 * time.Millisecond)
		}
		return v * 10, nil
	})
	if err != nil {
		t.Fatalf("RunStage failed: %v", err)
	}

	var got []int
	for item := range outCh {
		if item.Err != nil {
			t.Fatalf("unexpected item error: %v", item.Err)
		}
		curBuf := int64(handle.Stats().BufferedReorders)
		if curBuf > maxObservedReorder.Load() {
			maxObservedReorder.Store(curBuf)
		}
		got = append(got, item.Value)
	}
	if err := handle.Wait(context.Background()); err != nil {
		t.Fatalf("stage Wait failed: %v", err)
	}
	if len(got) != itemCount {
		t.Fatalf("expected %d items, got %d", itemCount, len(got))
	}
	for i, v := range got {
		if v != i*10 {
			t.Fatalf("order violation at index %d: expected %d, got %d", i, i*10, v)
		}
	}
	if maxObservedReorder.Load() > 6 {
		t.Fatalf("MaxReorderBuffer=6 exceeded: observed %d", maxObservedReorder.Load())
	}
	if budget.Reserved() != 0 {
		t.Fatalf("expected 0 reserved budget after ordered stage, got %d", budget.Reserved())
	}

	// 2. Multi-stage Pipe + FanOut + FanIn + Early Consumer Exit via CollectStream(maxItems).
	bigInputs := make([]int, 500)
	for i := range bigInputs {
		bigInputs[i] = i + 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	inStream := SourceFromSlice(ctx, bigInputs, 2)
	s1Out, h1, err := Pipe(ctx, inStream, StageConfig{
		Name:         "stage-1",
		Workers:      3,
		OutputBuffer: 2,
		Budget:       budget,
		ItemWeight:   1,
	}, func(ctx context.Context, x int) (int, error) {
		return x * 2, nil
	})
	if err != nil {
		t.Fatalf("Pipe stage 1 failed: %v", err)
	}

	branches, err := FanOut(ctx, s1Out, 2, 2)
	if err != nil {
		t.Fatalf("FanOut failed: %v", err)
	}
	b1Out, hB1, _ := Pipe(ctx, branches[0], StageConfig{Name: "branch-1", Workers: 2}, func(ctx context.Context, x int) (int, error) {
		return x + 1, nil
	})
	b2Out, hB2, _ := Pipe(ctx, branches[1], StageConfig{Name: "branch-2", Workers: 2}, func(ctx context.Context, x int) (int, error) {
		return x + 1, nil
	})
	merged, err := FanIn(ctx, 2, b1Out, b2Out)
	if err != nil {
		t.Fatalf("FanIn failed: %v", err)
	}

	// Consumer exits early after 10 items; CollectStream cancels handles and waits for clean termination.
	collected, err := CollectStream(ctx, merged, 10, h1, hB1, hB2)
	if !errors.Is(err, ErrResultLimitExceeded) || len(collected) != 10 {
		t.Fatalf("expected ErrResultLimitExceeded with 10 collected items, got len=%d err=%v", len(collected), err)
	}
	cancel()
	_ = h1.Wait(context.Background())
	_ = hB1.Wait(context.Background())
	_ = hB2.Wait(context.Background())

	if budget.Reserved() != 0 {
		t.Fatalf("expected 0 reserved budget after early pipeline exit, got %d", budget.Reserved())
	}
}

func TestRateBudgetPacingAndCancellation(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	rb, err := NewRateBudget(RateBudgetConfig{
		Name:          "api-rate",
		RatePerSecond: 100,
		Burst:         10,
		Now: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewRateBudget failed: %v", err)
	}

	if err := rb.TryAcquire(11); !errors.Is(err, ErrWeightExceedsCapacity) {
		t.Fatalf("expected ErrWeightExceedsCapacity for 11 > Burst(10), got %v", err)
	}
	if err := rb.TryAcquire(10); err != nil {
		t.Fatalf("expected initial burst of 10 to succeed, got %v", err)
	}
	if err := rb.TryAcquire(1); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited when burst exhausted, got %v", err)
	}

	// Advance clock by 50ms -> refills 5 tokens.
	nowMu.Lock()
	now = now.Add(50 * time.Millisecond)
	nowMu.Unlock()

	if err := rb.TryAcquire(5); err != nil {
		t.Fatalf("expected TryAcquire(5) after 50ms refill to succeed, got %v", err)
	}

	// Cancelled Acquire while waiting for tokens returns context error immediately.
	shortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if err := rb.Acquire(shortCtx, 5); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on unrefilled clock, got %v", err)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(500 * time.Microsecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func TestStageHandleActiveWorkersAndProcessingNanosTelemetry(t *testing.T) {
	for _, order := range []OrderPolicy{OrderUnordered, OrderPreserveInput} {
		inCh := make(chan int, 8)
		entered := make(chan struct{}, 2)
		release := make(chan struct{})

		outCh, handle, err := RunStage(context.Background(), inCh, StageConfig{
			Name:             "telemetry-stage",
			Workers:          2,
			OutputBuffer:     8,
			Order:            order,
			MaxReorderBuffer: 8,
		}, func(_ context.Context, v int) (int, error) {
			entered <- struct{}{}
			<-release
			return v * 3, nil
		})
		if err != nil {
			t.Fatalf("RunStage(order=%v) failed: %v", order, err)
		}

		inCh <- 10
		inCh <- 20
		<-entered
		<-entered

		waitUntil(t, time.Second, func() bool {
			return handle.Stats().ActiveWorkers == 2
		})

		close(release)
		close(inCh)
		var count int
		for range outCh {
			count++
		}
		if err := handle.Wait(context.Background()); err != nil {
			t.Fatalf("Wait(order=%v): %v", order, err)
		}
		st := handle.Stats()
		if count != 2 || st.InputReadTotal != 2 || st.SucceededTotal != 2 {
			t.Fatalf("order=%v unexpected counts: out=%d stats=%+v", order, count, st)
		}
		if st.ActiveWorkers != 0 {
			t.Fatalf("order=%v expected ActiveWorkers=0 after completion, got %d", order, st.ActiveWorkers)
		}
		if st.ProcessingNanos == 0 {
			t.Fatalf("order=%v expected ProcessingNanos > 0, got %d", order, st.ProcessingNanos)
		}
	}
}
