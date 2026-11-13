# Publication & Release-Readiness Checklist (`rawgo-search v0.1.0`)

## 1. Verified Release Gates

- [x] **Zero Third-Party Dependencies**: `primitives/search/go.mod` contains only `module github.com/ericsonweah/rawgo/primitives/search` and `go 1.27`. Zero external Go, CGo, or `golang.org/x/*` dependencies.
- [x] **Standalone Isolation & Cross-Platform Compilation**: Verified with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0` across `darwin`, `linux`, and `windows` targets (`lock_unix.go` + `lock_windows.go`).
- [x] **BM25F, Facet, XSS Highlight & Crash-Recovery Suite**: Verified in `search_test.go` under `-race` including 32-goroutine concurrent read/write stress, torn-tail WAL repair, and interior corruption `ErrCorruptIndex` rejection.
- [x] **Native Fuzzing**: `FuzzParseQueryAndHighlight` verified across arbitrary UTF-8 query and HTML/script inputs.
- [x] **Standalone Showcase & MVC Integration**: Verified in `examples/search-showcase` (`net/http` without MVC) and `mvc/search_mvc.go`.

## 2. Unresolved Public Metadata (External Publication Blockers Only)

1. Replace placeholder module path `github.com/ericsonweah/rawgo/primitives/search` with the user's canonical public domain when authorized (`rawgo release-prepare --target-namespace ...`).
2. Confirm copyright holder metadata in `primitives/search/LICENSE`.
3. Tag `primitives/search/v0.1.0` locally once public module path is finalized.
