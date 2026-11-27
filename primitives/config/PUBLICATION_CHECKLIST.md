# Publication Readiness Checklist (`rawgo-config`)

**Proposed Candidate Version:** `v0.2.0`
**Current Module Path (Local Placeholder):** `github.com/ericsonweah/rawgo/primitives/config`
**Supported Go Toolchain:** `go 1.27` (standard library only; `CGO_ENABLED=0` compatible)

## 1. Engineering & Verification Gates

- [x] **Zero Third-Party Dependencies**: `go.mod` contains zero `require` and zero `replace` directives; `go list -deps -test ./...` resolves exclusively to Go standard library packages and `github.com/ericsonweah/rawgo/primitives/config`.
- [x] **Zero Inter-Primitive Coupling**: Does not import `rawgo-dotenv`, `mvc`, or any sibling RawGo module.
- [x] **Isolated Build & Test Proof**: Verified in a temporary directory copy outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` and an empty `GOMODCACHE` (`sh scripts/verify_isolation.sh`).
- [x] **No Import Side Effects**: Package has zero `init()` functions, reads zero ambient files on import, never mutates `os.Environ()`, and spawns zero goroutines unless `Config.Watch` is explicitly called.
- [x] **Concurrency & Race Safety**: Verified under `go test -race ./...` across concurrent readers, `Secret()` calls, `Sub()` views, `OnChange` subscribers, `Replace`/`Reload`, and `Watcher` shutdown.
- [x] **Fuzzing**: Exercised `FuzzJSONAndInterpolation`, `FuzzStructDecodeAndValidation`, and `FuzzParseDotEnv` with native Go fuzzing, verifying crash freedom and secret redaction across generated error paths.
- [x] **Reproducible Benchmarks**: Captured before-and-after measurements (`PERFORMANCE.md`) against both `v0.1.0` and standard-library baselines.
- [x] **Standalone & MVC Proofs**: Verified in standalone `examples/config-showcase` and integrated `mvc` (`LoadFrameworkConfig`, `FrameworkConfig`, `rawgo config-check`).

## 2. Remaining External Metadata Blockers Before Public Hosting

Per `AGENTS.md`, no public repository URL, domain ownership, or open-source license grant has been authorized yet:

1. **Canonical Public Module Path**: Replace `module github.com/ericsonweah/rawgo/primitives/config` in `go.mod`, test imports, and documentation examples once the owner designates the canonical public module domain (e.g., `github.com/<org>/rawgo-config`).
2. **SPDX License File**: Add the owner-approved `LICENSE` file at the module root prior to tagging `v0.2.0` publicly.
3. **Remote Tagging & Publishing Authorization**: Do not `git tag` or push to a public proxy without explicit user authorization.
