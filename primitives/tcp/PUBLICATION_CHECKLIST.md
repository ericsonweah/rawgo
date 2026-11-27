# Publication Checklist — `rawgo-tcp` (`v0.3.0`)

- [x] **Zero Third-Party Dependencies:** Verified via `GOWORK=off GOPROXY=off go list -deps -test -json ./...` and `rawgo audit`. Zero `require` or `replace` directives in `primitives/tcp/go.mod`.
- [x] **Complete Standalone Isolation:** Builds, vets, and passes tests in an isolated temp directory with an empty `GOMODCACHE` and `CGO_ENABLED=0` (`sh scripts/verify_isolation.sh`).
- [x] **Race-Detector & Fuzzing Verification:** Passes `GOWORK=off go test -race ./...` and 5 native Go fuzz targets (`FuzzDecodeEnvelope`, `FuzzLengthPrefixedFramer`, `FuzzLineFramer`, `FuzzFixedLengthFramer`, `FuzzRouterMatch`).
- [x] **Cross-Platform Compilation:** Verified clean cross-compilation on `darwin/amd64` (runtime-tested), `linux/amd64`, `linux/arm64`, and `windows/amd64`.
- [x] **Runnable Standalone Showcase:** `examples/tcp-showcase` demonstrates raw streams, routed/framed RPCs, mTLS with role authorization, uncertain-outcome vs idempotent replay, protocol-level `MsgAck` (`StageRemoteAcknowledged`), multi-chunk stream reassembly (`StreamAssemblerMiddleware`), and custom binary opcodes.
- [x] **MVC Composition:** Integrated in `mvc/tcp_mvc.go` (`app.TCPServer`, `app.NewTCPClient`, `OP.EXEC :name`, `/api/tcp/metrics`) using the exact same `rawtcp` public API (`v0.3.0`).
- [ ] **Public Module Path & Tagging (Pending Owner Decision):** Currently uses local module path `github.com/ericsonweah/rawgo/primitives/tcp`. Replacing with a public domain (e.g., `github.com/<owner>/rawgo/primitives/tcp`) and pushing a signed release tag requires explicit owner authorization.
