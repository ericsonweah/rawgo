# `rawgo-pwa` Security Policy & Threat Model

## 1. Origin Boundaries, Namespacing, and Multi-Tenant Isolation

- **Same-Origin Enforcement**: All Manifest URLs (`start_url`, `scope`, `shortcuts[].url`, `share_target.action`, `protocol_handlers[].url`), Precache URLs, CacheRule path prefixes, Outbox request targets, and Web Push notification click navigation targets are strictly validated as same-origin paths (`/` prefix, no `//` protocol-relative bypass, no `..` traversal, no control characters, no `javascript:`/`data:`/`vbscript:` schemes).
- **Important Disclosure on Shared Origins**: Cache Storage and IndexedDB are scoped by browser **origin** (`scheme + host + port`), not by URL path or cache namespace. While `rawgo-pwa` prefixes its Cache Storage buckets (`<namespace>-v<buildHash>:...`) and IndexedDB databases (`<namespace>-db`) to avoid accidental collisions and only deletes its own prefixed buckets, **URL subpaths and cache namespacing are NOT a cryptographic security boundary between mutually untrusted applications or tenants sharing the same origin.** Untrusted tenants must be isolated on separate origins (subdomains).

## 2. Offline Caching & Private Data Threat Model

- **Default Network-Only Exclusions**: Authentication, session, account, administration, security, webhook, and real-time endpoints (`/login`, `/logout`, `/signin`, `/signout`, `/auth/`, `/admin`, `/account`, `/security`, `/webhooks/`, `/_live`, `/_sdspa/events`, `/ws/`) are excluded from precaching and defaulted to `network-only`.
- **Explicit HTTP Directive Enforcement**: Because browser `cache.put()` does not automatically enforce HTTP `Cache-Control` headers, `sw.js` explicitly inspects responses before admission:
  - Responses with `Cache-Control: no-store` are **never** written to Cache Storage.
  - Responses with `Cache-Control: private` or `Vary: *` are rejected unless the matching `CacheRule` explicitly sets `AllowPrivate: true`.
  - Redirected responses (`resp.redirected === true`, such as login redirects) and non-200 responses are never admitted to Cache Storage.
- **Identity-Scoped Private Caching**: When `AllowPrivate: true` is opted into by an application, entries are stored in an epoch-scoped bucket (`<namespace>-private-<epoch>`) and purged immediately on logout, account switch (`RAWGO_PWA_SET_EPOCH` / `RAWGO_PWA_CLEAR_PRIVATE`), or `POST /_pwa/recover?clear_site_data=1`.
- **Offline Content != Server Authorization**: Rendering cached HTML or JSON offline on a client device does not grant or prove current server-side authorization. All server mutations must still verify active session credentials and permissions on the Go server.

## 3. Offline Outbox & Credential Protection

- **Forbidden Credential Fields**: Both `client.js` and the server-side `OutboxCoordinator` reject payloads containing sensitive credential or payment fields (`password`, `current_password`, `new_password`, `totp`, `otp`, `recovery_code`, `cvv`, `cvc`, `card_number`, `pan`, `secret`, `client_secret`, `private_key`, `api_key`, `access_token`, `refresh_token`).
- **No Stored Session Tokens in Outbox Records**: Queued IndexedDB records never store raw cookies, bearer tokens, or static CSRF tokens. Before replaying queued operations, `client.js` queries `GET /_pwa/session-context` (`Cache-Control: no-store, private`, `Sec-Fetch-Site: same-origin`) to verify the current user identity epoch and obtain a fresh CSRF token.
- **Principal-Scoped Server Receipts**: Server-side deduplication receipts and `GET /_pwa/outbox/status` lookups are keyed by `(PrincipalID, OperationID)` so one user can never probe or replay another user's operation ID.

## 4. Web Push Security & SSRF Prevention

- **RFC 8291 End-to-End Payload Encryption**: Notification payloads are encrypted with `aes128gcm` using ephemeral P-256 ECDH (`crypto/ecdh`) and HKDF-SHA-256 (`crypto/hmac`, `crypto/sha256`) so intermediate push servers cannot read notification contents in plaintext.
- **SSRF Socket Guard on Push Endpoints**: `ValidatePushEndpoint` and `newPushSafeHTTPClient` require `https://`, forbid URL credentials/queries/fragments, block HTTP redirects, and enforce a `net.Dialer.Control` socket check that rejects loopback (`127.0.0.0/8`, `::1`), private RFC 1918 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), link-local/cloud metadata (`169.254.0.0/16`, `fe80::/10`), CGNAT (`100.64.0.0/10`), and multicast addresses unless `AllowLoopbackPushTest` is explicitly enabled in local tests.
- **Secret Redaction**: `VAPIDKeys.Redacted()`, `PushSubscription.Redacted()`, and `DiagnosticEvent.Redacted()` mask private keys, auth secrets, and endpoint tokens before logging or serialization.
