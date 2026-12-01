# `rawgo-queue` (`github.com/ericsonweah/rawgo/primitives/queue`, `v0.3.0`)

`rawgo-queue` is RawGo's self-contained, zero-third-party-dependency background job queue, pull-based reservation engine, durable diamond/DAG workflow orchestrator, per-queue outbound rate pacer, and periodic cron scheduler. It uses only the Go standard library and imports zero sibling RawGo primitives or MVC packages.

---

## 1. Delivery Guarantees & Operational Contract Table

In durable mode (`Options.StoragePath != ""`), `rawgo-queue` provides an **at-least-once processing-attempt contract** for every accepted job until durable acknowledgement (`Ack` or `HandlerFunc` returning `nil` with no uncompleted external effects) or a documented terminal policy (`StatusFailed`, `StatusCancelled`, `StatusExpired`, or reconciled `StatusUncertain`).

| Lifecycle Boundary | Durable Contract (`StoragePath != ""`) | Volatile Contract (`StoragePath == ""`) |
|---|---|---|
| **Acceptance (`Enqueue`, `EnqueueBatch`)** | Returns success only after the WAL `upsert` frame (with IEEE CRC32 checksum) has been written to the OS file and `File.Sync()` (`fsync`) has succeeded. Jobs are held out of `pendingSet` until `fsync` returns. | Stored in memory immediately under `q.mu`. Lost on process exit. |
| **Uncertain Commit Boundary** | If a WAL frame reaches the OS file and `File.Sync()` fails ambiguously, `Enqueue` returns `*UncertainCommitError` wrapping `ErrStorageSyncAmbiguous` (`IsCommitUncertain(err) == true`) and marks the writer fail-closed until reopened. Producers can safely retry with the same `IdempotencyKey` or inspect `LookupByIdempotencyKey`. | N/A (`IsDefiniteRejection(err) == true` for all volatile rejections). |
| **Producer Idempotency (`IdempotencyKey`)** | Scoped to `(TenantID, Queue, IdempotencyKey)` and persisted in the WAL across completion, compaction, and restarts for `IdempotencyWindow` (default `24h`). Re-submitting the same key with an identical `(Type, PayloadVersion, Payload, Data)` SHA-256 fingerprint returns the existing `Job` idempotently; conflicting payloads fail with `ErrIdempotencyConflict`. | Enforced in memory for `IdempotencyWindow`. |
| **Active Deduplication (`DedupKey`)** | Rejects duplicate submissions with `ErrDuplicateJob` only while the existing job is active (`pending`, `running`, `cancelling`, `uncertain`); cleared upon terminal transition. | Same as durable mode, in memory. |
| **Reservation (`Reserve`, `ProcessNext`)** | Atomically transitions the job to `StatusRunning`, increments `Attempts` and monotonic `LeaseEpoch` (plus `ResourceEpoch` when `ResourceKey != ""`), assigns a cryptographic `LeaseToken` and `LeaseExpiresAt`, and `fsync`s the claim to the WAL before returning the `Reservation` or invoking the handler. | Same atomic transition in memory. |
| **Lease Renewal (`RenewLease`)** | Verifies `(JobID, LeaseEpoch, LeaseToken)` and that `LeaseExpiresAt` has not elapsed, advances `LeaseExpiresAt` and `HeartbeatAt`, and `fsync`s to the WAL. Rejects stale or superseded receipts with `ErrLeaseLost`, or `ErrJobCancelled` if cancellation was requested. | Same verification and update in memory. |
| **Acknowledgement (`Ack` / `nil` return)** | Verifies active `AttemptReceipt` (`LeaseEpoch`, `LeaseToken`, `LeaseExpiresAt`), rejects if any `ExternalEffectRecord` is still `EffectInFlight` (`ErrUncertainOutcome`), transitions to `StatusCompleted`, records `JobAttemptRecord` in `AttemptHistory`, and `fsync`s completion to the WAL. Duplicate `Ack` for the same completed `LeaseEpoch` is idempotent (`AlreadyCompleted: true`); stale `Ack` returns `ErrLeaseLost`. | Same transition in memory. |
| **Negative Ack / Failure (`Nack` / handler error)** | Verifies active lease receipt. Evaluates expiration (`ExpiresAt` -> `StatusExpired`), cooperative cancellation (`StatusCancelling` -> `StatusCancelled`), `PermanentError` / `NackOptions.Permanent` or `Attempts >= MaxAttempts` (-> `StatusFailed` DLQ), `RetryAfterError` / `DeferAttempt`, or exponential backoff with cryptographic jitter (-> `StatusPending` with updated `RunAt`). Persists via `fsync`. | Same transition in memory. |
| **External Side-Effect Crash Gap** | A worker may perform an external side effect and crash before `Ack`. Handlers must either be idempotent or bracket non-idempotent side effects with `BeginExternalEffect` and `CompleteExternalEffect`. If a crash or lease expiry occurs while an effect is `EffectInFlight`, recovery moves the job to `StatusUncertain` (never blindly re-executing) until `ReconcileUncertainJobs` resolves it. | `EffectInFlight` transitions to `StatusUncertain` on lease expiry. |
| **Cancellation (`CancelJobWithReason`)** | `StatusPending` jobs transition immediately and durably to `StatusCancelled`. `StatusRunning` jobs transition durably to `StatusCancelling` and cancel the in-process handler context with `ErrJobCancelled`. If the handler finishes work before observing cancellation, `StatusCompleted` (`CancelAcknowledged: false`) wins honestly. | Same state machine in memory. |
| **Expiry (`ExpiresAt`, `WithTTL`)** | Enqueue with past `ExpiresAt` fails immediately with `ErrJobExpired`. Pending jobs past `ExpiresAt` or failed attempts finishing at/after `ExpiresAt` transition durably to `StatusExpired`. | Same transition in memory. |
| **Ordering & Fairness** | Ready jobs (`RunAt <= now`) in non-paused queues are claimed by `Priority DESC -> RunAt ASC -> Seq ASC`. Concurrent workers, retries, and delayed jobs mean global FIFO is not claimed. Optional `PriorityFairnessQuantum` and `MaxStarvationWait` prevent high-priority floods from starving lower priorities. | Same ordering in memory. |
| **Restart Recovery (`New`)** | Replays latest compacted snapshot + subsequent WAL frames, verifying IEEE CRC32 checksums. Reconstructs `resourceEpochs` and `idempotencyIndex`. Interrupted `StatusRunning` jobs without `EffectInFlight` reset to `StatusPending`; interrupted `StatusCancelling` jobs become `StatusCancelled`; jobs with `EffectInFlight` become `StatusUncertain`. | None (volatile). |

---

## 2. Job State Machine & Fenced Ownership

```
                   +---> StatusExpired (terminal; replayable via ReplayJob / RetryJob)
                   |
[Enqueue] ---> StatusPending ---> StatusCancelled (terminal; replayable)
                   |    ^
     Reserve /     |    | Retry / Nack(retryable) / Lease Expiry (< MaxAttempts) / ReplayJob
     ProcessNext   v    |
               StatusRunning ---> StatusCompleted (terminal; final)
                   |    |
   CancelJob       |    +---> StatusFailed (terminal DLQ; replayable via ReplayJob / RetryJob)
                   v    |
           StatusCancelling -> StatusCancelled (worker exited on cancel or lease expired)
                   |
                   +---> StatusUncertain (crash/lease expiry with EffectInFlight; awaits ReconcileUncertainJobs)
```

- **Fencing vs. Preemption**: Go cannot forcibly preempt an arbitrary user goroutine. A lease expiry or `ReapExpiredLeases` / `ReapStaleRunningJobs` revokes ownership by clearing `LeaseToken` and incrementing `LeaseEpoch` (and `ResourceEpoch`) on the next reservation. Any late `Ack`, `Nack`, `RenewLease`, `RecordStep`, or `VerifyLease` from the expired attempt fails with `ErrLeaseLost`.
- **Uncooperative Handlers**: If an in-process handler ignores context cancellation or timeout, its goroutine continues to count against `MaxInFlight` capacity (`inFlightHandlers` / `UncooperativeWorkers`) until it exits, and `Shutdown(ctx)` closes the WAL and releases the file lock without compacting over active state, returning `*ShutdownTimeoutError` wrapping `ctx.Err()` and `ErrUncooperativeHandlers`.

---

## 3. Durability, Crash Model & Deployment Topology

- **Supported Topologies**:
  - **Embedded Local WAL (`Options.StoragePath != ""`)**: Single-process / single-writer embedded local filesystem store enforced via `syscall.Flock(LOCK_EX | LOCK_NB)` on `<StoragePath>.lock` plus an in-process writer registry (`ErrStorageLocked`). Network filesystems (NFS/SMB) without coherent POSIX flock/`fsync` semantics and multi-host shared-file writers are unsupported.
  - **Multi-Node / Separate-Worker Distributed Broker (`Options.Broker != nil`)**: Multiple `Queue` producer and worker instances across separate OS processes or hosts share a **`SQLBroker`** (`*database/sql.DB` with `SQLDialectQuestion` `?` or `SQLDialectDollar` `$1`) or **`KVBroker`** (`AtomicQueueKV` compare-and-swap + sets, e.g. `mvc.NewRedisQueueBroker` over Redis `WATCH`/`MULTI`/`EXEC`) with fenced `(LeaseEpoch, LeaseToken, LeaseExpiresAt)` ownership, `VerifyLease(ctx)`, producer `IdempotencyKey` + active `DedupKey` enforcement, automatic expired-lease crash recovery, and Dead-Letter Queue (`ReplayDeadLetter`) replay.
- **Process-Crash vs. Physical Power-Loss Boundary**:
  - **Process Crash (`SIGKILL` / panic / OS process exit)**: Once `File.Write` and `File.Sync` complete, data resides in the OS kernel buffer cache / disk and survives process termination (verified by subprocess `SIGKILL` tests in `operational_contracts_test.go`).
  - **Physical Power Loss**: Durability across sudden host power loss additionally depends on the underlying storage hardware and OS filesystem honoring `fsync` write-cache flush barriers and parent-directory `fsync` after atomic snapshot rename.
- **Corruption vs. Torn Tail**:
  - Any corruption, invalid JSON, unsupported version, or CRC32 mismatch in the first record or interior of the WAL fails closed with `ErrCorruptStorage`.
  - A trailing incomplete frame at EOF (without a terminating `\n`, caused by an interrupted append before `fsync`) is truncated to the last valid newline and `fsync`ed on startup unless `Options.StrictRejectTornTail: true` is configured.

---

## 4. Usage Examples

### Standalone Pull-Based Reservation (`Reserve`, `RenewLease`, `Ack`, `Nack`)

```go
q, err := queue.New(queue.Options{
	StoragePath:   "/var/lib/app/queue.wal",
	LeaseDuration: 30 * time.Second,
})
if err != nil {
	log.Fatal(err)
}
defer q.Shutdown(context.Background())

_, err = q.Enqueue(ctx, queue.Job{
	Type:           "invoice.charge",
	Queue:          "billing",
	IdempotencyKey: "charge:inv_2026_001",
	Data:           []byte(`{"invoice_id":"inv_2026_001","amount_cents":4900}`),
})

res, ok, err := q.Reserve(ctx, "billing")
if err == nil && ok {
	receipt, _ := q.RenewLease(ctx, res.Receipt, 60*time.Second)
	if _, err := q.Ack(ctx, receipt); err != nil {
		// Or q.Nack(ctx, receipt, queue.NackOptions{Reason: "gateway timeout"})
	}
}
```

### Handler-Based Workers, Typed Jobs & Deliberate Replay

```go
queue.RegisterTyped(q, "email.welcome", func(ctx context.Context, p WelcomeEmail, job queue.Job) error {
	if err := queue.VerifyLease(ctx); err != nil {
		return err
	}
	return sendEmail(ctx, p)
})

q.StartWorkers(ctx, 4)
```

### Durable Diamond/DAG Job Dependencies & Per-Queue Outbound Rate Pacing (`v0.3.0`)

- **Durable Multi-Stage DAG Workflows (`EnqueueDAG`, `DAGNodeSpec`, `Job.DependsOn`, `DependencyFailurePolicy`)**:
  - Validates referential integrity and topological acyclicity via Kahn's algorithm + 3-color DFS (`ErrDependencyCycle`, `ErrInvalidDependency`) *before* committing any job, assigns deterministic node IDs, enqueues root nodes as immediately eligible `StatusPending`, and holds downstream child nodes out of worker reservation (`BlockedByDependencies == true`) until every parent in `DependsOn` reaches `StatusCompleted`.
  - Parent `Ack` / handler completion atomically decrements unmet parent counts, unblocks ready children, persists to the CRC32 WAL / compacted snapshots, and wakes waiting workers; terminal parent failure/cancellation/expiry (`StatusFailed`, `StatusCancelled`, `StatusExpired`) transitively cascades `StatusCancelled` (`"dependency_failed:<parentID>"`) under default `DependencyFailCancel` (`"cancel"`), or unblocks compensation/cleanup children configured with `DependencyAllowFailedParent` (`"allow_failed_parent"`).
- **Per-Queue Token-Bucket Outbound Rate Pacing (`SetQueueRateLimit`, `QueueRateLimit`, `NextReadyIn`)**:
  - `q.SetQueueRateLimit("webhooks", 25.0, 5)` paces `Reserve`, `ReserveBatch`, and `ProcessNext` claims on rate-limited outbound queues without head-of-line blocking unthrottled queues, exposes exact replenishment delays via `q.NextReadyIn("webhooks")`, and wakes background workers via event-driven timers with zero busy-spin.

```go
q.SetQueueRateLimit("webhooks", 25.0, 5) // 25 dispatches/sec, burst 5

nodes, err := q.EnqueueDAG(ctx, []queue.DAGNodeSpec{
	{NodeKey: "extract", Job: queue.Job{Type: "etl.extract"}},
	{NodeKey: "transform-a", Job: queue.Job{Type: "etl.transform"}, DependsOn: []string{"extract"}},
	{NodeKey: "transform-b", Job: queue.Job{Type: "etl.transform"}, DependsOn: []string{"extract"}},
	{NodeKey: "load", Job: queue.Job{Type: "etl.load"}, DependsOn: []string{"transform-a", "transform-b"}},
	{NodeKey: "webhook", Job: queue.Job{Type: "webhook.notify", Queue: "webhooks"}, DependsOn: []string{"load"}},
})
_, _ = nodes, err
```

### MVC Composition vs. Standalone Mode

`github.com/ericsonweah/rawgo/mvc` composes `*queue.Queue` and `*queue.Scheduler` directly via their public APIs (`app.Queue`, `app.Scheduler`). In MVC mode, `mvc.New` defaults `StoragePath` to `<DataDir>/queue.json` (when `DataDir` is configured) and wires `app.Observer` into `q.SetObserver`. Semantics, WAL framing, and APIs are identical in both standalone and MVC modes.
