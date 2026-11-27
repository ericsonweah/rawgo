'use strict';

import { createId, throwIfAborted } from '../internal/utils.js';

export class OfflineQueue {
  constructor(options = {}) {
    this.maxItems = limit(options.maxItems, 1000); this.maxBytes = limit(options.maxBytes, 8 * 1024 * 1024);
    this.overflow = options.overflow || 'reject'; this.items = []; this.bytes = 0;
    this.handler = options.handler || null; this.running = false; this.persistence = options.persistence || null;
    this.key = options.key || 'offline-queue';
    this._mutations = Promise.resolve(); this._flushing = null; this._activeId = null;
  }
  _exclusive(work) { const result = this._mutations.then(work); this._mutations = result.catch(() => {}); return result; }
  async restore() {
    return this._exclusive(async () => {
      if (this.running) throw new Error('Cannot restore an offline queue while flushing.');
      const stored = await this.persistence?.get?.(this.key);
      if (stored == null) return this;
      if (!Array.isArray(stored)) throw new TypeError('Persisted offline queue must be an array.');
      const ids = new Set();
      const items = stored.map(item => {
        if (!item || typeof item.id !== 'string' || ids.has(item.id)) throw new Error('Persisted offline queue contains an invalid or duplicate ID.');
        ids.add(item.id); const payload = serializable(item.payload);
        if (!Number.isSafeInteger(item.attempts) || item.attempts < 0) throw new Error('Persisted offline queue has invalid attempts.');
        return { ...item, payload, bytes: size(payload) };
      });
      const bytes = items.reduce((sum, item) => sum + item.bytes, 0);
      if (items.length > this.maxItems || bytes > this.maxBytes) throw new Error('Persisted offline queue exceeds configured capacity.');
      this.items = items; this.bytes = bytes; return this;
    });
  }
  async clear() {
    return this._exclusive(async () => {
      this.items = [];
      this.bytes = 0;
      if (this.persistence?.delete) await this.persistence.delete(this.key);
      else await this.persistence?.set?.(this.key, []);
      return this;
    });
  }
  async enqueue(payload, options = {}) {
    const copy = serializable(payload), bytes = size(copy);
    if (bytes > this.maxBytes) throw new Error('Offline queue item exceeds byte limit.');
    return this._exclusive(async () => {
      const item = { id: options.id || createId('offline'), payload: copy, bytes, attempts: 0, createdAt: Date.now(), idempotencyKey: options.idempotencyKey || null };
      if (this.items.some(existing => existing.id === item.id)) throw new Error(`Duplicate offline queue ID: ${item.id}`);
      const next = this.items.slice(); let total = this.bytes;
      while (next.length >= this.maxItems || total + bytes > this.maxBytes) {
        if (this.overflow !== 'drop-oldest') throw new Error('Offline queue capacity exceeded.');
        const index = next.findIndex(existing => existing.id !== this._activeId);
        if (index < 0) throw new Error('Offline queue capacity is occupied by an active delivery.');
        total -= next.splice(index, 1)[0].bytes;
      }
      next.push(item); await this._commit(next); return serializable(item);
    });
  }
  flush(handler = this.handler, options = {}) {
    if (this._flushing) return this._flushing;
    if (typeof handler !== 'function') return Promise.resolve();
    this.running = true;
    this._flushing = this._flush(handler, options).finally(() => { this.running = false; this._flushing = null; this._activeId = null; });
    return this._flushing;
  }
  async _flush(handler, options) {
    const maxAttempts = limit(options.maxAttempts, 5);
    for (;;) {
      throwIfAborted(options.signal);
      const item = await this._exclusive(() => { const item = this.items[0]; this._activeId = item?.id || null; return item; });
      if (!item) return;
      let deliveryError, failedDelivery = false;
      try { await handler(serializable(item.payload), { ...serializable(item), signal: options.signal }); }
      catch (error) { deliveryError = error; failedDelivery = true; }
      if (failedDelivery) {
        throwIfAborted(options.signal);
        const failed = { ...item, attempts: item.attempts + 1 };
        if (failed.attempts >= maxAttempts) {
          if (options.deadLetter) await options.deadLetter(failed, deliveryError);
          await this._exclusive(() => this._commit(this.items.filter(existing => existing.id !== item.id)));
          continue;
        }
        await this._exclusive(() => this._commit(this.items.map(existing => existing.id === item.id ? failed : existing)));
        throw deliveryError;
      }
      // Delivery and durable acknowledgement are separate operations. A storage
      // failure leaves the delivered item pending for at-least-once retry; it must
      // never dead-letter that item or discard its undelivered successor.
      await this._exclusive(() => this._commit(this.items.filter(existing => existing.id !== item.id)));
    }
  }
  async _commit(items) { await this.persistence?.set?.(this.key, serializable(items)); this.items = items; this.bytes = items.reduce((sum, item) => sum + item.bytes, 0); }
  async _persist() { await this.persistence?.set?.(this.key, serializable(this.items)); }
  snapshot() { return { items: this.items.length, bytes: this.bytes, running: this.running, maxItems: this.maxItems, maxBytes: this.maxBytes }; }
}
function serializable(value) { const text = JSON.stringify(value); if (text === undefined) throw new TypeError('Offline queue payload must be JSON serializable.'); return JSON.parse(text); }
function size(value) { return new TextEncoder().encode(JSON.stringify(value)).byteLength; }
function limit(value, fallback) { const n = Number(value); return Number.isFinite(n) && n >= 1 ? Math.floor(n) : fallback; }
