import test from 'node:test';
import assert from 'node:assert/strict';
import { EventBus } from '../../internal/EventBus.js';
import { deferred } from '../../internal/utils.js';
import { LiveRuntime } from '../../live/LiveRuntime.js';

class Connection extends EventBus {
  constructor() { super(); this.closeCalls = 0; this.connectCalls = 0; this.joins = []; this.sent = []; }
  async connect() { this.connectCalls++; this.emit('open'); return this; }
  async join(room) { this.joins.push(room); return this.joinImpl?.(room); }
  send(type) { this.sent.push(type); return this.sendImpl?.(type); }
  async close() { this.closeCalls++; if (this.closeImpl) return this.closeImpl(); super.close(); }
}

function fixture(options = {}) {
  const connection = options.connection || new Connection();
  const recovery = { state: { rooms: [] }, async restore() {}, async save() {}, ...options.recovery };
  const runtime = new LiveRuntime({ ...options, connection, recovery });
  return { runtime, connection, recovery };
}

async function within(promise, timeoutMs = 150) {
  let timer;
  try {
    return await Promise.race([
      promise,
      new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('Live runtime fixture did not settle.')), timeoutMs); }),
    ]);
  } finally { clearTimeout(timer); }
}

const observe = (promise) => promise.then((value) => ({ value }), (error) => ({ error }));

test('Live runtime closes its transport after recovery save failure and shares the cleanup outcome', async () => {
  const failure = new Error('recovery save rejected');
  let saved;
  const { runtime, connection } = fixture({ recovery: { async save(snapshot) { saved = snapshot; throw failure; } } });
  runtime.register('counter', {});
  runtime.rooms.add('room-a');
  runtime.on('liveError', () => {});
  const closing = runtime.close();
  assert.equal(runtime.close(), closing);
  await assert.rejects(within(closing), (error) => error === failure);
  assert.deepEqual(saved, { rooms: ['room-a'], components: { counter: { generation: 1 } } });
  assert.equal(connection.closeCalls, 1);
  assert.equal(runtime.components.size, 0);
  assert.equal(runtime.rooms.size, 0);
  assert.equal(runtime.listeners.size, 0);
  assert.equal(connection.listeners.size, 0);
  assert.equal(runtime.started, false);
  await assert.rejects(runtime.start(), /closed/i);
});

test('Live runtime retains recovery and transport cleanup failures and detaches owned listeners', async () => {
  const saveFailure = new Error('save rejected');
  const closeFailure = new Error('transport close rejected');
  const { runtime, connection } = fixture({ recovery: { async save() { throw saveFailure; } } });
  connection.closeImpl = async () => { throw closeFailure; };
  const closing = runtime.close();
  await assert.rejects(within(closing), (error) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors, [saveFailure, closeFailure]);
    return true;
  });
  assert.equal(connection.closeCalls, 1);
  assert.equal(connection.listeners.size, 0);
  assert.equal(runtime.close(), closing);
});

test('Live runtime does not await an uncooperative recovery join or resume recovery after shutdown', async () => {
  for (const rejectJoin of [false, true]) {
    const join = deferred();
    const { runtime, connection } = fixture({ recovery: { state: { rooms: ['first', 'second'] } } });
    connection.joinImpl = () => join.promise;
    connection.emit('open');
    assert.deepEqual(connection.joins, ['first']);
    await within(runtime.close());
    if (rejectJoin) join.reject(new Error('late join rejected')); else join.resolve();
    await new Promise((resolve) => setImmediate(resolve));
    connection.emit('open');
    assert.deepEqual(connection.joins, ['first']);
    assert.deepEqual(connection.sent, []);
    assert.equal(runtime.rooms.size, 0);
  }
});

test('Live runtime reports active recovery send failure without an unhandled rejection', async () => {
  const failure = new Error('recovery sync send rejected');
  const { runtime, connection } = fixture();
  connection.sendImpl = () => { throw failure; };
  const reported = new Promise((resolve) => runtime.on('liveError', resolve));
  connection.emit('open');
  try { assert.equal(await within(reported), failure); }
  finally { await within(runtime.close()); }
});

test('Live runtime bounds each uncooperative owned shutdown operation and attempts both', async () => {
  const { runtime, connection } = fixture({ closeTimeoutMs: 20, recovery: { save: () => new Promise(() => {}) } });
  connection.closeImpl = () => new Promise(() => {});
  runtime.register('counter', {});
  await assert.rejects(within(runtime.close()), (error) => {
    assert.ok(error instanceof AggregateError);
    assert.deepEqual(error.errors.map(({ code, operation }) => ({ code, operation })), [
      { code: 'LIVE_CLOSE_TIMEOUT', operation: 'recovery save' },
      { code: 'LIVE_CLOSE_TIMEOUT', operation: 'connection close' },
    ]);
    return true;
  });
  assert.equal(connection.closeCalls, 1);
  assert.equal(runtime.components.size, 0);
  assert.equal(connection.listeners.size, 0);
});

test('Live runtime restore completing after shutdown does not start a transport', async () => {
  const restore = deferred();
  const { runtime, connection } = fixture({ recovery: { restore: () => restore.promise } });
  const starting = observe(runtime.start());
  await within(runtime.close());
  restore.resolve();
  const result = await within(starting);
  assert.match(result.error.message, /closed/i);
  assert.equal(connection.connectCalls, 0);
  assert.equal(runtime.started, false);
});

for (const operation of ['join', 'leave']) {
  test(`Live runtime pending ${operation} cannot revive room state or persistence after shutdown`, async () => {
    const completed = deferred();
    const saved = [];
    const { runtime, connection } = fixture({ recovery: { async save(snapshot) { saved.push(snapshot); } } });
    connection[operation] = () => completed.promise;
    if (operation === 'leave') runtime.rooms.add('room-a');
    const pending = observe(runtime[operation]('room-a'));
    try {
      await within(runtime.close());
      assert.equal(saved.length, 1);
      assert.deepEqual(saved[0].rooms, operation === 'leave' ? ['room-a'] : []);
      completed.resolve();
      const result = await within(pending);
      assert.match(result.error?.message || '', /closed/i);
      assert.equal(runtime.rooms.size, 0);
      assert.equal(saved.length, 1, 'Late room acknowledgements must not overwrite the shutdown snapshot.');
    } finally { completed.resolve(); await runtime.close(); }
  });
}

test('Live runtime rejects new work after terminal shutdown before consulting injected services', async () => {
  const calls = [];
  const { runtime, connection } = fixture();
  for (const operation of ['action', 'join', 'leave']) connection[operation] = async () => { calls.push(operation); };
  await within(runtime.close());
  assert.throws(() => runtime.register('late', {}), /closed/i);
  await assert.rejects(runtime.action('counter', 'increment'), /closed/i);
  await assert.rejects(runtime.join('late-room'), /closed/i);
  await assert.rejects(runtime.leave('late-room'), /closed/i);
  assert.equal(runtime.components.size, 0);
  assert.equal(runtime.rooms.size, 0);
  assert.deepEqual(calls, []);
});
