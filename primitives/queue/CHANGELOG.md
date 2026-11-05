# Changelog — `rawgo.local/primitives/queue`

> **Publication Status**: Local release candidate (`v0.2.0`, module path `rawgo.local/primitives/queue`). No remote repository push, git release tag, or public Go module proxy publication is claimed unless explicitly authorized by the workspace owner.

## `v0.2.0` — 2026-11-05

### Added
- **Active Running Job Cancellation Lifecycle**:
  - Added `StatusCancelling` and `CancelJobWithReason(ctx, jobID, reason)`.
  - Running jobs transition to `StatusCancelling` (`CancelRequestedAt`, `CancelReason`), cancel their worker execution context (`ErrJobCancelled`), and transition to `StatusCancelled` (`CancelledAt`, `CancelAcknowledged = true`) once the worker exits without retrying.
- **Dual-Level Fenced Worker & Resource Execution Leases**:
  - Added `Job.LeaseEpoch`, `Job.LeaseToken`, `Job.ResourceEpoch`, `ResourceFence`, `VerifyLease(ctx)`, `CurrentLease(ctx)`, `CurrentResourceFence(ctx)`, `VerifyJobLease`, `VerifyResourceLease`, and `ReapStaleRunningJobs(ctx, staleAfter)` (`ErrLeaseLost`).
- **Step Checkpointing & External Effect Gap Reconciliation**:
  - Added `JobStepRecord`, `RecordStep`, `IsStepCompleted`, `ExternalEffectRecord`, `BeginExternalEffect`, `CompleteExternalEffect`, `GetExternalEffect`, `StatusUncertain`, `ErrUncertainOutcome`, `RegisterReconciler`, and `ReconcileUncertainJobs`.
- **Resource-Scoped Conflict Policies & Concurrency Budgets**:
  - Added `ConflictPolicy` (`ConflictAllow`, `ConflictReject`, `ConflictSerialize`, `ConflictCancelPrevious`), `ErrConflictingJob`, `WithTenantID`, `WithResourceKey`, `WithConflictPolicy`, `WithCreatedBy`, `WithCorrelationID`, `Options.MaxConcurrentPerQueue`, and `Options.MaxConcurrentPerTenant` backed by an `O(A)` active-job index (`activeSet`).
- **Bounded Progress/Event Stream & Reconnection Replay**:
  - Added `JobEvent`, `JobEventWindow`, `JobSubscription`, `AppendLog`, `AppendJobEvent`, `JobEventsSince(jobID, afterSeq)`, `QueryJobEventsSince(jobID, afterSeq)`, `SubscribeJob`, `SubscribeJobSince(jobID, afterSeq, bufferSize)`, `Options.MaxEventsPerJob`, and `Options.MaxEventBytesPerJob`.
- **Versioned Incremental CRC32-Verified NDJSON WAL, Compaction & Storage Contract Boundaries**:
  - Added `WALFormatVersion = 1`, exclusive single-writer file lock (`<StoragePath>.lock`, `ErrStorageLocked`), group-commit batching outside `q.mu`, `CompactStorage()`, `PersistenceStats()`, `Options.CompactionThreshold`, `Options.MaxWALRecordBytes`, and `Options.StrictRejectTornTail`.
  - Added `ErrStorageSyncAmbiguous` (`FaultOpWALSyncAmbiguous`) fail-closed owner semantics when a complete WAL frame reaches disk before `Sync()` fails without reverting the written bytes, preventing dependent external side effects from starting and replaying the frame cleanly upon reopen in a fresh `Queue` instance.
  - Added `ErrRecordTooLarge` size-limit enforcement across both single WAL record appends and snapshot compaction (`compactSnapshotLocked`), preserving the valid multi-line WAL on disk if a combined snapshot exceeds `MaxWALRecordBytes` so the store always remains reopenable under the same limit.
- **Compiled & Executed Examples (`example_test.go`)**:
  - Added `ExampleNew_ordinaryBackgroundWorkflow` (ordinary background job path) and `ExampleBeginExternalEffect` (fenced external-effect path).

## `v0.1.0` — Initial Release
- Priority & delayed scheduling, named queues, generic typed jobs (`RegisterTyped`, `DispatchTyped`), chains, batches, DLQ control plane, and cron/interval task scheduler.
