# `rawgo-reconcile` Architecture

## 1. Per-Key State Machine (`Phase`)

Each tracked resource `Key` (`namespace/kind/name`) transitions deterministically through the following lifecycle phases under the coordinator mutex:

```
                 +---------------+
                 |   PhaseIdle   |
                 +-------+-------+
                         | Trigger()
                         v
                 +---------------+
        +------->| PhasePending  |<-------------------+
        |        +-------+-------+                    |
        |                | Worker Dequeues            | Due Timer /
        |                v                            | Prerequisite Ready /
        |        +---------------+                    | Operator Reset
        |        |  PhaseActive  |                    |
        |        +-------+-------+                    |
        |                |                            |
        |   +------------+------------+-----------+---+---+-----------+
        |   |            |            |           |       |           |
        |   v            v            v           v       v           v
   +----+--------+ +-----+-----+ +----+----+ +----+----+ ++----------+ +---------------+
   |Progressed / | | Converged | |Delayed /| |Retrying | | Uncertain | |FailedPermanent|
   |Dirty Requeue| | / Absent  | | Blocked | |(Backoff)| |(Barrier)  | | / Exhausted   |
   +-------------+ +-----------+ +---------+ +---------+ +-----------+ +---------------+
```

## 2. Single-Flight & Dirty-Bit Coalescing Protocol

`Engine` enforces strict per-key single-flight serialization within the controller instance while permitting up to `Config.MaxWorkers` concurrent attempts across distinct keys:

1. **Ready Queue Invariant**: Each `keyEntry` maintains booleans `inReady`, `inDelayed`, `active`, and `dirty`, plus a monotonic `timerEpoch`. A key appears at most once in `readyQueue` (`inReady == true`).
2. **Coalescing While Queued (`inReady == true`)**: Additional `Trigger` calls for a key already in `readyQueue` update `desiredRevision`, `incarnation`, `pendingReason`, and `coalescedCurrent` in O(1) without appending duplicate queue items.
3. **Coalescing While Active (`active == true`)**: If a `Trigger` arrives while a worker is executing `HandlerFunc` for that key, the coordinator sets `ent.dirty = true` (and `ent.dirtyForceReset = true` if a newer `DesiredRevision`, newer `Incarnation`, or `WithResetBackoff(true)` was supplied).
4. **Completion Transition (`completeAttempt`)**: Under the same coordinator lock that clears `ent.active = false`, `completeAttempt` inspects `ent.dirty`. If `ent.dirty == true`, the key is immediately re-enqueued (or paced via `MinAttemptInterval` if `consecutiveImmediate > MaxImmediateBurst`), guaranteeing that no state change notification arriving during an active attempt can ever be lost.

## 3. Single Multiplexed Delayed Timer Heap

Instead of spawning one `time.Timer` or goroutine per delayed/retrying key, `Engine` uses a single min-heap (`delayedHeap` ordered by `(dueAt, seq)`) serviced by a single `timerCoordinatorLoop` goroutine:
- Delayed items carry `timerEpoch` and `incarnation`.
- When an earlier trigger supersedes a delayed item, or when an incarnation is retired, `ent.timerEpoch++` invalidates any older heap item in O(1) without requiring linear heap scans; stale heap items are discarded lazily when popped.
- When `Config.Clock` is a `*ManualClock`, `ManualClock.Advance(d)` synchronously invokes `Engine.StepTimers()` for deterministic, sleep-free testing.

## 4. Incarnation Fencing & Deletion-Recreation Safety

To prevent an old attempt or delayed timer from mutating a newly recreated resource at the same `Key`:
- Each resource creation/lifecycle epoch is identified by `Incarnation` (e.g., resource UID).
- When `ConvergedAbsent` completes, `RetireIncarnation` is called, or a trigger arrives with a newer `Incarnation`, the old incarnation is appended to both `ent.retiredIncarnations` and the engine's bounded `retiredGlobal` ring (`<= MaxTrackedKeys` entries, up to 16 retired incarnations per key).
- If an in-flight attempt from a retired incarnation finishes and tries to return `OutcomeConverged`, `OutcomeProgressed`, or `OutcomeRecheckAfter`, `completeAttempt` fences the result into `OutcomeConflict` (`ErrIncarnationMismatch`) and sets `ent.dirty = true` so the new incarnation is assessed cleanly.

## 5. External Side-Effect Uncertainty Barrier (`EffectLedger`)

Network timeouts, context cancellation, handler panics, or process crashes during an external side effect leave the external outcome unknown:
1. Before performing a non-idempotent or state-mutating external call, the handler calls `attempt.BeginEffect(EffectIntent{Step: ..., Description: ...})`.
2. `BeginEffect` writes an `EffectStatusInFlight` record to `Config.EffectLedger` (`MemoryEffectLedger` or `FileEffectLedger`).
3. If the call succeeds, `guard.Commit(externalRef, metadata)` records `EffectStatusCommitted`. If pre-flight validation rejects the call before any mutation, `guard.AbortConfirmedAbsent(err)` records `EffectStatusAbortedAbsent`.
4. If the handler returns an error, times out, or panics without resolving the guard, `classifyResult` automatically transitions the record to `EffectStatusUncertain` and moves the key to `PhaseUncertain`.
5. On process restart, `Engine.Recover(ctx)` scans `EffectLedger`, converts any interrupted `in_flight` records to `EffectStatusUncertain`, and triggers recovery assessments.
6. Any subsequent `attempt.BeginEffect(...)` for that key fails closed with `*UncertainEffectError` (`ErrUncertainEffectPending`) until `Config.EffectVerifier`, `attempt.ResolveUncertainConfirmed`, `attempt.ResolveUncertainAbsent`, or `Engine.ResolveUncertainEffect` resolves the ambiguity.

## 6. Uncooperative Callback Safety

Go cannot preemptively kill a user goroutine stuck in an uncooperative blocking call that ignores `ctx.Done()`. `rawgo-reconcile` handles this honestly:
- `ent.active` remains `true` until the callback actually returns; the engine **never** starts a second concurrent attempt for that key and **never** spawns unbounded replacement worker goroutines.
- Once `AttemptTimeout` or cancellation is requested, `ent.isStuck(now)` reports `true` in `InspectKey()`, `ListKeys(KeyFilter{OnlyStuck: true})`, and `Stats().StuckKeys`.
- `ShutdownWithPolicy` waits up to the caller's `ctx.Done()` and returns `*ShutdownTimeoutError` (`errors.Is(err, ErrShutdownTimeout)`) listing `ShutdownReport.StuckKeys`.
