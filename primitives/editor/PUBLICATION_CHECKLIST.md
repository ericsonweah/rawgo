# Publication & Release-Readiness Checklist (`rawgo-editor v0.1.0`)

## 1. Verified Release Gates

- [x] **Zero Third-Party Dependencies**: `primitives/editor/go.mod` contains only `module github.com/ericsonweah/rawgo/primitives/editor` and `go 1.27`. Zero external Go, CGo, or npm dependencies.
- [x] **Standalone Isolation Verified**: Copied to an isolated `/tmp` directory outside the repository and verified with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go vet ./...` and `go test -race -v ./...`.
- [x] **Cross-Platform Compilation**: Verified clean `CGO_ENABLED=0` builds for `darwin/amd64`, `linux/amd64`, `linux/arm64`, and `windows/amd64`.
- [x] **Real Headless Browser Verification**: `TestBrowserHeadlessEndToEndSuite` (`primitives/editor`) and `TestShowcaseHeadlessBrowserBootAndMultiInstance` (`examples/editor-showcase`) verified in `Google Chrome 156.0.8078.74` under strict CSP (`object-src 'none'`, zero `unsafe-eval`).
- [x] **Native Fuzzing & Benchmarks**: `FuzzMarkdownAndSanitize`, `FuzzRichDocumentRoundTrip`, and `FuzzTextBufferOperations` executed >167,000 combined fuzz iterations with zero failures.
- [x] **Standalone Showcase & MVC Integration**: Verified in `examples/editor-showcase` (`net/http` without MVC) and `mvc/editor_mvc.go` (`TestMVCEditorIntegration`).

## 2. Unresolved Public Metadata (External Publication Blockers Only)

Per `AGENTS.md`, no remote repository owner, public module domain, or publishing credentials have been supplied:
1. Replace placeholder module path `github.com/ericsonweah/rawgo/primitives/editor` with the user's canonical public domain when authorized.
2. Confirm copyright holder metadata in `primitives/editor/LICENSE`.
3. Tag `primitives/editor/v0.1.0` locally once public module path is finalized.
