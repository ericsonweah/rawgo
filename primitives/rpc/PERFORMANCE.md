# `rawgo-rpc` Performance & Benchmark Evidence

## 1. Benchmark Environment & Reproducible Command

- **Host OS & Architecture**: `darwin/amd64` (`Darwin Kernel Version 24.6.0: x86_64`)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (6 physical cores / 12 logical threads)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Reproducible Command**:
  ```sh
  cd primitives/rpc
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench=. -benchmem -run=^$ ./...
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -v -run=^TestLatencyDistributionAndSaturationProfile$ ./...
  ```

---

## 2. Measured Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Bytes / Op | Allocs / Op | Transport & Security |
| :--- | ---: | ---: | ---: | ---: | ---: | :--- |
| `BenchmarkEncodeDecodeWireFrame_64B-12` | `615,462` | **`1,657 ns/op`** (`1.66 µs`) | `38.63 MB/s` | `840 B/op` | `13 allocs/op` | Pure v1 binary frame encode + CRC32C + decode |
| `BenchmarkRPC_InProcess_64B-12` | `37,201` | **`27,373 ns/op`** (`27.4 µs`) | `2.34 MB/s` | `6,004 B/op` | `72 allocs/op` | In-process `CallLocal` (full auth, bulkhead, JSON, telemetry) |
| `BenchmarkRPC_BinaryFrame_TCP_64B_Serial-12` | `8,169` | **`150,502 ns/op`** (`150.5 µs`) | `0.43 MB/s` | `8,955 B/op` | `110 allocs/op` | Loopback TCP serial request-response (`WireVersion1`) |
| `BenchmarkRPC_BinaryFrame_TCP_64B_Parallel-12` | `48,812` | **`29,468 ns/op`** (`29.5 µs`) | `2.17 MB/s` | `9,000 B/op` | `110 allocs/op` | Multiplexed TCP across 12 parallel workers |
| `BenchmarkRPC_BinaryFrame_TCP_32KiB_Parallel-12` | `3,500` | **`416,222 ns/op`** (`416.2 µs`) | **`78.73 MB/s`** | `626,353 B/op` | `142 allocs/op` | Multiplexed TCP with `32 KiB` JSON payloads |
| `BenchmarkRPC_BinaryFrame_TLS_64B_Parallel-12` | `30,220` | **`38,687 ns/op`** (`38.7 µs`) | `1.65 MB/s` | `9,137 B/op` | `110 allocs/op` | Multiplexed TLS 1.3 (`Ed25519` cert) across 12 workers |
| `BenchmarkRPC_HTTP_64B_Parallel-12` | `6,108` | **`193,559 ns/op`** (`193.6 µs`) | `0.33 MB/s` | `38,919 B/op` | `247 allocs/op` | Standard `net/http` `ServeHTTP` + `http.Client` |

### Hot-Path Optimization Recorded
- **Correlation ID Generation**: Replacing per-call `crypto/rand.Read` syscalls (when `correlation-id` metadata is omitted by the caller) with an instance-seeded 48-bit cryptographic random prefix + lock-free `atomic.Uint64` counter reduced serial TCP latency from `198,468 ns/op` to **`150,502 ns/op`** (**24.2% faster**) and in-process latency from `30,616 ns/op` to **`27,373 ns/op`**.
- **Binary Multiplexing vs. HTTP Transport**: At 12-worker concurrency (`64 B` payload), `rawgo-rpc`'s multiplexed binary transport (`29.5 µs/op`, `9,000 B/op`, `110 allocs/op`) achieves **6.57× higher throughput** and **4.32× lower memory allocation** than HTTP/1.1 (`193.6 µs/op`, `38,919 B/op`, `247 allocs/op`).

---

## 3. Latency Distribution & Concurrency Scaling (`-race` Enabled)

Measured in `TestLatencyDistributionAndSaturationProfile` (`240` calls per concurrency tier over loopback TCP with `-race` enabled):

| Concurrency | Total Calls | Wall Time | Throughput | `p50` Latency | `p95` Latency | `p99` Latency |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `1` | `240` | `141.49 ms` | `1,696 req/s` | `534.3 µs` | `773.1 µs` | `1.13 ms` |
| `8` | `240` | `31.27 ms` | `7,676 req/s` | `802.7 µs` | `2.14 ms` | `3.94 ms` |
| `32` | `240` | `24.62 ms` | **`9,748 req/s`** | `1.97 ms` | `12.35 ms` | `12.66 ms` |
