// Package support (rawgo-support) provides a cohesive, high-performance, zero-third-party-dependency
// foundational support toolkit for Go applications.
//
// Architectural Boundaries:
//   - rawgo-support is an independently distributable RawGo primitive (`github.com/ericsonweah/rawgo/primitives/support`).
//   - It has zero external or sibling dependencies, starts no background goroutines on import,
//     and maintains no global mutable state.
//   - Other RawGo primitives do not depend on rawgo-support; consuming applications and RawGo MVC
//     use rawgo-support directly through its public API.
//
// Core Subsystems:
//  1. Generic Collections, Set Algebra & Lazy iter.Seq Combinators (`collections.go`):
//     Set[T], Filter, Map, FilterMap, FlatMap, GroupBy, IndexBy, Partition, Chunk, Window,
//     Unique, UniqueBy, PaginateSlice, and zero-allocation iter.Seq[T] streaming combinators.
//  2. Unicode Text Case Conversion, Slugification, Masking & Dot-Path Map Navigation (`text_and_paths.go`):
//     Acronym-aware SnakeCase, KebabCase, CamelCase, PascalCase, Slugify, MaskSensitive,
//     HumanBytes/ParseHumanBytes, GetPath/SetPath/FlattenMap/UnflattenMap, and overflow-safe type coercion.
//  3. Typed Transformation Pipelines, Optional[T] & Outcome[T] (`pipeline_and_types.go`):
//     JSON-compatible Optional[T], Outcome[T], and context-aware Pipeline[T] with StageError diagnostics.
//  4. Bounded Parallel Execution, Batching, Retry & Generic Singleflight (`execution.go`):
//     Order-preserving ParallelMap[T, R] with panic recovery and early cancellation, ParallelMapSettled,
//     Batcher[T], jittered exponential-backoff Retry[T], and generic singleflight Group[K, V].
package support
