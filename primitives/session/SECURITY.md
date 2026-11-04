# Security Guide & Threat Model (`rawgo-session`)

## 1. Session Identifier Generation & Signing

- **Entropy**: Session identifiers (`Data.ID`) and session-bound CSRF secrets (`Data.CSRFSecret`) are generated using `crypto/rand.Read` (256 bits / 32 bytes encoded as 64 lowercase hexadecimal characters).
- **Cookie Authentication (Server-Side Stores)**: Cookie values use `<64-hex-id>.<base64url(HMAC-SHA256(secret, id))>` verified in constant time via `crypto/subtle.ConstantTimeCompare`.
- **Stateless Encrypted Cookies (`StatelessCookie: true`)**:
  - Uses HKDF-SHA256 (`crypto/hkdf`) with domain separation info `"rawgo-session-aes-256-gcm"` to derive a 256-bit key from `Options.Secret` (and each entry in `Options.PreviousSecrets`).
  - Encrypts and authenticates JSON payloads with `AES-256-GCM` using a fresh 96-bit CSPRNG nonce per cookie emission and binds `CookieName` as Additional Authenticated Data (AAD) to prevent cross-cookie substitution.
  - Enforces the 4096-byte RFC 6265 browser cookie budget (`ErrCookieTooLarge`).
  - **Trade-off**: Stateless cookies cannot be revoked server-side before `ExpiresAt` without rotating `Secret` or maintaining a server-side revocation list. Use `MemoryStore`, `FileStore`, or `KVStore` when immediate server-side revocation (`Destroy`, `DestroyUserSessions`) is required.

## 2. Session Fixation & Privilege Change Protection

- Always call `s.Regenerate(r.Context())` (or `s.RegenerateClean(r.Context())`) upon login, privilege elevation, or password reset.
- `Regenerate`:
  1. Immediately deletes and records a **revocation tombstone** for the old session ID in the backing store.
  2. Generates a fresh 256-bit session ID and rotates the session-bound `CSRFSecret`.
  3. Preserves the original `CreatedAt` and `AbsoluteExpiresAt` ceiling so repeated session regenerations can never extend a session beyond `AbsoluteLifetime`.

## 3. Stale Concurrent Request & Zombie Resurrection Prevention

- When a session is destroyed (`Destroy`, `DestroyUserSessions`, `DestroyOtherSessions`) or regenerated (`Regenerate`, `Reset`), the backing store (`MemoryStore`, `FileStore`, `KVStore`) records a bounded revocation tombstone for the old session ID.
- If a slow concurrent request that loaded the session prior to revocation later attempts to commit, `Store.Save` returns `ErrSessionRevoked`, the store refuses to recreate the session, and `Manager.Commit` emits a cookie-clearing header (`MaxAge: -1`).

## 4. Client Fingerprint Binding & Trusted Proxies

- `BindUserAgent: true` binds the session to the client's `User-Agent` header in constant time.
- `BindIPPrefix: true` binds the session to the client's `/24` IPv4 subnet or `/48` IPv6 prefix so mobile/dual-stack address rotation within the same network is tolerated while cross-network cookie theft is rejected and invalidated.
- **Trusted Proxy Boundary (`Options.TrustedProxies`)**:
  - By default (`TrustedProxies: nil`), `X-Forwarded-For` is ignored and client IP is taken strictly from `r.RemoteAddr`.
  - When `TrustedProxies` is configured with explicit proxy IPs or CIDRs (e.g. `[]string{"10.0.0.0/8", "127.0.0.1"}`), `rawgo-session` inspects `X-Forwarded-For` right-to-left only when `r.RemoteAddr` belongs to a trusted proxy, selecting the first untrusted client IP.

## 5. Session-Bound BREACH-Resistant CSRF Protection

- `s.CSRFToken()` generates a 128-hex-character one-time masked token (`32-byte random mask || (mask XOR secret)`), preventing BREACH compression side-channel attacks on HTML responses while verifying in constant time against `s.VerifyCSRFToken(candidate)`.
- `mgr.CSRFMiddleware(onError)` enforces token verification on `POST`, `PUT`, `PATCH`, and `DELETE` requests via `X-CSRF-Token`, `X-XSRF-Token`, or `_csrf` form field.

## 6. Redaction & Error Safety

- `Session.String()`, `Session.GoString()`, `Data.String()`, `Data.GoString()`, and `Event.SessionIDPrefix` expose at most the first 8 hex characters of the session ID and never include raw session IDs, cookie values, or cryptographic secrets.
