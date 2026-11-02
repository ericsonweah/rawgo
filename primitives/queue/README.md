# `rawgo.local/primitives/queue` (`rawgo-queue` & `rawgo-jobs`)

Standalone, 100% zero-dependency background job queue, priority/delayed dispatcher, compile-time generic job engine (`rawgo-jobs`), sequential chain & fan-out/fan-in batch orchestrator, Dead-Letter Queue (`DLQ`) control plane, and cron/interval task scheduler primitive for Go.

## 4 Architectural Pillars

1. **Pillar 1 — Priority & Delayed Scheduling, Named Multi-Queues, Pause/Resume & Permanent/Deferred Errors**:
   - Priority levels (`PriorityCritical = 20`, `PriorityHigh = 10`, `PriorityDefault = 0`, `PriorityLow = -10`) with deterministic `(Priority DESC, RunAt ASC, Seq ASC)` claiming over an `O(1)` active `pendingSet`.
   - Named multi-queues (`Job.Queue`, `ProcessNextFromQueues(ctx, "critical", "default")`) and live queue control (`PauseQueue`, `ResumeQueue`, `IsQueuePaused`).
   - Exponential backoff with cryptographic jitter (`Options.ExponentialBackoff`), `PermanentError(err)` to bypass retries immediately into DLQ, and `RetryAfterError(err, delay)` to reschedule rate-limited jobs without burning an attempt.
2. **Pillar 2 — `rawgo-jobs`: Compile-Time Generic Typed Jobs, Job Interceptor Middleware & Progress/Heartbeats**:
   - `TypedJob` interface (`JobType() string`), `RegisterTyped[T]`, `NewTypedJob[T]`, `DispatchTyped[T]`, and `DispatchStruct[T]` with functional `JobOption`s (`WithQueue`, `WithPriority`, `WithDelay`, `WithRunAt`, `WithDedupKey`, `WithMaxAttempts`, `WithTimeout`).
   - `JobMiddleware` (`q.Use(...)`) plus built-in `WithoutOverlapping(keyFn, retryDelay)` and `RateLimitJobs(limit, window)` interceptors.
   - Live in-handler progress & heartbeat reporting via `ReportProgress(ctx, pct, message)` and `Touch(ctx)`.
3. **Pillar 3 — Workflow Orchestration: Sequential Job Chains (`JobChain`) & Fan-Out/Fan-In Job Batches (`JobBatch`)**:
   - `q.NewChain(steps...).Add(...).OnQueue(...).Dispatch(ctx)` executing steps strictly in sequence and halting downstream steps on permanent failure (`queue.chain.completed` / `queue.chain.failed`).
   - `q.NewBatch(name, jobs...).Then(...).Catch(...).Finally(...).Dispatch(ctx)` and `q.GetBatch(batchID)` tracking live `BatchState` (`TotalJobs`, `PendingJobs`, `CompletedJobs`, `FailedJobs`, `ProgressPct`, `Finished`).
4. **Pillar 4 — Dead-Letter Queue (`DLQ`) Control Plane, Replay/Cancel/Purge & Horizon-Style `QueueStats`**:
   - `q.DeadLetters()`, `q.RetryJob(ctx, jobID)`, `q.RetryAllFailed(ctx)`, `q.CancelJob(ctx, jobID)`, `q.PurgeCompleted(ctx, olderThan)`, and `q.Stats() QueueStats`.
   - Cron (`AddCron`) & interval (`Add`) periodic `Scheduler` with `SkipIfRunning` overlap protection.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -run='^$' -bench=Benchmark -benchmem ./...
```
