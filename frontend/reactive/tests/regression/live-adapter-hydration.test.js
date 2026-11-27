import test from 'node:test';
import assert from 'node:assert/strict';
import { createReactiveComponentDomHarness } from '../../testing/ReactiveComponentDomHarness.js';

async function fixture(t) {
  const dom = createReactiveComponentDomHarness();
  const names = ['rawnodelivedom', 'pauseLiveComponentsObserver', 'resumeLiveComponentsObserver'];
  const saved = Object.fromEntries(names.map(name => [name, Object.getOwnPropertyDescriptor(globalThis, name)]));
  let morphs = 0, paused = 0, resumed = 0;
  globalThis.rawnodelivedom = (_from, to) => {
    morphs++;
    if (!to || typeof to !== 'object' || to.nodeType == null) throw new TypeError('Native morph target must be a Node, never a work callback.');
  };
  globalThis.pauseLiveComponentsObserver = () => paused++;
  globalThis.resumeLiveComponentsObserver = () => resumed++;
  const { createLiveDomAdapter } = await import('../../libs/liveDomAdapter.js');
  const { createComponent, createApp } = await import('../../component/createComponent.js');
  const { signal, nextTick } = await import('../../libs/reactivity.js');
  const { disposeNode } = await import('../../libs/directives.js');
  const plugins = await import('../../component/plugins.js');
  const root = dom.createElement('section'), input = dom.createElement('input', { 'x-model': 'draft' }), button = dom.createElement('button', { 'r-on:click': 'clicked' });
  root.append(input, button); dom.document.body.append(root); input.value = 'preserved';
  t.after(() => {
    root.remove();
    for (const [name, descriptor] of Object.entries(saved)) { if (descriptor) Object.defineProperty(globalThis, name, descriptor); else delete globalThis[name]; }
    dom.restore();
  });
  return { root, input, button, signal, nextTick, createComponent, createApp, disposeNode, plugins, adapter: createLiveDomAdapter(),
    async flush() { await nextTick(); await dom.flush(); },
    get morphs() { return morphs; }, get paused() { return paused; }, get resumed() { return resumed; } };
}

test('adapter hydration binds existing nodes without morphing and returns cleanup that permits rebind', { timeout: 2000 }, async t => {
  const f = await fixture(t), draft = f.signal('initial');
  let clicks = 0, cleanup;
  t.after(() => cleanup?.());
  cleanup = await f.adapter.hydrate(f.root, { draft, clicked: () => clicks++ });
  await f.flush();
  assert.equal(f.morphs, 0);
  assert.equal(f.paused, 1); assert.equal(f.resumed, 1);
  assert.equal(f.root.firstChild, f.input);
  assert.equal(f.input.value, 'initial');
  f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 1);
  f.input.value = 'typed'; f.input.dispatchEvent(new Event('input')); assert.equal(draft(), 'typed');
  assert.equal(typeof cleanup, 'function');
  cleanup(); cleanup();
  draft.set('closed'); await f.flush(); assert.equal(f.input.value, 'typed');
  f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 1);
  cleanup = await f.adapter.hydrate(f.root, { draft, clicked: () => clicks++ });
  await f.flush(); assert.equal(f.input.value, 'closed');
  f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 2);
  f.disposeNode(f.root);
  draft.set('disposed'); await f.flush(); assert.equal(f.input.value, 'closed');
  f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 2);
  cleanup = await f.adapter.hydrate(f.root, { draft, clicked: () => clicks++ });
  await f.flush(); assert.equal(f.input.value, 'disposed');
  f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 3);
  cleanup();
});

test('failed hydration releases already bound effects and resumes observers before retry', { timeout: 2000 }, async t => {
  const f = await fixture(t), draft = f.signal('initial');
  const failure = new Error('binding getter failed');
  const context = { draft, get clicked() { throw failure; } };
  await assert.rejects(f.adapter.hydrate(f.root, context), error => error === failure);
  draft.set('must not bind'); await f.flush();
  assert.equal(f.input.value, 'preserved');
  assert.equal(f.paused, f.resumed);
  let calls = 0;
  const cleanup = await f.adapter.hydrate(f.root, { draft, clicked: () => calls++ });
  t.after(cleanup);
  await f.flush(); assert.equal(f.input.value, 'must not bind');
  f.button.dispatchEvent(new Event('click')); assert.equal(calls, 1);
});

for (const factoryName of ['createComponent', 'createApp']) {
  test(`${factoryName} cannot rebind or publish mount after a hydration hook unmounts it`, { timeout: 2000 }, async t => {
    const f = await fixture(t), draft = f.signal('initial');
    let clicks = 0, mounts = 0, unmounts = 0;
    const pluginName = `unmount-during-hydrate-${factoryName}`;
    f.plugins.register({ name: pluginName, onAfterHydrate(instance) { instance.unmount(); } });
    t.after(() => f.plugins.unregister(pluginName));
    const factory = f[factoryName]({
      name: 'ReentrantHydration',
      setup(context) { context.onMount(() => mounts++); context.onUnmount(() => unmounts++); return { methods: { draft, clicked: () => clicks++ } }; },
      template: () => f.root
    });
    const handle = factory.mount(f.root, {}, {}, { hydrate: true });
    t.after(() => handle.unmount());
    await f.flush();
    assert.equal(handle.ctx.isMounted(), false);
    assert.equal(mounts, 0); assert.equal(unmounts, 1);
    const previous = f.input.value;
    draft.set('must remain closed'); await f.flush();
    assert.equal(f.input.value, previous);
    f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 0);
  });

  test(`${factoryName} stops later mount hooks after a mount callback unmounts it`, { timeout: 2000 }, async t => {
    const f = await fixture(t), draft = f.signal('initial');
    let handle, laterMounts = 0, pluginMounts = 0, clicks = 0;
    const pluginName = `unmount-during-mount-${factoryName}`;
    f.plugins.register({ name: pluginName, onMounted() { pluginMounts++; } });
    t.after(() => f.plugins.unregister(pluginName));
    const factory = f[factoryName]({
      name: 'ReentrantMount',
      setup(context) { context.onMount(() => handle.unmount()); context.onMount(() => laterMounts++); return { methods: { draft, clicked: () => clicks++ } }; },
      template: () => f.root
    });
    handle = factory.mount(f.root, {}, {}, { hydrate: true });
    t.after(() => handle.unmount());
    await f.flush();
    assert.equal(handle.ctx.isMounted(), false);
    assert.equal(laterMounts, 0); assert.equal(pluginMounts, 0);
    f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 0);
  });

  test(`${factoryName} owns awaited hydration bindings and releases reused DOM on unmount`, { timeout: 2000 }, async t => {
    const f = await fixture(t), draft = f.signal('initial');
    let clicks = 0, handle;
    const factory = f[factoryName]({ name: 'OwnedHydration', setup() { return { methods: { draft, clicked: () => clicks++ } }; }, template: () => f.root.ownerDocument.createElement('div') });
    t.after(() => handle?.unmount());
    handle = factory.mount(f.root, {}, {}, { hydrate: true });
    await f.flush();
    assert.equal(handle.ctx.isMounted(), true);
    assert.equal(f.morphs, 0);
    f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 1);
    handle.unmount();
    draft.set('closed'); await f.flush(); assert.equal(f.input.value, 'initial');
    f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 1);
    handle = factory.mount(f.root, {}, {}, { hydrate: true });
    await f.flush(); assert.equal(f.input.value, 'closed');
    f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 2);
    handle.unmount();
  });

  test(`${factoryName} unmount before scheduled hydration prevents late binding and mount hooks`, { timeout: 2000 }, async t => {
    const f = await fixture(t), draft = f.signal('late');
    let clicks = 0, mounts = 0, unmounts = 0;
    const factory = f[factoryName]({
      name: 'CancelledHydration',
      setup(context) {
        context.onMount(() => mounts++); context.onUnmount(() => unmounts++);
        return { methods: { draft, clicked: () => clicks++ } };
      },
      template: () => f.root.ownerDocument.createElement('div')
    });
    const handle = factory.mount(f.root, {}, {}, { hydrate: true });
    t.after(() => handle.unmount());
    handle.unmount();
    await f.flush();
    assert.equal(handle.ctx.isMounted(), false);
    assert.equal(mounts, 0); assert.equal(unmounts, 1);
    assert.equal(f.input.value, 'preserved');
    f.button.dispatchEvent(new Event('click')); assert.equal(clicks, 0);
    assert.equal(f.morphs, 0);
    assert.equal(f.paused, f.resumed);
  });
}
