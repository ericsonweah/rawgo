# Changelog (`github.com/ericsonweah/rawgo/primitives/js`)

## v1.0.0 — Release Candidate (2026-11-06)

### Added
- **Standalone Browser JavaScript Assets (`assets/`)**:
  - `reactivity.mjs`: Fine-grained `signal`, `computed` (with diamond graph glitch avoidance and `CircularDependencyError` detection), `effect`, `batch`, `untracked`, and `createScope`.
  - `dom.mjs`: Strict URL validator (`isSafeURL`), prototype-pollution-safe JSON parser (`parseStateJSON`), inert `DOMParser` allowlist HTML sanitizer (`sanitizeHTML` / `setSafeHTML`), CSP-safe recursive-descent expression parser/evaluator (`evalExpr` / `execStatement` with zero `eval` or `new Function`), ARIA live announcer (`announce`), keyboard focus router (`routeFocus`), and reduced-motion-aware view transition wrapper (`withViewTransition`).
  - `http.mjs`: Bounded request pool (`createRequestPool`) with `AbortController` cancellation, concurrency strategies (`latest`, `drop`, `parallel`), monotonic sequence stale-response discarding, same-origin `X-CSRF-Token` propagation, honest failure classification (`RequestOutcomeError` with `outcome: 'uncertain'` for post-dispatch non-idempotent aborts), and `422` validation field error binding (`bindFormValidationErrors`).
  - `enhance.mjs`: Scoped `mount(root, options)` / `enhance(root, options)` with `WeakMap` duplicate-mount protection, atomic mount failure rollback, declarative DOM bindings (`data-rg-text`, `data-rg-html`, `data-rg-show`, `data-rg-class:*`, `data-rg-bind:*`, `data-rg-model`, `data-rg-on:*`), progressive form/link enhancement, `<dialog>` and password toggle helpers, and `dispatchExternalEvent` bridge.
  - `diagnostics.mjs`: Opt-in bounded diagnostics collector (`createDiagnostics`) with secret/token redaction (`redactDiagnosticData`).
  - `rawgo-js.mjs` & `rawgo-js.iife.js`: Unified ES module and classic `<script>` IIFE bundle (`window.RawGoJS`) verified to stay byte-for-byte synchronized (`TestIIFEBundleSynchronized`).
- **Go Asset & Serialization Package (`github.com/ericsonweah/rawgo/primitives/js`)**:
  - `FS()`, `AssetNames()`, `GetAsset()`, `AssetBytes()`, `SubresourceIntegrity()`, `Manifest()`.
  - `ImportMapJSON()`, `ImportMapHTML()`, `ScriptTagHTML()`, `NewAssetHandler()` with ETag/304, immutable fingerprinted caching, and `X-Content-Type-Options: nosniff`.
  - `SerializeState()`, `SerializeStateWithLimit()`, `StateScriptHTML()`, `WriteValidationErrors()`, `TriggerFullPageReload()`.
- **Real-Browser & Go Verification**:
  - `TestBrowserHarnessInHeadlessChrome` executing 11 browser test suites and 5 real-browser performance benchmarks in Headless Chrome.
