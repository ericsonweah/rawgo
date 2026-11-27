# `rawgo-sdspa` Architecture

## 1. Design Philosophy

`rawgo-sdspa` extends Go's `net/http` and native browser capabilities into a unified Server-Driven Single Page Application architecture governed by four invariants:

1. **Server-Owned Truth, Browser-Native Fluidity**: Routing, authorization, validation, and HTML rendering stay in Go on the server. The browser handles link/form interception, History state, compositor-friendly View Transitions, focus restoration, and bounded caching.
2. **Zero-Dependency Isolation**: `primitives/sdspa` uses exclusively the Go standard library and embedded vanilla ES2022 JS/CSS. It has zero knowledge of sibling RawGo modules (`view`, `live`, `router`, `session`, `security`, `mvc`).
3. **Progressive Enhancement Without Fragility**: Every page URL renders a valid, crawlable HTML5 document on direct load or when JavaScript is disabled. Any network error, malformed partial, version mismatch, or required asset load failure degrades cleanly to standard browser navigation (`window.location.assign`).
4. **HTTP-First Transport**: Ordinary navigation never requires a WebSocket or SSE connection. Real-time push (`/_sdspa/events`) is strictly opt-in for server-initiated OOB updates and cache invalidation.

---

## 2. Wire Protocol (`protocol.go`)

`rawgo-sdspa` communicates over ordinary HTTP using explicit, cache-safe headers rather than proprietary JSON envelopes, keeping responses inspectable in browser DevTools and curl:

### Request Headers
| Header | Purpose |
| :--- | :--- |
| `X-RawGo-SPA: 1` | Identifies an enhanced SDSPA navigation or form submission |
| `X-RawGo-Prefetch: 1` | Identifies a speculative `GET` prefetch (non-`GET`/`HEAD` rejected with `405`) |
| `X-RawGo-SPA-Outlets: main,sidebar` | Comma-separated outlet names currently mounted in the active layout |
| `X-RawGo-SPA-Layout: app` | Identifier of the client's currently mounted outer shell layout |
| `X-RawGo-SPA-Version: <ver>` | Client's loaded deployment/asset version for skew detection |

### Response Headers
| Header | Purpose |
| :--- | :--- |
| `Vary` | Always includes `X-RawGo-SPA, X-RawNode-SPA, X-RawGo-SPA-Outlets, X-RawGo-SPA-Layout, X-RawGo-Fragment, Sec-Fetch-Site` so HTTP/CDN caches never serve partial fragments to full-page requests |
| `X-RawGo-SPA-Partial: 1` | Indicates response body is a compact `<html data-sdspa-partial="1">` fragment |
| `X-RawGo-SPA-URL` | Canonical post-redirect or normalized path+query for `history.pushState` |
| `X-RawGo-SPA-Title` | Sanitized document title |
| `X-RawGo-SPA-Version` | Active server deployment version |
| `X-RawGo-SPA-Reload` | Signals mandatory full-document browser navigation (`version` or explicit `ForceReload`) |
| `X-RawGo-SPA-Cache` | Explicit client cache directive (`allow` or `no-store`) |
| `X-RawGo-SPA-Epoch` | Opaque session/auth epoch token; any change flushes client prefetch & keep-alive caches |
| `X-RawGo-SPA-History` / `Scroll` / `Announce` / `Retarget` / `Reswap` | Fine-grained server overrides for history mode, scroll behavior, screen-reader announcement, and target swapping |

---

## 3. Pure-Go HTML5 Scanner & Partial Builder (`htmlscan.go`)

To let existing `net/http` handlers gain SPA partial payload savings without rewriting templates, `AnalyzeHTML` implements a single-pass, zero-dependency HTML5 lexical scanner that:

- Properly handles HTML comments (`<!-- ... -->`), DOCTYPE/declarations, void elements (`<br>`, `<img>`, `<input>`, `<meta>`, `<link>`, etc.), and raw-text elements (`<script>`, `<style>`, `<textarea>`, `<title>`) so HTML-like tokens inside JavaScript strings or `<textarea>` values never corrupt tag-depth tracking.
- Uses a reusable `attrList` scratch slice and an attribute-free fast path (`<td>`, `<tr>`, `<span>`, `<p>`, `<li>`) to avoid per-tag map allocations (50 total heap allocations on a 17.5 KiB enterprise document).
- Extracts `<html lang data-sdspa-layout>`, `<head>` metadata (`<title>`, `<link rel="canonical">`, `<meta>`, `<link rel="stylesheet">`, external `<script src>`), named `[data-sdspa-outlet]` / `[data-raw-spa-outlet]` regions, and `<template data-sdspa-oob>` swaps.
- `BuildPartialHTML` emits a valid `<html data-sdspa-partial="1">` document containing only `<head>` sync tags, requested outlets, and OOB templates.

---

## 4. Client Runtime Lifecycle (`client.go`)

```
User Click / Form Submit / popstate
        │
        ▼
[1. Eligibility & URL Gate] ──(unsafe/external/opt-out)──► Native Browser Navigation
        │
        ▼
[2. Concurrency Controller] ──► Increment currentNavSeq, abort prior AbortController
        │
        ▼
[3. Prefetch Cache Lookup / HTTP Fetch] ──(network error / X-RawGo-SPA-Reload)──► Fallback window.location.assign
        │
        ▼
[4. Asset Gate] ──► Preload new <link rel="stylesheet"> & required <script src>
        │           └──(onerror / timeout)──► Fallback window.location.assign (DOM untouched!)
        ▼
[5. Teardown] ──► Abort previous pageSignal, drain onCleanup() disposers
        │
        ▼
[6. Directional View Transition + Keyed Morph]
        │  ├── Preserve [data-sdspa-permanent] exact DOM nodes
        │  ├── Park/restore [data-sdspa-keep-alive] subtrees (content-visibility: hidden + inert)
        │  ├── Keyed morph of target outlets + OOB swaps (preserving focus/selection/scroll)
        │  └── Sync <title>, <html lang>, canonical, <meta>
        ▼
[7. Post-Swap Accessibility & History]
        └── Update History state, restore/reset scroll, move focus (h1 / error summary), announce via ARIA live region
```

---

## 5. Optional SSE Broker (`sse.go`)

When `Config.EnableSSE` is `true`, `Engine` mounts `/_sdspa/events`:
- **Topic Isolation**: Fails closed on non-`public:`/`global` topics unless `Config.TopicAuthorizer` explicitly approves `r` for each requested topic.
- **Bounded Resources**: Enforces `SSEMaxClients` (default 512), per-client buffered channels (`SSESendBufferSize`, default 32) with non-blocking drop or slow-consumer disconnect, and a fixed 128-event circular replay buffer keyed by monotonic `id:` (`Last-Event-ID` recovery).
- **Graceful Shutdown**: `Engine.Shutdown(ctx)` closes the broker `done` channel, terminating all active SSE handler goroutines cleanly without leaking connections.
