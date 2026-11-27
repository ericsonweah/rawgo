# `github.com/ericsonweah/rawgo/primitives/security` (`rawgo-security` `v0.2.0`)

`rawgo-security` is RawGo's **100% zero-third-party-dependency, standalone application security primitive**. It provides defense-in-depth browser & HTTP protections, sharded abuse & resource controls, cryptographic operations (AES-256-GCM keyrings, PBKDF2-HMAC-SHA256, HKDF-SHA256, RFC 6238 TOTP MFA, OAuth2 PKCE, JWT/JWS/JWKS, replay-protected webhooks, and canonical service-to-service request signing), socket-level outbound SSRF defense, upload magic-byte verification, policy enforcement, and redacted security telemetry.

It builds and tests in complete isolation using only the Go standard library (`primitives/security/go.mod` has zero `require` or `replace` directives) and integrates seamlessly into both standalone `net/http` services (`examples/security-showcase`) and the RawGo MVC framework (`mvc/security_mvc.go`).

---

## 1. Threat Model & Security Boundaries

| Threat / Attack Vector | Enforcement Control | Boundary & Fail-Closed Guarantee | Verification |
| :--- | :--- | :--- | :--- |
| **Cross-Site Request Forgery (CSRF) & BREACH Compression Side-Channels** | [`CSRFProtector`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/security.go), [`MaskCSRFToken`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/security.go), [`MaskedCSRFTokenFromContext`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/security.go) | Enforces `Sec-Fetch-Site`, `Origin` (blocking `Origin: null` and untrusted origins), and constant-time HMAC-SHA256 token verification with per-render one-time-pad XOR masking (`m1.<pad>.<xored>`). Bounds form body parsing via `http.MaxBytesReader`. | `TestCSRFProtectionAndCrossSiteDenial`, `TestBrowserAndHTTPSecurityHardening`, `FuzzCSRFMaskUnmask` |
| **Cross-Site Scripting (XSS), Clickjacking & Missing Browser Isolation** | [`SecurityHeadersMiddleware`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/security.go), [`CSPNonceFromContext`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/policy_and_events.go) | Sets `Content-Security-Policy` (with optional per-request 128-bit cryptographic `'nonce-...'` and `Cache-Control: no-store`), `Strict-Transport-Security` (HSTS), `X-Content-Type-Options: nosniff`, `X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`, and `COOP`/`CORP`/`COEP`. | `TestBrowserAndHTTPSecurityHardening`, `TestRateLimiterAndSecurityHeaders` |
| **CORS Misconfiguration & Shared-Cache Poisoning** | [`CORSPolicy`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go), [`NewCORSPolicy`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go) | Rejects `AllowCredentials=true` with wildcard `*` at construction time. Validates exact origins and `https://*.domain` subdomain patterns; sets `Vary: Origin, Access-Control-Request-Method, Access-Control-Request-Headers`. | `TestBrowserAndHTTPSecurityHardening` |
| **Spoofed `X-Forwarded-For` / `X-Forwarded-Proto` & Host Header Poisoning** | [`TrustedProxyExtractor`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go), [`HostValidationMiddleware`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go) | Ignores `X-Forwarded-*` unless `r.RemoteAddr` is an explicitly trusted proxy CIDR/IP; walks `X-Forwarded-For` right-to-left stopping at the first untrusted hop. Validates `r.Host` against allowlisted hosts. | `TestBrowserAndHTTPSecurityHardening` |
| **Cookie Prefix Tampering, Open Redirects & CSWSH** | [`ValidateAndHardenCookie`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go), [`ValidateRedirectTarget`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go), [`SafeRedirect`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go), [`VerifyWebSocketOrigin`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go) | Enforces RFC 6265bis `__Host-` and `__Secure-` invariants; blocks `//evil.com`, `/\evil.com`, control characters, and untrusted redirect hosts; enforces same-origin or allowlisted WebSocket handshakes. | `TestBrowserAndHTTPSecurityHardening`, `FuzzValidateRedirectTarget` |
| **High-Cardinality Rate-Limit Floods, In-Flight Exhaustion & Decompression Bombs** | [`TokenBucketLimiter`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/abuse_and_limits.go), [`ConcurrencyLimiter`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/abuse_and_limits.go), [`RequestBudgetMiddleware`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/abuse_and_limits.go), [`NewDecompressionLimitReader`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/abuse_and_limits.go) | 32-shard FNV-1a token bucket with $O(1)$ per-shard LRU eviction (120.3x faster than single-lock map scan under IP flood). Fails closed (`HTTP 503`) by default on external `LimiterStore` errors. Preserves `http.Flusher`/`http.Hijacker`. | `TestAbuseResistanceAndResourceProtection`, `BenchmarkTokenBucketLimiter_ShardedHighCardinality` |
| **Webhook Forgery, Service-to-Service Tampering & Token Replay** | [`WebhookSigner`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/crypto_and_webhooks.go), [`WebhookVerifier`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/crypto_and_webhooks.go), [`SignedRequestAuth`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/crypto_and_webhooks.go), [`NonceStore`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/crypto_and_webhooks.go) | Constant-time HMAC-SHA256 verification with active+retired secret rotation, clock-skew bounds, and atomic single-use `NonceStore` replay rejection. | `TestWebhooksSignedRequestsAndSingleUseNonces`, `FuzzWebhookSignatureParse` |
| **Server-Side Request Forgery (SSRF) & DNS Rebinding (TOCTOU)** | [`SSRFSafePolicy`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go), [`NewSSRFSafeDialer`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go), [`NewSSRFSafeHTTPClient`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go) | Validates scheme, port, host allowlist, every redirect hop, and the resolved IP inside `net.Dialer.Control` immediately prior to socket connect, blocking loopback, RFC 1918 private, link-local `169.254.0.0/16` metadata, and IPv4-mapped IPv6 `::ffff:127.0.0.1`. | `TestOutboundSSRFAndUploadBoundaryGuards` |
| **Path Traversal & Polyglot File Upload Attacks** | [`ValidateSafeRelativePath`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go), [`SanitizeUploadFilename`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go), [`VerifyUploadContent`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go) | Blocks `..`, leading/hidden dots, backslashes, drive letters, null bytes, and `%2e` sequences; sniffs magic bytes via `http.DetectContentType` to reject HTML/script payloads disguised as images. | `TestOutboundSSRFAndUploadBoundaryGuards`, `FuzzValidateSafeRelativePath` |

### What `rawgo-security` Does Not Replace
`rawgo-security` operates at the application and socket layer. Production deployments should combine it with:
- **TLS Termination & Certificate Lifecycle**: Enforce HTTPS at the edge or Go `tls.Config` (`MinVersion: tls.VersionTLS13`).
- **External Secret Custody (KMS/HSM)**: Inject `APP_SECRET` and signing keys from a secure secret manager rather than committing secrets to source control.
- **Volumetric L3/L4 DDoS Mitigation**: In-process rate and concurrency limiters protect application memory and CPU, but line-rate volumetric packet floods must be absorbed by upstream network infrastructure.

---

## 2. Quick Start (Standalone `net/http`)

```go
package main

import (
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/security"
)

func main() {
	auditor := security.NewSecurityAuditor(256, nil)

	csrf, _ := security.NewCSRFProtector(security.CSRFOptions{
		Secret:            []byte("0123456789abcdef0123456789abcdef"),
		EnforceSameOrigin: true,
		Auditor:           auditor,
	})

	limiter := security.NewTokenBucketLimiter(security.TokenBucketOptions{
		RatePerSecond: 50,
		Burst:         100,
		Auditor:       auditor,
	})

	headers := security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{
		HSTSMaxAgeSeconds:         63072000,
		HSTSIncludeSubDomains:     true,
		CrossOriginOpenerPolicy:   "same-origin",
		CrossOriginResourcePolicy: "same-origin",
		EnableCSPNonce:            true,
	})

	budget := security.RequestBudgetMiddleware(security.RequestBudgetOptions{
		MaxBodyBytes:   4 << 20,
		MaxHeaderBytes: 16384,
		RequestTimeout: 10 * time.Second,
		Auditor:        auditor,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/submit", func(w http.ResponseWriter, r *http.Request) {
		nonce := security.CSPNonceFromContext(r.Context())
		maskedCSRF := security.MaskedCSRFTokenFromContext(r.Context())
		_ = nonce
		_ = maskedCSRF
		w.WriteHeader(http.StatusOK)
	})

	handler := headers(budget(limiter.Middleware()(csrf.Middleware(mux))))
	_ = http.ListenAndServe("127.0.0.1:8080", handler)
}
```

---

## 3. Verification Commands

```bash
cd primitives/security
GOWORK=off go test -v -race ./...
GOWORK=off go test -bench=. -benchmem -run=^$ ./...
```
