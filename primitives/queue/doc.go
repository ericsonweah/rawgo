// Package queue provides rawgo-queue and rawgo-jobs: a standalone, 100% zero-third-party-dependency
// durable and volatile background job queue, explicit reservation/lease engine, generic typed job
// dispatcher, workflow orchestrator (chains and batches), Dead-Letter Queue (DLQ) replay control
// plane, external-effect reconciliation engine, and periodic/cron scheduler for Go.
//
// # Architecture and Standalone Independence
//
// Package queue uses only the Go standard library. It imports no other RawGo primitive, shared
// contracts package, or MVC framework package. Importing this package starts no background goroutines,
// opens no files, and mutates no global application state. Resource ownership (single-writer file lock,
// WAL file descriptor, and worker goroutines) is started explicitly via New and StartWorkers and
// released explicitly via Shutdown.
//
// # Delivery and Durability Contract Summary
//
// In durable mode (Options.StoragePath != ""), rawgo-queue provides an explicit at-least-once
// processing-attempt contract for accepted jobs until successful acknowledgement (StatusCompleted)
// or a documented terminal policy (StatusCancelled, StatusExpired, StatusFailed in the DLQ, or
// StatusUncertain awaiting external-effect reconciliation):
//
//   - Acceptance (Enqueue / EnqueueBatch): Success means the job record, payload version, bounded
//     metadata, and any producer idempotency key state have been framed, CRC32-checksummed, written
//     to the active WAL file, and synchronized via file.Sync() before Enqueue returns.
//   - Reservation (Reserve / ProcessNext): Atomically transitions the highest-priority eligible
//     pending job to StatusRunning, increments Attempts, LeaseEpoch, and (when ResourceKey is set)
//     ResourceEpoch, issues a unique per-attempt LeaseToken and AttemptReceipt with LeaseExpiresAt,
//     and durably syncs the reservation to the WAL before returning the job to the worker.
//   - Acknowledgement (Ack / handler nil return): Verifies that the caller's AttemptReceipt
//     (JobID, Attempt, LeaseEpoch, LeaseToken) matches the active lease, transitions the job to
//     StatusCompleted, records the attempt in AttemptHistory, and durably syncs completion to the
//     WAL. Once acknowledged, ordinary crash recovery will never make the job eligible again.
//   - Negative Acknowledgement & Retries (Nack / handler error return): Verifies the active
//     AttemptReceipt. Permanent errors (PermanentError, ErrUnknownJobType, ErrUnsupportedPayloadVersion)
//     or exhausted retry budgets (Attempts >= MaxAttempts) transition durably to StatusFailed (DLQ).
//     Retryable failures schedule the next attempt at finishTime + backoff (with cryptographic jitter)
//     unless the next run would exceed Job.ExpiresAt, in which case the job transitions to StatusExpired.
//   - Visibility Leases & Renewal (RenewLease / Touch / ReapExpiredLeases / ReapStaleRunningJobs):
//     Long-running workers extend their lease via RenewLease (or Touch). If a lease expires before
//     Ack or Nack, reaping revokes LeaseToken and increments LeaseEpoch on the next reservation. Any
//     late Ack, Nack, RenewLease, RecordStep, or CompleteExternalEffect from the expired worker is
//     rejected with ErrLeaseLost.
//   - Cooperative Cancellation (CancelJob / CancelJobWithReason): Pending jobs transition immediately
//     to StatusCancelled (CancelAcknowledged=true). Running jobs transition durably to StatusCancelling,
//     signal the handler's context cause with ErrJobCancelled, and transition to StatusCancelled once
//     the handler exits. If a handler finishes work and returns nil before observing cancellation (and
//     has no in-flight external effect), completion wins honestly (StatusCompleted, CancelAcknowledged=false,
//     preserving CancelRequestedAt and CancelReason).
//   - Job Expiry (WithExpiresAt / WithTTL): Pending jobs whose ExpiresAt timestamp has passed before
//     reservation (or upon retry evaluation) transition durably to StatusExpired (ErrJobExpired) without
//     executing handler code.
//   - Ordering Scope: Selection among eligible due jobs in the same queue follows (Priority DESC,
//     RunAt ASC, Seq ASC), tempered by optional anti-starvation fairness (PriorityFairnessQuantum and
//     MaxStarvationWait). Concurrent workers, retries, delayed jobs, and per-resource serialization mean
//     global end-to-end FIFO completion order is never implied.
//   - Restart Recovery: Reopening StoragePath validates WAL/snapshot framing and CRC32 checksums,
//     repairs a torn uncommitted EOF tail frame when preceded by >= 1 valid records (unless
//     StrictRejectTornTail is enabled), fails closed with ErrCorruptStorage on interior corruption,
//     preserves terminal states (StatusCompleted, StatusFailed, StatusCancelled, StatusExpired),
//     reclaims interrupted StatusRunning jobs to StatusPending (or StatusFailed if attempts exhausted),
//     transitions interrupted StatusCancelling jobs to StatusCancelled, and transitions jobs interrupted
//     with an EffectInFlight record to StatusUncertain for deterministic reconciliation.
package queue
