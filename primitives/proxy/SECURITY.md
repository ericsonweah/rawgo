# Security Policy & Trust Boundaries (`rawgo-proxy`)

`rawgo-proxy` enforces defensive reverse-proxy defaults out of the box using only Go's standard library (`net`, `net/http`, `net/netip`, `crypto/tls`, `net/url`). It does not import `rawgo-security` or any third-party package.

---

## 1. Threat Model & Trust Boundaries

1. **No Open Forward Proxy or Unrestricted `CONNECT` Tunnel**:
   - Inbound `CONNECT` requests are rejected immediately (`405 Method Not Allowed`, `ErrMethodNotAllowed`).
   - Absolute-form request URIs (`GET http://evil.example/ HTTP/1.1`) never override the backend pool selected by the proxy's routing table; the outbound destination scheme, host, and port always come from the configured `BackendConfig.URL`.
2. **SSRF & DNS-Rebinding Defenses (`DestinationPolicy`)**:
   - By default (`DefaultDestinationPolicy()`), `rawgo-proxy` blocks private (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`), loopback (`127.0.0.0/8`, `::1`), link-local / cloud metadata (`169.254.0.0/16`, `fe80::/10`), multicast, and unspecified (`0.0.0.0`, `::`) addresses.
   - **Dial-Time Verification**: `newSafeDialContext` resolves hostnames at connection establishment time and validates **every resolved IP** against `DestinationPolicy` before dialing `net.Dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))`. This prevents DNS-rebinding attacks where a hostname resolves to a public IP during config validation and later resolves to `169.254.169.254` or `127.0.0.1` at dial time.
   - Local development and internal service meshes must opt in explicitly via `AllowLocalDestinationPolicy()` or explicit `AllowedCIDRs` / `AllowedHosts`.
3. **Path Traversal, Smuggling, and Control-Character Rejection**:
   - `validateIncomingRequestSecurity` rejects requests containing NUL bytes (`\x00`), CR/LF control characters in paths or `Host` headers, dot-segment traversals (`..`, `%2e%2e`), or conflicting multiple `Content-Length` values (`400 Bad Request`).
   - Go's standard `net/http` framing is preserved (`Transfer-Encoding: chunked` vs `Content-Length`), and downstream bodies are bounded via `http.MaxBytesReader` (`Limits.MaxRequestBodyBytes`, `32 MiB` default, returning `413 Payload Too Large`).
4. **Hop-by-Hop & `Connection`-Nominated Header Hygiene (RFC 7230 §6.1)**:
   - `stripHopByHopHeaders` strips standard hop-by-hop headers (`Connection`, `Proxy-Connection`, `Keep-Alive`, `Proxy-Authenticate`, `Proxy-Authorization`, `Te`, `Trailer`, `Transfer-Encoding`, `Upgrade`) **and** every header field name dynamically listed inside the incoming `Connection` header before forwarding.
   - This prevents an untrusted client from sending `Connection: X-Forwarded-For, X-Internal-Auth` to trick a naive proxy into stripping or mutating security headers.
   - `Upgrade` and `Connection: Upgrade` are preserved **only** when the matched route explicitly sets `AllowWebSocket: true` and the request is a valid `GET` WebSocket upgrade (`Upgrade: websocket`).
5. **Trusted Proxy & `X-Forwarded-*` / `Forwarded` Spoofing Prevention**:
   - By default (`TrustedProxyPolicy.TrustAll: false`, `TrustedCIDRs: nil`), downstream `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Forwarded-Host`, `X-Real-IP`, and RFC 7239 `Forwarded` headers are **untrusted and overwritten** with the direct peer address (`r.RemoteAddr`), scheme (`http`/`https`), and `r.Host`.
   - Prior `X-Forwarded-*` chains are appended to only when the immediate peer IP matches `TrustedProxyPolicy.TrustedCIDRs` (or `TrustAll: true`).
6. **Upstream TLS & mTLS Defaults (`TLSConfig`)**:
   - Minimum TLS version defaults to `tls.VersionTLS12` (configurable to `tls.VersionTLS13`).
   - Hostname and certificate chain verification are always enabled unless `InsecureSkipVerify: true` is explicitly configured for a non-production backend.
   - Supports custom PEM Root CAs (`RootCAPEM`) and mutual TLS client certificates (`ClientCertPEM` + `ClientKeyPEM`).
7. **Credential & Secret Redaction**:
   - Backend URLs containing userinfo (`http://user:secret@host`) are redacted in `Snapshot()`, `SnapshotHandler()`, and error logs (`RedactedURL`).
   - Sensitive query keys (`token`, `access_token`, `api_key`, `key`, `secret`, `password`, `sig`, `signature` when `RedactQuery: true`) and headers (`Authorization`, `Cookie`, `Set-Cookie`, `Proxy-Authorization`, `X-Api-Key`) are redacted (`REDACTED`) via `RedactURLQuery` and `RedactHeaderMap`.

---

## 2. Adversarial Fuzzing & Verification Commands

Run the unit, race, TLS, SSRF, smuggling, and fuzz suites locally without network access:

```bash
cd primitives/proxy
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -v -race -run TestSecurityTrustBoundariesSSRFAndTLS ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -fuzz=FuzzRouteMatchAndRewrite -fuzztime=5s ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -fuzz=FuzzTrustedProxyAndRedaction -fuzztime=5s ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -fuzz=FuzzValidateConfig -fuzztime=5s ./...
```
