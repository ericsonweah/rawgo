import test from 'node:test';
import assert from 'node:assert/strict';
import { SsrRuntime, renderToString, renderToStream } from '../../ssr/SsrRuntime.js';
import { ReactiveRuntime } from '../../runtime/ReactiveRuntime.js';

const options = { profile: 'test', assets: { document: null } };

test('SSR request cleanup failure still closes its owned runtime and remaining resources', { timeout: 2000 }, async () => {
  const ssr = new SsrRuntime(options);
  const failure = new Error('request cleanup failed'), cleaned = [];
  ssr.runtime.provide('request-service', {});
  ssr.runtime.rootScope.defer(() => cleaned.push('runtime'));
  ssr.scope.defer(() => cleaned.push('request'));
  ssr.scope.defer(() => { throw failure; });
  try {
    await assert.rejects(ssr.close(), (error) => error === failure);
    assert.deepEqual(cleaned, ['request', 'runtime']);
    assert.equal(ssr.scope.state, 'closed');
    assert.equal(ssr.runtime.state, 'closed');
    assert.equal(ssr.runtime._reactivityPluginOff, null);
    assert.equal(ssr.runtime.services.entries.size, 0);
  } finally { await ssr.runtime.close(); }
});

test('SSR shutdown retains both request and owned runtime cleanup failures', { timeout: 2000 }, async () => {
  const ssr = new SsrRuntime(options);
  const requestFailure = new Error('request cleanup failed');
  const runtimeFailure = new Error('runtime cleanup failed');
  ssr.scope.defer(() => { throw requestFailure; });
  ssr.runtime.rootScope.defer(() => { throw runtimeFailure; });
  try {
    await assert.rejects(ssr.close(), (error) => {
      assert.ok(error instanceof AggregateError);
      assert.deepEqual(error.errors, [requestFailure, runtimeFailure]);
      return true;
    });
    assert.equal(ssr.runtime.state, 'closed');
  } finally { await ssr.runtime.close().catch(() => {}); }
});

test('SSR concurrent close callers share the full owned runtime cleanup outcome', { timeout: 2000 }, async () => {
  const ssr = new SsrRuntime(options);
  let release, cleanupEntered;
  const entered = new Promise((resolve) => { cleanupEntered = resolve; });
  const gate = new Promise((resolve) => { release = resolve; });
  ssr.runtime.rootScope.defer(() => { cleanupEntered(); return gate; });
  const first = ssr.close(), second = ssr.close();
  let settled = false;
  const observed = second.then(() => { settled = true; });
  try {
    await entered;
    assert.equal(first, second);
    assert.equal(settled, false);
    release();
    await Promise.all([first, observed]);
    assert.equal(ssr.runtime.state, 'closed');
    assert.equal(ssr.close(), first);
  } finally { release(); await Promise.allSettled([first, observed]); }
});

test('SSR close cancels its scope immediately and coalesces reentrant abort listeners', { timeout: 2000 }, async () => {
  const ssr = new SsrRuntime(options);
  let reentrant, cleanups = 0;
  ssr.scope.defer(() => cleanups++);
  ssr.scope.signal.addEventListener('abort', () => { reentrant = ssr.close(); }, { once: true });
  const closing = ssr.close();
  assert.equal(ssr.scope.signal.aborted, true);
  assert.equal(reentrant, closing);
  await closing;
  assert.equal(cleanups, 1);
  assert.equal(ssr.runtime.state, 'closed');
});

test('SSR cleanup failure leaves an injected runtime owned by its caller', { timeout: 2000 }, async () => {
  const runtime = new ReactiveRuntime(options);
  const ssr = new SsrRuntime({ runtime });
  const failure = new Error('injected request cleanup failed');
  ssr.scope.defer(() => { throw failure; });
  try {
    await assert.rejects(ssr.close(), (error) => error === failure);
    assert.equal(ssr.scope.state, 'closed');
    assert.equal(runtime.state, 'created');
    assert.equal(runtime.rootScope.state, 'active');
    let calls = 0;
    runtime.effect(() => calls++, { sync: true });
    assert.equal(calls, 1);
    await assert.rejects(ssr.close(), (error) => error === failure);
  } finally { await runtime.close(); }
});

for (const kind of ['string', 'stream']) {
  test(`SSR ${kind} render and cleanup failures both remain observable`, { timeout: 2000 }, async () => {
    const renderFailure = new Error('render failed'), cleanupFailure = new Error('request cleanup failed');
    let runtime;
    const app = (context) => {
      runtime = context.runtime;
      context.scope.defer(() => { throw cleanupFailure; });
      throw renderFailure;
    };
    try {
      const render = kind === 'string' ? renderToString(app, options) : renderToStream(app, options).next();
      await assert.rejects(render, (error) => {
        assert.ok(error instanceof AggregateError);
        assert.deepEqual(error.errors, [renderFailure, cleanupFailure]);
        return true;
      });
      assert.equal(runtime.state, 'closed');
    } finally { await runtime?.close(); }
  });
}

test('early SSR stream termination closes its request scope and owned runtime once', { timeout: 2000 }, async () => {
  let runtime, scope, cleanups = 0;
  const stream = renderToStream((context) => {
    runtime = context.runtime; scope = context.scope;
    context.scope.defer(() => cleanups++);
    return '<main>rendered</main>';
  }, options);
  const first = await stream.next();
  assert.equal(first.value, '<main>rendered</main>');
  await stream.return();
  assert.equal(scope.state, 'closed');
  assert.equal(runtime.state, 'closed');
  assert.equal(cleanups, 1);
  await stream.return();
  assert.equal(cleanups, 1);
});
