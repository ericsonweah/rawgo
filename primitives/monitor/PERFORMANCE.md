# Performance & Overhead Characterization — `rawgo-monitor` (`v0.2.0`)

Measured on `darwin/amd64` (`Intel(R) Core(TM) i7-9750H CPU @ 2.60GHz`, Go `1.27.3`) with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...`:

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) |
|---|---:|---:|---:|---:|
| `BenchmarkUninstrumentedHTTPBaseline-12` | `12,175,926` | `93.35 ns/op` | `48 B/op` | `1 allocs/op` |
| `BenchmarkMonitoredHTTPMinimal-12` | `123,771` | `9,473 ns/op` | `3,208 B/op` | `46 allocs/op` |
| `BenchmarkMonitoredHTTPFullTracing-12` | `84,966` | `13,941 ns/op` | `3,920 B/op` | `53 allocs/op` |
| `BenchmarkCounterHotPathParallel-12` | `52,223,115` | `24.33 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkHistogramObserve-12` | `58,505,056` | `20.47 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkSpanProbabilitySampled10Pct-12` | `619,432` | `1,878 ns/op` | `659 B/op` | `8 allocs/op` |
| `BenchmarkExporterBackpressure-12` | `11,013,681` | `109.8 ns/op` | `0 B/op` | `0 allocs/op` |

## Key Hot-Path Design Decisions
1. **Zero-Allocation Metric Recording**: Once a metric series is registered, `Counter.Inc()`, `Gauge.Set()`, and `Histogram.Observe()` use lock-free `sync/atomic` operations (`0 B/op`, `0 allocs/op`, ~`20–24 ns/op` under 12-core parallel contention).
2. **Fast-Path Identifier Validation & Hoisted Replacers**: `sanitizeIdentifier` uses a zero-allocation ASCII loop when identifiers are already valid, and Prometheus label/help escaping reuses package-level `strings.Replacer` instances, reducing monitored HTTP middleware allocations by over 90% (`37,184 B/op` -> `3,208 B/op`).
3. **Zero-Allocation Backpressure Shedding**: When an external telemetry sink slows down or stalls, `Monitor.EnqueueExport` performs a non-blocking `select` and increments an atomic drop counter in `109.8 ns/op` (`0 B/op`, `0 allocs/op`), ensuring zero tail-latency impact on application requests.
