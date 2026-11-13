# Release Readiness & Publication Checklist — `rawgo-routes` (`primitives/router` `v0.2.0`)

## 1. Module & Compatibility Summary

- **Candidate Module Path**: `github.com/ericsonweah/rawgo/primitives/router` (local pre-publication path)
- **Version**: `v0.2.0` (pre-`v1.0` minor bump reflecting removal of experimental `v0.2.0-rc1` embedded `WSRouter`/`TCPRouter`/`UDPRouter` servers in favor of pure `Dispatcher[M]`, plus hardened HTTP matching/security fixes)
- **Go Language Directive**: `go 1.27` (relies only on Go 1.22+ `net/http.Request.PathValue`/`SetPathValue` and Go 1.18+ generics/`sync/atomic.Pointer` from the Go standard library; `CGO_ENABLED=0`)
- **Verified Platform**: `darwin/amd64` (macOS Darwin 24.6.0 x86_64, Intel Core i9-8950HK, `go1.27.3`)
- **Unverified Platforms in This Local Run**: `linux/amd64`, `linux/arm64`, `darwin/arm64`, `windows/amd64` (implementation uses 100% OS-agnostic Go standard library packages with zero build tags or `syscall`/`unsafe` usage, so cross-platform behavior is expected to match pending CI matrix execution)

---

## 2. Executed Verification Checklist

- [x] **Zero Third-Party & Zero `golang.org/x` Dependencies**: `go.mod` contains zero `require` or `replace` directives; `go list -deps -test ./...` resolves exclusively to Go standard library packages (`CGO_ENABLED=0`).
- [x] **Zero Sibling RawGo Imports & Clean-Copy Standalone Isolation**: Copied `primitives/router` alone into `/tmp` outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` and an empty `GOMODCACHE`, built and tested both `primitives/router` and an external consumer module cleanly.
- [x] **Zero Side Effects on `import`**: No `init()` functions starting goroutines, opening sockets, or mutating global state.
- [x] **Unit, Regression, & Race-Detector Suite (`go test -race ./...`)**: Covers precedence, conflicts, host/IPv6/FQDN/TrustedHostPolicy, single-decode `%2F`/`%252F`, `.`/`..` and `//` defenses, `%ZZ`/NUL/oversize status codes, reverse URLs, middleware order & short-circuiting, capability-exact `ResponseWriter` (`httptest.NewServer` real SSE flush + `101` TCP hijack + negative interface assertions), concurrent dispatch + runtime snapshot swap, `Dispatcher[M]` modes, and stdlib-only WebSocket/framed-TCP/UDP boundary tests.
- [x] **Bounded Native Fuzzing (`fuzz_test.go`)**: Executed `FuzzHTTPPatternParse`, `FuzzHTTPNormalizeAndServe`, `FuzzReverseURL`, and `FuzzMessageDispatcher` (>165,000 combined executions, 0 crashes/leaks).
- [x] **Reproducible Benchmarks (`router_bench_test.go`)**: Pure matching vs `ServeHTTP`, apples-to-apples `net/http.ServeMux` comparisons, 10–1,000 route scaling, 12-core parallel contention, adversarial inputs, and `Dispatcher[M]` documented in [`PERFORMANCE.md`](PERFORMANCE.md).
- [x] **Standalone Showcase (`examples/routes-showcase`) & MVC Composition (`mvc`)**: Both compile and pass `-race` tests against the identical `v0.2.0` public API.
- [x] **Provenance & Documentation Complete**: `README.md`, `ARCHITECTURE.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`, `ORIGIN_AND_PROVENANCE.md`, and local candidate `LICENSE`.

---

## 3. Unresolved Public Release Blockers (Require User Authorization)

Per `AGENTS.md`, no external publishing actions have been taken. Before tagging or publishing externally, the user must supply:

1. **Final Public Module Path & Repository URL**: Confirm owned public path (e.g., `github.com/<owner>/rawgo-routes` or `github.com/<owner>/rawgo/primitives/router`) to replace `github.com/ericsonweah/rawgo/primitives/router`.
2. **Copyright Holder & License Confirmation**: Confirm final copyright line and SPDX license grant for [`LICENSE`](LICENSE).
3. **Cross-OS CI Execution & Release Authorization**: Run the reproducible test/fuzz commands on target Linux/macOS-ARM64/Windows runners and authorize git tag creation / module publication.
