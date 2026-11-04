# Performance Report & Benchmarks — `rawgo-http` (`primitives/http`)

## 1. Benchmark Environment

- **Operating System / Architecture**: `darwin/amd64` (`macOS`)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical cores)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**:
  ```bash
  cd primitives/http
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem .
  ```

---

## 2. Before vs. After Optimization & Stdlib `net/http` Baseline

We measured `rawgo-http` before and after introducing:
1. Lock-free `O(1)` static route fast-path lookup (`snap.staticFast`) in `Router.ServeHTTP`.
2. Zero-allocation `RawPath` / `strings.Contains(s, "..")` fast-path checks avoiding unnecessary `r.URL.EscapedPath()` re-escaping and `strings.ToLower` allocations on standard ASCII paths.
3. `sync.Pool` recycling for `paramKV` slices (`kvSlicePool`), pre-commit response buffers (`responseBufferPool`), and `gzip.Writer` instances (`gzipWriterPool`).

| Benchmark | Pre-Optimization (`rawhttp`) | Post-Optimization (`rawhttp`) | Stdlib `net/http` Baseline | Memory / Allocations (`rawhttp`) |
|---|---:|---:|---:|---:|
| `BenchmarkStaticRouting` | `266.8 ns/op` | **`134.7 ns/op` (1.98x faster)** | `280.4 ns/op` (`0 B/op`, `0 allocs/op`) | **`0 B/op`, `0 allocs/op`** |
| `BenchmarkDynamicRouting` | `501.6 ns/op` | **`449.2 ns/op` (1.12x faster)** | `537.8 ns/op` (`48 B/op`, `2 allocs/op`) | **`0 B/op`, `0 allocs/op`** |
| `BenchmarkJSONDecodeAndRespond` | `3,986 ns/op` | **`3,986 - 5,184 ns/op`** | `4,389 - 5,163 ns/op` (`5,873 B/op`, `21 allocs/op`) | `5,909 B/op`, `23 allocs/op` |
| `BenchmarkConcurrentServer` (12 cores) | `1,419 ns/op` | **`1,419 - 1,522 ns/op`** | — | `1,518 B/op`, `20 allocs/op` |
