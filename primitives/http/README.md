# `rawgo-http` (`primitives/http`)

**Zero-third-party-dependency HTTP server, routing, request/response, middleware, security, CORS, file/upload/SSE, and observability primitive for Go.**

Current verification and remaining production criteria are recorded in
[`docs/AUDIT.md`](../../docs/AUDIT.md).

### File security contract (November 2026 audit)

`ParseMultipartUpload` checks `AllowedMIMETypes` against the content type detected
by `http.DetectContentType`; a submitted `Content-Type` no longer authorizes a file.
An allowlist must use detected types. Formats that the standard sniffer does not
recognize need application-level validation. MIME sniffing is not a sanitizer.

`UploadedFile.SaveTo` writes a private temporary file, checks for a short copy,
syncs and closes it, and renames it over the destination. Existing symlinks and
hardlinks are replaced rather than followed. A failed copy preserves an existing
destination. Callers own the destination directory and its parents. Replacement
atomicity follows `os.Rename` on the host OS; power-loss durability of the directory
entry is not guaranteed. Concurrent successful saves to the same name replace
one another; applications must supply their own ownership/collision policy.

`NewOSStaticServer` uses `os.Root` for confined opens, including index files.
Relative links inside the root are supported; absolute links are rejected even
when their target is inside it. `FollowOutsideSymlinks` explicitly disables this
confinement. A caller-supplied `fs.FS` in `NewStaticServer` must enforce its own
filesystem boundary. Go's `os.Root` platform limits apply, including its weaker
symlink guarantees on `GOOS=js`; the host qualification here is darwin/amd64.

`rawgo-http` (`module github.com/ericsonweah/rawgo/primitives/http`, `package rawhttp`, `v0.2.0`) extends Go's native `net/http` foundation into a complete, self-contained HTTP application server and toolkit. It requires **zero third-party or sibling RawGo dependencies**, preserves 100% compatibility with standard `http.Handler`, `http.HandlerFunc`, `*http.Request`, `http.ResponseWriter`, `context.Context`, and `fs.FS`, and starts zero background goroutines or network listeners on import.

---

## 1. Quickstart (Standalone Server)

```go
package main

import (
	"context"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/http"
)

func main() {
	srv, err := rawhttp.New(
		rawhttp.WithAddr("127.0.0.1:8080"),
		rawhttp.WithTimeouts(5*time.Second, 15*time.Second, 30*time.Second, 60*time.Second, 10*time.Second),
		rawhttp.WithConcurrencyLimits(256, 512, 2*time.Second),
	)
	if err != nil {
		panic(err)
	}

	rt := srv.Router()
	rt.Use(
		rawhttp.RecoveryMiddleware(),
		rawhttp.RequestIDMiddleware(),
		rawhttp.SecurityHeadersMiddleware(),
	)

	rt.Get("/healthz", rawhttp.HealthHandler())
	rt.Get("/readyz", rawhttp.ReadinessHandler(srv))

	rt.Get("/users/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := rawhttp.ParamInt(r, "id")
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"id": id, "status": "active"})
	}).Name("users.show")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	_ = srv.ListenAndServe(ctx)
}
```

---

## 2. Protocol Support Matrix

Verified on Go `1.27` (`darwin/amd64`):

| Protocol | Supported | Mechanism | Notes |
|---|---|---|---|
| **HTTP/1.1** | Yes | `net/http.Server` + `http.Protocols.SetHTTP1(true)` | Keep-alive, chunked transfer, `101 Switching Protocols` upgrades |
| **HTTP/2 over TLS (`h2`)** | Yes | `net/http` + ALPN `h2` + `http.Protocols.SetHTTP2(true)` | Multiplexed streams, flow control, trailers |
| **HTTP/2 Cleartext (`h2c`)** | Yes | `http.Protocols.SetUnencryptedHTTP2(true)` | Opt-in via `ProtocolConfig.EnableUnencryptedHTTP2` |
| **Server-Sent Events (`SSE`)** | Yes | `rawhttp.ServeSSE` + `http.ResponseController` | Cooperative server shutdown + per-write deadlines |
| **Protocol Upgrades** | Yes | `rawhttp.UpgradeConnection` (`Hijack`) | HTTP/1.1 connection upgrades (WebSocket / custom framed protocols) |
| **HTTP/3 (`QUIC`)** | No | Not in Go 1.27 standard library | Omitted to preserve 100% zero third-party dependencies |

---

## 3. Configuration Reference & Defaults

`rawhttp.DefaultServerConfig()` provides validated defaults:

| Field | Default | Description |
|---|---|---|
| `Addr` | `"127.0.0.1:8080"` | TCP listen address |
| `ReadHeaderTimeout` | `5s` | Defends against Slowloris header stalls |
| `ReadTimeout` | `15s` | Maximum duration for reading the entire request |
| `WriteTimeout` | `30s` | Maximum duration for writing the response (overridable per stream via `ResponseController`) |
| `IdleTimeout` | `60s` | Keep-alive idle timeout |
| `ShutdownTimeout` | `10s` | Graceful drain deadline before returning `ErrShutdownTimeout` |
| `MaxHeaderBytes` | `1 MiB` | Maximum HTTP request header block size |
| `MaxBodyBytes` | `4 MiB` | Default `http.MaxBytesReader` ceiling applied before handler execution |
| `MaxConnections` | `0` (unlimited) | Optional listener-level active TCP connection cap |
| `MaxConcurrentRequests` | `0` (unlimited) | Optional in-flight worker semaphore cap (`503` on overload) |
| `MaxQueuedRequests` | `0` | Bounded queue capacity when `MaxConcurrentRequests > 0` |

---

## 4. Core Capabilities

1. **Routing (`router.go`)**:
   - Method registration (`Get`, `Post`, `Put`, `Patch`, `Delete`, `Head`, `Options`, `Match`, `Any`), route groups (`Group`), host/subdomain patterns (`Host("{tenant}.example.com")`), and mounted `http.Handler` (`Mount`, `MountStrip`).
   - Deterministic precedence (`Static > Constrained Param > Unconstrained Param > Wildcard`) with full radix backtracking.
   - Named routes and safe URL generation (`URL`, `URLQuery`) with constraint verification and RFC 3986 segment escaping.
2. **Request & Response Handling (`request.go`, `response.go`)**:
   - Strict `DecodeJSON[T]` (`DisallowUnknownFields` by default, trailing-token rejection, pre-read `http.MaxBytesReader`, `Normalizer` and `Validator` hooks).
   - Pre-buffered `JSON`, `RenderTemplate`, and `RenderView` so serialization errors never commit a partial `200 OK` response.
   - `ResponseRecorder` tracking `Committed()`, `Status()`, and `BytesWritten()` while preserving `Unwrap()`, `Flush()`, `Hijack()`, `ReadFrom()`, `SetWriteDeadline()`, and HTTP trailers.
   - `SafeRedirect`, `SetCookieSafe` (`__Host-` / `__Secure-` validation), `NegotiateContentType`, `CheckConditional` (`304` / `412`), and RFC 9457 `ProblemDetails`.
3. **Middleware, Security, & CORS (`middleware_and_security.go`, `cors.go`)**:
   - `RecoveryMiddleware` (commitment-aware), `RequestIDMiddleware`, `TrustedProxyConfig` / `ResolveClientIdentity`, bounded-key `RateLimiter`, `SecurityHeadersMiddleware`, `CSRFProtector`, `AuthMiddleware`, `AuthorizeMiddleware`, and `CORSPolicy`.
4. **Files, Multipart Uploads, SSE, Compression, Upgrades, & Proxy (`files_uploads_streaming.go`)**:
   - `NewStaticServer` and `NewOSStaticServer` (with symlink escape verification), `ServeDownload`, `ParseMultipartUpload` (with 512-byte MIME sniffing and automatic temp-file cleanup), `ServeSSE`, `CompressionMiddleware`, `UpgradeConnection`, and `NewReverseProxy`.
5. **Observability (`observability.go`)**:
   - `AccessLogMiddleware` (with sensitive header/query redaction), bounded-cardinality `MetricsCollector`, `HealthHandler`, `ReadinessHandler`, and access-controlled `DiagnosticsHandler`.

---

## 5. Verification Commands

```bash
cd primitives/http
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem .
```
