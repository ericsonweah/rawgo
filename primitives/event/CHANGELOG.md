# Changelog — `github.com/ericsonweah/rawgo/primitives/event` (`rawgo-events`)

## `v0.2.0` (2026-11-05)

### Added
- **Compile-Time Generic `Topic[T]` Descriptor**: Added `NewTopic[T](name)`, `Topic[T].Subscribe`, `Topic[T].Publish`, `Topic[T].PublishAsync`, and `PublishAsyncTyped[T]`.
- **Rich Configuration & Reporting APIs**:
  - `Dispatcher` type alias for `Bus` and `NewDispatcher(DispatcherConfig)` / `DefaultConfig()`.
  - `PublishWithReport` and `PublishAsyncWithReport` returning `PublishReport`, `SubscriberResult`, and `*AsyncReceipt` (`Wait(ctx)`, `Done()`).
  - `SubscribeWithError` returning explicit validation and capacity errors (`ErrInvalidPattern`, `ErrNilHandler`, `ErrSubscriptionLimitReached`, `ErrDispatcherClosed`).
- **Per-Subscription Concurrency & Quiescence**:
  - `SubscribeOptions{Name, Serial, MaxConcurrent, MaxPending, HandlerTimeout}`.
  - `Subscription.Wait(ctx)` and `Subscription.UnsubscribeWait(ctx)` with self-reentrancy deadlock detection (`ErrReentrantWait`).
- **Dual-Budget Backpressure & Explicit Admission Policies**:
  - Item-slot budget (`QueueCapacity`), payload byte budget (`MaxQueuedBytes`, `EstimateEventBytes`, `ByteSizer`), and per-subscriber pending quota (`MaxPending`).
  - `AdmissionReject`, `AdmissionWait`, `AdmissionDropNewest`, `AdmissionDropOldest`, and `AdmissionCoalesce`.
  - Independent partial admission (`OutcomePartial`) and all-or-nothing atomic admission (`AtomicMultiSubscriberAdmission`).
- **Structured Failure Attribution & Lifecycle Diagnostics**:
  - `*HandlerError` and `HandlerErrors(err)` preserving `SubscriptionID`, `SubscriberName`, `Pattern`, `EventName`, `Panicked`, and `Unwrap()`.
  - `Shutdown(ctx, ShutdownOptions)` and `Close(ctx, ShutdownOptions)` returning `ShutdownReport` and `*ShutdownError` with `ActiveWorkersRemaining`, `AbandonedQueuedDeliveries`, and `OccupiedSubscriptions`.
  - Dependency-free, panic/reentrancy-guarded `ObservationHooks` (`OnPublish`, `OnDeliveryStart`, `OnDeliveryComplete`) and expanded `BusStats` counters.

### Fixed & Optimized
- **Fixed One-Shot (`Once: true`) Race**: Replaced non-atomic `Once` unsubscription with an atomic `CompareAndSwap` claim so concurrent publishers can never invoke a `Once` listener more than once.
- **Fixed Silent Context Detachment in `PublishAsync`**: `PublishAsync` now propagates the caller's `ctx` directly by default (checking `ctx.Err()` both at admission and upon worker dequeue) unless `DetachContext: true` is explicitly configured.
- **Lock-Free Copy-on-Write Snapshot & Zero-Allocation Wildcard Matcher**: Replaced per-publish `RWMutex` + slice allocations and `crypto/rand` syscalls with an `atomic.Pointer[listenerSnapshot]`, zero-alloc segment wildcard scanner, pooled `dispatchCtx`, and `O(1)` ring-buffer flight recorder (7.2x faster under parallel contention; 0 allocs/op on `MatchesTopic` and no-history sync dispatch).

## `v0.1.0` (2026-11-01)
- Initial priority-ordered synchronous and bounded asynchronous `Bus` with wildcard matching, `Use` middleware, and flight recorder.
