
'use strict';

export class KeepAlive {
  constructor(options = {}) { this.max = Math.max(1, Number(options.max) || 32); this.entries = new Map(); }
  get(key) { const value = this.entries.get(key); if (value) { this.entries.delete(key); this.entries.set(key, value); } return value || null; }
  set(key, value) { if (this.entries.has(key)) this.entries.delete(key); this.entries.set(key, value); while (this.entries.size > this.max) { const [oldest, entry] = this.entries.entries().next().value; this.entries.delete(oldest); void entry?.close?.(); } return value; }
  async delete(key) { const value = this.entries.get(key); this.entries.delete(key); await value?.close?.(); return !!value; }
  async clear() { for (const value of this.entries.values()) await value?.close?.(); this.entries.clear(); }
}
