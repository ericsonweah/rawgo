# Changelog — `rawgo-support` (`github.com/ericsonweah/rawgo/primitives/support`)

## `v0.2.0` (2026-11-04)

- Initial production release of `github.com/ericsonweah/rawgo/primitives/support` (`v0.2.0`) as RawGo's 30th standalone zero-dependency primitive.
- Added generic `Set[T comparable]`, eager slice/map combinators (`Filter`, `Map`, `FilterMap`, `FlatMap`, `Reduce`, `GroupBy`, `IndexBy`, `Partition`, `Unique`, `UniqueBy`, `Chunk`, `Window`, `PaginateSlice`), and zero-allocation Go 1.23+ `iter.Seq` lazy combinators (`SeqFromSlice`, `FilterSeq`, `MapSeq`, `TakeSeq`, `CollectSeq`).
- Added acronym-aware word splitting and case/slug formatting (`SplitWords`, `SnakeCase`, `ScreamingSnakeCase`, `KebabCase`, `CamelCase`, `PascalCase`, `Slugify`), UTF-8 rune-safe `TruncateRunes`, `MaskSensitive`, and `HumanBytes`.
- Added nested dot-path map access (`GetPath`, `SetPath`, `FlattenMap`, `UnflattenMap`) with `MaxNestingDepth = 32` protection and overflow-checked scalar coercion (`CoerceInt64`, `CoerceFloat64`, `CoerceBool`, `CoerceTime`).
- Added explicit `Optional[T]` (with JSON `null` marshaling/unmarshaling), `Outcome[T]`, and context-aware staged `Pipeline[T]` (`Pipe`, `When`, `Tap`, `WithFallback`, `*StageError`).
- Added bounded concurrency and execution helpers (`ParallelMap`, `ParallelMapSettled`, `ProcessBatches`, `Batcher[T]`, `Retry[T]` with cryptographic jitter, and generic singleflight `Group[K, V]`).
