# `rawgo-concurrency` (`github.com/ericsonweah/rawgo/primitives/concurrency`)

`rawgo-concurrency` is RawGo's zero-dependency, standalone in-process concurrency primitive providing **bounded task execution, scoped task groups, composable concurrent pipelines with bounded reordering and backpressure, cooperative context cancellation, and weighted resource budgets**.

---

## 1. When Native Go Constructs Are Sufficient vs. When `rawgo-concurrency` Adds Value

- **Use native Go (`go`, `chan`, `sync.WaitGroup`) when**:
  - You have a fixed, small number of goroutines with simple lifetime and no need for weighted admission budgets, queue bounds, panic recovery, ordered concurrent stream stages, or uncooperative shutdown diagnostics.
- **Use `rawgo-concurrency` when you need**:
  - **Bounded Task Execution (`Executor`)**: Explicit limits on active worker goroutines (`MaxWorkers`), queued tasks (`QueueCapacity == 0` for direct handoff or `> 0` for a preallocated ring buffer), and waiting producers (`MaxWaiters`), without spawning one goroutine per waiting submission.
  - **Weighted Resource Budgets (`Budget`, `AcquireAll`, `RateBudget`)**: Weighted permits (e.g., logical memory bytes, tenant credits, or concurrency slots) shared across executors, task groups, and pipelines, with canonical multi-budget acquisition (`AcquireAll`) that prevents AB-BA deadlocks and rejects impossible requests (`weight > Capacity()`) immediately.
  - **Scoped Task Groups (`TaskGroup`, `ResultGroup[T]`)**: `CancelOnError` (fail-fast with cause propagation) and `CollectAll` (settled) policies, bounded error and result retention (`MaxRecordedErrors`, `MaxRetainedResults`), nested submission deadlock prevention, and a clear distinction between a caller abandoning `Wait(waitCtx)` (`ErrWaitAbandoned`) and the group actually terminating.
  - **Composable Concurrent Pipelines (`RunStage`, `Pipe`, `FanOut`, `FanIn`, `CollectStream`)**: Multi-worker stages with `OrderUnordered` or `OrderPreserveInput` (using a strictly bounded `MaxReorderBuffer` window so slow items never cause unbounded memory growth) and automatic upstream cancellation when downstream consumers exit early.

---

## 2. Quick Start (Standalone)

```go
package main

import (
	"context"
	"fmt"
	"github.com/ericsonweah/rawgo/primitives/concurrency"
)

func main() {
	ctx := context.Background()

	// 1. Create a shared weighted budget (e.g., 1024 KiB logical buffer budget).
	budget, _ := concurrency.NewBudget(concurrency.BudgetConfig{
		Name:       "tenant-buffer-kb",
		Capacity:   1024,
		MaxWaiters: 16,
		Fairness:   concurrency.FairnessFIFO,
	})

	// 2. Create a bounded Executor sharing that budget (starts 0 goroutines until work arrives).
	exec, _ := concurrency.NewExecutor(concurrency.ExecutorConfig{
		Name:          "compute-pool",
		MaxWorkers:    4,
		QueueCapacity: 8,
		Budget:        budget,
	})

	// 3. Submit a typed task reserving 256 units from the shared budget.
	fut, err := concurrency.SubmitValue(exec, ctx, func(runCtx context.Context) (int, error) {
		return 42, nil
	}, concurrency.WithTaskName("answer"), concurrency.WithTaskWeight(256))
	if err != nil {
		panic(err)
	}

	val, err := fut.Wait(ctx)
	rep, _ := exec.Shutdown(ctx)
	fmt.Printf("value=%d err=%v clean=%v reserved=%d\n", val, err, rep.Clean, budget.Reserved())
}
```

---

## 3. Core Contracts & Invariants

1. **Zero Import or Constructor Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/concurrency` or calling `NewBudget`, `NewRateBudget`, `NewExecutor`, `NewTaskGroup`, or `NewResultGroup` starts **zero** background goroutines or timers.
2. **Zero Per-Waiter Goroutines**: Callers blocked in `Budget.Acquire` or `Executor.Submit` wait on their own goroutine stack via an intrusive doubly-linked waiter queue and `select` over `ctx.Done()`.
3. **Acceptance vs. Rejection**:
   - Any submission returning a non-nil error (`ErrOverloaded`, `ErrQueueFull`, `ErrNoIdleWorker`, `ErrInsufficientCapacity`, `ErrWaiterQueueFull`, `ErrWeightExceedsCapacity`, `ErrExecutorClosed`, or `ctx.Err()`) is **guaranteed never to execute**.
   - Every accepted submission returns a `*Future[T]` that reaches a deterministic terminal `TaskOutcome` (`OutcomeSucceeded`, `OutcomeFailed`, `OutcomePanicked`, or `OutcomeCancelled`).
   - If an accepted task's execution context is cancelled while sitting in the queue, it is skipped when dequeued without invoking the user callback (`Stats().CancelledInQueueTotal`), its budget lease is released, and its `Future` resolves with `OutcomeCancelled`.
4. **Ownership of Mutable Inputs and Results**:
   - Callers retain ownership of mutable inputs until a task is submitted; once submitted, the executing task owns the input until the task completes.
   - Once a task completes and writes its result to `*Future[T]` before closing `Future.Done()`, the `Executor` zeroes its internal queue slot and retains **zero references** to the `Future`, task closure, or result. If a caller abandons `Future.Wait`, workers never block and the Go garbage collector reclaims the `Future` immediately.
5. **Budget Enforcement Boundaries**:
   - `Budget` enforces cooperative reservation weights across callers sharing that `*Budget`. Declaring byte weights bounds cooperative buffer reservations; it does not establish an OS/runtime heap limit. Limiting active worker concurrency does not establish an OS CPU quota.
6. **Honest Cooperative Shutdown**:
   - Go cannot forcibly preempt an uncooperative user callback that ignores `ctx.Done()`.
   - If `Shutdown(ctx)` or `StopAndCancel(ctx)` expires while an uncooperative callback is still running, the executor returns `*ShutdownTimeoutError` (`ErrShutdownTimeout`) with `ShutdownReport{Clean: false, ActiveTasks: N, StuckTasks: M}` and **does not release the running task's `*Budget` lease until the callback actually returns**.

---

## 4. Verification Commands

```bash
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -race -v -count=1 ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzBudgetReservations -fuzztime=3s .
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -fuzz=FuzzExecutorSubmissionsAndShutdown -fuzztime=3s .
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -benchtime=200ms .
```


## v0.2.0 Capabilities

- **Work-Stealing Fork-Join Pool (`WorkStealingPool`, `SubmitWorkStealingValue[T]`)**: Per-worker LIFO local deques paired with peer FIFO stealing and inline saturation execution (`2,600 ns/op`, `224 B/op`, `5 allocs/op`).
- **Zero-Allocation Anti-Starvation Aging Queue (`AgingPriorityQueue[T]`)**: Monotonic wait-time priority boosting (`278.9 ns/op`, `0 B/op`, `0 allocs/op`).
- **Structured Concurrency Nurseries (`RunNursery`, `Nursery`)**: Lexical child-goroutine scoping guaranteeing zero leaked goroutines on scope exit.
