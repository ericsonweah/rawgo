# Native build, static generation, and retained socket entry

The modern package runs as native ES modules without a bundler. The optional helper at `scripts/build.js` emits the separate historical renderer bundle, whose API includes `createSignal`, `createRouter`, `html`, and `renderToString`. It copies the retained self-contained `renderer/view.js` source deterministically; it does not reduce or replace the modern package surface.

```js
import { build } from '@rawnode/reactive/scripts/build.js';
const result = await build({ root: process.cwd(), outDir: 'build/legacy' });
console.log(result.outputFile, result.sha256);
```

The CLI is `node node_modules/@rawnode/reactive/scripts/build.js --root PROJECT --out build/legacy`. Output contains `rawnode.js` and, when absent, a private `package.json` declaring ESM. A preexisting output package must declare `"type":"module"`. Source is never rewritten. Importing the helper does not write files.

## Static generation

Supply an explicit route object or `Map`, a shell, and an output directory. The historical empty array manifest remains accepted as an empty site; populated arrays are rejected. Rendering is awaited and may return a string or an object with an `html` string, allowing the modern SSR renderer to be injected.

```js
import { generate } from '@rawnode/reactive/scripts/generate.js';
import { renderToString } from '@rawnode/reactive/server';

const result = await generate({
  routes: { '/': () => '<h1>Home</h1>', '/docs/start': () => '<p>Start</p>' },
  template: '<!doctype html><html><body><div id="app"></div></body></html>',
  outDir: 'build/site',
  render: (app) => renderToString(app),
});
```

`/` writes `index.html`, `/about` writes `about.html`, and `/docs/start` writes `docs/start.html`. The historical `404` key is skipped. The default marker is `<div id="app"></div>`; its first occurrence is replaced with the same app container containing rendered HTML. A custom `marker` selects another insertion marker but retains this app-container wrapper.

All routes and output collisions are validated before rendering. All routes are rendered before output files are written. Traversal segments, encoded separators, queries, hashes, and control characters are rejected. Writes replace each output atomically, but a multi-file filesystem failure can still leave a partially written site. Use a new task-owned output directory and promote it after success when deployment requires a whole-directory transaction. Templates and route functions are trusted application code; this helper is not an HTML sanitizer or a JavaScript sandbox.

```sh
node node_modules/@rawnode/reactive/scripts/generate.js \
  --root PROJECT --routes routes.mjs --template index.html --out build/site
```

The routes module exports `routes` or a default object/Map. It may export `render(component, pathname)` for custom SSR. The CLI does not choose an application or connect to any service. The returned result lists output paths, byte counts, and SHA-256 hashes. Importing the helper does not generate a site.

## Socket compatibility without implicit service connections

`libs/socket.js` retains the `socket` and `io` facades. Importing them creates no WebSocket and assumes no endpoint. Configure them explicitly:

```js
import { configureSocket, socket, io, closeSocket } from '@rawnode/reactive/libs/socket.js';

const off = socket.on('notice', (data) => console.log(data));
configureSocket({ url: 'wss://your-application.example/socket', WebSocket });
io.join('updates');
io.emit('updates', 'refresh', { since: 0 });

// Application teardown:
off();
closeSocket();
```

Listeners registered before configuration are attached to the configured transport. Reconfiguration preserves facade listeners and closes the replaced client. `closeSocket()` closes the transport and clears facade listeners. Sending before configuration throws `SOCKET_NOT_CONFIGURED`. URL validation/construction belongs to the supplied native transport; there is no localhost default.

For isolated instances, import `createWSClient` from `libs/ws/client.js`. It returns `{ core, connect, close, flush, usePlugin, socket, state, snapshot }`. `autoConnect:false` constructs only the client; `connect()` constructs the transport. Inject either a `WebSocket` constructor or `createWebSocket(url, protocols)`. Native browser WebSocket is the fallback only when the factory is explicitly invoked and no injection is supplied. An optional `signal` owns teardown.

`core.on(event, callback)` returns a disposer; `core.off` removes a listener. `core.emit(event, data)` returns whether the packet was accepted. `core.emit(event, data, true)` returns an acknowledgment promise. The acknowledgment is registered before sending, allowing immediate injected delivery. Close rejects pending acknowledgments with `SOCKET_CLOSED`, cancels reconnection and acknowledgment timers, detaches transport callbacks, and clears queued work. Timed-out unsent requests are removed from the queue.

Defaults are 1,000 queued packets, 1 MiB queued bytes, 1 MiB per message, 1,024 pending acknowledgments, 1,500 ms acknowledgment timeout, and 3,000 ms reconnection delay. Configure `maxQueuedPackets`, `maxQueuedBytes`, `maxMessageBytes`, `maxPendingAcks`, `ackTimeoutMs`, and `reconnectDelayMs` explicitly as needed. `offline:false` declines sends until open; `reconnect:false` disables reconnection. Queue overflow throws `SOCKET_QUEUE_FULL`; acknowledgment capacity rejects with `SOCKET_ACK_CAPACITY`. Applications must observe acknowledgment promises. Injected `timers` supports deterministic tests without real waits.

The primary factory sends verbose `{ event, data }` packets. `protocol:'compact'` uses `{ t:'e', n, d, id }`; the historical `createWSClientasdfdsaf` export remains as a compact-protocol alias. Receive accepts array packets, verbose packets, compact packets, and acknowledgments. Falsy payloads remain intact. QoS plugins retain `onSend`, `onAck`, `onTimeout`, and optional `setReady` hooks.

`live:true` retains Live integration. An injected `applyPatch` executes the patch directly; otherwise the client emits `live:patch` to the supplied `liveBus` or the retained singleton for an explicitly started Live runtime to consume. It never performs both patch routes. Native browser execution is required to verify real WebSocket events and DOM patches; the package regressions use injected transports and timers and do not claim browser validation.
