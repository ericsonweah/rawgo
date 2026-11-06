# Performance Benchmarks & Asset Size Budgets (`rawgo-js`)

## 1. Browser Asset Sizes (`v1.0.0`)

| Asset Entrypoint | Purpose | Raw Size (Bytes) | Fingerprinted Name | SHA-256 SRI |
|---|---|---|---|---|
| `diagnostics.mjs` | Opt-in bounded telemetry & redaction | `3,875 B` (3.78 KiB) | `diagnostics.da8833e5cd0b.mjs` | `sha256-2ogz5c0LOQko9YUtlxG4MzkiwOI1XY57TlG2ECTmR4o=` |
| `rawgo-js.mjs` | Unified ES module facade & `createApp` | `3,957 B` (3.86 KiB) | `rawgo-js.c81bfbeb193d.mjs` | `sha256-yBv76xk9DY3E6YzIuTeoDcJN05VwiHc3OmSinjdb2Ns=` |
| `reactivity.mjs` | Signals, computed, effects, batching, scopes | `11,484 B` (11.21 KiB) | `reactivity.ea3525a7da93.mjs` | `sha256-6jUlp9qTIjmKj/8LjLbgc07gl3eCA1/i0EfRjUKtnAk=` |
| `http.mjs` | Bounded request pool, cancellation, 422 forms | `16,325 B` (15.94 KiB) | `http.d9894db56cc1.mjs` | `sha256-2YlNtWzBm5CenUH/dT3zRIzv8lBSZKdGQJobga7Q6Uc=` |
| `dom.mjs` | HTML/URL sanitizer, CSP expression parser, a11y | `26,937 B` (26.31 KiB) | `dom.343d8606f5f8.mjs` | `sha256-ND2GBvX4neN/yhzUIclQlp3ugXFXuJ+ctorRXPoZUCQ=` |
| `enhance.mjs` | Scoped mount, declarative bindings, partial nav | `33,376 B` (32.59 KiB) | `enhance.7986fadee6b5.mjs` | `sha256-eYb63ua1iHxbidbPcjvi2bR32L/yIRiP8MaBYWWgxS8=` |
| `rawgo-js.iife.js` | Standalone classic `<script>` bundle (`window.RawGoJS`) | `100,982 B` (98.62 KiB) | `rawgo-js.f751cc137df9.iife.js` | `sha256-...` |

Applications that only need reactive state and signals can import `reactivity.mjs` (`11.21 KiB` raw) without loading the DOM sanitizer, HTTP pool, or progressive form/link enhancers.

## 2. Real-Browser Benchmarks (Headless Chrome 156 on macOS `darwin/amd64`)

Command:
```bash
cd primitives/js && GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -v -run TestBrowserHarnessInHeadlessChrome ./...
```

Environment:
- Host OS: `Darwin 24.6.0 x86_64`
- CPU: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz`
- Browser: `HeadlessChrome/156.0.8078.74`

| Workload | Measured Latency | Budget | Result |
|---|---|---|---|
| Cold mount of 100 bound elements (`200` reactive bindings) | `3.3 ms` | `< 25 ms` | PASS |
| `1,000` reactive signal updates + computed evaluation | `0.8 ms` | `< 10 ms` | PASS |
| `1,000` reactive DOM node updates (`10` writes × `100` bound nodes) | `8.0 ms` | `< 30 ms` | PASS |
| `50` sanitized partial HTML fragment swaps (`setSafeHTML`) | `2.9 ms` | `< 25 ms` | PASS |
| `50` full `mount()` + `unmount()` lifecycle cycles | `3.6 ms` | `< 25 ms` | PASS |
| Leaked listeners / effects after `50` mount/unmount cycles | `0 listeners / 0 effects` | `0` | PASS |

## 3. Go Server Helper Benchmarks (`go1.27.3 darwin/amd64`)

Command:
```bash
cd primitives/js && GOWORK=off GOPROXY=off go test -run=^$ -bench=. -benchmem ./...
```

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocs (`allocs/op`) |
|---|---|---|---|---|
| `BenchmarkSerializeState-12` | `61,050` | `19,106 ns/op` | `1,821 B/op` | `57 allocs/op` |
| `BenchmarkImportMapHTML-12` | `46,029` | `26,995 ns/op` | `9,638 B/op` | `64 allocs/op` |
| `BenchmarkAssetHandlerServe-12` | `367,519` | `3,156 ns/op` | `5,219 B/op` | `14 allocs/op` |
