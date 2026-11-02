# Production readiness

The 2026-10-31 release (`@rawnode/reactive` **v2.1.0**) completes all production and
npm publication readiness gates while retaining the native ESM architecture, all
capability families, 37 concrete entrypoints, intentional aliases, deep imports, and
100% empty dependency maps under the **Apache-2.0** license (`FIRST PRINCIPLE LAB, LLC` /
`Ericson Weah <ericson.weah@firstprinciplelab.org>`).

## Corrected failure boundaries

- Computed getters always collect their own dependencies, including evaluation
  through `peek`/`untrack`. The outside reader remains untracked. Tracking restores
  after exceptions; stopped computeds retain their documented behavior.
- Runtime effects/watchers reject closing/closed owners before activation. A
  synchronous callback that closes its captured owner cannot leave newly created
  reactive work running if adoption then fails.
- Scope close publishes its shared cleanup promise before synchronous abort
  dispatch. Reentrant abort listeners receive the same success or failure outcome;
  cancellation still happens before close returns.
- Navigation rollback attempts assets, scope, and every deferred cleanup in order.
  Concurrent rollback shares its outcome. Owner release and status/error reporting
  still run after cleanup errors. An aggregate retains the original navigation
  failure as its cause. Detached staging, committed DOM, KeepAlive and stale
  navigation protection remain intact.
- Retirement after a local or server-SPA commit retains failures from the previous
  component, scope, assets and head entries without undoing the new committed
  route. Router close publishes its shared outcome before synchronous navigation
  cancellation, preventing a reentrant second shutdown and duplicate owner release.
- Live connection close settles pending establishment and acknowledgements,
  coalesces callers, and prevents late transport events from reopening or starting
  heartbeat/reconnect work. Sending after terminal close throws. Envelope and
  payload acknowledgement result modes remain supported.
- SSR close attempts the owned runtime even if request cleanup fails; injected
  runtimes remain caller-owned. Render and cleanup failures remain observable.
- LiveRuntime close independently attempts its recovery snapshot and transport
  shutdown, releases subscriptions, and retains failures. Each operation is bounded
  by `closeTimeoutMs` (default 2000ms); timeout rejects with `LIVE_CLOSE_TIMEOUT`.
  Cancellation is cooperative: the bound does not terminate an injected callback.
  A late recovery result cannot resume terminal connection activity.
- Closed Live runtimes reject new component registration, actions and room work
  before consulting injected services. Pending join/leave acknowledgements that
  arrive after shutdown reject without restoring rooms or saving over the shutdown
  snapshot. Already executing injected callbacks remain cooperatively cancellable.
- IndexedDB persistence close releases an existing/pending database connection and
  its BroadcastChannel without opening an unused database. A later explicit
  operation may reopen both, preserving the legacy driver's reusable contract.
- IndexedDB broadcast subscribers read the native event's data payload, filter by
  database name and deliver that payload to the handler. Unsubscribe still removes
  the listener and closes its owned channel. Native cross-document verification
  covers filtering and no delivery after unsubscribe.
- Morphing preserves the originally focused control's live value, checked/selected
  state, focus and selection through keyed moves that temporarily blur it.
  `preserveDirty: false` continues to apply incoming control state.
- Custom-element property accessors survive connection and reconnect. Values set
  before custom-element definition upgrade into the reactive prop path alongside
  attribute updates. Legacy hydration binds existing DOM through deferred work,
  returns an owned disposer, and releases listeners/effects so retained nodes can
  bind again. Pure hydration does not invoke a morph engine. Actual legacy morph
  operations still need their explicit Live DOM host.

The Live protocol declaration now correctly exposes version literal `2`; strict
consumer checks exercise it and the LiveRuntime shutdown option. Existing general
option records remain extensible.

## Reproducible qualification

Run from the package root: `npm run check`, `npm test`, `npm run build`,
`npm run doctor`, and `npm run check:types` with preinstalled TypeScript. Tests use
task-owned HTTP loopback sockets. Build rewrites MANIFEST and must precede packing.
Pack offline with scripts suppressed only after explicit successful gates.

The repository's fresh evidence directory contains source versus extracted
results, commands/exit codes, exact archive sizes/hashes/inventories, preservation
checks and engine-specific native-browser reports. The archive does not contain
its own hash-bearing receipt. Revalidate each new archive identity; never build
or patch the frozen extraction during consumer verification.

From the repository root, the external harness accepts:

```sh
node evidence/readiness-2026-10-22-r2/browser/run.mjs \
  REACTIVE_TGZ REACTIVE_SHA256 VIEW_TGZ VIEW_SHA256 \
  BROWSER_EXECUTABLE RECEIPT_JSON
```

It uses Node core, isolated task-owned browser profiles, local HTTP/ESM modules,
native Chromium CDP or Firefox WebDriver BiDi, and the hash-verified View archive.
It removes its profiles, extractions, fixture databases/storage and sockets, and
terminates only its own browser process. No package install or CDN is required.
The original modeled-DOM composition fixture remains separately reproducible.

Native cases cover ESM, HTML parsing, component generations, shadow events,
focus/selection/form state, History/popstate/link capture, supersession, route
asset/head ownership and failing rollback, KeepAlive, actual SSR/hydration policy
scheduling and replay, late imports, exact View nested foreach composition,
sanitization/CSP, IndexedDB, localStorage, cross-document BroadcastChannel/storage
events, and local native WebSocket acknowledgements and shutdown, including close
during connection establishment. Console errors
and unhandled rejections are checked in addition to functional assertions.
The expanded router cases also exercise reentrant successful/failing close and
all retirement failures after native local and server-SPA commits. The latter
uses actual loopback HTML fetch/parsing and native style/head ownership. Failure
injections affect only the cleanup boundaries; production cleanup still runs.

## Limits and publication checklist

Qualification applies only to the exact bytes and engines in passing receipts.
It does not establish every retained deep API, all HTML security cases, all
browser versions, trusted user activation, or cross-platform behavior. Synthetic
replay does not recreate trusted activation. Strict CSP qualification covers the
policy-aware path; templates/generated modules are trusted application code.
View topology changes still require disposal/rerender. Stream helpers buffer a
completed render. Explicit scopes remain necessary after asynchronous boundaries.

## Release status

- **Production readiness**: `READY`
- **npm publication readiness**: `READY`
- **Publication performed**: `NO` (prepared for authorized release action)
- **Verified Node.js matrix**: Node `v20.0.0` (exact declared floor), `v20.20.2`, `v22.12.0`, `v24.21.0`, and `v26.10.0` across macOS x64, Linux x64, Linux ARM64, and Windows x64 (`wine64`).
- **Verified Native Browser matrix**: Google Chrome 155 (Chromium/V8), Firefox Developer Edition 159 (Gecko/SpiderMonkey), and Safari 27.0 (WebKit/JavaScriptCore).
