// Package js (module github.com/ericsonweah/rawgo/primitives/js) provides RawGo's standalone,
// zero-dependency browser JavaScript foundation for enhancing server-rendered HTML
// through vanilla JavaScript and native browser APIs.
//
// Architectural Boundaries:
//
//   - Browser assets in assets/ (`rawgo-js.mjs`, `reactivity.mjs`, `dom.mjs`,
//     `http.mjs`, `enhance.mjs`, `diagnostics.mjs`, and `rawgo-js.iife.js`)
//     work directly in standards-compliant browsers with plain HTML, without a
//     RawGo server, Go toolchain, bundler, transpiler, or MVC bootstrap.
//   - Go helpers in this package embed those browser assets (`FS()`, `AssetBytes()`,
//     `NewAssetHandler()`), compute deterministic SHA-256 Subresource Integrity
//     (SRI) digests and fingerprinted URLs, generate `<script type="importmap">`
//     and CSP hash helpers, and serialize initial reactive state or 422 validation
//     errors safely for HTML embedding.
//   - Importing this package or its browser modules performs zero global side effects:
//     no network sockets, background workers, or global DOM listeners are started
//     on import.
package js
