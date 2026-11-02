'use strict';

import test, { after } from 'node:test';
import assert from 'node:assert/strict';

import Controller from '../core/Controller.js';
import { Model } from '../core/Model.js';
import { RadixRouter } from '../core/RadixRouter.js';
import { Route } from '../core/Route.js';
import { Router } from '../core/Router.js';
import { createStore, store as defaultStore } from '../core/Store.js';

class MemoryCache {
  constructor() { this.map = new Map(); this.listeners = new Map(); }
  get(key) { return this.map.get(String(key)); }
  set(key, value) { this.map.set(String(key), value); this._emit(String(key)); return value; }
  del(key) { const removed = this.map.delete(String(key)); this._emit(String(key)); return removed; }
  delete(key) { return this.del(key); }
  has(key) { return this.map.has(String(key)); }
  select(key) { return () => this.get(key); }
  subscribe(key, listener) {
    const name = String(key); let set = this.listeners.get(name);
    if (!set) this.listeners.set(name, set = new Set());
    set.add(listener); return () => set.delete(listener);
  }
  clear() { this.map.clear(); }
  _emit(key) { for (const fn of this.listeners.get(key) || []) fn({ key }); }
}

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

async function waitFor(predicate, timeoutMs = 1000) {
  const started = Date.now();
  while (!predicate()) {
    if (Date.now() - started > timeoutMs) throw new Error('Timed out waiting for test condition.');
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
}

function fakeNode(name) { return { nodeType: 1, name, parentNode: null }; }
function fakeOutlet() {
  return {
    nodeType: 1,
    children: [],
    ownerDocument: null,
    replaceChildren(...children) { this.children = children; },
    appendChild(child) { this.children.push(child); return child; },
    querySelector() { return null; },
  };
}

after(async () => {
  await defaultStore.close('tests complete').catch(() => {});
});

test('RadixRouter prioritizes static routes, backtracks constraints, and generates named URLs', async () => {
  const router = new RadixRouter({ duplicate: 'error', cacheSize: 16 });
  const staticHandler = () => 'settings';
  const numericHandler = () => 'numeric';
  const slugHandler = () => 'slug';

  router.add('GET', '/users/settings', staticHandler, { name: 'users.settings' });
  router.add('GET', '/users/:id(\\d+)', numericHandler, { name: 'users.show' });
  router.add('GET', '/users/:slug', slugHandler, { name: 'users.slug' });
  router.add('GET', '/docs/:section?', () => 'docs', { name: 'docs.show' });
  router.add('GET', '/files/*path', () => 'file', { name: 'files.show' });

  assert.equal(router.lookupSync('GET', '/users/settings').handler, staticHandler);
  assert.equal(router.lookupSync('GET', '/users/42').handler, numericHandler);
  assert.equal(router.lookupSync('GET', '/users/alice').handler, slugHandler);
  assert.equal(router.lookupSync('HEAD', '/users/42').handler, numericHandler);
  assert.deepEqual(router.lookupSync('GET', '/docs').params, {});
  assert.equal(router.lookupSync('GET', '/files/a/b/c').params.path, 'a/b/c');
  assert.equal(router.url('users.show', { id: 7 }, { tab: 'profile' }), '/users/7?tab=profile');
  assert.equal(router.url('docs.show'), '/docs');
  assert.equal(router.lookupSync('POST', '/users/42', { methodNotAllowed: true }).methodNotAllowed, true);

  const first = router.lookupSync('GET', '/users/42');
  const second = router.lookupSync('GET', '/users/42');
  assert.notStrictEqual(first.params, second.params);
  assert.ok(router.snapshot().stats.cacheHits >= 1);
  assert.equal(router.doctor().ok, true);
});

test('Route helpers normalize view names and remain server/client compatible', async () => {
  const handler = Route.view('docs.rawmongo', { version: '1.x' });
  const req = {};
  const res = {};
  const result = await handler(req, res);
  assert.deepEqual(result, { name: 'docs/rawmongo', data: { version: '1.x' } });
  assert.deepEqual(req.view, result);

  let rendered = null;
  await Route.render('home')({}, {
    __rawnodeClientResponse: true,
    async render(name, data) { rendered = { name, data }; return rendered; },
  });
  assert.equal(rendered.name, 'home');
});

test('Controller execution scopes isolate concurrent signals and cleanup exactly once', async () => {
  const gates = new Map();
  const signals = new Map();
  const cleanups = [];
  const fakeStore = { getAsSignals() { return this; } };

  class ConcurrentController extends Controller {
    async work(ctx) {
      signals.set(ctx.req.id, this.signal);
      this.onCleanup(() => cleanups.push(`registered:${ctx.req.id}`));
      await gates.get(ctx.req.id).promise;
      return () => cleanups.push(`returned:${ctx.req.id}`);
    }
  }

  const controller = new ConcurrentController({ store: fakeStore, logger: { error() {}, warn() {} } });
  const firstGate = deferred();
  const secondGate = deferred();
  gates.set('first', firstGate);
  gates.set('second', secondGate);
  const firstAbort = new AbortController();
  const secondAbort = new AbortController();

  const p1 = controller.work({ id: 'first', signal: firstAbort.signal }, {});
  const p2 = controller.work({ id: 'second', signal: secondAbort.signal }, {});
  await waitFor(() => signals.size === 2);

  assert.ok(signals.get('first'));
  assert.ok(signals.get('second'));
  assert.notStrictEqual(signals.get('first'), signals.get('second'));
  firstAbort.abort(new Error('first cancelled'));
  assert.equal(signals.get('first').aborted, true);
  assert.equal(signals.get('second').aborted, false);

  firstGate.resolve();
  secondGate.resolve();
  const [disposeFirst, disposeSecond] = await Promise.all([p1, p2]);
  await disposeFirst();
  await disposeFirst();
  await disposeSecond();
  assert.deepEqual(cleanups.sort(), [
    'registered:first',
    'registered:second',
    'returned:first',
    'returned:second',
  ].sort());
  assert.equal(controller.snapshot().activeExecutions.length, 0);
  await controller.close();
});

test('Model isolates subclass events, tracks nested dirtiness, cleans route indexes, and deduplicates fetches', async () => {
  const cache = new MemoryCache();
  class Article extends Model {}
  class Comment extends Model {}
  Article.endpoint = '/api/articles';
  Article.routeKeyName = 'slug';
  Article.useCache(cache).identity({ enabled: true, subscribe: false, maxItems: 10 });
  Comment.useCache(new MemoryCache());

  let articleEvents = 0;
  Article.on('saved', () => { articleEvents++; });
  await Comment.emit('saved');
  assert.equal(articleEvents, 0);

  const model = new Article({ id: 1, slug: 'first', nested: { count: 1 } }, { exists: true });
  assert.equal(model.isDirty(), false);
  model.nested.count = 2;
  assert.equal(model.isDirty('nested'), true);
  assert.deepEqual(model.dirtyKeys(), ['nested']);
  model.rollback();
  assert.equal(model.nested.count, 1);
  assert.equal(model.isDirty(), false);

  Article.upsert({ id: 1, slug: 'old', title: 'Old' });
  Article.upsert({ id: 1, slug: 'new', title: 'New' });
  assert.equal(cache.has(Article.routeIndexKey('old')), false);
  assert.equal(cache.get(Article.routeIndexKey('new')), 1);

  const gate = deferred();
  let requests = 0;
  let sharedSignal = null;
  Article.useFetcher(async (_method, _url, options) => {
    requests++;
    sharedSignal = options.signal;
    return gate.promise;
  });
  const abortFirst = new AbortController();
  const abortSecond = new AbortController();
  const first = Article.find(2, { force: true, signal: abortFirst.signal });
  const second = Article.find(2, { force: true, signal: abortSecond.signal });
  await Promise.resolve();
  abortFirst.abort(new Error('caller left'));
  await assert.rejects(first, /caller left/);
  assert.equal(sharedSignal.aborted, false);
  gate.resolve({ id: 2, slug: 'two', title: 'Two' });
  const found = await second;
  assert.equal(found.id(), 2);
  assert.equal(requests, 1);
  assert.ok(Article.stats().deduped >= 1);
  await Article.close();
  await Comment.close();
});

test('Store rolls back transactions, deduplicates params, and releases timers/resources', async () => {
  const store = createStore({
    profile: 'enterprise',
    vault: false,
    app: { persist: false, broadcast: false, maxItems: 100 },
    models: { persist: false, broadcast: false, maxItems: 100 },
  });

  store.set('count', 1);
  await assert.rejects(store.transaction(async (state) => {
    state.set('count', 2);
    state.set('temporary', true);
    throw new Error('rollback');
  }), /rollback/);
  assert.equal(store.get('count'), 1);
  assert.equal(store.has('temporary'), false);

  const gate = deferred();
  let loads = 0;
  store.param('article', async (value, context) => {
    loads++;
    assert.equal(value, '42');
    assert.ok(context.signal);
    return gate.promise;
  }, { cache: 'none', timeoutMs: 1000 });
  const firstAbort = new AbortController();
  const secondAbort = new AbortController();
  const first = store.resolveParam('article', '42', { signal: firstAbort.signal });
  const second = store.resolveParam('article', '42', { signal: secondAbort.signal });
  await Promise.resolve();
  firstAbort.abort(new Error('first left'));
  await assert.rejects(first, /first left/);
  gate.resolve({ id: 42 });
  assert.deepEqual(await second, { id: 42 });
  assert.equal(loads, 1);

  const note = store.addNotification('Saved', 'success', 60_000);
  assert.equal(store.snapshot().notificationTimers, 1);
  assert.equal(store.removeNotification(note.id), true);
  assert.equal(store.snapshot().notificationTimers, 0);
  assert.equal(store.health().ok, true);
  await store.close();
  assert.equal(store.health().ok, false);
});

test('Router stages navigation, preserves the current page on failure, and blocks stale commits', async () => {
  const outlet = fakeOutlet();
  const engine = { async render(name, data) { return fakeNode(`${name}:${data?.value ?? ''}`); } };
  const router = new Router(engine, outlet, {
    mode: 'client',
    autoStart: false,
    throwUnhandled: false,
    logger: { error() {} },
  });

  let disposedA = 0;
  router.get('/a', async (_req, res) => {
    res.node(fakeNode('A'));
    return () => { disposedA++; };
  }, { name: 'a' });
  router.get('/broken', async () => { throw new Error('broken'); });
  router.get('/c', async (_req, res) => { res.node(fakeNode('C')); });

  const first = await router.resolve('http://rawnode.test/a');
  assert.equal(first.ok, true);
  assert.equal(outlet.children[0].name, 'A');

  const broken = await router.resolve('http://rawnode.test/broken');
  assert.equal(broken.ok, false);
  assert.equal(broken.preserved, true);
  assert.equal(outlet.children[0].name, 'A');
  assert.equal(disposedA, 0);

  await router.resolve('http://rawnode.test/c');
  assert.equal(outlet.children[0].name, 'C');
  assert.equal(disposedA, 1);
  assert.equal(router.url('a'), '/a');

  const slowGate = deferred();
  router.get('/slow', async (_req, res) => {
    await slowGate.promise;
    res.node(fakeNode('SLOW'));
  });
  router.get('/fast', async (_req, res) => { res.node(fakeNode('FAST')); });

  const slow = router.resolve('http://rawnode.test/slow');
  await Promise.resolve();
  const fast = await router.resolve('http://rawnode.test/fast');
  assert.equal(fast.ok, true);
  assert.equal(outlet.children[0].name, 'FAST');
  slowGate.resolve();
  const stale = await slow;
  assert.equal(stale.aborted, true);
  assert.equal(outlet.children[0].name, 'FAST');
  assert.equal(router.doctor().ok, true);
  await router.close();
});

test('RadixRouter enforces capacity atomically and revalidates context-sensitive cached constraints', () => {
  const capacity = new RadixRouter({ maxRoutes: 1, duplicate: 'replace', cacheSize: 8 });
  const first = () => 'first';
  const replacement = () => 'replacement';
  capacity.add('GET', '/only', first, { name: 'only' });
  capacity.add('GET', '/only', replacement, { name: 'only' });
  assert.equal(capacity.routeCount, 1);
  assert.equal(capacity.lookupSync('GET', '/only').handler, replacement);
  assert.throws(
    () => capacity.add('GET', '/optional/:id?', () => 'optional'),
    (error) => error?.code === 'ROUTE_CAPACITY_EXCEEDED',
  );
  assert.equal(capacity.routeCount, 1);
  assert.equal(capacity.has('GET', '/optional'), false);

  const contextual = new RadixRouter({ cacheSize: 8 });
  contextual.add('GET', '/tenant/:tenant', () => 'tenant', {
    where: {
      tenant(value, _params, context) {
        return context?.tenant === value;
      },
    },
  });
  assert.ok(contextual.lookupSync('GET', '/tenant/acme', { context: { tenant: 'acme' } }));
  assert.equal(contextual.lookupSync('GET', '/tenant/acme', { context: { tenant: 'other' } }), null);
});

test('Controller enforces hard deadlines even when an action ignores its AbortSignal', async () => {
  class DeadlineController extends Controller {
    async never() {
      return new Promise(() => {});
    }
  }

  const controller = new DeadlineController({
    store: { getAsSignals() { return this; } },
    actionTimeoutMs: 20,
    logger: { error() {}, warn() {} },
  });

  await assert.rejects(
    controller.never({}, {}),
    (error) => error?.code === 'CONTROLLER_ACTION_TIMEOUT',
  );
  assert.equal(controller.snapshot().activeExecutions.length, 0);
  await controller.close();
});

test('Store supports asynchronous parameter constraints', async () => {
  const store = createStore({
    profile: 'enterprise',
    vault: false,
    app: { persist: false, broadcast: false, maxItems: 32 },
    models: { persist: false, broadcast: false, maxItems: 32 },
  });

  store.param('document', async (value) => ({ id: value }), {
    cache: 'none',
    where: async (value) => {
      await Promise.resolve();
      return value === 'allowed';
    },
  });

  assert.deepEqual(await store.resolveParam('document', 'allowed'), { id: 'allowed' });
  await assert.rejects(
    store.resolveParam('document', 'denied'),
    (error) => error?.code === 'STORE_PARAM_CONSTRAINT_FAILED',
  );
  await store.close();
});

test('Router publishes request state only after commit and never parses text responses as HTML', async () => {
  const documentObject = {
    createDocumentFragment() { return { nodeType: 11, children: [] }; },
    createTextNode(value) { return { nodeType: 3, textContent: String(value) }; },
    createElement(name) {
      assert.equal(name, 'template');
      return {
        content: { nodeType: 11, kind: 'html' },
        set innerHTML(value) { this.content.html = String(value); },
      };
    },
    activeElement: null,
    querySelector() { return null; },
  };
  const outlet = fakeOutlet();
  outlet.ownerDocument = documentObject;
  const router = new Router(null, outlet, {
    mode: 'client',
    autoStart: false,
    throwUnhandled: false,
    logger: { error() {} },
  });

  router.get('/text', (_req, res) => res.text('<strong>not markup</strong>'));
  router.get('/failure', () => { throw new Error('failure'); });

  const committed = await router.resolve('http://rawnode.test/text');
  assert.equal(committed.ok, true);
  assert.equal(committed.response.committed, true);
  assert.equal(outlet.children[0].nodeType, 3);
  assert.equal(outlet.children[0].textContent, '<strong>not markup</strong>');
  const previousRequest = router.currentRequest;
  const previousResponse = router.currentResponse;

  const failed = await router.resolve('http://rawnode.test/failure');
  assert.equal(failed.ok, false);
  assert.strictEqual(router.currentRequest, previousRequest);
  assert.strictEqual(router.currentResponse, previousResponse);
  await router.close();
});

test('browser router entry and RouteServiceProvider expose complete compatibility surfaces', async () => {
  const routerEntry = await import('../router/index.js');
  assert.equal(typeof routerEntry.RouteContext, 'function');
  const context = new routerEntry.RouteContext({ url: '/docs', params: { id: 1 } });
  assert.equal(context.param('id'), 1);

  const providerModule = await import('../providers/RouteServiceProvider.js');
  assert.strictEqual(providerModule.default, providerModule.router);
  assert.strictEqual(providerModule.default.router, providerModule.router);
  assert.strictEqual(providerModule.default.Router, providerModule.Router);
  assert.equal(typeof providerModule.default.resolve, 'function');
  assert.equal(providerModule.default.doctor().ok, true);
  await providerModule.default.close('test complete');
  await providerModule.default.reset({ clearRoutes: true });
});
