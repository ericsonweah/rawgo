import test from 'node:test';
import assert from 'node:assert/strict';

function installStorageFixture() {
  const saved = new Map(['indexedDB', 'BroadcastChannel'].map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)]));
  const requests = []; const channels = [];
  class Channel extends EventTarget {
    constructor(name) { super(); this.name = name; this.closeCalls = 0; channels.push(this); }
    close() { this.closeCalls++; }
    postMessage() { assert.equal(this.closeCalls, 0); }
  }
  const indexedDB = {
    open() {
      const request = {};
      requests.push(request);
      return request;
    },
  };
  Object.defineProperty(globalThis, 'indexedDB', { configurable: true, value: indexedDB });
  Object.defineProperty(globalThis, 'BroadcastChannel', { configurable: true, value: Channel });
  function complete(request) {
    const db = {
      closeCalls: 0,
      transactionCalls: 0,
      close() { this.closeCalls++; },
      transaction() {
        assert.equal(this.closeCalls, 0, 'An operation must not reuse a closed database connection.');
        this.transactionCalls++;
        const tx = {};
        queueMicrotask(() => tx.oncomplete?.());
        return tx;
      },
    };
    request.result = db;
    request.onsuccess();
    return db;
  }
  return {
    requests, channels, complete,
    restore() {
      for (const [name, descriptor] of saved) {
        if (descriptor) Object.defineProperty(globalThis, name, descriptor);
        else delete globalThis[name];
      }
    },
  };
}

test('IndexedDB driver close releases its channel without opening an unused database and permits explicit reopen', async () => {
  const fixture = installStorageFixture();
  let driver;
  try {
    const { idbPersistence } = await import(`../../libs/storage.js?lifecycle-unused=${Date.now()}`);
    driver = idbPersistence({ dbName: 'task-unused', channel: 'task-unused' });
    assert.equal(fixture.channels.length, 1);
    const closing = driver.close();
    assert.equal(driver.close(), closing);
    await closing;
    assert.equal(fixture.requests.length, 0);
    assert.equal(fixture.channels[0].closeCalls, 1);
    await driver.close();
    assert.equal(fixture.channels[0].closeCalls, 1);

    const operation = driver.withTxn(() => {});
    assert.equal(fixture.requests.length, 1);
    assert.equal(fixture.channels.length, 2);
    const db = fixture.complete(fixture.requests[0]);
    await operation;
    assert.equal(db.transactionCalls, 1);
    await driver.close();
    assert.equal(db.closeCalls, 1);
    assert.equal(fixture.channels[1].closeCalls, 1);
  } finally { await driver?.close(); fixture.restore(); }
});

test('IndexedDB driver close waits for an existing open and new operations reopen after that close', async () => {
  const fixture = installStorageFixture();
  let driver;
  try {
    const { idbPersistence } = await import(`../../libs/storage.js?lifecycle-pending=${Date.now()}`);
    driver = idbPersistence({ dbName: 'task-pending', channel: 'task-pending' });
    const operation = driver.withTxn(() => {});
    const closing = driver.close();
    const reopening = driver.withTxn(() => {});
    assert.equal(fixture.requests.length, 1, 'No parallel database open may race the in-progress close.');
    const firstDb = fixture.complete(fixture.requests[0]);
    await operation;
    await closing;
    await Promise.resolve();
    assert.equal(firstDb.closeCalls, 1);
    assert.equal(fixture.requests.length, 2);
    const secondDb = fixture.complete(fixture.requests[1]);
    await reopening;
    assert.equal(secondDb.transactionCalls, 1);
    const staleVersionChange = firstDb.onversionchange;
    staleVersionChange();
    await driver.withTxn(() => {});
    assert.equal(secondDb.closeCalls, 0, 'A retired connection versionchange must not close the replacement database.');
    assert.equal(secondDb.transactionCalls, 2);
    await driver.close();
    assert.equal(secondDb.closeCalls, 1);
    assert.equal(fixture.channels[0].closeCalls, 1);
    assert.equal(fixture.channels[1].closeCalls, 1);
  } finally { await driver?.close(); fixture.restore(); }
});

test('IndexedDB broadcast subscription filters native MessageEvent payloads and detaches on unsubscribe', async () => {
  const fixture = installStorageFixture();
  let unsubscribe;
  try {
    const { onIDBBroadcast } = await import(`../../libs/storage.js?lifecycle-broadcast=${Date.now()}`);
    const received = [];
    unsubscribe = onIDBBroadcast('task-broadcast', (message) => received.push(message));
    const channel = fixture.channels[0];
    assert.equal(channel.name, 'rnr-idb');
    channel.dispatchEvent(new MessageEvent('message', { data: { db: 'unrelated-db', type: 'set' } }));
    channel.dispatchEvent(new MessageEvent('message', { data: null }));
    assert.deepEqual(received, []);
    const message = { db: 'task-broadcast', type: 'set', key: 'counter', t: 123 };
    channel.dispatchEvent(new MessageEvent('message', { data: message }));
    assert.deepEqual(received, [message]);
    assert.equal(received[0], message, 'The subscriber receives the posted payload.');
    unsubscribe();
    unsubscribe = null;
    assert.equal(channel.closeCalls, 1);
    channel.dispatchEvent(new MessageEvent('message', { data: message }));
    assert.deepEqual(received, [message]);
    assert.equal(fixture.requests.length, 0);
  } finally { unsubscribe?.(); fixture.restore(); }
});
