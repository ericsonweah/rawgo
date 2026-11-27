# `rawgo-live` Architecture, Protocol v2 Contract, State Scope & Reactive Integration

## 1. Component Lifecycle & Execution Serialization

Every stateful component instance follows a deterministic server-authoritative lifecycle:

1. **SSR Initial Mount (`Engine.Mount` / `Engine.MountHTML`)**:
   - Resolves `Principal` (`SessionID`, `UserID`, `TenantID`, `Roles`, `Meta`).
   - Instantiates the component via its registered `Factory`.
   - Calls `Mount(ctx, params)` (if implemented) -> `Render(ctx)` -> `Dehydrate(ctx)` (if implemented).
   - Components may render using either `live.RenderTemplate` (`html/template`) or `ComponentBase.RenderView(ctx, name, data)` (which delegates to `Config.ViewRenderer`—for example, `rawgo-view` Blade templates in MVC—while falling back seamlessly when `ViewRenderer` is nil).
   - Extracts exported struct state via cached per-`reflect.Type` metadata (`typeMetaCache`), seals a context-bound `SnapshotPayload` (`HMAC-SHA256` + optional `AES-256-GCM`), and optionally saves to `Config.StateStore`.
   - Emits hydratable HTML once—no duplicate initial client render occurs on page boot.
2. **Socket Attachment (`mount` / `recovery_sync`)**:
   - Browser sends `{v: 2, type: "mount", id, component, snapshot}` (or `{v: 2, type: "recovery_sync", components: [...]}`) over WebSocket (`/_live`).
   - Server validates `SessionValidator` (if configured) and `RevocationRegistry`, verifies snapshot HMAC/AEAD, TTL expiration, and `SessionID`/`UserID`/`TenantID` match, loads authoritative state from `Config.StateStore` if newer, runs `Hydrate(ctx)` (authorizing identity + target resource), subscribes authorized `RoomSubscriber.Rooms()`, and registers the `mountedInstance` on the connection.
   - If the client's snapshot is expired or missing during `recovery_sync`, the server reauthorizes the current `Principal` and mounts a fresh current snapshot (`mountFreshInSession`), emitting an authoritative `patch` + `{type: "ack", status: "recovered"}` and invoking `Hooks.OnResync`.
3. **Serialized Action Turn (`action`)**:
   - Re-verifies active session validity (`SessionValidator` + `RevocationRegistry`); if expired or revoked, sends `{v: 2, type: "error", errorCode: "session_expired"}` and closes the socket with WebSocket code `4401`.
   - Checks `IdempotencyRing` and `Config.ActionStore` (`LookupActionOutcome`) for `ActionID` within the scope `(SessionID|UserID, ComponentID)`. Duplicate retries return `{v: 2, type: "ack", actionId, status: "duplicate_ignored", revision, sequence, snapshot, html}` without re-executing the mutation.
   - Per-component `inst.mu` (`sync.Mutex`) serializes concurrent actions and background refreshes on the same component instance.
   - Checks optimistic concurrency (`env.Revision > 0 && env.Revision != inst.revision`); if divergent, invokes `ConflictResolver.ResolveConflict(ctx, clientRev, serverRev, action, params)`. When `ResolveConflict` returns `ErrRevisionConflict`, the server refreshes the component to the latest authoritative revision, increments `ConflictsTotal` and `ResyncsTotal`, and emits a resynchronizing `patch` followed by `{type: "ack", status: "error", errorCode: "revision_conflict"}`.
   - Enforces `ActionAuthorizer.AuthorizeAction(ctx, action, params)`.
   - Attaches `ActionCommitInfo` to `ctx` so durable stores (such as `DurableDocumentStore` or `mvc.MVCLiveStore`) can commit the business mutation and the `ActionOutcome` deduplication record atomically in the same transaction.
   - Invokes `$set` (`Updating` -> field coercion -> `Updated`) or the allowlisted exported Go method via cached `methodMeta`.
   - Increments `Revision`, runs `Render(ctx)` (unless `SkipRender()` was called), seals the updated snapshot, saves to `StateStore` and `ActionStore`, and emits `patch` + `ack` with monotonic `Sequence`.
4. **Cleanup (`Unmount` & `Shutdown`)**:
   - When a client disconnects or `Engine.Shutdown(ctx)` runs, the session context cancels all active `StartTask` goroutines, removes `PresenceTracker` entries (broadcasting `presence_diff`), and invokes `Unmount(ctx)` on every mounted component.

---

## 2. Protocol v2 Wire Contract, Acknowledgment Guarantees & Transport Boundaries

### Envelope Schema (`v: 2`)
All frames over WebSocket (`GET /_live`), SSE (`GET /_live/sse`), and HTTP JSON fallback (`POST /_live/action`) use `live.Envelope`:
- `v`: `2` (`ProtocolVersion`)
- `type`:
  - Client -> Server: `"mount"`, `"action"`, `"recovery_sync"`, `"join"`, `"leave"`, `"ping"`
  - Server -> Client: `"patch"`, `"ack"`, `"stream"`, `"event"`, `"presence_state"`, `"presence_diff"`, `"error"`, `"pong"`
- `id`: Stable component instance ID (`data-live-id`)
- `component`: Registered component name (`data-live-component`)
- `action`: Action method name or `"$set"` / `"$refresh"`
- `actionId`: Client-generated unique action identifier for replay-safe deduplication and retry
- `revision`: Monotonically increasing per-component state revision (`uint64`)
- `sequence`: Monotonically increasing server frame sequence (`uint64`)
- `snapshot`: Sealed (`HMAC-SHA256` + optional `AES-256-GCM`) state token
- `html`: Rendered HTML payload for `"patch"` frames
- `errors`: Field-keyed validation error map (`map[string]string`)
- `status`: `"mounted"`, `"ok"`, `"validation_failed"`, `"duplicate_ignored"`, `"recovered"`, or `"error"`
- `errorCode`: Machine-readable error code (`"validation_failed"`, `"revision_conflict"`, `"forbidden_action"`, `"forbidden_room"`, `"session_expired"`, `"invalid_snapshot"`, `"expired_snapshot"`, `"not_mounted"`, `"rate_limited"`, `"bad_request"`)
- `error`: Sanitized human-readable error message

### Ordering Scope & Acknowledgment Guarantees
- **Ordering Scope**: Strict FIFO per WebSocket connection via a dedicated per-session writer goroutine and monotonic `sequence` numbers. The browser runtime rejects out-of-order patches where `revision < currentRevision` (except authoritative `revision_conflict` resync patches).
- **What an `ack` Guarantees**:
  - `status: "ok"`: The server authorized the caller, validated inputs, executed the action, advanced `revision`, sealed the new `snapshot`, persisted state/deduplication records to configured `StateStore`/`ActionStore`, and enqueued the corresponding DOM `patch`.
  - `status: "duplicate_ignored"`: The `actionId` was already committed within the retention window (`IdempotencyWindow`, default `15m`); no duplicate side effect occurred, and the `ack` carries the authoritative `revision`, `snapshot`, and `html` so a reconnecting client converges immediately.
  - `status: "validation_failed"`: No durable mutation was committed; `errors` contains field-level validation messages and the accompanying `patch` renders accessible `aria-invalid="true"` and `aria-describedby` feedback.
  - `status: "error"` with `errorCode: "revision_conflict"`: The client's `revision` or `expected_version` was stale; the server did not overwrite the newer committed record and preceded the `ack` with an authoritative resync `patch`.

### Production Security & Transport Boundaries
- **Secure WebSocket in Production**: Setting `Config.RequireSecureWS = true` (enabled automatically when `APP_ENV=production` in MVC) rejects unencrypted `ws://` handshakes with `403 Forbidden` unless the connection is TLS (`r.TLS != nil`) or terminated by a trusted TLS proxy (`X-Forwarded-Proto: https`).
- **Unified Host & Port (`rawgo-unified`)**: In MVC and unified deployments, initial HTTP HTML/assets and the `/_live` WebSocket handshake share the exact same host and numeric TCP port via `rawgo-unified`'s non-consuming `bufio.Reader.Peek` multiplexer.
- **Disconnect & Disabled-JavaScript Behavior**:
  - Initial SSR HTML is immediately readable and useful before hydration.
  - When JavaScript is disabled, standard HTML `<form method="POST" action="/_live/action">` submissions accompanied by `Engine.FormFallbackInputs` (`_live_component`, `_live_id`, `_live_action`, `_live_snapshot`, `_csrf`) execute the exact same server component lifecycle and return full HTML (`200 OK` or `422 Unprocessable Entity` with inline `aria-invalid` feedback).
  - During a temporary WebSocket disconnect, `ClientJS` sets `data-live-disconnected="true"`, queues state-changing actions with their original `actionId` and `revision` (bounded to 32 entries), reconnects with bounded exponential backoff + jitter (`250ms`..`5s`), sends `recovery_sync`, and replays queued actions idempotently.
- **Raw TCP & UDP Boundaries (`native_transports.go`)**:
  - **Browser Path**: Strictly WebSocket-first (`/_live`), with SSE + HTTP POST fallback.
  - **Raw TCP (`Engine.ServeNativeTCP`, `Engine.HandleNativeTCPConn`, `DialNativeTCP`)**: Reserved exclusively for concrete non-browser native-client workloads (such as CLI/desktop operator terminals). Uses 4-byte unsigned big-endian length-prefixed JSON `Envelope` framing (`WriteLengthPrefixedEnvelope`, `ReadLengthPrefixedEnvelope`) bounded by `MaxFrameBytes` (`ErrNativeTCPFrameTooLarge` rejected before payload allocation) and a mandatory first-frame `{"v":2,"type":"auth","params":{"token":"..."}}` handshake verified by `NativeTCPAuthenticator` / `VerifyHMACNativeTCPToken` within `HandshakeTimeout`. Preserves 100% of Live's `SessionValidator`, `RevocationRegistry` (`RevokeSession` / `RevokeUser`), `ActionAuthorizer`, `ConflictResolver`, and atomic `ActionStore` replay-deduplication guarantees, plus real-time cross-transport broadcast convergence with browser WebSocket peers.
  - **UDP (`Engine.NewUDPTelemetryServer`, `UDPTelemetryPacket`, `SignUDPTelemetryPacket`)**: Reserved exclusively for loss-tolerant ephemeral signals (`type: "telemetry"` or `"cursor_ephemeral"`). Explicitly rejects any state-changing operations (`mount`, `action`, `recovery_sync`, `join`, `leave`) with `ErrUDPStateMutationForbidden`, enforces `MaxDatagramBytes` (default `1024`), verifies canonical `HMAC-SHA256` signatures (`ErrUDPInvalidSignature`), enforces `MaxClockSkew` + bounded nonce replay ring (`ErrUDPReplayOrSkew`), validates active sessions and tenant room isolation (`tenant:<tenantID>:...`), applies per-sender token-bucket rate limiting, and fans out verified ephemeral events (`live:ephemeral_telemetry`) only to authorized room subscribers.

---

## 3. State Scope, Lifetime, Ownership & Recovery Matrix

| State Tier | Owner | Lifetime | Storage Mechanism | Recovery & Synchronization Behavior |
| :--- | :--- | :--- | :--- | :--- |
| **1. Durable Account / Resource State** | Application Domain (`DocumentRepository` / `store.DB` / `sql.DB`) | Permanent across server restarts and fresh sign-ins | ACID transactional tables (`live_documents`, `live_action_outcomes` in `mvc.MVCLiveStore` or `DurableDocumentStore`) | Loaded on `Mount`/`Hydrate`; committed atomically with `ActionOutcome` deduplication records; broadcast to authorized room subscribers on commit. |
| **2. Derived / Read-Through Cache State** | Application / MVC Cache (`primitives/cache`) | Bounded TTL (`5m` default) or until next write | Scoped keys (`live:doc:<tenantID>:<docID>`) in `cache.Cache` | Populated on read; explicitly invalidated (`Cache.Delete`) immediately upon document commit. Cache misses or failures fall back transparently to the durable store. |
| **3. Session State** | Session Manager (`primitives/session` or `_live_sid` cookie) | Session TTL / until logout or revocation | Server-side `session.Store` + `HttpOnly` cookie | Validated on every HTTP request, WS upgrade, action, and heartbeat via `SessionValidator` + `RevocationRegistry`. Calling `RevokeSession` or `RevokeUser` immediately pushes `session_expired` and closes open sockets. |
| **4. Component Instance State** | `live.Engine` (`mountedInstance` + `StateStore`) | Page view + `SessionIdleTTL` (`30m`) across reconnects | In-memory `mountedInstance` + sealed `data-live-snapshot` (`AES-256-GCM` + `HMAC-SHA256`) + `StateStore` (`live_states`) | Restored on `recovery_sync` or `mount`; bound cryptographically to `SessionID`, `UserID`, and `TenantID`. |
| **5. Connection State** | `clientSession` (`live.Engine`) | Single WebSocket or SSE connection lifetime | Per-connection `rooms` set, `PresenceTracker` entry, and bounded `sendCh` (`SendQueueSize: 64`) | Ephemeral; cleaned up automatically on socket close (`Unmount`, `presence_diff`). Recreated on reconnect via `recovery_sync`. |
| **6. Tab-Local / Browser-Local State** | Browser DOM & Reactive Scope (`data-live-local`, focus, cursor, dirty inputs) | Single browser tab document lifetime | Client-side `localScopes` WeakMap + DOM active element / dirty-input tracker in `ClientJS` | Preserved across server DOM morphs (`morphChildren` skips overwriting focused or dirty inputs unless `data-live-force-sync` is set, and re-applies `data-live-local` bindings after every patch). Never leaks across tabs or users. |

---

## 4. Reactive Integration Inventory & Event Mapping

### Inventory of `frontend/reactive` & `frontend/live/reactive`
1. **`frontend/reactive/reactivity.js` (`reactive`, `ref`, `computed`, `effect`, `watch`, `batch`)**:
   - *Environment support*: ES2020+ browser / JSDOM (uses `Proxy`, `WeakMap`, `Set`, `queueMicrotask`).
   - *Role in Live*: Powers fine-grained browser-local state reactivity when `window.RawGoReactive` is loaded; `ClientJS` also includes a built-in lightweight `data-live-local` / `live:local-*` reactive binder so standalone `primitives/live` works with zero external JS imports while delegating to `window.RawGoReactive.reactive` when present.
2. **`frontend/reactive/store.js`, `model.js`, `controller.js`, `resources.js`, `cache.js`**:
   - *Environment support*: Browser ES modules (`fetch`, `BroadcastChannel`, `localStorage`, `sessionStorage`, `CustomEvent`).
   - *Role in Live*: Reserved for client-heavy SDSPA stores and offline resource caching. Server-authoritative Live components keep validation, permissions, and committed business state in Go rather than duplicating business models in `model.js` or `resources.js`.
3. **`frontend/reactive/directives.js` & `lifecycle.js`**:
   - *Environment support*: Browser DOM (`MutationObserver`, `document`, `window`).
   - *Role in Live*: `ClientJS` natively implements `data-live-local` (`live:local-toggle`, `live:local-set`, `live:local-show`, `live:local-text`, `live:local-model`) and `RawGoLive.registerHook(name, {mounted, updated, destroyed, reconnected})` (`live:hook` / `data-live-hook`).
4. **`frontend/live/reactive/LiveReactiveAdapter.js` & `frontend/mvc/index.js`**:
   - *Role in Live*: Bridges `raw:live` / `data-live-component` containers with `rawgo-reactive` inside MVC applications through public APIs.

### Mapping Events to the Component Lifecycle
- **Local Browser Events (`live:local-*`)**: Mutate tab-local state (`data-live-local`) synchronously in the browser without a network round-trip; preserved across subsequent server DOM patches.
- **Component User Events (`live:click`, `live:submit`, `live:model`, `live:keydown`)**: Dispatched over WebSocket as `{v: 2, type: "action", id, action, actionId, revision, params}` -> serialized on the server component -> returns `patch` + `ack`.
- **Server Application Events (`primitives/event` / `app.Events`)**: Published on durable commit (e.g., `"live.document.committed"` in `tx.AfterCommit`) so background workers, audit logs, and analytics subscribers react asynchronously after the transaction commits.
- **Authorized Real-Time Broadcasts (`Engine.BroadcastRoomRefresh` / `BroadcastRoomEvent`)**: Re-renders each authorized subscriber's mounted component under its own `Principal` (preserving per-user/per-tab view state while updating shared resource state) and pushes a `patch` frame over WebSocket.

---

## 5. Skyline v0.3 & Zenith v0.4 Frontiers (`skyline_v3.go` & `zenith_v4.go`)

1. **Memory-Bounded `LiveStream[T]` (`NewLiveStream`, `Insert`, `InsertBatch`, `Delete`, `Reset`)**:
   - Streams keyed items into DOM containers (`append`, `prepend`, `delete`, `reset`) with client-side DOM `limit` pruning and keyed in-place morphing while keeping server component state and `data-live-snapshot` **O(1)**.
2. **Chunked & Resumable Live Uploads (`ChunkedUploadRegistry`, `POST <endpoint>/upload/chunk`)**:
   - Supports `init`, `chunk` (per-chunk SHA-256 verification + resumable offset tracking), `status`, and `complete` (final whole-file SHA-256 verification and automatic promotion into `Engine.Uploads()` so `ComponentBase.ConsumeUpload(ref)` works identically).
3. **Multi-Node Active-Active Live Cluster & Failover Mesh (`ClusterMesh` & `ClusterNodeAdapter`)**:
   - Implements `PubSubAdapter`, `StateStore`, and `ActionRecordStore` with HMAC-SHA256 inter-node packet authentication, cross-node broadcast fan-out, seamless client failover across nodes (`Engine.BindClusterNode`, `mvc.App.BindLiveClusterMesh`), and cross-node replay-safe deduplication (`duplicate_ignored`).
4. **Live Time-Travel DevTools & Flight Recorder (`FlightRecorder`, `Engine.TimeTravel`, `GET/POST <endpoint>/devtools`)**:
   - Captures a bounded ring buffer (`DefaultFlightRecorderCapacity = 256`) of `mount`, `action`, and `time_travel` transitions with SHA-256 state digests and automatic secret redaction (`[REDACTED]`), allowing one-call time-travel restoration across active WebSocket sessions.
5. **60fps Token-by-Token Streaming AI & RAG Deltas (`ComponentBase.PushTokenDelta`, `Engine.BroadcastTokenDelta`)**:
   - Streams lightweight `type="stream", mode="delta"` frames directly into `[data-live-stream-id="<streamId>"]` in O(1) without full-component re-rendering.
6. **Collaborative Cursor & Selection Synchronization (`CursorTracker`, `CollaboratorCursor`, `cursor_move` / `cursor_diff`)**:
   - Tracks real-time per-room collaborator field focus, caret/selection offsets (`selectionStart`/`selectionEnd`), typing indicators, and deterministic accessible color badges (`window.RawGoLive.cursors`), with automatic cleanup on disconnect.
7. **Declarative Optimistic UI & Automatic Rollback (`OptimisticSpec`, `OptimisticAttrs`)**:
   - Applies immediate client-side optimistic text, class, and attribute mutations on action dispatch and automatically rolls back to the exact pre-action DOM state if the server returns `validation_failed` or `error`.
8. **Server-Driven Live Navigation (`live:navigate`, `ComponentBase.PatchURL`, `IsLiveNavigateRequest`)**:
   - Morphs page `<main>` / `[data-live-main]` containers over `X-RawGo-Live-Navigate: 1`, updates `history.pushState`/`replaceState`, and mounts newly discovered components on the existing WebSocket without dropping the connection.
9. **Automated WCAG 2.2 AA Accessibility Inspector (`AuditComponentHTML`, `Engine.AuditComponent`, `GET <endpoint>/a11y`)**:
   - Audits rendered component HTML for unlabeled form controls, missing `aria-describedby` on `aria-invalid="true"` inputs, missing `<img alt>`, and unlabeled `<dialog>` elements.
