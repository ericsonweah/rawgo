# Performance & Benchmarks (`rawgo-proxy`)

## 1. Benchmark Environment & Reproducible Command

- **OS / Architecture**: `darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical cores)
- **Go Toolchain**: `go version go1.27.3 darwin/amd64`
- **Command**:

```bash
cd primitives/proxy
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run='^$' -bench=. -benchmem -benchtime=250ms ./...
```

---

## 2. Recorded Comparative Benchmark Results

Comparison between `github.com/ericsonweah/rawgo/primitives/proxy` (including route matching, SSRF-safe dialer, hop-by-hop header sanitization, trusted-proxy `X-Forwarded-*` processing, atomic pool admission, and telemetry accounting) and a bare `net/http/httputil.ReverseProxy`:

| Benchmark | Iterations | Latency (`ns/op`) | Throughput (`MB/s`) | Bytes / Op (`B/op`) | Allocs / Op (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkRawGoProxy_SmallRequest-12` | `20,155` | `14,001 ns/op` | `2.50 MB/s` | `4,926 B/op` | `65 allocs/op` |
| `BenchmarkStdlibReverseProxy_SmallRequest-12` | `19,375` | `14,905 ns/op` | `2.35 MB/s` | `35,952 B/op` | `31 allocs/op` |
| `BenchmarkRawGoProxy_ConcurrentPoolWeighted-12` | `45,126` | `5,730 ns/op` | `2.62 MB/s` | `5,099 B/op` | `66 allocs/op` |
| `BenchmarkStdlibReverseProxy_Concurrent-12` | `26,313` | `10,427 ns/op` | `1.44 MB/s` | `35,955 B/op` | `31 allocs/op` |
| `BenchmarkRawGoProxy_Streaming64KB-12` | `7,135` | `45,075 ns/op` | `1,453.94 MB/s` | `103,927 B/op` | `66 allocs/op` |
| `BenchmarkStdlibReverseProxy_Streaming64KB-12` | `6,766` | `43,435 ns/op` | `1,508.83 MB/s` | `134,192 B/op` | `32 allocs/op` |
| `BenchmarkRawGoProxy_TLS-12` | `1,729` | `160,949 ns/op` | `0.04 MB/s` | `11,285 B/op` | `133 allocs/op` |
| `BenchmarkStdlibReverseProxy_TLS-12` | `1,904` | `153,502 ns/op` | `0.04 MB/s` | `41,318 B/op` | `92 allocs/op` |
| `BenchmarkRawGoProxy_OverloadRejection-12` | `76,134` | `4,085 ns/op` | — | `1,682 B/op` | `28 allocs/op` |

---

## 3. Architectural Optimizations & Tradeoffs

1. **Reusable Copy Buffers (`byteBufferPool`)**:
   - Standard-library `httputil.ReverseProxy` allocates a fresh `32 KiB` slice per request unless a `BufferPool` is supplied. `rawgo-proxy` supplies an internal `sync.Pool`-backed `byteBufferPool` (`32 KiB` default, configurable via `Limits.ReadBufferSize`), reducing per-request heap allocation by **`~31 KiB/op`** (`4,926 B/op` vs `35,952 B/op` on small requests).
2. **Atomic Snapshot Pointer (`atomic.Pointer[runtimeState]`)**:
   - Hot-path routing and pool lookup load an immutable `*runtimeState` via a single atomic pointer load without acquiring a global lock. Configuration updates build a new immutable state off the hot path and swap the pointer atomically.
3. **Lock-Free Admission & Round-Robin / Least-In-Flight**:
   - Backend eligibility, `inFlight` admission (`tryAdmit`), and round-robin / least-in-flight selection use atomic operations (`atomic.Int64`, `atomic.Uint64`, `atomic.Int32`). Only Smooth Weighted Round-Robin (`BalancerWeighted`) acquires a narrow per-pool spin mutex to update `currentWeight` deterministically.
4. **Fast Overload Shedding**:
   - When `Limits.MaxActiveRequests` is reached and `MaxQueuedRequests == 0`, excess requests are shed immediately via an atomic compare-and-swap (`4,085 ns/op`, `1,682 B/op`) before allocating upstream transport state or touching backend pools.
