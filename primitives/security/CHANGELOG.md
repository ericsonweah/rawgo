# Changelog — `github.com/ericsonweah/rawgo/primitives/security`

## `v0.3.0` (2026-12-02)

### Added
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-security`, `RunCLI`) with `self-test [--json]`, and `doc.go`.

### Changed
- `Gate` evaluates against an immutable `atomic.Pointer` snapshot rebuilt on mutation (lock-free reads).
- `RateLimiter` is striped across 32 cache-line-padded FNV-1a shards with preallocated ring slots (`BenchmarkRateLimiter_LegacyHighCardinality`: `27,750 -> ~565 ns/op`; `Allow` itself is `0 allocs/op`).
- `MaskCSRFToken` / `UnmaskCSRFToken` use 128-byte stack buffers (`0 allocs/op`).
- Renamed `v030_zero_trust_egress_guard*.go` -> `zero_trust_egress_guard*.go` and `v040_behavioral_sandbox_guard*.go` -> `behavioral_sandbox_guard*.go`.

## `v0.2.0` (2026-11-04)

### Added
- **Security Policy Engine & Telemetry** ([`policy_and_events.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/policy_and_events.go)):
  - `PolicyEngine` and `PolicyRule` with path-prefix and tenant scoping, explicit path exclusions, `ModeEnforce` vs `ModeReportOnly`, and panic-safe fail-closed evaluation (`ErrPolicyEvalFailed`).
  - `SecurityAuditor`, `SecurityEvent`, `SecurityMetricsSnapshot`, `RedactMetadataMap`, `RedactHeaders`, and `IsSensitiveKeyName`.
  - Context propagation helpers: `WithCSPNonce`/`CSPNonceFromContext`, `WithTenantID`/`TenantIDFromContext`, `WithCorrelationID`/`CorrelationIDFromContext`.
- **Browser & HTTP Security** ([`http_browser_security.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/http_browser_security.go), [`security.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/security.go)):
  - BREACH one-time-pad XOR token masking (`MaskCSRFToken`, `UnmaskCSRFToken`, `MaskedCSRFTokenFromContext`, `CSRFProtector.VerifyTokens`), `EnforceSameOrigin`, `Origin: null` blocking, and `MaxBodyBytes` bounding on `CSRFProtector`.
  - Per-request cryptographic CSP nonces (`EnableCSPNonce`), `Strict-Transport-Security` (HSTS), `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy`, `Cross-Origin-Embedder-Policy`, and `ReportOnly` on `SecurityHeadersMiddleware`.
  - `CORSPolicy` & `NewCORSPolicy` with wildcard subdomain support, `Vary` cache-poisoning hygiene, and rejection of `AllowCredentials=true` with `*`.
  - `TrustedProxyExtractor` with right-to-left `X-Forwarded-For` traversal and `IsSecureRequest`.
  - `HostValidationMiddleware`, `ValidateAndHardenCookie` (`__Host-` & `__Secure-`), `ValidateRedirectTarget` & `SafeRedirect`, and `VerifyWebSocketOrigin` (CSWSH defense).
- **Abuse Resistance & Resource Protection** ([`abuse_and_limits.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/abuse_and_limits.go)):
  - 32-shard FNV-1a `TokenBucketLimiter` with $O(1)$ per-shard LRU eviction (120.3x faster than `RateLimiter` under high-cardinality IP floods) and pluggable `LimiterStore` with fail-closed default (`FailOpen: false`).
  - `ConcurrencyLimiter` (global + per-key in-flight request bulkhead).
  - `RequestBudgetMiddleware`, `NewDecompressionLimitReader` (zip-bomb defense), and `WrapResponseWriter` (`ResponseWriterInspector` preserving `http.Flusher`, `http.Hijacker`, and `Unwrap()`).
- **Cryptographic Webhooks, Signed Requests & Nonce Store** ([`crypto_and_webhooks.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/crypto_and_webhooks.go)):
  - `NonceStore` (atomic single-use token store with TTL and bounded capacity).
  - `WebhookSigner` and `WebhookVerifier` (supporting active+retired secret rotation, clock-skew tolerance, and atomic replay defense).
  - `SignedRequestAuth` (canonical service-to-service HTTP request signing and verification).
- **Outbound SSRF & Upload Boundary Guards** ([`outbound_and_upload.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/outbound_and_upload.go)):
  - `SSRFSafePolicy`, `NewSSRFSafeDialer`, and `NewSSRFSafeHTTPClient` enforcing IP/CIDR blocks inside `net.Dialer.Control` (defeating DNS rebinding) and validating every redirect hop.
  - `ValidateSafeRelativePath`, `SanitizeUploadFilename`, and `VerifyUploadContent` (magic-byte MIME sniffing).

### Compatibility
- 100% backward-compatible with all `v0.1.0` public APIs in `security.go` and `jwt.go`.

---

## `v0.1.0`

- Initial release of `rawgo-security` with PBKDF2-HMAC-SHA256 `PasswordHasher`, HKDF-SHA256 `DeriveKey`, `AESCipher` & `NewAESCipherRing`, `TokenSigner` & `NewTokenSignerRing`, RFC 6238 `TOTPManager`, `GenerateRecoveryCodes`/`VerifyRecoveryCode`, OAuth2 `GeneratePKCE`/`VerifyPKCE`, `SignJWSWithPrivateKey`/`VerifyJWSWithPublicKey`, `CSRFProtector`, `SecurityHeadersMiddleware`, `RateLimiter`, RBAC/ABAC `Gate`, and `JWTManager`/`KeyRing`.
