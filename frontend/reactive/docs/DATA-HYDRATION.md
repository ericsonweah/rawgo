# Data and hydration contracts

Import server-safe data classes from `@rawnode/reactive/data`, and hydration primitives from `@rawnode/reactive/hydration`. Both modules can be imported without a DOM. Creating a `HydrationRuntime` without a root is inert; binding events, querying elements and replaying events require a DOM root. Tests with small DOM-shaped targets establish lifecycle logic, not browser rendering compatibility.

## HTTP ownership, cancellation and isolation

`HttpClient` accepts an absolute base URL and optional injected `fetch`. Browser-relative requests use `document.baseURI`; in Node, supply an absolute base URL. `get`, `head`, `post`, `put`, `patch`, `delete` and `request` share the same interceptor and error contracts. Native request bodies (`FormData`, `Blob`, buffers, typed arrays, `URLSearchParams`, streams and strings) pass through. Plain objects are JSON encoded. A stream upload uses `duplex: 'half'` where the native fetch implementation requires it.

```js
import { HttpClient } from '@rawnode/reactive/data';
const client = new HttpClient('https://api.example.test/', { timeoutMs: 5000 });
try {
  const response = await client.get('items');
  const items = await response.json();
} finally {
  client.close();
}
```

The default return value is a native `Response`; its body belongs to the caller. `parse` supports `json`, `text`, `blob`, `arrayBuffer`, `formData`, `stream`, or an async parser function. For parsed responses, the request timeout covers parsing. For raw responses and streams, it ends when headers are returned; the caller is responsible for completing or canceling body consumption. Caller, scope and client cancellation remain connected to the body. `close()` is idempotent, aborts outstanding requests/bodies and rejects new requests. When `AbortSignal.any` is absent, composed raw-body signal listeners are retained until the client closes.

GET/HEAD deduplication includes normalized headers, parser mode, credentials, fetch options, timeout and retry policy. Request interceptors run before identity is computed. Every raw-response consumer receives an independently readable body. Requests with caller cancellation, custom parser functions or `parse: 'stream'` run independently. `dedupe: false` disables sharing. An explicit `dedupeKey` opts body-bearing requests into sharing; only use it when those calls intentionally represent the same operation.

HTTP failures use `HttpError` with `code`, `status`, `request`, `response`, `body` and `retryable`. Principal codes are `HTTP_STATUS_ERROR`, `HTTP_NETWORK_ERROR`, `HTTP_ABORTED`, `HTTP_TIMEOUT`, `HTTP_CLIENT_CLOSED` and `HTTP_FETCH_UNAVAILABLE`. By default only configured idempotent methods retry. `idempotencyKey` adds the matching request header and permits retry of other methods. Streaming uploads are not automatically retried. Retry-After supports delta seconds and HTTP dates; cancellation interrupts retry delays.

## Resources and cache deadlines

`ResourceCache` is an LRU cache bounded by items and estimated bytes. Normal `get` drops expired entries; `{ allowStale: true }` reads them explicitly. `dehydrate`/`hydrate` preserve absolute creation, update, stale and expiry timestamps. Expired serialized data never becomes permanent data.

`Resource` exposes `data`, `error`, `status`, `updatedAt`, `isIdle`, `isLoading`, `isRefreshing` and `isStale`, plus `load`, `refresh`, `prefetch`, `mutate`, `invalidate`, `cancel`, `hydrate`, `dehydrate` and `close`. TTL controls expiry; `staleMs` triggers stale-while-revalidate before expiry. Serving an expired value requires explicit `allowStale: true`, which also starts a refresh. Timers update the stale signal and are released by `close()`; Node timers are unreferenced.

The loader receives `{ signal, resource, previous, ...options }`. Caller signals are composed with resource/scope cancellation and cannot replace the resource's internal signal. Cancellation and supersession settle `load()` with the current data (possibly `undefined`) and prevent late commits. `invalidate` cancels pending work before clearing the cache. Mutations use generations so an older commit or rollback cannot overwrite a newer mutation. Closing cancels work and prohibits new loads, mutations, hydration and invalidation. Erroring loaders reject and set `status: 'error'`; canceled work is not reported as a loader error.

## Persistence and offline delivery

`MemoryPersistenceDriver`, `LocalStorageDriver` and `PersistenceManager` support explicit driver injection. The manager chooses memory when browser storage is unavailable; explicit `LocalStorageDriver` construction throws when storage is unavailable instead of silently dropping writes. Local storage accepts JSON-serializable values. Drivers may implement synchronous or async operations.

Namespaces are nonempty strings without `:`. Keys remain `<namespace>:<key>` for compatibility; `__version` is reserved for migration state. `initialize()` runs once concurrently, records each completed migration separately, can retry a failed later migration and rejects schema downgrades. Migrations should still be idempotent because a crash may occur between the migration and recording its version. `clear()` only deletes keys in this namespace. A custom driver must expose `keys(prefix)` and `delete(key)` for namespace-safe clearing; the manager never substitutes a global `clear()` call. A manager closes only a driver it created. Injected drivers remain caller-owned, so sharing one driver between namespaces does not make one manager's shutdown erase the others.

`OfflineQueue` stores JSON-serializable payload snapshots, has item/byte limits, supports reject/drop-oldest overflow, explicit IDs and idempotency keys, restoration, retries and dead letters. Restoration validates records and recomputes bytes; it rejects an over-capacity stored queue. Enqueue commits persistence before publishing the in-memory change. Concurrent mutations are serialized, concurrent flush calls share one operation, and an active delivery cannot be evicted by drop-oldest.

```js
import { OfflineQueue, PersistenceManager } from '@rawnode/reactive/data';
const persistence = new PersistenceManager({ namespace: 'checkout' });
await persistence.initialize();
const queue = new OfflineQueue({ persistence, maxItems: 100 });
await queue.restore();
await queue.enqueue({ action: 'save-draft', value: 'example' }, { idempotencyKey: 'draft-42' });
await queue.flush(async (payload, { signal, idempotencyKey }) => {
  // Deliver through an application-owned transport that honors the key and signal.
});
```

Delivery is **at least once**. If delivery succeeds but durable acknowledgement fails, `flush()` rejects and retains the item for retry. Use the supplied idempotency key to make retry safe. Storage errors never count as handler failures or discard the next item. Handler failures persist the attempt count; reaching `maxAttempts` invokes the optional dead-letter handler and removes that item after persistence succeeds. Without a dead-letter handler, reaching the limit discards that item. A failed dead-letter callback retains the item. Cancellation does not consume a delivery attempt; injected handlers must observe their signal for prompt cancellation while executing.

`OptimisticMutation` provides apply/commit/rollback sequencing. `CrossTabBus` provides BroadcastChannel delivery where available, with a browser storage-event fallback; applications own its lifetime and must call `close()` (including in Node, where BroadcastChannel can keep the process alive).

## Hydration boundaries and event replay

`HydrationManifest` records IDs, selectors, module/component references, props/state, dependencies, build IDs and policies. `start()` validates dependencies and optional build-ID compatibility before scheduling. Cycles and unknown dependencies fail before partial startup. Policies include immediate, idle, visible, interaction, media, manual and never. Manual/never boundaries are not automatically scheduled; an explicit `hydrate(id)` remains available.

Concurrent `hydrate(id)` calls share one mount operation. A module may export `hydrate`, `mount`, `default.hydrate`, `default.mount`, or a default mount function. The call receives `(element, { props, state, runtime, boundary, signal })`. The runtime uses an injected `runtime.security.imports.import` when provided; standalone dynamic import is the fallback. A declared module/component with no callable entry point fails and is not marked hydrated. Dependencies finish first. Strict-profile explicit hydration rejects errors; other profiles return `false`, emit `hydrationError` and record `data-rn-hydration-error`.

A mount may return a cleanup function or an object with `close()`/`unmount()`. `close()` immediately cancels pending timers, observers, interaction/media listeners and the runtime signal, and returns a promise for known mounted cleanups. It is idempotent. An import completing after close never mounts. An already executing mount must observe its signal; if it later returns cleanup, that cleanup runs without marking the boundary hydrated. Dynamic JavaScript imports themselves are not abortable. Await `close()` when cleanup failures matter; it rejects an `AggregateError` for those failures.

`EventReplayBuffer` captures pending boundaries with `data-rn-hydrate`. It retains input/checked values and keyboard/mouse fields, resolves targets without interpolating IDs/names into CSS, prevents replay recapture, and attaches listeners once. Click/submit defaults are prevented until replay by default; set `preventDefault: false` to opt out. Replay events are synthetic and cannot recreate trusted user activation. Missing targets are skipped. Replay failures emit `replayError` without remounting an already hydrated boundary. Close releases listeners and queued events.
