# Publication & Release-Readiness Checklist (`rawgo-ai v0.1.0`)

## 1. Verified Release Gates

- [x] **Zero Third-Party Dependencies**: `primitives/ai/go.mod` contains only `module github.com/ericsonweah/rawgo/primitives/ai` and `go 1.27`. Zero external Go, CGo, or `golang.org/x/*` dependencies.
- [x] **Standalone Isolation Verified**: Verified in an isolated temporary directory outside the repository with `GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go vet ./...` and `go test -race -v ./...`.
- [x] **Wire-Faithful Provider Contract Tests**: Verified against local `httptest` servers for Google Gemini `POST /v1beta/interactions` (`Api-Revision: 2026-05-20`, `gemini-3.8-flash`, May 2026 `response_format`, `thought` `signature` round-tripping, `:embedContent`), OpenAI `POST /v1/responses` + `/v1/embeddings`, and Anthropic `POST /v1/messages`.
- [x] **Native Fuzzing**: `FuzzSSEDecoder` verified across arbitrary fragmented byte streams and oversized line boundaries.
- [x] **Standalone Showcase & MVC Integration**: Verified in `examples/ai-showcase` (`net/http` without MVC), `@rawgo/frontend/ai`, and `mvc/ai_mvc.go`.

## 2. Unresolved Public Metadata (External Publication Blockers Only)

1. Replace placeholder module path `github.com/ericsonweah/rawgo/primitives/ai` with the user's canonical public domain when authorized (`rawgo release-prepare --target-namespace ...`).
2. Confirm copyright holder metadata in `primitives/ai/LICENSE`.
3. Tag `primitives/ai/v0.1.0` locally once public module path is finalized.
