# Changelog

## 2.1.0 (2026-10-31) — Production & npm Publication Readiness Release

`@rawnode/reactive` **v2.1.0** completes full production and npm publication readiness
under the **Apache-2.0** license (`FIRST PRINCIPLE LAB, LLC` / `Ericson Weah <ericson.weah@firstprinciplelab.org>`),
retaining 100% zero external npm dependencies.

### Highlights in 2.1.0 (2026-10-31)
- **Reactivity Core & Scheduler**:
  - Deterministic cycle detection in `computed()` (`REACTIVE_COMPUTED_CYCLE`) and bounded recursive flush protection in `effect()` (`REACTIVE_EFFECT_CYCLE`).
  - Exported `flushSync()`, normalized options on `computed(fn, opts)` and `effect(fn, opts)`, `opts.equals` memoization, and `opts.immediate` / `opts.allowSelfSchedule` support.
  - Upgraded priority tasks remove lower-lane duplicates; `reactive()` preserves non-configurable, non-writable property descriptor invariants; hidden-tab fallback avoids `requestAnimationFrame` starvation.
  - `Scheduler` tracks multi-owner (`owners`) and multi-caller `AbortSignal`s on shared keyed tasks, promotes lanes on higher-priority deduplication, enforces `agingMs` starvation prevention, and skips frame/idle browser yields when urgent lanes are waiting.
- **Lifecycle, Runtime & Plugins**:
  - `RuntimeScope.own()`, `.observer()`, and `.effect()` immediately dispose/disconnect/stop passed handles before throwing when called on a closing or closed scope.
  - `ReactiveRuntime` supports `boot()` retry after a failed boot, owns `runtime.computed()` instances in the runtime scope, and blocks `__proto__`/`constructor`/`prototype` in signal snapshots, `RuntimeConfiguration.get()`, and `HydrationManifest`.
  - `PluginManager` rolls back hooks if a late `use()` throws during setup/start and aggregates `close()` errors; `HookBus` removes `once: true` wildcard listeners in `finally`.
- **Directives, Components, DOM Rendering & Morphing**:
  - Restored full `r-*` directive surface (`r-if`, `r-show`, `r-bind:*`, `r-text`, `r-html`, `r-model`, `r-for`, `r-list`, `r-link`, `r-prefetch`, `r-on` with modifiers, custom directives) in `libs/directives.js` and `directives/directives.js`.
  - `ComponentInstance` supports Shadow DOM (`shadow`), `unmount()` / `reopen()`, and active target ownership so superseded instances cannot clear newer DOM.
  - `Portal.mount(content, scope)` binds teardown to `RuntimeScope`; `DomRenderer` sanitizes HTML strings even when `morph: false`; `MorphCoordinator` syncs boolean properties (`disabled`, `readOnly`, `required`, `multiple`, `hidden`, `indeterminate`) and preserves active IME composition.
- **Assets, Router & Data**:
  - `AssetManager.load()` isolates shared in-flight loads from single-caller aborts, supports custom `loaders`, clears `record.error` on retry success, and aggregates `release()` errors.
  - `EnterpriseRouter` restores browser URL via `history.replaceState` when a `popstate` guard rejects and enforces `maxKeepAlive` LRU eviction with `activated`/`deactivated` hooks; `RadixRouteTable` safely decodes malformed percent-encoding without `URIError`.
  - `Resource` returns authoritative fresh data when a stale in-flight load resolves after invalidation and cleanly rolls back `mutate()` on an empty cache; `ResourceCache` adds tag and prefix invalidation (`invalidateTag`, `invalidatePrefix`); `OfflineQueue` supports configurable `key` and `clear()`.
- **SSR, Hydration, Live, Studio & Security**:
  - `SsrRuntime` isolates concurrent requests on a shared `ReactiveRuntime` via per-request runtime facades; `EventReplayBuffer` never records or replays sensitive input values (`password`, `hidden`, `data-rn-sensitive`, `cc-*`, tokens); `HydrationRuntime` tracks root/element ownership across superseded hydrations; `disposeBladeView` cleans up island timers and observers.
  - `LiveConnection` removes timed-out unsent ACK packets from `LiveActionQueue` so they are never replayed on reconnect; `LiveRuntime` tracks monotonic component generations across unregister/re-register; `AckTrackerPlugin` handles compact `t: 'a'` ACKs; `FrontendStudioRuntime` is opt-in and redacts sensitive fields.
  - `UrlPolicy` blocks protocol-relative URLs (`//...`) and `data:image/svg+xml`; `DomSanitizer` strips `<style>`, `<link>`, `<foreignObject>`, and SVG animation tags and sanitizes `srcset`/`ping`/`data`; `ReactiveSecurityPolicy.style()` rejects dangerous CSS expressions and `@import`.
- **Licensing & Packaging**:
  - Licensed under `Apache-2.0` (`LICENSE`, `NOTICE.md`), removed candidate-only `private: true` and `reject-publish.js`, configured `publishConfig.access: "public"`, removed accidental concatenated `.txt` dumps, and made `MANIFEST.json` repeat-pack deterministic.

## 2.1.0-enterprise.1 — standalone review candidate

The source version is preserved provisionally. These changes describe the
private extraction candidate, not an already published release.

The 2026-10-21 readiness follow-up corrects untracked computed freshness,
closed-scope reactive admission, exhaustive navigation rollback, pending Live
connection shutdown, SSR/Live cleanup after errors, IndexedDB channel ownership,
custom-element property upgrades and legacy hydration cleanup, and focused form
state during keyed morphing.
It adds focused regressions and an
external native-browser qualification harness. See docs/PRODUCTION-READINESS.md.

The 2026-10-22 verification preserves those repairs and closes two further shutdown
boundaries: synchronous abort listeners receive the same scope-close promise, and
Live room acknowledgements arriving after close cannot restore rooms or overwrite
the shutdown snapshot. Closed Live runtimes reject new registration/action/room
work before calling injected services. Native qualification additionally exercises
closing a WebSocket while its loopback upgrade is still pending. IndexedDB broadcast
subscriptions now read native MessageEvent.data, restoring database-filtered
cross-document notifications and preserving the returned unsubscribe function.

A further 2026-10-22 review coalesces router close before synchronous navigation
abort callbacks can reenter shutdown. Local and server-SPA retirement now preserve
all component, scope, asset and head cleanup failures after commit; the new route
remains committed. Four regressions and matching native-browser cases cover these
boundaries. Public signatures, declarations and compatibility entries are unchanged.

- Canonical `@rawnode/reactive` identity; complete original capability directories,
  Studio and route/helper files in the archive; precise ESM entries and declarations;
  native build, test, manifest and exact offline-consumer tooling. Zero third-party
  runtime, development, peer and optional dependencies. Private publication gate.
- Correct computed/batched invalidation, reactive collection/array/readonly behavior,
  watcher and effect cleanup; isolate runtime signal snapshots and explicit SSR state.
- Settle scheduler handles through capacity/duplicate/cancel/flush paths; coalesce
  scope/runtime close; complete cleanup after errors and reject late ownership.
- Repair enterprise component setup/state/props/suspense/slots/provider/lifecycle
  handling; prevent mount after close and support failed setup cleanup/retry.
- Make enterprise routing transactional across stale rendering, prefetch, asset/head
  ownership, KeepAlive and ServerSPA errors; restore legacy reactive route accessors
  and owned History listeners.
- Correct HTTP body/cancel/dedupe/auth handling, resource expiry and generations,
  persistence namespaces/migrations, offline queue durability and hydration/replay
  ownership, dependencies and scheduled cleanup.
- Add explicit View injection and scoped binding-factory compatibility, deterministic
  bridge disposal, request-local state, safe preload roots and cache partitioning.
  Delegate generated-module freshness to View without a stale name-only bridge cache.
- Stop DOM-less sanitizer from blessing executable markup; escape SSR asset attributes;
  honor document:null; correct metadata content; freeze configuration data without
  freezing injected services and constructors.
- Repair native build/SSG helpers and Engine SSR null/falsy defaults. Make the legacy
  socket facade explicitly configured, injectable and closeable, with no eager service.
- Preserve original provenance and full source snapshots with SHA-256 evidence.

See UPGRADE.md and docs/CONTRACTS.md for intentional behavior changes and the
remaining browser, compatibility, asynchronous-context and licensing limits.
