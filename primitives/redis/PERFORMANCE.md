# RawGo Redis (`rawgo-redis`) — Performance, Latency Percentiles & Benchmarks

All figures below were measured directly in this workspace without third-party dependencies, CGo, or mocked network stubs.

---

## 1. Benchmark Environment & Methodology

- **Host OS / Architecture**: macOS (`darwin/amd64`, Kernel `Darwin 24.6.0 x86_64`)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical cores)
- **Go Toolchain**: `go1.27.3 darwin/amd64` (`GOWORK=off GOPROXY=off CGO_ENABLED=0`)
- **Operational Redis Versions Verified**:
  - **Redis `8.10.2`** (`/usr/local/Cellar/redis/8.10.2_1/bin/redis-server`, RESP3 + Functions + TLS 1.3 + Sentinel + 3-Master Cluster)
  - **Redis `6.2.18`** (`/usr/local/Cellar/redis@6.2/6.2.18/bin/redis-server`, RESP3 + ACLs + Streams + Lua)
  - **In-Process `MiniServer`** (`127.0.0.1` loopback TCP socket for deterministic CI/offline runs)

---

## 2. Baseline Comparison: Legacy `cache.RESPClient` vs `rawgo-redis`

Before `rawgo-redis`, `primitives/cache/resp.go` (`cache.RESPClient`) opened and tore down a brand-new TCP connection, `bufio.Reader`, and `strings.Builder` on **every single command**.

Measured side-by-side in [`mvc/mvc_test.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/mvc/mvc_test.go) (`-benchmem -benchtime=500ms`) and [`primitives/redis/fuzz_bench_test.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/fuzz_bench_test.go):

| Implementation | Scenario | Latency (`ns/op`) | Bytes Allocated (`B/op`) | Heap Allocs (`allocs/op`) | Improvement vs Baseline |
|---|---|---:|---:|---:|---|
| Legacy `cache.RESPClient` | 64B `GET` over loopback TCP | `860,584 ns/op` | `72,428 B/op` | `58 allocs/op` | Baseline (`1.0x`) |
| `rawgo-redis` (`Client.GetFound`) | Sequential 64B `GET` (`mvc` bench) | `177,754 ns/op` | `424 B/op` | `18 allocs/op` | **4.8x faster**, **170.8x less RAM** |
| `rawgo-redis` (`Client.GetBytes`) | Warm pooled 64B `GET` (`redis` bench) | `39,886 ns/op` | `424 B/op` | `18 allocs/op` | **21.6x faster**, **170.8x less RAM** |
| `rawgo-redis` (`ParallelGetSet`) | 12-core concurrent `GET`/`SET` | `12,015 ns/op` | `534 B/op` | `20 allocs/op` | **71.6x higher throughput** (`~83.2k ops/s`) |

---

## 3. Core Microbenchmarks & Wire Throughput (`fuzz_bench_test.go`)

| Benchmark | Latency / Throughput | Memory (`B/op`) | Allocations (`allocs/op`) | Notes |
|---|---:|---:|---:|---|
| `BenchmarkWriteCommandZeroAlloc-12` | `167.0 ns/op` | **`0 B/op`** | **`0 allocs/op`** | `WriteStringsCommand` (`SET key val PX 60000`) |
| `BenchmarkWriteCommandTypedArgs-12` | `166.0 ns/op` | **`0 B/op`** | **`0 allocs/op`** | `WriteCommand` with mixed `string` + `int64` + `float64` |
| `BenchmarkClusterSlotRouting-12` | `30.07 ns/op` | **`0 B/op`** | **`0 allocs/op`** | XMODEM CRC16 + `{hashtag}` extraction |
| `BenchmarkReadReplyRESP3-12` | `193.8 ns/op` (`330.21 MB/s`) | `130 B/op` | `3 allocs/op` | Nested RESP3 map/array reply decode |
| `BenchmarkClientGetSmall64B-12` | `39,886 ns/op` | `424 B/op` | `18 allocs/op` | Full TCP loopback round-trip (64 B payload) |
| `BenchmarkClientSetGetLarge64KB-12` | `287,413 ns/op` (`228.02 MB/s`) | `656,627 B/op` | `43 allocs/op` | Buffered `Set` + `GetBytes` (64 KiB payload) |
| `BenchmarkClientStream64KB-12` | `110,967 ns/op` (**`590.59 MB/s`**) | **`131,817 B/op`** | **`15 allocs/op`** | `SetReader` + `GetWriter` streaming (**2.6x faster, 5x less RAM**) |
| `BenchmarkClientParallelGetSet-12` | `12,015 ns/op` (`~83,229 ops/s`) | `534 B/op` | `20 allocs/op` | `b.RunParallel` across 12 logical cores (`MaxConns: 32`) |
| `BenchmarkPipeline50Commands-12` | `370,748 ns/op` (`~134,893 cmds/s`) | `27,483 B/op` | `711 allocs/op` | 50-command `Pipeline.Exec` batch (`7.4 µs/cmd`) |
| `BenchmarkPubSubThroughput-12` | `132,680 ns/op` | `1,629 B/op` | `32 allocs/op` | Wire `PUBLISH` + dedicated `PubSub` subscriber receive |
| `BenchmarkStreamsXAddReadGroup-12` | `323,900 ns/op` | `44,362 B/op` | `1,327 allocs/op` | Full `XADD` + `XREADGROUP` + `XACK` cycle |

---

## 4. Empirical Latency Percentiles (`p50`, `p95`, `p99`) Under Concurrent Load

Measured across 16 concurrent worker goroutines (`2,000` operations on `MiniServer`; `1,600` operations per live `redis-server` version with `-race` enabled):

| Target Server | Workload | Sample `p50` | Sample `p95` | Sample `p99` | Built-In Lock-Free Histogram (`MetricsSnapshot`) |
|---|---|---:|---:|---:|---|
| In-Process `MiniServer` (TCP, no `-race`) | 16 goroutines, 2,000 mixed `SET`/`GET` | `201.9 µs` | `432.2 µs` | `1.09 ms` | `p50 <= 250µs`, `p95 <= 500µs`, `p99 <= 2.5ms` |
| **Live Redis `8.10.2`** (TCP + RESP3 + ACL, `-race`) | 16 goroutines, 1,600 `GET` ops | `331.4 µs` | `645.4 µs` | `2.90 ms` | Tracked via `Client.Metrics()` |
| **Live Redis `6.2.18`** (TCP + RESP3 + ACL, `-race`) | 16 goroutines, 1,600 `GET` ops | `447.4 µs` | `904.0 µs` | `1.86 ms` | Tracked via `Client.Metrics()` |

---

## 5. Reproducible Commands

Run all commands from `/Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis`:

```sh
# 1. Core unit, hostile-frame, pool, TLS, Sentinel, Cluster, and race suite (offline-capable)
GOWORK=off GOPROXY=off go test -race -v -run 'Test[^R]' ./...

# 2. Live operational Redis 6.2 & 8.x integration suite (Standalone, TLS 1.3, Sentinel failover, 3-master Cluster)
GOWORK=off GOPROXY=off go test -race -v -run 'TestRealRedis|TestMeasuredLatency' ./...

# 3. Microbenchmarks & wire throughput benchmarks
GOWORK=off GOPROXY=off go test -run '^$' -bench . -benchmem -benchtime=250ms ./...

# 4. Native Go fuzzing (RESP2/RESP3 reader, URL/redaction parser, CRC16 cluster slot & key extraction)
GOWORK=off GOPROXY=off go test -run '^$' -fuzz=FuzzRESPReader -fuzztime=5s .
GOWORK=off GOPROXY=off go test -run '^$' -fuzz=FuzzParseURLAndRedaction -fuzztime=5s .
GOWORK=off GOPROXY=off go test -run '^$' -fuzz=FuzzClusterSlotAndKeyExtraction -fuzztime=5s .

# 5. Baseline comparison (legacy cache.RESPClient vs rawgo-redis Client)
cd ../../mvc && GOWORK=off GOPROXY=off go test -run '^$' -bench 'Benchmark(BaselineLegacyCacheRESPClientGet|RawGoRedisClientPooledGet)' -benchmem -benchtime=500ms .
```
