#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import {
  ClientRecoveryCoordinator,
  NexosBrowserRuntime,
  OfflineMutationQueue,
  RECOVERY_HEADERS,
  SpeculativePrefetchRouter,
  applyPartialLayoutDiff,
  applySuspenseTemplateSwap,
  createActionClient,
  createHttpClient,
  normalizeHead,
  parseFlightStream,
  safeData,
  safeJsonScript,
  sanitizeUntrustedHtml,
  useOptimistic,
} from '../nexos/index.js';

function sha256(str) {
  return createHash('sha256').update(str, 'utf8').digest('hex');
}

function buildStateEnvelope({
  buildId = 'a'.repeat(64),
  runtimeId = 'b'.repeat(64),
  epoch = 'r1-49-e1',
  routeId = 'counter',
  pathname = '/counter',
  mode = 'server',
  loaderData = { count: 9 },
  islands = [],
} = {}) {
  const payload = safeData({
    v: 1,
    kind: 'nexos.route-state',
    buildId,
    routeId,
    pathname,
    mode,
    params: {},
    loaderData,
    head: normalizeHead([{ title: 'Counter', canonical: pathname }]),
    clientRoot: null,
    islands,
    generation: { buildId, runtimeId, epoch },
  });
  return { ...payload, hash: sha256(JSON.stringify(payload)) };
}

class MockElement {
  constructor(tagName = 'div', attrs = {}) {
    this.tagName = tagName.toUpperCase();
    this.attributes = new Map(Object.entries(attrs));
    this.innerHTML = '';
    this.textContent = '';
    this.children = [];
  }
  getAttribute(name) { return this.attributes.get(name) ?? null; }
  setAttribute(name, value) { this.attributes.set(name, String(value)); }
  querySelector(selector) {
    if (selector === '[data-nexos-client-root]') {
      return this.children.find((c) => c.getAttribute('data-nexos-client-root') !== null) || this;
    }
    if (selector.startsWith('[data-nexos-island="')) {
      const id = selector.slice('[data-nexos-island="'.length, -2);
      return this.children.find((c) => c.getAttribute('data-nexos-island') === id) || this;
    }
    return null;
  }
  querySelectorAll() { return []; }
}

function createMockDocument(initialEnvelope) {
  const stateNode = new MockElement('script', { id: 'nexos-state', nonce: 'nonce-123' });
  stateNode.textContent = JSON.stringify(initialEnvelope);
  const islandEl = new MockElement('div', { 'data-nexos-island': 'counter-island' });
  const outletEl = new MockElement('main', { 'data-nexos-outlet': '' });
  outletEl.innerHTML = '<div data-nexos-island="counter-island">Count: 9</div>';
  outletEl.children.push(islandEl);
  const headEl = new MockElement('head');

  return {
    title: 'Initial',
    head: headEl,
    body: outletEl,
    documentElement: outletEl,
    createElement(tag) { return new MockElement(tag); },
    querySelector(selector) {
      if (selector === '#nexos-state') return stateNode;
      if (selector === '[data-nexos-outlet]') return outletEl;
      if (selector === 'head') return headEl;
      return outletEl.querySelector(selector);
    },
    querySelectorAll() { return []; },
    addEventListener() {},
    removeEventListener() {},
  };
}

// 1. Test RenderContract & HTML Sanitization
const safe = safeData({ b: 2, a: 1 });
assert.deepEqual(Object.keys(safe), ['a', 'b']);
assert.throws(() => safeData({ ['__proto__']: { polluted: true } }));
const scriptJson = safeJsonScript({ html: '<script>alert(1)</script>' });
assert.equal(scriptJson.includes('<script>'), false);
assert.equal(sanitizeUntrustedHtml('<b>Safe</b>'), '&lt;b&gt;Safe&lt;/b&gt;');

// 2. Test NexosBrowserRuntime boot, island hydration, navigation, and R1.49 epoch recovery (9 -> 4 replacement)
const buildId = '1'.repeat(64);
const runtimeGen1 = '2'.repeat(64);
const runtimeGen2 = '3'.repeat(64);
const initialState = buildStateEnvelope({
  buildId,
  runtimeId: runtimeGen1,
  epoch: 'epoch-1',
  loaderData: { count: 9 },
  islands: [
    {
      id: 'counter-island',
      module: 'virtual:counter-island',
      exportName: 'mount',
      selector: '[data-nexos-island="counter-island"]',
      policy: 'immediate',
      props: { step: 1 },
      assets: [],
    },
  ],
});

const doc = createMockDocument(initialState);
const hydratedSnapshots = [];
let cleanedUpCount = 0;

const runtime = new NexosBrowserRuntime({
  document: doc,
  window: { location: { origin: 'http://127.0.0.1:8080' }, history: { pushState() {} } },
  moduleLoader: async (specifier) => {
    if (specifier === 'virtual:counter-island') {
      return {
        mount({ props, state }) {
          hydratedSnapshots.push({ count: state.loaderData.count, step: props.step, epoch: state.generation.epoch });
          return () => { cleanedUpCount += 1; };
        },
      };
    }
    throw new Error(`Unexpected module: ${specifier}`);
  },
  fetch: async (url, init) => {
    const u = new URL(url);
    if (u.pathname === '/restored') {
      assert.equal(init.headers[RECOVERY_HEADERS.build], buildId);
      assert.equal(init.headers[RECOVERY_HEADERS.runtime], runtimeGen1);
      assert.equal(init.headers[RECOVERY_HEADERS.epoch], 'epoch-1');
      const nextState = buildStateEnvelope({
        buildId,
        runtimeId: runtimeGen1,
        epoch: 'epoch-1',
        routeId: 'restored',
        pathname: '/restored',
        loaderData: { count: 10 },
        islands: initialState.islands,
      });
      return {
        ok: true,
        status: 200,
        headers: new Map([
          [RECOVERY_HEADERS.build, buildId],
          [RECOVERY_HEADERS.runtime, runtimeGen1],
          [RECOVERY_HEADERS.epoch, 'epoch-1'],
        ]),
        async json() {
          return {
            kind: 'nexos.navigation-response',
            buildId,
            state: nextState,
            outletHtml: '<div data-nexos-island="counter-island">Count: 10</div>',
            headHtml: '<title>Restored</title>',
          };
        },
      };
    }
    throw new Error(`Unexpected fetch URL: ${url}`);
  },
});

const bootRes = await runtime.boot();
assert.equal(bootRes.ok, true);
assert.equal(bootRes.hydratedIslands, 1);
assert.equal(hydratedSnapshots.length, 1);
assert.equal(hydratedSnapshots[0].count, 9);

const navRes = await runtime.navigate('/restored');
assert.equal(navRes.ok, true);
assert.equal(runtime.currentState.loaderData.count, 10);

// Simulate R1.49 operational rewind/rollback from count 9/10 to restored count 4 in epoch-2
const rewoundState = buildStateEnvelope({
  buildId,
  runtimeId: runtimeGen2,
  epoch: 'epoch-2',
  routeId: 'counter',
  pathname: '/counter',
  loaderData: { count: 4 },
  islands: initialState.islands,
});

const recRes = await runtime.recover({
  state: rewoundState,
  outletHtml: '<div data-nexos-island="counter-island">Count: 4</div>',
  reason: 'snapshot-rewind',
});
assert.equal(recRes.ok, true);
assert.equal(recRes.recovered, true);
assert.equal(recRes.loaderData.count, 4);
assert.equal(recRes.generation.epoch, 'epoch-2');
assert.equal(recRes.generation.runtimeId, runtimeGen2);
assert.ok(cleanedUpCount >= 1);

// Verify stale generation is retired and cannot be used
assert.throws(
  () => runtime.recovery.assertActive({ buildId, runtimeId: runtimeGen1, epoch: 'epoch-1' }),
  { code: 'NEXOS_RECOVERY_EPOCH_MISMATCH' },
);

// 3. Test ActionClient & HttpClient with recovery headers and CSRF bootstrap
const coordinator = new ClientRecoveryCoordinator({
  generation: { buildId, runtimeId: runtimeGen2, epoch: 'epoch-2' },
});
const actionClient = createActionClient(
  [{ id: 'action.counter.increment', actionName: 'increment', path: '/__nexos/mutations/actions/counter/increment', parameters: [] }],
  {
    baseUrl: 'http://127.0.0.1:8080',
    recovery: coordinator,
    fetch: async (url, init) => {
      const u = new URL(url);
      if (u.pathname.endsWith('/csrf')) {
        return {
          ok: true,
          status: 200,
          headers: new Map([
            [RECOVERY_HEADERS.build, buildId],
            [RECOVERY_HEADERS.runtime, runtimeGen2],
            [RECOVERY_HEADERS.epoch, 'epoch-2'],
          ]),
          async json() { return { ok: true, csrfToken: 'csrf-token-xyz' }; },
        };
      }
      assert.equal(init.headers['x-csrf-token'], 'csrf-token-xyz');
      assert.equal(init.headers[RECOVERY_HEADERS.epoch], 'epoch-2');
      return {
        ok: true,
        status: 200,
        headers: new Map([
          [RECOVERY_HEADERS.build, buildId],
          [RECOVERY_HEADERS.runtime, runtimeGen2],
          [RECOVERY_HEADERS.epoch, 'epoch-2'],
        ]),
        async json() { return { ok: true, data: { count: 5 }, replayed: false }; },
      };
    },
  },
);
const actionResult = await actionClient.increment({ body: { delta: 1 }, idempotencyKey: 'idem-key-0001' });
assert.equal(actionResult.status, 200);
assert.equal(actionResult.data.count, 5);

const httpClient = createHttpClient(
  {
    kind: 'nexos.http-client',
    operations: [{ id: 'getCount', method: 'GET', path: '/api/count/:bucket' }],
  },
  {
    baseUrl: 'http://127.0.0.1:8080',
    recovery: coordinator,
    fetch: async (url, init) => {
      assert.equal(new URL(url).pathname, '/api/count/main');
      assert.equal(init.headers[RECOVERY_HEADERS.epoch], 'epoch-2');
      return {
        ok: true,
        status: 200,
        headers: new Map([
          [RECOVERY_HEADERS.build, buildId],
          [RECOVERY_HEADERS.runtime, runtimeGen2],
          [RECOVERY_HEADERS.epoch, 'epoch-2'],
        ]),
        async json() { return { ok: true, data: { count: 5 } }; },
      };
    },
  },
);
const readResult = await httpClient.getCount({ params: { bucket: 'main' } });
assert.equal(readResult.count, 5);

// 4. Test useOptimistic state projection & automatic rollback on R1.49 409 Conflict
let conflictTriggered = 0;
const opt = useOptimistic(
  { count: 10 },
  (state, patch) => ({ count: state.count + (patch.delta || 0) }),
  { onEpochConflict: () => { conflictTriggered += 1; } },
);
opt.applyOptimistic({ delta: 3 }, 'm-1');
assert.equal(opt.getState().count, 13);
assert.equal(opt.getAuthoritativeState().count, 10);
opt.commit({ count: 13 }, 'm-1');
assert.equal(opt.getAuthoritativeState().count, 13);

const conflictOutcome = await opt.executeMutation(
  { delta: 7 },
  async () => {
    throw Object.assign(new Error('NEXOS_RECOVERY_EPOCH_MISMATCH'), {
      code: 'NEXOS_RECOVERY_EPOCH_MISMATCH',
      status: 409,
    });
  },
);
assert.equal(conflictOutcome.ok, false);
assert.equal(conflictOutcome.rolledBack, true);
assert.equal(conflictOutcome.epochConflict, true);
assert.equal(opt.getState().count, 13);
assert.equal(conflictTriggered, 1);

// 5. Test OfflineMutationQueue FIFO replay and epoch conflict rollback
const offlineOpt = useOptimistic({ balance: 100 }, (s, p) => ({ balance: s.balance + p.amount }));
const offlineQueue = new OfflineMutationQueue({
  optimistic: offlineOpt,
  online: false,
  actionClient: {
    credit: async ({ body }) => {
      if (body.triggerConflict) {
        throw Object.assign(new Error('NEXOS_RECOVERY_EPOCH_MISMATCH'), {
          code: 'NEXOS_RECOVERY_EPOCH_MISMATCH',
          status: 409,
        });
      }
      return { data: { balance: offlineOpt.getAuthoritativeState().balance + body.amount } };
    },
  },
});
offlineQueue.enqueue('credit', { body: { amount: 25 }, idempotencyKey: 'off-0001' });
offlineQueue.enqueue('credit', { body: { amount: 50 }, idempotencyKey: 'off-0002' });
assert.equal(offlineOpt.getState().balance, 175);
assert.equal(offlineOpt.getAuthoritativeState().balance, 100);
offlineQueue.setOnline(true);
const flushOk = await offlineQueue.flush();
assert.equal(flushOk.ok, true);
assert.equal(flushOk.flushed, 2);
assert.equal(offlineOpt.getAuthoritativeState().balance, 175);

offlineQueue.setOnline(false);
offlineQueue.enqueue('credit', { body: { amount: 999, triggerConflict: true }, idempotencyKey: 'off-0003' });
assert.equal(offlineOpt.getState().balance, 1174);
offlineQueue.setOnline(true);
const flushConflict = await offlineQueue.flush();
assert.equal(flushConflict.ok, false);
assert.equal(flushConflict.rolledBack, true);
assert.equal(offlineOpt.getState().balance, 175);

// 6. Test Nested Layout Diff, Parallel Slots, SpeculativePrefetchRouter, Suspense Swap & Flight Stream
const layoutOutlet = new MockElement('div', { 'data-nexos-layout-outlet': 'project-shell' });
layoutOutlet.innerHTML = '<article data-page="settings">Settings</article>';
const sidebarSlot = new MockElement('aside', { 'data-nexos-slot': '@sidebar' });
sidebarSlot.innerHTML = '<ul><li>Settings Nav</li></ul>';
const suspenseDiv = new MockElement('div', { 'data-nexos-suspense': 'B1' });
suspenseDiv.innerHTML = '<span>Loading...</span>';
const suspenseTpl = new MockElement('template', { 'data-nexos-boundary': 'B1' });
suspenseTpl.innerHTML = '<strong>Resolved Metrics!</strong>';

const v2Doc = {
  querySelector(sel) {
    if (sel === '[data-nexos-layout-outlet="project-shell"]') return layoutOutlet;
    if (sel === '[data-nexos-slot="@sidebar"]') return sidebarSlot;
    if (sel === '[data-nexos-suspense="B1"]') return suspenseDiv;
    if (sel === 'template[data-nexos-boundary="B1"]') return suspenseTpl;
    return null;
  },
};

const diffRes = applyPartialLayoutDiff(v2Doc, {
  pivotLayoutId: 'project-shell',
  targetOutletSelector: '[data-nexos-layout-outlet="project-shell"]',
  swappedLeafHtml: '<article data-page="metrics">Metrics Leaf</article>',
  updatedSlots: { '@sidebar': '<ul><li>Metrics Nav</li></ul>' },
  preservedLayoutIds: ['root', 'project-shell'],
  preservedIslands: ['project-nav-island'],
  toRouteId: 'project-metrics',
});
assert.equal(diffRes.applied, true);
assert.equal(layoutOutlet.innerHTML, '<article data-page="metrics">Metrics Leaf</article>');
assert.equal(sidebarSlot.innerHTML, '<ul><li>Metrics Nav</li></ul>');

const swapRes = applySuspenseTemplateSwap(v2Doc, 'B1');
assert.equal(swapRes.swapped, true);
assert.equal(suspenseDiv.innerHTML, '<strong>Resolved Metrics!</strong>');
assert.equal(suspenseDiv.getAttribute('data-nexos-suspense-resolved'), 'true');

const flightRows = parseFlightStream(
  '0:G:{"buildId":"abc","epoch":"epoch-2","routeId":"project-metrics"}\n' +
  '1:L:{"pivotLayoutId":"project-shell","swappedLeafHtml":"<article>Metrics</article>"}\n' +
  '2:S:{"boundaryId":"B2","html":"<div>Fast QPS</div>"}\n',
);
assert.equal(flightRows.length, 3);
assert.equal(flightRows[0].kind, 'G');
assert.equal(flightRows[1].payload.pivotLayoutId, 'project-shell');
assert.equal(flightRows[2].payload.boundaryId, 'B2');

const prefetcher = new SpeculativePrefetchRouter({
  runtime: {
    currentState: { pathname: '/projects/1/settings' },
    generation: { buildId, runtimeId: runtimeGen2, epoch: 'epoch-2' },
    document: v2Doc,
    window: { location: { origin: 'http://127.0.0.1:8080' } },
  },
  fetch: async (url, init) => {
    assert.equal(init.headers['x-nexos-from-path'], '/projects/1/settings');
    return {
      ok: true,
      status: 200,
      async json() {
        return {
          kind: 'nexos.navigation-response',
          buildId,
          routeId: 'project-metrics',
          layoutDiff: {
            pivotLayoutId: 'project-shell',
            targetOutletSelector: '[data-nexos-layout-outlet="project-shell"]',
            swappedLeafHtml: '<article data-page="metrics">Prefetched Metrics Leaf</article>',
            updatedSlots: { '@sidebar': '<ul><li>Prefetched Sidebar</li></ul>' },
            preservedLayoutIds: ['root', 'project-shell'],
            preservedIslands: ['project-nav-island'],
            toRouteId: 'project-metrics',
          },
        };
      },
    };
  },
});
const prefRes = await prefetcher.prefetch('/projects/1/metrics');
assert.equal(prefRes.ok, true);
assert.equal(prefRes.cached, false);
const cachedPrefRes = await prefetcher.prefetch('/projects/1/metrics');
assert.equal(cachedPrefRes.cached, true);
await prefetcher.navigate('/projects/1/metrics');
assert.equal(layoutOutlet.innerHTML, '<article data-page="metrics">Prefetched Metrics Leaf</article>');

runtime.dispose();
process.stdout.write('@rawgo/frontend/nexos v0.2.0 browser runtime, nested layouts, suspense, optimistic UI, offline queue, and Flight parser: OK\n');
