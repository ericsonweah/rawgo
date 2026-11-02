# `rawgo.local/primitives/session` (`rawgo-session`)

Standalone, 100% zero-dependency server-side and stateless encrypted-cookie HTTP session management primitive for Go.

## 4 Architectural Pillars

1. **Pillar 1 — 32-Shard `MemoryStore` (`338.5 ns/op`), L1-Cached `FileStore`, Stateless `EncryptedCookieCodec` (`AES-256-GCM`) & Pluggable `KVStore`**:
   - **32-Shard `MemoryStore`**: FNV-1a sharded concurrent session storage with an inverted `UserID -> sessionIDs` index (`ListByUser`, `DeleteByUser`).
   - **L1-Cached `FileStore`**: Write-through in-memory 32-shard L1 cache paired with atomic temp-file + `os.Rename` disk persistence.
   - **Stateless `EncryptedCookieCodec` (`Options.StatelessCookie`)**: Encrypts and authenticates the session payload inside an `AES-256-GCM` cookie with `HKDF-SHA256` key derivation, zero-downtime `PreviousSecrets` rotation, and 4096-byte RFC 6265 size protection (`ErrCookieTooLarge`).
   - **Pluggable `KVStore`**: `KVBackend` interface (`Get`, `Set`, `Del`) allowing sessions to be stored in `rawgo-redis` or `rawgo-cache` without cross-primitive dependencies.
2. **Pillar 2 — Compile-Time Generic Typed Session Values, Scoped Flash Bags, Old-Input PRG & Touch Debouncing**:
   - `GetTyped[T]`, `SetTyped[T]`, `PullTyped[T]`, and `RememberTyped[T]` plus scalar helpers (`GetInt`/`SetInt`, `GetBool`/`SetBool`, `GetFloat64`/`SetFloat64`, `Increment`/`Decrement`, `Pull`, `Has`, `Keys`).
   - `AddFlash`/`PopFlashes`, `FlashValue`/`PopFlashValue`, `FlashInput`/`PopOldInput`, and `Options.TouchInterval` write debouncing.
3. **Pillar 3 — Multi-Device Session Control Plane & Concurrent Session Limits**:
   - Tracks `DeviceSession` metadata (`ClientIP`, `UserAgent`, `DeviceName`, `CreatedAt`, `LastActiveAt`, `Current`).
   - `mgr.ListUserSessions(ctx, userID, currentID)`, `mgr.DestroyUserSessions(ctx, userID)`, `mgr.DestroyOtherUserSessions(ctx, userID, keepID)`, `s.DestroyOtherSessions(ctx)`, and `Options.MaxSessionsPerUser`.
4. **Pillar 4 — Client Fingerprint Binding (`BindUserAgent`, `BindIPPrefix`), Step-Up Auth (`RequireRecentAuthMiddleware`) & `SessionStats`**:
   - Subnet-aware IP prefix (`/24` IPv4, `/48` IPv6) and `User-Agent` binding (`Stats().FingerprintRejects`).
   - `s.MarkAuthenticatedNow()`, `s.IsRecentlyAuthenticated(maxAge)`, and `mgr.RequireRecentAuthMiddleware(maxAge, handler)`.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -run='^$' -bench=Benchmark -benchmem ./...
```
