# Changelog (`github.com/ericsonweah/rawgo/primitives/queue`)

All notable changes to `github.com/ericsonweah/rawgo/primitives/queue` are documented in this file.

## [v0.3.0] — 2026-11-16

### Added
- **Durable Multi-Stage Diamond/DAG Job Dependencies (`EnqueueDAG`, `DAGNodeSpec`, `DependsOn`, `DependencyFailurePolicy`)**: Added Kahn + DFS pre-commit cycle detection (`ErrDependencyCycle`), referential validation (`ErrInvalidDependency`), deterministic DAG job IDs, `BlockedByDependencies` / `UnmetDependencies` reservation gating persisted across CRC32 WAL replay and compacted snapshots, atomic child unblocking on parent `Ack`/completion, and transitive failure cascade (`"dependency_failed:<parentID>"` under `DependencyFailCancel` vs `DependencyAllowFailedParent`).
- **Per-Queue Token-Bucket Outbound Rate Pacing (`SetQueueRateLimit`, `GetQueueRateLimit`, `ClearQueueRateLimit`, `NextReadyIn`)**: Added non-blocking outbound rate pacing across `Reserve`, `ReserveBatch`, `ProcessNext`, and timer-driven `StartWorkers` with zero busy-spin.
- **Pull-Based Atomic Reservation & Visibility Leases**: Added `Reserve`, `ReserveBatch`, `RenewLease`, `RenewLeaseInHandler`, `Ack`, `Nack`, `ReapExpiredLeases`, `AttemptReceipt`, `Reservation`, `AckResult`, and `NackOptions` alongside existing handler-based `ProcessNext` and `StartWorkers`.
- **Producer Idempotency Keys & Uncertain Commit Reconciliation**: Added `WithIdempotencyKey`, `WithIdempotencyWindow`, `LookupByIdempotencyKey`, `DeterministicSlotIdempotencyKey`, `UncertainCommitError`, `IsCommitUncertain`, and `IsDefiniteRejection` with SHA-256 payload fingerprinting (`ErrIdempotencyConflict` on conflicting payload reuse).
- **Batch Enqueue API**: Added `EnqueueBatch` supporting `BatchAtomic` and `BatchBestEffort` modes with per-item `BatchItemOutcome` reporting.
- **Payload Versioning, Bounded Metadata & Job Expiry**: Added `WithPayloadVersion`, `RegisterSchemaVersions`, `UnknownSchemaPolicy`, `UnknownHandlerPolicy`, `WithMetadata`, `WithExpiresAt`, `WithTTL`, `StatusExpired`, `MaxPayloadBytes` (`ErrPayloadTooLarge`), `MaxMetadataEntries` (`ErrMetadataLimitExceeded`), and `MaxStorageBytes` (`ErrStorageQuotaExceeded`).
- **Deliberate Replay & Attempt Audit Trail**: Added `Job.AttemptHistory` (`[]JobAttemptRecord`), `Job.ReplayCount`, `Job.ReplayedFromJobID`, and `ReplayJob(ctx, jobID, ReplayOptions)` requiring explicit operator choices on mode (`ReplayInPlace` vs `ReplayCloneNewJob`), payload replacement, deduplication policy, and retry budget.
- **Admission Backpressure, Priority Fairness & Uncooperative Handler Accounting**: Added `AdmissionPolicy` (`AdmissionReject`, `AdmissionBlock` bounded by `MaxPendingProducers` / `ErrProducerBackpressureExceeded`), `PriorityFairnessQuantum`, `MaxStarvationWait`, `MaxInFlight`, `MaxPrefetch`, `MaxBackoff`, `JitterFraction`, and `ShutdownTimeoutError` (`ErrUncooperativeHandlers`).
- **Online Backup, Verification, Restore & Bounded Retention**: Added `Backup`, `VerifyStorageFile`, `RestoreBackup`, `PurgeTerminal`, and `Health()`.
- **Fuzz & Benchmark Suite + Standalone Showcase**: Added `fuzz_bench_test.go` (`FuzzWALRecordDecodeAndRecovery`, `FuzzJobAdmissionAndValidation`, `FuzzParseCron`) and `examples/queue-showcase`.

## [v0.2.0] — 2026-11-05

### Added
- Incremental CRC32-verified NDJSON Write-Ahead Log (`WALFormatVersion = 1`) with group-commit batching, single-writer `syscall.Flock` enforcement (`ErrStorageLocked`), torn-tail recovery (`StrictRejectTornTail`), and ambiguous post-write sync detection (`ErrStorageSyncAmbiguous`).
- Dual-level fenced leases (`LeaseEpoch`, `ResourceEpoch`, `LeaseToken`, `VerifyLease`, `VerifyResourceLease`, `ReapStaleRunningJobs`).
- Step checkpointing (`RecordStep`, `IsStepCompleted`) and external-effect crash-gap tracking (`BeginExternalEffect`, `CompleteExternalEffect`, `StatusUncertain`, `RegisterReconciler`, `ReconcileUncertainJobs`).
- Active cooperative cancellation (`CancelJobWithReason`, `StatusCancelling` -> `StatusCancelled`) and reconnectable bounded per-job event streams (`SubscribeJobSince`, `QueryJobEventsSince`).

## [v0.1.0] — 2026-11-01

### Added
- Initial priority/delayed job queue, generic typed jobs (`RegisterTyped`, `DispatchTyped`, `DispatchStruct`), middlewares (`WithoutOverlapping`, `RateLimitJobs`), sequential `JobChain`, fan-out/fan-in `JobBatch`, DLQ controls, and 5-field POSIX `ParseCron` + `Scheduler`.
