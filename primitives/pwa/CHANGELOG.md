# Changelog — `rawgo-pwa` (`github.com/ericsonweah/rawgo/primitives/pwa`)

## `v0.1.0` — Initial Release

### Added
- **Manifest & Icons (`manifest.go`, `icons.go`)**:
  - W3C Web Application Manifest types, subpath-aware `NormalizeAndDefaultManifest`, strict `ValidateManifest`, and `AuditInstallability`.
  - Self-contained deterministic PNG (`192x192`, `512x512`, `maskable 512x512`) and SVG (`icon.svg`) icon generators using only Go's standard `image/png`.
- **Service Worker & Update Lifecycles (`sw_script.go`, `client_runtime.go`, `engine.go`)**:
  - Safe registration with existing Service Worker conflict detection (`sw_conflict_detected`).
  - `Cache-Control: no-cache, no-store, must-revalidate` and `Service-Worker-Allowed` headers on `sw.js`.
  - Transactional precache installation, coordinated build hash versioning, dirty-form update protection (`hasDirtyForms`), multi-tab `BroadcastChannel` coordination, reload-loop guard, and dynamic `SetKillSwitch` recovery worker mode.
- **Explicit Bounded Offline Caching (`cache_policy.go`, `sw_script.go`)**:
  - Configurable `network-only`, `cache-first`, `network-first` (with timeout), and `stale-while-revalidate` strategies.
  - Composite cache keys separating `document`, `partial` (`X-RawGo-SPA` layout/outlets/version/epoch), `asset`, and `api` representations.
  - Default `network-only` exclusions for sensitive routes and explicit `Cache-Control: no-store`/`private` enforcement.
- **Safe Offline Outbox & Synchronization (`outbox.go`, `client_runtime.go`, `sw_script.go`)**:
  - IndexedDB outbox with 8 lifecycle states (`pending`, `sending`, `confirmed`, `failed`, `expired`, `canceled`, `conflicted`, `uncertain`), allowlist enforcement, and forbidden credential field filtering.
  - Server-side `OutboxCoordinator` middleware providing `(PrincipalID, OperationID)` idempotency deduplication, payload hash verification (`422` on mismatch), `WriteConflict` (`409`), and uncertain-outcome reconciliation (`GET /_pwa/outbox/status`).
- **Standards-Based Web Push (`vapid.go`, `webpush.go`)**:
  - RFC 8292 VAPID ES256 key generation and JWT signing.
  - RFC 8291 + RFC 8188 `aes128gcm` Web Push payload encryption and decryption.
  - SSRF-hardened `PushManager` with automatic `404`/`410` expired subscription pruning.
- **Standard Library Interoperability (`engine.go`)**:
  - `http.Handler`, `Engine.Wrap(http.Handler)`, and `Engine.FS() (fs.FS, error)` validated with `testing/fstest.TestFS`.
