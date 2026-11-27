# `rawgo-udp` Performance & Benchmark Evidence

## 1. Benchmark Environment

- **Operating System / Kernel**: macOS `15.8.1` (`Darwin 24.6.0 x86_64`)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical cores)
- **Go Toolchain**: `go version go1.27.3 darwin/amd64`
- **Transport Path**: Localhost loopback (`127.0.0.1`), `GOWORK=off`
- **Command**:
  ```sh
  cd primitives/udp && GOWORK=off go test -bench=. -benchmem -run=^$ .
  ```

---

## 2. Measured Results (`v0.1.0`)

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Bytes/Op | Allocs/Op |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkRouterStaticMatch-12` | `32,183,322` | **`38.79 ns/op`** | ~25.8M matches/s | **`0 B/op`** | **`0 allocs/op`** |
| `BenchmarkRouterParamMatch-12` | `1,501,849` | **`690.3 ns/op`** | ~1.45M matches/s | `400 B/op` | `3 allocs/op` |
| `BenchmarkEnvelopeEncodeDecodeSmall-12` (64 B) | `2,503,452` | **`530.5 ns/op`** | **`120.64 MB/s`** | `260 B/op` | `5 allocs/op` |
| `BenchmarkPacketProtectorAESGCM-12` (64 B) | `207,774` | **`7,130 ns/op`** | **`8.98 MB/s`** | `3,417 B/op` | `16 allocs/op` |
| `BenchmarkEndToEndCorrelatedRPC_SmallPayload-12` (64 B) | `7,260` | **`205,250 ns/op`** | `0.31 MB/s` | `2,125 B/op` | `40 allocs/op` |
| `BenchmarkEndToEndNativeUDPBaseline_SmallPayload-12` (64 B) | `9,956` | **`142,764 ns/op`** | `0.45 MB/s` | `52 B/op` | `2 allocs/op` |
| `BenchmarkEndToEndCorrelatedRPC_MTU1200-12` (1,100 B) | `9,402` | **`188,389 ns/op`** | **`5.84 MB/s`** | `6,418 B/op` | `40 allocs/op` |

---

## 3. Baseline Comparison & Tradeoff Analysis

- **Routing Cost**: Static route lookup (`BenchmarkRouterStaticMatch-12`) uses an `atomic.Pointer` compiled `map[string]HandlerFunc` with **`0 B/op` and `0 allocs/op`** at **`38.79 ns/op`**.
- **Wire Codec Cost**: Encoding and decoding a 28-byte `Envelope` v1 header with Castagnoli CRC32C integrity check takes **`530.5 ns/op`** (`120.64 MB/s`).
- **End-to-End Loopback Comparison vs Native `net.UDPConn`**:
  - Bare `net.UDPConn` `Write` + `Read` round-trip on macOS `darwin/amd64` kernel loopback takes `142.8 µs/op` (`BenchmarkEndToEndNativeUDPBaseline_SmallPayload-12`).
  - Full `rawgo-udp` `Client.Call` -> `Server` (`BenchmarkEndToEndCorrelatedRPC_SmallPayload-12`)—which adds `Envelope` encoding, CRC32C verification, route matching, request-ID correlation, peer source-address verification, and per-attempt deadline management—takes `205.3 µs/op` (~`62.5 µs` protocol + correlation overhead on top of two kernel UDP syscalls).
