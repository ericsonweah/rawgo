import test from 'node:test';
import assert from 'node:assert/strict';
import { EnterpriseRouter } from '../../router/EnterpriseRouter.js';
import { NavigationTransaction } from '../../router/NavigationTransaction.js';
import { RuntimeScope } from '../../lifecycle/RuntimeScope.js';
import { ReactiveRuntime } from '../../runtime/ReactiveRuntime.js';
import { createReactiveComponentDomHarness } from '../../testing/ReactiveComponentDomHarness.js';

const deferred = () => {
  let resolve;
  const promise = new Promise(yes => { resolve = yes; });
  return { promise, resolve };
};
const leaves = error => error instanceof AggregateError ? error.errors.flatMap(leaves) : [error];

// The production router, component and scope paths execute over a modeled DOM.
// Injected asset failures isolate cleanup boundaries; this is not a browser run.
function fixture(t, failure) {
  const dom = createReactiveComponentDomHarness();
  const outlet = dom.createElement('main');
  const scopes = [], order = [], releases = [], headReleases = [], traces = [];
  const errors = Object.fromEntries(['head', 'asset', 'scope', 'deferred', 'release', 'headRelease'].map(key => [key, new Error(`${key} failed`)]));
  let navigationCount = 0, staged, transaction, committed, committedScope;
  const assets = {
    begin({ owner, context }) {
      return {
        plan() {}, async preload() {}, async acquire() {}, async commit() {},
        async rollback() { order.push('asset'); if (context.route.path === '/b' && failure.has('asset')) throw errors.asset; }
      };
    },
    async release(owner) { releases.push(owner); if (owner === transaction?.id && failure.has('release')) throw errors.release; },
    head: {
      apply() {},
      release(owner) { headReleases.push(owner); if (owner === transaction?.id && failure.has('headRelease')) throw errors.headRelease; }
    }
  };
  const runtime = {
    assets, provide() {},
    traces: { start() { return { end(...args) { traces.push(args); } }; } },
    scope(type, options) {
      const scope = new RuntimeScope({ ...options, type });
      scopes.push(scope);
      if (type === 'navigation' && ++navigationCount === 2) {
        scope.defer(() => { order.push('scope'); if (failure.has('scope')) throw errors.scope; });
      }
      return scope;
    }
  };
  const router = new EnterpriseRouter({ runtime, outlet, routes: [
    { path: '/a', keepAlive: true, component: { name: 'A', render: () => dom.document.createTextNode('A') } },
    {
      path: '/b',
      loader(context) {
        transaction = context.transaction;
        transaction.defer(() => { order.push('first'); });
        transaction.defer(() => { order.push('second'); if (failure.has('deferred')) throw errors.deferred; });
      },
      component: {
        name: 'B',
        setup(context) {
          staged = context.instance;
          context.onCleanup(() => { order.push('component-scope'); });
          return { cleanup() { order.push('component'); } };
        },
        render: () => dom.document.createTextNode('B')
      },
      head() { throw errors.head; }
    },
    { path: '/new', view: 'new' }
  ] });
  t.after(async () => {
    await router.close().catch(() => {});
    for (const scope of scopes) await scope.close().catch(() => {});
    dom.restore();
  });
  return {
    router, outlet, errors, order, releases, headReleases, traces,
    get staged() { return staged; }, get transaction() { return transaction; },
    async commitA() {
      await router.navigate('/a', { history: false, scroll: false });
      committed = router.currentComponent;
      committedScope = router.currentScope;
    },
    assertRetired() {
      assert.equal(router.current().route.path, '/a');
      assert.equal(router.currentComponent, committed);
      assert.equal(router.currentScope, committedScope);
      assert.equal(committed.status, 'mounted');
      assert.equal(committedScope.state, 'active');
      assert.equal(outlet.textContent, 'A');
      assert.equal(staged.status, 'closed', 'staged component must close before fallback teardown');
      assert.equal(staged.scope.state, 'closed');
      assert.equal(transaction.scope.state, 'closed');
      assert.equal(router._pendingComponents.size, 0);
      assert.ok(releases.includes(transaction.id), 'failed navigation owner must be released');
      assert.ok(headReleases.includes(transaction.id));
      assert.deepEqual(order, ['asset', 'scope', 'component', 'component-scope', 'second', 'first']);
      assert.equal(router.status(), 'error');
      assert.equal(router.activeNavigation, null);
      assert.equal(traces.at(-1)[0], 'error');
    }
  };
}

for (const boundary of ['asset', 'scope', 'deferred']) {
  test(`router rollback retires staged work after ${boundary} cleanup rejects (modeled DOM)`, { timeout: 2000 }, async t => {
    const f = fixture(t, new Set([boundary]));
    const observed = [];
    f.router.on('navigation:error', error => observed.push(error));
    await f.commitA();
    const failure = await f.router.navigate('/b', { history: false, scroll: false }).then(() => null, error => error);
    f.assertRetired();
    assert.equal(failure.cause, f.errors.head);
    assert.deepEqual(leaves(failure), [f.errors.head, f.errors[boundary]]);
    assert.deepEqual(observed, [failure]);
  });
}

test('router error boundary receives navigation and every failed cleanup cause (modeled DOM)', { timeout: 2000 }, async t => {
  const f = fixture(t, new Set(['asset', 'scope', 'deferred', 'release', 'headRelease']));
  let received;
  f.router.errorBoundary = error => { received = error; return 'recovered'; };
  await f.commitA();
  assert.equal(await f.router.navigate('/b', { history: false, scroll: false }), 'recovered');
  f.assertRetired();
  assert.equal(received.cause, f.errors.head);
  assert.deepEqual(leaves(received), ['head', 'asset', 'scope', 'deferred', 'release', 'headRelease'].map(key => f.errors[key]));
});

test('rollback cleanup errors cannot settle a newer navigation or change aborted return behavior', { timeout: 2000 }, async t => {
  const entered = deferred(), gate = deferred(), newerEntered = deferred(), newerGate = deferred();
  const assetError = new Error('rollback failed');
  const releases = [], cleanupErrors = [], aborted = [];
  let staged;
  const router = new EnterpriseRouter({
    runtime: {
      provide() {},
      scope(type, options) { return new RuntimeScope({ ...options, type }); },
      assets: {
        begin({ context }) { return { plan() {}, async preload() {}, async acquire() {}, async commit() {}, async rollback() { if (context.route.path === '/slow') throw assetError; } }; },
        async release(owner) { releases.push(owner); }
      }
    },
    routes: [
      { path: '/slow', loader(context) { staged = context.transaction; staged.defer(() => cleanupErrors.push('deferred')); entered.resolve(); return gate.promise; } },
      { path: '/new', loader() { newerEntered.resolve(); return newerGate.promise; } }
    ]
  });
  router.on('navigation:aborted', (_transaction, error) => aborted.push(error));
  t.after(async () => { gate.resolve(); newerGate.resolve(); await router.close(); });
  const old = router.navigate('/slow');
  await entered.promise;
  const newer = router.navigate('/new');
  await newerEntered.promise;
  gate.resolve();
  assert.equal(await old, null);
  assert.equal(staged.scope.state, 'closed');
  assert.deepEqual(cleanupErrors, ['deferred']);
  assert.ok(releases.includes(staged.id));
  assert.equal(router.status(), 'navigating');
  assert.equal(router.activeNavigation.target, '/new');
  assert.ok(leaves(aborted[0]).includes(assetError));
  newerGate.resolve();
  await newer;
  assert.equal(router.status(), 'idle');
});

test('transaction rollback shares settlement and drains deferred cleanup once in reverse order', { timeout: 2000 }, async () => {
  const gate = deferred(), order = [];
  const errors = [new Error('asset'), new Error('scope'), new Error('last')];
  const transaction = new NavigationTransaction({}, '/');
  transaction.assetTransaction = { async rollback() { order.push('asset'); await gate.promise; throw errors[0]; } };
  transaction.scope = { async close() { order.push('scope'); throw errors[1]; } };
  transaction.defer(() => order.push('first'));
  transaction.defer(() => { order.push('last'); throw errors[2]; });
  const first = transaction.rollback().then(() => null, error => error);
  const second = transaction.rollback().then(() => null, error => error);
  gate.resolve();
  const [a, b] = await Promise.all([first, second]);
  assert.deepEqual(order, ['asset', 'scope', 'last', 'first']);
  assert.equal(a, b);
  assert.deepEqual(leaves(a), errors);
  assert.equal(transaction.cleanup.length, 0);
  assert.equal(transaction.state, 'failed');
});

for (const fails of [false, true]) {
  test(`router abort reentrancy shares ${fails ? 'failed' : 'successful'} shutdown and releases each owner once`, { timeout: 2000 }, async () => {
    const runtime = new ReactiveRuntime({ profile: 'test', assets: { document: null } });
    const entered = deferred(), gate = deferred(), releases = [];
    const failure = new Error('committed owner release failed');
    const observe = promise => promise.then(() => null, error => error);
    let reentered, reenteredResult, owner, pending;
    const release = runtime.assets.release.bind(runtime.assets);
    runtime.assets.release = async id => {
      releases.push(id);
      await release(id);
      if (id === owner && fails) throw failure;
    };
    const router = new EnterpriseRouter({ runtime, routes: [
      { path: '/a' },
      { path: '/pending', loader(context) {
        context.signal.addEventListener('abort', () => {
          reentered = router.close();
          reenteredResult = observe(reentered);
        }, { once: true });
        entered.resolve();
        return gate.promise;
      } }
    ] });
    try {
      await router.navigate('/a', { history: false, scroll: false });
      owner = router.currentAssetOwner;
      pending = router.navigate('/pending', { history: false, scroll: false });
      await entered.promise;
      const closing = router.close(), result = observe(closing);
      const [error, reentrantError] = await Promise.all([result, reenteredResult]);
      assert.equal(closing, reentered, 'synchronous cancellation must expose the same close promise');
      assert.equal(router.close(), closing);
      assert.equal(error, reentrantError);
      assert.deepEqual(error ? leaves(error) : [], fails ? [failure] : []);
      assert.equal(releases.filter(id => id === owner).length, 1);
      assert.equal(router.currentScope, null);
      assert.equal(router.currentAssetOwner, null);
      assert.equal(router.status(), 'idle');
      await assert.rejects(router.navigate('/a'), /closed/);
      gate.resolve();
      assert.equal(await pending, null);
    } finally {
      gate.resolve();
      await pending?.catch(() => {});
      await reenteredResult;
      await runtime.close().catch(() => {});
    }
  });
}

for (const serverSpa of [false, true]) {
  test(`${serverSpa ? 'server-SPA' : 'local'} committed navigation retains every retiring cleanup failure (modeled DOM)`, { timeout: 2000 }, async () => {
    const dom = createReactiveComponentDomHarness();
    const outlet = dom.createElement('main');
    const saved = Object.fromEntries(['DOMParser', 'fetch'].map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)]));
    const runtime = new ReactiveRuntime({ profile: 'test', assets: { document: null } });
    const errors = ['component', 'scope', 'asset', 'head'].map(name => new Error(`${name} retirement failed`));
    const order = [], observed = [];
    let owner;
    const release = runtime.assets.release.bind(runtime.assets);
    const releaseHead = runtime.assets.head.release.bind(runtime.assets.head);
    runtime.assets.release = async id => { await release(id); if (id === owner) { order.push('asset'); throw errors[2]; } };
    runtime.assets.head.release = id => { releaseHead(id); if (id === owner) { order.push('head'); throw errors[3]; } };
    if (serverSpa) {
      globalThis.fetch = async () => new Response('modeled remote HTML');
      globalThis.DOMParser = class {
        parseFromString() {
          const incoming = dom.createElement('main'); incoming.replaceChildren(dom.document.createTextNode('B'));
          return { title: 'B', querySelector: selector => selector === '#app' ? incoming : null };
        }
      };
      dom.document.importNode = (node, deep) => node.cloneNode(deep);
    }
    const router = new EnterpriseRouter({ runtime, outlet, serverSpa: { enabled: serverSpa, selector: '#app' }, routes: [
      { path: '/a', component: {
        name: 'Retiring',
        setup: () => ({ cleanup() { order.push('component'); throw errors[0]; } }),
        render: () => dom.document.createTextNode('A')
      } },
      ...(serverSpa ? [] : [{ path: '/b', view: () => dom.document.createTextNode('B') }])
    ] });
    router.on('navigation:error', (error, transaction) => observed.push({ error, state: transaction.state }));
    try {
      await router.navigate('/a', { history: false, scroll: false });
      const previousComponent = router.currentComponent, previousScope = router.currentScope;
      owner = router.currentAssetOwner;
      previousScope.defer(() => { order.push('scope'); throw errors[1]; });
      const error = await router.navigate('/b', { history: false, scroll: false }).then(() => null, reason => reason);
      // These observations precede runtime fallback cleanup.
      assert.equal(router.current().route.path, '/b');
      assert.equal(outlet.textContent, 'B');
      assert.equal(router.currentScope.state, 'active');
      assert.equal(previousComponent.status, 'closed');
      assert.equal(previousScope.state, 'closed');
      assert.deepEqual(order, ['component', 'scope', 'asset', 'head']);
      assert.deepEqual(leaves(error), errors);
      assert.deepEqual(observed, [{ error, state: 'committed' }]);
      assert.equal(router.status(), 'error');
      assert.equal(router.activeNavigation, null);
    } finally {
      await runtime.close().catch(() => {});
      for (const [key, descriptor] of Object.entries(saved)) {
        if (descriptor) Object.defineProperty(globalThis, key, descriptor);
        else delete globalThis[key];
      }
      dom.restore();
    }
  });
}
