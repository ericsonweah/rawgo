import test from 'node:test';
import assert from 'node:assert/strict';
import { createReactiveComponentDomHarness } from '../../testing/ReactiveComponentDomHarness.js';

// The wrapper/factory/effect paths are production code. This modeled host makes
// pre-upgrade own properties available to the element constructor and invokes
// lifecycle/attribute callbacks explicitly; it is not native custom-elements QA.
async function fixture(t, initialProperty) {
  const dom = createReactiveComponentDomHarness();
  const HTMLElementBase = globalThis.HTMLElement;
  globalThis.HTMLElement = class extends HTMLElementBase {
    constructor() {
      super('rn-modeled-props', dom.document);
      if (initialProperty !== undefined) Object.defineProperty(this, 'label', { value: initialProperty, configurable: true, writable: true, enumerable: true });
    }
  };
  const { createWebComponentClass } = await import('../../component/webComponent.js');
  const { nextTick } = await import('../../libs/reactivity.js');
  const seen = [];
  let mounts = 0, unmounts = 0;
  const Class = createWebComponentClass('rn-modeled-props', {
    name: 'ModeledProps', props: ['label'],
    setup(context) { context.onMount(() => mounts++); context.onUnmount(() => unmounts++); },
    template(context) {
      const node = dom.createElement('button'), text = dom.document.createTextNode('');
      node.append(text);
      const stop = context.effect(() => { text.nodeValue = String(context.props.label); seen.push(context.props.label); });
      context.onUnmount(stop);
      return node;
    }
  }, { props: { label: { type: String, reflect: true } }, shadow: false, hydrate: false, devtools: false });
  const host = new Class();
  const flush = async () => { await nextTick(); await nextTick(); };
  const attribute = (name, value) => {
    const old = host.getAttribute(name);
    if (value === null) host.removeAttribute(name); else host.setAttribute(name, value);
    host.attributeChangedCallback(name, old, value);
  };
  t.after(() => { host.disconnectedCallback(); host.remove(); dom.restore(); });
  return { host, seen, flush, attribute, connect() { dom.document.body.append(host); host.connectedCallback(); }, disconnect() { host.remove(); host.disconnectedCallback(); }, get mounts() { return mounts; }, get unmounts() { return unmounts; } };
}

test('custom-element connection retains the own reactive accessor and property writes update component props', { timeout: 2000 }, async t => {
  const f = await fixture(t);
  const descriptor = Object.getOwnPropertyDescriptor(f.host, 'label');
  assert.equal(typeof descriptor.set, 'function');
  f.attribute('label', 'first');
  f.connect();
  await f.flush();
  assert.equal(Object.getOwnPropertyDescriptor(f.host, 'label').set, descriptor.set);
  assert.equal(f.host.__rnrHandle.ctx.props.label, 'first');
  f.host.label = 'property';
  await f.flush();
  assert.equal(f.host.getAttribute('label'), 'property');
  assert.equal(f.host.__rnrHandle.ctx.props.label, 'property');
  assert.equal(f.host.textContent, 'property');
  f.attribute('label', 'attribute');
  await f.flush();
  assert.equal(f.host.label, 'attribute');
  assert.equal(f.host.textContent, 'attribute');
  f.disconnect();
  assert.equal(f.unmounts, 1);
  f.host.label = 'reconnected';
  f.connect();
  await f.flush();
  assert.equal(f.mounts, 2);
  assert.equal(f.host.__rnrHandle.ctx.props.label, 'reconnected');
  f.host.label = 'after reconnect';
  await f.flush();
  assert.equal(f.host.textContent, 'after reconnect');
  assert.equal(Object.getOwnPropertyDescriptor(f.host, 'label').set, descriptor.set);
});

test('custom-element constructor upgrades a preexisting own data property ahead of initial attributes', { timeout: 2000 }, async t => {
  const f = await fixture(t, 'before definition');
  f.attribute('label', 'server attribute');
  f.connect();
  await f.flush();
  assert.equal(f.host.__rnrHandle.ctx.props.label, 'before definition');
  assert.equal(f.host.textContent, 'before definition');
  assert.equal(typeof Object.getOwnPropertyDescriptor(f.host, 'label').set, 'function');
  f.host.label = 'later property';
  await f.flush();
  assert.equal(f.host.textContent, 'later property');
});

test('an explicit property write before connection supersedes the pre-upgrade property value', { timeout: 2000 }, async t => {
  const f = await fixture(t, 'before definition');
  f.attribute('label', 'server attribute');
  f.host.label = 'newer property';
  f.connect();
  await f.flush();
  assert.equal(f.host.__rnrHandle.ctx.props.label, 'newer property');
  assert.equal(f.host.textContent, 'newer property');
});
