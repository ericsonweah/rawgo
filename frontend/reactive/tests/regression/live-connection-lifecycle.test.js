import test from 'node:test';
import assert from 'node:assert/strict';
import { LiveConnection } from '../../live/LiveConnection.js';
import { createLiveEnvelope } from '../../live/LiveProtocol.js';

class ControlledSocket {
  static latest;
  constructor() {
    ControlledSocket.latest = this;
    this.readyState = 0;
    this.listeners = new Map();
    this.sent = [];
    this.closeCalls = 0;
  }
  addEventListener(type, listener, options = {}) {
    const list = this.listeners.get(type) || [];
    list.push({ listener, once: options.once === true });
    this.listeners.set(type, list);
  }
  removeEventListener(type, listener) {
    this.listeners.set(type, (this.listeners.get(type) || []).filter((entry) => entry.listener !== listener));
  }
  emit(type, event = {}) {
    for (const record of [...(this.listeners.get(type) || [])]) {
      if (record.once) this.removeEventListener(type, record.listener);
      record.listener(event);
    }
  }
  open() { this.readyState = 1; this.emit('open'); }
  send(value) { this.sent.push(value); this.onSend?.(JSON.parse(value)); }
  close(code = 1000, reason = '') {
    this.closeCalls++;
    this.readyState = 2;
    this.closeEvent = { code, reason };
    if (this.closeError) throw this.closeError;
  }
  finishClose() { this.readyState = 3; this.emit('close', this.closeEvent || { code: 1006 }); }
  message(packet) { this.emit('message', { data: JSON.stringify(packet) }); }
  get listenerCount() { return [...this.listeners.values()].reduce((total, list) => total + list.length, 0); }
}

function fixture(options = {}) {
  return new LiveConnection({ url: 'ws://127.0.0.1/fixture', WebSocket: ControlledSocket, heartbeat: false, reconnect: false, ...options });
}

async function within(promise, timeoutMs = 100) {
  let timer;
  try {
    return await Promise.race([
      promise,
      new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(`Fixture did not settle in ${timeoutMs}ms.`)), timeoutMs); }),
    ]);
  } finally { clearTimeout(timer); }
}

function observe(promise) { return promise.then((value) => ({ value }), (error) => ({ error })); }

test('Live close settles a pending connect and coalesces concurrent shutdown', async () => {
  const connection = fixture();
  const connecting = connection.connect();
  const result = observe(connecting);
  const socket = ControlledSocket.latest;
  let closeFinished = false;
  const closing = connection.close();
  void closing.then(() => { closeFinished = true; });
  try {
    assert.equal(connection.close(), closing);
    assert.match((await within(result)).error.message, /closed/i);
    assert.equal(closeFinished, false, 'Concurrent close must wait for the same transport completion.');
    assert.equal(socket.closeCalls, 1);
    assert.throws(() => connection.send('after-close'), /closed/i);
    socket.finishClose();
    await within(closing);
    assert.equal(connection.state, 'closed');
    assert.equal(connection.connectPromise, null);
    assert.equal(socket.listenerCount, 0);
    await assert.rejects(connection.connect(), /closed/i);
  } finally { socket.finishClose(); await connection.close(); }
});

test('Live terminal close rejects queued acknowledgements and clears queued bytes', async () => {
  const connection = fixture();
  const connecting = observe(connection.connect());
  const socket = ControlledSocket.latest;
  const acknowledged = observe(connection.action('counter', 'increment'));
  const closing = connection.close();
  try {
    assert.match((await within(connecting)).error.message, /closed/i);
    assert.match((await within(acknowledged)).error.message, /closed/i);
    assert.equal(connection.pendingAcks.size, 0);
    assert.equal(connection.queue.snapshot().bytes, 0);
    assert.throws(() => connection.send('queued-after-close', null, { ack: true }), /closed/i);
    assert.equal(connection.pendingAcks.size, 0);
  } finally { socket.finishClose(); await within(closing); }
});

test('Live ignores late transport callbacks after close without restarting background work', async () => {
  const connection = fixture({ heartbeat: true, reconnect: true, heartbeatIntervalMs: 5, reconnectDelayMs: 5 });
  const result = observe(connection.connect());
  const socket = ControlledSocket.latest;
  const callbacks = Object.fromEntries([...socket.listeners].map(([type, list]) => [type, list[0].listener]));
  const closing = connection.close();
  socket.finishClose();
  await within(closing);
  assert.match((await within(result)).error.message, /closed/i);
  const snapshot = connection.snapshot();
  callbacks.open();
  callbacks.message({ data: JSON.stringify(createLiveEnvelope('patch', {}, { componentId: 'late', sequence: 1 })) });
  callbacks.error({ error: new Error('late error') });
  callbacks.close({ code: 1006 });
  await new Promise((resolve) => setTimeout(resolve, 15));
  assert.deepEqual(connection.snapshot(), snapshot);
  assert.equal(connection.heartbeatTimer, null);
  assert.equal(connection.reconnectTimer, null);
  assert.equal(socket.sent.length, 0);
});

test('Live close from a sent observer rejects the acknowledgement created by that send', async () => {
  const connection = fixture();
  const connecting = connection.connect();
  const socket = ControlledSocket.latest;
  socket.open();
  await connecting;
  let closing;
  connection.on('sent', () => { closing = connection.close(); });
  const result = observe(connection.action('counter', 'increment'));
  try {
    assert.match((await within(result)).error.message, /closed/i);
    assert.equal(connection.pendingAcks.size, 0);
    assert.equal(socket.sent.length, 1);
  } finally { socket.finishClose(); await within(closing); }
});

test('Live immediate acknowledgements preserve envelope and payload modes and stale filtering', async () => {
  for (const enterprise of [false, true]) {
    const connection = fixture({ enterprise });
    const connecting = connection.connect();
    const socket = ControlledSocket.latest;
    socket.open();
    await connecting;
    try {
      socket.onSend = (packet) => socket.message(createLiveEnvelope('ack', { ok: true }, { ackId: packet.ackId }));
      const result = await within(connection.action('counter', 'increment'));
      assert.deepEqual(enterprise ? result : result.payload, { ok: true });
      if (!enterprise) assert.equal(result.type, 'ack');
      assert.equal(connection.pendingAcks.size, 0);
      const delivered = []; let stale = 0;
      connection.on('patch', (payload) => delivered.push(payload.count));
      connection.on('stale', () => { stale++; });
      socket.message(createLiveEnvelope('patch', { count: 2 }, { componentId: 'counter', sequence: 2 }));
      socket.message(createLiveEnvelope('patch', { count: 1 }, { componentId: 'counter', sequence: 1 }));
      assert.deepEqual(delivered, [2]);
      assert.equal(stale, 1);
    } finally { const closing = connection.close(); socket.finishClose(); await within(closing); }
  }
});

test('Live ignores callbacks from a retired transport during a subsequent connect', async () => {
  const connection = fixture();
  const first = observe(connection.connect());
  const retired = ControlledSocket.latest;
  const callbacks = Object.fromEntries([...retired.listeners].map(([type, list]) => [type, list[0].listener]));
  retired.finishClose();
  assert.match((await within(first)).error.message, /before opening/i);
  const second = connection.connect();
  const socket = ControlledSocket.latest;
  try {
    callbacks.open(); callbacks.close({ code: 1006 });
    assert.equal(connection.state, 'connecting');
    assert.equal(connection.connectPromise, second);
    socket.open();
    assert.equal(await within(second), connection);
    assert.equal(connection.state, 'open');
  } finally { const closing = connection.close(); socket.finishClose(); await within(closing); }
});

test('Live transport close failure still retires pending work and listeners', async () => {
  const connection = fixture();
  const connecting = observe(connection.connect());
  const socket = ControlledSocket.latest;
  socket.closeError = new Error('transport close exploded');
  const acknowledged = observe(connection.action('counter', 'increment'));
  const closing = connection.close();
  assert.equal(connection.close(), closing);
  await assert.rejects(within(closing), /transport close exploded/);
  assert.match((await within(connecting)).error.message, /closed/i);
  assert.match((await within(acknowledged)).error.message, /closed/i);
  assert.equal(connection.state, 'closed');
  assert.equal(connection.pendingAcks.size, 0);
  assert.equal(socket.listenerCount, 0);
  assert.equal(connection.listeners.size, 0);
  assert.throws(() => connection.send('after-close'), /closed/i);
});

test('Live close remains bounded when a transport never confirms closure', async () => {
  const connection = fixture();
  const connecting = observe(connection.connect());
  const socket = ControlledSocket.latest;
  const closing = connection.close();
  assert.match((await within(connecting)).error.message, /closed/i);
  await within(closing, 1500);
  assert.equal(connection.state, 'closed');
  assert.equal(socket.listenerCount, 0);
  assert.equal(connection.close(), closing);
});

test('Live does not adopt a transport returned after constructor-reentrant close', async () => {
  for (const throwsAfterClose of [false, true]) {
    let connection; let closing; let socket;
    class ReentrantSocket extends ControlledSocket {
      constructor() {
        super(); socket = this;
        closing = connection.close();
        if (throwsAfterClose) throw new Error('constructor failed after close');
      }
    }
    connection = fixture({ WebSocket: ReentrantSocket });
    const connecting = observe(connection.connect());
    assert.match((await within(connecting)).error.message, /closed/i);
    await within(closing);
    assert.equal(connection.state, 'closed');
    assert.equal(connection.socket, null);
    assert.equal(connection.connectPromise, null);
    assert.equal(socket.listenerCount, 0);
    if (!throwsAfterClose) assert.equal(socket.closeCalls, 1);
  }
});
