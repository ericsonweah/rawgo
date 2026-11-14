# `rawgo-live` (`github.com/ericsonweah/rawgo/primitives/live`)

**Production-grade, zero-third-party-dependency, server-driven interactive Live Components and real-time UI engine for Go.**

`rawgo-live` extends Go's native `net/http`, `html/template`, `context`, and `crypto/*` packages into a complete server-driven reactive UI primitive. It ships its own embedded vanilla JavaScript and CSS morphing runtime (`/_live/client.js`, `/_live/client.css`) and runs standalone in any ordinary Go `net/http` application—with **zero** third-party dependencies, **zero** sibling RawGo module imports, and **zero** npm/bundler tooling—while composing seamlessly into `github.com/ericsonweah/rawgo/mvc` via its public API.

---

## Core Capabilities

- **Server-Driven Stateful & Stateless Components**: Implement `Component` (`Name`, `Render`) plus optional lifecycle hooks (`Mounter`, `Hydrater`, `Dehydrater`, `Updater`, `Unmounter`, `ActionAuthorizer`, `ConflictResolver`, `RoomSubscriber`).
- **Nested Component Composition**: Compose independent child Live components inside parents via `ComponentBase.RenderChild(ctx, slotKey, childName, props)` with isolated child snapshots (`<parentID>:<slotKey>`).
- **Zero-Duplicate-Render SSR & Progressive Enhancement**: `Engine.Mount` renders HTML once on initial page load with a sealed snapshot and `FallbackInputs` so `<form>` workflows remain functional even when JavaScript is disabled.
- **Self-Contained Keyed DOM Morphing**: Preserves active input focus, cursor selection range, IME composition state, scroll offsets, `[data-live-ignore]` subtrees, native `<dialog>` top-layer state, and `popover="manual"` toasts. Supports targeted subtree morphing (`TargetSubtrees`).
- **Multi-Transport Real-Time Communication**:
  1. **RFC 6455 WebSocket** (`GET /_live` upgrade): Low-latency bidirectional actions, acks, patches, streams, presence, component `"unmount"`, and heartbeats.
  2. **Server-Sent Events (`SSE`)** (`GET /_live/sse`): Automatic server-push fallback with `Origin` / `Sec-Fetch-Site` enforcement, `Last-Event-ID` bounded ring replay, and continuous open-stream `SessionValidator` / `RevokeSession` rechecks (`event: session_expired` + clean close).
  3. **HTTP JSON Action & Outbox Replay Fallbacks** (`POST /_live/action`, `POST /_live/outbox`): Stateless/recoverable JSON action dispatch and queued offline outbox batch replay with full WebSocket parity—including `ConflictResolver` / `ErrRevisionConflict` authoritative resync, `ActionID` replay deduplication across disconnect-after-commit-before-ACK (`ActionRecordStore` + bounded `httpDedup` LRU/expiry eviction), and per-action authorization.
  4. **HTML `<form>` Fallback** (`POST /_live/action`): Full progressive enhancement without JavaScript (`200 OK` / `422 Unprocessable Entity`).
- **Clean Component Unmount Lifecycle**: Supports `{v: 2, type: "unmount", id}` over WebSockets (cleaning up the target component instance, running `Unmounter.Unmount`, and detaching orphaned room/presence/cursor subscriptions without disturbing sibling components on the same socket) and `window.RawGoLive.unmountSubtree(containerEl)` + automatic detached-node cleanup during `scan()` in `ClientJS` (skipping `[data-sdspa-permanent]` / `[data-rn-permanent]` subtrees).
- **Security by Design**: Context-bound `HMAC-SHA256` + optional `AES-256-GCM` snapshot sealing (binding `SessionID`, `UserID`, `TenantID`, `Revision`, and `ExpiresAt`), secret key rotation (`PreviousSecrets`), CSRF protection, `Origin` / `Sec-Fetch-Site` validation, per-action & per-room authorization, token-bucket rate limiting, `ActionID` deduplication, and internal error redaction.
- **Interactive Workflows Built In**: Fluent `Validator` & `ErrorBag` (`aria-invalid` + `:user-invalid` sync), generic `QueryTable[T]` (`DataTableState` with `aria-sort`), bounded `UploadRegistry` (`live:upload`), `PresenceTracker`, and race-free async `StartTask` + `Mutate`.

---

## Standalone Quickstart (`net/http`, Zero Other Packages)

```go
package main

import (
	"context"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/live"
)

type Counter struct {
	live.ComponentBase `live:"-"`
	Count              int `live:"count"`
}

func (c *Counter) Name() string { return "counter" }
func (c *Counter) Increment()   { c.Count++ }

func (c *Counter) Render(_ context.Context) (live.HTML, error) {
	return live.RenderTemplate("counter", `
		<section>
			<p>Count: <strong>{{.Count}}</strong></p>
			<button type="button" live:click="Increment">+1</button>
		</section>`, c)
}

func main() {
	eng := live.MustNewEngine(live.Config{
		Secret:           []byte("replace-with-32-byte-app-secret!"),
		EncryptSnapshots: true,
	})
	eng.Register("counter", func() live.Component { return &Counter{} })

	mux := http.NewServeMux()
	mux.Handle("/_live", eng.Handler())
	mux.Handle("/_live/", eng.Handler())
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := eng.MountHTML(r.Context(), w, r, "counter", "main-counter", nil)
		live.WriteStandalonePage(w, r, eng, "Counter", body, http.StatusOK)
	})

	_ = http.ListenAndServe("127.0.0.1:8080", mux)
}
```

---

## Declarative Browser Directives

`ClientJS` supports `live:*` (canonical) as well as `raw:*` and `wire:*` attribute aliases:

| Directive | Purpose | Modifiers |
| :--- | :--- | :--- |
| `live:click="Action"` | Invokes exported Go method on click | `.prevent` |
| `live:submit="Save"` | Serializes `<form>` fields into action params | Focuses first invalid field on error |
| `live:model="field"` | Two-way reactive binding via `$set` | `.debounce.200ms`, `.throttle.200ms`, `.blur` / `.lazy` |
| `live:keydown.escape="Clear"` | Invokes action on matching key | Key names (`.enter`, `.escape`, etc.) |
| `live:upload="fileRef"` | Uploads bounded multipart file(s) to `/_live/upload` | Binds returned `UploadedFile.Ref` |
| `live:poll.3s="$refresh"` | Polls component while tab is visible | `.500ms`, `.5s` |
| `data-live-key="..."` | Stable element identity for keyed DOM morphing | Also honors `raw:key` and `id` |
| `data-live-ignore` | Excludes subtree from server DOM morphing | Also honors `raw:ignore` |
| `data-live-loading` | Shown automatically while `[aria-busy="true"]` | Uses `<progress>` without noisy SR spam |
| `data-live-local='{"open":false}'` | Declares tab-local reactive state preserved across server morphs | Paired with `live:local-toggle`, `live:local-show`, `live:local-model`, `live:local-text` |
| `data-live-hook=" HookName "` | Attaches client lifecycle callbacks (`mounted`, `updated`, `reconnected`, `destroyed`) | Registered via `window.RawGoLive.registerHook(name, spec)` |

---

## Authenticated Editing Workflow (`WorkspaceEditorComponent`: Standalone & MVC Parity)

`primitives/live` includes `WorkspaceEditorComponent` (`NewWorkspaceEditorFactory(repo, eng)`), a production reference component demonstrating:
- Server-rendered initial HTML + WebSocket hydration (`/_live`).
- Shared template grammar (`ComponentBase.RenderView` rendering `rawgo-view` Blade templates in MVC and `html/template` in standalone apps).
- Accessible server-side validation (`aria-invalid="true"`, `aria-describedby`, `role="alert"`).
- Optimistic concurrency conflict detection (`ResolveConflict`, `ErrRevisionConflict`, and automatic resync patch).
- Replay-safe idempotent action deduplication (`ActionID` + atomic `ActionRecordStore` persistence across server restarts).
- Permission-scoped cross-tab and cross-user room broadcasts (`tenant:<tenantID>:doc:<docID>` and `tenant:<tenantID>:user:<ownerID>:doc:<docID>`).

### Standalone Usage
```go
store, _ := live.NewDurableDocumentStore("/path/to/workspace-store.json")
eng, _ := live.NewEngine(live.Config{
	Secret:           []byte("0123456789abcdef0123456789abcdef"),
	EncryptSnapshots: true,
	StateStore:       store,
	ActionStore:      store,
	RoomAuthorizer: func(_ context.Context, p live.Principal, room string) error {
		return live.AuthorizeWorkspaceRoom(p, room)
	},
})
eng.Register("workspace-editor", live.NewWorkspaceEditorFactory(store, eng))
```

### MVC Usage (`github.com/ericsonweah/rawgo/mvc`)
In `mvc.App`, `app.LiveStore` (`*mvc.MVCLiveStore`) composes `app.DB` (`store.DB` ACID transactions), `app.Cache` (`cache.Cache` read-through with scoped invalidation), `app.Events` (`event.Bus` post-commit `"live.document.committed"` events), `app.Views` (`view.Engine` Blade `@live('workspace-editor', ...)` directive), `app.Sessions` (immediate socket termination on `RevokeSession` / `RevokeUser`), and `app.UnifiedServer` (serving HTTP + WebSocket on the same host and numeric TCP port):
```go
app.MountLiveWorkspaceRoutes("/workspace")

// Optional: bind multiple MVC App nodes into an active-active HMAC-authenticated Live ClusterMesh
mesh := live.NewClusterMesh([]byte("32-byte-cluster-shared-secret!!!"))
_, _ = app.BindLiveClusterMesh(mesh, "node-a")
```

### Skyline v0.3 & Zenith v0.4 Capabilities
- **Memory-Bounded `LiveStream[T]`**: `live.NewLiveStream[T](selector, idFn, renderFn, limit)` + `stream.Insert(&c.ComponentBase, item, opts)` for infinite feeds, logs, and tables with O(1) server snapshot retention.
- **Chunked & Resumable Live Uploads**: `POST /_live/upload/chunk` (`init` / `chunk` / `status` / `complete`) with per-chunk and whole-file SHA-256 verification and automatic promotion into `c.ConsumeUpload(ref)`.
- **Multi-Node Active-Active Cluster & Failover Mesh**: `live.NewClusterMesh(secret)` + `eng.BindClusterNode(adapter)` / `app.BindLiveClusterMesh(mesh, nodeID)` for cross-node pub/sub fan-out, state failover, and replay-safe action deduplication across nodes.
- **Time-Travel DevTools & Flight Recorder**: `eng.FlightRecorder()`, `eng.TimeTravel(ctx, compID, targetRev)`, and `GET/POST /_live/devtools` (`window.RawGoLive.devtools`).
- **60fps Token-by-Token AI & RAG Delta Streaming**: `c.PushTokenDelta(selector, streamID, token, done, meta)` and `eng.BroadcastTokenDelta(...)` for O(1) token appending without full-component re-renders.
- **Collaborative Cursors & Selection Sync**: `eng.Cursors()`, `cursor_move` / `cursor_diff` WebSocket envelopes, and `window.RawGoLive.cursors`.
- **Declarative Optimistic UI & Automatic Rollback**: `live.OptimisticAttrs(live.OptimisticSpec{...})` with automatic rollback on `validation_failed` or `error`.
- **Server-Driven Live Navigation**: `<a live:navigate href="...">`, `c.PatchURL(path, replace)`, and `window.RawGoLive.navigate(url, opts)` over persistent WebSockets.
- **Automated WCAG 2.2 AA Accessibility Inspector**: `live.AuditComponentHTML(...)`, `eng.AuditComponent(compID)`, and `GET /_live/a11y?componentId=<id>` (`window.RawGoLive.devtools.auditA11y`).

---

## Semantic Versioning & Compatibility Policy

- **Current Version**: `v0.1.0` (Wire Protocol `v2`).
- **Pre-`v1.0.0` Policy**: Minor releases (`v0.x.0`) preserve `Component`, `Engine`, `Config`, and Protocol `v2` envelope fields (`v`, `type`, `id`, `action`, `snapshot`, `html`, `errors`, `effects`). Any breaking change before `v1.0.0` will be documented in [CHANGELOG.md](CHANGELOG.md) with explicit migration guidance.
- **Supported Go Toolchain**: Go `1.27+` (`CGO_ENABLED=0` compatible across `darwin`, `linux`, and `windows`).

---

## Companion Documentation

- [ARCHITECTURE.md](ARCHITECTURE.md) — Lifecycle, DOM morphing, transport guarantees, and sibling module boundaries.
- [SECURITY.md](SECURITY.md) — Threat model, AEAD/HMAC snapshot binding, CSRF, Origin, rate limiting, and authorization.
- [PERFORMANCE.md](PERFORMANCE.md) — Reproducible benchmarks, p50/p95/p99 latency measurements, and scalability notes.
- [CHANGELOG.md](CHANGELOG.md) — Release notes and `realtime.LiveHub` compatibility guidance.
- [PUBLICATION_CHECKLIST.md](PUBLICATION_CHECKLIST.md) — Standalone verification and release readiness checklist.
