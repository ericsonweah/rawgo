# Changelog — `rawgo-concurrency`

## `v0.1.0` (Local Candidate — 2026-11-06)

### Added
- **Weighted Resource Budgets (`budget.go`)**:
  - `Budget` and `NewSemaphore` with `Capacity`, `MaxWaiters`, `FairnessFIFO` and starvation-bounded `FairnessOpportunistic` (`MaxHeadSkips`), immediate `ImpossibleReservationError` (`ErrWeightExceedsCapacity`) for requests exceeding total capacity, zero-goroutine waiter queuing, and cancellation race refunding.
  - `Lease` with atomic idempotent `Release()`, ownership `Transfer()`, and `Shrink(newWeight)`.
  - `AcquireAll` and `TryAcquireAll` with canonical budget-ID ordering to prevent AB-BA deadlocks across multi-budget reservations, duplicate budget coalescing, and overflow validation (`ErrArithmeticOverflow`).
  - `RateBudget` token-bucket rate limiter distinct from active concurrency and queue capacity.
- **Bounded Task Execution (`executor.go`)**:
  - `Executor` supporting `QueueCapacity == 0` (direct worker handoff) and `QueueCapacity > 0` (bounded circular buffer), `MaxWorkers`, `MaxWaiters`, shared `Budget` integration, `TrySubmit` / `Submit` / `SubmitWithAdmission` / `TrySubmitValue[T]` / `SubmitValue[T]` / `SubmitValueWithAdmission[T]`, `Future[T]` with non-blocking completion for abandoned waiters, nested submission deadlock prevention (`NestedPolicyInlineOnSaturation`, `NestedPolicyRejectOnSaturation`, `NestedPolicyRejectAlways`), boundary panic recovery (`*PanicError`), and honest cooperative shutdown (`Shutdown`, `StopAndCancel`, `*ShutdownTimeoutError`).
- **Scoped Task Groups (`group.go`)**:
  - `TaskGroup` and `ResultGroup[T]` with `CancelOnError` and `CollectAll` failure policies, `MaxConcurrency`, bounded `MaxRecordedErrors` and `MaxRetainedResults` (plus `StreamOnly` with `OnResult`), and explicit separation between caller wait abandonment (`ErrWaitAbandoned`) and group completion.
- **Concurrent Pipelines (`pipeline.go`)**:
  - `RunStage`, `Pipe`, `SourceFromSlice`, `FanOut`, `FanIn`, and `CollectStream` with `OrderUnordered` and `OrderPreserveInput` (bounded `MaxReorderBuffer` window enforcing upstream backpressure), `StageHandle` early cancellation, and explicit output-channel ownership.


## `v0.2.0` (2026-11-16)

### Added
- `WorkStealingPool` & `SubmitWorkStealingValue[T]` (`workstealing_nursery_and_aging.go`): per-worker LIFO local deques, peer FIFO stealing, and nested fork-join saturation safety (`2,600 ns/op`, `224 B/op`, `5 allocs/op`).
- `AgingPriorityQueue[T]`: zero-allocation wait-time priority boosting (`278.9 ns/op`, `0 B/op`, `0 allocs/op`).
- `RunNursery` & `Nursery`: lexically scoped structured concurrency guaranteeing zero leaked child goroutines.
