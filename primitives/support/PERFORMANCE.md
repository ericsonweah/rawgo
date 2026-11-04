# Performance & Benchmarks — `rawgo-support` (`v0.2.0`)

Measured on `darwin/amd64` (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, Go `go1.27.3`) with:

```bash
cd primitives/support
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```

## Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkEagerFilterMapSlice-12` (1,000 items) | `145,416` | `7,217 ns/op` | `8,960 B/op` | `2 allocs/op` |
| `BenchmarkLazySeqFilterMapTake10-12` (1,000 items, take 10) | `20,117,937` | `57.61 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkSnakeCaseAcronymAware-12` | `691,856` | `1,478 ns/op` | `200 B/op` | `12 allocs/op` |
| `BenchmarkPipelineExecute3Stages-12` (`Pipe` + `When` + `Tap`) | `61,033,646` | `18.63 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkParallelMapWorkers-12` (64 items, 8 workers) | `118,261` | `8,746 ns/op` | `1,232 B/op` | `12 allocs/op` |

## Key Optimizations
1. **Zero-Allocation Lazy `iter.Seq` Pipelines**: Chaining `FilterSeq`, `MapSeq`, and `TakeSeq` over a 1,000-element slice executes in **`57.61 ns/op` with `0 B/op` and `0 allocs/op`** (over **125x faster** than eager intermediate slice allocation).
2. **Zero-Allocation `Pipeline[T]` Execution**: Executing a 3-stage `Pipeline[T]` (`Pipe`, `When`, `Tap`) runs in **`18.63 ns/op` with `0 B/op` and `0 allocs/op`**.
3. **Pre-Sized Slice & Map Allocations**: Eager transformations (`Map`, `Chunk`, `Window`, `Set.Clone`) pre-size destination slices and maps wherever cardinality is known upfront.
