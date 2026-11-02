
'use strict';

export class RuntimeRegistry {
  constructor(name, options = {}) { this.name = name; this.entries = new Map(); this.frozen = false; this.duplicate = options.duplicate || 'reject'; }
  set(name, value, options = {}) {
    if (this.frozen) throw new Error(`${this.name} registry is frozen.`);
    const key = String(name);
    if (this.entries.has(key) && options.replace !== true && this.duplicate === 'reject') throw new Error(`${this.name} already registered: ${key}`);
    this.entries.set(key, value); return value;
  }
  get(name) { return this.entries.get(String(name)); }
  has(name) { return this.entries.has(String(name)); }
  delete(name) { if (this.frozen) throw new Error(`${this.name} registry is frozen.`); return this.entries.delete(String(name)); }
  values() { return this.entries.values(); }
  entriesArray() { return [...this.entries.entries()]; }
  freeze() { this.frozen = true; return this; }
  clear() { if (!this.frozen) this.entries.clear(); }
  snapshot() { return { name: this.name, size: this.entries.size, frozen: this.frozen, keys: [...this.entries.keys()] }; }
}
