# Origin & Provenance Ledger — `rawgo-scheduler`

## 1. Ownership & Dependency Boundary

- **Module**: `github.com/ericsonweah/rawgo/primitives/scheduler` (`primitives/scheduler`)
- **Third-Party Dependencies**: `0` (Go 1.27 standard library only).
- **RawGo Sibling Imports**: `0` (does not import `primitives/queue`, `primitives/journal`, `primitives/store`, `primitives/helpers`, `primitives/support`, or `mvc`).

## 2. Consolidation & Provenance

- Previously, a basic ~380-line periodic and 5-field UTC cron helper (`queue.Scheduler`, `queue.CronSchedule`, `queue.ParseCron`) lived inside [`primitives/queue/queue.go`](../queue/queue.go).
- `primitives/scheduler` (`github.com/ericsonweah/rawgo/primitives/scheduler`) consolidates and expands scheduling into a dedicated, standalone first-party primitive supporting one-time (`At`, `After`), `FixedRate`, `FixedDelay`, and 5/6-field `Cron` scheduling, IANA time zones and DST policies, misfire recovery policies, cooperative `OverlapReplace`/`OverlapDefer`/`OverlapCoalesce`, and crash-safe durable WAL/snapshot persistence.
- Backward-compatible `queue.Scheduler` and `queue.ParseCron` remain in `primitives/queue` (with zero-time and DOM/DOW fixes applied) so existing `primitives/queue` consumers do not break, while `mvc.App.Scheduler` and `examples/opsboard` now compose `github.com/ericsonweah/rawgo/primitives/scheduler` directly.

## 3. Cross-Primitive Review Table

| Concept | `primitives/scheduler` Location | Related First-Party Locations | Notes |
|---|---|---|---|
| Non-blocking OS advisory lock (`syscall.Flock`) | [`flock_unix.go`](./flock_unix.go), [`flock_other.go`](./flock_other.go) | [`primitives/journal/flock_unix.go`](../journal/flock_unix.go), [`primitives/queue/flock_unix.go`](../queue/flock_unix.go) | Combines an in-process canonical directory map with `syscall.Flock(LOCK_EX\|LOCK_NB)`. |
| Atomic `.tmp` write-fsync-rename snapshot | [`persistence.go`](./persistence.go) (`compactLocked`) | [`primitives/journal/recovery_and_repair.go`](../journal/recovery_and_repair.go), [`primitives/queue/queue.go`](../queue/queue.go) | Writes `.tmp`, calls `Sync()`, closes file, renames over target, and syncs parent directory. |
