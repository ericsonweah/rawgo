# `rawgo-pwa` Architecture

## 1. Go Server and Browser Runtime Boundary

`rawgo-pwa` enforces a strict architectural separation between server-side Go coordination and browser-side execution:
- **Installing a PWA does not execute Go server logic offline.** The Go package validates configuration, generates deterministic browser assets (`manifest.webmanifest`, `sw.js`, `recovery-sw.js`, `client.js`, `client.css`, `offline.html`, `icons/*`), enforces server-side outbox idempotency/reconciliation, and encrypts/delivers outbound RFC 8291 Web Push messages.
- **No hidden startup side effects**: Importing `github.com/ericsonweah/rawgo/primitives/pwa` or calling `NewEngine` starts zero background goroutines and opens zero network sockets.

```mermaid
flowchart LR
  subgraph Browser["Vanilla Browser Runtime (ES2022 + Native Web APIs)"]
    UI["HTML Views + Forms + Status Widget"]
    CR["window.rawgoPWA (client.js)"]
    IDB[("IndexedDB Outbox & Meta")]
    SW["Service Worker (sw.js)"]
    CS[("Cache Storage (Versioned & Scoped)")]
  end

  subgraph Server["Go Application / rawgo-pwa Engine"]
    MW["Engine.Wrap + OutboxCoordinator.Middleware"]
    EP["/_pwa/* Endpoints (Manifest, SW, Session, Status, Push)"]
    PM["PushManager (VAPID ES256 + RFC 8291 aes128gcm)"]
  end

  UI --> CR
  CR <--> IDB
  CR <--> SW
  SW <--> CS
  CR -->|"X-RawGo-Outbox-ID + CSRF"| MW
  CR -->|"/session-context & /outbox/status"| EP
  PM -->|"RFC 8030 HTTPS Push"| SW
```

## 2. Service Worker Lifecycle & Coordinated Versioning

1. **Coordinated Build Hash**: `NewEngine` computes a deterministic 12-character SHA-256 build hash across `(Namespace, AppVersion, ManifestBytes, NormalizedCacheRules, PrecacheAllowlist)`.
2. **Conflict Detection**: Before registering `sw.js`, `client.js` calls `navigator.serviceWorker.getRegistration(scope)`. If an active worker with a different script path exists and `AllowReplaceUnrelatedWorker` is `false` (default), registration halts with `swStatus = "conflict"` and emits a `sw_conflict_detected` diagnostic event.
3. **Transactional Precache**: During `install`, `sw.js` fetches allowlisted precache URLs with `cache: 'reload'`, rejecting redirects (`resp.redirected`), non-200 statuses, `Cache-Control: no-store`/`private`, and MIME mismatches. If any required entry fails, the staging cache is deleted and installation aborts so the previous worker remains active.
4. **Update Protection**: New workers default to `ActivationPrompt` (holding in `waiting`). When `controllerchange` fires, `client.js` checks `hasDirtyForms()` before reloading and guards against reload loops via `sessionStorage`.
5. **Kill-Switch Recovery**: Calling `eng.SetKillSwitch(true)` switches `GET /_pwa/sw.js` to `RenderRecoveryWorkerJS`, which immediately calls `skipWaiting()`, deletes all caches prefixed with `<namespace>-`, notifies open clients, and calls `self.registration.unregister()`.

## 3. Representation-Separated Offline Caching

Cache keys are constructed with explicit representation metadata so partial responses never pollute full HTML documents:
- `document`: `doc|v=<buildHash>|u=<normalizedURL>`
- `partial` (`X-RawGo-SPA: 1`): `partial|v=<buildHash>|layout=<layout>|outlets=<outlets>|epoch=<epoch>|u=<normalizedURL>`
- `asset`: `asset|v=<buildHash>|u=<normalizedURL>`
- `api`: `api|v=<buildHash>|epoch=<epoch>|u=<normalizedURL>`

## 4. Safe Offline Outbox State Machine

```mermaid
stateDiagram-v2
  [*] --> pending: enqueueOperation (Allowlist + Credential Filter)
  pending --> expired: TTL Exceeded
  pending --> canceled: User Cancel / Account Switch
  pending --> sending: Acquire Fenced Lease + Fresh Session/CSRF
  sending --> confirmed: HTTP 2xx (Server Receipt Recorded)
  sending --> conflicted: HTTP 409 / 412 (ConflictDetail Preserved)
  sending --> pending: HTTP 429 / 5xx (Bounded Exponential Backoff)
  sending --> failed: HTTP 4xx Permanent Rejection / Max Attempts
  sending --> uncertain: Network Drop / Timeout / Worker Termination
  uncertain --> confirmed: GET /_pwa/outbox/status -> known & confirmed
  uncertain --> pending: GET /_pwa/outbox/status -> not_found
  conflicted --> pending: resolveConflict('client-wins')
  conflicted --> canceled: resolveConflict('server-wins')
```
