# `rawgo-ws` Performance & Benchmark Evidence

## Environment

- **OS / Arch**: `darwin/amd64`
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 hardware threads)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**:
  ```bash
  cd primitives/ws && GOWORK=off go test -run=^$ -bench=. -benchmem .
  ```

---

## Measured Benchmark Results

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Bytes / Op (`B/op`) | Allocs / Op |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkSmallTextMessage-12` (98B JSON text round-trip) | `103,006` | `13,440 ns/op` | `7.29 MB/s` | `828 B/op` | `13 allocs/op` |
| `BenchmarkLargeBinary64KiB-12` (64 KiB binary round-trip) | `4,324` | `311,281 ns/op` | `210.54 MB/s` | `278,924 B/op` | `14 allocs/op` |
| `BenchmarkBidirectionalRPC-12` (Full TCP `Client.Call` -> `Router` -> `Reply`) | `3,364` | `322,803 ns/op` | `~3,098 RPC/s` | `4,363 B/op` | `49 allocs/op` |
| `BenchmarkRoomBroadcastFanOut-12` (`Hub.PublishToRoom` to 64 subscribers) | `9,434` | `132,350 ns/op` | `~483,800 deliveries/s` | `39,451 B/op` | `194 allocs/op` |
| `BenchmarkPermessageDeflate-12` (RFC 7692 compress + decompress ~3.6 KiB) | `3,139` | `380,012 ns/op` | `9.60 MB/s` | `1,129,441 B/op` | `36 allocs/op` |
| `BenchmarkRouterStaticAndPatternMatch-12` (Static + parameterized lookup) | `1,368,483` | `1,557 ns/op` | `~1.28M matches/s` | `432 B/op` | `4 allocs/op` |

---

## Fuzzing Evidence

Executed 5 native Go fuzz targets across framing, envelope codecs, origin validation, route matching, and `permessage-deflate`:

- `FuzzReadFrame`: `50,350` executions (`23,738/sec`), `0` failures.
- `FuzzDecodeEnvelope`: `38,702` executions (`15,266/sec`), `0` failures.
- `FuzzOriginPolicy`: `41,321` executions (`19,005/sec`), `0` failures.
- `FuzzRouterMatch`: `28,416` executions (`10,396/sec`), `0` failures.
- `FuzzPermessageDeflate`: `36,449` executions (`17,204/sec`), `0` failures.
