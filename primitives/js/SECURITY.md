# Security Policy & Threat Model (`rawgo-js`)

## Scope & Security Posture

`rawgo-js` (`github.com/ericsonweah/rawgo/primitives/js`) runs in untrusted browser environments and renders server-provided or user-derived state into the DOM. Its default posture is **safe by default**:

1. **Zero `eval()` and Zero `new Function()` (Strict CSP Compatibility)**
   - Declarative bindings (`data-rg-text`, `data-rg-show`, `data-rg-class:*`, `data-rg-bind:*`, `data-rg-on:*`) are parsed and evaluated by a dedicated recursive-descent expression parser (`evalExpr` / `execStatement` in `assets/dom.mjs`).
   - Applications using `rawgo-js` do **not** need `'unsafe-eval'` in their Content Security Policy (`script-src`).
   - Go helper `ImportMapHTML(urlPrefix, nonce)` computes both a `nonce="..."` attribute and the exact `'sha256-...'` CSP hash for `<script type="importmap">`.
   - Go helper `ScriptTagHTML(urlPrefix, entrypoint, nonce)` emits `integrity="sha256-..." crossorigin="anonymous"` for Subresource Integrity (SRI) verification.

2. **DOM Sink Hardening & HTML Sanitization (`sanitizeHTML` / `setSafeHTML`)**
   - Default text bindings (`data-rg-text`) write exclusively to `Element.prototype.textContent`.
   - Whenever HTML fragments are inserted (`data-rg-html`, partial form/link swaps `swapFragment`, or SSE stream swaps), `rawgo-js` passes the untrusted markup through `sanitizeHTML`:
     - Parses inside an inert `DOMParser` document (`text/html`).
     - Walks the inert tree and constructs clean DOM nodes in a new `DocumentFragment` using a strict tag allowlist (`DEFAULT_ALLOWED_TAGS`). It never re-serializes sanitized nodes back through `innerHTML`, preventing mutation XSS (mXSS).
     - Drops dangerous subtrees completely (`<script>`, `<style>`, `<iframe>`, `<object>`, `<embed>`, `<applet>`, `<meta>`, `<base>`, `<link>`, `<template>`, `<svg>`, `<math>`).
     - Strips all inline event handler attributes (`on*` such as `onclick`, `onerror`, `onload`), `srcdoc`, and inline `style`.
     - Enforces `rel="noopener noreferrer"` on `<a target="_blank">`.

3. **URL Scheme Validation (`isSafeURL`)**
   - Both static sanitization and reactive attribute bindings (`data-rg-bind:href`, `data-rg-bind:src`, `data-rg-bind:action`, `data-rg-bind:formaction`, `data-rg-bind:xlink:href`, `data-rg-bind:poster`) validate URLs with `isSafeURL`.
   - ASCII control characters and whitespace (`\u0000`–`\u0020`, `\u007f`) are stripped before scheme inspection so obfuscated schemes like `java\t\nscript:alert(1)` are blocked.
   - Only `http:`, `https:`, `mailto:`, `tel:`, relative paths (`/`, `./`, `../`, `?`), and same-document fragments (`#`) are permitted. `javascript:`, `vbscript:`, and `data:` URLs are rejected (except allowlisted base64 raster images on `<img src>`).

4. **Prototype Pollution Prevention**
   - Both Go's `SerializeState` and browser `parseStateJSON` reject or strip `__proto__`, `constructor`, and `prototype` keys at every object nesting depth.
   - `evalExpr`, `execStatement`, `getPathValue`, `setPathValue`, and `createReactiveState` throw `SecurityPolicyError` if any expression attempts to read or mutate `__proto__`, `constructor`, or `prototype`.
   - `SerializeState` enforces `DefaultMaxStateBytes` (`64 KiB`) and escapes `<`, `>`, `&`, `\u2028`, and `\u2029` to prevent `</script>` breakout XSS.

5. **Same-Origin Request & CSRF Handling**
   - `createRequestPool` attaches `X-CSRF-Token` (resolved from `<meta name="csrf-token">` or explicit configuration) **only** to same-origin non-idempotent requests (`POST`, `PUT`, `PATCH`, `DELETE`), never leaking CSRF tokens to cross-origin endpoints.
   - `NewAssetHandler` serves assets with `X-Content-Type-Options: nosniff`, rejects non-`GET`/`HEAD` requests (`405`), and blocks path traversal (`..`, `/`, `\`).
