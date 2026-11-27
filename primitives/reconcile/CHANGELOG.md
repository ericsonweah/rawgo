# Changelog — `rawgo-reconcile`

All notable changes to `rawgo-reconcile` (`github.com/ericsonweah/rawgo/primitives/reconcile`) are documented in this file.

## [v0.2.0] — 2026-11-16

### Added
- **Module Version Constant**: Exposed `const Version = "0.2.0"`.
- **Durable CRC32C WAL-Backed Saga Coordinator & Out-of-Band Uncertainty Oracle Sweeper (`wal_saga_and_merkle_drift.go`)**:
  - `OpenDurableSagaCoordinator(cfg DurableSagaConfig)` supporting both durable (`StoragePath != ""`, protected by exclusive `flock` + Castagnoli CRC32C framed WAL + atomic `.tmp` snapshot compaction) and zero-filesystem in-memory (`StoragePath == ""`) modes.
  - `DurableSagaDef` & `DurableSagaStep` supporting ordered forward `Action`, LIFO reverse `Compensate`, optional `PivotStepIndex` point-of-no-return forward-retry boundary, step `IdempotencyKey`, and `InspectExternal OracleInspector`.
  - Pre-dispatch WAL barrier writing `StepStatusInFlight` + monotonic `FencingToken` (`fsync`) before invoking non-idempotent step actions; crashes or `ErrEffectUncertain` transport errors quarantine the run into `SagaStatusQuarantinedUncertain`.
  - `SweepUncertainSagas(ctx)` resolving quarantined runs via `OracleInspector` (`ResolutionConfirmedApplied` -> marks committed and resumes forward; `ResolutionConfirmedAbsent` -> marks absent and runs LIFO reverse compensation to `SagaStatusCompensated`; `ResolutionStillUncertain` -> retains quarantine with structured audit trail).
- **Hierarchical SHA-256 `MerkleDriftTree` Anti-Entropy Differ (`wal_saga_and_merkle_drift.go`)**:
  - 2-level SHA-256 Merkle radix/bucket tree (`NewMerkleDriftTree(fanout)`, `Upsert`, `UpsertDigest`, `Delete`, `RootHash`) with $O(1)$ root, group, and bucket subtree pruning in `DiffMerkleTrees(desired, observed)`.
  - `Engine.TriggerMerkleDiff(ctx, desired, observed, opts...)` triggering reconciliation exclusively for drifted, missing-in-observed, and extra-in-observed keys.

## [v0.1.0] — 2026-11-06

### Added
- **Core Reconciliation Engine (`Engine`, `Config`, `DefaultConfig`)**:
  - Per-key single-flight serialization with `dirty`-bit trigger coalescing and bounded multi-worker concurrency across distinct keys (`MaxWorkers`).
  - Single multiplexed delayed min-heap timer coordinator (`delayedHeap`) with O(1) `timerEpoch` invalidation and deterministic `ManualClock` / `StepTimers()` support.
  - Explicit reconciliation outcomes (`Converged`, `ConvergedAbsent`, `Progressed`, `RecheckAfter`, `BlockedPrerequisite`, `ConflictError`, `TransientError`, `PermanentError`, `UncertainOutcome`) and strict rejection of ambiguous `Result{}, nil` returns (`ErrUnspecifiedOutcome`).
  - Incarnation fencing (`WithTriggerIncarnation`, `WithIncarnation`, `Attempt.VerifyIncarnation`, `Engine.RetireIncarnation`) preventing stale attempts or delayed timers from mutating or reviving deleted/recreated resources.
  - Optimistic concurrency helpers (`CASCondition`, `VerifyConditions`, `Attempt.VerifyObservationFreshness`).
  - Configurable exponential backoff with symmetric jitter (`RetryPolicy`), per-revision attempt caps (`MaxAttemptsPerRevision`), and sliding-window retry budgets (`RetryBudgetConfig`).
  - Prerequisite dependency registration (`Attempt.WaitOnPrerequisite`, `WithWaitOnKey`, `Engine.NotifyPrerequisiteReady`) with automatic dependent wakeup on prerequisite convergence.
  - Bounded admission and memory controls (`MaxTrackedKeys`, `MaxPendingQueue`, `MaxDelayedQueue`, `MaxIdleKeys`, `IdleKeyTTL`) with `OverloadReject`, `OverloadBlock`, and `OverloadEvictIdle` policies.
  - Explicit shutdown policies (`ShutdownCancelInFlight`, `ShutdownDrainActive`, `ShutdownDrainPending`) with honest `StuckKeys` reporting (`*ShutdownTimeoutError`) for uncooperative callbacks.
  - Panic recovery boundaries across `HandlerFunc`, `EffectVerifier`, `Source.Run`, and `Hooks` (`PanicFailPermanent`, `PanicRetryTransient`).
- **External Side-Effect Uncertainty & Crash Recovery (`EffectLedger`)**:
  - `Attempt.BeginEffect` / `EffectGuard` (`Commit`, `AbortConfirmedAbsent`, `FailUncertain`) blocking blind replay of non-idempotent external mutations (`ErrUncertainEffectPending`).
  - `MemoryEffectLedger` and durable `FileEffectLedger` (NDJSON + CRC32-IEEE + `syscall.Flock` + atomic `.tmp` compaction + torn-tail recovery vs. interior corruption detection).
  - Pre-attempt `EffectVerifierFunc` and operator resolution API (`Engine.ResolveUncertainEffect`).
- **Drift Detection, Change Sources, and Typed Pipeline**:
  - `Source` / `ChannelSource` with disconnect tracking and automatic catch-up resynchronization on reconnect.
  - Bounded paginated `KeyEnumerator` and `Engine.RunResync` / periodic resynchronization loop.
  - Generic `TypedControllerSpec[Spec, Observed]` and `NewTypedHandler` supporting normalization, convergence checks, finalizer-aware deletion, and conditional apply.
- **Observability & Diagnostics**:
  - `InspectKey`, `ListKeys`, `Stats`, `TelemetrySummary`, `Key.RedactedHash`, and automatic secret redaction in diagnostic strings.
