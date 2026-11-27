'use strict';

export class ResourceCache {
  constructor(options = {}) {
    this.maxItems = positive(options.maxItems, 1000); this.maxBytes = positive(options.maxBytes, 32 * 1024 * 1024);
    this.entries = new Map(); this.bytes = 0;
  }
  get(key, options = {}) {
    const id = String(key), entry = this.entries.get(id);
    if (!entry) return undefined;
    if (entry.expiresAt && entry.expiresAt <= Date.now() && options.allowStale !== true) { this.delete(id); return undefined; }
    this.entries.delete(id); this.entries.set(id, entry); return entry;
  }
  set(key, value, options = {}) {
    const id = String(key), now = Date.now();
    const bytes = Number.isFinite(options.bytes) && options.bytes >= 0 ? options.bytes : estimate(value);
    const tags = Array.isArray(options.tags) ? options.tags.map(String) : [];
    const entry = { key: id, value, bytes, tags, createdAt: timestamp(options.createdAt, now), updatedAt: timestamp(options.updatedAt, now), expiresAt: timestamp(options.expiresAt, options.ttlMs > 0 ? now + options.ttlMs : 0), staleAt: timestamp(options.staleAt, options.staleMs > 0 ? now + options.staleMs : 0), metadata: options.metadata ?? null };
    this.delete(id); this.entries.set(id, entry); this.bytes += bytes; this._evict(); return entry;
  }
  delete(key) { const id = String(key), entry = this.entries.get(id); if (!entry) return false; this.entries.delete(id); this.bytes -= entry.bytes; return true; }
  invalidateTag(tag) {
    const target = String(tag);
    let removed = 0;
    for (const [key, entry] of [...this.entries.entries()]) {
      if (entry.tags?.includes(target) || entry.metadata?.tags?.includes?.(target)) {
        if (this.delete(key)) removed += 1;
      }
    }
    return removed;
  }
  invalidateByTag(tag) { return this.invalidateTag(tag); }
  invalidatePrefix(prefix) {
    const target = String(prefix);
    let removed = 0;
    for (const key of [...this.entries.keys()]) {
      if (key.startsWith(target) && this.delete(key)) removed += 1;
    }
    return removed;
  }
  clear() { this.entries.clear(); this.bytes = 0; }
  _evict() { while (this.entries.size && (this.entries.size > this.maxItems || this.bytes > this.maxBytes)) this.delete(this.entries.keys().next().value); }
  dehydrate() { return [...this.entries.values()].map(({ key, value, createdAt, updatedAt, expiresAt, staleAt, metadata }) => ({ key, value, createdAt, updatedAt, expiresAt, staleAt, metadata })); }
  hydrate(entries = []) {
    if (!Array.isArray(entries)) throw new TypeError('Resource cache hydration requires an array.');
    for (const entry of entries) {
      if (!entry || entry.key == null) throw new TypeError('Resource cache entry requires a key.');
      // Preserve absolute deadlines, including past deadlines. Zero alone means no expiry.
      this.set(entry.key, entry.value, entry);
    }
    return this;
  }
  snapshot() { return { size: this.entries.size, bytes: this.bytes, maxItems: this.maxItems, maxBytes: this.maxBytes }; }
}
function estimate(value) { try { return new TextEncoder().encode(JSON.stringify(value) ?? '').byteLength; } catch { return 1; } }
function positive(value, fallback) { const n = Number(value); return Number.isFinite(n) && n > 0 ? Math.floor(n) || 1 : fallback; }
function timestamp(value, fallback) { return Number.isFinite(value) && value >= 0 ? value : fallback; }
