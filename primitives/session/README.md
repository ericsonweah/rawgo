# `rawgo-session` (`github.com/ericsonweah/rawgo/primitives/session`)

`rawgo-session` is a zero-third-party-dependency, standalone HTTP session management, multi-store persistence, concurrency-coherent, and security-hardened primitive for Go applications and the RawGo ecosystem.

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/session` (local pre-publication module path; publication candidate: `github.com/<owner>/rawgo-session`)
- **Package Name**: `session`
- **Version**: `0.2.0` (`session.Version == "0.2.0"`)
- **Go Toolchain**: Go 1.27.3 (`stdlib` only; zero external or `golang.org/x` dependencies; zero sibling RawGo primitive imports)

---

## Architectural Highlights

1. **5 Storage Backends & Unified Conformance**:
   - **`MemoryStore` / `NewBoundedMemoryStore(maxSessions)`**: 32-shard FNV-1a concurrent in-memory store with O(1) inverted `UserID` indexing, per-shard LRU capacity eviction, and bounded revocation tombstones.
   - **`FileStore`**: Atomic write-rename (`0600`) durable JSON file store accelerated by a 32-shard write-through L1 memory cache with disk `os.Stat` modification coherence and cross-process `.tomb` revocation tombstones.
   - **`KVStore` (`KVBackend`, `ContextKVBackend` & `AtomicKVBackend`)**: Pluggable key-value store adapter (used by `mvc.RedisSessionBackend` with `rawgo-redis`) supporting `context.Context` propagation, `ErrStoreUnavailable` backend outage distinction, lock-free cross-node optimistic CAS (`SetNXContext` / `CompareAndSwapContext`), atomic $O(1)$ `IncrContext` epoch bumps, race-free `SetAddContext`/`SetRemContext`/`SetMembersContext` device indexing, and distributed revocation tombstones.
   - **`SQLStore` (`NewSQLStore(ctx, db, opts...)`)**: Vendor-neutral relational `*database/sql.DB` store supporting `SQLDialectQuestion` (`?` for SQLite/MySQL/MariaDB) and `SQLDialectDollar` (`$1..$N` for PostgreSQL), database-level `UPDATE ... WHERE id = ? AND version = ?` optimistic CAS, durable revocation tombstones, indexed `user_id` queries, `CleanupExpired`, and atomic `SecurityEpochStore` persistence without external driver imports.
   - **`EncryptedCookieCodec` (`StatelessCookie: true`)**: Stateless client-side session storage sealed with **AES-256-GCM** using **HKDF-SHA256** derived keys, binding `CookieName` as Additional Authenticated Data (AAD), enforcing the 4096-byte RFC 6265 browser cookie budget (`ErrCookieTooLarge`), and supporting multi-key rotation (`PreviousSecrets`).
2. **Deterministic Concurrency & Stale-Request Protection**:
   - Every session record carries a monotonic `Version` and a base snapshot (`base *Data`) captured at load time.
   - Revoked or regenerated session IDs record bounded **revocation tombstones** across `MemoryStore`, `FileStore`, and `KVStore`. A slow concurrent request that loaded a session prior to `Destroy`, `Regenerate`, or `DestroyUserSessions` cannot resurrect the session on `Commit`; `Store.Save` rejects the write with `ErrSessionRevoked` and `Commit` emits a cookie-clearing header (`MaxAge: -1`).
   - Configurable `ConcurrencyPolicy`:
     - `ConcurrencyLastWriteWins` (default): Atomically rebases key/flash/input deltas onto the latest stored version while preserving security state (`UserID`, `AuthAt`, `CSRFSecret`, `CreatedAt`, `AbsoluteExpiresAt`) and preventing overlapping requests from resurrecting already-popped flash messages.
     - `ConcurrencyStrictVersion`: Rejects concurrent writes with `ErrSessionConflict`.
3. **Complete Lifecycle Semantics**:
   - `Regenerate(ctx)` / `Migrate(ctx, destroyOld)`: Rotates the session ID and session-bound CSRF secret while preserving values and the original `CreatedAt` and `AbsoluteExpiresAt` ceiling (never extending `AbsoluteLifetime`).
   - `RegenerateClean(ctx)`: Rotates the session ID and clears pre-authentication values/flashes while preserving `CreatedAt` and `AbsoluteExpiresAt`.
   - `Clear()`: Clears values, flashes, and old input while keeping the current session ID.
   - `Reset(ctx)`: Destroys the old session ID and initializes a brand-new blank session with a fresh `CreatedAt`.
   - `Destroy(ctx)`: Deletes and tombstones the server-side session immediately and clears the client cookie.
4. **Session-Bound BREACH-Resistant CSRF & Step-Up Auth**:
   - `Session.CSRFToken()` / `Session.VerifyCSRFToken(token)` / `Manager.CSRFMiddleware(onError)` provide per-response XOR-masked 128-hex-char tokens bound to the session's 256-bit `CSRFSecret`.
   - `Session.MarkAuthenticatedNow()`, `Session.IsRecentlyAuthenticated(maxAge)`, and `Manager.RequireRecentAuthMiddleware(maxAge, onStepUp)` enforce step-up ("sudo mode") re-verification.
5. **Monotonic Per-User `SecurityEpoch` Instant Fleet Invalidation (`v0.2.0`)**:
   - `SecurityEpochStore` (`MemoryStore`, `FileStore`, `KVStore`) maintains a monotonic per-user `UserSecurityEpoch uint64` via `Manager.BumpUserSecurityEpoch(ctx, userID)` and `Manager.UserSecurityEpoch(ctx, userID)`.
   - Newly authenticated sessions automatically stamp the user's current `SecurityEpoch`; `LoadRequest`, `Middleware`, and `Commit` reject older-epoch sessions in $O(1)$ with `ErrSessionEpochRevoked` and clear the client cookie.
   - `Manager.RotatePasswordAndPreserveCurrent(ctx, currentSess)` bumps the user's `SecurityEpoch` while atomically regenerating and restamping `currentSess` at the new epoch so all other sessions are invalidated while the active user stays seamlessly signed in.
6. **Device Fleet Inventory, Selective Revocation & Mid-Session Anomaly Guard (`v0.2.0`)**:
   - Structured `DeviceMetadata` (`SetDeviceMetadata`, `DeviceMetadata`) and `DeviceSessionInfo` (`IsCurrent`) via `Manager.ListUserDeviceSessions(ctx, userID, currentSessionID)` and `Manager.RevokeOtherUserSessions(ctx, userID, keepSessionID)`.
   - `SessionAnomalyPolicy` / `EvaluateSessionRisk(prev, curr)` and `Manager.AnomalyGuardMiddleware(policy)` enforce `RiskActionAllow`, `RiskActionRequireStepUp`, and `RiskActionRevokeSession` on sudden IP-prefix + User-Agent family drift, device ID mismatch, or authentication assurance downgrades (`aal3 -> aal2 -> aal1`).

---

## Quick Start (Standalone `net/http`)

```go
package main

import (
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

func main() {
	mgr, err := session.NewManager(session.Options{
		Store:              session.NewBoundedMemoryStore(10000),
		Secret:             []byte("replace-with-32-byte-high-entropy-secret!"),
		CookieName:         "__Host-sid",
		CookiePath:         "/",
		SecureCookie:       true,
		SameSite:           http.SameSiteLaxMode,
		IdleTimeout:        2 * time.Hour,
		AbsoluteLifetime:   24 * time.Hour,
		TouchInterval:      time.Minute,
		BindUserAgent:      true,
		BindIPPrefix:       true,
		TrustedProxies:     []string{"10.0.0.0/8", "127.0.0.1"},
		MaxSessionsPerUser: 5,
	})
	if err != nil {
		panic(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if err := s.Regenerate(r.Context()); err != nil {
			http.Error(w, "session error", http.StatusInternalServerError)
			return
		}
		s.SetUserID("user-42")
		s.AddFlash("success", "Signed in!")
		w.WriteHeader(http.StatusOK)
	})

	http.ListenAndServe(":8080", mgr.Middleware(mgr.CSRFMiddleware(nil)(mux)))
}
```

---

## Verification

```sh
cd primitives/session
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -run=^$ -bench=. -benchmem ./...
```

See also:
- [SECURITY.md](./SECURITY.md) — Threat model, cookie flags, fixation resistance, trusted proxy IP binding, and CSRF guidance.
- [PERFORMANCE.md](./PERFORMANCE.md) — Reproducible benchmark methodology and allocation profiles.
- [CHANGELOG.md](./CHANGELOG.md) — Release history and upgrade notes.
- [PUBLICATION_CHECKLIST.md](./PUBLICATION_CHECKLIST.md) — Pre-publication verification checklist.
