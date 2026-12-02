# Performance, Composition Overhead & Runtime Telemetry — `rawgo-mvc` & `mvc/core`

## Environment

- **OS / Architecture**: macOS `24.6.0` (`darwin/amd64`, `CGO_ENABLED=0`)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64`

## Reproduce Commands

```sh
# 1. Lean mvc/core Tier A (Serial C=1) & Tier B (Multi-Core RunParallel)
cd mvc/core
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go test -run='^$' -bench='^BenchmarkTier' -benchmem -benchtime=250ms -count=3 .

# 2. Lean mvc/core Tier C (Multi-Connection Socket Load + runtime/metrics GC STW & RSS Soak)
#    Set RAWGO_SOAK_DURATION=24h on Linux for extended steady-state soak verification.
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go test -v -count=1 -run '^TestCoreMultiClientLoadAndGCSoakTelemetry$' .

# 3. Full 292-primitive mvc Tier A & Tier B
cd ../
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go test -run='^$' \
  -bench='^Benchmark(DirectPrimitiveOperation|MVCOperationExecution|MVCTypedOperationExecution|MVCHTTPEndToEnd|MVCHTTPEndToEndPrebuilt|TierB_Parallel_MVCHTTPEndToEnd)$' \
  -benchmem -benchtime=250ms -count=3 .
```

---

## Tier A — Single-Core Serial Cost (`C=1`, `ns/op`, `B/op`, `allocs/op`)

Strictly single-goroutine per-call CPU and heap cost without multi-core `RunParallel` aggregation or socket RTT serialization.

| Layer & Benchmark | Pre-Optimization Baseline | Optimized (`CGO_ENABLED=0`) | Serial Rate (`ops/sec`) | Heap (`B/op`) | Allocs (`allocs/op`) | Notes |
| :--- | ---: | ---: | ---: | ---: | ---: | :--- |
| `mvc/core`: `DirectTypedOp` | — | **`12.23 ns/op`** | `81,766,000` | **`0 B/op`** | **`0`** | Direct typed struct check + `event.Bus.RecordUnmatchedFast`. |
| `mvc/core`: `CoreTypedOperation` | — | **`35.61 ns/op`** | `28,082,000` | **`0 B/op`** | **`0`** | `core.ExecuteTypedOperation[In, Out]` via lock-free `atomic.Pointer` snapshot. |
| `mvc/core`: `CoreOperation` | — | **`78.54 ns/op`** | `12,732,000` | **`16 B/op`** | **`1`** | `core.App.ExecuteOperation` (`map[string]any`). |
| `mvc`: `DirectPrimitiveOperation` | `562.9 ns/op` | **`463.3 ns/op`** | `2,158,000` | **`144 B/op`** | **`3`** | Standalone `validation.Validate` + `event.Dispatcher.Publish`. |
| `mvc`: `MVCTypedOperationExecution` | — | **`1,107 ns/op`** | `903,300` | **`663 B/op`** | **`7`** | `mvc.ExecuteTypedOperation` across full 292-primitive audit/event bus. |
| `mvc`: `MVCOperationExecution` | `7,767 ns` (`2,275 B` / `13`) | **`1,432 ns/op`** | `698,300` | **`1,063 B/op`** | **`10`** | **5.4x faster**, **2.1x less heap** vs. baseline. |
| `mvc/core`: `CoreHTTPAPI_PrebuiltReq` | — | **`7,661 ns/op`** | `130,530` | **`4,046 B/op`** | **`24`** | Pure `mvc/core` HTTP stack (router + security headers + session + Bearer + CSRF bypass + typed op). |
| `mvc/core`: `CoreHTTPAPI_Httptest` | — | **`13,638 ns/op`** | `73,320` | **`10,286 B/op`** | **`42`** | Includes `httptest.NewRequest` + `NewRecorder` (`6.2 KB` / `18 allocs` harness cost). |
| `mvc`: `MVCHTTPEndToEndPrebuilt` | — | **`26,150 ns/op`** | `38,240` | **`9,495 B/op`** | **`54`** | Pure full-`mvc` HTTP stack (W3C telemetry + SLO monitor + security + auth + typed op). |
| `mvc`: `MVCHTTPEndToEnd` (`httptest`) | `101,487 ns` (`50,739 B` / `246`) | **`37,650 ns/op`** | `26,560` | **`19,965 B/op`** | **`80`** | **2.7x faster**, **2.5x less heap**, **3.1x fewer allocs** via lazy `ThemeCoordinator` resolver. |
| `mvc/core`: `CoreViewRender` | — | **`70,668 ns/op`** | `14,150` | **`23,056 B/op`** | **`300`** | Full HTML Blade `@extends('layouts/theme')` render through lazy `RenderOptionsResolver`. |

---

## Tier B — Multi-Core In-Process Parallel Throughput (`b.RunParallel`, `GOMAXPROCS=12`, Non-Race)

| Layer & Benchmark | Parallel `ns/op` | Aggregate Throughput (`ops/sec` / `req/sec`) | Heap (`B/op`) | Allocs (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: |
| `primitives/router` + `TokenSigner`: `RouterBaselineHTTP` | `959.8 ns/op` | **`1,041,880 req/sec`** | `896 B/op` | `4` |
| `mvc/core`: `CoreTypedOperation` | `37.95 ns/op` | **`26,350,000 ops/sec`** | **`0 B/op`** | **`0`** |
| `mvc/core`: `CoreHTTPAPI` | `2,831 ns/op` | **`353,230 req/sec`** | `3,963 B/op` | `22` |
| `mvc`: `TierB_Parallel_MVCHTTPEndToEnd` | `16,329 ns/op` | **`61,240 req/sec`** | `8,707 B/op` | `52` |

---

## Tier C — Multi-Connection Loopback Socket Load & `runtime/metrics` GC STW / RSS Telemetry

Measured over real `net.Listener` TCP and TLS 1.3 HTTP/2 sockets with concurrent keep-alive `http.Client` worker pools (`c=64` and `c=128`), followed by a 32-worker mid-flight `context.Context` cancellation churn wave and `app.Shutdown(ctx)` leak verification (`mvc/core/soak_and_load_test.go`).

| Workload | Protocol | Conns | Sustained `Req/sec` | Latency `p50` | Latency `p95` | Latency `p99` | GC STW `p50` | GC STW `p99` | Live Heap | OS RSS |
| :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `router` + `net/http` (Bearer JSON Ping) | HTTP/1.1 | `64` | **`61,438–82,681`** | `541–699 µs` | `1.85–2.40 ms` | `2.68–3.48 ms` | `80.8–90.1 µs` | **`324–404 µs`** | `5.4–7.4 MiB` | `31.9–32.3 MiB` |
| `mvc/core` (Bearer + Typed Op JSON Ping) | HTTP/1.1 | `64` | **`42,643–56,812`** | `771–887 µs` | `2.62–3.71 ms` | `3.66–6.06 ms` | `106–120 µs` | **`308–400 µs`** | `5.7–7.7 MiB` | `34.2–34.7 MiB` |
| `mvc/core` (Bearer + Typed Op JSON Ping) | HTTP/1.1 | `128` | **`47,359–62,088`** | `1.32–1.68 ms` | `4.12–5.98 ms` | `5.97–8.55 ms` | `65.5–98.3 µs` | **`319–713 µs`** | `8.1–9.1 MiB` | `42.5–44.6 MiB` |
| `mvc/core` (TLS 1.3 + HTTP/2 JSON Ping) | TLS+H2 | `64` | **`27,908–32,816`** | `1.46–1.68 ms` | `2.63–3.12 ms` | `3.95–4.07 ms` | `89.5–108.7 µs` | **`232–249 µs`** | `5.4–6.3 MiB` | `47.5–49.4 MiB` |
| `mvc/core` + `sqlite` WAL Page20 (20 rows/req) | HTTP/1.1 | `64` | **`5,559`** (`111k rows/s`) | `8.99 ms` | `27.23 ms` | `38.41 ms` | `126.0 µs` | **`909.6 µs`** | `11.4 MiB` | `51.1 MiB` |
| `mvc/core` + `sqlite` WAL Page20 + Durable Queue (`fsync`) | HTTP/1.1 | `64` | **`706–763`** | `59.8–63.0 ms` | `180–204 ms` | `244–302 ms` | `197 µs` | `20.8–33.1 ms` | `9.6–14.0 MiB` | `48.6–52.8 MiB` |

- **Post-Drain Resource Leak Proof** (after 6 multi-connection socket runs + 480 mid-flight client context cancellations + `app.Shutdown`):
  - **Goroutines**: `2` baseline -> **`2`** post-drain (**0 leaked goroutines**)
  - **Open File Descriptors**: `6` baseline -> **`6`** post-drain (**0 leaked FDs**)
  - **Checksum Integrity**: All root governance files in `SHA256SUMS.txt` remain untouched.

---

## Tier D — External OS-Process (`ab -k`) & Multi-Socket Comparison (`c=64, 128, 256`)

Reproducible via `sh scripts/run_external_load_and_soak.sh` (`mvc/external_load_bench_test.go`), comparing Go 1.27 stdlib `net/http.ServeMux`, `primitives/router`, `primitives/unified` (multiprotocol L4/L7 classifier + HTTP/1.1 & TLS 1.3 HTTP/2), `mvc/core`, and full `mvc`:

| Server / Framework | External `ab -k` (`c=64`) | External `ab -k` (`c=128`) | Multi-Socket (`c=64`) | Multi-Socket (`c=128`) | Multi-Socket (`c=256`) | `ab` `p50 / p99` (`c=64`) |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| Go 1.27 stdlib `net/http.ServeMux` | `62,456 req/s` | `64,760 req/s` | `74,314 req/s` | `81,269 req/s` | `70,951 req/s` | `1.0 / 2.0 ms` |
| RawGo `primitives/router` | **`73,297 req/s`** | **`66,401 req/s`** | **`82,696 req/s`** | `76,397 req/s` | **`71,570 req/s`** | `1.0 / 2.0 ms` |
| RawGo `primitives/unified` (L4+L7 HTTP/1.1) | `58,973 req/s` | **`66,615 req/s`** | `74,703 req/s` | `74,662 req/s` | `65,692 req/s` | `1.0 / 3.0 ms` |
| RawGo `primitives/unified` (TLS 1.3 + HTTP/2) | — | — | `30,508 req/s` | `29,759 req/s` | **`38,760 req/s`** | — |
| RawGo `mvc/core` (Auth + Sec + TypedOp) | `42,552 req/s` | `40,138 req/s` | `57,933 req/s` | `46,285 req/s` | `47,845 req/s` | `1.0 / 3.0 ms` |
| RawGo full `mvc` (292-prim + Trace + SLO) | `21,763 req/s` | `21,978 req/s` | `22,503 req/s` | `24,418 req/s` | `23,841 req/s` | `2.0 / 10.0 ms` |

### Periodic Steady-State Soak Time-Series (`mvc/core` + `sqlite` WAL Page20 Read, `c=64`, `9.0s`, `45,001` Queries)

| Elapsed (`s`) | Cumulative Reqs | Interval `Req/s` | GC Cycles | STW `p50` (`µs`) | STW `p99` (`µs`) | Live Heap (`MiB`) | OS RSS (`MiB`) | Goroutines | Open FDs |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `2.3` | `10,874` | `4,819` | `262` | `154.1` | `835.6` | `16.35` | `76.46` | `329` | `141` |
| `4.5` | `22,579` | `5,208` | `286` | `161.7` | `486.7` | `13.66` | `76.63` | `334` | `141` |
| `6.8` | `33,835` | `5,005` | `275` | `167.1` | `513.6` | `14.61` | `76.76` | `325` | `141` |
| `9.0` | `45,001` | `4,955` | `272` | `162.8` | `453.0` | `15.34` | `76.82` | `301` | `141` |

