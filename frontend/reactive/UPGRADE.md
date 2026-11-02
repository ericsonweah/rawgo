# Changes from the preserved source

The package name is `@rawnode/reactive` at version `2.1.0` under the `Apache-2.0`
license; use `@rawnode/reactive` in bare imports. All reusable source directories
and historical direct paths remain. Studio and SSG inputs/tools are shipped, while
accidental concatenated text dumps have been removed. Modern ESM is build-free;
native build helpers are optional. No third-party dependencies are used.

The export map now distinguishes server, component families, runtime/lifecycle/
scheduler, pages, MVC/browser, compiler/parser, provider/boot, Studio and View
bridges with matching declarations. Canonical signals resolve legacy aggregate
collisions. MVC browser aliases preserve both engines/stores/view-name helpers.
The full package marks sideEffects true because historical globals are real.

Significant behavior corrections include synchronous invalidation of computed
chains, sync watch semantics, cleanup/once scopes, readonly wrapping and array
tracking; scheduler backpressure/cancellation/async flushing; awaitable exhaustive
shutdown; HTTP header isolation/body lifetime; cache deadlines/resource generations;
namespace persistence and durable queue retention; owned hydration scheduling,
replay and disposal; component state/lifecycle/standalone ownership; router prefetch,
stale navigation, asset/head ownership and teardown; compiler SSR error/old defaults;
and explicit View compiled-bindings interoperability and request-local SSR state.
See CHANGELOG and the evidence proofs for exact reproduced failures.

Security-related changes are deliberate: DOM-less sanitation escapes HTML instead
of using unsafe regex removal; explicit injected sanitizers or already trusted
TrustedHtml remain available. Configuration stops freezing caller-owned service
instances/constructors. Resource operations reject after close, namespaces reject
ambiguous separators and unsafe global persistence clear is no longer used.
Invalid hydration dependencies are rejected before scheduling. The package is
licensed under `Apache-2.0` (`publishConfig.access: "public"`) and is ready for
authorized publication.
