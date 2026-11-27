# `rawgo-test` Performance & Benchmark Evidence

## 1. Benchmark Environment

- **Operating System / Arch**: macOS `15.8.1` (`Darwin 24.6.0 x86_64`, `darwin/amd64`)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical cores)
- **Go Toolchain**: `go version go1.27.3 darwin/amd64`
- **Command**:
  ```sh
  cd primitives/test && GOWORK=off GOPROXY=off go test -bench=. -benchmem -run=^$ ./...
  ```

---

## 2. Measured Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) | Notes |
| :--- | ---: | ---: | ---: | ---: | :--- |
| `BenchmarkEqualPass-12` | `5,028,726` | `294.1 ns/op` | `0 B/op` | `0 allocs/op` | Generic comparable fast path (`got == want`); zero reflection or formatting when passing |
| `BenchmarkDeepEqualStructPass-12` | `516,661` | `2,531 ns/op` | `440 B/op` | `26 allocs/op` | Cycle-safe reflective `DeepCompare` over nested struct + slice |
| `BenchmarkDiffStringsFailure-12` | `313,328` | `3,493 ns/op` | `1,128 B/op` | `21 allocs/op` | Bounded LCS unified line diff (`--- want` / `+++ got`) rendered only on failure |
| `BenchmarkHTTPHandlerClientGet-12` | `155,307` | `7,054 ns/op` | `8,633 B/op` | `39 allocs/op` | Full in-process `HTTPClient.GetJSON` request, recorder capture, cookie/CSRF scan |
| `BenchmarkParseTestJSONStream-12` | `54,006` | `23,479 ns/op` | `67,271 B/op` | `18 allocs/op` | Streaming NDJSON `go test -json` event parse + `SuiteReport` assembly |

---

## 3. Design Optimizations

1. **Deferred Formatting on Fast Paths**: `Equal`, `RequireEqual`, `NotEqual`, `True`, `False`, `NoError`, and `Error` evaluate the condition directly and construct formatted strings or line diffs only when a check fails.
2. **Bounded LCS Diffing**: `DiffStrings` uses dynamic programming LCS for human-readable diffs when `len(wantLines)*len(gotLines) <= 40,000` and degrades linearly to O(N) line-by-line comparison on larger inputs, preventing quadratic memory/CPU spikes on large payloads.
3. **In-Process Handler Mode by Default**: `NewHandlerClient` bypasses kernel TCP socket setup and ephemeral port exhaustion while `NewLoopbackServerClient` remains available when real wire HTTP/1.1 framing is under test.
