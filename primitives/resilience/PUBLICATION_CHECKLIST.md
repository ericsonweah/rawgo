# Publication & Release Readiness Checklist — `rawgo-resilience`

## 1. Local Technical Qualification (Verified Complete)

- [x] **Zero Third-Party Dependencies**: `go.mod` contains `module github.com/ericsonweah/rawgo/primitives/resilience` and `go 1.27` with zero `require` or `replace` directives.
- [x] **Complete Standalone Isolation**: Verified in a temporary directory outside the repository (`cp -R primitives/resilience "$TMPDIR" && GOWORK=off GOPROXY=off go test -race ./...`).
- [x] **Zero Sibling Primitive Imports**: Does not import `rawgo-concurrency`, `rawgo-microservice`, `rawgo-reconcile`, `rawgo-security`, or `mvc`.
- [x] **Zero Side Effects on Import**: Package initialization starts zero goroutines, timers, or connections.
- [x] **Race-Free Concurrency & Fuzzing**:
  - `go test -race -v ./...`: All unit, stress, HTTP, and runnable `Example...` tests pass.
  - `go vet ./...`: Clean (`0` warnings).
  - Fuzzing (`FuzzParseRetryAfter`, `FuzzCircuitBreakerTransitions`, `FuzzRateLimiterReservations`, `FuzzRetryBackoffBounds`): Executed and verified with zero failures.
- [x] **Benchmark & Allocation Evidence**: Recorded in `PERFORMANCE.md`.
- [x] **Documentation & Provenance**:
  - `README.md`, `ORIGIN_AND_PROVENANCE.md`, `PERFORMANCE.md`, `SECURITY.md`, `CHANGELOG.md`, `LICENSE`.
- [x] **Standalone Consumer & MVC Integration**:
  - Standalone application verified in `examples/resilience-showcase`.
  - MVC composition verified in `mvc/resilience_mvc.go` and `mvc/resilience_mvc_test.go`.

## 2. External Publication Gates (Pending User Metadata Decision)

In accordance with standing repository policy (`AGENTS.md`), no remote repository or public module path has been invented or pushed. Before publishing `rawgo-resilience` externally, the project owner must supply:

1. **Final Public Module Path**: Replace local development path `github.com/ericsonweah/rawgo/primitives/resilience` with the owner-authorized public module path.
2. **Copyright Holder & Final License Confirmation**: Replace placeholder copyright metadata in `LICENSE` if different from the repository default.
3. **Signed Release Tag**: Tag `v0.1.0` on the authorized remote repository once remote credentials and publishing authority are provided.
