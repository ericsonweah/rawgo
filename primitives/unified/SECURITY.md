# Security Policy and Threat Model — `rawgo-unified`

`rawgo-unified` serves HTTP, WebSocket, Custom TCP, and UDP on the exact same configured local IP address and numeric port. Combining multiple transports on one endpoint introduces specific cross-protocol, resource-exhaustion, and cryptographic-boundary risks. This document specifies the security controls, defaults, and explicit boundaries implemented in `rawgo-unified`.

---

## 1. TLS Modes, ALPN, and No-Silent-Downgrade Policy

### TLS Modes (`TLSMode`)
- **`TLSModeDisabled` (`"disabled"`)**: Default when `ServerConfig.TLS == nil`. The TCP listener serves plaintext HTTP/1.1, WS, HTTP/2 h2c, RawGo TCP Envelope v1, and registered plaintext custom TCP services.
- **`TLSModeRequired` (`"required"`)**: Default whenever `WithTLS(...)` or `ServerConfig.TLS != nil` is configured. Every incoming TCP connection is inspected via `inspectTLSClientHello`:
  - Connections beginning with a valid TLS 1.2/1.3 `ClientHello` record (`0x16 0x03 ...`) proceed to a bounded `crypto/tls` handshake (`ClassificationTimeout`, default `5s`).
  - Any plaintext TCP connection on a `TLSModeRequired` server is **immediately rejected and closed** before reaching any protocol handler (`TLSPlaintextRejected` counter incremented; `EventTLSHandshakeFailed` emitted).
  - Setting `AllowMixedPlaintext: true` while `TLSMode == TLSModeRequired` is rejected at startup by `ServerConfig.Validate()`.
- **`TLSModeMixedOptional` (`"mixed_optional"`)**: Only active when both `WithTLSMode(TLSModeMixedOptional)` and `WithAllowMixedPlaintext(true)` are explicitly configured. Allows the TCP demultiplexer to accept TLS `ClientHello` records (promoting them to HTTPS, WSS, HTTP/2 `h2`, or TLS custom TCP) and plaintext prefixes on the same TCP listener, while still rejecting plaintext connections for custom `TCPService` registrations that set `RequireTLS: true`.

### ALPN and Post-TLS Classification
During the TLS handshake, `unified.Server` advertises `h2`, `http/1.1`, `rawgo-tcp-v1`, and any custom `TCPService.ALPNProtos`:
- **`h2`**: Handed directly to the HTTP server's `TLSNextProto["h2"]` handler as an unwrapped `*tls.Conn` for native HTTP/2 multiplexing.
- **`http/1.1`**: Handed directly to the HTTP/1.1 + WSS server.
- **`rawgo-tcp-v1` / Custom ALPN**: Handed directly to the matching TCP service with TLS state (`c.TLSConnectionState()`) and mTLS peer identity (`ExtractTLSIdentity`) preserved.
- **No ALPN negotiated**: If `TLSNextProtoFallbackClassify` is `true` (default), the server performs bounded post-TLS byte classification on the decrypted stream (`PrebufferedConn` preserves `r.TLS` on `*http.Request` and `c.TLSConnectionState()` on `*utcp.Conn`).

---

## 2. Cryptographic Boundary: TCP TLS Does Not Secure UDP

> [!IMPORTANT]
> Configuring `WithTLS(...)` on `unified.Server` secures the **TCP listener** (HTTPS, WSS, HTTP/2 `h2`, and TLS Custom TCP). It **never** encrypts or authenticates UDP datagrams on the companion `net.PacketConn`. `rawgo-unified` does not claim or invent DTLS or QUIC over the UDP socket.

To secure UDP traffic on the unified port, configure `rawgo-unified`'s dedicated UDP security controls on `ServerConfig.UDPConfig` or via route middleware:

1. **Stateless Source-Address Verification (`CookieProtector`)**:
   - Prevents spoofed-IP reflection and state-table exhaustion using rotating HMAC-SHA256 stateless challenges (`UDPChallengeMiddleware` / `ServerConfig.UDPConfig.CookieProtector`).
2. **Envelope Authentication & AEAD Encryption (`PacketProtector` & `KeyRing`)**:
   - Protects RawGo UDP Envelope v1 packets with **HMAC-SHA256** (`SecurityFlagAuthenticated`) or **AES-256-GCM AEAD** (`SecurityFlagEncrypted`, 12-byte random nonce + 16-byte authentication tag, header bound as AAD) and a 64-packet sliding anti-replay window per peer (`UDPAuthMiddleware(protector)`).
   - Route-scoped `UDPAuthMiddleware(protector)` automatically binds `protector` to `UDPContext` so `c.ReplyBytes` / `c.ReplyJSON` signs and encrypts outgoing responses with the active key ID.

---

## 3. Anti-Amplification and Unauthenticated UDP Source Policy

- An unverified UDP source address (`net.Addr`) can be trivially forged by an off-path attacker and must **never** be treated as verified identity.
- By default, `ServerConfig.UDPConfig.MaxAmplificationFactor = 3`. Before a peer has been verified by a valid `CookieProtector` token or `PacketProtector` MAC/AEAD tag, any outgoing UDP response larger than `3 × len(request)` is blocked (`ErrAmplificationLimit` / `AmplificationDrops` metric incremented).

---

## 4. Cross-Protocol Confusion Prevention

- **Startup Matcher Validation**: `validateProtocolMatchers` rejects duplicate service names, empty prefixes, prefixes exceeding `MaxClassificationBytes`, and any custom prefix that collides with HTTP methods (`GET `, `POST `, `PRI * `, etc.) or RawGo TCP Envelope v1 (`RT\x01`).
- **No Unsafe Fallback**:
  - A failed TLS handshake closes the connection immediately; it never falls back to plaintext HTTP or TCP.
  - A malformed HTTP request routed to `uhttp` returns `400 Bad Request` and closes; it never falls back to a custom TCP service.
  - Unknown bytes that match no registered protocol within `MaxClassificationBytes` (`64` bytes default) or `ClassificationTimeout` (`5s` default) are rejected and closed immediately (`UnknownProtocolDrops` / `ClassificationTimeouts`).

---

## 5. HTTP CORS vs. WebSocket Origin Validation

- **HTTP CORS** (`uhttp.CORSMiddleware`) and **WebSocket Handshake Origin validation** (`WSConfig.Upgrader.OriginPolicy`) are configured and enforced independently.
- By default, WebSocket upgrades enforce `OriginSameHost` (browser `Origin` header host must match the request `Host` header, and `Origin: null` is rejected unless explicitly allowed).
- Wildcard origins with `AllowCredentials: true` are rejected at configuration time.
- **Security Note**: Non-browser clients can supply arbitrary `Origin` headers. Neither CORS nor `Origin` validation replaces authentication (`HTTPAuthMiddleware`, `WSAuthMiddleware`, `TCPAuthMiddleware`, `UDPAuthMiddleware`).

---

## 6. Trusted Proxy Boundary

- `X-Forwarded-For`, `X-Real-IP`, and `Forwarded` headers are **untrusted and ignored by default**.
- Client IP extraction (`uhttp.ClientIP`, WebSocket handshake IP rate limiting) uses `RemoteAddr` unless the immediate peer IP matches an explicit CIDR in `WithTrustedProxies(...)`.

---

## 7. Resource Bounds and Abuse Defenses

| Control | Default Bound | Config Field / Option |
| :--- | :--- | :--- |
| Max Pending TCP Classifications / TLS Handshakes | `512` | `MaxPendingClassifications` / `WithClassificationBounds` |
| TCP Classification Deadline | `5s` | `ClassificationTimeout` / `WithClassificationBounds` |
| Max Classification Peek Bytes | `64` bytes | `MaxClassificationBytes` / `WithClassificationBounds` |
| Max Active TCP Connections (Global / Per-IP) | `4096` / `128` | `WithConnectionLimits(maxTotal, maxPerIP)` |
| HTTP ReadHeaderTimeout / MaxHeaderBytes | `5s` / `64 KiB` | `HTTPConfig.ReadHeaderTimeout` / `MaxHeaderBytes` |
| HTTP MaxBodyBytes | `4 MiB` | `HTTPConfig.MaxBodyBytes` |
| WebSocket MaxFrameBytes / MaxMessageBytes | `256 KiB` / `1 MiB` | `WSConfig.Upgrader` |
| WebSocket Decompression Bomb Cap (`permessage-deflate`) | Strictly bounded by `MaxMessageBytes` via `io.LimitReader` | `WSConfig.Upgrader.EnableCompression` (disabled by default) |
| WebSocket Per-Session Message Rate Limit | `100 msg/s` (burst `200`) | `WSConfig.RateLimitPerSec` / `RateLimitBurst` |
| Custom TCP MaxFrameBytes / MaxQueuedWriteBytes | `1 MiB` / `4 MiB` | `TCPConfig.MaxFrameBytes` / `MaxQueuedWriteBytes` |
| UDP MaxPacketBytes / MaxInFlight Workers | `4096 B` / `128` workers | `UDPConfig.MaxPacketBytes` / `WithUDPConcurrency` |
| UDP Unverified Amplification Limit | `3x` request size | `UDPConfig.MaxAmplificationFactor` |
| Sensitive Log / Diagnostic Redaction | Redacts `authorization`, `cookie`, `token`, `secret`, `password`, `api_key` | `RedactSensitiveMap` |
