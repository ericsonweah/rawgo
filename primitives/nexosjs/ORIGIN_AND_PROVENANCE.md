# Origin, Provenance & Reuse Record — `github.com/ericsonweah/rawgo/primitives/nexosjs`

## 1. Upstream First-Party Source Provenance

- **Upstream Product**: `NexosJS` (`nexosjs@0.1.0-r1.49`, tagline: *"Reactive by default. Unified by design."*)
- **Copyright & Owner**: Copyright 2026 First Principle Lab, LLC (`RawNode` / `RawGo` ecosystem)
- **License**: `Apache-2.0` (see [`LICENSE`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/LICENSE), [`NOTICE`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/NOTICE), and [`OWNERS-PROVENANCE.json`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/OWNERS-PROVENANCE.json))
- **Source Repository & Revision**:
  - Branch: `main`
  - Commit SHA: `f5431594db16557cde8cf3569ad296107845b1b4`
  - Tree SHA: `b771a8d0b0dcbc12c7f94e24aa2b5ff692da5aaa`
- **Constitutional & Conformance Locks**:
  - `NX-CONSTITUTION-0001` (`NexosJS-Product-and-Architecture-Constitution-v0.1.md`): `0e4fec55263c56c3dfdcedfa8eac488c6815eb85e0fffab98029013b12598c3c`
  - `NX-CONFORMANCE-0001` (`NexosJS-v0.1-Capability-Conformance-Matrix-and-Implementation-Program.md`): `ac12907360e71d987452bcd1bace92343e338fb0d3a6dad1850066fc70a8bc53`
- **Third-Party Dependency Audit**:
  - Runtime dependencies: `0`
  - Dev/Test/Optional/Peer dependencies: `0`

## 2. Capability Ownership & Native RawGo Realization

| Upstream NexosJS Capability | RawGo Owner | Implementation Files |
|---|---|---|
| Render Contract (`RENDER_LIMITS`, `safeData`, `safeJsonScript`, `normalizeHead`, `renderHeadHtml`, `notFound`, `redirect`, HTML escaping/sanitization) | `github.com/ericsonweah/rawgo/primitives/nexosjs` & `@rawgo/frontend/nexos` | [`contract.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/contract.go), [`browser/RenderContract.js`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/browser/RenderContract.js), [`frontend/nexos/RenderContract.js`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/frontend/nexos/RenderContract.js) |
| Application Compiler, Realm Classifier (`server`/`client`/`shared`), Public Config Canary Scanner, Aggregate W9 `.nexos/manifest.json`, Atomic `BuildCoordinator`, `BuildVerifier`, and Manifest-Only `ProductionManifestLoader` | `github.com/ericsonweah/rawgo/primitives/nexosjs` | [`compiler_and_manifest.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/compiler_and_manifest.go) |
| Four Rendering Modes (`server`, `static`, `stream`, `client`), Selective Island Hydration (`immediate`, `idle`, `visible`), Outer-to-Inner Layout & Error/NotFound Boundaries, Parent-to-Leaf `LoaderChain` with `BoundedOperationGate` & Request-Scoped Cache | `github.com/ericsonweah/rawgo/primitives/nexosjs` | [`renderer.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/renderer.go) |
| Fail-Closed Named Route Actions (`request scope -> identity & tenant -> validation -> authorization -> CSRF -> atomic idempotency -> transaction -> handler -> commit -> cache invalidation -> idempotency completion -> scope close`) & Protocol Contract Compilation (HTTP/WS/TCP/UDP) | `github.com/ericsonweah/rawgo/primitives/nexosjs` | [`actions_and_protocols.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/actions_and_protocols.go) |
| R1.49 Client Recovery Generation Boundary (`x-nexos-build`, `x-nexos-runtime`, `x-nexos-epoch`, epoch rewind `9 -> 4` state replacement, zero cross-epoch merge or silent mutation replay) | `github.com/ericsonweah/rawgo/primitives/nexosjs` & `@rawgo/frontend/nexos` | [`recovery.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/recovery.go), [`browser/ClientRecovery.js`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/browser/ClientRecovery.js), [`frontend/nexos/ClientRecovery.js`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/frontend/nexos/ClientRecovery.js) |
| Operations (`AggregateStudio`, `ManagementPlane`, `BoundedMetricsRegistry`) & Article XXI Release Gate (`ConformanceLedger`, `ReleaseGate`) | `github.com/ericsonweah/rawgo/primitives/nexosjs` | [`operations_and_release.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/operations_and_release.go) |
| Native `net/http` Server Bridge (`Server`, immutable `/__nexos/build/<buildId>/*` assets with SHA-256 SRI, navigation/loading projections, embedded browser runtime) | `github.com/ericsonweah/rawgo/primitives/nexosjs` | [`server.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/server.go) |
| Opinionated MVC Composition (`App.Nexos`, reusable operations, `/_nexos/*` routes, `rawgo nexos-inspect` CLI) | `github.com/ericsonweah/rawgo/mvc` | [`mvc/nexos_mvc.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/mvc/nexos_mvc.go), [`mvc/cmd/rawgo/nexos_inspect.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/mvc/cmd/rawgo/nexos_inspect.go) |
