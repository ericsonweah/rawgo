# Performance Engineering & Reproducible Benchmarks — `rawgo-routes`

## Environment

- **OS / Arch**: `darwin/amd64` (Darwin 24.6.0 x86_64)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64` (`CGO_ENABLED=0` / `GOWORK=off`)

## Reproduction Commands

```bash
cd primitives/router
GOWORK=off go test -run=^$ -bench=. -benchmem -benchtime=250ms .
GOWORK=off RAWGO_BENCH_LATENCY=1 go test -v -run=TestProtocolLatencyPercentiles .
```

## 1. HTTP Routing: Pre-Upgrade vs Upgraded vs `net/http.ServeMux`

| Benchmark | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Relative Speedup |
| :--- | ---: | ---: | ---: | :--- |
| Pre-upgrade `primitives/router` (dynamic 2-param) | `1,789 ns/op` | `832 B/op` | `6 allocs/op` | `1.00x` baseline |
| **`rawgo-routes` Default (`ParamsFromContext` + `PathValue`)** | **`509.1 ns/op`** | **`448 B/op`** | **`2 allocs/op`** | **`3.51x` faster** |
| **`rawgo-routes` (`DisableContextParams: true` / `PathValue`)** | **`287.9 ns/op`** | **`0 B/op`** | **`0 allocs/op`** | **`6.21x` faster (`1.86x` vs `ServeMux`)** |
| Go stdlib `http.ServeMux` (dynamic 2-param) | `536.3 ns/op` | `48 B/op` | `2 allocs/op` | `3.34x` vs pre-upgrade |
| **`rawgo-routes` Static Route** | **`93.29 ns/op`** | **`0 B/op`** | **`0 allocs/op`** | **`3.56x` faster than `ServeMux`** |
| Go stdlib `http.ServeMux` (static route) | `332.1 ns/op` | `0 B/op` | `0 allocs/op` | — |
| **`rawgo-routes` 5-Middleware + Regex + UUID** | **`669.6 ns/op`** | **`0 B/op`** | **`0 allocs/op`** | Pre-chained at compile time |
| **`rawgo-routes` 12-Core `RunParallel` Contention** | **`22.11 ns/op`** | **`0 B/op`** | **`0 allocs/op`** | Lock-free `atomic.Pointer` (~45.2M ops/s) |

## 2. Route-Table Scaling (`O(depth)` Segment Radix Proof)

Each benchmark hits the final registered dynamic route (`/svc-{N-1}/resources/:id/items/:itemID`):

| Registered Dynamic Routes | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) |
| ---: | ---: | ---: | ---: |
| `10` | `283.9 ns/op` | `0 B/op` | `0 allocs/op` |
| `100` | `284.0 ns/op` | `0 B/op` | `0 allocs/op` |
| `500` | `307.6 ns/op` | `0 B/op` | `0 allocs/op` |
| `1,000` | `305.6 ns/op` | `0 B/op` | `0 allocs/op` |

## 3. Pure Multi-Protocol Dispatch Overhead (In-Memory, Separating Routing from Kernel I/O)

| Protocol & Route Mode | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Notes |
| :--- | ---: | ---: | ---: | :--- |
| **WebSocket Binary Opcode (`0x0102`)** | `213.5 ns/op` | `176 B/op` | `2 allocs/op` | `O(1)` compiled opcode map |
| **WebSocket JSON Topic (`room.:roomID.message`)** | `2,342 ns/op` | `592 B/op` | `5 allocs/op` | Includes stdlib `encoding/json` decode |
| **TCP Static Command (`PING`)** | `152.7 ns/op` | `100 B/op` | `2 allocs/op` | `O(1)` static command map |
| **TCP Binary Opcode (`0x0042`)** | `160.7 ns/op` | `112 B/op` | `2 allocs/op` | `O(1)` binary header classification |
| **TCP Parameterized (`KV GET :ns/:key`)** | `985.2 ns/op` | `792 B/op` | `6 allocs/op` | Multi-token + sub-segment extraction |
| **UDP Binary Opcode (`0x00A1`)** | `155.9 ns/op` | `176 B/op` | `2 allocs/op` | `O(1)` binary datagram dispatch |
| **UDP Static Datagram (`HB`)** | `183.8 ns/op` | `162 B/op` | `2 allocs/op` | `O(1)` static datagram map |
| **UDP Parameterized (`METRIC :metric *val`)** | `439.1 ns/op` | `528 B/op` | `5 allocs/op` | Token + wildcard payload capture |

## 4. End-to-End Loopback Latency Percentiles (`5,000` Sequential Samples, Warmed)

| Workload | `p50` | `p95` | `p99` | Sequential Rate |
| :--- | ---: | ---: | ---: | ---: |
| **HTTP Dynamic (In-Memory)** | `404 ns` | `5.60 µs` | `6.71 µs` | `1,112,780 ops/sec` |
| **TCP Framed Loopback RTT (`PING\n` -> `PONG\n`)** | `37.66 µs` | `101.81 µs` | `151.63 µs` | `20,411 msgs/sec` |
| **UDP Datagram Loopback RTT (`PING` -> `PONG`)** | `50.91 µs` | `107.28 µs` | `146.15 µs` | `15,341 pkts/sec` |
| **WebSocket Event Loopback RTT (Masked JSON -> Ack)** | `76.76 µs` | `162.72 µs` | `228.99 µs` | `11,007 msgs/sec` |
