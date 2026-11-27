
'use strict';

import { createId, throwIfAborted } from '../internal/utils.js';

const ELEMENT = 1;
const TEXT = 3;

export class MorphCoordinator {
  constructor(options = {}) {
    this.security = options.security || null;
    this.maxOperations = Math.max(1, Number(options.maxOperations) || 100_000);
    this.maxHtmlBytes = Math.max(1024, Number(options.maxHtmlBytes) || 2 * 1024 * 1024);
    this.getKey = options.getKey || ((node) => node?.getAttribute?.('data-key') || node?.getAttribute?.('data-rn-key') || node?.getAttribute?.('raw:key') || node?.getAttribute?.('wire:key') || node?.getAttribute?.('data-raw-key') || node?.id || null);
    this.permanentSelector = options.permanentSelector || '[data-rn-permanent],[raw\\:permanent],[wire\\:permanent]';
    this.ignoreSelector = options.ignoreSelector || '[data-rn-ignore],[raw\\:ignore],[wire\\:ignore]';
    this.active = null;
  }

  async morph(from, to, options = {}) {
    if (!from) throw new TypeError('Morph source node is required.');
    const operation = { id: options.id || createId('morph'), controller: new AbortController(), operations: 0, startedAt: performanceNow() };
    if (options.signal) { if (options.signal.aborted) operation.controller.abort(options.signal.reason); else options.signal.addEventListener('abort', () => operation.controller.abort(options.signal.reason), { once: true }); }
    this.active?.controller.abort(new Error('Morph superseded.')); this.active = operation;
    const signal = operation.controller.signal;
    try {
      const target = normalizeTarget(to, from.ownerDocument || document, this.security, this.maxHtmlBytes);
      const snapshot = captureState(from, options);
      operation.preservedControl = snapshot.control?.node;
      options.onBefore?.({ from, to: target, operation });
      await this._morphNode(from, target, operation, options);
      restoreState(from, snapshot, options);
      options.onAfter?.({ from, to: target, operation });
      return { node: from, operations: operation.operations, durationMs: performanceNow() - operation.startedAt };
    } catch (error) {
      if (options.fallback !== false && !signal.aborted) {
        const target = normalizeTarget(to, from.ownerDocument || document, this.security, this.maxHtmlBytes);
        from.replaceWith(target); options.onFallback?.(error, target); return { node: target, operations: operation.operations, fallback: true, error };
      }
      throw error;
    } finally { if (this.active === operation) this.active = null; }
  }

  async _morphNode(from, to, operation, options) {
    this._step(operation);
    if (from.nodeType !== to.nodeType || (from.nodeType === ELEMENT && from.tagName !== to.tagName)) { from.replaceWith(to.cloneNode(true)); return; }
    if (from.nodeType === TEXT) { if (from.nodeValue !== to.nodeValue) from.nodeValue = to.nodeValue; return; }
    if (from.nodeType !== ELEMENT) return;
    if (from.matches?.(this.ignoreSelector) || from.matches?.(this.permanentSelector)) return;
    const ignoreSelf = from.hasAttribute?.('raw:ignore.self') || from.hasAttribute?.('wire:ignore.self') || from.hasAttribute?.('data-rn-ignore-self');
    const preserveLiveControl = isFormControl(from) && options.preserveDirty !== false && (from === operation.preservedControl || from._rnComposing || options.isComposing || from.matches?.(':focus'));
    const liveValue = preserveLiveControl ? from.value : undefined;
    const liveChecked = preserveLiveControl ? from.checked : undefined;
    const liveSelected = preserveLiveControl ? from.selected : undefined;
    if (!ignoreSelf) {
      syncAttributes(from, to, options);
    }
    if (preserveLiveControl) {
      if ('value' in from) from.value = liveValue;
      if ('checked' in from) from.checked = liveChecked;
      if ('selected' in from) from.selected = liveSelected;
    } else if (isFormControl(from)) {
      syncControlState(from, to, options, operation.preservedControl);
    }
    await this._morphChildren(from, to, operation, options);
  }

  async _morphChildren(from, to, operation, options) {
    const oldChildren = [...from.childNodes]; const newChildren = [...to.childNodes];
    const keyed = new Map();
    for (const child of oldChildren) { const key = this.getKey(child); if (key != null) keyed.set(`${child.nodeType}:${child.nodeName}:${key}`, child); }
    let cursor = from.firstChild;
    for (let index = 0; index < newChildren.length; index++) {
      throwIfAborted(operation.controller.signal);
      const desired = newChildren[index]; const key = this.getKey(desired); let current = null;
      if (key != null) current = keyed.get(`${desired.nodeType}:${desired.nodeName}:${key}`) || null;
      if (!current && cursor && compatible(cursor, desired) && this.getKey(cursor) == null) current = cursor;
      if (!current) { current = desired.cloneNode(true); from.insertBefore(current, cursor); this._step(operation); }
      else if (current !== cursor) { from.insertBefore(current, cursor); this._step(operation); }
      await this._morphNode(current, desired, operation, options);
      cursor = current.nextSibling;
      if (options.yieldEvery && operation.operations % options.yieldEvery === 0) await yieldControl(options.schedule);
    }
    while (cursor) { const next = cursor.nextSibling; if (!cursor.matches?.(this.permanentSelector)) { options.onNodeRemoved?.(cursor); cursor.remove(); this._step(operation); } cursor = next; }
  }
  _step(operation) { if (++operation.operations > this.maxOperations) throw new Error(`Morph operation limit exceeded (${this.maxOperations}).`); }
}

function compatible(a, b) { return a.nodeType === b.nodeType && (a.nodeType !== ELEMENT || a.tagName === b.tagName); }
function normalizeTarget(value, document, security, maxBytes) {
  if (value?.nodeType != null) return value;
  let html = String(value ?? ''); if (html.length > maxBytes) throw new Error('Morph HTML exceeds configured limit.'); if (security?.dom) html = security.dom.sanitize(html);
  const template = document.createElement('template'); template.innerHTML = html.trim(); return template.content.childNodes.length === 1 ? template.content.firstChild : template.content;
}
function syncAttributes(from, to, options) {
  const preserve = new Set(options.preserveAttributes || []);
  for (const attr of [...from.attributes]) if (!to.hasAttribute(attr.name) && !preserve.has(attr.name)) from.removeAttribute(attr.name);
  for (const attr of [...to.attributes]) if (from.getAttribute(attr.name) !== attr.value) from.setAttribute(attr.value === '' ? attr.name : attr.name, attr.value);
  for (const [attrName, propName] of [['disabled', 'disabled'], ['readonly', 'readOnly'], ['required', 'required'], ['multiple', 'multiple'], ['hidden', 'hidden']]) {
    if (propName in from && !preserve.has(attrName)) {
      const nextVal = to.hasAttribute(attrName) || Boolean(to[propName]);
      if (from[propName] !== nextVal) from[propName] = nextVal;
    }
  }
}
function isFormControl(node) { return /^(INPUT|TEXTAREA|SELECT|OPTION)$/.test(node.tagName); }
function syncControlState(from, to, options, preservedControl) {
  if (options.preserveDirty !== false && (from === preservedControl || from._rnComposing || options.isComposing || from.matches?.(':focus'))) return;
  if ('value' in from && from.value !== to.value) from.value = to.value;
  if ('checked' in from) from.checked = to.checked;
  if ('selected' in from) from.selected = to.selected;
  if ('indeterminate' in from && 'indeterminate' in to) from.indeterminate = Boolean(to.indeterminate);
}
function captureState(root, options) {
  const document = root.ownerDocument; const active = document?.activeElement; const ownsActive = active && root.contains(active);
  const state = { activeKey: ownsActive ? nodeIdentity(active) : null, control: null, selection: null, scroll: [] };
  if (ownsActive && isFormControl(active) && options.preserveDirty !== false) {
    state.control = { node: active, values: {} };
    for (const key of ['value', 'checked', 'selected']) if (key in active) state.control.values[key] = active[key];
  }
  if (active && typeof active.selectionStart === 'number') state.selection = [active.selectionStart, active.selectionEnd, active.selectionDirection];
  if (options.preserveScroll !== false) for (const node of [root, ...root.querySelectorAll?.('[data-rn-scroll]') || []]) state.scroll.push([nodeIdentity(node), node.scrollLeft, node.scrollTop]);
  return state;
}
function restoreState(root, state, options) {
  const node = state.activeKey ? findIdentity(root, state.activeKey) : state.control?.node && root.contains(state.control.node) ? state.control.node : null;
  if (state.control && node === state.control.node) for (const [key, value] of Object.entries(state.control.values)) if (node[key] !== value) node[key] = value;
  if (node) { node.focus?.({ preventScroll: true }); if (state.selection && node.setSelectionRange) { try { node.setSelectionRange(...state.selection); } catch {} } }
  if (options.preserveScroll !== false) for (const [key, left, top] of state.scroll) { const node = findIdentity(root, key); if (node) { node.scrollLeft = left; node.scrollTop = top; } }
}
function nodeIdentity(node) { return node?.getAttribute?.('data-key') || node?.getAttribute?.('data-rn-key') || node?.id || null; }
function findIdentity(root, key) { if (!key) return null; if (root.id === key || root.getAttribute?.('data-key') === key || root.getAttribute?.('data-rn-key') === key) return root; const escaped = globalThis.CSS?.escape ? CSS.escape(key) : String(key).replace(/["\\]/g, '\\$&'); return root.querySelector?.(`#${escaped},[data-key="${escaped}"],[data-rn-key="${escaped}"]`) || null; }
function performanceNow() { return globalThis.performance?.now?.() ?? Date.now(); }
function yieldControl(mode) { if (mode === 'frame' && typeof requestAnimationFrame === 'function') return new Promise((resolve) => requestAnimationFrame(resolve)); if (mode === 'idle' && typeof requestIdleCallback === 'function') return new Promise((resolve) => requestIdleCallback(resolve)); return new Promise((resolve) => setTimeout(resolve, 0)); }
