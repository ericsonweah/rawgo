# Changelog — `rawgo-http` (`primitives/http`)

## `v0.2.0` (2026-11-04)

### Added
- **Standalone HTTP Server Foundation (`server.go`)**:
  - `Server`, `ServerConfig`, `DefaultServerConfig()`, `Validate()`, `ProtocolConfig`, and `ProtocolSupportMatrix()` covering HTTP/1.1, HTTP/2 over TLS (`h2`), HTTP/2 Cleartext (`h2c`), SSE, and HTTP/1.1 protocol upgrades.
  - `TLSConfig` and `DynamicCertReloader` for hot-reloading TLS certificates on disk and optional client-certificate (mTLS) verification.
  - Listener-level `MaxConnections` and handler-level `MaxConcurrentRequests` / `MaxQueuedRequests` admission control (`503 Service Unavailable`).
  - Cooperative graceful `Shutdown(ctx)` with active SSE/stream notification (`ShutdownChan()`), `ErrShutdownTimeout` reporting, and automatic request-scoped cleanup (`RegisterRequestCleanup`).
- **Predictable Radix Routing (`router.go`)**:
  - `Router`, `Route`, `RouteGroup`, `RouteInfo` supporting static paths, constrained parameters (`:id`, `{id:[0-9]+}`, `WhereInt`, `WhereUUID`, `WhereIn`, `WhereFunc`), and catch-all wildcards (`*filepath`, `{filepath...}`).
  - Deterministic `Static > Constrained Param > Unconstrained Param > Wildcard` precedence with full backtracking.
  - Host/subdomain routing (`Host("{tenant}.example.com")`), named routes, constraint-verified `URL` / `URLQuery` generation, `SlashPolicy` (`SlashNormalize`, `SlashStrict`, `SlashRedirect`), `405 Allow` headers, `HEAD` fallback, and conflict detection (`Validate()`).
- **Elegant Request & Response Handling (`request.go`, `response.go`)**:
  - Typed route parameter, query, repeated value, header, cookie, and explicit `LookupInput` source-precedence extractors.
  - Strict `DecodeJSON` / `BindJSON` with pre-read `http.MaxBytesReader`, `DisallowUnknownFields`, trailing-JSON rejection, structured `JSONError` classification, and `Normalizer` / `Validator` hooks.
  - Zip-bomb-safe `DecompressRequestMiddleware` bounding both compressed and decompressed byte counts.
  - `ResponseRecorder` tracking `Committed()`, `Status()`, and `BytesWritten()` while preserving `Unwrap()`, `Flush()`, `Hijack()`, `ReadFrom()`, `SetWriteDeadline()`, and HTTP trailers.
  - Pre-buffered `JSON`, `RenderTemplate`, and `RenderView` (avoiding partial `200 OK` commits on serialization error), `SafeRedirect`, `SetCookieSafe`, `NegotiateContentType`, `CheckConditional`, and RFC 9457 `ProblemDetails` (`WriteProblem` / `WriteError`).
- **Composable Middleware, Security, & Complete CORS Policy (`middleware_and_security.go`, `cors.go`)**:
  - `Chain`, `RecoveryMiddleware` (commitment-aware), `RequestIDMiddleware`, `TrustedProxyConfig` / `ResolveClientIdentity`, bounded-key `RateLimiter`, `SecurityHeadersMiddleware`, `CSRFProtector`, `AuthMiddleware`, `AuthorizeMiddleware`, and `CORSPolicy`.
- **Files, Multipart Uploads, SSE Streaming, Compression, Upgrades, & Reverse Proxy (`files_uploads_streaming.go`)**:
  - `NewStaticServer` and `NewOSStaticServer` (with symlink escape verification, hidden-file blocking, ETag, and byte-range support).
  - `ServeDownload`, `ParseMultipartUpload` (with 512-byte magic MIME sniffing, filename sanitization, and automatic temp-file cleanup), `ServeSSE`, `CompressionMiddleware`, `UpgradeConnection`, and `NewReverseProxy`.
- **Observability (`observability.go`)**:
  - `AccessLogMiddleware` (with automatic header/query credential redaction), bounded-cardinality `MetricsCollector`, `TraceMiddleware`, `HealthHandler`, `ReadinessHandler`, and access-controlled `DiagnosticsHandler`.
