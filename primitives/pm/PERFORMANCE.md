# `rawgo-pm` Performance & Resource Bounds

## Benchmark Environment

- **Toolchain**: `go1.27.3 darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **Dependency Graph**: 100% Go standard library (`GOWORK=off GOPROXY=off`)

## Reproducible Benchmark Command

```bash
cd primitives/pm
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
```

## Measured Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkSpecValidateAndRedact-12` | `81,531` | `12,457 ns/op` | `3,130 B/op` | `22 allocs/op` |
| `BenchmarkDependencyTopologicalSort-12` (16-service DAG) | `104,164` | `10,801 ns/op` | `11,704 B/op` | `60 allocs/op` |
| `BenchmarkRingLineBufferAppend-12` | `12,024,810` | `101.1 ns/op` | `218 B/op` | `0 allocs/op` |
| `BenchmarkStatusSnapshotConcurrent-12` | `92,602` | `21,805 ns/op` | `1,977 B/op` | `8 allocs/op` |

## Resource & Memory Guarantees

1. **Bounded Output Ring Buffers**: Each process instance maintains separate `stdout` and `stderr` `RingLineBuffer` instances bounded by both `MaxBufferLines` (default `500`) and `MaxBufferBytes` (default `256 KiB`). Once full, `BenchmarkRingLineBufferAppend` operates in-place with **`0 allocs/op`** (`101.1 ns/op`, ~9.89M lines/sec).
2. **Non-Blocking Log Streaming**: Live log subscribers (`SubscribeLogs`) receive lines over bounded channels with `SlowConsumerDropOldest` or `SlowConsumerDropNewest` backpressure so a stalled log viewer never blocks a child process's `stdout`/`stderr` pipe.
3. **Pipe-Keeper Defense**: Child output pipes are forcibly closed in the parent after `PipeDrainDeadline` (default `250ms`) once `cmd.Wait()` returns, preventing orphaned grandchildren from leaking supervisor goroutines or file descriptors.
