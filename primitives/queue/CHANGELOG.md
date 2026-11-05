# Changelog — `rawgo.local/primitives/queue`

## `v0.2.0` — 2026-11-05

### Added
- **Active Running Job Cancellation Lifecycle**:
  - Added `StatusCancelling` and `CancelJobWithReason(ctx, jobID, reason)`.
  - Running jobs transition to `StatusCancelling` (`CancelRequestedAt`, `CancelReason`), cancel their worker execution context (`ErrJobCancelled`), and transition to `StatusCancelled` (`CancelledAt`, `CancelAcknowledged = true`) once the worker exits without retrying.
- **Fenced Worker Execution Leases**:
  - Added `Job.LeaseEpoch`, `Job.LeaseToken`, `VerifyLease(ctx)`, `CurrentLease(ctx)`, `VerifyJobLease`, and `ReapStaleRunningJobs(ctx, staleAfter)` (`ErrLeaseLost`).
- **Step Checkpointing & External Effect Gap Reconciliation**:
  - Added `JobStepRecord`, `RecordStep`, `IsStepCompleted`, `ExternalEffectRecord`, `BeginExternalEffect`, `CompleteExternalEffect`, `GetExternalEffect`, `StatusUncertain`, `ErrUncertainOutcome`, `RegisterReconciler`, and `ReconcileUncertainJobs`.
  - Updated atomic disk persistence to call `f.Sync()` (`fsync`) prior to `os.Rename`.
- **Resource-Scoped Conflict Policies & Concurrency Budgets**:
  - Added `ConflictPolicy` (`ConflictAllow`, `ConflictReject`, `ConflictSerialize`, `ConflictCancelPrevious`), `ErrConflictingJob`, `WithTenantID`, `WithResourceKey`, `WithConflictPolicy`, `WithCreatedBy`, `WithCorrelationID`, `Options.MaxConcurrentPerQueue`, and `Options.MaxConcurrentPerTenant`.
- **Bounded Progress/Event Stream & Reconnection Replay**:
  - Added `JobEvent`, `JobSubscription`, `AppendLog`, `AppendJobEvent`, `JobEventsSince(jobID, afterSeq)`, `SubscribeJob`, and `SubscribeJobSince(jobID, afterSeq, bufferSize)`.

## `v0.1.0` — Initial Release
- Priority & delayed scheduling, named queues, generic typed jobs (`RegisterTyped`, `DispatchTyped`), chains, batches, DLQ control plane, and cron/interval task scheduler.
