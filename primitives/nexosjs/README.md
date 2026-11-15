# `github.com/ericsonweah/rawgo/primitives/nexosjs` — Native NexosJS Application & Rendering Primitive (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/nexosjs` (`v0.2.0`) is the 100% zero-third-party-dependency native Go + Vanilla JS implementation of **NexosJS** (*"Reactive by default. Unified by design."*, R1.49 constitution + v0.2 resumable islands & view transitions) for the RawGo ecosystem.

It operates both as a completely self-contained standalone Go primitive (`GOWORK=off GOPROXY=off CGO_ENABLED=0`) and as an integrated subsystem within [`github.com/ericsonweah/rawgo/mvc`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/mvc/nexos_mvc.go) and [`@rawgo/frontend/nexos`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/frontend/nexos/index.js).

## Key Capabilities

1. **Compiler, Execution-Realm Boundary & Manifest-Only Production Boot ([`compiler_and_manifest.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/compiler_and_manifest.go))**:
   - Compiles filesystem (`app/routes`) and programmatic routes, islands, loaders, named actions, and HTTP/WebSocket/TCP/UDP protocol contracts into a deterministic, content-addressed W9 `.nexos/manifest.json` (`AggregateManifest`).
   - Enforces `server`, `client`, and `shared` realm import boundaries (`NEXOS_REALM_BOUNDARY_VIOLATION`) and scans public configuration, HTML, stream chunks, and state envelopes for secret canaries (`NEXOS_SECRET_CANARY_LEAK`).
   - Stages builds atomically via `BuildCoordinator` and verifies exact artifact inventory and SHA-256 file evidence via `VerifyBuild`.
   - Boots in manifest-only mode (`LoadProductionManifest`) with `sourceDiscovery: false` and `watchers: false`, functioning even after the `app/` source tree is removed.

2. **Four Rendering Modes, Loader Chains & Selective Island Hydration ([`renderer.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/renderer.go))**:
   - Supports `server` (SSR), `static` (SSG with dynamic `StaticPaths` enumeration check and two-pass byte-identical determinism check), `stream` (ordered streaming chunks with loading boundary and `#nexos-stream-complete`), and `client` (`[data-nexos-client-root]`).
   - Executes parent-to-leaf layout and page `LoaderChain` stages with per-stage guard/ability authorization, `BoundedOperationGate` concurrency/queue limits, and request-scoped cache deduplication.
   - Signs `#nexos-state` envelopes with SHA-256 (`BuildStateEnvelope`) and prevents runtime state capability escalation (`NEXOS_STATE_CAPABILITY_ESCALATION`).

3. **Fail-Closed Named Route Actions & Multi-Protocol Contracts ([`actions_and_protocols.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/actions_and_protocols.go))**:
   - Enforces the constitutional 12-step action ordering: `request-scope -> identity-and-tenant -> validation -> authorization -> csrf -> atomic-idempotency -> transaction -> handler -> commit -> cache-invalidation -> idempotency-completion -> scope-close`.
   - Rejects duplicate security headers, validates `Origin`, verifies HMAC-SHA256 CSRF tokens bound to the active recovery generation, replays committed idempotent responses without re-running the handler, and refuses automatic replay on uncertain outcomes.

4. **R1.49 Client Recovery Generation Boundary ([`recovery.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/recovery.go))**:
   - Enforces `x-nexos-build`, `x-nexos-runtime`, and `x-nexos-epoch` across reads, navigation (`application/vnd.nexos.page+json`), loading (`application/vnd.nexos.loading+json`), CSRF bootstrap, actions, and protocols.
   - Synchronously retires prior generations and runs LIFO cleanups on epoch rewind/rollback (`AdvanceEpoch`), replacing stale client state (e.g., count `9` -> restored snapshot count `4`) without cross-epoch state merging or silent mutation replay.

5. **Operations (`AggregateStudio`, `ManagementPlane`, `BoundedMetricsRegistry`) & Article XXI `ReleaseGate` ([`operations_and_release.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/nexosjs/operations_and_release.go))**:
   - Exposes 18 read-only Studio inspection areas with secret redaction, Prometheus metrics export, and Article XXI 11-gate release qualification.

6. **Cryptographically Sealed Resumable Closure Snapshots, Selective Hydration Scheduler, & W3C View-Transition Patch Manifests (`v0.2.0`, `resumable_islands_and_transitions.go`)**:
   - `ResumableSnapshotCodec` (`MarshalResumableSnapshot`, `VerifyAndUnmarshalResumableSnapshot`, `RenderResumableScriptTag`) HMAC-SHA256-seals per-island lexical state (`nxrs1.<kid>.<payload>.<mac>`) with `kid` rotation/revocation, TTL expiration, route-path binding, and recursive sensitive-field redaction so islands resume in $O(1)$ on first delegated browser event without eager hydration.
   - `PlanSelectiveHydration` (`HydrationStrategy`: `eager`, `visible`, `idle`, `interaction`, `media`) computes deterministic priority-ordered island wake schedules with shared-module byte deduplication, `budgetJSBytes` non-critical demotion, and exact deferred JS byte savings.
   - `BuildViewTransitionManifest` & `SanitizeViewTransitionName` emit W3C `document.startViewTransition` named-element CSS/JSON descriptors with `<custom-ident>` sanitization, DOM patch validation (blocking `on*` inline handlers & `javascript:` URLs), and `prefers-reduced-motion` accessibility fallback flags—paired with `@rawgo/frontend@1.12.0` (`frontend/nexos/resumable_transitions.js`).

## Standalone Verification

```bash
cd primitives/nexosjs
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -bench=. -benchmem ./...
```
