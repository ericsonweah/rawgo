# Changelog — `rawgo-scheduler`

## `v0.1.0` (2026-11-06)

- Initial release of `github.com/ericsonweah/rawgo/primitives/scheduler` as a standalone, zero-third-party-dependency RawGo scheduling primitive.
- Added explicit domain model separating `Definition` (schedule definition), `Occurrence` (scheduled occurrence), and `Attempt` (execution attempt).
- Added support for `KindOneTimeAt`, `KindOneTimeDelay`, `KindFixedRate`, `KindFixedDelay` (measured from completion), and `KindCron` (5-field minute precision, optional 6-field second precision, `@descriptors`, `L` last day of month, `DOMDOWOr` and `DOMDOWAnd`, and impossible calendar date rejection).
- Added IANA time-zone and fixed-offset resolution with standard-library `time/tzdata` fallback, custom `RegisterTZData` support, and configurable DST transition policies (`DSTSkipForwardRunOnce`, `DSTSkipNonexistent`, `DSTRepeatFold`).
- Added controllable `Clock` / `Timer` contracts with production `RealClock` and deterministic `ManualClock` (`Advance`, `SetWallClock`, `Suspend`).
- Added overlap policies (`OverlapSkip`, `OverlapAllow`, `OverlapDefer`, `OverlapCoalesce`, and cooperative `OverlapReplace` that waits for previous handler exit).
- Added misfire policies (`MisfireSkip`, `MisfireCoalesce`, and bounded `MisfireCatchUp` with `MaxCatchUpCount` and `MaxCatchUpAge`).
- Added focused `Dispatcher` and `LeaseCoordinator` extension contracts preserving zero sibling imports.
- Added crash-safe durable persistence (`scheduler.wal` CRC32C v1 framing + atomic `.tmp` write-fsync-rename `scheduler.snapshot.json` compaction + `syscall.Flock` directory locking) with `OccurrenceUncertain` detection for interrupted executions and `StatusUnregisteredHandler` tracking.
