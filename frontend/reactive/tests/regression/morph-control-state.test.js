import test from 'node:test';
import assert from 'node:assert/strict';
import { MorphCoordinator } from '../../rendering/MorphCoordinator.js';
import { createReactiveComponentDomHarness } from '../../testing/ReactiveComponentDomHarness.js';

// This is a bounded ownership model, not native-browser evidence. It explicitly
// models focus loss when insertBefore moves the active control. The native
// browser fixture independently exposed the production failure first.
function fixture(t) {
  const dom = createReactiveComponentDomHarness();
  const root = dom.createElement('section', { id: 'morph-form' });
  const input = dom.createElement('input', { id: 'morph-draft', value: 'server' });
  const button = dom.createElement('button', { id: 'morph-save' });
  root.append(button, input);
  dom.document.body.append(root);
  input.value = 'typed value';
  input.focus();
  input.setSelectionRange(2, 7, 'forward');
  const matches = input.matches.bind(input);
  input.matches = selector => selector === ':focus' ? dom.document.activeElement === input : matches(selector);
  const insertBefore = root.insertBefore.bind(root);
  let blurred = false;
  root.insertBefore = (node, before) => {
    if (node.parentNode === root && node === dom.document.activeElement) {
      blurred = true;
      dom.document.activeElement = dom.document.body;
    }
    return insertBefore(node, before);
  };
  const target = dom.createElement('section', { id: 'morph-form' });
  const replacement = dom.createElement('input', { id: 'morph-draft', value: 'replacement' });
  replacement.value = 'replacement';
  target.append(replacement, dom.createElement('button', { id: 'morph-save' }));
  t.after(() => { root.remove(); dom.restore(); });
  return { dom, root, input, target, get blurred() { return blurred; } };
}

test('morph preserves an originally focused input through keyed move focus loss', { timeout: 2000 }, async t => {
  const f = fixture(t);
  let clicks = 0;
  f.input.addEventListener('click', () => clicks++);
  const result = await new MorphCoordinator().morph(f.root, f.target, { fallback: false });
  assert.equal(f.blurred, true);
  assert.equal(result.fallback, undefined);
  assert.equal(f.root.firstChild, f.input);
  assert.equal(f.input.value, 'typed value');
  assert.equal(f.input.getAttribute('value'), 'replacement', 'server/default attribute still updates');
  assert.equal(f.dom.document.activeElement, f.input);
  assert.deepEqual([f.input.selectionStart, f.input.selectionEnd, f.input.selectionDirection], [2, 7, 'forward']);
  f.input.dispatchEvent(new Event('click'));
  assert.equal(clicks, 1);
});

test('morph preserveDirty false applies the target value after a focused keyed move', { timeout: 2000 }, async t => {
  const f = fixture(t);
  await new MorphCoordinator().morph(f.root, f.target, { fallback: false, preserveDirty: false });
  assert.equal(f.blurred, true);
  assert.equal(f.root.firstChild, f.input);
  assert.equal(f.input.value, 'replacement');
  assert.equal(f.dom.document.activeElement, f.input);
});

test('morph updates unfocused controls with the default dirty policy', { timeout: 2000 }, async t => {
  const f = fixture(t);
  f.dom.document.activeElement = f.dom.document.body;
  await new MorphCoordinator().morph(f.root, f.target, { fallback: false });
  assert.equal(f.input.value, 'replacement');
  assert.equal(f.dom.document.activeElement, f.dom.document.body);
});
