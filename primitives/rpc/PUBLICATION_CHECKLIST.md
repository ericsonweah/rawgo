# `rawgo-rpc` Standalone Publication Checklist (`v0.1.0` Candidate)

| Check | Status | Evidence |
| :--- | :--- | :--- |
| **1. Zero Third-Party & Zero Sibling Dependencies** | **PASS** | `primitives/rpc/go.mod` contains only `module github.com/ericsonweah/rawgo/primitives/rpc` and `go 1.27`. Verified via `scripts/verify_isolation.sh` and `rawgo verify-deps`. |
| **2. Isolated Build & Test (`GOWORK=off GOPROXY=off`)** | **PASS** | Builds, vets, and passes all unit, integration, example, race, and fuzz tests in an isolated temp directory with an empty `GOMODCACHE`. |
| **3. No Side Effects on Import** | **PASS** | Zero `init()` functions; zero package-level goroutines or sockets. |
| **4. Wire Protocol Specification Published** | **PASS** | Documented in [`WIRE_SPECIFICATION.md`](./WIRE_SPECIFICATION.md) and verified with an independent raw-socket peer in `TestIndependentWirePeerInteroperabilityAndProtocolFaults`. |
| **5. Race Detector, Fuzzing & Benchmarks** | **PASS** | `go test -race -v ./...` (`PASS`), `FuzzReadWireFrame`, `FuzzDecodeHeaderBlock`, `FuzzJSONCodecUnmarshal` (`PASS`), benchmarks recorded in [`PERFORMANCE.md`](./PERFORMANCE.md). |
| **6. License & Provenance** | **PASS** | MIT [`LICENSE`](./LICENSE) and [`ORIGIN_AND_PROVENANCE.md`](./ORIGIN_AND_PROVENANCE.md) included. |
| **7. Public Remote Namespace (External Blocker)** | **PENDING OWNER INPUT** | Module currently uses local candidate path `github.com/ericsonweah/rawgo/primitives/rpc`. Remote git push and tag publication await repository owner's canonical domain/organization path and credentials. |
