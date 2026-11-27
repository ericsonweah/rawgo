# Optional RawNode View interoperability

Reactive has no View dependency. Hosts inject the backend RawView constructor,
client hydration runtime, module loader and Reactive primitive facade explicitly.
The tested sibling candidate uses `@rawnode/view` version `1.0.0-rc.1`; its source
license and release controls remain independent from this package.

## Server

```js
import { RawView } from '@rawnode/view/server';
import { createBladeSsrRenderer } from '@rawnode/reactive/isomorphic/server';
const renderer = createBladeSsrRenderer({
  RawView, viewRoot: '/absolute/project/views',
  moduleBaseUrl: '/__rnv__/views'
});
const response = await renderer.renderPage({
  viewName: 'home', props: { title: 'Hello' }, signals: {}, routerState: {}
});
// The host sends response.status/headers/body and serves view modules using
// renderer.getViewModule(viewName); see the declared response contract.
```

Use explicit per-request signals/router state. The bridge does not serialize
the global compatibility signal registry. `ctx.__rn` carries view/module/client
metadata and the existing state payload and RNV marker protocol remain intact.
The preload graph scanner is optional, bounded, partitioned by public root and
does not follow file symlinks outside that root. RawView owns template loading,
layouts, includes, compilation and cache policy.

## Client and ownership

```js
import * as Reactive from '@rawnode/reactive/reactivity';
import * as viewRuntime from '@rawnode/view/client';
import { hydrateBladeView, disposeBladeView }
  from '@rawnode/reactive/isomorphic/client';

const ctx = Reactive.reactive({ rows: [{ name: 'First' }] });
await hydrateBladeView({
  root, ctx, Reactive, viewRuntime,
  moduleUrl: '/__rnv__/views/rows.rnv.js',
  loadModule: url => import(url), strict: true,
  hydrationOptions: { strictMarkers: true }
});
ctx.rows[0].name = 'Updated';
await Reactive.nextTick();
await disposeBladeView(root);
```

Resolution order is `module.createBindings` (pass the module to View),
`module.bindings`, then legacy `module.hydrate`/`module.default.hydrate`.
Binding sets contain `textExprs`, `htmlExprs`, `eventFns`, `bindFns`, and
`modelFns`. View normalizes factories with the live context exactly once.
The facade needs Reactive `reactive`, `effect`, and `stop` capabilities.

`hydrateBladeView` preserves its boolean Promise result. It retains a returned
cleanup function or object with `dispose`/`close`, disposes a previous module
scope before replacement and releases a late result after invalidation. Await
`disposeBladeView(root)` when leaving the page. Concurrent disposal calls share
cleanup. Optional `onHydrated(handle)` exposes the returned scope for inspection;
the bridge still owns disposal. A module still loading after disposal cannot
start hydration. Native import itself is not abortable. Custom asynchronous
hydrators must manage their own intermediate DOM work and cancellation.

Without `loadModule`, the historical same-origin HEAD/MIME probe applies before
import. Inject `loadModule` when using offline module maps or a host with a
different module-serving contract; it also owns URL/origin allowlisting. A
missing module/runtime may fall back to directive hydration unless `strict:true`.
Legacy directive fallback and `hydrateIslands` keep their historical boolean
contracts; use `/hydration` for scheduled islands with explicit owned disposal.

## Structural markers

Current View modules use scoped factories for supported `@foreach` locals,
including nested rows. Marker identities combine source operation and iteration
path; binding helper names encode the same path. Server and client must receive
matching public state and collection order at hydration. Updating a row object's
property is reactive. Changing collection membership/order requires disposal
and rerendering; it is not keyed structural reconciliation.

View reports unsupported structural scopes (including for/while, macros,
includes/layouts/components and foreach model assignments) before client DOM
mutation. SSR remains available for those templates. Do not suppress these
diagnostics or claim that a factory supports every server template construct.
Raw HTML bindings require View's explicit trust policy.

## Evidence boundary

Composition uses exact extracted npm archives, actual View compiler output and
SSR markers, and Reactive proxies/effects. The historical composition receipt
uses a modeled DOM. The separate native-browser harness also parses the actual
SSR HTML, hydrates nested foreach markers, changes live properties, disposes
bindings, checks unsupported scopes and verifies explicit View cache invalidation.
Engine versions, archive identities and outcomes belong to the accompanying
receipts. Structural membership/order changes still require disposal and rerender.
