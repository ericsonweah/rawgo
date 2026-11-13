# Performance & Persistence Cost Profile (`github.com/ericsonweah/rawgo/primitives/queue`)

## 1. Benchmark Results (`go1.27.3 darwin/amd64`, Intel Core i9-8950HK @ 2.90GHz)

Reproducible command:

```bash
cd primitives/queue
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run='^$' -bench=. -benchmem -benchtime=200ms .
```

| Benchmark | Throughput / Latency | Bytes / Op | Allocs / Op | Notes |
|---|---:|---:|---:|---|
| `BenchmarkVolatileEnqueue-12` | `7,305 ns/op` | `1,944 B/op` | `16 allocs/op` | In-memory mode (`StoragePath: ""`) |
| `BenchmarkQueueEnqueueAndProcessNext-12` | `16,693 ns/op` | `4,388 B/op` | `36 allocs/op` | Full volatile enqueue + handler execution |
| `BenchmarkQueueOperationalLifecycle-12` | `39,457 ns/op` | `12,694 B/op` | `82 allocs/op` | Volatile lifecycle with steps, effects & events |
| `BenchmarkDurableEnqueue-12` | `21.61 ms/op` | `6,820 B/op` | `29 allocs/op` | Single-producer durable WAL append + `fsync` |
| `BenchmarkDurableEnqueueBatch16-12` | `24.78 ms/op` (`1.55 ms/job`) | `137,695 B/op` | `356 allocs/op` | 16 jobs committed in 1 `fsync` via `EnqueueBatch` |
| `BenchmarkDurableReserveAck-12` | `43.14 ms/op` | `18,917 B/op` | `56 allocs/op` | Durable `Reserve` (`fsync`) + durable `Ack` (`fsync`) |
| `BenchmarkColdRestartRecovery100Jobs-12` | `23.72 ms/op` | `524,982 B/op` | `1,196 allocs/op` | Cold WAL replay, CRC32 verification & index rebuild for 100 jobs |

## 2. Incremental WAL vs. Legacy Full-Snapshot Rewrite

Measured by `TestDurableLifecycleCostBreakdownAndIncrementalWALImprovements` across 250 retained jobs:

- **Bytes Written**: Reduced from `4,817,022 B` (legacy full-snapshot rewrite) to `44,927 B` (incremental WAL) — a **99.1% reduction in write amplification**.
- **Queue Mutex Hold Time**: Reduced from `768.6 ms` (legacy serialization + `fsync` under lock) to `1.31 ms` (incremental WAL ticket preparation + group-commit `fsync` outside `q.mu`) — a **99.8% reduction in lock contention**.
- **Sustained Compaction**: Across 60 full job lifecycles (~360 WAL mutations) with `CompactionThreshold: 64`, 5 automatic compactions keep the final compacted WAL file at `34.6 KiB` vs `170.7 KiB` peak pre-compaction size.
