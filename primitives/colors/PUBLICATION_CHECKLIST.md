# `rawgo-colors` Publication & Release Checklist

## 1. Verified Engineering Criteria

- [x] **Zero Third-Party or Sibling Dependencies**: `go.mod` declares only `module github.com/ericsonweah/rawgo/primitives/colors` and `go 1.27` with zero `require` or `replace` directives.
- [x] **Reverse Primitive Independence**: `primitives/console`, `primitives/logger`, and `primitives/highlight` have zero dependency on `rawgo-colors`.
- [x] **Zero Import Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/colors` runs no `init()` functions, starts no goroutines, reads no environment variables, and mutates no terminal state.
- [x] **Isolated Out-of-Tree Build & Test Proof**: Verified in an isolated temporary directory outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Cross-Platform Compilation (`CGO_ENABLED=0`)**: Verified for `darwin/amd64`, `linux/amd64`, and `windows/amd64`.
- [x] **Race Detector, Fuzzing, & Benchmarks**: Passed `go test -v -race ./...`, native fuzzing (`FuzzSanitize`, `FuzzStyleNestedRender`), and memory/throughput benchmarks (`PERFORMANCE.md`).
- [x] **Standalone Consumer & MVC Composition**: Verified via `examples/colors-showcase` (both inside and outside the workspace) and `mvc/colors_mvc_test.go`.

## 2. Remaining External Release Blockers (Owner-Controlled Metadata)

Per `AGENTS.md`, no remote repository owner, canonical public module path, or copyright holder identity has been supplied for external publication:
1. Replace the provisional module path `github.com/ericsonweah/rawgo/primitives/colors` in `go.mod`, tests, and examples with the owner's canonical public module path (e.g., `github.com/<owner>/rawgo-colors`).
2. Replace `<COPYRIGHT HOLDER>` in `LICENSE` with the legal copyright owner.
3. Tag `v0.1.0` in the public repository and verify `go get <public-module-path>@v0.1.0`.
