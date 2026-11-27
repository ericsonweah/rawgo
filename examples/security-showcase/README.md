# `examples/security-showcase` — Standalone `rawgo-security` Reference Application

This standalone Go application demonstrates consuming `github.com/ericsonweah/rawgo/primitives/security` (`v0.2.0`) directly in a standard library `net/http` server with **zero MVC or third-party dependencies**.

## Capabilities Demonstrated

1. **Per-Request CSP Nonces & Security Headers** (`SecurityHeadersMiddleware`, `CSPNonceFromContext`):
   - Emits `Strict-Transport-Security`, `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, and a unique cryptographic `'nonce-...'` in `Content-Security-Policy` with `Cache-Control: no-store`.
2. **BREACH-Resistant CSRF Protection & Open-Redirect Defense** (`CSRFProtector`, `MaskedCSRFTokenFromContext`, `SafeRedirect`):
   - Issues one-time-pad XOR-masked CSRF tokens (`m1.<pad>.<xored>`) on `GET /security/form`, validates them alongside `Origin` and `Sec-Fetch-Site` on `POST /security/transfer`, and blocks open-redirect attempts (`?next=//evil.attacker.org/phish`).
3. **CORS Policy & Host Validation** (`NewCORSPolicy`, `HostValidationMiddleware`):
   - Enforces wildcard subdomain origin rules (`https://*.rawgo.local`), `Vary: Origin` cache hygiene, and `r.Host` allowlisting.
4. **32-Shard Token Bucket Rate Limiting, Concurrency Bulkhead & Request Budgets** (`NewTokenBucketLimiter`, `NewConcurrencyLimiter`, `RequestBudgetMiddleware`, `NewTrustedProxyExtractor`):
   - Protects endpoints against high-cardinality IP floods, slowloris/in-flight exhaustion, and oversized request headers/bodies.
5. **Replay-Protected Webhook & Service-to-Service Signed Request Verification** (`NewWebhookSigner`, `NewWebhookVerifier`, `NewSignedRequestAuth`, `NewNonceStore`):
   - Verifies timestamped HMAC-SHA256 signatures and atomically rejects replayed deliveries.
6. **Upload Magic-Byte & Path Traversal Verification** (`VerifyUploadContent`, `SanitizeUploadFilename`, `ValidateSafeRelativePath`):
   - Sanitizes untrusted upload filenames and verifies actual magic bytes against declared `Content-Type` and extension allowlists.
7. **Structured Security Telemetry** (`NewSecurityAuditor`, `NewPolicyEngine`):
   - Exposes real-time enforcement counters at `GET /security/metrics`.

## Verification Commands

```bash
cd examples/security-showcase
GOWORK=off go test -v -race ./...
GOWORK=off go run . --smoke
```
