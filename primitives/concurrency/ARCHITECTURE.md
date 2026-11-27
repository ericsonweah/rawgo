# `rawgo-concurrency` — Architecture & Lifecycle Specification

## 1. Subsystem Overview

```mermaid
flowchart TD
    Caller["Caller Goroutine"] -->|"Acquire / AcquireAll"| Budget["Weighted Budget & RateBudget"]
    Caller -->|"Submit / TrySubmit"| Exec["Bounded Executor"]
    Caller -->|"Go / Submit"| Group["TaskGroup / ResultGroup[T]"]
    Caller -->|"RunStage / Pipe"| Pipe["Concurrent Pipeline Stage"]

    Exec -->|"Reserves Weight"| Budget
    Group -->|"Delegates or Reserves"| Exec
    Group -->|"Reserves Weight"| Budget
    Pipe -->|"Reserves ItemWeight"| Budget
```

## 2. Executor Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> StateRunning: NewExecutor()
    StateRunning --> StateDraining: StopAccepting() / Shutdown(ctx)
    StateRunning --> StateCancelling: Cancel() / StopAndCancel(ctx) / PanicRecoverAndStopExecutor
    StateDraining --> StateCancelling: Cancel() / StopAndCancel(ctx)
    StateDraining --> StateTerminated: Queue empty & ActiveTasks == 0
    StateCancelling --> StateTerminated: Queued tasks cancelled & ActiveTasks == 0
```

| State | New Admissions | Waiting Submitters | Queued Tasks | Active Tasks |
| :--- | :--- | :--- | :--- | :--- |
| `StateRunning` | Accepted up to `QueueCapacity` / `MaxWorkers` | Wait in FIFO `submitWaiter` list | Dequeued in FIFO order | Execute with `taskCtx` |
| `StateDraining` | Rejected (`ErrExecutorClosed`) | Woken with `ErrExecutorClosed` | Drained and executed by workers | Continue to completion |
| `StateCancelling` | Rejected (`ErrExecutorClosed`) | Woken with `ErrExecutorClosed` | Cancelled immediately without running (`CancelledInQueueTotal`) | Signaled via `runCtx` cancellation |
| `StateTerminated` | Rejected (`ErrExecutorClosed`) | None | None (`0`) | None (`0`) |

## 3. Fairness, Starvation & Head-of-Line Blocking in `Budget`

- **`FairnessFIFO` (Default)**: Waiters are served in strict arrival order. A large reservation at the head of the waiter queue prevents smaller subsequent reservations from jumping ahead, eliminating starvation of large tasks at the cost of head-of-line blocking when partial capacity is available.
- **`FairnessOpportunistic`**: Allows smaller waiters behind a blocked large head waiter to acquire residual available capacity up to `MaxHeadSkips` times (default `8`). Once the head waiter has been skipped `MaxHeadSkips` times, strict FIFO is enforced until that head waiter is granted capacity, bounding worst-case starvation while maximizing utilization.

## 4. Preventing Nested Submission Deadlocks

When a task executing on a worker of `Executor` `E` (or `TaskGroup` `G`) submits child work back to the same `E` or `G` and waits synchronously for the child work while all `MaxWorkers` / `MaxConcurrency` slots are occupied by parent tasks:
- **`NestedPolicyInlineOnSaturation` (Default)**: Detects via `executorCtxKey` / `groupCtxKey` that the caller is already an active worker of the target `Executor` / `TaskGroup`. If no idle worker or queue slot is available, the calling worker executes the child task inline on its own goroutine stack (`Stats().InlineNestedTotal`), guaranteeing forward progress without exceeding `MaxWorkers` OS threads/goroutines.
- **`NestedPolicyRejectOnSaturation`**: Returns `ErrNestedSubmissionDeadlock` immediately when saturated.
- **`NestedPolicyRejectAlways`**: Forbids all re-entrant submissions from inside the same executor/group.
