
'use strict';

import test from 'node:test';
import assert from 'node:assert/strict';
import { LiveConnection, createLiveEnvelope } from '../../index.js';

class FakeWebSocket {
  static instances = [];
  constructor(url, protocols) {
    this.url = url;
    this.protocols = protocols;
    this.readyState = 0;
    this.sent = [];
    this.listeners = new Map();
    FakeWebSocket.instances.push(this);
    queueMicrotask(() => {
      this.readyState = 1;
      this.emit('open', {});
    });
  }
  addEventListener(type, listener, options = {}) {
    let list = this.listeners.get(type);
    if (!list) this.listeners.set(type, list = []);
    list.push({ listener, once: options.once === true });
  }
  send(value) { this.sent.push(value); }
  close(code = 1000, reason = '') {
    if (this.readyState === 3) return;
    this.readyState = 3;
    this.emit('close', { code, reason });
  }
  message(value) { this.emit('message', { data: value }); }
  emit(type, event) {
    const list = [...(this.listeners.get(type) || [])];
    for (const entry of list) {
      entry.listener(event);
      if (entry.once) this.listeners.set(type, (this.listeners.get(type) || []).filter((item) => item !== entry));
    }
  }
}

test('legacy Live acknowledgements resolve to the complete envelope', async () => {
  const connection = new LiveConnection({
    url: 'ws://rawnode.local/live',
    WebSocket: FakeWebSocket,
    heartbeat: false,
    reconnect: false,
  });
  await connection.connect();
  const socket = FakeWebSocket.instances.at(-1);
  const resultPromise = connection.send('action', { action: 'save' }, { ack: true });
  const request = JSON.parse(socket.sent.at(-1));
  assert.equal(request.ackId, request.id);

  const acknowledgement = createLiveEnvelope('ack', { ok: true }, { ackId: request.id });
  socket.message(JSON.stringify(acknowledgement));
  const result = await resultPromise;
  assert.equal(result.type, 'ack');
  assert.deepEqual(result.payload, { ok: true });
  await connection.close();
});

test('enterprise Live acknowledgements resolve to payloads and stale packets are rejected', async () => {
  const connection = new LiveConnection({
    url: 'ws://rawnode.local/live',
    WebSocket: FakeWebSocket,
    heartbeat: false,
    reconnect: false,
    enterprise: true,
  });
  await connection.connect();
  const socket = FakeWebSocket.instances.at(-1);
  const resultPromise = connection.action('counter', 'increment', [], { ack: true });
  const request = JSON.parse(socket.sent.at(-1));
  socket.message(JSON.stringify(createLiveEnvelope('ack', { ok: true, count: 2 }, { ackId: request.id })));
  assert.deepEqual(await resultPromise, { ok: true, count: 2 });

  let delivered = 0;
  let stale = 0;
  connection.on('patch', () => { delivered++; });
  connection.on('stale', () => { stale++; });
  socket.message(JSON.stringify(createLiveEnvelope('patch', { html: '<b>2</b>' }, { componentId: 'counter', sequence: 2 })));
  socket.message(JSON.stringify(createLiveEnvelope('patch', { html: '<b>1</b>' }, { componentId: 'counter', sequence: 1 })));
  assert.equal(delivered, 1);
  assert.equal(stale, 1);
  await connection.close();
});
