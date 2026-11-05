# `rawgo.local/primitives/queue` (`rawgo-queue` & `rawgo-jobs` — `v0.2.0`)

Standalone, 100% zero-dependency background job queue, priority/delayed dispatcher, compile-time generic job engine (`rawgo-jobs`), sequential chain & fan-out/fan-in batch orchestrator, fenced operational execution & external-effect reconciliation engine, Dead-Letter Queue (`DLQ`) control plane, and cron/interval task scheduler primitive for Go.

## 5 Architectural Pillars

1. **Pillar 1 — Priority & Delayed Scheduling, Named Multi-Queues, Pause/Resume & Permanent/Deferred Errors**:
   - Priority levels (`PriorityCritical = 20`, `PriorityHigh = 10`, `PriorityDefault = 0`, `PriorityLow = -10`) with deterministic `(Priority DESC, RunAt ASC, Seq ASC)` claiming over an `O(1)` active `pendingSet`.
   - Named multi-queues (`Job.Queue`, `ProcessNextFromQueues(ctx, "critical", "default")`), per-queue and per-tenant concurrency budgets (`Options.MaxConcurrentPerQueue`, `Options.MaxConcurrentPerTenant`), and live queue control (`PauseQueue`, `ResumeQueue`).
   - Exponential backoff with cryptographic jitter (`Options.ExponentialBackoff`), `PermanentError(err)` to bypass retries immediately into DLQ, and `RetryAfterError(err, delay)` to reschedule rate-limited jobs without burning an attempt.
2. **Pillar 2 — `rawgo-jobs`: Compile-Time Generic Typed Jobs, Job Interceptor Middleware & Progress/Heartbeats**:
   - `TypedJob` interface (`JobType() string`), `RegisterTyped[T]`, `NewTypedJob[T]`, `DispatchTyped[T]`, and `DispatchStruct[T]` with functional `JobOption`s (`WithQueue`, `WithPriority`, `WithDelay`, `WithRunAt`, `WithDedupKey`, `WithMaxAttempts`, `WithTimeout`, `WithTenantID`, `WithResourceKey`, `WithConflictPolicy`, `WithCreatedBy`, `WithCorrelationID`).
   - `JobMiddleware` (`q.Use(...)`) plus built-in `WithoutOverlapping(keyFn, retryDelay)` and `RateLimitJobs(limit, window)` interceptors.
   - Live in-handler progress & heartbeat reporting via `ReportProgress(ctx, pct, message)` and `Touch(ctx)`.
3. **Pillar 3 — Workflow Orchestration: Sequential Job Chains (`JobChain`) & Fan-Out/Fan-In Job Batches (`JobBatch`)**:
   - `q.NewChain(steps...).Add(...).Dispatch(ctx)` executing steps strictly in sequence and halting downstream steps on permanent failure (`queue.chain.completed` / `queue.chain.failed`).
   - `q.NewBatch(name, jobs...).Then(...).Catch(...).Finally(...).Dispatch(ctx)` and `q.GetBatch(batchID)` tracking live `BatchState` (`TotalJobs`, `PendingJobs`, `CompletedJobs`, `FailedJobs`, `ProgressPct`, `Finished`).
4. **Pillar 4 — Dead-Letter Queue (`DLQ`) Control Plane, Replay/Cancel/Purge & Horizon-Style `QueueStats`**:
   - `q.DeadLetters()`, `q.RetryJob(ctx, jobID)`, `q.RetryAllFailed(ctx)`, `q.CancelJob(ctx, jobID)`, `q.CancelJobWithReason(ctx, jobID, reason)`, `q.PurgeCompleted(ctx, olderThan)`, and `q.Stats() QueueStats`.
   - Cron (`ParseCron`) & interval periodic `Scheduler` with `SkipIfRunning` overlap protection.
5. **Pillar 5 — Operational Lifecycle Contracts (`v0.2.0`): Active Cancellation, Fenced Leases, External Effect Reconciliation, Resource Conflict Policies & Reconnectable Event Replay**:
   - **Distinguishable Cancellation Lifecycle**: `StatusPending` jobs cancel immediately (`StatusCancelled`); `StatusRunning` jobs transition to `StatusCancelling` (`CancelRequestedAt`, `CancelReason`), actively signal the running handler's context with `ErrJobCancelled`, and transition to `StatusCancelled` (`CancelledAt`, `CancelAcknowledged = true`) only when the worker finishes cleanup without retrying.
   - **Fenced Worker Leases**: Every claim increments `Job.LeaseEpoch` and issues a cryptographic `Job.LeaseToken`. `VerifyLease(ctx)` and `q.VerifyJobLease(jobID, epoch, token)` reject stale workers (`ErrLeaseLost`) after `ReapStaleRunningJobs`.
   - **Durable Step Checkpoints & External Effect Gap Reconciliation**: `RecordStep(ctx, name, status, summary)` and `IsStepCompleted(ctx, name)` checkpoint multi-step progress. `BeginExternalEffect(ctx, key, desc, meta)` durably flushes (`fsync`) an `EffectInFlight` record *before* an external mutation, and `CompleteExternalEffect(ctx, key, externalRef, meta)` marks it `EffectCompleted` *after*. Interrupted jobs with in-flight external effects enter `StatusUncertain` and reconcile via `RegisterReconciler` + `ReconcileUncertainJobs`.
   - **Resource-Scoped Conflict Policies**: `ConflictAllow`, `ConflictReject` (`ErrConflictingJob`), `ConflictSerialize`, and `ConflictCancelPrevious` scoped by `(TenantID, ResourceKey)`.
   - **Bounded Per-Job Event Stream & Reconnection Replay**: Monotonically sequenced `JobEvent` log bounded by `Options.MaxEventsPerJob`, cursor replay via `JobEventsSince(jobID, afterSeq)`, and non-blocking live subscriptions via `SubscribeJobSince(jobID, afterSeq, bufferSize)` with slow-consumer drop counters (`DroppedCount()`).

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -run='^$' -bench=Benchmark -benchmem ./...
```
