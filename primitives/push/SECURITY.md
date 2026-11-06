# `rawgo-push` Security Architecture & Threat Model

## 1. Untrusted Subscription Endpoints & Capability URL Protection

A Web Push `Subscription.Endpoint` is simultaneously:
1. **Untrusted client-supplied input** (an attacker can submit arbitrary URLs to `/api/push/subscribe` to attempt Server-Side Request Forgery), and
2. **A bearer capability URL** (anyone possessing the full endpoint path can send push requests or correlate the user's device).

### Built-In Defenses
- **Default Production `DestinationPolicy` ([`security_boundary.go`](file:///Users/ericsonweah/Sites/projects/GoLang/RawGo/primitives/push/security_boundary.go))**:
  - Enforces `https://` scheme only and TCP port `443` only by default (`AllowInsecureHTTP: false`, `AllowedPorts: [443]`).
  - Rejects endpoints with userinfo (`user:pass@`), URL fragments (`#...`), control characters, or empty/`/` paths.
  - Blocks loopback (`127.0.0.0/8`, `::1`, `localhost`, `*.localhost`), unspecified (`0.0.0.0/8`, `::`), RFC 1918 private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), RFC 6598 CGNAT (`100.64.0.0/10`), cloud metadata / link-local (`169.254.0.0/16`, `fe80::/10`), IPv6 Unique Local (`fc00::/7`), multicast, and **IPv4-mapped IPv6 addresses** (`::ffff:127.0.0.1`, `::ffff:169.254.169.254`) via `netip.Addr.Unmap()`.
  - **Socket-Level DNS Rebinding Defense**: Validates the resolved IP address inside `net.Dialer.Control` (and `LookupIP` pre-connect validation) immediately before the TCP socket connects, defeating Time-of-Check-to-Time-of-Use (TOCTOU) DNS rebinding attacks.
  - **HTTP Redirect Blocking**: RFC 8030 push endpoints do not redirect `POST` deliveries. `Sender` blocks all HTTP `3xx` redirects by default (`ErrRedirectBlocked`). Even if `AllowRedirects` is explicitly enabled for a custom gateway, `Sender` validates every redirect hop against `DestinationPolicy` and strips `Authorization` and `Crypto-Key` headers on cross-origin hops.
  - **Ambient Proxy Isolation**: Ignores ambient `HTTP_PROXY` / `HTTPS_PROXY` environment variables by default unless `UseEnvironmentProxy: true` or an explicit `ProxyURL` is configured.

- **Secret & Capability URL Redaction**:
  - `Subscription.String()`, `Subscription.GoString()`, and `Subscription.LogValue()` redact the endpoint path (`https://fcm.googleapis.com/...[a1b2c3d4]`) and replace `Keys.P256DH` and `Keys.Auth` with `[REDACTED]`.
  - `VAPIDKey.String()`, `GoString()`, and `LogValue()` always redact the private scalar (`priv=[REDACTED]`).
  - `SanitizeProviderErrorBody` bounds provider error payloads to 256 bytes, strips control characters, and redacts any embedded URLs or tokens (`[REDACTED_URL]`, `[REDACTED_TOKEN]`).

---

## 2. Cryptographic Validation & Key Separation

- **Curve Membership**: `DecodeP256DHPublicKey` requires a 65-byte uncompressed ANSI X9.62 point (`0x04 || X || Y`) and validates curve membership via Go 1.27's `crypto/ecdh.P256().NewPublicKey`, rejecting compressed points, off-curve points, and the point at infinity.
- **Auth Secret Length**: `DecodeAuthSecret` requires a 16-byte (128-bit) CSPRNG secret per RFC 8291 §3.2.
- **Fresh Ephemeral Key & Salt Per Message**: Every `EncryptWebPush` call generates a fresh ephemeral P-256 ECDH key pair and 16-byte salt from `crypto/rand.Reader`.
- **Signing vs. Encryption Key Separation**: `Sender.PrepareRequest` rejects any subscription whose `p256dh` public key matches the server's VAPID public key (`ErrKeySeparationViolation`) and rejects ephemeral key collisions.
- **Origin-Isolated VAPID Token Cache**: `VAPIDTokenCache` keys entries by `(KeyID, AudienceOrigin, Subject)` and enforces a strict capacity limit (`MaxVAPIDCacheEntries = 256`), preventing a VAPID JWT signed for one push service origin or tenant subject from ever being sent to another origin.

---

## 3. Transferred Responsibilities on Custom Transports & Application Integration

- **Custom `HTTPClient` or `Transport`**: When a consumer supplies `SenderConfig.HTTPClient` or `SenderConfig.Transport`, `Sender` still wraps the `RoundTripper` to enforce `DestinationPolicy.ValidateEndpointURL` and `CheckRedirect`, and `Sender.Shutdown` will **not** close the caller-owned transport. However, the caller is responsible for configuring socket-level `net.Dialer.Control` SSRF checks and TLS verification on their custom `http.Transport`.
- **Authenticated User/Tenant Binding & CSRF**: Consuming applications must bind `Subscription.UserID` and `Subscription.TenantID` from the authenticated server session/token (never trusting a `user_id` or `tenant_id` field from the browser request body) and enforce CSRF protection (`X-CSRF-Token`) on subscribe, unsubscribe, and send endpoints.
- **Safe Notification Click Navigation**: Both the Go server (`ValidateSafeClickURL`) and the Service Worker (`sanitizeSameOriginPath`) reject `javascript:`, `data:`, `vbscript:`, protocol-relative `//evil.example`, backslash `/\evil.example`, and cross-origin URLs.
