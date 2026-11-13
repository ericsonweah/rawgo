# Publication & Release Checklist (`rawgo-proxy`)

## 1. Local Engineering & Verification Checklist (Complete)

- [x] **Standalone Go Module**: `primitives/proxy/go.mod` (`module github.com/ericsonweah/rawgo/primitives/proxy`, `go 1.27`) contains zero `require` and zero `replace` directives.
- [x] **Zero Third-Party Dependencies**: Verified via `go list -deps ./...` and `rawgo verify-deps` — imports only standard-library packages (`bytes`, `context`, `crypto/tls`, `crypto/x509`, `encoding/json`, `errors`, `fmt`, `hash/fnv`, `io`, `math`, `net`, `net/http`, `net/http/httputil`, `net/netip`, `net/url`, `sort`, `strconv`, `strings`, `sync`, `sync/atomic`, `time`).
- [x] **Zero Sibling Primitive / MVC Imports**: `rawgo-proxy` does not import `rawgo-http`, `rawgo-routes`, `rawgo-security`, `rawgo-resilience`, `rawgo-events`, `rawgo-ws`, `rawgo-discovery`, or `github.com/ericsonweah/rawgo/mvc`.
- [x] **Isolated Temporary Directory Build & Test Proof**: Verified by copying `primitives/proxy` into an isolated `mktemp -d` outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0` and an empty `GOMODCACHE`.
- [x] **Race Detector & Stress Verification**: Passed `CGO_ENABLED=1 go test -v -race ./...` including concurrent routing, pool updates, health probes, and backend draining (`TestConcurrentTrafficUpdatesProbesAndDrainingStress`).
- [x] **Fuzzing Campaigns**: Executed `FuzzRouteMatchAndRewrite`, `FuzzTrustedProxyAndRedaction`, and `FuzzValidateConfig`.
- [x] **Comparative Benchmarks**: Recorded in `PERFORMANCE.md` against `net/http/httputil.ReverseProxy`.
- [x] **Documentation & Artifacts**: `README.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`, `PUBLICATION_CHECKLIST.md`, `LICENSE`, `doc.go`, and runnable `example_test.go`.
- [x] **Ordinary Go Consumer Proof**: Demonstrated in `examples/proxy-showcase` without MVC.
- [x] **MVC Composition Proof**: Integrated in `mvc/proxy_mvc.go` using the exact same `github.com/ericsonweah/rawgo/primitives/proxy` package and public API.

---

## 2. External Publication Metadata Blockers (Awaiting User Authority)

In accordance with `AGENTS.md` ("No remote owner, repository, public module path, license grant, credentials, or publishing authority has been supplied"), the following external items require explicit user input before remote publication:

1. **Owned Public Module Path**: Replace the local `github.com/ericsonweah/rawgo/primitives/proxy` coordinate with the user-owned public domain/repository path (e.g., `github.com/<owner>/rawgo-proxy` or `rawgo.dev/proxy`).
2. **Remote Git Repository & Tagging**: Configure remote repository URL and sign/push git tag `v0.1.0` (or `primitives/proxy/v0.1.0` in monorepo tag convention).
3. **Final Legal / License Confirmation**: Confirm copyright holder name and final license grant in `LICENSE` (currently MIT placeholder matching sibling RawGo primitives).
