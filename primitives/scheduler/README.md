# `rawgo-scheduler` (`github.com/ericsonweah/rawgo/primitives/scheduler`) — `v0.2.0`

**`rawgo-scheduler`** (`scheduler.Version == "0.2.0"`) is RawGo's zero-third-party-dependency, self-contained scheduling primitive for Go 1.27+. It provides one-time (`KindOneTimeAt`), delayed (`KindOneTimeDelay`), fixed-rate (`KindFixedRate`), fixed-delay (`KindFixedDelay`), cron-style calendar (`KindCron`), and DAG completion-chain (`KindDependency`) scheduling with **monotonic-epoch fenced leader election (`MemoryLeaseCoordinator`, `FileLeaseCoordinator`, `FencedTaskGuard`)**, **business-day / holiday exclusion calendars (`HolidayCalendar`)**, **dependent schedule trigger chains (`TriggerAfterSuccessOf`, `RegisterDependency`)**, explicit overlap policies, missed-run (misfire) recovery, IANA time-zone and Daylight Saving Time (DST) correctness, crash-safe durable state persistence, and bounded lifecycle management.

---

## Non-Negotiable Independence & Resource Guarantees

1. **Zero External or Sibling Dependencies**: Uses only the Go 1.27 standard library (`time`, `time/tzdata`, `context`, `sync`, `crypto/rand`, `hash/crc32`, `encoding/json`, `os`, `syscall`). Zero `require` or `replace` directives in `go.mod`. Does not import `rawgo-queue`, `rawgo-journal`, `rawgo-store`, or `mvc`.
2. **No Implicit Goroutines or Global State on Import**: Importing `github.com/ericsonweah/rawgo/primitives/scheduler` starts zero background goroutines, opens zero files, and mutates zero global application state.
3. **Explicit Lifecycle**: Created via `scheduler.New(opts...)` (or `scheduler.NewScheduler()`), started via `s.Start(ctx)`, evaluated deterministically via `s.Tick(ctx, now, async)`, and drained via `s.Shutdown(ctx)`.

---

## Core Domain Terminology

`rawgo-scheduler` strictly distinguishes three concepts:

| Concept | Type | Responsibility |
|---|---|---|
| **Schedule Definition** | `scheduler.Definition` | Declarative specification of schedule `ID`, `Name`, `TaskName`, `Kind`, recurrence expression/interval, `TimeZone`, `DSTPolicy`, `OverlapPolicy`, `MisfirePolicy`, `RetryPolicy`, `Timeout`, and durability. |
| **Scheduled Occurrence** | `scheduler.Occurrence` | A specific calendar or interval slot generated from a `Definition` (or triggered manually via `s.Trigger`), with monotonic `Sequence`, `NominalTime`, jittered `ScheduledTime`, `TriggerSource`, `CoalescedCount`, and `OccurrenceState`. |
| **Execution Attempt** | `scheduler.Attempt` | A single invocation of a `HandlerFunc` or `Dispatcher` for an `Occurrence`, recording `StartedAt`, `FinishedAt`, `SchedulingLag`, `Duration`, and `AttemptOutcome` (`succeeded`, `dispatched`, `failed`, `panicked`, `canceled`, `timed_out`, `uncertain`). |

---

## Schedule Kinds & Recurrence Semantics

- **`KindOneTimeAt`**: Executes once at a specific target `RunAt time.Time`, then transitions to `StatusCompleted`.
- **`KindOneTimeDelay`**: Executes once after `Delay time.Duration` from registration (or from `RunAt` anchor), then transitions to `StatusCompleted`.
- **`KindFixedRate`**: Repeats at a fixed nominal cadence ($t_0, t_0+\Delta, t_0+2\Delta, \dots$). Handler execution duration does not drift future nominal times.
- **`KindFixedDelay`**: Repeats with `Interval` measured from the **completion** of the previous execution attempt ($t_{\text{complete}} + \Delta$).
- **`KindCron`**: Calendar recurrence evaluated in the schedule's configured IANA `TimeZone` (defaulting to `Options.DefaultTimeZone`, which defaults to `"UTC"`).

### Cron Dialect Specification

- **Standard 5-Field POSIX/Vixie Cron**: `minute (0-59)  hour (0-23)  day-of-month (1-31, L)  month (1-12, JAN-DEC)  day-of-week (0-7, SUN-SAT)`
  - Both `0` and `7` represent Sunday.
  - `L` in day-of-month matches the last calendar day of the month (`28`, `29` in leap-year February, `30`, or `31`).
  - `?` is accepted in `day-of-month` and `day-of-week` as an unrestricted wildcard synonym for `*`.
- **Optional 6-Field Second-Precision Cron**: `second (0-59)` prepended when `Definition.CronSeconds = true`, `ParseCronSeconds(expr)` is called, or the expression starts with `@seconds `.
- **Standard Descriptors**: `@yearly`, `@annually` (`0 0 1 1 *`), `@monthly` (`0 0 1 * *`), `@weekly` (`0 0 * * 0`), `@daily`, `@midnight` (`0 0 * * *`), `@hourly` (`0 * * * *`).
- **DOM / DOW Evaluation (`DOMDOWMode`)**:
  - `DOMDOWOr` (default POSIX union): If both Day-of-Month and Day-of-Week are restricted (not `*` or `?`), a date matches if **either** field matches.
  - `DOMDOWAnd` (intersection): Requires **both** Day-of-Month and Day-of-Week to match (e.g., `0 0 13 * FRI` with `DOMDOWAnd` matches Friday the 13th).
- **Validation**: Rejects malformed tokens, inverted ranges, zero/negative steps, wrong field counts, and impossible calendar combinations such as `0 0 31 2 *` (February 31) or `0 0 31 4 *` (April 31) at parse time (`ErrImpossibleCalendarDate`).

---

## Time Zones, DST & Clock Changes

- **Time-Zone Resolution**: Supports `"UTC"`, `"Z"`, fixed UTC offsets (`"UTC+05:30"`, `"-05:00"`), any IANA zone (`"America/New_York"`, `"Europe/London"`, `"Australia/Lord_Howe"`), and runtime TZif registration via `scheduler.RegisterTZData(name, tzifBytes)`. Ambiguous `"Local"` is rejected explicitly (`ErrInvalidTimeZone`).
- **Embedded TZData Fallback**: Links Go's standard-library `time/tzdata` package so IANA zones resolve even in minimal scratch containers lacking `/usr/share/zoneinfo`, while prioritizing host OS zoneinfo files when present.
- **Daylight Saving Time (`DSTPolicy`)**:
  - `DSTSkipForwardRunOnce` (default): Nonexistent local times during a spring-forward gap (e.g. `02:30` when clocks jump `02:00 -> 03:00`) coalesce and run **once** at the transition boundary (`03:00` local). Repeated local times during a fall-back fold (e.g. `01:30` occurring twice) run **once** on the first pass.
  - `DSTSkipNonexistent`: Skips nonexistent spring-forward local times entirely; runs repeated fall-back local times once on the first pass.
  - `DSTRepeatFold`: Coalesces nonexistent spring-forward times to the transition boundary and runs on **both** passes of a repeated local time during a fall-back fold.
- **Clock Adjustments & Process Suspension**:
  - Elapsed-time schedules (`KindFixedRate`, `KindFixedDelay`, `KindOneTimeDelay`) preserve their remaining interval across backward wall-clock steps (e.g. NTP adjustments).
  - Forward clock jumps and OS process suspension (e.g. `SIGSTOP` / VM sleep) evaluate overdue slots through the schedule's configured `MisfirePolicy`.
- **Timing Precision**: `rawgo-scheduler` is a soft real-time application scheduler with configurable wakeup resolution (`Options.TickResolution`, default `25ms`, plus adaptive earliest-deadline timer wakeups). It does not claim hard real-time OS kernel preemption guarantees.

---

## Overlap, Misfire & Capacity Policies

### Overlap Policies (`OverlapPolicy`)
Governs what happens when a new occurrence becomes due while an earlier execution of the **same schedule** is still active:
- **`OverlapSkip` (default)**: Skips the newly due occurrence (`OccurrenceSkippedOverlap`) and increments `SkippedOverlapCount`.
- **`OverlapAllow`**: Allows concurrent executions up to `Definition.MaxConcurrent` (and global `Options.MaxActiveExecutions`).
- **`OverlapDefer`**: Buffers due occurrences in a bounded per-schedule FIFO queue (`Definition.MaxPendingOccurrences`, default `1`) to execute sequentially after the active run completes.
- **`OverlapCoalesce`**: Merges one or more overlapping due occurrences into a single pending slot (incrementing `CoalescedCount`) that runs once immediately after the active run completes.
- **`OverlapReplace`**: Requests cooperative `context.Context` cancellation on the active attempt and stores the new occurrence as a pending replacement. **Cancellation is never assumed to mean termination**: the replacement occurrence waits until the previous handler goroutine actually exits before starting.

### Missed-Run Policies (`MisfirePolicy`)
Governs overdue slots after downtime, process suspension, overload, or pause:
- **`MisfireSkip` (default)**: Skips overdue missed slots (`SkippedMisfireCount`), runs the current slot if within `MisfireThreshold`, and advances `NextRunAt` to the next future occurrence.
- **`MisfireCoalesce`**: Coalesces all missed slots within `MaxCatchUpAge` (default `24h`) into a single recovery occurrence (`TriggerRecoveryCoalesced`) with `CoalescedCount` set to the number of coalesced slots.
- **`MisfireCatchUp`**: Replays missed slots in chronological order bounded by `MaxCatchUpCount` (default `10`) and `MaxCatchUpAge` (default `24h`).

### Interaction & Global Capacity Bounds
1. Misfire evaluation selects which due/recovery occurrences are emitted on a wakeup.
2. Each emitted occurrence is evaluated against the schedule's `OverlapPolicy`.
3. Occurrences ready to execute are checked against global `Options.MaxActiveExecutions` (default `64`) and `Options.MaxPendingTotal` (default `256`) under `AdmissionQueue` (default) or `AdmissionReject`.

---

## Honest Persistence, Recovery & Coordination Boundaries

- **Ephemeral vs Durable Mode**:
  - Default (`Options.StorageDir == ""`): Pure in-memory operation.
  - Durable (`Options.StorageDir` or `Options.StoragePath` set): Protects the directory with an exclusive OS advisory file lock (`scheduler.lock` via `syscall.Flock`), persists schedule definitions, occurrence watermarks, and in-flight execution markers to a versioned (`v1`), CRC32C-verified write-ahead log (`scheduler.wal`), and compacts state atomically via `.tmp` write-fsync-rename into `scheduler.snapshot.json`.
- **Interrupted Executions & Crash Windows**:
  - Before invoking a handler for a durable schedule, the scheduler records `walOpAttemptStart`. Upon completion, it records `walOpAttemptFinish`.
  - If the process crashes (`SIGKILL` / power loss) between `walOpAttemptStart` and `walOpAttemptFinish`, startup recovery reconstructs the interrupted run as **`OccurrenceUncertain`** (`AttemptUncertain`), increments `UncertainCount`, and lists it in `s.RecoveryReport()`. By default (`RecoverInterrupted: false`), it does not blindly re-run an interrupted handler whose external side effects may have already occurred.
  - Every `ExecutionContext` and `DispatchEnvelope` provides a deterministic `IdempotencyKey` (`sched:<scheduleID>:seq:<sequence>`) so handlers and downstream queues can deduplicate side effects.
- **Single-Host vs Fenced Multi-Node Coordination (`v0.2.0`)**:
  - Built-in overlap protection and advisory file locking coordinate **one scheduler instance on one host**.
  - Built-in **`MemoryLeaseCoordinator`**, crash-safe **`FileLeaseCoordinator`**, distributed **`KVLeaseCoordinator`** (`AtomicLeaseKV` compare-and-swap, used by `mvc.NewRedisSchedulerLeaseCoordinator` over `WATCH`/`MULTI`/`EXEC`), and relational **`SQLLeaseCoordinator`** (`*database/sql.DB`, `SQLDialectQuestion` `?` and `SQLDialectDollar` `$1`) issue leases with **strictly monotonically increasing `FencingToken` (`1, 2, 3, ...`)** across handoffs, TTL expirations, forced preemptions (`ForcePreempt`), and process restarts.
  - Active `FencingToken` values propagate automatically onto `ExecutionContext.FencingToken` and `DispatchEnvelope.FencingToken`, while **`FencedTaskGuard`** (`ValidateAndAdvance`, `WrapHandler`, `WrapDispatcher`) and `KVLeaseCoordinator.ValidateFencingToken` / `SQLLeaseCoordinator.ValidateFencingToken` permanently reject delayed dispatches from superseded/GC-paused zombie leaders with `ErrStaleFencingToken` (`token < highWaterMark`).

---

## Business-Day / Holiday Calendars & Dependent Schedule DAG Chains (`v0.2.0`)

- **Business-Day / Holiday Exclusion Calendars (`HolidayCalendar`)**:
  - Supports fixed `YYYY-MM-DD` dates (`WithFixedDates` / `AddFixedDate`), recurring annual `(Month, Day)` holidays (`WithAnnualHoliday` / `AddAnnualHoliday`), excluded `time.Weekday` sets (`ExcludeWeekdays` / `ExcludeWeekends`), and `BusinessDayPolicy` (`HolidaySkip`, `HolidayNextBusinessDay`, `HolidayPrevBusinessDay`).
  - Attachable via `s.RegisterCalendar(name, cal)` (or `Options.Calendars`) + `Definition.CalendarName`, shifting or skipping holiday occurrences cleanly in the schedule's configured IANA `TimeZone` across DST transitions.
- **DAG / Dependent Schedule Completion Chains**:
  - Schedules can declare `Definition.TriggerAfterSuccessOf` / `Definition.OnSuccessTrigger` or wire edges dynamically via `s.RegisterDependency(parentID, childID)` with full cycle detection (`ErrScheduleDependencyCycle`).
  - Whenever `parentID` completes an occurrence with `AttemptSucceeded`, dependent children fire automatically with `TriggerSource: TriggerDependencyChain` carrying parent `IdempotencyKey` lineage (`ParentScheduleID`, `ParentOccurrenceID`, `ParentIdempotencyKey`, and chained `IdempotencyKey`).

---

## Quick Verification Commands

```sh
cd primitives/scheduler
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -v -race ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench=. -benchmem ./...
```
