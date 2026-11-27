# Operational contracts

## Environments and import effects

Native ESM on Node 20+ is the declared server target. The actual verification
runtime is Node 24.21.0; no claim is made for an unexecuted Node 20 matrix. Browser
ESM requires modern native APIs: modules, Proxy, Map/Set, Promise/microtasks,
AbortController, URL, DOM events and whichever fetch/storage/WebSocket/observer
capabilities a selected feature uses. There is no polyfill or third-party runtime.

The machine-readable module inventory executes imports in independent native
Node processes with network/listen guards and watchdogs. It records success,
failures and added globals. A successful import says only that initialization
works on Node. DOM operations, custom elements, IndexedDB, observer scheduling,
History, SDSPA and browser sockets still require their native host capabilities.
The classic live bootstrap/IIFE paths are browser-only. Root/server aggregate
imports retain some compatibility global registrations; package `sideEffects`
is conservatively true. `/reactivity`, `/runtime` and other narrow entries avoid
unnecessary aggregate imports. `/isomorphic/boot` explicitly opts into auto-boot.

## Configuration, ownership and shutdown

Profiles are `compat`, `development`, `production`, `strict`, and `test`.
Compatibility preserves historical equality/raw-template behavior. Strict uses
Object.is equality for runtime signals, trusted-HTML requirements and no-eval CSP
policy for the policy-aware rendering paths. Configuration freezes its plain
owned data without freezing injected functions, constructors, regular expressions,
DOM handles or service instances. Select services through `provide/resolve`,
registries, plugin options or explicit constructor injection.

A runtime owns its scheduler, asset manager, plugin manager and root scope,
including explicitly supplied service instances selected as owned options. Do
not share an owned scheduler/asset manager between independently closed runtimes.
PersistenceManager's injected driver is caller-owned; closing a manager does not
close that shared driver. Component and hydration scope ownership is documented
at their entry points and in DATA-HYDRATION.

Await close/dispose. Concurrent callers, including synchronous abort listeners
that reenter scope close, wait for the same cleanup outcome. Scope
close aborts first, unwinds children/resources, attempts remaining cleanup after
errors and rejects with the error or AggregateError. New registrations into a
closing/closed scope are rejected. Cancellation is cooperative: callbacks, custom
renderers and transports must honor AbortSignal. Running JavaScript or a native
module import cannot be preempted. Scheduler.close rejects/cancels handles but
does not wait indefinitely for a callback that ignores cancellation.

`withScope` uses an instance-local active scope and is a sequential convenience.
It does not implement async-context isolation across overlapping callbacks.
Pass explicit scopes after await and use one runtime per concurrent SSR request.
Bare `createContext/provide/useContext` is a synchronous compatibility stack.
Bare named `signal` snapshots are global by design; use `registry:false` for
short-lived named primitives or runtime-owned named signals for request data.
Metrics plugins remain attached to the shared primitive graph and report process
activity, not a guarantee of per-request metric attribution.

## Errors and limits

Runtime errors normalize to `ReactiveError` with code/subsystem/operation and
bounded diagnostic history; policies can report or rethrow. Plugin hooks isolate
or throw according to configuration. Invalid profiles/capacities/definitions
fail early. HTTP/resource/queue/hydration details are in DATA-HYDRATION; MVC errors
and model/store/route methods are declared in types/mvc.d.ts. Scheduler capacity
reject/throw/drop-oldest policies always settle admitted/rejected task handles.

Compiled Blade templates, custom functions, DOM/HTML injection and plugin code
are trusted application code. Import policies and constrained expressions are
not JavaScript sandboxes. Never accept an untrusted template or controller/module
URL simply because the package has a security profile. The optional View module
loader is supplied by the host and owns origin/allowlist decisions.

DOM-less HTML sanitization escapes the complete input as text. The former regex
fallback could bless executable URLs/iframe markup and has been removed. A host
can supply a synchronous `sanitizeHtml(html, options)` implementation to
DomSanitizer for structured server sanitation, or use an explicitly constructed
TrustedHtml for already trusted content. In a native browser the DOM sanitizer
uses native parsing and policy filtering. The native-browser qualification suite
exercises an adversarial markup corpus; exact engine and archive receipts select
that coverage. It is not an exhaustive HTML security proof.
Serialization escapes script breakouts and bounds/sanitizes modern state. Legacy
serializeState retains the historical payload; the View bridge passes explicit
request snapshots and never scans another request's compatibility registry.

`renderToStream` currently emits an already rendered result in chunks. It is not
an incremental HTML parser/renderer. The original legacy renderer bundle and
new full ESM entry point are separate capability sets. The legacy graph helpers
`inspect`/`graphSnapshot` are intentionally approximate; they do not enumerate
weakly held objects. Test fakes/model DOM are not native-browser evidence.

The retained Engine string renderer emits the content section when an extends
template produces layout/sections metadata; it does not resolve the full layout.
Use the injected RawView server adapter for full backend layouts. Enterprise
router built-in rendering stages a detached target until navigation commits;
component mount hooks therefore run while detached. Custom renderers receive the
actual outlet and must honor the navigation signal to avoid stale DOM writes.

After a local or server-SPA route commits, retirement attempts the previous
component, scope, asset owner and head owner in order. Multiple cleanup failures
are retained in an AggregateError; the new route stays committed while navigation
reports an error. A single failure keeps its original error identity. Router close
publishes its shared promise before aborting navigation, so synchronous abort
listeners cannot start a second shutdown or release the same owner twice.

Legacy `libs/socket.js` no longer assumes localhost or opens a transport during
import. Configure it explicitly, inject a WebSocket constructor/factory where
needed, and close the owned client; see BUILD-SSG-AND-LEGACY-SOCKETS.md.

## Interoperability

The ESM package root defaults to createReactiveRuntime. CommonJS consumers use
`await import('@rawnode/reactive')`; synchronous require is not promised on the
Node 20 baseline. Browser consumers may use a package-aware tool or a local
import map pointing to extracted module files. No CDN, runtime install or remote
framework is required. Deep historical paths preserve source layout but exact
curated subpaths are preferred for declarations and stable documented behavior.

API collision resolutions retain both implementations under explicit aliases.
`/components` and `/component` are distinct families. `/router` is enterprise;
`/router/legacy` is the historical browser router. `/mvc` is native MVC. Neither a
Studio host nor View package is a dependency; both use explicit opt-in injection.
