# Performance Evidence & Benchmarks (`rawgo-tcp`)

## 1. Environment & Methodology

- **Go Toolchain:** `go1.27.3 darwin/amd64`
- **CPU:** `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **Command:** `cd primitives/tcp && GOWORK=off go test -bench=. -benchmem -benchtime=500ms .`

## 2. Measured Results vs Acceptance Targets

| Benchmark | Target | Measured Result | Throughput | Memory | Allocations |
|---|---|---|---|---|---|
| `BenchmarkRouterStaticMatch-12` | `< 50 ns/op`, `0 allocs` | **`26.80 ns/op`** | — | `0 B/op` | `0 allocs/op` |
| `BenchmarkRouterParamMatch-12` | `< 600 ns/op`, `<= 2 allocs` | **`360.9 ns/op`** | — | `336 B/op` | `2 allocs/op` |
| `BenchmarkEnvelopeEncodeDecodeSmall-12` | `< 300 ns/op` | **`149.6 ns/op`** | — | `144 B/op` | `4 allocs/op` |
| `BenchmarkEndToEndMultiplexedRPC_SmallPayload-12` | `> 1.5x` sequential baseline | **`16,589 ns/op`** | **`3.86 MB/s`** | `1,971 B/op` | `30 allocs/op` |
| `BenchmarkEndToEndNativeNetBaseline_SmallPayload-12` | Baseline (`net.Conn`) | `28,547 ns/op` | `2.24 MB/s` | `80 B/op` | `1 allocs/op` |
| `BenchmarkEndToEndMultiplexedRPC_Large64KiB-12` | `> 200 MB/s` loopback | **`188,928 ns/op`** | **`346.88 MB/s`** | `427,445 B/op` | `30 allocs/op` |

## 3. Key Optimizations Applied

1. **Copy-on-Write Compiled Route Table (`atomic.Pointer[compiledTable]`):** Static routes resolve in `26.80 ns/op` with `0 B/op` and `0 allocs/op` via lock-free map lookup; parameterized routes use a stack-allocated `[8]kvPair` scratch array before constructing the final parameter map.
2. **Tiered `BufferPool` (`4 KiB`, `64 KiB`, `1 MiB`):** Length-prefixed and line framers coalesce header + payload writes into a single pooled contiguous slice to avoid multiple `write()` syscalls while refusing to retain spike buffers larger than `1 MiB`.
3. **Zero-Allocation Empty Metadata Path:** `Client.Call` skips allocating an outbound metadata map when `req.Meta` and `req.IdempotencyKey` are empty.
