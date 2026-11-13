# `rawgo-js` (`github.com/ericsonweah/rawgo/primitives/js`)

`rawgo-js` is RawGo's standalone, zero-dependency browser JavaScript foundation for progressively enhancing server-rendered HTML through vanilla JavaScript and native browser APIs.

It works in three equally supported modes:
1. **Plain HTML / Static Files (No Go Required)**: Load `rawgo-js.mjs` (or focused submodules `reactivity.mjs`, `dom.mjs`, `http.mjs`, `enhance.mjs`, `diagnostics.mjs`) via ES modules, or load `rawgo-js.iife.js` via a classic `<script>` tag (`window.RawGoJS`).
2. **Standalone Go `net/http` Applications**: Mount `js.NewAssetHandler("/_js")`, emit `<script type="importmap">` and SRI-verified `<script type="module">` tags via `js.ImportMapHTML` and `js.ScriptTagHTML`, and serialize state or `422` validation responses via `js.StateScriptHTML` and `js.WriteValidationErrors`.
3. **RawGo MVC (`github.com/ericsonweah/rawgo/mvc`)**: Automatically served under `/_js/` with view helpers `rawgoJSImportMap`, `rawgoJSScriptTag`, and `rawgoJSState`.

---

## Capability Boundary

| Capability | Classification | Notes |
|---|---|---|
| Fine-grained reactive state (`signal`, `computed`, `effect`, `batch`, `untracked`, `createScope`) | **Owned here** (`reactivity.mjs`) | Lazy computed caching, diamond graph glitch freedom, circular dependency detection, deterministic scope disposal. |
| Scoped DOM bindings & CSP-safe expressions (`data-rg-text`, `data-rg-html`, `data-rg-show`, `data-rg-class:*`, `data-rg-bind:*`, `data-rg-model`, `data-rg-on:*`) | **Owned here** (`dom.mjs`, `enhance.mjs`) | Recursive-descent expression parser (`evalExpr` / `execStatement`) with zero `eval()` or `new Function()`. |
| Safe HTML & URL sanitization (`sanitizeHTML`, `setSafeHTML`, `isSafeURL`) | **Owned here** (`dom.mjs`) | Inert `DOMParser` allowlist sanitizer into a clean `DocumentFragment` (prevents mXSS); blocks `javascript:`, `vbscript:`, `data:text/html`, and `on*` handlers. |
| Bounded HTTP request pool & honest mutation semantics (`createRequestPool`, `RequestOutcomeError`) | **Owned here** (`http.mjs`) | `AbortController` cancellation, concurrency keys (`latest`, `drop`, `parallel`), stale-response sequence discarding, same-origin `X-CSRF-Token`, and explicit `outcome: 'uncertain'` on post-dispatch mutation aborts. |
| Progressive form validation & partial navigation (`data-rg-form`, `data-rg-link`, `data-rg-target`, `bindFormValidationErrors`) | **Owned here** (`http.mjs`, `enhance.mjs`) | `422` JSON field error binding (`aria-invalid="true"`, `aria-describedby`), double-submit prevention (`aria-busy="true"`), history & `<title>` sync, `withViewTransition`, and `X-RawGo-JS-Reload` full-page fallback. |
| Narrow external event hook (`handle.dispatchExternalEvent`) & managed SSE (`data-rg-sse`) | **Owned here (Hook Boundary)** | Allows external WebSocket (`primitives/ws`), realtime (`primitives/realtime`), PWA (`primitives/pwa`), or Web Push (`primitives/push`) listeners to push state or sanitized fragments without `rawgo-js` importing those primitives. |
| Full Server-Driven SPA router (`primitives/sdspa`) & stateful server Live Components (`primitives/live`) | **Deferred / Owned by Sibling Primitives** | Kept in their dedicated primitives to avoid duplication. |

---

## Quick Start

### 1. Plain HTML (Without Go)

```html
<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Plain HTML with rawgo-js</title>
</head>
<body>
  <main id="counter-widget" data-rg-state='{"count":0,"step":1}'>
    <h1>Count: <span data-rg-text="count">0</span></h1>
    <button type="button" data-rg-on:click="count += step">Increment</button>
    <button type="button" data-rg-on:click="count = 0" data-rg-bind:disabled="count === 0">Reset</button>
  </main>

  <script type="module">
    import { mount } from './assets/rawgo-js.mjs';
    const handle = mount(document.getElementById('counter-widget'));
    // Call handle.unmount() at any time to remove all listeners and effects.
  </script>
</body>
</html>
```

### 2. Ordinary Go `net/http` Application

```go
package main

import (
	"html/template"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/js"
)

func main() {
	mux := http.NewServeMux()
	mux.Handle("/_js/", js.NewAssetHandler("/_js"))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		importMap, cspHash, _ := js.ImportMapHTML("/_js", "")
		stateTag, _ := js.StateScriptHTML("initial-state", map[string]any{"count": 5})
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' "+cspHash)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(string(importMap) + string(stateTag)))
		_ = template.HTMLEscape
	})

	_ = http.ListenAndServe(":8080", mux)
}
```

---

## Verification Commands

```bash
# Run Go unit, race, fuzz, and Headless Chrome real-browser tests in isolation
cd primitives/js
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off go test -race ./...
GOWORK=off GOPROXY=off go test -run=^$ -bench=. -benchmem ./...
```

See also:
- [SECURITY.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/js/SECURITY.md)
- [ACCESSIBILITY.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/js/ACCESSIBILITY.md)
- [PERFORMANCE.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/js/PERFORMANCE.md)
- [COMPATIBILITY.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/js/COMPATIBILITY.md)
- [ORIGIN_AND_PROVENANCE.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/js/ORIGIN_AND_PROVENANCE.md)
- [CHANGELOG.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/js/CHANGELOG.md)
- [PUBLICATION_CHECKLIST.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/js/PUBLICATION_CHECKLIST.md)
