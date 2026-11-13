# `rawgo-cache` Publication Readiness Checklist

## 1. Standalone Module & Dependency Compliance (Verified)

- **Local Module Path**: `github.com/ericsonweah/rawgo/primitives/cache` (Go `1.27`)
- **`go.mod` Directives**: Zero `require` directives, zero `replace` directives.
- **Third-Party & `golang.org/x/...` Dependencies**: **Zero** (verified via `go list -deps -test -json ./...` and `rawgo verify-deps`).
- **Sibling Primitive / MVC Dependencies**: **Zero** (copies ` primitives/cache` into an empty temp directory outside the repository and runs `GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race ./...` via `scripts/verify_isolation.sh`).
- **Lifecycle Hygiene**: Importing `github.com/ericsonweah/rawgo/primitives/cache` starts zero goroutines, opens zero sockets/files, and creates zero global mutable state.

## 2. Quality, Security, Fuzzing & Performance Gates (Verified)

- [x] `go vet ./...` clean (`0` warnings).
- [x] `go test -race ./...` passes all 17 unit, concurrency, security, persistence, write-behind, coherence, and HTTP middleware suites.
- [x] Native Go fuzz targets (`FuzzEnvelopeCodecCompressionAndEncryption`, `FuzzFileBackendWire`, `FuzzNamespaceAndHTTPETagMatching`) executed across 12 workers with zero crashes or round-trip discrepancies.
- [x] Reproducible single-threaded, 12-core parallel, Zipf, bulk, TCP RESP, and disk benchmarks recorded in [PERFORMANCE.md](./PERFORMANCE.md).
- [x] Demonstrated in all 3 required consumption modes:
  1. Standalone `rawgo-cache` only (`examples/cache-showcase`).
  2. Multi-primitive standalone without MVC (`examples/standalone-showcase`).
  3. Integrated RawGo MVC composition (`mvc` + `examples/opsboard`).

## 3. Unresolved Public Metadata (User Decision Required Before External Push)

Per `AGENTS.md`, no external repository or module release has been published. Before tagging `v0.2.0` / `v1.0.0` publicly, supply:

1. **Owned Public Go Module Path** (e.g., `github.com/<org>/rawgo-cache` replacing placeholder `github.com/ericsonweah/rawgo/primitives/cache`).
2. **SPDX Open-Source or Commercial `LICENSE` File** authorized by the copyright holder.
3. **Target Git Remote & Release Signing Policy** for standalone module publication.
