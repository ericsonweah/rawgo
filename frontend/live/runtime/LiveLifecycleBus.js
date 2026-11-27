'use strict';

import { boundedInteger, cloneBounded, ringBuffer } from '../shared/safe.js';

export class LiveLifecycleBus {
  constructor(options = {}) {
    this.maxListeners = boundedInteger(options.maxListeners, 256, 1, 100_000);
    this.listeners = new Map();
    this.history = ringBuffer(options.historyLimit || 256);
    this.closed = false;
  }

  on(event, listener, options = {}) {
    if (this.closed) throw Object.assign(new Error('Lifecycle bus is closed.'), { code: 'LIVE_LIFECYCLE_CLOSED' });
    if (typeof listener !== 'function') throw new TypeError('Lifecycle listener must be a function.');
    const name = String(event || '*');
    let set = this.listeners.get(name);
    if (!set) this.listeners.set(name, set = new Set());
    const count = Array.from(this.listeners.values()).reduce((total, value) => total + value.size, 0);
    if (count >= this.maxListeners) throw Object.assign(new Error('Lifecycle listener limit exceeded.'), { code: 'LIVE_LIFECYCLE_LISTENER_LIMIT' });
    const record = { listener, once: options.once === true, priority: Number(options.priority) || 0, signal: options.signal || null };
    set.add(record);
    const off = () => { set.delete(record); if (!set.size) this.listeners.delete(name); };
    if (record.signal) {
      if (record.signal.aborted) off();
      else record.signal.addEventListener('abort', off, { once: true });
    }
    return off;
  }

  once(event, listener, options = {}) { return this.on(event, listener, { ...options, once: true }); }

  off(event, listener = null) {
    const set = this.listeners.get(String(event || '*'));
    if (!set) return 0;
    if (!listener) { const count = set.size; this.listeners.delete(String(event || '*')); return count; }
    let removed = 0;
    for (const record of set) if (record.listener === listener) { set.delete(record); removed++; }
    if (!set.size) this.listeners.delete(String(event || '*'));
    return removed;
  }

  async emit(event, payload = {}, options = {}) {
    if (this.closed) return [];
    const name = String(event);
    const envelope = Object.freeze({
      event: name,
      at: Date.now(),
      payload: options.clone === false ? payload : cloneBounded(payload, { maxDepth: 16, maxKeys: 5_000, maxBytes: options.maxBytes || 512 * 1024 }),
    });
    this.history.push(envelope);
    const records = [
      ...(this.listeners.get(name) || []),
      ...(this.listeners.get('*') || []),
    ].sort((a, b) => b.priority - a.priority);
    const results = [];
    for (const record of records) {
      if (record.signal?.aborted) continue;
      try { results.push(await record.listener(envelope.payload, envelope)); }
      catch (error) {
        if (options.errorPolicy === 'throw') throw error;
        const rejected = Promise.reject(error);
        rejected.catch(() => {});
        results.push(rejected);
      }
      if (record.once) this.off(name, record.listener);
    }
    return results;
  }

  snapshot() {
    return {
      closed: this.closed,
      listeners: Object.fromEntries(Array.from(this.listeners, ([event, set]) => [event, set.size])),
      history: this.history.values(),
    };
  }

  close() { this.closed = true; this.listeners.clear(); this.history.clear(); }
}

export default LiveLifecycleBus;
