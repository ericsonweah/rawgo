# Performance Methodology & Reproducible Benchmarks — `rawgo-routes` (`primitives/router` `v0.2.0`)

## 1. Environment & Reproduction Command

- **OS / Architecture**: `darwin/amd64` (macOS Darwin 24.6.0 x86_64)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64` (`CGO_ENABLED=0`, `GOWORK=off`, `GOPROXY=off`)

```bash
cd primitives/router
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOTOOLCHAIN=local \
  go test -run=^$ -bench=. -benchmem -benchtime=250ms .
```

### Methodology & Scope Limits

1. **Pure Matching vs `ServeHTTP`**: `BenchmarkPureMatch_*` benchmarks `MatchHTTP` directly without handler, `ResponseWriter`, or context-allocation overhead, isolating matcher cost from HTTP wrapper work.
2. **Apples-to-Apples `net/http.ServeMux` Comparison**: `BenchmarkServeHTTP_*` compares `router.Router` against Go 1.27's `net/http.ServeMux` using identical no-op handlers and in-memory `ResponseWriter` stubs. Feature differences are labelled explicitly below (`Router` performs single-pass `%ZZ`/NUL/control/dot-segment inspection, `MaxBodyBytes` check, capability-exact `ResponseWriter` pooling, and optional `ParamsFromContext` allocation on every request, whereas `ServeMux` skips proxy/control/body/capability tracking).
3. **Host Load Variance**: Wall-clock `ns/op` on shared developer laptops varies by ~10–15% with thermal state; `B/op` and `allocs/op` are deterministic and asserted in `router_test.go` / `dispatch_test.go` via `testing.AllocsPerRun`.

---

## 2. Pure HTTP Matching (`MatchHTTP`, Excluding Handler & Wrapper Overhead)

| Benchmark (`25 routes` registered unless noted) | Time (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Notes |
| :--- | ---: | ---: | ---: | :--- |
| `BenchmarkPureMatch_StaticHit-12` | `120.3 ns/op` | `0 B/op` | `0 allocs/op` | `O(1)` static map + pre-match target guard |
| `BenchmarkPureMatch_TwoParams-12` | `365.3 ns/op` | `0 B/op` | `0 allocs/op` | `/api/v1/orgs/:orgID/projects/:projectID` |
| `BenchmarkPureMatch_RegexConstraintHit-12` | `556.8 ns/op` | `0 B/op` | `0 allocs/op` | `/invoices/{year:[0-9]{4}}/{id:[0-9]+}` |
| `BenchmarkPureMatch_HostDiscrimination-12` | `378.7 ns/op` | `24 B/op` | `1 allocs/op` | `{tenant}.api.example.com` capture slice |
| `BenchmarkPureMatch_Miss404-12` | `455.7 ns/op` | `0 B/op` | `0 allocs/op` | Miss + `405` candidate method scan |

---

## 3. End-to-End `ServeHTTP` vs Go Standard Library `net/http.ServeMux`

| Workload | `rawgo-routes` `v0.2.0` | Go `net/http.ServeMux` | Feature / Overhead Difference |
| :--- | ---: | ---: | :--- |
| **Static Hit (`GET /api/v1/health`)** | `267.5 ns/op` (`0 B/op`, `0 allocs/op`) | `171.9 ns/op` (`0 B/op`, `0 allocs/op`) | `Router` adds `inspectIncomingTarget` (`400`/`414`/`.`/`..`) + pooled capability-exact `ResponseWriter` |
| **2-Param Hit (`r.PathValue` only, `DisableContextParams: true`)** | `718.0 ns/op` (`0 B/op`, `0 allocs/op`) | `711.7 ns/op` (`48 B/op`, `2 allocs/op`) | Parity in latency (`~715 ns`); **`0 allocs/op` vs `2 allocs/op`** in `ServeMux` |
| **2-Param Hit (Default `ParamsFromContext` + `r.PathValue`)** | `1085 ns/op` (`512 B/op`, `2 allocs/op`) | `711.7 ns/op` (`48 B/op`, `2 allocs/op`) | Default mode allocates per-request `context.WithValue` (`MatchedRoute` + `Params`) |
| **`404 Not Found` Miss** | `1342 ns/op` (`48 B/op`, `3 allocs/op`) | `3141 ns/op` (`400 B/op`, `22 allocs/op`) | **`2.3x` faster, `8.3x` fewer bytes** |
| **`405 Method Not Allowed` + `Allow` Header** | `2331 ns/op` (`408 B/op`, `8 allocs/op`) | `3220 ns/op` (`336 B/op`, `16 allocs/op`) | **`1.38x` faster, `2x` fewer allocations** |

---

## 4. Route-Table Scaling, Parallel Contention, & Adversarial Inputs

| Benchmark | Time (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Takeaway |
| :--- | ---: | ---: | ---: | :--- |
| `BenchmarkRouteScale_RawGo/routes_10-12` | `456.2 ns/op` | `0 B/op` | `0 allocs/op` | Hit final dynamic route of 10 |
| `BenchmarkRouteScale_RawGo/routes_100-12` | `503.6 ns/op` | `0 B/op` | `0 allocs/op` | Hit final dynamic route of 100 |
| `BenchmarkRouteScale_RawGo/routes_500-12` | `617.9 ns/op` | `0 B/op` | `0 allocs/op` | Faster than `StdServeMux_500` (`661.9 ns/op`, `16 B/op`, `1 alloc/op`) |
| `BenchmarkRouteScale_RawGo/routes_1000-12` | `571.5 ns/op` | `0 B/op` | `0 allocs/op` | `O(path segments)` scaling across 1,000 dynamic routes |
| `BenchmarkParallelContention_ServeHTTP-12` | `365.5 ns/op` | `256 B/op` | `1 allocs/op` | 12-core `b.RunParallel` over lock-free `atomic.Pointer` snapshot |
| `BenchmarkAdversarial_DotTraversalReject-12` | `823.6 ns/op` | `48 B/op` | `3 allocs/op` | Constant-time `404` rejection of `/files/a/b/c/%2e%2e/secret` |
| `BenchmarkAdversarial_MalformedPercentEscape-12` | `609.6 ns/op` | `48 B/op` | `3 allocs/op` | Early `400` rejection before radix traversal |

---

## 5. Pure Generic Message Dispatcher (`Dispatcher[M]`)

| Benchmark | Time (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) | Pattern |
| :--- | ---: | ---: | ---: | :--- |
| `BenchmarkDispatcher_StaticHit-12` | `127.1 ns/op` | `0 B/op` | `0 allocs/op` | `system.ping` (`DisableContextParams: true`) |
| `BenchmarkDispatcher_DynamicTopicHit-12` | `354.3 ns/op` | `192 B/op` | `1 allocs/op` | `room.:room.member.:user.typing` (with `DispatchParam(ctx, ...)`) |
| `BenchmarkDispatcher_CommandWildcardHit-12` | `597.0 ns/op` | `240 B/op` | `2 allocs/op` | `KV SET :ns/:key *payload` (`KeyModeCommand`) |
