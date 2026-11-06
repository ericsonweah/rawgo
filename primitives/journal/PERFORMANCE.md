# `rawgo-journal` Performance Benchmarks & Budgets

## 1. Benchmark Environment & Methodology

- **Hardware / OS**: `darwin/amd64` — Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs), APFS local SSD.
- **Go Toolchain**: `go1.27.3 darwin/amd64` (`GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0`).
- **Command**:
  ```bash
  cd primitives/journal
  GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=150ms ./...
  ```

---

## 2. Measured Results

| Benchmark | Durability Policy | Payload / Workload | Throughput (`ns/op`) | Latency (`p50` / `p95` / `p99`) | Memory (`B/op`) | Allocs (`allocs/op`) |
|---|---|---|---|---|---|---|
| `BenchmarkAppend_128B_SyncEveryAppend-12` | `DurabilitySyncEveryAppend` | `128 B` (1 writer) | `20,853,493 ns/op` (`20.85 ms`) | `20.05 ms` / `26.84 ms` / `26.84 ms` | `1,415 B/op` | `13 allocs/op` |
| `BenchmarkAppend_4KiB_SyncEveryAppend-12` | `DurabilitySyncEveryAppend` | `4 KiB` (1 writer) | `23,988,645 ns/op` (`23.99 ms`) | `21.19 ms` / `37.04 ms` / `37.04 ms` | `14,595 B/op` | `13 allocs/op` |
| `BenchmarkAppend_64KiB_SyncEveryAppend-12` | `DurabilitySyncEveryAppend` | `64 KiB` (1 writer) | `24,496,843 ns/op` (`24.50 ms`, `2.68 MB/s`) | `21.17 ms` / `36.80 ms` / `36.80 ms` | `213,757 B/op` | `13 allocs/op` |
| `BenchmarkAppend_128B_SyncBatch_Concurrent16-12` | `DurabilitySyncBatch` | `128 B` (16 concurrent writers) | `411,001 ns/op` (`0.411 ms`) | Group-commit coalesced | `1,733 B/op` | `11 allocs/op` |
| `BenchmarkAppendBatch_16x128B_SyncEveryAppend-12` | `DurabilitySyncEveryAppend` | `16 x 128 B` atomic batch | `26,376,062 ns/op` (`1.65 ms/record`) | `20.19 ms` / `63.11 ms` / `63.11 ms` | `13,362 B/op` | `75 allocs/op` |
| `BenchmarkAppend_128B_SyncOnDemand-12` | `DurabilitySyncOnDemand` | `128 B` (OS buffer write) | `52,886 ns/op` (`52.89 µs`, `2.42 MB/s`) | `37.28 µs` / `95.64 µs` / `269.1 µs` | `1,364 B/op` | `13 allocs/op` |
| `BenchmarkAppend_4KiB_SyncOnDemand-12` | `DurabilitySyncOnDemand` | `4 KiB` (OS buffer write) | `85,728 ns/op` (`85.73 µs`, `47.78 MB/s`) | `71.61 µs` / `151.3 µs` / `302.7 µs` | `14,616 B/op` | `13 allocs/op` |
| `BenchmarkReplay_4KiB-12` | Replay (`500 x 4 KiB`) | `2 MiB` total stream | `215,447,167 ns/op` (`430.9 µs/rec`, `9.51 MB/s`) | Sequential indexed pread | `4,572,088 B/op` | `2,056 allocs/op` (`~4.1/rec`) |
| `BenchmarkStartupRecovery_1000Records-12` | `Open` Recovery (`1,000 x 512 B`) | `4` segments (`250 recs/seg`) | `169,088,128 ns/op` (`169.1 ms`) | `125.96 ms` p50 | `1,210,608 B/op` | `2,353 allocs/op` (`~2.3/rec`) |

---

## 3. Analysis & Consumer Performance Budgets

1. **Physical `fsync` Dominance vs. Group Commit**:
   - On macOS APFS, a single uncoalesced `file.Sync()` takes `~20 ms` regardless of whether the payload is `128 B` (`20.85 ms`) or `64 KiB` (`24.50 ms`).
   - Using `AppendBatch` (`16` records per batch) or `DurabilitySyncBatch` with `16` concurrent producers amortizes the hardware flush cost across callers, reducing effective per-record latency from `20.85 ms` down to **`0.411 ms/op`** (`~50x` throughput increase) while maintaining synchronous disk durability before returning.
2. **Storage Growth Overhead**:
   - Per-record framing overhead is exactly **`64` bytes** (`56B` Frame Header + `8B` Frame Trailer) in `.jnl` plus **`24` bytes** in the derived `.idx` file (`88` bytes total metadata per record), plus `32` bytes per segment header.
3. **Derived Consumer Budgets**:
   - **Transactional Outbox / Domain Event Stream (`DurabilitySyncEveryAppend` or `DurabilitySyncBatch`)**: `<= 15 allocs/append`, `< 2 KiB` heap allocation per `128 B` event, and `< 200 ms` startup recovery per `1,000` retained records.
   - **High-Volume Telemetry Buffering (`DurabilitySyncOnDemand` + periodic `Sync`)**: `< 100 µs` median append latency for payloads up to `4 KiB`.
