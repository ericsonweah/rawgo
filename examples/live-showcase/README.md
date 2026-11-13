# RawGo Live — Standalone Interactive Showcase (`examples/live-showcase`)

Demonstrates **`github.com/ericsonweah/rawgo/primitives/live`** used directly inside an ordinary Go `net/http` application—with **zero** MVC, router, view, or third-party dependencies (`go.mod` requires only `github.com/ericsonweah/rawgo/primitives/live`).

## Demonstrations Included

1. **Live Counter + Nested Child Badge (`CounterComponent` + `StatBadgeComponent`)**: Stateful actions (`Increment`, `Decrement`, `Add(5)`, `Reset`), custom browser events, ARIA announcements, and nested child composition (`RenderChild`) with independent child actions (`TogglePin`).
2. **Live Support Form (`SupportTicketForm`)**: Reactive field bindings, fluent server validation (`ErrorBag` with `aria-invalid` and inline `.live-field-error`), bounded live file upload (`live:upload`), native `<dialog closedby="any">` preview modal, `popover="manual"` toast notifications, and multi-turn **non-JavaScript HTML `<form>` fallback**.
3. **Live Instant Search (`SearchComponent`)**: Debounced query input (`live:model.debounce.150ms`), keyboard escape shortcut, and accessible `listbox` selection.
4. **Live Data Table (`DataTableComponent`)**: Sorting with `aria-sort="ascending"|"descending"|"none"`, status filtering, search, pagination, sticky headers, `@container (width < 600px)` responsive stacked cards, and keyed row morphing (`data-live-key`).
5. **Real-Time Fleet Dashboard (`DashboardComponent`)**: Server-pushed telemetry (`BroadcastComponentRefresh`) to multiple simultaneous clients while preserving per-client state (`PinnedMetric`).
6. **Multi-User Collaboration Board (`CollaborationBoardComponent` at `/collab`)**: Tenant-isolated `RoomAuthorizer` (`team:alpha` vs `team:beta`), real-time `PresenceTracker`, role-gated `ClearBoard` (`ActionAuthorizer`), and strict per-user private scratchpad isolation (`DraftNote`).
7. **Disconnect / Reconnect Recovery (`ReconnectProbeComponent` at `/probe`)**: Server `Unmount` cleanup on socket drop and seamless state restoration via `recovery_sync`.
8. **MVC Integration**: Verified alongside standalone usage in `../../mvc/mvc_test.go` (`TestMVCLiveEngineIntegration`), composing the exact same `github.com/ericsonweah/rawgo/primitives/live` engine inside `mvc.App`.

## Run & Test

```sh
# Run end-to-end race tests + Headless Chrome hydration check
cd examples/live-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...

# Run standalone interactive server on http://127.0.0.1:8090
GOWORK=off go run ./cmd/live-showcase
```
