# @rawnode/reactive

RawNode is Node.js Extended. Reactive (`@rawnode/reactive` **v2.1.0**) is its vanilla
JavaScript primitive for fine-grained state, application lifecycles, MVC, routing,
data, DOM rendering, SSR, hydration and optional Live and Studio integration. It
requires **zero** runtime, peer, optional or development npm dependencies. Native ESM
is the distribution format; Node `>=20.0.0` is the verified runtime baseline across
macOS, Linux (x64 and ARM64) and Windows (x64), alongside Chromium, Firefox and
Safari/WebKit in the browser.

Licensed under **Apache-2.0** by **FIRST PRINCIPLE LAB, LLC** (`Ericson Weah <ericson.weah@firstprinciplelab.org>`). See [`LICENSE`](./LICENSE) and [`NOTICE.md`](./NOTICE.md).

## Start with a primitive

```js
import { signal, computed, effect, nextTick } from '@rawnode/reactive/reactivity';
const count = signal(1);
const doubled = computed(() => count() * 2);
const stop = effect(() => console.log(doubled()));
await nextTick();
count.set(2);
await nextTick();
stop();
doubled.stop();
```

Signals are callable getters with `.set`, `.value` and `.trigger`. Effects are
scheduled unless `{sync:true}` is passed as their third argument. Computeds are
lazy. Use `effectScope()` or an application `RuntimeScope` to own cleanup. The
69-export reactivity surface also includes object/Map/Set proxies, readonly and
shallow variants, refs, watchers, contexts and familiar hook-shaped helpers.
Those helpers do not require React, Vue or another framework.

## Own the application lifecycle

```js
import { createReactiveRuntime } from '@rawnode/reactive/runtime';
const app = createReactiveRuntime({ profile: 'production', assets: { document: null } });
const request = app.scope('request');
const count = app.signal(0, { name: 'count' });
app.effect(() => console.log(count()), { scope: request });
await app.boot();
count.set(1);
await app.nextTick();
await request.close();
await app.close();
```

Runtime-owned named signals are isolated from the compatibility global signal
registry. Pass `{scope}` explicitly for work after `await`; implicit
`withScope` ownership is intended for a single sequential operation and is not
an asynchronous context propagation facility. Prefer a separate runtime for
concurrent SSR requests. Always await `close()`/`dispose()`.

## Choose the public entry

| Entry | Purpose |
| --- | --- |
| `@rawnode/reactive` / `/browser` | Full modern and compatibility facade; default `createReactiveRuntime`. Importable on Node, with retained compatibility globals. |
| `/reactivity` | Fine-grained signals, proxies, refs, effects, watchers, hooks and scopes. |
| `/runtime`, `/lifecycle`, `/scheduler` | Owned services, registries, profiles, cancellation and bounded scheduling. |
| `/server`, `/ssr` | Server facade, request SSR, escaped state and stream helpers. |
| `/mvc`, `/core` | Node-importable Controller, Model, Store, Route, Router, radix routing and MVC utilities. |
| `/mvc/browser` | Complete browser MVC/Engine/View/DevTools surface, with explicit legacy aliases. |
| `/router`, `/router/enterprise` | Route builders, context, transactions, prefetch, guards and enterprise navigation. |
| `/router/legacy`, `/provider`, `/isomorphic/boot` | Historical browser router, optional MVC provider and explicit auto-boot module. |
| `/components` | Enterprise definition/instance/builders plus curated legacy factories/web components. |
| `/component` | Legacy factories/mounts and class-based `ReactiveComponent` registry/action/rendering system. |
| `/directives`, `/rendering` | DOM directives, expression interpreter, DOM/string rendering and morph coordinator. |
| `/compiler`, `/parser` | Native Blade-like compiler, lexer and parser. Templates are trusted application code. |
| `/data`, `/live` | HTTP/interceptors/resources/cache/persistence/offline queues and optional Live transport. |
| `/assets`, `/pages` | Transactional asset ownership, dependency graphs, head management and page definitions. |
| `/hydration` | Manifest boundaries, policy scheduling, event replay and owned hydration. |
| `/isomorphic/server`, `/isomorphic/client` | Injected RawNode View SSR and compiled-bindings hydration bridge. |
| `/security`, `/observability`, `/diagnostics`, `/testing`, `/studio` | Policy primitives, metrics/traces/health, doctors, test fakes and optional inspectors. |
| `/compat`, `/legacy` | Historical aggregate facade. `/compat` adds `installLegacyGlobals`. |

All original reusable directories and direct file imports remain available via
`@rawnode/reactive/<relative-path>.js`. The exact entries above have curated
declarations and native export-name parity checks. Historical deep-file APIs are
retained JavaScript surfaces; their complete exports and import boundaries are
listed in [CAPABILITY-INVENTORY](docs/CAPABILITY-INVENTORY.md). Do not infer that a
DOM-dependent operation is server-safe merely because its module imports on Node.

## Native verification and offline consumption

```sh
npm run check
npm test
npm run build
npm pack --pack-destination /absolute/review/output
node tools/check-package-consumer.js /absolute/review/output/rawnode-reactive-2.1.0.tgz
# Optional preinstalled TypeScript checker; never installed by this package:
npm run check:types
```

`build` validates native ESM, dependencies, exact exports and declaration names,
then writes a deterministic source SHA-256 manifest. It needs no bundler or TypeScript
compiler. `prepack` runs build and tests. `check-package-consumer.js` installs the exact
packed archive via `npm install` into a clean external consumer project, verifies
`MANIFEST.json` byte/SHA-256 parity, executes all exact entrypoints and optionally
runs strict TypeScript consumer checks.

Native browser qualification runs against the packed `@rawnode/reactive` and
`@rawnode/view` archives over local HTTP across Google Chrome (Chromium/V8),
Firefox Developer Edition (Gecko/SpiderMonkey) and Safari (WebKit/JavaScriptCore).
See [production readiness](docs/PRODUCTION-READINESS.md) for full qualification
scope and evidence receipts.

See [ARCHITECTURE](docs/ARCHITECTURE.md), [CONTRACTS](docs/CONTRACTS.md),
[VIEW-INTEROPERABILITY](docs/VIEW-INTEROPERABILITY.md),
[PUBLICATION](docs/PUBLICATION.md), [UPGRADE](UPGRADE.md) and [examples](examples).
