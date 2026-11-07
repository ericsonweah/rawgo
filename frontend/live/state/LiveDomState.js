'use strict';

import { boundedInteger } from '../shared/safe.js';

const CONTROL_SELECTOR = 'input, textarea, select, [contenteditable="true"], details, [data-rn-preserve-scroll]';

export class LiveDomState {
  constructor(options = {}) {
    this.maxControls = boundedInteger(options.maxControls, 2_000, 1, 100_000);
    this.preserveScroll = options.preserveScroll !== false;
    this.composing = new WeakSet();
    this.listeners = [];
    this.started = false;
  }

  start(document = globalThis.document) {
    if (this.started || !document?.addEventListener) return this;
    this.started = true;
    const begin = (event) => { if (event.target) this.composing.add(event.target); };
    const end = (event) => { if (event.target) this.composing.delete(event.target); };
    document.addEventListener('compositionstart', begin, true);
    document.addEventListener('compositionend', end, true);
    this.listeners.push([document, 'compositionstart', begin, true], [document, 'compositionend', end, true]);
    return this;
  }

  capture(root) {
    if (!root) return Object.freeze({ root: null, controls: [], focus: null, scroll: null });
    const controls = [];
    const nodes = [];
    if (root.matches?.(CONTROL_SELECTOR)) nodes.push(root);
    root.querySelectorAll?.(CONTROL_SELECTOR)?.forEach?.((node) => { if (nodes.length < this.maxControls) nodes.push(node); });
    for (const node of nodes.slice(0, this.maxControls)) {
      const key = nodeKey(node, root);
      if (!key) continue;
      const record = { key, tag: node.tagName, type: node.type || null };
      if ('value' in node) record.value = node.value;
      if ('checked' in node) record.checked = !!node.checked;
      if ('selectedIndex' in node) record.selectedIndex = node.selectedIndex;
      if (node.tagName === 'DETAILS') record.open = !!node.open;
      if (node.isContentEditable) record.html = node.innerHTML;
      if (this.preserveScroll && (node.hasAttribute?.('data-rn-preserve-scroll') || node.scrollTop || node.scrollLeft)) record.scroll = [node.scrollLeft, node.scrollTop];
      record.dirty = isDirty(node);
      controls.push(record);
    }
    const active = root.ownerDocument?.activeElement;
    const focus = active && (active === root || root.contains?.(active)) ? captureFocus(active, root, this.composing.has(active)) : null;
    const scroll = this.preserveScroll ? [root.scrollLeft || 0, root.scrollTop || 0] : null;
    return Object.freeze({ rootKey: nodeKey(root, root), controls, focus, scroll });
  }

  restore(root, snapshot) {
    if (!root || !snapshot) return false;
    for (const record of snapshot.controls || []) {
      const node = findByKey(root, record.key);
      if (!node) continue;
      if (record.dirty) {
        if ('value' in record && 'value' in node) node.value = record.value;
        if ('checked' in record && 'checked' in node) node.checked = record.checked;
        if ('selectedIndex' in record && 'selectedIndex' in node) node.selectedIndex = record.selectedIndex;
        if ('html' in record && node.isContentEditable) node.innerHTML = record.html;
      }
      if ('open' in record && node.tagName === 'DETAILS') node.open = record.open;
      if (record.scroll) { node.scrollLeft = record.scroll[0]; node.scrollTop = record.scroll[1]; }
    }
    if (snapshot.scroll) { root.scrollLeft = snapshot.scroll[0]; root.scrollTop = snapshot.scroll[1]; }
    restoreFocus(root, snapshot.focus);
    return true;
  }

  close() {
    for (const [target, event, listener, options] of this.listeners.splice(0)) target.removeEventListener?.(event, listener, options);
    this.started = false;
    this.composing = new WeakSet();
  }
}

function isDirty(node) {
  if (node.hasAttribute?.('data-rn-dirty')) return true;
  if ('defaultValue' in node && node.value !== node.defaultValue) return true;
  if ('defaultChecked' in node && node.checked !== node.defaultChecked) return true;
  return node.isContentEditable === true;
}

function nodeKey(node, root) {
  if (!node) return null;
  const explicit = node.getAttribute?.('data-rn-key') || node.getAttribute?.('data-rn-stream-key') || node.id || node.getAttribute?.('name');
  if (explicit) return `key:${explicit}`;
  const path = [];
  let cursor = node;
  while (cursor && cursor !== root) {
    const parent = cursor.parentElement;
    if (!parent) break;
    path.unshift(Array.prototype.indexOf.call(parent.children, cursor));
    cursor = parent;
  }
  return `path:${path.join('.')}`;
}

function findByKey(root, key) {
  if (!key) return null;
  if (key.startsWith('key:')) {
    const value = key.slice(4);
    const escaped = globalThis.CSS?.escape ? CSS.escape(value) : value.replace(/["\\]/g, '\\$&');
    return root.matches?.(`[data-rn-key="${escaped}"], [data-rn-stream-key="${escaped}"], #${escaped}, [name="${escaped}"]`) ? root : root.querySelector?.(`[data-rn-key="${escaped}"], [data-rn-stream-key="${escaped}"], #${escaped}, [name="${escaped}"]`);
  }
  const indexes = key.slice(5).split('.').filter(Boolean).map(Number);
  let cursor = root;
  for (const index of indexes) cursor = cursor?.children?.[index];
  return cursor || null;
}

function captureFocus(node, root, composing) {
  const record = { key: nodeKey(node, root), composing };
  if (typeof node.selectionStart === 'number') {
    record.selection = [node.selectionStart, node.selectionEnd, node.selectionDirection || 'none'];
  } else if (node.isContentEditable && globalThis.getSelection) {
    const selection = getSelection();
    if (selection?.rangeCount) record.range = serializeRange(selection.getRangeAt(0), node);
  }
  return record;
}

function restoreFocus(root, record) {
  if (!record) return;
  const node = findByKey(root, record.key);
  if (!node) return;
  try { node.focus?.({ preventScroll: true }); } catch { try { node.focus?.(); } catch {} }
  if (record.selection && node.setSelectionRange) {
    try { node.setSelectionRange(record.selection[0], record.selection[1], record.selection[2]); } catch {}
  } else if (record.range && node.isContentEditable) restoreRange(node, record.range);
}

function serializeRange(range, root) {
  try { return { start: pathTo(root, range.startContainer), startOffset: range.startOffset, end: pathTo(root, range.endContainer), endOffset: range.endOffset }; }
  catch { return null; }
}
function pathTo(root, node) { const path = []; let cursor = node; while (cursor && cursor !== root) { const parent = cursor.parentNode; if (!parent) break; path.unshift(Array.prototype.indexOf.call(parent.childNodes, cursor)); cursor = parent; } return path; }
function nodeAt(root, path) { let cursor = root; for (const index of path || []) cursor = cursor?.childNodes?.[index]; return cursor || root; }
function restoreRange(root, record) {
  try {
    const range = root.ownerDocument.createRange();
    range.setStart(nodeAt(root, record.start), record.startOffset);
    range.setEnd(nodeAt(root, record.end), record.endOffset);
    const selection = root.ownerDocument.getSelection();
    selection.removeAllRanges(); selection.addRange(range);
  } catch {}
}

export default LiveDomState;
