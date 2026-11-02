# `rawgo-live` (`rawgo.local/primitives/live`)

**Production-grade, zero-third-party-dependency, server-driven interactive Live Components and real-time UI engine for Go.**

`rawgo-live` extends Go's native `net/http`, `html/template`, `context`, and `crypto/*` packages into a complete server-driven reactive UI primitive. It ships its own embedded vanilla JavaScript and CSS morphing runtime (`/_live/client.js`, `/_live/client.css`) and runs standalone in any ordinary Go `net/http` application—with **zero** third-party dependencies, **zero** sibling RawGo module imports, and **zero** npm/bundler tooling—while composing seamlessly into `rawgo.local/mvc` via its public API.

---

## Core Capabilities

- **Server-Driven Stateful & Stateless Components**: Implement `Component` (`Name`, `Render`) plus optional lifecycle hooks (`Mounter`, `Hydrater`, `Dehydrater`, `Updater`, `Unmounter`, `ActionAuthorizer`, `ConflictResolver`, `RoomSubscriber`).
- **Nested Component Composition**: Compose independent child Live components inside parents via `ComponentBase.RenderChild(ctx, slotKey, childName, props)` with isolated child snapshots (`<parentID>:<slotKey>`).
- **Zero-Duplicate-Render SSR & Progressive Enhancement**: `Engine.Mount` renders HTML once on initial page load with a sealed snapshot and `FallbackInputs` so `<form>` workflows remain functional even when JavaScript is disabled.
- **Self-Contained Keyed DOM Morphing**: Preserves active input focus, cursor selection range, IME composition state, scroll offsets, `[data-live-ignore]` subtrees, native `<dialog>` top-layer state, and `popover="manual"` toasts. Supports targeted subtree morphing (`TargetSubtrees`).
- **Multi-Transport Real-Time Communication**:
  1. **RFC 6455 WebSocket** (`GET /_live` upgrade): Low-latency bidirectional actions, acks, patches, streams, presence, and heartbeats.
  2. **Server-Sent Events (`SSE`)** (`GET /_live/sse`): Automatic server-push fallback with `Last-Event-ID` bounded ring replay.
  3. **HTTP JSON Action Fallback** (`POST /_live/action`): Stateless/recoverable JSON action dispatch when WebSockets are blocked.
  4. **HTML `<form>` Fallback** (`POST /_live/action`): Full progressive enhancement without JavaScript (`200 OK` / `422 Unprocessable Entity`).
- **Security by Design**: Context-bound `HMAC-SHA256` + optional `AES-256-GCM` snapshot sealing (binding `SessionID`, `UserID`, `TenantID`, `Revision`, and `ExpiresAt`), secret key rotation (`PreviousSecrets`), CSRF protection, `Origin` / `Sec-Fetch-Site` validation, per-action & per-room authorization, token-bucket rate limiting, `ActionID` deduplication, and internal error redaction.
- **Interactive Workflows Built In**: Fluent `Validator` & `ErrorBag` (`aria-invalid` + `:user-invalid` sync), generic `QueryTable[T]` (`DataTableState` with `aria-sort`), bounded `UploadRegistry` (`live:upload`), `PresenceTracker`, and race-free async `StartTask` + `Mutate`.

---

## Standalone Quickstart (`net/http`, Zero Other Packages)

```go
package main

import (
	"context"
	"net/http"

	"rawgo.local/primitives/live"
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
