# Security Policy & Threat Model — `rawgo-http` (`primitives/http`)

## 1. Threat Model & Mitigations

| Attack Surface | Threat | Mitigation in `rawgo-http` |
|---|---|---|
| **Request Framing & Slowloris** | Slow header/body senders exhausting server sockets | `DefaultServerConfig()` sets `ReadHeaderTimeout: 5s`, `ReadTimeout: 15s`, `WriteTimeout: 30s`, `IdleTimeout: 60s`, and `MaxHeaderBytes: 1 MiB`. |
| **Connection & Worker Exhaustion** | Connection floods or expensive handler stampedes | Listener-level `MaxConnections` (`limitListener`) and handler-level `MaxConcurrentRequests` / `MaxQueuedRequests` (`QueueTimeout`) returning `503 Service Unavailable` + `Retry-After`. |
| **Oversized Payloads & Zip Bombs** | Unbounded memory allocation on JSON, forms, or compressed bodies | `DecodeJSON`, `ParseFormValues`, `ReadText`, and `ParseMultipartUpload` wrap `r.Body` in `http.MaxBytesReader` **before** buffering. `DecompressRequestMiddleware` bounds both compressed wire bytes and decompressed stream bytes. |
| **Mass Assignment & Trailing JSON** | Attackers injecting unknown fields (`"is_admin": true`) or smuggled trailing JSON objects | `DecodeJSON` enables `DisallowUnknownFields()` by default and verifies `io.EOF` after the root JSON value (`ErrTrailingJSON`). |
| **Path Traversal & Encoded Slashes** | `/..`, `%2e%2e`, `%00`, or `%2f` bypassing route or filesystem boundaries | Router and `StaticServer` reject `%00` null bytes (`400`), `..` traversal segments (`400`/`404`), and isolate `%2F` encoded slashes. `NewOSStaticServer` verifies via `filepath.EvalSymlinks` that resolved targets stay strictly inside `rootDir`. |
| **Open Redirect & CRLF Injection** | Redirecting users to `//evil.com`, `javascript:alert(1)`, or injecting `\r\nSet-Cookie:` | `SafeRedirect` rejects scheme-relative URLs, non-HTTP(S) schemes, CRLF/null bytes, and untrusted external hosts. `SanitizeHeaderValue` strips CR/LF from header values. |
| **Untrusted Forwarded Headers** | Clients spoofing `X-Forwarded-For` or `X-Forwarded-Proto` to bypass rate limits or downgrade cookies | `ResolveClientIdentity` ignores all `X-Forwarded-*` headers unless `r.RemoteAddr` belongs to `TrustedProxyConfig.TrustedCIDRs` (or `TrustLoopback`), walking `X-Forwarded-For` right-to-left to the first untrusted hop. |
| **CORS Misconfiguration** | Combining `Access-Control-Allow-Origin: *` with `Allow-Credentials: true`, reflecting arbitrary origins, or trusting `Origin: null` | `NewCORSPolicy` rejects wildcard `*` with `AllowCredentials: true` at startup, rejects `"null"` origin by default, validates origin URL syntax, and always sets `Vary: Origin`. |
| **Cross-Site Request Forgery (CSRF)** | Cross-origin state-changing form/fetch requests | `CSRFProtector` enforces HMAC-SHA256 signed double-submit cookies (`SameSite=Lax`, `HttpOnly`), `Sec-Fetch-Site` verification, `Origin` allowlisting, and `subtle.ConstantTimeCompare`. |
| **Rate-Limiter Memory Exhaustion** | Spoofed keys growing the rate-limiter table without bound | `RateLimiter` enforces `MaxTrackedKeys` (default `10,000`), evicting expired or oldest entries deterministically. |
| **Stack Trace & Secret Leakage** | Panics or access logs exposing stack traces, `Authorization` headers, cookies, or query tokens | `RecoveryMiddleware` keeps stack traces internal (`OnPanic` hook) and sends a generic `500` client response. `AccessLogMiddleware` redacts `Authorization`, `Cookie`, `Set-Cookie`, `X-API-Key`, and sensitive query keys by default. |

## 2. Distinction Between CORS, Authentication, Authorization, and CSRF

- **CORS (`CORSPolicy`)** is a browser-enforced relaxation of the Same-Origin Policy that tells browsers which cross-origin frontends may read responses. **CORS is never a substitute for authentication, authorization, or CSRF protection.**
- **Authentication (`AuthMiddleware`)** verifies *who* the caller is.
- **Authorization (`AuthorizeMiddleware`)** verifies *what* the authenticated `Principal` is permitted to do.
- **CSRF Protection (`CSRFProtector`)** prevents cross-site pages from triggering state-changing requests using ambient browser cookies.
