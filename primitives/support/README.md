# `rawgo-support` (`github.com/ericsonweah/rawgo/primitives/support` `v0.2.0`)

**`rawgo-support`** is RawGo's zero-dependency, generic foundational support toolkit for Go 1.23+ applications. It extends the Go standard library (`slices`, `maps`, `iter`, `strings`, `unicode`) with allocation-conscious generic collections, lazy `iter.Seq` combinators, acronym-aware string case and slug transformations, nested dot-path map inspection and overflow-checked type coercion, explicit `Optional[T]` / `Outcome[T]` value wrappers, context-aware `Pipeline[T]` orchestration, and bounded concurrent execution (`ParallelMap`, `Batcher[T]`, `Retry[T]`, and generic singleflight `Group[K, V]`).

---

## 1. Architectural Identity & Non-Goals

- **100% Zero Third-Party Dependencies**: Built exclusively with the Go standard library (`context`, `crypto/rand`, `encoding/binary`, `encoding/json`, `errors`, `fmt`, `iter`, `maps`, `math`, `slices`, `strconv`, `strings`, `sync`, `time`, `unicode`, `unicode/utf8`).
- **Complete Standalone Independence**: `go.mod` contains zero `require` or `replace` directives. `rawgo-support` imports no other RawGo primitive, and no other RawGo primitive imports `rawgo-support`.
- **Extends Rather Than Duplicates Go Standard Library**:
  - Uses Go generics (`[T any]`, `[K comparable]`) and Go 1.23+ `iter.Seq[T]` everywhere instead of `any`/reflection on hot paths.
  - Does not duplicate `primitives/config`, `primitives/validation`, `primitives/cache`, `primitives/queue`, or `primitives/security`.

---

## 2. Core Capabilities

### Generic Collections & Lazy `iter.Seq` Combinators (`collections.go`)
- **`Set[T comparable]`**: `NewSet`, `Add`, `Remove`, `Has`, `Len`, `Clone`, `Values`, `SortedValues`, `Union`, `Intersect`, `Difference`, `SymmetricDifference`, `IsSubset`, and `Equal`.
- **Eager Slice & Map Combinators**: `Filter`, `Map`, `FilterMap`, `FlatMap`, `Reduce`, `GroupBy`, `IndexBy`, `Partition`, `Unique`, `UniqueBy`, `Chunk`, `Window`, and `PaginateSlice` (returning `Page[T]`).
- **Zero-Allocation Lazy `iter.Seq` Combinators**: `SeqFromSlice`, `FilterSeq`, `MapSeq`, `TakeSeq`, and `CollectSeq`.

### Acronym-Aware String Case, Masking & Dot-Path Map Coercion (`text_and_paths.go`)
- **Acronym-Aware Word & Case Transformations**: `SplitWords` (splits `"HTTPGatewayRouterV2"` into `["HTTP", "Gateway", "Router", "V2"]`), `SnakeCase`, `ScreamingSnakeCase`, `KebabCase`, `CamelCase`, `PascalCase`, and URL-safe `Slugify`.
- **Safe Display & Masking**: UTF-8 rune-safe `TruncateRunes`, secret-preserving `MaskSensitive`, and IEC binary `HumanBytes`.
- **Nested Map Dot-Path & Overflow-Checked Coercion**: `GetPath`, `SetPath`, `FlattenMap`, `UnflattenMap`, `CoerceInt64` (with `uint64 > math.MaxInt64` and float precision loss guards), `CoerceFloat64`, `CoerceBool`, and `CoerceTime`.

### Explicit Value Wrappers & Staged `Pipeline[T]` (`pipeline_and_types.go`)
- **`Optional[T]`**: `Some`, `None`, `FromPtr`, `IsPresent`, `Get`, `OrElse`, `Ptr`, `MapOptional`, plus `json.Marshaler` and `json.Unmarshaler` (`None` marshals to `null`).
- **`Outcome[T]`**: `Ok`, `Err`, `Unwrap`, `ValueOr`.
- **`Pipeline[T]`**: Context-aware staged execution with `Pipe`, conditional `When`, observational `Tap`, `WithFallback`, and structured `*StageError` wrapping.

### Bounded Concurrency, Batching, Retries & Singleflight (`execution.go`)
- **`ParallelMap` & `ParallelMapSettled`**: Bounded worker-pool fan-out preserving input index order, cancelling early on first error or context cancellation, and recovering worker panics into `*PanicError`.
- **`ProcessBatches` & `Batcher[T]`**: Size- and interval-bounded micro-batching without background goroutines on package import.
- **`Retry[T]`**: Context-aware exponential backoff with cryptographic jitter (`crypto/rand`) and predicate filtering.
- **`Group[K, V]`**: Generic, type-safe singleflight call deduplication where waiting callers can cancel via their own `context.Context`.

---

## 3. Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/support"
)

func main() {
	// 1. Acronym-aware case & slug conversion
	fmt.Println(support.SnakeCase("HTTPGatewayRouterV2")) // "http_gateway_router_v2"
	fmt.Println(support.Slugify("RawGo Support v0.2.0!")) // "rawgo-support-v0-2-0"

	// 2. Zero-allocation lazy iter.Seq pipeline
	nums := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	seq := support.TakeSeq(
		support.MapSeq(
			support.FilterSeq(support.SeqFromSlice(nums), func(n int) bool { return n%2 == 0 }),
			func(n int) int { return n * 10 },
		),
		3,
	)
	fmt.Println(support.CollectSeq(seq)) // [20 40 60]

	// 3. Staged Pipeline[T]
	pipe := support.NewPipeline[string]().
		Pipe("trim", func(ctx context.Context, s string) (string, error) { return strings.TrimSpace(s), nil }).
		Pipe("kebab", func(ctx context.Context, s string) (string, error) { return support.KebabCase(s), nil })

	out, _ := pipe.Execute(context.Background(), "  OAuth2TokenIssuer ")
	fmt.Println(out) // "o-auth2-token-issuer"
}
```

---

## 4. Verification Commands

```bash
cd primitives/support
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```
