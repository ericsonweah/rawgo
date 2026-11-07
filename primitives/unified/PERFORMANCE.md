# Performance and Benchmarking — `rawgo-unified`

## Performance Design Principles

1. **Once-Per-Connection TCP Classification**:
   - TCP protocol selection (`classifyTCPStream`) executes **once per accepted TCP connection**, never per HTTP request, WebSocket frame, or TCP message.
   - Once the initial bytes (`<= 64` bytes default) or TLS ALPN token (`h2`, `http/1.1`, `rawgo-tcp-v1`, custom ALPN) are matched, the connection is wrapped in `PrebufferedConn` and handed off to its dedicated protocol engine (`uhttp.Server` or `utcp.Server`).
2. **Zero Steady-State Wrapper Allocation (`PrebufferedConn`)**:
   - `PrebufferedConn` replays the already-peeked initial bytes on the first `Read()` call and then sets `p.buf = nil`, releasing the temporary peek slice for garbage collection and delegating all subsequent `Read()` and `Write()` calls directly to the underlying `net.Conn` with zero extra allocations or copies.
3. **Zero UDP Demultiplexer Overhead**:
   - Because UDP binds to its own `net.PacketConn` on the same IP and numeric port, incoming UDP datagrams never touch the TCP listener or TCP byte classifier. They enter `uudp.Server`'s pooled buffer loop (`sync.Pool`) directly.

---

## Reproducible Benchmark Results

**Environment**:
- **OS / Arch**: `darwin/amd64` (macOS)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **Go Toolchain**: `go1.27.3` (`GOWORK=off GOPROXY=off GOTOOLCHAIN=local`)
- **Command**:
  ```bash
  cd primitives/unified
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -benchtime=500ms .
  ```

### Measured Results (`primitives/unified`)

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Bytes / Op (`B/op`) | Allocs / Op (`allocs/op`) | Notes |
| :--- | ---: | ---: | ---: | ---: | ---: | :--- |
| `BenchmarkClassifierOverhead_HTTP1-12` | `4,540,453` | `271.4 ns/op` | — | `208 B/op` | `4 allocs/op` | Isolated once-per-connection HTTP/1.1 prefix classification + `PrebufferedConn` drain |
| `BenchmarkClassifierOverhead_TCPEnvelopeV1-12` | `3,548,139` | `301.8 ns/op` | — | `184 B/op` | `4 allocs/op` | Isolated once-per-connection `RT\x01` prefix classification + `PrebufferedConn` drain |
| `BenchmarkUnified_HTTP_EndToEnd-12` | `50,274` | `20,114 ns/op` | `1.69 MB/s` | `7,083 B/op` | `75 allocs/op` | Full loopback HTTP/1.1 request/response through `unified.Server` (radix router, security headers, request ID, metrics) |
| `BenchmarkDirectStdlib_HTTP_EndToEnd-12` | `61,834` | `18,208 ns/op` | `1.87 MB/s` | `5,995 B/op` | `67 allocs/op` | Raw `net/http.Server` + `http.ServeMux` baseline (~9.5% difference due to `uhttp` radix context, security headers, and metrics) |
| `BenchmarkUnified_TCP_MultiplexedRPC-12` | `43,242` | `13,576 ns/op` | `9.43 MB/s` | `2,074 B/op` | `30 allocs/op` | Parallel multiplexed RawGo TCP Envelope v1 RPC over pooled connections on the unified port |
| `BenchmarkUnified_WS_RPC-12` | `4,912` | `102,144 ns/op` | — | `4,376 B/op` | `49 allocs/op` | Sequential WebSocket JSON Envelope v1 request-response RPC over a hijacked unified HTTP connection |
| `BenchmarkUnified_UDP_CorrelatedRPC-12` | `6,813` | `83,408 ns/op` | `1.53 MB/s` | `2,328 B/op` | `42 allocs/op` | Sequential correlated RawGo UDP Envelope v1 RPC over the unified UDP endpoint |
| `BenchmarkUnified_MixedFourProtocolFairness-12` | `32,973` | `18,239 ns/op` | — | `4,053 B/op` | `50 allocs/op` | Concurrent 4-protocol mixed traffic (HTTP + WS + TCP + UDP) on the exact same IP and port |

---

## Subpackage Microbenchmarks

Subpackage benchmarks can also be executed directly in isolation:

```bash
cd primitives/unified
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem ./uhttp ./utcp ./uws ./uudp
```
