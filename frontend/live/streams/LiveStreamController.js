'use strict';

import { assertPayloadBytes, boundedInteger, cloneBounded } from '../shared/safe.js';
import { signal } from '../../reactive/libs/reactivity.js';
import { DomSanitizer } from '../../reactive/security/DomSanitizer.js';
import { disposeTree } from '../../reactive/directives/directives.js';

const OPS = new Set([
  'insert',
  'prepend',
  'append',
  'update',
  'replace',
  'move',
  'remove',
  'reset',
  'delta',
  'data',
  'complete',
  'error',
]);

const DEFAULT_SANITIZER = new DomSanitizer();

export class LiveStreamController {
  constructor(options = {}) {
    this.graph = options.graph || null;
    this.ownership = options.ownership || null;
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.sanitizer = options.sanitizer || DEFAULT_SANITIZER;
    this.maxOperations = boundedInteger(options.maxOperations, 1_000, 1, 100_000);
    this.maxHtmlBytes = boundedInteger(options.maxHtmlBytes, 2 * 1024 * 1024, 1, 64 * 1024 * 1024);
    this.maxItems = boundedInteger(options.maxItems, 250, 1, 10_000);
    this.streams = new Map();
    this.reactiveStates = new Map();
  }

  _ensureReactiveState(name, componentId = null) {
    const key = streamKey(componentId, name);
    if (this.reactiveStates.has(key)) return this.reactiveStates.get(key);
    const text = signal('', { global: false });
    const items = signal([], { global: false });
    const chunks = signal([], { global: false });
    const latest = signal(null, { global: false });
    const active = signal(false, { global: false });
    const done = signal(false, { global: false });
    const error = signal(null, { global: false });
    const sequence = signal(0, { global: false });
    const seenFrameKeys = new Set();

    const state = {
      key,
      name: String(name),
      componentId: componentId || null,
      text,
      items,
      chunks,
      latest,
      active,
      done,
      error,
      sequence,
      seenFrameKeys,
      reset() {
        text.set('');
        items.set([]);
        chunks.set([]);
        latest.set(null);
        active.set(false);
        done.set(false);
        error.set(null);
        sequence.set(0);
        seenFrameKeys.clear();
      },
      dispose() {
        seenFrameKeys.clear();
        try { text.dispose?.(); } catch {}
        try { items.dispose?.(); } catch {}
        try { chunks.dispose?.(); } catch {}
        try { latest.dispose?.(); } catch {}
        try { active.dispose?.(); } catch {}
        try { done.dispose?.(); } catch {}
        try { error.dispose?.(); } catch {}
        try { sequence.dispose?.(); } catch {}
      },
      snapshot() {
        return {
          text: text(),
          items: items(),
          chunks: chunks(),
          latest: latest(),
          active: active(),
          done: done(),
          error: error(),
          sequence: sequence(),
        };
      },
    };
    this.reactiveStates.set(key, state);
    return state;
  }

  streamState(name, context = {}) {
    return this._ensureReactiveState(name, context.componentId || null);
  }

  getState(name, componentIdOrContext = null) {
    const cid = typeof componentIdOrContext === 'string'
      ? componentIdOrContext
      : (componentIdOrContext?.componentId || null);
    return this._ensureReactiveState(name, cid);
  }

  register(name, root, options = {}) {
    const componentId = options.componentId || null;
    const key = streamKey(componentId, name);
    const reactiveState = this._ensureReactiveState(name, componentId);
    const existing = this.streams.get(key);
    const record = {
      name: String(name),
      componentId,
      root,
      keys: new Map(),
      sequence: existing?.sequence || 0,
      seenFrameKeys: existing?.seenFrameKeys || reactiveState.seenFrameKeys,
      reactiveState,
    };
    this.streams.set(key, record);
    this.reindex(record);
    return record;
  }

  resolve(name, context = {}) {
    const componentId = context.componentId || null;
    const key = streamKey(componentId, name);
    const record = this.streams.get(key);
    if (record?.root && record.root.isConnected !== false) return record;
    const componentRoot = context.root
      || (componentId ? this.graph?.get?.(componentId)?.root : null)
      || globalThis.document;
    const selector = `[data-rn-live-stream="${escapeSelector(name)}"]`;
    const root = componentRoot?.matches?.(selector)
      ? componentRoot
      : componentRoot?.querySelector?.(selector);
    return root ? this.register(name, root, { ...context, componentId }) : null;
  }

  reindex(record) {
    record.keys.clear();
    record.root?.querySelectorAll?.('[data-rn-stream-key]')?.forEach?.((node) => {
      const key = node.getAttribute('data-rn-stream-key');
      if (key && !record.keys.has(key)) record.keys.set(key, node);
    });
    return record.keys.size;
  }

  _recordFrameKey(seenSet, operationId, seq) {
    if (!operationId || !Number.isFinite(seq)) return false;
    const compound = `${operationId}:${seq}`;
    if (seenSet.has(compound)) return true;
    seenSet.add(compound);
    if (seenSet.size > 2048) {
      const oldest = seenSet.values().next().value;
      if (oldest) seenSet.delete(oldest);
    }
    return false;
  }

  _updateReactiveStateFromOp(state, op, operation, seq) {
    const limit = boundedInteger(operation.limit, this.maxItems, 1, 10_000);
    if (Number.isFinite(seq) && seq > state.sequence()) state.sequence.set(seq);

    if (op === 'reset') {
      state.text.set(typeof operation.delta === 'string' ? operation.delta : '');
      state.items.set([]);
      state.chunks.set([]);
      state.latest.set(null);
      state.error.set(null);
      state.done.set(false);
      state.active.set(false);
      return;
    }

    if (op === 'error' || operation.error) {
      const errMsg = String(operation.error?.message || operation.error || 'Stream error');
      state.error.set(errMsg);
      state.active.set(false);
      state.done.set(true);
      return;
    }

    if (op === 'complete') {
      state.active.set(false);
      state.done.set(true);
      return;
    }

    if (op === 'delta') {
      const chunk = String(operation.delta ?? operation.text ?? '');
      state.text.set(state.text() + chunk);
      const nextChunks = state.chunks().concat([chunk]);
      state.chunks.set(nextChunks.length > limit ? nextChunks.slice(-limit) : nextChunks);
      state.latest.set(chunk);
      state.done.set(Boolean(operation.done));
      state.active.set(!operation.done);
      return;
    }

    if (op === 'replace' && operation.delta !== undefined && operation.html === undefined) {
      const chunk = String(operation.delta ?? '');
      state.text.set(chunk);
      state.chunks.set([chunk]);
      state.latest.set(chunk);
      state.done.set(Boolean(operation.done));
      state.active.set(!operation.done);
      return;
    }

    if (op === 'data' || operation.data !== undefined) {
      const safeItem = cloneBounded(operation.data, { maxBytes: 256 * 1024 });
      const nextItems = state.items().concat([safeItem]);
      state.items.set(nextItems.length > limit ? nextItems.slice(-limit) : nextItems);
      state.latest.set(safeItem);
      state.done.set(Boolean(operation.done));
      state.active.set(!operation.done);
      return;
    }

    if (operation.html !== undefined) {
      const safeHtml = this.sanitizer.sanitize(String(operation.html || ''));
      state.latest.set(safeHtml);
      const nextChunks = state.chunks().concat([safeHtml]);
      state.chunks.set(nextChunks.length > limit ? nextChunks.slice(-limit) : nextChunks);
      state.done.set(Boolean(operation.done));
      state.active.set(!operation.done);
    }
  }

  async applyFrame(frame = {}, context = {}) {
    if (!frame || typeof frame !== 'object') return { skipped: true, reason: 'empty-frame' };
    const name = String(frame.stream || frame.name || frame.target || '').trim();
    if (!name) return { skipped: true, reason: 'missing-name' };
    const componentId = context.componentId || frame.cid || frame.componentId || null;
    const state = this._ensureReactiveState(name, componentId);
    const seq = Number(frame.sequence);
    const opId = frame.operationId || null;

    if (this._recordFrameKey(state.seenFrameKeys, opId, seq)) {
      return { skipped: true, reason: 'duplicate-frame', sequence: seq };
    }

    const op = String(frame.op || frame.type || (frame.delta !== undefined ? 'delta' : frame.data !== undefined ? 'data' : 'append')).toLowerCase();
    this._updateReactiveStateFromOp(state, op, frame, seq);

    const record = this.resolve(name, { ...context, componentId });
    if (record) {
      if (op === 'delta' || (op === 'replace' && frame.delta !== undefined && frame.html === undefined)) {
        if (this.ownership?.canMutate?.(record.root, { actorRoot: record.root, actorOwner: 'live' }) !== false) {
          const textNodeTarget = record.root.querySelector?.('[data-rn-stream-text]') || record.root;
          if (textNodeTarget && 'textContent' in textNodeTarget) {
            textNodeTarget.textContent = state.text();
          }
        }
      } else if (op !== 'data' && op !== 'complete' && op !== 'error') {
        this.applyOne(record, frame);
        this.reindex(record);
      }
      if (Number.isFinite(seq) && seq > record.sequence) record.sequence = seq;
    }

    this.diagnostics?.inc?.('stream_frames_total', 1);
    await this.lifecycle?.emit?.('stream:frame', {
      name,
      componentId,
      op,
      sequence: Number.isFinite(seq) ? seq : null,
      done: state.done(),
    });
    return { ok: true, stream: name, componentId, op, sequence: state.sequence() };
  }

  async apply(message = {}, context = {}) {
    const name = String(message.stream || message.name || message.target || '').trim();
    const operations = Array.isArray(message.operations) ? message.operations : [message];
    if (!name) throw Object.assign(new Error('Stream name is required.'), { code: 'LIVE_STREAM_NAME_REQUIRED' });
    if (operations.length > this.maxOperations) throw Object.assign(new Error('Stream operation limit exceeded.'), { code: 'LIVE_STREAM_OPERATION_LIMIT' });
    assertPayloadBytes(operations, this.maxHtmlBytes, 'stream operations');

    const componentId = context.componentId || message.cid || message.componentId || null;
    const record = this.resolve(name, { ...context, componentId });
    if (!record) {
      if (!Array.isArray(message.operations) && (message.delta !== undefined || message.data !== undefined || message.op === 'complete')) {
        return await this.applyFrame(message, { ...context, componentId });
      }
      throw Object.assign(new Error(`Stream root not found: ${name}`), { code: 'LIVE_STREAM_NOT_FOUND' });
    }

    const sequence = Number(message.sequence);
    const opId = message.operationId || null;
    if (opId && this._recordFrameKey(record.seenFrameKeys, opId, sequence)) {
      return { skipped: true, reason: 'duplicate-frame', sequence, previous: record.sequence };
    }
    if (!opId && Number.isFinite(sequence) && sequence <= record.sequence) {
      return { skipped: true, reason: 'stale-sequence', sequence, previous: record.sequence };
    }

    const results = [];
    await this.lifecycle?.emit?.('stream:before', { name, componentId: record.componentId, count: operations.length });
    for (const operation of operations) {
      const op = String(operation.op || operation.type || (operation.delta !== undefined ? 'delta' : operation.data !== undefined ? 'data' : 'append')).toLowerCase();
      this._updateReactiveStateFromOp(record.reactiveState, op, operation, sequence);
      results.push(this.applyOne(record, operation));
    }
    if (Number.isFinite(sequence)) record.sequence = sequence;
    this.reindex(record);
    this.diagnostics?.inc?.('stream_operations_total', operations.length);
    await this.lifecycle?.emit?.('stream:after', { name, componentId: record.componentId, count: operations.length });
    return { ok: true, stream: name, results, sequence: record.sequence };
  }

  applyOne(record, operation) {
    const op = String(operation.op || operation.type || (operation.delta !== undefined ? 'delta' : operation.data !== undefined ? 'data' : 'append')).toLowerCase();
    if (!OPS.has(op)) throw Object.assign(new Error(`Unsupported stream operation: ${op}`), { code: 'LIVE_STREAM_OPERATION_INVALID' });
    if (this.ownership?.canMutate?.(record.root, { actorRoot: record.root, actorOwner: 'live' }) === false) {
      throw Object.assign(new Error('Stream root is not Live-owned.'), { code: 'LIVE_STREAM_OWNERSHIP_DENIED' });
    }

    if (op === 'complete' || op === 'data' || op === 'error') {
      return { op, ok: true };
    }

    if (op === 'delta' || (op === 'replace' && operation.delta !== undefined && operation.html === undefined)) {
      const target = record.root.querySelector?.('[data-rn-stream-text]') || record.root;
      if (target && 'textContent' in target) {
        target.textContent = record.reactiveState ? record.reactiveState.text() : String(operation.delta ?? '');
      }
      return { op, ok: true };
    }

    const key = operation.key == null ? null : String(operation.key);
    if (op === 'reset' || (op === 'replace' && operation.html !== undefined && key == null)) {
      disposeContainerChildren(record.root);
      const safeHtml = this.sanitizer.sanitize(String(operation.html || ''));
      record.root.innerHTML = safeHtml;
      return { op, ok: true };
    }

    const existing = key
      ? record.keys.get(key) || record.root.querySelector?.(`[data-rn-stream-key="${escapeSelector(key)}"]`)
      : null;

    if (op === 'remove') {
      if (existing) {
        try { disposeTree(existing); } catch {}
        existing.remove?.();
      }
      return { op, key, ok: !!existing };
    }

    if (op === 'move') {
      if (!existing) return { op, key, ok: false };
      const before = operation.before == null ? null : record.keys.get(String(operation.before));
      const after = operation.after == null ? null : record.keys.get(String(operation.after));
      if (before) record.root.insertBefore(existing, before);
      else if (after) record.root.insertBefore(existing, after.nextSibling);
      else record.root.appendChild(existing);
      return { op, key, ok: true };
    }

    const safeHtml = this.sanitizer.sanitize(String(operation.html || ''));
    const node = parseOne(record.root, safeHtml, key);
    if (!node) throw Object.assign(new Error('Stream HTML must produce one root element.'), { code: 'LIVE_STREAM_HTML_INVALID' });

    if (op === 'update' || op === 'replace') {
      if (existing) {
        try { disposeTree(existing); } catch {}
        existing.replaceWith(node);
      } else {
        record.root.appendChild(node);
      }
    } else if (op === 'prepend') {
      record.root.insertBefore(node, record.root.firstChild);
    } else if (op === 'append') {
      record.root.appendChild(node);
    } else {
      const before = operation.before == null ? null : record.keys.get(String(operation.before));
      if (before) record.root.insertBefore(node, before);
      else record.root.appendChild(node);
    }

    const limit = operation.limit != null ? boundedInteger(operation.limit, this.maxItems, 1, 10_000) : null;
    if (limit && record.root.children && record.root.children.length > limit) {
      while (record.root.children.length > limit) {
        const victim = op === 'prepend'
          ? record.root.children[record.root.children.length - 1]
          : record.root.children[0];
        if (!victim) break;
        try { disposeTree(victim); } catch {}
        victim.remove?.();
      }
    }
    return { op, key, ok: true };
  }

  remove(name, componentId = null) {
    const key = streamKey(componentId, name);
    const state = this.reactiveStates.get(key);
    if (state) {
      state.dispose();
      this.reactiveStates.delete(key);
    }
    return this.streams.delete(key);
  }

  removeComponent(componentId) {
    if (!componentId) return 0;
    const prefix = `${componentId}:`;
    let count = 0;
    for (const key of Array.from(this.streams.keys())) {
      if (key.startsWith(prefix)) {
        this.streams.delete(key);
        count++;
      }
    }
    for (const [key, state] of Array.from(this.reactiveStates.entries())) {
      if (key.startsWith(prefix)) {
        state.dispose();
        this.reactiveStates.delete(key);
      }
    }
    return count;
  }

  close() {
    for (const state of this.reactiveStates.values()) {
      state.dispose();
    }
    this.reactiveStates.clear();
    this.streams.clear();
  }

  snapshot() {
    return Array.from(this.streams.values(), (record) => ({
      name: record.name,
      componentId: record.componentId,
      keys: record.keys.size,
      sequence: record.sequence,
      connected: record.root?.isConnected !== false,
      state: record.reactiveState ? record.reactiveState.snapshot() : null,
    }));
  }
}

function disposeContainerChildren(root) {
  if (!root?.children) return;
  for (const child of Array.from(root.children)) {
    try { disposeTree(child); } catch {}
  }
}

function streamKey(componentId, name) {
  return `${componentId || 'global'}:${String(name)}`;
}

function escapeSelector(value) {
  return globalThis.CSS?.escape ? CSS.escape(String(value)) : String(value).replace(/["\\]/g, '\\$&');
}

function parseOne(root, html, key) {
  const document = root.ownerDocument || globalThis.document;
  const template = document?.createElement?.('template');
  if (!template) return null;
  template.innerHTML = String(html || '').trim();
  const node = template.content?.firstElementChild || template.firstElementChild;
  if (!node) return null;
  if (key != null) node.setAttribute('data-rn-stream-key', key);
  return node;
}

export default LiveStreamController;
