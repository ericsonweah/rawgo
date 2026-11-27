// Package scheduler provides RawGo's zero-dependency, self-contained scheduling
// primitive for one-time, delayed, fixed-rate, fixed-delay, and cron-style
// calendar execution with explicit overlap policies, missed-run (misfire)
// recovery, IANA time-zone and Daylight Saving Time (DST) correctness, crash-safe
// durable persistence, and bounded lifecycle management.
//
// Importing this package never starts background goroutines, opens files, or
// mutates global state. All resources are explicitly created via [New] and
// started/stopped via [Scheduler.Start] and [Scheduler.Shutdown].
//
// # Core Terminology
//
// Package scheduler distinguishes three distinct concepts:
//
//   - Schedule Definition ([Definition]): The declarative configuration of a
//     named schedule with a stable ID, schedule kind ([KindOneTimeAt],
//     [KindOneTimeDelay], [KindFixedRate], [KindFixedDelay], or [KindCron]),
//     time zone, overlap policy, misfire policy, timeout, and target handler or
//     dispatch task name.
//   - Scheduled Occurrence ([Occurrence]): A specific calendar or interval slot
//     generated from a [Definition] (or triggered manually via [Scheduler.Trigger]),
//     carrying a monotonic sequence number, nominal time, jittered scheduled time,
//     trigger source, coalesced count, and lifecycle state ([OccurrenceState]).
//   - Execution Attempt ([Attempt]): A single invocation of a [HandlerFunc] or
//     [Dispatcher] for an [Occurrence], recording start/finish timestamps,
//     scheduling lag, execution duration, and outcome ([AttemptOutcome]). An
//     occurrence normally runs in a single attempt, or up to [RetryPolicy.MaxAttempts]
//     bounded attempts when occurrence retries are configured.
//
// # Cron Dialect & Calendar Recurrence
//
// [ParseCron] parses standard 5-field POSIX/Vixie cron expressions:
//
//	minute (0-59)  hour (0-23)  day-of-month (1-31, L)  month (1-12, JAN-DEC)  day-of-week (0-7, SUN-SAT)
//
// Optional 6-field second-precision expressions (second 0-59 prepended) are
// supported via [ParseCronSeconds], [CronOptions.WithSeconds], or the "@seconds "
// prefix. Standard descriptors ("@yearly", "@annually", "@monthly", "@weekly",
// "@daily", "@midnight", "@hourly") are also supported.
//
// By default ([DOMDOWOr]), when both Day-of-Month and Day-of-Week are restricted
// (not '*' or '?'), a date matches if either field matches (standard POSIX cron
// union). Setting [DOMDOWAnd] requires both fields to match. Impossible calendar
// dates such as "0 0 31 2 *" (February 31) are rejected at parse time.
//
// # Time Zones, DST & Clock Adjustments
//
// Every schedule evaluates in its configured IANA time zone (or fixed UTC offset),
// defaulting to [Options.DefaultTimeZone] ("UTC" by default). Standard library
// embedded tzdata ("time/tzdata") is linked automatically as a fallback when OS
// zoneinfo files are absent.
//
// During Daylight Saving Time transitions:
//   - Spring-forward gaps (nonexistent local times, e.g. 02:30 during 02:00->03:00):
//     [DSTSkipForwardRunOnce] (default) coalesces and fires once at the transition
//     boundary (03:00 local); [DSTSkipNonexistent] skips nonexistent times until
//     the next valid match.
//   - Fall-back folds (repeated local times, e.g. 01:30 occurring twice):
//     [DSTSkipForwardRunOnce] and [DSTSkipNonexistent] run on the first pass only;
//     [DSTRepeatFold] runs on both passes.
//
// Elapsed-time schedules ([KindFixedRate], [KindFixedDelay], [KindOneTimeDelay])
// measure duration intervals, whereas calendar schedules ([KindCron]) evaluate
// wall-clock fields in their target [time.Location].
//
// # Overlap, Misfire & Capacity Policies
//
//   - Overlap policies ([OverlapSkip], [OverlapAllow], [OverlapDefer],
//     [OverlapCoalesce], [OverlapReplace]) govern what happens when a schedule
//     becomes due while an earlier occurrence of the same schedule is still active.
//     Under [OverlapReplace], cooperative context cancellation is requested on the
//     active attempt and the replacement waits until the previous handler actually
//     exits before starting; cancellation is never treated as proof of termination.
//   - Misfire policies ([MisfireSkip], [MisfireCoalesce], [MisfireCatchUp]) govern
//     recovery of overdue occurrences after downtime, process suspension, overload,
//     or pause.
//   - Global active executions, pending buffers, catch-up bursts, and retained
//     history are strictly bounded by [Options].
//
// # Durability, Recovery & Coordination Boundaries
//
// The scheduler operates in ephemeral in-memory mode by default, or in crash-safe
// durable mode when [Options.StorageDir] or [Options.StoragePath] is set. Durable
// mode persists schedule definitions, occurrence watermarks, and in-flight attempt
// markers using a versioned, CRC32C-verified write-ahead log and atomic snapshot
// compaction protected by an OS advisory file lock.
//
// Executions interrupted by an unclean process termination are reconstructed on
// restart as [OccurrenceUncertain] ([AttemptUncertain]) rather than silently
// assumed succeeded or blindly re-executed. Built-in overlap protection and file
// locking coordinate a single scheduler instance on a single host; multi-host
// deployments can integrate distributed leases via the [LeaseCoordinator] contract.
package scheduler
