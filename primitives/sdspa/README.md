# `rawgo-sdspa` — Server-Driven Single Page Application Primitive

`rawgo-sdspa` (`github.com/ericsonweah/rawgo/primitives/sdspa`) is RawGo's standalone, 100% zero-third-party-dependency Server-Driven Single Page Application (SDSPA) primitive for Go. It extends Go's `net/http`, `html/template`, and native browser APIs so server-rendered HTML applications deliver fluid SPA navigation, multi-outlet DOM morphing, accessible progressive form enhancement, asset lifecycle management, intent/viewport prefetching, and optional Server-Sent Events (SSE) push updates—without client-side JavaScript frameworks, virtual DOM duplication, npm packages, bundlers, or mandatory WebSockets.

---

## 1. Purpose & Architectural Positioning

Modern server-rendered Go web applications excel at reliability, SEO, fast first-contentful paint, and single-source-of-truth business logic, while traditional SPAs excel at persistent shell continuity, instant transitions, and preserved scroll/form/media state. `rawgo-sdspa` bridges both without taking anything away from ordinary Go HTTP development:

- **100% Zero Third-Party Dependencies**: Built exclusively on the Go standard library (`net/http`, `html/template`, `context`, `crypto/sha256`, `encoding/json`) and embedded vanilla ES2022 JavaScript + CSS. Zero `golang.org/x/...`, zero CGo, zero npm packages, zero external bundlers.
- **Completely Standalone Primitive**: `primitives/sdspa/go.mod` contains zero `require` or `replace` directives. It imports no sibling RawGo primitives, no shared runtime, and no MVC types.
- **Identical Semantics Everywhere**: Works directly with `http.ServeMux` or any `http.Handler` in ordinary Go applications (`examples/sdspa-showcase`) and composes into RawGo MVC (`mvc.App.SDSPA`) through the exact same public API.
- **Progressive Enhancement First**: Full semantic HTML5 is the baseline. Every route, link, and form works when JavaScript is disabled, blocked, or fails to load.
- **HTTP-First, No Mandatory Persistent Sockets**: Ordinary navigation, form submissions, redirects, and partial updates run over standard HTTP/1.1 or HTTP/2 `fetch`. Optional SSE (`/_sdspa/events`) is opt-in (`Config.EnableSSE = true`) for server-pushed out-of-band swaps and cache invalidation.

### Relationship to Adjacent RawGo Primitives

| Primitive | Primary Responsibility | Boundary with `rawgo-sdspa` |
| :--- | :--- | :--- |
| `primitives/sdspa` | Document-level SPA navigation, History API, multi-outlet partial HTML extraction, progressive forms, asset/head sync, prefetch cache, optional SSE OOB/invalidation | Never imports `view`, `live`, `router`, `session`, or `security`; integrates via `http.Handler` and optional Go callback hooks |
| `primitives/live` | Stateful interactive server components (`Component`, signed/encrypted snapshots, fine-grained action RPC + WebSocket patches) | Coexists cleanly inside SDSPA outlets; before replacing an outlet, `sdspa` invokes optional `window.RawGoLive?.unmountSubtree?.(outletEl)` and `window.RawGoUniversalView?.disposeSubtree?.(outletEl)` (while shielding `[data-sdspa-permanent]` / `[data-rn-permanent]` nodes) and coordinates `live:navigate` events |
| `primitives/view` | File/embedded template management, Blade-inspired compiler, asset manifest | Can render HTML passed to `sdspa.Engine.Wrap` or `sdspa.Engine.RenderPage`; legacy `@sdspa` pages remain 100% compatible |
| `primitives/router` | Method/pattern HTTP routing & middleware chains | Wraps or mounts `sdspa.Engine` via standard `func(http.Handler) http.Handler` |

---

## 2. Supported Go Versions & Browser Compatibility

- **Go Toolchain**: Go `1.22+` (workspace configured at `go 1.27`; verified with `CGO_ENABLED=0` on `darwin/amd64`).
- **Browsers (Enhanced Mode)**: Evergreen Chromium (Chrome/Edge 111+), Firefox 115+, Safari 16.4+. Uses native `fetch`, `AbortController`, `DOMParser`, `History`, `IntersectionObserver`, CSS `:user-invalid`, and feature-detected `document.startViewTransition` (with directional `types` when supported).
- **Browsers / Crawlers (Baseline Mode)**: Any HTTP/HTML user agent, search engine crawler, or browser with JavaScript disabled receives complete, canonical server-rendered HTML5 documents.

---

## 3. Installation & Standalone Usage

Within a Go module using local or published RawGo primitives:

```go
import "github.com/ericsonweah/rawgo/primitives/sdspa"
```

Initialize an `Engine` explicitly (importing `sdspa` starts zero background goroutines and creates zero global state):

```go
eng, err := sdspa.NewEngine(sdspa.Config{
    Endpoint:      "/_sdspa",
    Version:       "2026.11.02",
    DefaultLayout: "app",
})
if err != nil {
    log.Fatal(err)
}
defer eng.Shutdown(context.Background())
```

---

## 4. Native Go `net/http` Integration

`rawgo-sdspa` supports two complementary integration styles with standard `net/http`:

### Style A: Zero-Rewrite Automatic Outlet Extraction (`eng.Wrap`)

Wrap any existing `http.Handler` that renders standard HTML5 pages containing `data-sdspa="true"` and one or more `data-sdspa-outlet="<name>"` regions:

```go
mux := http.NewServeMux()
mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
    w.Header().Set("Content-Type", "text/html; charset=utf-8")
    fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en" data-sdspa="true" data-sdspa-layout="app">
<head>
  <meta charset="utf-8">
  <title>Dashboard</title>
  %s
</head>
<body>
  <header id="brand" data-sdspa-permanent="brand">RawGo Console</header>
  <nav><a href="/">Dashboard</a> <a href="/reports">Reports</a></nav>
  <main data-sdspa-outlet="main"><h1>Dashboard</h1></main>
</body>
</html>`, eng.HeadHTML(""))
})

http.ListenAndServe("127.0.0.1:8080", eng.Wrap(mux))
```

On initial page load, `eng.Wrap` serves the full HTML document. On same-layout SDSPA navigations (`X-RawGo-SPA: 1` + `X-RawGo-SPA-Outlets: main`), `eng.Wrap` automatically parses the HTML5 response and transmits only `<head>` metadata + requested outlets + out-of-band `<template data-sdspa-oob>` fragments (~79% smaller wire payload on typical application shells).

### Style B: Zero-Shell-Render Direct Partials (`eng.RenderPage`)

To skip executing outer layout templates entirely on same-layout navigations (`!sdspa.ShouldRenderShell(r, "app")`), use `eng.RenderPage`:

```go
err := eng.RenderPage(w, r, sdspa.Page{
    Title:  "Quarterly Reports",
    Layout: "app",
    ShellFunc: func(outlets map[string]template.HTML, headExtra template.HTML) (string, error) {
        return renderAppShell("Quarterly Reports", outlets, headExtra)
    },
    Outlets: map[string]string{
        "main":    `<h1>Quarterly Reports</h1><p>All systems nominal.</p>`,
        "sidebar": `<ul><li>Q4 Summary</li></ul>`,
    },
    OOB: []sdspa.OOBSwap{
        {Target: "#notif-badge", Mode: sdspa.SwapInner, HTML: "3"},
    },
})
```

---

## 5. RawGo MVC Integration

`mvc.New` composes `github.com/ericsonweah/rawgo/primitives/sdspa` directly onto `app.SDSPA` (`*sdspa.Engine`), mounts `/_sdspa`, installs `app.SDSPA.Wrap` on `app.Router`, wires session/principal state into `IsAuthenticated`, `SessionEpochProvider`, and `TopicAuthorizer`, forwards `sdspa.navigation` events onto `app.Events`, and calls `app.SDSPA.Shutdown(ctx)` during `app.Shutdown(ctx)`.

MVC controllers use the exact same `app.SDSPA.RenderPage`, `sdspa.Redirect`, `sdspa.ForceReload`, and `app.SDSPA.PushOOB` APIs as standalone Go handlers.

---

## 6. Server-Driven Navigation & Declarative HTML Attributes

When `<html>` or `<body>` carries `data-sdspa="true"`:

- **Eligible Interception**: Same-origin `<a href>` clicks are intercepted while automatically ignoring modified clicks (`⌘`/`Ctrl`/`Shift`/`Alt`, middle/right click), `target="_blank"`, `download`, external origins, `mailto:`/`tel:`/`javascript:`/`data:`/`blob:` schemes, same-page `#hash` jumps, and `data-sdspa="false"` / `data-sdspa-reload` opt-outs.
- **Concurrency & Race Safety**: Every navigation increments a monotonic sequence ID and aborts any superseded `AbortController`, guaranteeing stale network responses never overwrite newer user intent.
- **History & Scroll**: Integrates `history.pushState` / `replaceState` and `popstate`, saving `{x, y, seq}` scroll coordinates before leaving a view and restoring scroll + backward/forward View Transition direction (`back` vs `forward`) on history traversal.
- **Nested Layouts**: Compare `data-sdspa-layout="<name>"` (`X-RawGo-SPA-Layout`). Navigating within the same layout morphs outlets in place; crossing into a different layout (e.g., `marketing` -> `admin`) swaps the full layout shell cleanly.

| HTML Attribute | Behavior |
| :--- | :--- |
| `data-sdspa="true"` | Enables SDSPA enhancement on `<html>`, `<body>`, or a container |
| `data-sdspa="false"` / `data-sdspa-reload` | Forces native full-browser navigation for a link, form, or subtree |
| `data-sdspa-layout="app"` | Names the active outer layout boundary |
| `data-sdspa-outlet="main"` | Designates an independently updateable server-owned page region |
| `data-sdspa-permanent="player"` | Preserves exact live DOM node identity across navigations and morphs |
| `data-sdspa-keep-alive="catalog"` | Retains detached outlet DOM in a bounded LRU cache (`content-visibility: hidden` + `inert`) |
| `data-sdspa-history="replace"` | Replaces current history entry instead of pushing |
| `data-sdspa-scroll="preserve"` | Preserves scroll position across link navigation or filter form update |
| `data-sdspa-prefetch="hover\|viewport\|off"` | Controls link prefetch strategy (`hover` default; `viewport` uses `IntersectionObserver`) |
| `data-sdspa-confirm="Delete item?"` | Prompts confirmation before submitting or following a destructive action |
| `data-sdspa-submitting-text="Saving…"` | Updates submitter label while an enhanced form submission is in flight |

---

## 7. Forms & Server Validation

Ordinary `<form>` elements work without JavaScript and gain progressive enhancement automatically:

- **HTTP Semantics**: `GET` forms serialize fields into query parameters and navigate; `POST` (and `formmethod` overrides) submit ` URLSearchParams` or `FormData` (automatically preserving `multipart/form-data` `<input type="file">` uploads).
- **Duplicate-Submit Guard**: Marks active forms `[data-sdspa-busy="true"]` + `aria-busy="true"` and disables the submitter until completion or abort.
- **Validation (`422 Unprocessable Entity`)**: Renders server-returned field errors and error summaries in place without losing untouched form state, bridges native `:user-invalid` to `aria-invalid="true"`, announces errors via an assertive live region, and moves keyboard focus to `[data-sdspa-error-summary]` or the first `[aria-invalid="true"]` control.
- **Redirect-After-Submit (`303 See Other`)**: Follows standard HTTP redirects (`http.Redirect` or `sdspa.Redirect`) and updates the browser URL from `X-RawGo-SPA-URL` / `resp.url`.

---

## 8. Partial & Out-of-Band (OOB) DOM Updates

- **Keyed Deterministic DOM Morphing**: `client.js` morphs outlet subtrees using stable `id` / `data-sdspa-key` matching, preserving focus, text selection ranges (`selectionStart`/`selectionEnd`), scroll offsets, and `[data-sdspa-permanent]` elements—with zero virtual DOM runtime.
- **Out-of-Band Swaps**: Include `<template data-sdspa-oob="#cart-count" data-sdspa-swap="innerHTML">4</template>` (generated via `sdspa.FormatOOBTemplate` or `Page.OOB`) to update badges, toasts, or sidebars outside the primary outlet in a single HTTP round-trip. Supported `SwapMode` values: `morph`, `innerHTML`, `outerHTML`, `BeforeEnd` (`append`), `AfterBegin` (`prepend`), `delete`.

---

## 9. Optional Real-Time SSE Updates

Ordinary SDSPA navigation never opens background connections. When `Config.EnableSSE: true` AND the document sets `data-sdspa-sse="/_sdspa/events?topics=public:ops"`, `Engine` exposes a bounded Server-Sent Events broker supporting:

- `eng.PushOOB(swap, topics...)`: Pushes live HTML region updates to authorized subscribers.
- `eng.Invalidate(urlOrPrefix, revalidateActive, topics...)`: Evicts matching client prefetch entries and optionally triggers soft revalidation on active views.
- `eng.NotifyVersion(newVersion, topics...)`: Signals connected tabs that a new release deployed so their next navigation performs a clean full-page asset load.
- `eng.PushNavigate(targetURL, topics...)`: Triggers safe, validated navigation for subscribed workflows.
- Bounded per-client ring buffers, 128-event `Last-Event-ID` reconnection replay, periodic heartbeats, fail-closed `TopicAuthorizer`, and clean `eng.Shutdown(ctx)` draining.

---

## 10. Navigation & Cache Configuration

- **Intent & Viewport Prefetching**: Hovering/focusing an eligible link for 65ms (or entering the viewport with `data-sdspa-prefetch="viewport"`) prefetches the partial response with `X-RawGo-Prefetch: 1`, deduplicating in-flight requests and skipping when `Save-Data` or `2g` is active.
- **Permission- & Layout-Scoped Caching**: When `Config.SessionEpochProvider` is configured, initial SSR documents (`Engine.RenderPage`, `Engine.Wrap`, and `Engine.HeadHTMLForRequest`) emit `<meta name="sdspa-epoch" content="...">` alongside `X-RawGo-SPA-Epoch`. Both the embedded `client.js` and the `@rawgo/frontend/sdspa` ESM `SdspaRuntime` key navigation cache entries by `${sessionEpoch || 'unknown'}|${activeLayout || 'default'}|${pathname}${search}`.
- **Strict Safety, Bounded Memory & Keep-Alive Purge**: Mutating paths (`/logout`, `/signout`, `/delete`, etc.) and non-`GET` methods are never prefetched (enforced on both client and server `405`). Navigation cache is capped at **30 entries / 2 MiB**, honors `Cache-Control: no-store` / `X-RawGo-SPA-Cache: no-store`, and flushes **both** `navCache` and detached `[data-sdspa-keep-alive]` DOM fragments (`keepAliveCache`, running Live/UniversalView teardown hooks on evicted views) on non-`GET` requests, `401`/`403` responses, logout, or any `X-RawGo-SPA-Epoch` transition (including initial `""` -> authenticated epoch, account switch, or tenant change).

---

## 11. Asset Lifecycle & Document `<head>` Synchronization

- **Head Sync**: Updates `document.title`, `<html lang>`, `<link rel="canonical">`, and `<meta>` tags (matching `<meta data-sdspa-head>` or standard SEO/OpenGraph keys) on every navigation.
- **Stylesheets & Scripts**: Preloads new `<link rel="stylesheet">` assets before swapping DOM to prevent FOUC, deduplicates already-loaded `<script src>` assets across navigations, and executes page-specific scripts (`data-sdspa-eval="always"` when repeatable).
- **Mandatory Failure Fallback**: If a required new stylesheet or `<script src>` fails to load or initialize (`onerror` / timeout), `client.js` aborts the partial transition and falls back deterministically to native full-document browser navigation (`window.location.assign`) so users are never stranded on uninitialized HTML.
- **Teardown Lifecycle**: Client enhancements register LIFO disposers via `window.RawGoSDSPA.onCleanup(fn)` or bind listeners with `{ signal: window.RawGoSDSPA.pageSignal() }`. Immediately before replacing an outlet's DOM, SDSPA invokes `window.RawGoLive?.unmountSubtree?.(outletEl)` and `window.RawGoUniversalView?.disposeSubtree?.(outletEl)` (skipping `[data-sdspa-permanent]` / `[data-rn-permanent]` subtrees) so Live components, islands, timers, and listeners inside replaced outlets are deterministically cleaned up once without double-mounting.
- **Zero-Dependency ESM Client (`frontend/sdspa/index.js`)**: `SdspaRuntime` and `bootSdspa` implement the full SDSPA protocol in vanilla ES modules (monotonic `navSeq` + `AbortController` cancellation, `X-RawGo-SPA*` headers, version-skew `location.assign` fallback, epoch-scoped LRU cache, scroll restoration, `#hash` scrolling, `422` `[aria-invalid="true"]` focus without history pollution, `h1` focus + `#rawgo-sdspa-announcer`, and automatic delegation when `window.RawGoSDSPA` from `/_sdspa/client.js` is already mounted).

---

## 12. Security Recommendations

See [SECURITY.md](SECURITY.md) for the complete threat model. Key practices:
1. Always render untrusted user data through `html/template` (never concatenate unescaped strings into `Page.Outlets` or `OOBSwap.HTML`).
2. Provide `Config.IsAuthenticated` and `Config.SessionEpochProvider` whenever your application has user sessions so authenticated responses default to `X-RawGo-SPA-Cache: no-store` and caches purge on login/logout.
3. Keep `Config.DisableSecFetchCheck` `false` (default) so cross-site `Sec-Fetch-Site: cross-site` subrequests are rejected with `403 Forbidden`.
4. Serve strict CSP headers (`script-src 'self'` or per-request nonce passed to `eng.HeadHTML(nonce)`). `rawgo-sdspa` requires zero `unsafe-eval` and zero inline event handlers.

---

## 13. Accessibility & SEO Behavior

- **SEO & Deep Links**: Direct requests, refreshes, bookmarks, and search crawlers receive complete server-rendered HTML5 with `<title>`, `<link rel="canonical">`, and semantic landmarks.
- **Focus & Screen Readers**: After View Transitions settle, focus moves predictably to `[data-sdspa-autofocus]`, the outlet's `<h1>`, or the outlet container (`tabindex="-1"`), while a polite ARIA live region (`#sdspa-live-polite`) announces `"Navigated to <Title>"` and an assertive live region (`#sdspa-live-assertive`) announces `422` validation errors.
- **Reduced Motion**: Honors `@media (prefers-reduced-motion: reduce)` in both CSS and JS (`startViewTransition` skipped when reduced motion is requested).

---

## 14. Performance Characteristics

See [PERFORMANCE.md](PERFORMANCE.md) for full benchmark tables and methodology. Summary on `darwin/amd64` (Intel Core i9-8950HK, Go 1.27):
- **17.5 KiB Enterprise Shell Page**: `Engine.Wrap` auto-extraction cuts wire payload from **17,529 B -> 3,647 B (79.2% reduction)** in **70.2 µs/op** (`50 allocs/op`).
- **Direct `Engine.RenderPage`**: Skips rendering the outer shell on same-layout navigations (`3,549 B` wire payload) in **7.59 µs/op** (`45 allocs/op`), cutting loopback HTTP `p99` latency from `2.88 ms` to **`0.87 ms`**.
- **32-Client Concurrent Load**: Sustains **5,265+ navigations/sec** over full loopback HTTP with zero data races and bounded heap delta (~832 KiB).

---

## 15. Troubleshooting & Failure Recovery

| Symptom | Cause & Resolution |
| :--- | :--- |
| Link triggers full page reload instead of SPA swap | Verify `<html data-sdspa="true">`, same origin, matching `data-sdspa-layout`, and that `X-RawGo-SPA-Version` matches `eng.Version()`. Inspect `window.RawGoSDSPA.metrics()` or listen to `sdspa:fallback` in DevTools. |
| `403 Forbidden` on SPA navigation in tests | Custom test clients setting `Sec-Fetch-Site: cross-site` are blocked by Fetch Metadata defense; use `same-origin` or omit `Sec-Fetch-Site` in non-browser tests. |
| Prefetch does not cache authenticated pages | Intentional security default when `IsAuthenticated(r)` returns `true` or `Cache-Control: no-store` is set. |
| Page script runs only once across navigations | External `<script src>` tags execute once per URL by default; add `data-sdspa-eval="always"` for idempotent page-mount scripts or listen to `document.addEventListener('sdspa:load', ...)`. |

---

## 16. Public API Reference

### Types & Configuration
- `Config`: `Endpoint`, `Version`, `DefaultLayout`, `DisableAutoExtract`, `MaxBufferedHTMLBytes`, `AllowSameSiteSecFetch`, `DisableSecFetchCheck`, `AllowExternalRedirects`, `IsAuthenticated`, `SessionEpochProvider`, `EnableSSE`, `TopicAuthorizer`, `SSEReplayCapacity`, `SSESendBufferSize`, `SSEMaxClients`, `SSEHeartbeatInterval`, `SSEDisconnectSlowConsumer`, `Hooks`.
- `Engine`: `NewEngine(cfg)`, `Wrap(next)`, `ServeHTTP(w, r)`, `RenderPage(w, r, page)`, `HeadHTML(nonce)`, `Endpoint()`, `Version()`, `Stats()`, `SetHooks(hooks)`, `PushOOB(swap, topics...)`, `Invalidate(urlOrPrefix, revalidate, topics...)`, `NotifyVersion(ver, topics...)`, `PushNavigate(url, topics...)`, `Shutdown(ctx)`.
- `Page` & `OOBSwap`: Structured multi-outlet rendering (`Outlets`, `ShellFunc`, `OOB`, `Stylesheets`, `Scripts`, `Meta`, `CanonicalURL`, `CachePolicy`, `History`, `Scroll`, `Announce`, `Retarget`, `Reswap`).

### Protocol & Helper Functions
- `IsSPARequest(r)`, `IsPrefetchRequest(r)`, `RequestedOutlets(r)`, `ActiveLayout(r)`, `ClientVersion(r)`, `ShouldRenderShell(r, pageLayout)`.
- `Redirect(w, r, targetURL, status)`, `ForceReload(w, r, targetURL)`, `WriteValidationFragment(w, r, htmlBody, announceSummary)`.
- `AnalyzeHTML(rawHTML)`, `BuildPartialHTML(doc, requestedOutlets)`, `FormatOOBTemplate(swap)`, `HeadTags(endpoint, version, nonce)`.
- `ValidateSafeNavigationURL(rawTarget, req, allowExternal)`, `ValidateFetchMetadata(r, allowSameSite)`, `AppendVary(h, tokens...)`.

### Browser JavaScript API (`window.RawGoSDSPA`)
- `navigate(url, opts)`, `prefetch(url)`, `clearCache()`, `onCleanup(fn)`, `pageSignal`, `metrics()`, `configure({ debug })`, and DOM CustomEvents `sdspa:before-fetch`, `sdspa:before-render`, `sdspa:after-swap`, `sdspa:load`, `sdspa:validation-error`, `sdspa:fallback`, `sdspa:sse`.

---

## 17. Working Application Examples

1. **Standalone Ordinary Go Showcase**: [`examples/sdspa-showcase`](../../examples/sdspa-showcase) — Complete zero-MVC `net/http` + `html/template` incident & service catalog application demonstrating multi-outlet layouts, progressive validation & multipart file upload forms, keep-alive panels, dynamic page scripts, failure fallback, SSE OOB push, and Headless Chrome 156 verification (`--enable-javascript` & `--disable-javascript`).
2. **RawGo MVC Integration**: [`mvc/mvc_test.go`](../../mvc/mvc_test.go) (`TestMVCSDSPAIntegration`) & [`examples/opsboard`](../../examples/opsboard).

---

## 18. Migration & Compatibility Guidance

- **Adopting in Existing Go `net/http` Apps**: Add `data-sdspa="true"` to `<html>`, add `data-sdspa-outlet="main"` to `<main>`, include `eng.HeadHTML("")` in `<head>`, and wrap your mux with `eng.Wrap(mux)`. Zero handler rewrites are required; migrate hot routes to `eng.RenderPage` incrementally when skipping outer layout execution is desired.
- **Compatibility with `primitives/view` (`@sdspa`)**: `rawgo-sdspa` honors both `data-sdspa-*` and `data-raw-spa-*` outlet/permanent attributes and preserves full-document responses when legacy clients omit `X-RawGo-SPA-Outlets`.

---

## 19. Known Limitations

1. **Automatic Extraction Buffer Cap**: `Engine.Wrap` buffers HTML responses up to `MaxBufferedHTMLBytes` (default `4 MiB`) on SDSPA requests to extract outlets safely; responses larger than `4 MiB` or handlers calling `http.Flusher.Flush()` automatically fall back to direct unbuffered full-document streaming.
2. **Inline Script Re-Execution**: Inline `<script>` tags inside morphed outlets do not auto-execute unless opted in via `data-sdspa-eval="always"` so third-party analytics snippets or non-idempotent inline scripts never double-execute unexpectedly.
3. **External Module Path & License**: Uses local `github.com/ericsonweah/rawgo/primitives/sdspa` until the repository owner selects a public domain module path and `LICENSE` grant (see [PUBLICATION_CHECKLIST.md](PUBLICATION_CHECKLIST.md)).
