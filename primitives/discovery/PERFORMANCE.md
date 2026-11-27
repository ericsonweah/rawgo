# Performance & Benchmark Evidence — `rawgo-discovery`

## Environment
- **OS / Arch**: `darwin/amd64` (macOS)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical cores)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**:
  ```sh
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench=. -benchmem -run=^$ ./...
  ```

## Measured Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) | Notes |
| --- | ---: | ---: | ---: | ---: | --- |
| `BenchmarkRegisterAndRenew-12` | `804,879` | `1,517 ns/op` | `784 B/op` | `5 allocs/op` | Lease renewal with ownership/generation verification and caller-safe deep clone |
| `BenchmarkResolveCatalogSizes/Instances_10-12` | `68,926` | `14,829 ns/op` | `20,200 B/op` | `58 allocs/op` | Authoritative resolve + filter + sort + caller-safe deep clone of 10 instances |
| `BenchmarkResolveCatalogSizes/Instances_50-12` | `16,606` | `74,032 ns/op` | `88,424 B/op` | `260 allocs/op` | Authoritative resolve + filter + sort + caller-safe deep clone of 50 instances |
| `BenchmarkResolveCatalogSizes/Instances_200-12` | `3,752` | `322,597 ns/op` | `353,484 B/op` | `1,012 allocs/op` | Authoritative resolve + filter + sort + caller-safe deep clone of 200 instances |
| `BenchmarkCachingResolverHit-12` | `635,566` | `1,675 ns/op` | `1,224 B/op` | `9 allocs/op` | Bounded `CachingResolver` fresh hit with caller-safe deep clone |
| `BenchmarkExpireStale-12` | `619,657` | `2,256 ns/op` | `0 B/op` | `0 allocs/op` | Monotonic elapsed-time expiry sweep across 64 active instances |
| `BenchmarkWatchFanOutReadWriteMix-12` | `488,451` | `2,500 ns/op` | `1,151 B/op` | `6 allocs/op` | Parallel 90% Resolve / 10% Renew workload with 8 concurrent filtered watchers |

## Design Trade-Offs & Limitations
1. **Caller-Safe Deep Cloning vs Zero-Copy Pointers**: Every `Resolve`, `Get`, `Register`, `Renew`, and `WatchEvent` returns deep-cloned `Instance`, `[]Endpoint`, and `map[string]string` structures so callers can never mutate internal catalog records or trigger data races. This accounts for the linear allocation scaling in `BenchmarkResolveCatalogSizes`.
2. **Non-Blocking Watch Fan-Out**: Watch event delivery uses non-blocking channel sends with a reserved terminal slot for `EventResyncRequired` so a stalled or slow consumer never blocks `Register`, `Renew`, `Update`, or `Resolve`.
