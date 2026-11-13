# `rawgo-support` Standalone Showcase

This directory contains a standalone ordinary Go `net/http` application that consumes `github.com/ericsonweah/rawgo/primitives/support` (`v0.2.0`) directly without RawGo MVC or any third-party dependency.

## Demonstrated Capabilities

- **Generic Collections & Lazy `iter.Seq` Pipelines**: `FilterSeq`, `CollectSeq`, `PaginateSlice`, `GroupBy`, and `Set[T]` algebra (`NewSet`, `SortedValues`).
- **Acronym-Aware String Case & Formatting**: `SnakeCase`, `KebabCase`, `Slugify`, `MaskSensitive`, and `HumanBytes`.
- **Nested Map Flattening & Coercion**: `FlattenMap` and `CoerceInt64`.
- **Explicit Value Types & Pipelines**: `Optional[T]` JSON serialization and staged `Pipeline[T]` execution (`Pipe`, `When`).
- **Bounded Concurrency & Singleflight**: `ParallelMap` and `Group[K, V]`.

## Verification

```bash
cd examples/support-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
```
