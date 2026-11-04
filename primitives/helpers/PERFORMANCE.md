# Performance & Benchmarks — `rawgo-helpers` (`v0.2.0`)

Measured on `darwin/amd64` (`Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`, Go `go1.27.3`) with:

```bash
cd primitives/helpers
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```

## Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkToSnake-12` (ASCII fast path) | `747,097` | `1,471 ns/op` | `232 B/op` | `8 allocs/op` |
| `BenchmarkTokenizeQuoted-12` | `521,204` | `2,486 ns/op` | `352 B/op` | `15 allocs/op` |
| `BenchmarkSummarizeNumbers100-12` (100 floats, Welford + percentiles) | `120,538` | `9,399 ns/op` | `896 B/op` | `1 allocs/op` |
| `BenchmarkDiffSlices-12` | `423,302` | `2,678 ns/op` | `336 B/op` | `9 allocs/op` |
| `BenchmarkURLBuilderRedacted-12` | `480,825` | `2,767 ns/op` | `800 B/op` | `13 allocs/op` |

## Key Optimizations
1. **ASCII Substring Fast Path in `Words`**: Avoids `[]rune` conversion and per-word string heap copies on ASCII inputs, improving `BenchmarkToSnake-12` from `3,128 ns/op` (`560 B/op`, `18 allocs/op`) to **`1,471 ns/op` (`232 B/op`, `8 allocs/op`)** (**2.12x faster**).
2. **Single-Allocation `SummarizeNumbers`**: Computes `Count`, `Sum`, `Min`, `Max`, `Mean`, Welford's online `Variance` and `StdDev`, `Median`, `P90`, `P95`, and `P99` over 100 numbers with **only `1 allocs/op` (`896 B/op`)**.
