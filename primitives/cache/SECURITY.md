# `rawgo-cache` Security Model

## 1. Web Cache Deception & Session Bleed Prevention (`HTTPMiddleware`)

Shared HTTP response caches are a prime vector for Web Cache Deception and cross-user session bleed if authenticated or cookie-setting responses are cached under URL-only keys. `HTTPMiddleware` enforces secure defaults out of the box:

- **Authenticated Request Bypass**: Unless `HTTPCacheOptions.AllowAuthenticated` is explicitly enabled alongside a user-scoped `KeyFunc`, any request carrying an `Authorization` or `Cookie` header bypasses the shared cache (`X-RawGo-Cache: BYPASS`).
- **Sensitive Response Rejection**: Responses carrying `Set-Cookie`, `Vary: *`, or `Cache-Control` directives `private`, `no-store`, or `no-cache` are **never** stored in the cache. Under concurrent GET miss coalescing, uncacheable responses are never replayed to concurrent waiting requests; each waiter executes `next.ServeHTTP` independently.
- **Bounded Streaming Spillover (`MaxBodyBytes`)**: Responses exceeding `MaxBodyBytes` (default `4 MiB`) automatically flush headers and stream directly to the underlying `http.ResponseWriter` (`X-RawGo-Cache: BYPASS-LARGE`), preventing memory-exhaustion DoS on large downloads.

---

## 2. Key-Bound Authenticated Envelope Encryption (`AES-GCM`)

When L2 storage traverses shared Redis instances or persistent local disks (`FileBackend`, `SaveSnapshot`), configuring `Options.EncryptionKey` (16, 24, or 32 bytes for AES-128/192/256-GCM) provides confidentiality and cryptographic integrity:

- **Unique CSPRNG Nonces**: Every L2 write generates a fresh 12-byte nonce from `crypto/rand`.
- **Key-Bound Additional Authenticated Data (`AAD`)**: `rawgo-cache` binds the cache key and envelope metadata (`"rawgo-cache:v2:" + kind + ":" + codec + ":" + compFlag + ":" + key`) into the GCM authentication tag.
  - **Cross-Key Substitution Defense**: An attacker with read/write access to Redis or disk cannot copy ciphertext from `"tenantA:token"` onto `"tenantB:token"` — decryption fails with `ErrIntegrityFailure`.
  - **Plaintext Downgrade Defense**: When `EncryptionKey` is configured, unencrypted payloads or legacy `v1` envelopes are rejected with `ErrIntegrityFailure`.
- **Key Hygiene**: `NewWithOptions` copies the key slice internally so callers can immediately wipe their buffer via `cache.ZeroizeBytes(key)`, and `Close()` zeroizes the internal key copy.

---

## 3. Input Validation & Decompression / Wire Bounds

- **Key Validation (`ErrInvalidKey`)**: Empty keys, keys containing NUL (`\x00`) bytes, or keys exceeding `Options.MaxKeyBytes` (default `4096` bytes) are rejected in a single pass during FNV-1a hashing.
- **Entry & Memory Budgets (`ErrEntryTooLarge`)**: `MaxEntryBytes` and `MaxBytes` bound L1 memory consumption.
- **Gzip Zip-Bomb Protection**: Decompression uses `io.LimitReader(gz, MaxDecompressedBytes+1)` (default `64 MiB`), aborting with `ErrEntryTooLarge` before exhausting heap memory.
- **RESP2 Bulk Frame Cap**: `RESPClient` rejects bulk string headers larger than `64 MiB`, defending against rogue or corrupted RESP servers.
