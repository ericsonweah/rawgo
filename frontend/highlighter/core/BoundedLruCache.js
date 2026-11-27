'use strict';

import { byteLength, positiveInteger } from './safe.js';

/** Byte-accounted LRU cache. No timers, watchers, or background work. */
export class BoundedLruCache {
  constructor(options = {}) {
    this.maxItems = positiveInteger(options.maxItems, 512, 1_000_000, 'maxItems');
    this.maxBytes = positiveInteger(options.maxBytes, 32 * 1024 * 1024, Number.MAX_SAFE_INTEGER, 'maxBytes');
    this.sizeOf = typeof options.sizeOf === 'function' ? options.sizeOf : defaultSizeOf;
    this.map = new Map();
    this.bytes = 0;
    this.stats = { hits: 0, misses: 0, sets: 0, evictions: 0, rejected: 0, highWaterBytes: 0 };
  }

  get size() { return this.map.size; }

  get(key) {
    if (!this.map.has(key)) { this.stats.misses++; return undefined; }
    const entry = this.map.get(key);
    this.map.delete(key);
    this.map.set(key, entry);
    this.stats.hits++;
    return entry.value;
  }

  has(key) { return this.map.has(key); }

  set(key, value, options = {}) {
    const bytes = Number.isSafeInteger(options.bytes) ? options.bytes : this.sizeOf(value, key);
    if (!Number.isSafeInteger(bytes) || bytes < 0 || bytes > this.maxBytes) {
      this.stats.rejected++;
      return false;
    }
    const existing = this.map.get(key);
    if (existing) { this.bytes -= existing.bytes; this.map.delete(key); }
    this.map.set(key, { value, bytes, createdAt: Date.now() });
    this.bytes += bytes;
    this.stats.sets++;
    this.stats.highWaterBytes = Math.max(this.stats.highWaterBytes, this.bytes);
    this.prune();
    return this.map.has(key);
  }

  delete(key) {
    const entry = this.map.get(key);
    if (!entry) return false;
    this.map.delete(key);
    this.bytes -= entry.bytes;
    return true;
  }

  prune() {
    while (this.map.size > this.maxItems || this.bytes > this.maxBytes) {
      const oldest = this.map.keys().next().value;
      if (oldest === undefined) break;
      this.delete(oldest);
      this.stats.evictions++;
    }
    return this;
  }

  clear() { this.map.clear(); this.bytes = 0; }

  snapshot() {
    return Object.freeze({
      size: this.size,
      bytes: this.bytes,
      maxItems: this.maxItems,
      maxBytes: this.maxBytes,
      stats: Object.freeze({ ...this.stats }),
    });
  }
}

function defaultSizeOf(value, key) {
  if (typeof value === 'string') return byteLength(value) + byteLength(key);
  try { return byteLength(JSON.stringify(value)) + byteLength(key); }
  catch { return 1024 + byteLength(key); }
}

export default BoundedLruCache;
