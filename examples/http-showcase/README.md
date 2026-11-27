# `examples/http-showcase` — Standalone `rawgo-http` Reference Application

Demonstrates `github.com/ericsonweah/rawgo/primitives/http` (`v0.2.0`) used directly in an ordinary Go application without RawGo MVC:

- Production-configured `rawhttp.Server` with timeouts, concurrency admission limits, and graceful shutdown.
- Routed JSON API with strict `DecodeJSON[T]`, `Normalize()`, `Validate()`, and RFC 9457 `ProblemDetails` error handling.
- Server-rendered HTML with pre-commit buffering and `html/template` auto-escaping.
- Validated `CORSPolicy` middleware.
- Multipart file upload (`ParseMultipartUpload`) and attachment download (`ServeDownload`).
- Server-Sent Events (`ServeSSE`).
- Bidirectional `net/http.Handler` interoperability (`MountStrip`).

## Run & Test

```bash
cd examples/http-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
