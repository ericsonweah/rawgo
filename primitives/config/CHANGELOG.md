# Changelog (`rawgo-config`)

All notable changes to `rawgo-config` are documented in this file.

## [v0.2.0] — Candidate (Local Pre-Publication)

### Added
- **Lock-Free Immutable Snapshot Core**: Replaced read-path `sync.RWMutex` + write-locking `Secret()` with `atomic.Pointer[Snapshot]` (`cfg.Snapshot()`), delivering point-in-time read consistency and `0 B/op, 0 allocs/op` steady-state lookups.
- **Rich Configuration Sources (`LoadSources`)**: Added `Source` interface, `Defaults`, `FlatDefaults`, `StructDefaults`, `MapSource`, `FlatMapSource`, `JSONFile`, `JSONBytes`, `JSONReader`, `JSONFS` (`io/fs.FS`), `Env` (with `WithEnvAllowlist`, `WithEnvKeyMapper`, `WithEnviron`), `FlagSet` (`*flag.FlagSet` visiting only explicitly set CLI flags by default), and `CustomSource`.
- **Hierarchical Configuration & Merge Strategies**: Added canonical dot-path <-> flat-key dual indexing, `EscapePathSegment` (`\.` literal dot escaping), automatic underscore-vs-dot collision disambiguation, `Sub(prefix)` live-reload-aware views, `Children(prefix)`, `MapMergeDeep`/`MapMergeReplace`, `SliceReplace`/`SliceAppend`, and `StrictHierarchy` (`*ConflictError`).
- **Typed Accessors & Reflection Struct Decoder**: Added `Lookup`, `Has`, `IsNull`, `IsSensitive`, `Int64`, `Uint64`, `Float64`, `Require*` accessors, `StringSlice` (fixing embedded-comma array preservation), `IntSlice`, `Float64Slice`, `DurationSlice`, `StringMap`, generic `GetTyped[T]`, and reflection-cached `Unmarshal` / `UnmarshalKey` / `Decode[T]` supporting nested structs, pointers, slices, maps, `SecretValue`, `time.Duration`, `time.Time`, `encoding.TextUnmarshaler`, and `WithErrorUnused()`.
- **Enterprise Validation & Taint-Propagating Interpolation**: Added `Schema`, `CrossValidator`, `RequiredIf`, `Environments`, `TypeFloat`, `TypeURL`, `TypeHostPort`, `TypeStrings`, numeric/duration/length/regex constraints, structured `ValidationIssue` diagnostics, and `${key:-default}` interpolation with cycle detection and automatic sensitivity taint propagation.
- **Dynamic Atomic Reload & Bounded File Watching**: Added `Reload(ctx)`, `Replace(ctx, sources...)` (preserving the last valid snapshot on source or validation failure), `OnChange` subscriptions, `Watch(ctx, interval, onError)`, and deterministic `Close()`.

### Fixed
- Eliminated the `c.mu.Lock()` write-lock contention bottleneck inside `Config.Secret(key)` that previously serialized concurrent readers.
- Fixed JSON array element boundary corruption when array items contained commas (`["a,b", "c"]`).
- Preserved exact 64-bit integer precision (`> 2^53`) when decoding large JSON integer literals.
- Enforced `DefaultMaxFileBytes` (`4 MiB`) and regular-file checks across file loaders.

### Compatibility
- 100% source- and behavior-compatible with `v0.1.0` (`New`, `Load`, `LoaderFunc`, `WithDefaults`, `WithMap`, `WithEnv`, `WithDotEnvFile`, `ParseDotEnv`, `WithJSONFile`, `Config` scalar methods, `Rule`, `Validate`, `SecretValue`, `RedactedSnapshot`).

## [v0.1.0] — Initial Baseline

- Initial flat string map loader (`Load`, `WithDefaults`, `WithEnv`, `WithDotEnvFile`, `WithJSONFile`), `SecretValue`, basic `Rule` validation, and `RedactedSnapshot`.


## `v0.2.0` (2026-11-16)

### Added
- `DiffSnapshots` (`live_diff_rollback_and_typed_view.go`): deterministic secret-redacting structural snapshot diffs.
- `GuardedReloader`: pre-activation `AdmissionHook` gating, prefix-filtered `SubscribePrefix`, and bounded atomic `Rollback()`.
- `LiveStruct[T]`: lock-free `atomic.Pointer` hot-path typed struct view (`6.34 ns/op`, `0 B/op`, `0 allocs/op`).
