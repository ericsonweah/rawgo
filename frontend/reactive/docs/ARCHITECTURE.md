# Architecture and capability map

The source has multiple generations of APIs. The modern runtime composes small
native primitives; the historical browser framework, MVC system and optional
provider remain intact. Root export convenience does not collapse those layers
or substitute a reduced reimplementation. The original archive contains the
entire source tree and adjacent View contracts byte-for-byte.

## Reactivity and lifecycle foundation

`libs/reactivity.js` owns the dependency graph, named compatibility signals,
lazy computed values, effects, batching, priority scheduling and nextTick. Proxy
instrumentation covers objects, arrays, Map and Set, including readonly, shallow,
raw escapes and opt-in ref unwrapping. Watch supports cleanup, immediate/deep,
pre/post/sync policies and once behavior. Hook-shaped state/reducer/ref/memo/effect
and transition helpers are standalone JavaScript APIs. Contexts and effect scopes
provide synchronous ownership. Named bare signals retain the legacy process/global
snapshot contract; runtime signals opt out and use their instance registry.

The separate `Scheduler` provides lanes, task handles, admission/byte limits,
owner cancellation, coalescing and async completion. It is distinct from the
small reactivity scheduler. `RuntimeScope` owns nested scopes, effects, timers,
events and fetch cancellation. `AbortScope` composes cancellation; the async
`DisposableStack` unwinds cleanup even when an earlier disposer fails.

`ReactiveRuntime` combines configuration profiles, scoped ownership, registries,
plugins, assets, security, metrics and tracing. It does not force a router,
transport, storage driver or View implementation. `RuntimeBuilder` applies
configuration, services, manifest and plugins before boot. Boot and close are
coalesced for concurrent callers. Registries enforce duplicate/freeze policies.

## MVC and routing

`core/mvc.js` exposes the substantive native MVC implementation: Controller action
hooks, authorization, rendering/redirect/response helpers; Model identity and
remote data lifecycle; Store app/UI caches, named parameter binding, persistence,
remote sync and encrypted vault behavior; Route metadata and constraints;
RadixRouter method/path matching and reverse URLs; Router groups, middleware,
controllers/resources, dispatch, navigation and diagnostics. Core utilities
handle safe merges, deadlines, cancellation, URL and view-name normalization.

`core/index.js` adds Engine, View, ViewLoader, StyleScoper, DevTools and the HUD.
Both engines are retained as `VanillaBlade` (isomorphic Engine) and
`LegacyVanillaBlade` (older DOM engine). Both stores are available as `createStore`
(MVC Store) and `createLegacyStore` (View module). `normalizeViewName` uses MVC
semantics; `normalizeClientViewName` uses the client ViewLoader semantics.

The enterprise router has immutable route definitions, fluent builders, named
reverse routing, nested chains, route context, guards/middleware, abortable
navigation transactions, loaders, prefetch caching, asset/head transactions,
component rendering, KeepAlive and server-driven SPA response handling. The
historical router additionally retains matcher/history helpers, route signals,
link/prefetch directives, scroll/navigation extras and transitions. These are
separate APIs, not aliases. Global navigation helpers use the latest installed
legacy router; applications with multiple routers should call instance methods.

`RouteServiceProvider` retains the application-oriented routing DSL, parameter
binding/store seam and client/internal-SDSPA/external-SDSPA ownership detection.
It is optional. `isomorphic/client/boot.js` is the explicit browser auto-boot path.
Default imports never contact an application service or start that provider.

## Rendering, directives and component systems

Compiler/Parser/Lexer implement Blade-like interpolation, control flow, loops,
components/slots, includes/layout sections/stacks, custom directives, macros,
islands and raw blocks. `Engine` supports string SSR and browser view loading,
component hydration and scoped styles. Generated templates are executable
application code and must be trusted. The smaller `ExpressionInterpreter` is a
separate constrained expression evaluator; it is not a sandbox for arbitrary
JavaScript templates.

The directive layer includes registration, attribute parsing, tree compilation,
node disposal, conditionals, visibility, list reconciliation, model binding,
events, attributes, router links and prefetch plus animation/extra directive
modules. `libs` preserves DOMX, DOM helpers, bindings, tagged HTML, forms, CSS,
inline components, deferred DOM/morphing, profiler and transition helpers.

The enterprise component layer supplies definition/builder/instance, prop
validation, setup/loader/render lifecycle, slots/provide/inject, asset ownership,
error and suspense boundaries, KeepAlive and portals. It coexists with legacy
factory components and web-component/custom-element/SSR/style-scoping support.
The `component/client` layer supplies class-based ReactiveComponent instances,
registry, error classes, action allowlists, prop/state/computed bindings,
render scheduling, child ownership, metrics and optional boot discovery.
No component family has been removed because another family exists.

## Data, persistence, offline and Live

The modern HTTP client normalizes requests, has ordered request/response/error
interceptors, retry/cancellation and dedupe controls. Dedupe partitions by actual
headers and request semantics; raw Response consumers retain their own body.
Resources own status/data/error signals, stale/TTL cache policy, generation
cancellation, hydration and optimistic mutation. Persistence supports memory,
localStorage and injected drivers with migrations and namespaces. OfflineQueue
persists ordered work with retries and bounded state; acknowledgment failures
retain work and expose at-least-once behavior. CrossTabBus is explicitly created
and closed. The legacy cache/resource/storage/IndexedDB/encrypted-vault and
live-synced cache implementations remain independently importable.

LiveProtocol, LiveConnection, LiveActionQueue, LiveStateRecovery, LiveRuntime and
LivePatchCoordinator provide envelopes, validation, transport injection, pending
acknowledgments, rooms, recovery and DOM patch coordination. The original
libs/ws raw socket protocol codecs, QoS/ALO/ACK/offline plugins, browser WebSocket
clients, live factories/lazy loaders and DOM/LIS adapters remain opt-in deep
paths. A transport is never supplied as a package dependency.

## Assets, SSR, hydration and integration

Assets are immutable descriptors in a registry/manifest. Dependency graph plans
feed preload/acquire/commit/rollback transactions with owners, activation and
release; styles/scripts/fonts/images/preloads/head metadata have small facades.
Page definitions/builders retain loader/action/layout/assets/head/hydration
metadata. Security modules retain trusted wrappers, URL/import/CSP policy,
DOM sanitation and bounded state serialization.

`SsrRuntime` owns a request scope and optionally an entire runtime, collects
assets/hydration metadata and produces HTML/state/head/scripts or a buffered
async stream. The stream helper does not claim incremental renderer backpressure.
HydrationRuntime schedules immediate/idle/visible/interaction/media/manual/never
boundaries, resolves dependency graphs, deduplicates concurrent hydration,
replays events and cleans scheduled listeners/imported mounts when closed.

The View bridge accepts a RawView constructor on the server and a View client
runtime/module loader in the browser. RNV protocol remains version 1; compiled
bindings and historical hydrate functions both work. Server snapshots are
explicit per render, independent of the legacy global named signal registry.
The adjacent View candidate owns compiler ABI 7 and its source is not modified
by this package. See VIEW-INTEROPERABILITY for composition details.

## Optional tooling and diagnostics

Observability includes metrics, Prometheus text, tracing, health checks, leak
comparison and long-task observations. Diagnostics inspect runtime, asset and
source graphs. Studio inspectors take an injected runtime/manifest and have no
forced Studio host dependency. Testing includes fake schedulers/history/assets/
Live connections, recording, test runtime and a deep-import modeled DOM harness.
The optional native build helper emits the preserved legacy renderer bundle;
SSG takes explicit routes/template/output. These helpers do not replace the full
ESM package, and importing them does not write files or start a server.

Every source module, its exports, static imports, import-time globals and native
Node import result is enumerated in CAPABILITY-INVENTORY and machine-readable
evidence. Import success is distinct from invocation support and browser tests.
