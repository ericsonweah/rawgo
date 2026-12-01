# Origin, Provenance & Import Boundary Record — `@rawgo/frontend` & `@rawgo/reactive`

## 1. First-Party Ownership & Zero-Dependency Boundary

`@rawgo/frontend` (`frontend/package.json`, `v1.15.0`) and `@rawgo/reactive` (`frontend/reactive/package.json`, `v2.2.0`) are first-party RawGo / RawNode JavaScript ESM implementations written directly against standard ECMAScript modules, HTML, CSS, and native browser Web APIs (`WebCrypto` `crypto.subtle`, `fetch`, `AbortController`, `EventSource`, `WebSocket`, `MessageChannel`, `ServiceWorker`, `IndexedDB`, `Origin Private File System`, `DOMParser`, `<dialog>`, and View Transitions).

- **Zero External Packages**: `dependencies`, `devDependencies`, `peerDependencies`, `optionalDependencies`, `bundleDependencies`, and `bundledDependencies` are all empty across both manifests (`frontend/package.json` and `frontend/reactive/package.json`). No `node_modules`, bundlers, transpilers, or third-party vendor files are present or required.
- **First-Party Cross-Product Provenance**:
  - `frontend/reactive/*`, `frontend/live/*`, `frontend/events/*`, `frontend/view/*`, `frontend/highlighter/*`, `frontend/ws-client/*`, `frontend/pwa/*`, `frontend/push/*`, `frontend/sdspa/*`, `frontend/editor/*`, `frontend/auth/*`, `frontend/crypto/*`, `frontend/security/*`, `frontend/storage/*`, `frontend/crdt/*`, `frontend/admin/*`, `frontend/booking/*`, `frontend/ai/*`, `frontend/i18n/*`, and `frontend/feature/*` are first-party RawGo / RawNode browser modules maintained in this repository.
  - `frontend/nexos/*` realizes the first-party `NexosJS` (`0.1.0-r1.49`, Apache-2.0, First Principle Lab, LLC) browser render contract, client recovery generation boundary, and resumable transitions alongside `primitives/nexosjs` (see [`../primitives/nexosjs/ORIGIN_AND_PROVENANCE.md`](../primitives/nexosjs/ORIGIN_AND_PROVENANCE.md)).

## 2. Dynamic & Computed `import()` Audit

Static manifest scans (`rawgo verify-deps` and `frontend/tools/check-zero-deps.js`) are supplemented by an explicit review of all dynamic `import(...)` expressions across `frontend/`:

1. **Package-Internal Subpath & Relative Imports**:
   - `frontend/tools/check-exports.js`, `frontend/reactive/tools/*.js`, `frontend/reactive/plugins/{router-link,instrument}.js`, and `frontend/reactive/core/Engine.js` dynamically import local relative files (`./...`, `../...`) or local package subpath aliases (`#crdt`, `#auth/*`, `#nexos/*`, `#storage/*`, `#security/*`, `#crypto/*`) mapped inside `frontend/package.json#imports`.
2. **Policy-Guarded Application View & Island Loaders**:
   - `frontend/reactive/security/ImportPolicy.js`, `frontend/reactive/hydration/HydrationRuntime.js`, `frontend/reactive/core/{ViewLoader,VanillaBlade}.js`, `frontend/reactive/isomorphic/hydrateBladeView.js`, and `frontend/nexos/{BrowserRuntime,resumable_transitions}.js` load application-owned view/component ESM URLs emitted by the RawGo server (`/_view/artifacts/*`, `/__nexos/build/*`) subject to `ImportPolicy` and Content Security Policy (`script-src 'self'` + import-map SHA-256 hashes). None reference external CDNs or third-party registries.
3. **Supplemental Node.js Built-In Test/SSR Fallbacks**:
   - `frontend/nexos/BrowserRuntime.js` (`node:crypto` fallback when `crypto.subtle` is absent) and `frontend/reactive/tests/regression/isolation-bridge.test.js` (`node:fs/promises`, `node:os`, `node:path`) import only Node.js standard built-ins during non-browser Node execution.

## 3. Architectural Separation from Standalone Go Primitives

Standalone Go primitives under `primitives/*` do **not** import, read, or skip on `../../frontend` in source or tests. Cross-product Go <-> `@rawgo/frontend` wire and runtime parity is verified at the framework integration layer in [`../mvc/frontend_isomorphic_parity_test.go`](../mvc/frontend_isomorphic_parity_test.go), [`../mvc/isomorphic_mvc_test.go`](../mvc/isomorphic_mvc_test.go), [`../examples/opsboard`](../examples/opsboard), and [`../examples/isomorphic-studio`](../examples/isomorphic-studio).
