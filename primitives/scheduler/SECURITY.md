# Security & Reliability Policy — `rawgo-scheduler`

## 1. Resource Bounds & Saturation Protection
- **No Unbounded Goroutines**: Concurrent handler/dispatch executions are strictly bounded by `Options.MaxActiveExecutions` (default `64`).
- **No Unbounded Queues or Memory**: Total queued occurrences across per-schedule defer buffers and the global ready queue are bounded by `Options.MaxPendingTotal` (default `256`). Retained history per schedule is bounded by `Options.MaxHistoryPerSchedule` (default `32`). Preview generation is capped at `MaxPreviewCount` (`1000`).
- **Bounded Misfire Recovery**: After extended downtime or clock jumps, `enumerateDueSlotsLocked` computes elapsed fixed-rate steps in $O(1)$ arithmetic and bounds materialized catch-up occurrences to `Definition.MaxCatchUpCount` (default `10`).

## 2. Sensitive Metadata Redaction
- `Definition.Args` keys containing `secret`, `password`, `token`, `key`, `credential`, or `auth` (case-insensitive) are automatically redacted to `"[REDACTED]"` in `Inspect()`, `List()`, and diagnostic snapshots.

## 3. Crash Safety & Cooperative Cancellation
- Durable WAL and snapshot files are created with `0600` permissions and protected against concurrent multi-process corruption by an exclusive `syscall.Flock` lock (`scheduler.lock`).
- Under `OverlapReplace` and `Shutdown`, context cancellation is cooperative: the scheduler never assumes a canceled handler has terminated until its goroutine exits. Handlers still running when `Shutdown` drain expires are explicitly marked `OccurrenceUncertain`.
