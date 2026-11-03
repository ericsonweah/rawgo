# Independent Publication Checklist — `rawgo-routes` (`primitives/router`)

## Verified Locally

- [x] **Zero Third-Party & Zero `golang.org/x` Dependencies**: Verified via `go.mod` inspection (`0` `require`/`replace` directives) and `rawgo audit --root ..` (`go list -deps -test -json ./...`).
- [x] **True Standalone Module Isolation**: Copied into an isolated temporary directory with `GOWORK=off GOPROXY=off CGO_ENABLED=0` and an empty `GOMODCACHE` (`scripts/verify_isolation.sh`); builds and passes all tests without sibling RawGo modules.
- [x] **Cohesive Exported API & Idiomatic Go Contracts**: Uses standard `http.Handler`, `http.ServeMux`, `r.PathValue`, `context.Context`, `net.Listener`, `net.Conn`, `net.PacketConn`, and clean transport interfaces (`WSUpgrader`, `WSConn`, `TCPFramer`, `TCPClassifier`, `UDPClassifier`).
- [x] **Unit, Concurrency (`-race`), Hostile-Input, and Fuzz Suites**: All HTTP, WebSocket, TCP, UDP, and 3 native fuzz targets pass cleanly.
- [x] **Reproducible Benchmarks & Latency Percentiles**: Documented in [`PERFORMANCE.md`](PERFORMANCE.md).
- [x] **Runnable Standalone Showcase (`examples/routes-showcase`)**: Verified end-to-end without MVC.
- [x] **MVC Composition Parity (`mvc/mvc.go`)**: Uses the identical public `primitives/router` API with zero duplicate MVC routing implementation.
- [x] **Complete Documentation Suite**: `README.md` (19 topics), `ARCHITECTURE.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`.

## Pending User Decisions Before External Publication

- [ ] **Public Module Path**: Confirm final public Go module path to replace `rawgo.local/primitives/router` (e.g., `github.com/<owner>/rawgo-routes` or monorepo sub-module `github.com/<owner>/rawgo/primitives/router`).
- [ ] **License Grant**: Confirm SPDX license file (`LICENSE`) to include at module root.
- [ ] **Release Tagging & Push Authorization**: Confirm semantic version tag (`v0.2.0` or `v1.0.0`) and explicit authorization before pushing or tagging remotes.
