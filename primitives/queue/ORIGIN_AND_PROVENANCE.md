# Origin & Provenance Ledger — `rawgo-queue`

## 1. Ownership & Dependency Boundary

- **Module**: `github.com/ericsonweah/rawgo/primitives/queue` (`primitives/queue`)
- **Third-Party Dependencies**: `0` (Go 1.27 standard library only).
- **RawGo Sibling Imports**: `0` (`primitives/queue` does **not** import `github.com/ericsonweah/rawgo/primitives/journal` or any other RawGo primitive).

## 2. Relationship to `primitives/journal` and `primitives/scheduler`

- `primitives/queue` owns a private, job-lifecycle-specific NDJSON write-ahead log (`walRecord` with `op: "upsert" | "purge" | "snapshot"` in [`queue.go`](./queue.go)) tailored to `Job` state transitions (`pending`, `reserved`, `completed`, `dead`, `cancelled`) and full active-job compaction snapshots.
- General-purpose segmented binary append-and-replay logging lives in [`primitives/journal`](../journal/ORIGIN_AND_PROVENANCE.md) (`github.com/ericsonweah/rawgo/primitives/journal`).
- Standalone one-time, delayed, fixed-rate, fixed-delay, and timezone-aware cron scheduling with DST policies, overlap/misfire controls, and crash-safe WAL/snapshot persistence lives in [`primitives/scheduler`](../scheduler/ORIGIN_AND_PROVENANCE.md) (`github.com/ericsonweah/rawgo/primitives/scheduler`). `primitives/queue` retains its lightweight in-memory `queue.Scheduler` and `queue.ParseCron` for backward compatibility, with DOM/DOW union rules and active-run tracking aligned with `primitives/scheduler`.
- All three primitives independently maintain OS advisory file locking (`flock_unix.go` / `flock_other.go`) and atomic `.tmp` write-sync-rename helpers without sharing a runtime dependency. Any bug fix to `flock_unix.go`, atomic file sync/rename, or cron evaluation in any primitive should be evaluated across all copies.
