# `rawgo-live` Architecture, Transport Guarantees & Boundaries

## 1. Component Lifecycle & Execution Serialization

Every stateful component instance follows a deterministic server-side lifecycle:

1. **SSR Initial Mount (`Engine.Mount` / `Engine.MountHTML`)**:
   - Resolves `Principal` (`SessionID`, `UserID`, `TenantID`, `Roles`).
   - Instantiates component via registered `Factory`.
   - Calls `Mount(ctx, params)` (if implemented) -> `Render(ctx)` -> `Dehydrate(ctx)` (if implemented).
   - Extracts exported struct state via cached per-`reflect.Type` metadata (`typeMetaCache`) and seals a context-bound `SnapshotPayload` (`HMAC-SHA256` + optional `AES-256-GCM`).
   - Emits hydratable HTML once—no duplicate initial client render occurs on page boot.
2. **Socket Attachment (`mount` / `recovery_sync`)**:
   - Browser sends `{v: 2, type: "mount", id, component, snapshot}` over WebSocket.
   - Server verifies HMAC/AEAD, TTL expiration, and `SessionID`/`UserID`/`TenantID` match, restores fields, runs `Hydrate(ctx)`, and registers the `mountedInstance` on the connection.
3. **Serialized Action Turn (`action`)**:
   - Per-component `inst.mu` (`sync.Mutex`) serializes concurrent actions and background refreshes on the same component instance.
   - Checks `IdempotencyRing` (`ActionID`), `ConflictResolver` (when `Revision` diverges), and `ActionAuthorizer.AuthorizeAction`.
   - Invokes `$set` (`Updating` -> field coercion -> `Updated`) or exported Go method via cached `methodMeta`.
   - Increments `Revision`, runs `Render(ctx)` (unless `SkipRender()` was called), seals updated snapshot, and emits `patch` + `ack` with monotonic `Sequence`.
   - Launches queued `StartTask` goroutines *strictly after* releasing `inst.mu` (tasks use `Mutate(fn)` to re-acquire `inst.mu` race-freely) and processes `EmitTo` sibling relays.
4. **Cleanup (`Unmount` & `Shutdown`)**:
   - When a client disconnects or `Engine.Shutdown(ctx)` runs, the session context cancels all active `StartTask` goroutines, removes `PresenceTracker` entries (broadcasting `presence_diff`), and invokes `Unmount(ctx)` on every mounted component.

---

## 2. Fine-Grained DOM Morphing Strategy

Rather than shipping a heavyweight Virtual DOM or complex opcode DSL, `ClientJS` uses a compact (~450-line) **keyed DOM tree morpher**:

- **Keyed Reconciliation**: Elements carrying `data-live-key`, `raw:key`, `wire:key`, or `id` are indexed and moved in place across list sorts, filters, and paginations.
- **Input, Cursor & IME Preservation**: When `document.activeElement` is a text control (or mid-IME `compositionstart`..`compositionend`), its live `.value`, `selectionStart`, and `selectionEnd` are preserved across concurrent server patches.
- **Scroll & Escape Hatches**: `scrollTop`/`scrollLeft` are preserved on scrollable regions, and `[data-live-ignore]` / `[raw:ignore]` subtrees are skipped completely.
- **Targeted Subtree Patching**: Calling `ComponentBase.TargetSubtrees("#counter-value")` morphs only matching CSS selectors instead of walking the full component subtree.

---

## 3. Transport Semantics & Explicit Guarantees

| Property | WebSocket (`/_live`) | SSE + HTTP POST (`/_live/sse` + `/_live/action`) | Non-JS HTML Form (`POST /_live/action`) |
| :--- | :--- | :--- | :--- |
| **Delivery** | At-most-once on live socket; state recovered via sealed snapshot on reconnect (`recovery_sync`). | Server push replayed from bounded 256-event ring via `Last-Event-ID`; HTTP actions are request/response. | Synchronous HTTP response (`200 OK`, `422`, or `303`). |
| **Ordering** | Strictly ordered per connection via single writer goroutine + monotonic `Sequence`; client drops stale `sequence < lastSequence`. | SSE events ordered by monotonic `id`; HTTP JSON patches guarded by `sequence`. | Sequential browser navigation. |
| **Deduplication** | Per-session 128-entry `IdempotencyRing` deduplicates retried `ActionID`s, returning `"duplicate_ignored"`. | Per-session `httpDedup` ring deduplicates retried `ActionID`s. | Standard form POST semantics. |
| **Backpressure** | Bounded `SendQueueSize` (default `64`) + per-frame `WriteTimeout` (`10s`). Broadcasters **never block**: `BackpressureDropNewest` drops excess frames and increments `DroppedFrames`; `BackpressureDisconnect` closes stalled peers. | Same bounded `sendCh` per SSE client; slow SSE peers never block room broadcasters. | Bounded by `http.MaxBytesReader` + token-bucket `RateLimiter`. |
| **Reconnection** | Exponential backoff (`250ms`..`5s` + jitter); after repeated WS failure, falls back automatically to SSE + HTTP POST. | Browser `EventSource` reconnects natively with `Last-Event-ID`. | N/A (stateless snapshot per form). |

---

## 4. Architectural Boundaries with Other RawGo Capabilities

`rawgo.local/primitives/live` imports **zero** sibling RawGo modules:

- **`primitives/realtime`**: Owns general-purpose pub/sub SSE topics and raw WebSocket messaging; also retains legacy `realtime.LiveHub` for backward compatibility with earlier `opsboard` code. `primitives/live` owns the standalone, full-featured Live Component model, embedded client runtime, multi-transport fallbacks, presence, uploads, and AEAD snapshots.
- **`primitives/view` & `frontend/reactive` (SDSPA)**: **Live Components and SDSPA navigation are orthogonal capabilities.** `primitives/live` works on standard multi-page server-rendered HTML with zero SDSPA dependency, while emitting `raw:live` / `raw:snapshot` compatibility attributes so MVC apps using `@rawgo/reactive` SDSPA can compose both seamlessly.
- **`primitives/security` & `primitives/session`**: Standalone `live.Engine` issues its own signed `_live_sid` cookie and HMAC CSRF tokens when used alone; in `mvc.App`, `PrincipalExtractor`, `CSRFTokenProvider`, and `CSRFVerifier` bridge directly to `session.FromContext` and `security.CSRFProtector` via public APIs.
- **`primitives/event` & `primitives/cache` / `store`**: Single-node deployments use in-memory state + sealed snapshots; multi-node deployments can plug any external broker or store into `live.PubSubAdapter` and `live.StateStore` without adding package dependencies to `primitives/live`.
