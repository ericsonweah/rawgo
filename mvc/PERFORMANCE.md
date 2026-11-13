# Performance & Composition Overhead — `rawgo-mvc` (`github.com/ericsonweah/rawgo/mvc`)

## Environment

- **OS / Architecture**: macOS `24.6.0` (`darwin/amd64`)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64`

## Reproduce Command

```sh
cd /Users/ericsonweah/sites/projects/GoLang/RawGo/mvc
GOWORK=off GOPROXY=off go test -bench='Benchmark(DirectPrimitiveOperation|MVCOperationExecution|MVCHTTPEndToEnd)' -benchmem -benchtime=200ms -run='^$' .
```

## Recorded Results (`mvc/mvc_bench_test.go`)

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) | What Is Measured |
|---|---:|---:|---:|---:|---|
| `BenchmarkDirectPrimitiveOperation-12` | `32,208` | `9,300 ns/op` | `6,067 B/op` | `15 allocs/op` | Direct standalone `primitives/validation.Validate` + `primitives/event.Dispatcher.Publish` without `mvc.App`. |
| `BenchmarkMVCOperationExecution-12` | `19,417` | `11,563 ns/op` | `7,136 B/op` | `28 allocs/op` | Identical validation + event publication through `mvc.App.ExecuteOperation` (includes operation lookup, latency measurement, W3C trace enrichment middleware, and `app.Metrics` counters). |
| `BenchmarkMVCHTTPEndToEnd-12` | `2,990` | `97,806 ns/op` | `16,402 B/op` | `170 allocs/op` | End-to-end HTTP `POST /api/deploy` through `mvc.App.ServeHTTP` (`Observe` span, APM `Monitor`, `SecurityHeaders`, `Session`, HMAC `Bearer` token verification, `Router` dispatch, and `ExecuteOperation`). |

## Analysis

1. **In-Process Operation Composition Overhead**: Calling a shared business operation via `app.ExecuteOperation` adds **`~2.26 µs`** (`1,069 B/op`, `13 allocs/op`) over raw standalone primitive calls while providing automatic operation duration timing, `operation.completed`/`operation.failed` telemetry events, W3C trace context enrichment, and Prometheus-compatible metric counters.
2. **Benchmark Timer Discipline**: Because `mvc.App.Shutdown` flushes durable WAL stores and rotating logs on teardown, benchmarks in `mvc/mvc_bench_test.go` call `b.StopTimer()` immediately after the benchmark loop before `defer app.Shutdown(ctx)` runs.
