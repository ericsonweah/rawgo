'use strict';

import test from 'node:test';
import assert from 'node:assert/strict';
import { setTimeout as delay } from 'node:timers/promises';
import {
  signal,
  computed,
  effect,
  reactive,
  flushSync,
  createReactiveRuntime,
  RuntimeScope,
  RuntimeConfiguration,
  RuntimeErrorHandler,
  ReactiveError,
  Scheduler,
  HookBus,
  PluginManager,
  Portal,
  DomRenderer,
  MorphCoordinator,
  AssetManager,
  createEnterpriseRouter,
  route,
  RadixRouteTable,
  Resource,
  ResourceCache,
  PersistenceManager,
  MemoryPersistenceDriver,
  OfflineQueue,
  HydrationRuntime,
  HydrationManifest,
  EventReplayBuffer,
  SsrRuntime,
  LiveConnection,
  LiveRuntime,
  encodeLiveEnvelope,
  UrlPolicy,
  DomSanitizer,
  ReactiveSecurityPolicy,
  TraceContext,
  LongTaskObserver,
  FrontendStudioRuntime,
  FrontendApplicationInspector,
  FrontendLifecycleInspector,
  defineComponent,
  ComponentInstance,
} from '../../index.js';
import { applyDirectivesTree, registerDirective } from '../../libs/directives.js';
import { rtransition } from '../../directives/directives-extra.js';
import { hydrateBladeView, hydrateIslands, disposeBladeView } from '../../isomorphic/hydrateBladeView.js';
import { AckTrackerPlugin } from '../../libs/ws/qos/plugins/AckTrackerPlugin.js';
import { createReactiveComponentDomHarness } from '../../testing/ReactiveComponentDomHarness.js';

function createDomEnvironment(initialBodyHtml = '') {
  let dom = null;
  return {
    get document() { return dom.document; },
    get window() { return dom.window; },
    installGlobals() {
      dom = createReactiveComponentDomHarness();
      if (initialBodyHtml) dom.document.body.innerHTML = initialBodyHtml;
    },
    restoreGlobals() {
      dom?.restore();
    },
  };
}

// ============================================================================
// SECTION 7: REACTIVITY CORE, SCHEDULER, RUNTIME & LIFECYCLE
// ============================================================================

test('Section 7.1: 6-step untracked computed branch-switching + tracked subscriber + disposal', () => {
  const useLeft = signal(true);
  const left = signal(10);
  const right = signal(100);
  let evaluations = 0;

  const branchValue = computed(() => {
    evaluations += 1;
    return useLeft() ? left() : right();
  });

  // Step 1: Read computed repeatedly outside any tracking effect
  assert.equal(branchValue(), 10);
  assert.equal(branchValue(), 10);
  assert.equal(evaluations, 1);

  // Inactive branch write must not mark dirty or recompute
  right.set(200);
  assert.equal(branchValue(), 10);
  assert.equal(evaluations, 1);

  // Active branch write must recompute on next untracked read
  left.set(20);
  assert.equal(branchValue(), 20);
  assert.equal(evaluations, 2);

  // Step 2: Flip branch condition and read again outside any effect
  useLeft.set(false);
  assert.equal(branchValue(), 200);
  assert.equal(evaluations, 3);

  // Step 3: Verify inactive branch ('left') writes do NOT trigger recomputation, while active ('right') writes DO
  left.set(30);
  assert.equal(branchValue(), 200);
  assert.equal(evaluations, 3);

  right.set(300);
  assert.equal(branchValue(), 300);
  assert.equal(evaluations, 4);

  // Step 4 & 5: Attach a tracked effect subscriber while performing untracked reads and branch switches
  const observed = [];
  const stopEffect = effect(() => {
    observed.push(branchValue());
  }, { immediate: true });

  assert.deepEqual(observed, [300]);
  assert.equal(evaluations, 4);

  // Write to inactive branch ('left') while tracked effect is active -> zero evaluations, zero effect runs
  left.set(40);
  flushSync();
  assert.deepEqual(observed, [300]);
  assert.equal(evaluations, 4);

  // Switch branch back to left and read untracked before flushSync
  useLeft.set(true);
  assert.equal(branchValue(), 40);
  flushSync();
  assert.deepEqual(observed, [300, 40]);
  assert.equal(evaluations, 5);

  // Write to right (now inactive) -> zero evaluations
  right.set(400);
  flushSync();
  assert.equal(branchValue(), 40);
  assert.equal(evaluations, 5);

  // Step 6: Dispose computed and effect; verify all source subscriber sets are empty
  stopEffect();
  branchValue.stop();
  assert.equal(useLeft._node.subs.size, 0);
  assert.equal(left._node.subs.size, 0);
  assert.equal(right._node.subs.size, 0);

  const evaluationsBeforeAfterDispose = evaluations;
  useLeft.set(false);
  left.set(999);
  right.set(999);
  flushSync();
  assert.equal(evaluations, evaluationsBeforeAfterDispose);
});

test('Section 7.1: cyclic computed throws deterministic REACTIVE_COMPUTED_CYCLE error', () => {
  let a;
  let b;
  a = computed(() => b());
  b = computed(() => a());

  assert.throws(
    () => a(),
    (error) => error && error.code === 'REACTIVE_COMPUTED_CYCLE' && /Cyclic computed dependency detected/.test(error.message)
  );
  a.stop();
  b.stop();
});

test('Section 7.1: runaway mutually-triggering effects are bounded and report REACTIVE_EFFECT_CYCLE', () => {
  const a = signal(0);
  const b = signal(0);
  const errors = [];

  const stopA = effect(() => {
    const val = a();
    if (val < 500) b.set(val + 1);
  }, {
    immediate: true,
    onError: (err) => errors.push(err),
  });

  const stopB = effect(() => {
    const val = b();
    if (val > 0 && val < 500) a.set(val + 1);
  }, {
    immediate: true,
    onError: (err) => errors.push(err),
  });

  flushSync();
  stopA();
  stopB();
  assert.ok(errors.some((err) => err && err.code === 'REACTIVE_EFFECT_CYCLE'));
});

test('Section 7.1: reactive proxy preserves ES non-configurable non-writable property invariants', () => {
  const raw = {};
  Object.defineProperty(raw, 'locked', {
    value: { nested: 1 },
    writable: false,
    configurable: false,
    enumerable: true,
  });
  const proxy = reactive(raw);
  assert.equal(proxy.locked, raw.locked);
});

test('Section 7.1: computed and effect accept options object and priority upgrading avoids duplicate lane runs', () => {
  const s = signal(1);
  const parity = computed(() => s() % 2, {
    equals: (a, b) => a === b,
  });
  let runs = 0;
  const stop = effect(() => {
    parity();
    runs += 1;
  }, { priority: 'normal', immediate: true });

  assert.equal(runs, 1);
  s.set(3); // same parity (1 === 1)
  flushSync();
  assert.equal(runs, 1);
  s.set(4); // parity changes to 0
  flushSync();
  assert.equal(runs, 2);
  stop();
  parity.stop();
});

test('Section 7.2: Scheduler multi-owner keyed task survives single-owner cancellation and promotes lanes', async () => {
  const scheduler = new Scheduler();
  const ownerA = { id: 'ownerA' };
  const ownerB = { id: 'ownerB' };
  const controllerA = new AbortController();
  let executions = 0;

  let releaseBlocker;
  const blocker = new Promise((resolve) => { releaseBlocker = resolve; });
  const runningBlocker = scheduler.schedule(async () => {
    await blocker;
  }, { lane: 'immediate' });

  await Promise.resolve();

  const taskA = scheduler.schedule(() => {
    executions += 1;
    return 'shared-result';
  }, { key: 'shared-key', lane: 'background', owner: ownerA, signal: controllerA.signal });

  const taskB = scheduler.schedule(() => {
    executions += 1;
    return 'shared-result';
  }, { key: 'shared-key', lane: 'user-blocking', owner: ownerB });

  assert.equal(taskA, taskB);
  assert.equal(taskB.lane, 'user-blocking');

  // Cancel ownerA and abort callerA's signal -> taskB must STILL survive for ownerB!
  controllerA.abort();
  scheduler.cancelOwner(ownerA);

  releaseBlocker();
  await runningBlocker.promise;
  await scheduler.flushAll();

  assert.equal(await taskB.promise, 'shared-result');
  assert.equal(executions, 1);
  await scheduler.close();
});

test('Section 7.2: Scheduler agingMs promotes starved low-priority tasks ahead of newer tasks', async () => {
  const scheduler = new Scheduler({ agingMs: 5 });
  const order = [];

  let releaseFirst;
  const firstGate = new Promise((resolve) => { releaseFirst = resolve; });
  const first = scheduler.schedule(async () => {
    await firstGate;
  }, { lane: 'immediate' });

  await Promise.resolve();

  const backgroundJob = scheduler.schedule(() => {
    order.push('background-aged');
  }, { lane: 'background' });

  await delay(12);

  const normalJob = scheduler.schedule(() => {
    order.push('normal-new');
  }, { lane: 'normal' });

  releaseFirst();
  await first.promise;
  await scheduler.flushAll();
  await Promise.all([backgroundJob.promise, normalJob.promise]);
  assert.deepEqual(order, ['background-aged', 'normal-new']);
  await scheduler.close();
});

test('Section 7.3: Closed RuntimeScope immediately disposes rejected registrations before throwing', async () => {
  const scope = new RuntimeScope({ name: 'test-closed' });
  await scope.close();

  let ownedDisposed = 0;
  assert.throws(() => {
    scope.own({ dispose() { ownedDisposed += 1; } });
  }, /closed/);
  assert.equal(ownedDisposed, 1);

  let observerDisconnected = 0;
  assert.throws(() => {
    scope.observer({ disconnect() { observerDisconnected += 1; } });
  }, /closed/);
  assert.equal(observerDisconnected, 1);

  let effectCleanup = 0;
  assert.throws(() => {
    scope.effect({ stop() { effectCleanup += 1; } });
  }, /closed/);
  assert.equal(effectCleanup, 1);
});

test('Section 7.3: ReactiveRuntime allows boot retry after failed boot, owns runtime.computed, and blocks proto keys', async () => {
  let shouldFail = true;
  const runtime = createReactiveRuntime({
    profile: 'test',
    assets: { document: null },
    plugins: { errorPolicy: 'throw' },
  });
  await runtime.use({
    name: 'flaky-boot-plugin',
    setup(ctx) {
      ctx.hook('runtime:boot', () => {
        if (shouldFail) throw new Error('boot failure');
      });
    },
  });

  await assert.rejects(runtime.boot(), /boot failure/);
  assert.equal(runtime.state, 'failed');

  shouldFail = false;
  await runtime.boot();
  assert.equal(runtime.state, 'running');

  const base = runtime.signal(5, { name: 'base' });
  let calcRuns = 0;
  const doubled = runtime.computed(() => {
    calcRuns += 1;
    return base() * 2;
  });
  assert.equal(doubled(), 10);

  // Restore signals ignores prototype pollution keys
  runtime.restoreSignals(JSON.parse('{"__proto__":{"polluted":true},"base":9}'));
  assert.equal(({}).polluted, undefined);
  assert.equal(base(), 9);
  assert.equal(doubled(), 18);

  await runtime.close();
  const runsAtClose = calcRuns;
  base.set(20);
  assert.equal(calcRuns, runsAtClose);
});

test('Section 7.3: PluginManager rolls back hooks on failed late use() and aggregates close errors; HookBus once wildcard cleans up', async () => {
  const runtime = createReactiveRuntime({ profile: 'test', assets: { document: null } });
  await runtime.boot();

  await assert.rejects(
    runtime.use({
      name: 'broken-late-plugin',
      setup(ctx) {
        ctx.hook('custom:event', () => 'should-not-run');
        throw new Error('setup exploded');
      },
    }),
    /setup exploded/
  );

  assert.deepEqual(await runtime.plugins.hooks.emit('custom:event'), []);

  const pm = new PluginManager(runtime);
  await pm.use({ name: 'p1', teardown() { throw new Error('p1-close-err'); } });
  await pm.use({ name: 'p2', teardown() { throw new Error('p2-close-err'); } });
  await assert.rejects(pm.close(), (err) => err instanceof AggregateError && err.errors.length === 2);

  const bus = new HookBus();
  let wildcardCalls = 0;
  bus.on('*', () => { wildcardCalls += 1; }, { once: true });
  await bus.emit('first');
  await bus.emit('second');
  assert.equal(wildcardCalls, 1);

  await runtime.close();
});

// ============================================================================
// SECTION 8: COMPONENTS, DIRECTIVES, DOM RENDERING & MORPHING
// ============================================================================

test('Section 8: libs/directives.js supports r-if, r-show, r-bind, r-model, r-on modifiers, r-for, and custom directives', async () => {
  const env = createDomEnvironment('<div></div>');
  env.installGlobals();
  try {
    const root = env.document.createElement('div');
    root.innerHTML = `<p r-if="visible" r-text="label"></p><span r-show="shown" r-bind:data-code="code"></span><input r-model="query" /><button r-on:click.prevent="increment">+</button><ul><li r-for="listSpec"></li></ul><em r-badge="badgeText"></em>`;
    env.document.body.appendChild(root);

    let customDisposed = 0;
    registerDirective('badge', ({ el, evaluate, effect: dirEffect }) => {
      const stop = dirEffect(() => {
        el.setAttribute('data-badge', String(evaluate()));
      });
      return () => {
        customDisposed += 1;
        stop();
      };
    });

    const visible = signal(true);
    const shown = signal(false);
    const label = signal('Hello');
    const code = signal('C-42');
    const query = signal('initial');
    const items = signal(['a', 'b']);
    const badgeText = signal('new');
    let clicks = 0;

    const scope = {
      visible,
      shown,
      label,
      code,
      query,
      badgeText,
      listSpec: {
        each: items,
        key: (item) => item,
        render: (item) => {
          const li = env.document.createElement('li');
          li.textContent = item;
          return li;
        },
      },
      increment() { clicks += 1; },
    };

    const dispose = applyDirectivesTree(root, scope);
    flushSync();
    await delay(5);

    assert.equal(root.querySelector('p')?.textContent, 'Hello');
    assert.equal(root.querySelector('span')?.style.display, 'none');
    assert.equal(root.querySelector('span')?.getAttribute('data-code'), 'C-42');
    assert.equal(root.querySelector('input')?.value, 'initial');
    assert.equal(root.querySelectorAll('li').length, 2);
    assert.equal(root.querySelector('em')?.getAttribute('data-badge'), 'new');

    // Toggle r-if and r-show
    visible.set(false);
    shown.set(true);
    items.set(['a', 'b', 'c']);
    flushSync();
    await delay(5);

    assert.equal(root.querySelector('p'), null);
    assert.equal(root.querySelector('span')?.style.display, '');
    assert.equal(root.querySelectorAll('li').length, 3);

    // Two-way r-model
    const input = root.querySelector('input');
    input.value = 'updated-query';
    input.dispatchEvent(new env.window.Event('input', { bubbles: true }));
    assert.equal(query(), 'updated-query');

    // r-on:click.prevent
    const btn = root.querySelector('button');
    const clickEvent = new env.window.Event('click', { bubbles: true, cancelable: true });
    btn.dispatchEvent(clickEvent);
    assert.equal(clicks, 1);

    dispose();
    assert.equal(customDisposed, 1);
  } finally {
    env.restoreGlobals();
  }
});

test('Section 8: ComponentInstance protects target from superseded instance teardown and supports Shadow DOM', async () => {
  const env = createDomEnvironment('<div id="host"></div><div id="shadow-host"></div>');
  env.installGlobals();
  try {
    const runtime = createReactiveRuntime({ profile: 'test', assets: { document: env.document } });
    await runtime.boot();
    const host = env.document.getElementById('host');

    const firstDef = defineComponent({
      name: 'first-comp',
      render: () => 'First',
    });
    const secondDef = defineComponent({
      name: 'second-comp',
      render: () => 'Second',
    });

    const c1 = new ComponentInstance(firstDef, { runtime });
    const c2 = new ComponentInstance(secondDef, { runtime });

    await c1.mount(host);
    assert.equal(host.textContent, 'First');

    await c2.mount(host);
    assert.equal(host.textContent, 'Second');

    // Closing superseded c1 must NOT wipe out c2's DOM on host!
    await c1.close();
    assert.equal(host.textContent, 'Second');
    await c2.close();

    // Shadow DOM support
    const shadowHost = env.document.getElementById('shadow-host');
    let attachedShadow = null;
    shadowHost.attachShadow = (init) => {
      attachedShadow = env.document.createElement('div');
      attachedShadow.mode = init.mode;
      shadowHost.shadowRoot = attachedShadow;
      return attachedShadow;
    };

    const shadowDef = defineComponent({
      name: 'shadow-comp',
      shadow: { mode: 'open' },
      render: () => 'Shadow Content',
    });
    const shadowInstance = new ComponentInstance(shadowDef, { runtime });
    await shadowInstance.mount(shadowHost);
    assert.equal(attachedShadow.textContent, 'Shadow Content');
    await shadowInstance.close();
    await runtime.close();
  } finally {
    env.restoreGlobals();
  }
});

test('Section 8: Portal binds to RuntimeScope, DomRenderer sanitizes non-morph HTML, and MorphCoordinator syncs boolean props & IME', async () => {
  const env = createDomEnvironment('<div id="portal-target"></div><div id="render-target"></div>');
  env.installGlobals();
  try {
    const scope = new RuntimeScope({ name: 'portal-scope' });
    const portalTarget = env.document.getElementById('portal-target');
    const portal = new Portal(portalTarget);
    portal.mount('Teleported text', scope);
    assert.equal(portalTarget.childNodes.length, 1);

    await scope.close();
    assert.equal(portalTarget.childNodes.length, 0);
    assert.throws(() => portal.mount('Rejected', scope), /closed/);

    // DomRenderer with morph: false still sanitizes untrusted HTML strings
    const renderer = new DomRenderer();
    const renderTarget = env.document.getElementById('render-target');
    await renderer.render('<p>Safe</p><script>window.__xss = 1;</script>', renderTarget, { morph: false });
    assert.equal(renderTarget.querySelector('script'), null);
    assert.equal(renderTarget.querySelector('p')?.textContent, 'Safe');

    // MorphCoordinator syncs boolean properties and respects IME composition
    const morph = new MorphCoordinator();
    const formContainer = env.document.createElement('div');
    formContainer.innerHTML = '<input id="field" disabled="disabled" readonly="readonly" /><button id="btn" disabled="disabled">Go</button>';
    const input = formContainer.querySelector('#field');
    const btn = formContainer.querySelector('#btn');
    assert.equal(input.disabled, true);
    assert.equal(input.readOnly, true);
    assert.equal(btn.disabled, true);

    // Simulate active IME composition on input
    input.value = 'nihongo-composing';
    input._rnComposing = true;

    const nextContainer = env.document.createElement('div');
    nextContainer.innerHTML = '<input id="field" value="server-overwrite" /><button id="btn">Go</button>';
    await morph.morph(formContainer, nextContainer, { fallback: false });
    assert.equal(input.disabled, false);
    assert.equal(input.readOnly, false);
    assert.equal(btn.disabled, false);
    assert.equal(input.value, 'nihongo-composing');

    input._rnComposing = false;
    const finalContainer = env.document.createElement('div');
    finalContainer.innerHTML = '<input id="field" value="server-clean" /><button id="btn">Go</button>';
    await morph.morph(formContainer, finalContainer, { fallback: false, preserveDirty: false });
    assert.equal(input.value, 'server-clean');
  } finally {
    env.restoreGlobals();
  }
});

test('Section 8: rtransition respects prefers-reduced-motion and cleans up on dispose', () => {
  const env = createDomEnvironment('<div id="box"></div>');
  env.installGlobals();
  const originalMatchMedia = globalThis.matchMedia;
  try {
    globalThis.matchMedia = () => ({ matches: true });
    const box = env.document.getElementById('box');
    const dispose = rtransition(box, 'fade');
    assert.equal(box.classList.contains('rnr-fade-enter'), false);
    assert.equal(box.classList.contains('rnr-fade-enter-active'), false);
    dispose();
  } finally {
    globalThis.matchMedia = originalMatchMedia;
    env.restoreGlobals();
  }
});

// ============================================================================
// SECTION 9: ASSETS, HEAD MANAGEMENT & ROUTING
// ============================================================================

test('Section 9: Deterministic navigation race (pause A after asset acquisition, complete B, resume A)', async () => {
  for (const mode of ['resolve', 'reject']) {
    const env = createDomEnvironment('<main id="app"></main>');
    env.installGlobals();
    try {
      const unloaded = [];
      const assets = new AssetManager({
        document: env.document,
        loaders: {
          style: async (descriptor) => ({ id: descriptor.id, remove: () => unloaded.push(descriptor.id) }),
          script: async (descriptor) => ({ id: descriptor.id, remove: () => unloaded.push(descriptor.id) }),
        },
      });
      const runtime = createReactiveRuntime({ profile: 'test', assets });
      await runtime.boot();

      let releaseA;
      const gateA = new Promise((resolve) => { releaseA = resolve; });
      let aEnteredLoader = null;
      const aPaused = new Promise((resolve) => { aEnteredLoader = resolve; });

      const sharedAsset = {
        id: 'shared-css',
        type: 'style',
        url: '/shared.css',
        unload: 'when-unused',
      };
      const exclusiveAssetA = {
        id: 'only-a-css',
        type: 'style',
        url: '/only-a.css',
        unload: 'when-unused',
      };

      const router = createEnterpriseRouter({
        runtime,
        outlet: env.document.getElementById('app'),
        routes: [
          route('/a')
            .name('route.a')
            .assets([sharedAsset, exclusiveAssetA])
            .head({ title: 'Title A', meta: [{ name: 'page', content: 'A' }] })
            .loader(async () => {
              aEnteredLoader();
              await gateA;
              if (mode === 'reject') throw new Error('Loader A failed late');
              return { label: 'View A' };
            })
            .component({ render: (ctx) => `View A: ${ctx.data?.label}` })
            .build(),
          route('/b')
            .name('route.b')
            .assets([sharedAsset])
            .head({ title: 'Title B', meta: [{ name: 'page', content: 'B' }] })
            .loader(async () => ({ label: 'View B' }))
            .component({ render: (ctx) => `View B: ${ctx.data?.label}` })
            .build(),
        ],
      });

      // 1. Start navigation A and pause it after route asset acquisition (inside loader)
      const navA = router.navigate('/a', { history: false, scroll: false });
      await aPaused;

      // 2. Start navigation B and allow B to complete
      const navB = await router.navigate('/b', { history: false, scroll: false });
      assert.equal(navB.route.path, '/b');
      assert.equal(router.current().path, '/b');

      // 3. Resume navigation A
      releaseA();
      if (mode === 'reject') {
        await navA.catch(() => {});
      } else {
        await navA;
      }

      // 4. Verify B's active route, DOM output, head tags, and shared assets remain intact while A's exclusive asset was released
      assert.equal(router.current().path, '/b');
      assert.equal(env.document.title, 'Title B');
      assert.ok(unloaded.includes('only-a-css'), 'Exclusive asset A must be unloaded on rollback');
      assert.ok(!unloaded.includes('shared-css'), 'Shared asset used by B must NOT be unloaded');

      await router.close();
      await runtime.close();
    } finally {
      env.restoreGlobals();
    }
  }
});

test('Section 9: Shared asset load survives single-caller abort, and AssetManager aggregates release errors', async () => {
  let releaseLoad;
  const gate = new Promise((resolve) => { releaseLoad = resolve; });

  const assets = new AssetManager({
    document: null,
    loaders: {
      script: async () => {
        await gate;
        return 'loaded-ok';
      },
      style: async (desc) => ({
        remove() {
          throw new Error(`unload-failed:${desc.id}`);
        },
      }),
    },
  });

  const descriptor = {
    id: 'shared-script',
    type: 'script',
    url: '/shared.js',
  };

  const abortA = new AbortController();
  const loadA = assets.load(descriptor, { owner: 'owner-a', signal: abortA.signal });
  const loadB = assets.load(descriptor, { owner: 'owner-b' });

  await Promise.resolve();
  abortA.abort();
  await assert.rejects(loadA, /aborted/i);

  releaseLoad();
  const recordB = await loadB;
  assert.equal(recordB.state, 'loaded');
  assert.equal(recordB.handle, 'loaded-ok');

  // Release error aggregation across multiple failing unloads
  await assets.load({ id: 'bad-1', type: 'style', url: '/b1.css', unload: 'when-unused' }, { owner: 'owner-err' });
  await assets.load({ id: 'bad-2', type: 'style', url: '/b2.css', unload: 'when-unused' }, { owner: 'owner-err' });
  await assert.rejects(assets.release('owner-err'), (err) => err instanceof AggregateError && err.errors.length === 2);

  await assets.close();
});

test('Section 9: EnterpriseRouter popstate guard rejection restores browser URL and KeepAlive enforces maxKeepAlive', async () => {
  const env = createDomEnvironment('<main id="app"></main>');
  env.installGlobals();
  try {
    const runtime = createReactiveRuntime({ profile: 'test', assets: { document: env.document } });
    await runtime.boot();

    const router = createEnterpriseRouter({
      runtime,
      outlet: env.document.getElementById('app'),
      maxKeepAlive: 1,
      routes: [
        route('/one').keepAlive(true).component({ render: () => 'One' }).build(),
        route('/two').keepAlive(true).component({ render: () => 'Two' }).build(),
        route('/three').keepAlive(true).component({ render: () => 'Three' }).build(),
        route('/blocked').beforeEnter(() => false).component({ render: () => 'Blocked' }).build(),
      ],
    });
    await router.start({ navigate: false });

    await router.navigate('/one');
    await router.navigate('/two');
    await router.navigate('/three');
    assert.equal(router.keepAliveCache.size, 1);
    assert.ok(router.keepAliveCache.has('/two'));
    assert.ok(!router.keepAliveCache.has('/one'));

    // Simulate browser popstate to /blocked -> guard rejects -> URL restored to /three
    env.window.history.pushState({}, '', '/blocked');
    env.window.dispatchEvent(new env.window.Event('popstate'));
    await delay(25);
    assert.equal(env.window.location.pathname, '/three');

    await router.close();
    await runtime.close();
  } finally {
    env.restoreGlobals();
  }
});

test('Section 9: RadixRouteTable safely handles malformed percent-encoding without throwing URIError and blocks prototype pollution', () => {
  const table = new RadixRouteTable();
  table.add({ path: '/items/:id', name: 'item' });
  const matched = table.match('/items/%ZZ?__proto__=polluted&safe=ok');
  assert.ok(matched);
  assert.equal(matched.params.id, '%ZZ');
  assert.equal(matched.query.safe, 'ok');
  assert.equal(({}).polluted, undefined);
});

// ============================================================================
// SECTION 10: DATA LAYER, CACHING, PERSISTENCE & OFFLINE QUEUE
// ============================================================================

test('Section 10: Deterministic Resource stale-result regression (both returned result and stored state)', async () => {
  const cache = new ResourceCache();
  let call = 0;
  let releaseA;
  const gateA = new Promise((resolve) => { releaseA = resolve; });
  let aStarted;
  const startedA = new Promise((resolve) => { aStarted = resolve; });

  const resource = new Resource(async () => {
    const id = ++call;
    if (id === 1) {
      aStarted();
      await gateA;
      return 'stale-from-A';
    }
    return 'fresh-from-B';
  }, { key: 'profile-doc', cache, ttlMs: 60_000 });

  // 1. Start load A and pause it
  const promiseA = resource.load({ force: true });
  await startedA;

  // 2. Invalidate resource and complete load B with new authoritative data
  resource.invalidate();
  const resultB = await resource.load({ force: true });
  assert.equal(resultB, 'fresh-from-B');
  assert.equal(resource.data(), 'fresh-from-B');

  // 3. Resume load A
  releaseA();
  const resultA = await promiseA;

  // 4. Verify BOTH returned result of A and stored state reflect authoritative fresh data
  assert.equal(resultA, 'fresh-from-B');
  assert.equal(resource.data(), 'fresh-from-B');
  assert.equal(cache.get('profile-doc')?.value, 'fresh-from-B');
  resource.close();
});

test('Section 10: Resource.mutate rollback on empty cache removes optimistic entry and restores undefined', async () => {
  const cache = new ResourceCache();
  const resource = new Resource(async () => 'server', { key: 'empty-start', cache });
  assert.equal(resource.data(), undefined);

  await assert.rejects(
    resource.mutate('optimistic-value', {
      commit: async () => {
        throw new Error('commit rejected');
      },
    }),
    /commit rejected/
  );

  assert.equal(resource.data(), undefined);
  assert.equal(cache.get('empty-start'), undefined);
  resource.close();
});

test('Section 10: User/session/tenant separation across ResourceCache, PersistenceManager, and OfflineQueue', async () => {
  const sharedDriver = new MemoryPersistenceDriver();
  const tenantAPersistence = new PersistenceManager({ driver: sharedDriver, namespace: 'tenant-A' });
  const tenantBPersistence = new PersistenceManager({ driver: sharedDriver, namespace: 'tenant-B' });

  const queueA = new OfflineQueue({ persistence: tenantAPersistence, key: 'actions' });
  const queueB = new OfflineQueue({ persistence: tenantBPersistence, key: 'actions' });

  await queueA.enqueue({ user: 'alice', action: 'update-secret' });
  await queueB.enqueue({ user: 'bob', action: 'read-feed' });

  const cache = new ResourceCache();
  cache.set('tenant-A:profile', { name: 'Alice' }, { tags: ['tenant-A'] });
  cache.set('tenant-B:profile', { name: 'Bob' }, { tags: ['tenant-B'] });

  // Logout / clear tenant A
  cache.invalidateTag('tenant-A');
  await queueA.clear();
  await tenantAPersistence.clear();

  assert.equal(cache.get('tenant-A:profile'), undefined);
  assert.deepEqual(cache.get('tenant-B:profile')?.value, { name: 'Bob' });
  assert.equal(queueA.items.length, 0);
  assert.equal(queueB.items.length, 1);
  assert.equal(queueB.items[0].payload.user, 'bob');
});

// ============================================================================
// SECTION 11: SSR, HYDRATION, EVENT REPLAY & ISOMORPHIC BRIDGE
// ============================================================================

test('Section 11: Concurrent overlapping SSR requests on a shared ReactiveRuntime do not leak signals, head, or assets', async () => {
  const sharedRuntime = createReactiveRuntime({ profile: 'test', assets: { document: null } });
  await sharedRuntime.boot();
  const ssr = new SsrRuntime({ runtime: sharedRuntime });

  const renderRequest = async (tenantId, waitMs) => {
    return ssr.render(async ({ runtime }) => {
      const tenantSignal = runtime.signal(tenantId, { name: 'activeTenant' });
      await delay(waitMs);
      assert.equal(tenantSignal(), tenantId);
      assert.equal(runtime.snapshotSignals().activeTenant, tenantId);
      return `<div data-tenant="${tenantSignal()}">${tenantId}</div>`;
    }, {
      url: `/${tenantId}`,
      head: { title: `Title ${tenantId}` },
    });
  };

  const [resA, resB, resC] = await Promise.all([
    renderRequest('tenant-1', 20),
    renderRequest('tenant-2', 5),
    renderRequest('tenant-3', 12),
  ]);

  assert.ok(resA.html.includes('data-tenant="tenant-1"'));
  assert.ok(resA.head.includes('<title>Title tenant-1</title>'));
  assert.ok(!resA.html.includes('tenant-2'));

  assert.ok(resB.html.includes('data-tenant="tenant-2"'));
  assert.ok(resB.head.includes('<title>Title tenant-2</title>'));

  assert.ok(resC.html.includes('data-tenant="tenant-3"'));
  assert.ok(resC.head.includes('<title>Title tenant-3</title>'));

  await ssr.close();
  await sharedRuntime.close();
});

test('Section 11: EventReplayBuffer never captures or replays sensitive form input values or keystrokes', () => {
  const env = createDomEnvironment(`
    <div id="island" data-rn-hydrate="auth-island">
      <input id="user" name="username" type="text" value="alice" />
      <input id="pass" name="password" type="password" value="super-secret" />
      <input id="token" name="csrf_token" type="hidden" value="tok-123" />
      <input id="card" autocomplete="cc-number" value="4111222233334444" />
      <input id="custom-sec" data-rn-sensitive="true" value="private-note" />
    </div>
  `);
  env.installGlobals();
  try {
    const island = env.document.getElementById('island');
    const replay = new EventReplayBuffer();
    replay.start(env.document);

    const userEl = env.document.getElementById('user');
    const passEl = env.document.getElementById('pass');
    const tokenEl = env.document.getElementById('token');
    const cardEl = env.document.getElementById('card');
    const customEl = env.document.getElementById('custom-sec');

    replay.capture({ target: userEl, type: 'input', key: 'a', code: 'KeyA' });
    replay.capture({ target: passEl, type: 'input', key: 's', code: 'KeyS' });
    replay.capture({ target: tokenEl, type: 'change' });
    replay.capture({ target: cardEl, type: 'input' });
    replay.capture({ target: customEl, type: 'keydown', key: 'x', code: 'KeyX' });

    const serializedEvents = JSON.stringify(replay.events);
    assert.ok(serializedEvents.includes('alice'));
    assert.ok(!serializedEvents.includes('super-secret'));
    assert.ok(!serializedEvents.includes('tok-123'));
    assert.ok(!serializedEvents.includes('4111222233334444'));
    assert.ok(!serializedEvents.includes('private-note'));
    assert.equal(replay.events[1].key, undefined);
    assert.equal(replay.events[4].key, undefined);

    // Mutate password on DOM and verify replay does not overwrite it
    passEl.value = 'changed-after';
    replay.replay(island);
    assert.equal(passEl.value, 'changed-after');
    replay.close();
  } finally {
    env.restoreGlobals();
  }
});

test('Section 11: Deterministic Hydration Race (start A, pause import & setup, replace with B, complete A)', async () => {
  const env = createDomEnvironment('<div id="root"><div id="island" data-rn-hydrate="widget"></div></div>');
  env.installGlobals();
  try {
    const root = env.document.getElementById('root');
    const island = env.document.getElementById('island');

    let releaseImportA;
    const importGateA = new Promise((resolve) => { releaseImportA = resolve; });
    let releaseSetupA;
    const setupGateA = new Promise((resolve) => { releaseSetupA = resolve; });
    let aEnteredSetup;
    const enteredSetupA = new Promise((resolve) => { aEnteredSetup = resolve; });

    let aCleanedUp = 0;
    let bMounted = 0;

    const manifest = {
      boundaries: [{ id: 'widget', selector: '[data-rn-hydrate="widget"]', module: 'virtual:widget', policy: 'manual' }],
    };

    const runtimeA = {
      security: {
        imports: {
          import: async () => {
            await importGateA;
            return {
              hydrate: async (el) => {
                aEnteredSetup();
                await setupGateA;
                return () => {
                  aCleanedUp += 1;
                };
              },
            };
          },
        },
      },
    };

    const runtimeB = {
      security: {
        imports: {
          import: async () => ({
            hydrate: async (el) => {
              bMounted += 1;
              el.dataset.owner = 'B';
              return () => {};
            },
          }),
        },
      },
    };

    // 1. Start hydration A, advance past import into async hydrate() setup
    const hydrationA = new HydrationRuntime({ runtime: runtimeA, root, manifest });
    const jobA = hydrationA.hydrate('widget', island);
    releaseImportA();
    await enteredSetupA;

    // 2. Replace hydration A on the same root with hydration B and complete B
    const hydrationB = new HydrationRuntime({ runtime: runtimeB, root, manifest });
    const resultB = await hydrationB.hydrate('widget', island);
    assert.equal(resultB, true);
    assert.equal(bMounted, 1);
    assert.equal(island.dataset.owner, 'B');

    // 3. Allow A's async setup to finish
    releaseSetupA();
    const resultA = await jobA;

    // 4. Verify A returned false, did not overwrite B's state, and its late cleanup ran immediately
    assert.equal(resultA, false);
    assert.equal(island.dataset.owner, 'B');
    assert.equal(aCleanedUp, 1);

    await hydrationA.close();
    await hydrationB.close();
  } finally {
    env.restoreGlobals();
  }
});

test('Section 11: disposeBladeView cleans up pending island timers and module cleanups', async () => {
  const env = createDomEnvironment('<div id="blade-root"><div id="isl-1" data-rnr-island="counter"></div></div>');
  env.installGlobals();
  try {
    const root = env.document.getElementById('blade-root');
    let moduleCleaned = 0;

    await hydrateBladeView({
      root,
      moduleUrl: 'virtual:blade-view',
      viewRuntime: {},
      Reactive: { signal },
      loadModule: async () => ({
        hydrate: async () => () => { moduleCleaned += 1; },
      }),
    });

    void hydrateIslands(root, {
      islands: [{ id: 'counter', hydrate: 'idle' }],
    });

    await disposeBladeView(root);
    assert.equal(moduleCleaned, 1);
  } finally {
    env.restoreGlobals();
  }
});

// ============================================================================
// SECTION 12: LIVE TRANSPORT, REALTIME SYNC & STUDIO
// ============================================================================

test('Section 12: Timed-out unsent ACK request is removed from LiveActionQueue and never replayed on reconnect', async () => {
  const sentFrames = [];
  let activeSocket = null;
  class FakeSocket extends EventTarget {
    constructor() {
      super();
      this.readyState = 0;
      activeSocket = this;
    }
    send(frame) {
      sentFrames.push(JSON.parse(frame));
    }
    close() {
      this.readyState = 3;
      this.dispatchEvent(new Event('close'));
    }
  }

  const conn = new LiveConnection({
    url: 'ws://localhost:9999/live',
    WebSocket: FakeSocket,
    actionTimeoutMs: 15,
    heartbeat: false,
    reconnect: false,
  });

  // 1. Queue an ACK-tracked action while disconnected (short timeout) and a non-ACK message
  const timedOutAction = conn.action('comp-1', 'saveSecret', ['val'], { timeoutMs: 15 });
  conn.send('telemetry', { ok: true }, { ack: false });
  assert.equal(conn.queue.length, 2);

  // 2. Wait for ACK timeout rejection
  await assert.rejects(timedOutAction, /timed out/);
  assert.equal(conn.queue.length, 1, 'Timed-out unsent ACK packet must be removed from queue');

  // 3. Connect and flush queue
  const connectPromise = conn.connect();
  activeSocket.readyState = 1;
  activeSocket.dispatchEvent(new Event('open'));
  await connectPromise;

  // 4. Verify timed-out action was NEVER sent on reconnect
  assert.equal(sentFrames.length, 1);
  assert.equal(sentFrames[0].type, 'telemetry');

  // 5. Late ACK for timed-out action emits staleAck instead of resolving
  const staleAcks = [];
  conn.on('staleAck', (pkt) => staleAcks.push(pkt));
  activeSocket.dispatchEvent(new MessageEvent('message', {
    data: encodeLiveEnvelope({ version: 2, id: 'late-1', type: 'ack', ackId: 'non-existent-ack', payload: {} }),
  }));
  assert.equal(staleAcks.length, 1);

  await conn.close();
});

test('Section 12: LiveRuntime rejects late patches and stale generations after component unregister/re-register', async () => {
  const conn = new LiveConnection({ url: 'ws://localhost:9999', heartbeat: false, reconnect: false });
  const live = new LiveRuntime({ connection: conn });

  const compV1 = { state: { count: 1 }, status: 'mounted' };
  const unregisterV1 = live.register('counter', compV1);
  assert.equal(live.components.get('counter').generation, 1);

  // Unregister V1 (simulating navigation away / disposal)
  unregisterV1();

  // Late patch for generation 1 arrives after unregister -> must be ignored and recorded
  const ignoredEvents = [];
  live.on('patchIgnored', (info) => ignoredEvents.push(info));
  const lateRes = await live._patch({ componentId: 'counter', state: { count: 99 } }, { componentId: 'counter', generation: 1 });
  assert.equal(lateRes.applied, false);
  assert.equal(live.ignoredPatches.length, 1);
  assert.equal(ignoredEvents.length, 1);

  // Re-register 'counter' -> generation increments to 2
  const compV2 = { state: { count: 10 }, status: 'mounted' };
  live.register('counter', compV2);
  assert.equal(live.components.get('counter').generation, 2);

  // Stale patch for generation 1 is still rejected!
  const staleGenRes = await live._patch({ componentId: 'counter', state: { count: 500 } }, { componentId: 'counter', generation: 1 });
  assert.equal(staleGenRes.applied, false);
  assert.equal(live.ignoredPatches.length, 2);

  await live.close();
});

test('Section 12: AckTrackerPlugin clears pending entries for both ackId and compact protocol t="a"', () => {
  const plugin = AckTrackerPlugin({ timeoutMs: 10 });
  const retried = [];
  plugin.onSend({ id: 'p1', ack: true });
  plugin.onSend({ id: 'p2', ack: true });

  plugin.onAck({ ackId: 'p1' });
  plugin.onAck({ t: 'a', id: 'p2' });

  plugin.onTimeout(null, { retry: (pkt) => retried.push(pkt.id) });
  assert.deepEqual(retried, []);
});

test('Section 12: FrontendStudioRuntime is opt-in, supports attach/detach/close/reopen, and redacts sensitive data', () => {
  globalThis.RawNode = { reactive: { snapshot: () => ({ apiKey: 'sec-123' }) } };
  try {
    // Default constructor does NOT auto-attach globalThis.RawNode.reactive
    const studio = new FrontendStudioRuntime({
      manifest: {
        buildId: 'b1',
        schemaVersion: 1,
        components: [{ name: 'Auth', secretToken: 'my-secret' }],
      },
    });
    assert.equal(studio.snapshot().runtime, null);
    assert.equal(studio.components()[0].secretToken, '[redacted]');

    // Explicit attach / detach / close / reopen
    studio.attach(globalThis.RawNode.reactive);
    assert.equal(studio.snapshot().runtime.apiKey, '[redacted]');

    studio.detach();
    assert.equal(studio.snapshot().runtime, null);

    studio.close();
    assert.equal(studio.snapshot().closed, true);
    assert.throws(() => studio.attach(globalThis.RawNode.reactive), /closed/);

    studio.reopen(globalThis.RawNode.reactive);
    assert.equal(studio.snapshot().closed, false);
    assert.equal(studio.snapshot().runtime.apiKey, '[redacted]');

    const appInspector = new FrontendApplicationInspector({ runtime: globalThis.RawNode.reactive });
    assert.equal(appInspector.inspect().runtime.apiKey, '[redacted]');

    const lifecycleInspector = new FrontendLifecycleInspector();
    const rec = lifecycleInspector.record('auth', { password: 'hidden-password', user: 'alice' });
    assert.equal(rec.details.password, '[redacted]');
    assert.equal(rec.details.user, 'alice');
  } finally {
    delete globalThis.RawNode;
  }
});

// ============================================================================
// SECTION 13: SECURITY, SANITIZATION & OBSERVABILITY
// ============================================================================

test('Section 13: UrlPolicy blocks protocol-relative URLs and SVG data URLs while allowing safe relative and raster data URLs', () => {
  const policy = new UrlPolicy({ allowDataImages: true });
  assert.equal(policy.sanitize('//evil.example.com/payload.js'), null);
  assert.equal(policy.sanitize('/\\evil.example.com/payload.js'), null);
  assert.equal(policy.sanitize('data:image/svg+xml;base64,PHN2Zz48c2NyaXB0PmFsZXJ0KDEpPC9zY3JpcHQ+PC9zdmc+'), null);
  assert.equal(policy.sanitize('javascript:alert(1)'), null);

  assert.equal(policy.sanitize('/safe/path'), '/safe/path');
  assert.equal(policy.sanitize('./local/path'), './local/path');
  assert.equal(policy.sanitize('../parent/path'), '../parent/path');
  assert.equal(policy.sanitize('#section-2'), '#section-2');
  assert.equal(policy.sanitize('data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAUA'), 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAUA');
});

test('Section 13: DomSanitizer removes dangerous tags (style, link, foreignObject, animate) and sanitizes srcset/ping/data', () => {
  const env = createDomEnvironment('<div></div>');
  env.installGlobals();
  try {
    const sanitizer = new DomSanitizer();
    const dirty = [
      '<div>',
      '<style>body { background: url("javascript:alert(1)"); }</style>',
      '<link rel="stylesheet" href="https://evil.example.com/x.css">',
      '<svg><foreignObject><script>alert(1)</script></foreignObject><animate attributeName="href" to="javascript:alert(1)"></animate></svg>',
      '<a href="/ok" ping="javascript:alert(1)">Link</a>',
      '<img src="/ok.png" srcset="javascript:alert(1) 1x, /safe-2x.png 2x">',
      '</div>',
    ].join('');

    const clean = sanitizer.sanitize(dirty);
    assert.ok(!clean.includes('<style'));
    assert.ok(!clean.includes('<link'));
    assert.ok(!clean.includes('foreignObject'));
    assert.ok(!clean.includes('<animate'));
    assert.ok(!clean.includes('ping='));
    assert.ok(!clean.includes('javascript:'));
    assert.ok(clean.includes('/safe-2x.png 2x'));
  } finally {
    env.restoreGlobals();
  }
});

test('Section 13: ReactiveSecurityPolicy.style blocks dangerous CSS expressions and imports', () => {
  const security = new ReactiveSecurityPolicy({ profile: 'strict' });
  assert.throws(() => security.style('width: expression(alert(1))'), /rejected/);
  assert.throws(() => security.style('background: url(javascript:alert(1))'), /rejected/);
  assert.throws(() => security.style('@import url("https://evil.example.com/a.css");'), /rejected/);
  assert.equal(String(security.style('color: #112233; font-weight: 600;')), 'color: #112233; font-weight: 600;');
});

test('Section 13: HydrationManifest, RuntimeConfiguration, TraceContext, and RuntimeErrorHandler enforce prototype & secret safety', () => {
  const manifest = HydrationManifest.from(JSON.parse('{"boundaries":[{"id":"b1","props":{"__proto__":{"polluted":true},"safe":1}}]}'));
  assert.equal(({}).polluted, undefined);
  assert.deepEqual(manifest.get('b1').props, { safe: 1 });

  const config = new RuntimeConfiguration({ safe: { nested: 'ok' } });
  assert.equal(config.get('__proto__.toString', 'blocked'), 'blocked');
  assert.equal(config.get('constructor.prototype', 'blocked'), 'blocked');
  assert.equal(config.get('safe.nested'), 'ok');

  const traces = new TraceContext();
  const span = traces.start('http.request', { attributes: { authorization: 'Bearer secret-jwt', path: '/api' } });
  span.event('auth.check', { apiKey: 'key-999' });
  span.end();
  const snap = traces.snapshot()[0];
  assert.equal(snap.attributes.authorization, '[redacted]');
  assert.equal(snap.attributes.path, '/api');
  assert.equal(snap.events[0].attributes.apiKey, '[redacted]');

  let reportedContext = null;
  const errHandler = new RuntimeErrorHandler({
    policy: 'recover',
    reporter: (_err, ctx) => { reportedContext = ctx; },
  });
  const reactiveErr = new ReactiveError('Failed request', {
    code: 'TEST_ERR',
    details: { token: 'super-secret-token', normal: 'yes' },
  });
  const handled = errHandler.handle(reactiveErr, { password: 'pw-123', phase: 'load' });
  assert.equal(handled.details.token, '[redacted]');
  assert.equal(handled.details.normal, 'yes');
  assert.equal(reportedContext.password, '[redacted]');
  assert.equal(reportedContext.phase, 'load');

  const longTask = new LongTaskObserver({ onEntry: () => { throw new Error('observer callback throw'); } });
  assert.equal(typeof longTask.snapshot, 'function');
});
