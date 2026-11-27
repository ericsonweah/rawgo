# `rawgo-live` Security Model & Threat Assumptions

## Core Security Invariant

> **Never assume a browser-supplied component ID, snapshot, room name, or action name constitutes authorization.**

Every incoming WebSocket frame, HTTP JSON fallback payload, HTML `<form>` submission, and multipart upload is treated as untrusted input.

---

## Threat Mitigations Built Into `primitives/live`

### 1. State Tampering, Cross-User & Cross-Session Replay (`SnapshotCodec`)
- **HMAC-SHA256 Canonical Signing**: Every snapshot (`SnapshotPayload`) is signed with an HKDF-style domain-separated subkey (`rawgo-live/v1/snapshot-hmac`) and verified with `crypto/subtle.ConstantTimeCompare`.
- **Principal Binding (`BindSession` & `BindUser`)**: Snapshots bind `SessionID`, `UserID`, and `TenantID` inside both the signed payload and the AEAD Additional Authenticated Data (`AAD`). If User B (or another session) replays User A's valid snapshot, `SnapshotCodec.Open` rejects it with `ErrSnapshotMismatch` (`session_mismatch`).
- **Confidentiality (`EncryptSnapshots: true`)**: When enabled (default in `mvc.App` and `examples/live-showcase`), `State`, `Props`, and nested `Children` snapshots are encrypted with **`AES-256-GCM`** using a fresh cryptographic 96-bit random nonce per seal so browsers cannot inspect serialized state values. Field tags `live:"-"` or `json:"-"` exclude server-only fields from snapshots altogether.
- **Expiration & Key Rotation**: Snapshots enforce `SnapshotMaxAge` (`ExpiresAt` Unix ms) and support zero-downtime key rotation via `PreviousSecrets`.

### 2. CSRF & Cross-Origin Hijacking (`ValidateOrigin` & `VerifyCSRF`)
- **Origin & `Sec-Fetch-Site` Checks**: WebSocket upgrades (`GET /_live`), HTTP actions (`POST /_live/action`), and uploads (`POST /_live/upload`) enforce strict `Same-Origin` host matching (or explicit `AllowedOrigins`), plus `Sec-Fetch-Site` validation when `Origin` is omitted.
- **Session-Bound CSRF Tokens**: State-changing HTTP endpoints and WebSocket handshakes verify HMAC session-bound CSRF tokens (`X-CSRF-Token`, `_csrf`, `_live_csrf`, or `?csrf=`), or delegate to `Config.CSRFVerifier` (`security.CSRFProtector` in MVC).

### 3. Per-Action & Per-Room Authorization
- **Action Authorization**: Components implementing `ActionAuthorizer` run `AuthorizeAction(ctx, action, params)` before any field mutation or method call. Reserved lifecycle and `ComponentBase` helper methods (`Mount`, `Render`, `SetID`, `Emit`, `StartTask`, etc.) are blocked from remote invocation in `reservedComponentMethods`.
- **Channel / Room Authorization**: `Config.RoomAuthorizer(ctx, principal, room)` gates every `join` frame and `?rooms=` SSE subscription. By default, only `public:*`, matching `user:<Principal.UserID>`, and matching `session:<Principal.SessionID>` rooms are permitted unless explicitly authorized.

### 4. XSS & Unsafe HTML Injection
- `RenderTemplate` uses Go's `html/template` with context-aware HTML/attribute/URL/JS auto-escaping.
- Static assets (`client.js`, `client.css`) and JSON endpoints always emit `X-Content-Type-Options: nosniff`.

### 5. Abuse, DoS, Replay & Information Disclosure
- **Rate Limiting**: Per-session token-bucket `RateLimiter` (`RateLimitPerSec`, `RateLimitBurst`) throttles abusive action/upload bursts (`429 Too Many Requests` / `rate_limited`).
- **Payload & Resource Caps**: `MaxMessageBytes` (`http.MaxBytesReader` & RFC 6455 frame length check), `MaxConnections`, `MaxComponentsPerConnection`, `MaxAsyncTasksPerComponent`, `SendQueueSize`, `WriteTimeout`, and `UploadConfig` (`MaxFileSize`, `MaxFiles`, `MaxTotalBytes`, `AllowedMIMEs`).
- **Duplicate Submission Protection**: 128-entry per-session `IdempotencyRing` ignores retried `ActionID`s (`duplicate_ignored`).
- **Error Sanitization (`SanitizeError`)**: Internal Go errors (database strings, file paths, stack details) are logged via `Hooks.OnError` and replaced with generic `"Action could not be completed."` unless explicitly wrapped in `PublicError` or `ValidationError`.
