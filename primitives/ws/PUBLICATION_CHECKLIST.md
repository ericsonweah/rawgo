# `rawgo-ws` (`github.com/ericsonweah/rawgo/primitives/ws`) Publication Checklist

| Check | Status | Verification Evidence |
| :--- | :--- | :--- |
| **1. Zero Third-Party Dependencies** | **PASS** | `go.mod` contains only `module github.com/ericsonweah/rawgo/primitives/ws` and `go 1.27`. Zero `require` or `replace` entries. |
| **2. Physical Isolation Build & Test** | **PASS** | Verified by `scripts/verify_isolation.sh`: copies `primitives/ws` to a temporary directory outside the repository and runs `GOWORK=off go test -race ./...`. |
| **3. RFC 6455 & RFC 7692 Conformance** | **PASS** | `ws_test.go` verifies opening handshakes, `OriginPolicy` CSWSH rejection, minimal length encodings, masking direction, interleaved control frames, UTF-8 validation (`1007`), wire close-code validation (`1002`), and `permessage-deflate` zip-bomb defense (`1009`). |
| **4. Race Detector Clean (`-race`)** | **PASS** | `GOWORK=off go test -race -v ./...` passes all 16 test suites (`ok github.com/ericsonweah/rawgo/primitives/ws`). |
| **5. Fuzz Testing Clean** | **PASS** | 5 fuzz targets (`FuzzReadFrame`, `FuzzDecodeEnvelope`, `FuzzOriginPolicy`, `FuzzRouterMatch`, `FuzzPermessageDeflate`) executed >195,000 combined iterations with 0 failures. |
| **6. Benchmarks Recorded** | **PASS** | Recorded in [`PERFORMANCE.md`](./PERFORMANCE.md) with `-benchmem`. |
| **7. Standalone Consumer Verified** | **PASS** | `examples/ws-showcase` consumes `github.com/ericsonweah/rawgo/primitives/ws` directly without MVC. |
| **8. MVC Integration Verified** | **PASS** | `mvc/ws_mvc.go` & `mvc/ws_mvc_test.go` integrate `rawgo-ws` through its public API without duplicating implementation. |
| **9. License & Documentation** | **PASS** | Includes [`LICENSE`](./LICENSE), [`README.md`](./README.md), [`SECURITY.md`](./SECURITY.md), [`PERFORMANCE.md`](./PERFORMANCE.md), and [`CHANGELOG.md`](./CHANGELOG.md). |

## Unresolved Public Metadata (Local Candidate Only)

- **Local Module Path**: `github.com/ericsonweah/rawgo/primitives/ws`
- **Target Version**: `v0.2.0`
- **Note**: Per `AGENTS.md`, no external module publishing or tag pushing is performed without explicit user authorization.
