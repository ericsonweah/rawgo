# Architecture — `rawgo-scheduler`

## 1. Subsystem Boundaries

| Component | File | Responsibility |
|---|---|---|
| **Domain Contracts & Policies** | [`types.go`](./types.go) | Defines `Definition`, `Occurrence`, `Attempt`, `ExecutionContext`, `DispatchEnvelope`, `Dispatcher`, `LeaseCoordinator`, `ScheduleInfo`, `Metrics`, and error sentinels. |
| **Controllable Clock & Timers** | [`clock.go`](./clock.go) | Defines `Clock` and `Timer` interfaces, production `RealClock`, and deterministic `ManualClock` (`Advance`, `SetWallClock`, `Suspend`). |
| **Cron & Time-Zone Engine** | [`cron.go`](./cron.go) | Implements 5-field and 6-field cron parsing, calendar satisfiability validation, `DOMDOWOr`/`DOMDOWAnd`, IANA/fixed-offset resolution with embedded `time/tzdata` fallback, and DST spring-forward gap & fall-back fold evaluation. |
| **Scheduler Core & Lifecycle** | [`scheduler.go`](./scheduler.go) | Manages schedule registry, adaptive timer loop, misfire recovery, overlap state machines (`Skip`, `Allow`, `Defer`, `Coalesce`, cooperative `Replace`), bounded concurrency, retries, panic recovery, and graceful drain. |
| **Durable WAL & Snapshot Store** | [`persistence.go`](./persistence.go), [`flock_unix.go`](./flock_unix.go), [`flock_other.go`](./flock_other.go) | Implements versioned (`v1`) CRC32C-checksummed WAL append/replay, torn-tail repair, atomic `.tmp` write-fsync-rename snapshot compaction, and `OccurrenceUncertain` crash reconciliation. |

## 2. Separation of Concerns Across RawGo Primitives

- **`rawgo-scheduler` (`primitives/scheduler`)**: Determines **when** work is due, enforces calendar/DST/misfire/overlap rules, and either runs handlers directly within bounded concurrency or emits a `DispatchEnvelope` via `Dispatcher`.
- **`rawgo-queue` (`primitives/queue`)**: Owns durable background job queuing, worker pool leases, multi-attempt job retries, job chains/batches, and dead-letter queues. Consuming applications or `mvc` connect `rawgo-scheduler` to `rawgo-queue` via `scheduler.Dispatcher` without coupling the two primitives.
- **`rawgo-pm` (`primitives/pm`)**: Owns OS child process lifecycle, signals, and daemon supervision.
