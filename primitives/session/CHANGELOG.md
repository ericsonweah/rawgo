# Changelog (`rawgo-session`)

## v0.2.0 — Production & Publication Readiness Upgrade

### Security & Correctness Fixes
- **Distributed Multi-Node Optimistic CAS (`AtomicKVBackend`), Relational `SQLStore` & Eager-Touch Rebase Sync**: Added `AtomicKVBackend` (`SetNXContext`, `CompareAndSwapContext`, `IncrContext`, `SetAddContext`, `SetRemContext`, `SetMembersContext`) so `KVStore` achieves lock-free cross-node optimistic CAS, race-free multi-device user indexing, and atomic $O(1)$ `BumpUserSecurityEpoch` increments across separate app instances; added vendor-neutral `*database/sql.DB` `SQLStore` (`SQLDialectQuestion` `?` and `SQLDialectDollar` `$1`) implementing `Store`, `UserSessionStore`, and `SecurityEpochStore` with `UPDATE ... WHERE id = ? AND version = ?` optimistic CAS; synchronized caller `Data` snapshots on rebased `Save` across all stores so `TouchInterval == 0` eager touch saves never overwrite concurrent sibling keys on `Commit`.
- **Monotonic Per-User `SecurityEpoch` Fleet Invalidation (`SecurityEpochStore`)**: Added `Data.UserSecurityEpoch`, `ErrSessionEpochRevoked`, `Manager.BumpUserSecurityEpoch`, `Manager.UserSecurityEpoch`, and `Manager.RotatePasswordAndPreserveCurrent` across `MemoryStore`, `FileStore`, `KVStore`, and `SQLStore` (`const Version = "0.2.0"`), enabling $O(1)$ instant password-reset / credential-compromise session revocation while preserving the active rotated session.
- **Device Fleet Inventory, Selective Revocation & Mid-Session Anomaly Guard**: Added `DeviceMetadata`, `DeviceSessionInfo` (`IsCurrent`), `Manager.ListUserDeviceSessions`, `Manager.RevokeOtherUserSessions`, `SessionAnomalyPolicy`, `EvaluateSessionRisk` (`RiskActionAllow`, `RiskActionRequireStepUp`, `RiskActionRevokeSession`), and `Manager.AnomalyGuardMiddleware`.
- **Prevented Zombie Session Resurrection**: Added monotonic `Data.Version`, load-time base snapshots, and bounded revocation tombstones across `MemoryStore`, `FileStore`, and `KVStore`. Stale concurrent requests can no longer resurrect a session after `Destroy`, `Regenerate`, or `DestroyUserSessions` (`ErrSessionRevoked`).
- **Fixed `Regenerate` Lifetime Extension Bug**: `Regenerate` and `Migrate` now preserve the original `CreatedAt` and `AbsoluteExpiresAt` ceiling so repeated ID rotations cannot extend `AbsoluteLifetime` indefinitely.
- **Cross-Process `FileStore` Coherency**: `FileStore` now uses unique atomic temporary files (`sess_<id>.json.<rand>.tmp`), checks `os.Stat` modification times and `.tomb` tombstone files on `Load`/`Save`, and scans disk on `ListByUser`/`DeleteByUser`.
- **Distinct Backend Outage Errors (`ContextKVBackend` & `ErrStoreUnavailable`)**: Added `ContextKVBackend` (`GetContext`, `SetContext`, `DelContext`) and `NewContextKVStore` so storage/network failures surface `ErrStoreUnavailable` instead of silently appearing as missing sessions or successful logouts.
- **Trusted Proxy IP Extraction**: Added `Options.TrustedProxies` CIDR/IP allowlist for `X-Forwarded-For` parsing when `BindIPPrefix` is enabled.
- **Session-Bound BREACH-Resistant CSRF**: Added `Session.CSRFToken()`, `Session.VerifyCSRFToken()`, and `Manager.CSRFMiddleware()`.

### Features & Ergonomics
- Added `NewBoundedMemoryStore(maxSessions)`, `Options.MaxSessions`, `Options.MaxSessionBytes` (default 64 KiB), and `Options.MaxKeys` (default 256) with `ErrSessionTooLarge`.
- Added lifecycle transitions `Session.Clear()`, `Session.Migrate(ctx, destroyOld)`, `Session.RegenerateClean(ctx)`, `Session.Reset(ctx)`, and `Session.Save(ctx, w)`.
- Added `ConcurrencyPolicy` (`ConcurrencyLastWriteWins` with delta rebasing vs `ConcurrencyStrictVersion` returning `ErrSessionConflict`).
- Added `http.Hijacker` support and post-header mutation detection (`ErrHeaderAlreadyWritten`) on `Middleware`'s response writer wrapper.
- Added safe credential redaction on `Session.String()`, `Session.GoString()`, `Data.String()`, `Data.GoString()`, and `Event`.

## v0.1.0 — Initial Release
- Initial 32-shard `MemoryStore`, `FileStore`, `KVStore`, `EncryptedCookieCodec`, generic typed accessors (`GetTyped`, `SetTyped`, `PullTyped`, `RememberTyped`), flash bags, multi-device session listing, fingerprint binding, and step-up auth middleware.
