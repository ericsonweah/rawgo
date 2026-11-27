# Publication & Release Readiness Checklist — `rawgo-redis`

> [!IMPORTANT]
> **Current Status**: **Locally Verified & Publication-Ready Candidate (`v0.1.0`), Unpublished**.
> Per [`AGENTS.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/AGENTS.md), no public repository owner, canonical domain module path, license grant, or publishing credentials have been supplied. Do **not** tag/publish externally until those metadata items are explicitly supplied by the project owner.

---

## 1. Completed Engineering & Verification Gates

- [x] **Zero Third-Party Dependencies**: `primitives/redis/go.mod` contains zero `require` and zero `replace` directives; verified via `go list -deps -test -json ./...` and `rawgo verify-deps` (`golang.org/x/...` absent).
- [x] **Standalone Module Isolation**: Verified by [`scripts/verify_isolation.sh`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/scripts/verify_isolation.sh) copying `primitives/redis` into an isolated temporary directory outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Cross-Platform Pure-Go Portability**: Verified `CGO_ENABLED=0` on `darwin/amd64` and cross-compiled cleanly for `GOOS=windows GOARCH=amd64` (`conncheck_unix.go` / `conncheck_other.go`).
- [x] **No Import/Init Side Effects**: Package has zero `init()` functions; `NewClient`, `NewSentinelClient`, and `NewClusterClient` open zero network sockets or background goroutines until explicit `Connect(ctx)` or command execution.
- [x] **Race Detector & Goroutine Leak Checks**: Passed `go test -race ./...` across offline `MiniServer` and live operational Redis servers with deterministic `Close()` cleanup verification.
- [x] **Native Go Fuzzing**: Passed `FuzzRESPReader`, `FuzzParseURLAndRedaction`, and `FuzzClusterSlotAndKeyExtraction`.
- [x] **Multi-Version Live Operational Redis Verification**: Passed against both **Redis `6.2.18`** and **Redis `8.10.2`** (Standalone RESP2/RESP3, ACLs, Functions, Streams/PEL, TLS 1.3, Sentinel live failover, and 3-master Cluster `-MOVED`/`-ASK`).
- [x] **Ordinary Go Standalone Showcase**: Verified in [`examples/redis-showcase`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/examples/redis-showcase) with zero MVC imports.
- [x] **Optional MVC Composition**: Verified in [`mvc/redis_integration.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/mvc/redis_integration.go) and [`mvc/mvc_test.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/mvc/mvc_test.go) using only public `rawgo-redis` APIs.
- [x] **Documentation Suite**: [`README.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/README.md), [`ARCHITECTURE.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/ARCHITECTURE.md), [`SECURITY.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/SECURITY.md), [`PERFORMANCE.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/PERFORMANCE.md), and [`CHANGELOG.md`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/CHANGELOG.md).

---

## 2. Unresolved External Metadata Required Before Public Release

1. **Canonical Public Go Module Path**: Replace placeholder `module github.com/ericsonweah/rawgo/primitives/redis` in [`go.mod`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/redis/go.mod) once the owner selects the public module domain (e.g., `github.com/<org>/rawgo-redis` or custom vanity domain).
2. **SPDX License File**: Add the owner-authorized `LICENSE` file at the module root.
3. **Signed VCS Tag**: Create annotated tag `v0.1.0` (or `primitives/redis/v0.1.0` if published from a monorepo) only when authorized to publish.

---

## 3. Semantic Versioning & Compatibility Policy

- **Pre-`v1.0.0` (`v0.x.y`)**: Public exported types (`Client`, `Options`, `Value`, `Commands`, `Pipeline`, `Tx`, `PubSub`, `SentinelClient`, `ClusterClient`, `Lock`, `StreamWorker`, `Executor`, `Hook`, `MetricsSnapshot`) are treated as stable contracts; breaking changes prior to `v1.0.0` will only occur to fix security or data-safety defects and will be documented in `CHANGELOG.md`.
- **`v1.0.0+`**: Strict SemVer 2.0 — exported signatures, error sentinel behavior (`ErrNil`, `ErrPoolExhausted`, `ErrClosed`, `ErrCrossSlot`, `ErrLockNotAcquired`, `ErrAmbiguousOutcome`), and wire defaults will remain backward-compatible across all `v1.x` releases.
- **Supported Go Toolchain**: Go `1.27+` (matching the workspace standard toolchain; uses only standard library packages available in modern Go releases).
