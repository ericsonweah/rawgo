# Browser & Go Compatibility Matrix (`rawgo-js`)

## 1. Supported Browser Baseline

`rawgo-js` targets modern evergreen browsers using native Web APIs without external polyfills or transpilation:

| Browser / Engine | Minimum Supported Version | Required Native Web APIs Used | Graceful Fallback Behavior |
|---|---|---|---|
| Chromium (Chrome, Edge, Brave) | `109+` (Verified on Chrome `156.0`) | ES Modules, `Proxy`, `WeakMap`, `AbortController`, `fetch`, `DOMParser`, `Element.replaceChildren`, `<dialog>`, `CSS.escape` | Full support including `document.startViewTransition` |
| Firefox (Gecko) | `115+` | ES Modules, `Proxy`, `WeakMap`, `AbortController`, `fetch`, `DOMParser`, `Element.replaceChildren`, `<dialog>` | `withViewTransition` falls back to synchronous DOM update when `document.startViewTransition` is absent |
| Safari / WebKit (macOS & iOS) | `16.4+` | ES Modules, `<script type="importmap">`, `Proxy`, `AbortController`, `fetch`, `DOMParser`, `<dialog>` | `withViewTransition` falls back to synchronous DOM update on Safari versions prior to `18.0` |

## 2. Progressive Enhancement When JavaScript Is Unavailable

- Forms marked with `data-rg-form` remain standard `<form action="..." method="...">` elements. When JavaScript is disabled or fails to load, browser form submission proceeds via full-page HTTP navigation.
- Links marked with `data-rg-link` or `data-rg-target` remain standard `<a href="...">` anchors that navigate normally without JavaScript.
- When a server responds with `X-RawGo-JS-Reload: true` (via `js.TriggerFullPageReload`), `rawgo-js` automatically falls back to `window.location.assign(...)` to recover from deployment version changes or session/auth boundary redirects.

## 3. Go Toolchain Compatibility

- Go `1.27+` (`primitives/js/go.mod`), standard library only (`embed`, `io/fs`, `net/http`, `html/template`, `crypto/sha256`, `encoding/json`).
- Zero third-party or `golang.org/x` dependencies; builds with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0`.
