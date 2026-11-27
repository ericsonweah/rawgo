import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createWSClient, createWSClientasdfdsaf } from '../../libs/ws/client.js';
import { OfflinePlugin } from '../../libs/ws/plugins/OfflinePlugin.js';
import { configureSocket, closeSocket, getSocketClient, socket, io } from '../../libs/socket.js';

function harness() {
  const sockets = [];
  const pending = new Map();
  let sequence = 0;
  const timers = { setTimeout(callback) { const id = ++sequence; pending.set(id, callback); return id; }, clearTimeout(id) { pending.delete(id); } };
  const createWebSocket = (url) => {
    const transport = {
      url, readyState: 0, sent: [], closes: 0,
      send(value) { this.sent.push(JSON.parse(value)); this.onSend?.(JSON.parse(value)); },
      close() { this.closes++; this.readyState = 3; this.onclose?.({}); },
      open() { this.readyState = 1; this.onopen?.({}); },
      receive(value) { this.onmessage?.({ data: JSON.stringify(value) }); },
      disconnected() { this.readyState = 3; this.onclose?.({}); },
    };
    sockets.push(transport);
    return transport;
  };
  return { sockets, pending, timers, createWebSocket, url: 'ws://fixture.invalid' };
}

test('importing compatibility socket facade never constructs a global WebSocket', () => {
  const moduleUrl = new URL('../../libs/socket.js', import.meta.url).href;
  const source = `let calls=0; globalThis.WebSocket=class { constructor() { calls++; throw new Error('network forbidden'); } }; await import(${JSON.stringify(moduleUrl)}); if(calls!==0) throw new Error('eager connection');`;
  const result = spawnSync(process.execPath, ['--input-type=module', '-e', source], { encoding: 'utf8', timeout: 3000 });
  assert.equal(result.status, 0, result.stderr);
});

test('verbose and array frames preserve falsy payloads; factory returns owned close handle', () => {
  const fixture = harness();
  const client = createWSClient(fixture);
  const seen = [];
  const stop = client.core.on('value', (value) => seen.push(value));
  fixture.sockets[0].open();
  fixture.sockets[0].receive({ event: 'value', data: false });
  fixture.sockets[0].receive(['value', 0]);
  fixture.sockets[0].receive({ event: 'value', data: null });
  assert.deepEqual(seen, [false, 0, null]);
  stop();
  fixture.sockets[0].receive(['value', 'removed']);
  assert.equal(seen.length, 3);
  client.close();
  assert.equal(fixture.sockets[0].closes, 1);
  assert.equal(fixture.pending.size, 0);
  assert.equal(client.snapshot().closed, true);
});

test('offline queue is bounded and close cancels scheduled reconnects and late events', () => {
  const fixture = harness();
  const client = createWSClient({ ...fixture, autoConnect: false, maxQueuedPackets: 1 });
  client.core.emit('first', 1);
  assert.throws(() => client.core.emit('second', 2), { code: 'SOCKET_QUEUE_FULL' });
  client.connect();
  fixture.sockets[0].open();
  assert.deepEqual(fixture.sockets[0].sent, [{ event: 'first', data: 1 }]);
  const staleClose = fixture.sockets[0].onclose;
  fixture.sockets[0].disconnected();
  assert.equal(fixture.pending.size, 1);
  const scheduled = [...fixture.pending.values()][0];
  client.close();
  staleClose({});
  scheduled();
  assert.equal(fixture.pending.size, 0);
  assert.equal(fixture.sockets.length, 1);
  assert.throws(() => client.connect(), { code: 'SOCKET_CLOSED' });
  assert.throws(() => client.core.emit('late', null), { code: 'SOCKET_CLOSED' });
});

test('ACKs are registered before synchronous delivery and preserve null values', async () => {
  const fixture = harness();
  const client = createWSClientasdfdsaf(fixture);
  const transport = fixture.sockets[0];
  transport.open();
  transport.onSend = (packet) => client.core.receive({ t: 'a', id: packet.id, d: null });
  assert.equal(await client.core.emit('save', { id: 1 }, true), null);
  assert.equal(client.snapshot().pendingAcks, 0);
  assert.equal(fixture.pending.size, 0);
  assert.equal(transport.sent[0].t, 'e');
  client.close();
});

test('ACK timeout removes unsent queued work; close rejects pending requests', async () => {
  const fixture = harness();
  const client = createWSClient({ ...fixture, autoConnect: false });
  const timedOut = client.core.emit('save', 1, true);
  const timeout = [...fixture.pending.values()][0];
  const rejected = assert.rejects(timedOut, { code: 'SOCKET_ACK_TIMEOUT' });
  timeout();
  await rejected;
  assert.equal(client.snapshot().queuedPackets, 0);
  client.connect();
  fixture.sockets[0].open();
  assert.equal(fixture.sockets[0].sent.length, 0);
  const pending = assert.rejects(client.core.emit('save', 2, true), { code: 'SOCKET_CLOSED' });
  client.close();
  await pending;
  assert.equal(fixture.pending.size, 0);
});

test('QoS, offline plugin and injected Live patch seam survive the compact factory', () => {
  const fixture = harness();
  let sends = 0;
  const patches = [];
  const events = [];
  const client = createWSClientasdfdsaf({ ...fixture, live: true, applyPatch: (patch) => patches.push(patch), liveBus: { emit: (event) => events.push(event) }, qos: [new OfflinePlugin(), { onSend() { sends++; } }] });
  client.core.emit('queued', 1);
  fixture.sockets[0].open();
  assert.equal(sends, 1);
  assert.equal(fixture.sockets[0].sent.length, 1);
  fixture.sockets[0].receive({ t: 'e', n: 'dom:patch', d: { html: '<p>fixture</p>' } });
  assert.deepEqual(patches, [{ html: '<p>fixture</p>' }]);
  assert.equal(events.includes('live:patch'), false);
  client.close();
});

test('lazy socket/io facade retains subscriptions and closes replaced configured transports', () => {
  closeSocket();
  assert.throws(() => io.join('channel'), { code: 'SOCKET_NOT_CONFIGURED' });
  const first = harness();
  const second = harness();
  const seen = [];
  const off = io.on('value', (value) => seen.push(value));
  configureSocket(first);
  first.sockets[0].open();
  io.join('room');
  assert.deepEqual(first.sockets[0].sent[0], { event: 'channel:subscribe', data: { name: 'room' } });
  configureSocket(second);
  assert.equal(first.sockets[0].closes, 1);
  second.sockets[0].open();
  second.sockets[0].receive(['value', 3]);
  assert.deepEqual(seen, [3]);
  off();
  closeSocket();
  assert.equal(getSocketClient(), null);
  assert.equal(socket.snapshot().state, 'unconfigured');
});

test('already aborted client creates no transport and malformed factory failures clean up', () => {
  const fixture = harness();
  const controller = new AbortController();
  controller.abort();
  const client = createWSClient({ ...fixture, signal: controller.signal });
  assert.equal(fixture.sockets.length, 0);
  assert.equal(client.state, 'closed');
  assert.throws(() => createWSClient({ url: fixture.url, createWebSocket: () => ({}) }), /send\(\) and close\(\)/);
});

test('pending acknowledgment capacity is bounded even while the transport is open', async () => {
  const fixture = harness();
  const client = createWSClient({ ...fixture, maxPendingAcks: 1 });
  fixture.sockets[0].open();
  const first = assert.rejects(client.core.emit('one', 1, true), { code: 'SOCKET_CLOSED' });
  await assert.rejects(client.core.emit('two', 2, true), { code: 'SOCKET_ACK_CAPACITY' });
  client.close();
  await first;
  assert.equal(fixture.pending.size, 0);
});
