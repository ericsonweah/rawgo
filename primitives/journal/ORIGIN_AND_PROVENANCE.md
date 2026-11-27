# Origin & Provenance Ledger — `rawgo-journal`

## 1. Ownership & Dependency Boundary

- **Module**: `github.com/ericsonweah/rawgo/primitives/journal` (`primitives/journal`)
- **Third-Party Dependencies**: `0` (Go 1.27 standard library only).
- **RawGo Sibling Imports**: `0` (no imports of `primitives/queue`, `primitives/store`, `mvc`, or any other RawGo module).

## 2. Provenance & Relationship to `primitives/queue`

Per `AGENTS.md` and the `rawgo-journal` engineering assignment:
- **`primitives/queue` (`github.com/ericsonweah/rawgo/primitives/queue`) does NOT depend on `github.com/ericsonweah/rawgo/primitives/journal`**.
- `primitives/queue` maintains its own self-contained NDJSON job-state WAL (`walRecord` in [`primitives/queue/queue.go`](../queue/queue.go)) and advisory file locking (`primitives/queue/flock_unix.go` / `flock_other.go`).
- `primitives/journal` implements its own independent binary segmented framing (`format_and_types.go`), write/group-commit pipeline (`journal.go`), recovery/repair engine (`recovery_and_repair.go`), reader/retention subsystem (`reader_and_retention.go`), and advisory file locking (`flock_unix.go` / `flock_other.go`).

## 3. Cross-Primitive Review Table

When maintaining advisory file locking or crash-safe atomic file replacement across standalone primitives, evaluate fixes across the following independently owned implementations:

| Concept | `primitives/journal` Location | `primitives/queue` Location | `primitives/scheduler` Location | Notes |
|---|---|---|---|---|
| Non-blocking OS advisory lock (`syscall.Flock`) | [`primitives/journal/flock_unix.go`](./flock_unix.go), [`flock_other.go`](./flock_other.go) | [`primitives/queue/flock_unix.go`](../queue/flock_unix.go), [`flock_other.go`](../queue/flock_other.go) | [`primitives/scheduler/flock_unix.go`](../scheduler/flock_unix.go), [`flock_other.go`](../scheduler/flock_other.go) | All three combine an in-process canonical directory map with `syscall.Flock(LOCK_EX\|LOCK_NB)` so leftover lock files from `SIGKILL`ed processes never block recovery. |
| Atomic metadata write-sync-rename | [`primitives/journal/recovery_and_repair.go`](./recovery_and_repair.go) (`writeManifestLocked`, `saveCheckpointsLocked`) | [`primitives/queue/queue.go`](../queue/queue.go) (`compactLocked`) | [`primitives/scheduler/persistence.go`](../scheduler/persistence.go) (`writeSnapshotLocked`) | Writes `.tmp`, calls `Sync()`, closes handle, renames over target, and syncs parent directory. |
