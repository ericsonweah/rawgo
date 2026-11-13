# `rawgo-html` Publication & Release Checklist

## 1. Local Verification Status (Completed & Verified)

- [x] **Zero Third-Party Dependencies**: `primitives/html/go.mod` declares only `module github.com/ericsonweah/rawgo/primitives/html` and `go 1.27`. Zero `require` or `replace` directives.
- [x] **Zero Sibling Primitive Imports**: Verified via `go list -deps ./...` and `rawgo verify-deps` that `rawgo-html` does not import any other RawGo primitive or MVC package.
- [x] **Isolated Build & Test Proof**: Copied `primitives/html` to an isolated temporary directory outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0` and empty `GOMODCACHE`; `go vet ./...` and `go test -v ./...` pass cleanly.
- [x] **Race Detector & Concurrency Verification**: `CGO_ENABLED=1 go test -v -race ./...` passes across concurrent shared-tree rendering and `Clone`/`With` immutability checks.
- [x] **Fuzzing & Security Vectors**: `FuzzEscapeAndRender`, `FuzzURLAndStyleSecurity`, and `FuzzSanitizeFragment` executed and passing.
- [x] **Live Headless Browser DOM Verification**: `TestBrowserDOMInterpretationOptional` verified rendered output against headless Google Chrome (`--headless=new --dump-dom`).
- [x] **Standalone & MVC Composition**: Verified in `examples/html-showcase` (ordinary Go application) and `mvc/html_mvc.go` (`mvc` integration using the identical public API).
- [x] **Documentation & License**: `README.md`, `SECURITY.md`, `PERFORMANCE.md`, `CHANGELOG.md`, `LICENSE`, and runnable `example_test.go` examples are present and synchronized with code.

## 2. External Publication Steps (Requires User Authority & Credentials)

Per RawGo repository policy, no remote repository creation or tag pushing is performed without explicit user authorization. When ready to publish externally:

1. **Set Final Public Module Path**: Replace `github.com/ericsonweah/rawgo/primitives/html` in `go.mod` and test imports with the canonical public module path (e.g., `github.com/<org>/rawgo-html`).
2. **Tag Release**: Create and sign git tag `v0.1.0` (or `primitives/html/v0.1.0` in monorepo multi-module tagging).
3. **Push & Verify Proxy Indexing**: Push tag to the authorized remote origin and verify `go install` / `go get` resolution.
