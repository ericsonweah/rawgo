# Performance Report — `github.com/ericsonweah/rawgo/primitives/event` (`v0.2.0`)

## Environment

- **OS / Arch**: `darwin/amd64` (macOS 24.6.0, `x86_64`)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Reproducible Command**:
  ```sh
  cd primitives/event && GOWORK=off GOPROXY=off go test -bench=. -benchmem -run='^$' ./...
  ```

## Before vs. After Optimization Results

| Benchmark | Pre-Optimization (`v0.1.0`) | Hardened (`v0.2.0`) | Improvement |
| --- | --- | --- | --- |
| `BenchmarkPublishSync1Sub-12` (History=256) | `1,820 ns/op`, `224 B/op`, `4 allocs/op` | `871.9 ns/op`, `23 B/op`, `1 allocs/op` | **2.09x faster**, **90% fewer bytes** |
| `BenchmarkPublishSyncNoHistory1Sub-12` | N/A | `363.9 ns/op`, `0 B/op`, `0 allocs/op` | **Zero heap allocations** |
| `BenchmarkPublishSync8SubsWildcard-12` | `2,167 ns/op`, `288 B/op`, `5 allocs/op` | `3,133 ns/op`, `22 B/op`, `1 allocs/op` | **92% fewer bytes**, **80% fewer allocs** (includes per-subscriber atomic telemetry + timeout/reentrancy guards across 8 handlers) |
| `BenchmarkMatchesTopicWildcard-12` (`store.*.committed`) | `170.6 ns/op`, `96 B/op`, `2 allocs/op` | `78.63 ns/op`, `0 B/op`, `0 allocs/op` | **2.17x faster**, **0 allocations** |
| `BenchmarkPublishParallelContention-12` (12 goroutines) | `3,393 ns/op`, `224 B/op`, `4 allocs/op` | `470.1 ns/op`, `23 B/op`, `1 allocs/op` | **7.22x faster** under contention |
| `BenchmarkPublishAsyncThroughput-12` (4 workers) | N/A | `1,282 ns/op`, `336 B/op`, `3 allocs/op` | Bounded ring-buffer async throughput (~780k deliveries/sec) |
| `BenchmarkPublishAsyncSaturationReject-12` | N/A | `416.1 ns/op`, `112 B/op`, `1 allocs/op` | Deterministic non-blocking rejection under saturation |

## Key Engineering Optimizations & Limits

1. **Copy-on-Write Subscriber Snapshot (`atomic.Pointer[listenerSnapshot]`)**: Reads during `Publish` and `PublishAsync` are completely lock-free (`snap.Load()`), eliminating `sync.RWMutex` cache-line bouncing across concurrent publishers.
2. **Zero-Allocation Segment Scanner (`MatchesTopic`)**: Eliminates `strings.Split` slice allocations when matching multi-segment wildcards (`*` and `**`).
3. **Pooled `dispatchCtx` & Monotonic Event IDs**: Eliminates `crypto/rand.Read` syscalls per event and avoids per-listener `context.WithValue` heap allocations on the synchronous hot path.
4. **Measurement Boundaries**: Benchmarks above use a no-op handler (`return nil`) to isolate pure dispatcher routing, admission, and telemetry overhead from application business logic.
