'use strict';

const SENSITIVE_FIELD_RX = /password|secret|token|cookie|session|authorization|api[-_]?key|credit|card|cvv|cvc|ssn|pin/i;

function isSensitiveTarget(target) {
  if (!target || typeof target !== 'object') return false;
  if (target.dataset?.rnSensitive === 'true' || target.dataset?.rnSensitive === '' || target.getAttribute?.('data-rn-sensitive') === 'true' || target.getAttribute?.('data-rn-sensitive') === '') return true;
  const type = String(target.type || target.getAttribute?.('type') || '').toLowerCase();
  if (type === 'password' || type === 'hidden') return true;
  const autocomplete = String(target.autocomplete || target.getAttribute?.('autocomplete') || '').toLowerCase();
  if (/^(?:cc-|current-password|new-password|one-time-code)/.test(autocomplete)) return true;
  const name = String(target.name || target.getAttribute?.('name') || '');
  const id = String(target.id || target.getAttribute?.('id') || '');
  if (SENSITIVE_FIELD_RX.test(name) || SENSITIVE_FIELD_RX.test(id)) return true;
  return false;
}

export class EventReplayBuffer {
  constructor(options = {}) {
    this.events = []; this.maxEvents = Math.max(1, Number(options.maxEvents) || 100);
    this.types = [...new Set(options.types || ['click', 'input', 'change', 'submit', 'keydown'])];
    this.root = null; this.listeners = new Map(); this.replaying = false;
    this.preventDefault = options.preventDefault !== false;
  }
  start(root = globalThis.document) {
    if (!root?.addEventListener) throw new Error('Event replay requires a DOM event target.');
    if (this.root === root && this.listeners.size) return this;
    if (this.root) this.close(); this.root = root;
    for (const type of this.types) { const listener = event => this.capture(event); root.addEventListener(type, listener, true); this.listeners.set(type, listener); }
    return this;
  }
  capture(event) {
    if (this.replaying) return;
    const target = event.target, boundary = target?.closest?.('[data-rn-hydrate]');
    if (!boundary || boundary.dataset.rnHydrated === 'true' || (this.root?.contains && !this.root.contains(boundary))) return;
    if (this.preventDefault && event.cancelable && ['click', 'submit'].includes(event.type)) event.preventDefault();
    if (this.events.length >= this.maxEvents) this.events.shift();
    const sensitive = isSensitiveTarget(target);
    this.events.push({
      boundaryId: boundary.getAttribute('data-rn-hydrate'),
      type: event.type,
      target: describeTarget(target, boundary),
      value: (!sensitive && 'value' in target) ? target.value : undefined,
      checked: (!sensitive && 'checked' in target) ? target.checked : undefined,
      redacted: sensitive || undefined,
      key: sensitive ? undefined : event.key,
      code: sensitive ? undefined : event.code,
      repeat: event.repeat,
      altKey: event.altKey,
      ctrlKey: event.ctrlKey,
      metaKey: event.metaKey,
      shiftKey: event.shiftKey,
      button: event.button,
      buttons: event.buttons,
      clientX: event.clientX,
      clientY: event.clientY,
      at: Date.now(),
    });
  }
  replay(boundary) {
    const id = boundary.getAttribute('data-rn-hydrate'), events = this.events.filter(event => event.boundaryId === id);
    this.events = this.events.filter(event => event.boundaryId !== id); this.replaying = true; let count = 0;
    try {
      for (const record of events) {
        const target = resolveTarget(record.target, boundary); if (!target) continue;
        const sensitive = record.redacted || isSensitiveTarget(target);
        if (!sensitive && record.value !== undefined && 'value' in target) target.value = record.value;
        if (!sensitive && record.checked !== undefined && 'checked' in target) target.checked = record.checked;
        const realm = target.ownerDocument?.defaultView || globalThis;
        const constructor = record.type.startsWith('key') ? realm.KeyboardEvent : /^(click|mouse|pointer)/.test(record.type) ? (record.type.startsWith('pointer') ? realm.PointerEvent || realm.MouseEvent : realm.MouseEvent) : realm.Event;
        const init = { ...record, bubbles: true, cancelable: true, composed: true };
        const event = new (constructor || realm.Event)(record.type, init);
        // Modeled DOM/native Node may not offer KeyboardEvent/MouseEvent.
        for (const key of ['key', 'code', 'repeat', 'altKey', 'ctrlKey', 'metaKey', 'shiftKey', 'button', 'buttons', 'clientX', 'clientY']) if (!(key in event) && record[key] !== undefined) Object.defineProperty(event, key, { value: record[key] });
        target.dispatchEvent(event); count++;
      }
    } finally { this.replaying = false; }
    return count;
  }
  close() { for (const [type, listener] of this.listeners) this.root?.removeEventListener?.(type, listener, true); this.listeners.clear(); this.events.length = 0; this.root = null; }
}
function describeTarget(target, boundary) {
  if (target === boundary) return { path: [] };
  if (target.id) return { id: target.id };
  const key = target.getAttribute?.('data-key') || target.getAttribute?.('name'); if (key) return { key };
  const path = []; let current = target;
  while (current && current !== boundary) { const parent = current.parentElement; if (!parent) return { missing: true }; path.unshift([...parent.children].indexOf(current)); current = parent; }
  return current === boundary ? { path } : { missing: true };
}
function resolveTarget(description, boundary) {
  if (description.missing) return null;
  // Compare attribute values rather than interpolating untrusted IDs/names into CSS.
  if (description.id) return [boundary, ...(boundary.querySelectorAll?.('[id]') || [])].find(element => element.id === description.id);
  if (description.key) return [boundary, ...(boundary.querySelectorAll?.('[data-key],[name]') || [])].find(element => element.getAttribute?.('data-key') === description.key || element.getAttribute?.('name') === description.key);
  let current = boundary; for (const index of description.path || []) current = current?.children?.[index]; return current;
}
