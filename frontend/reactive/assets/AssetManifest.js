
'use strict';

import { AssetDescriptor, asset } from './AssetDescriptor.js';

export class AssetManifest {
  constructor(entries = [], options = {}) {
    this.id = options.id || 'application'; this.buildId = options.buildId || null; this.base = options.base || null; this.entries = new Map(); this.frozen = false;
    this.addMany(entries);
  }
  add(input, defaults = {}) {
    if (this.frozen) throw new Error('Asset manifest is frozen.');
    const descriptor = asset(input, defaults);
    if (this.entries.has(descriptor.id) && defaults.replace !== true) {
      const current = this.entries.get(descriptor.id);
      if (JSON.stringify(current) !== JSON.stringify(descriptor)) throw new Error(`Conflicting asset descriptor: ${descriptor.id}`);
      return current;
    }
    this.entries.set(descriptor.id, descriptor); return descriptor;
  }
  addMany(entries, defaults = {}) {
    if (!entries) return this;
    if (entries instanceof AssetManifest) entries = entries.values();
    if (!Array.isArray(entries) && typeof entries === 'object' && !entries[Symbol.iterator]) entries = Object.entries(entries).map(([id, value]) => typeof value === 'string' ? { id, url: value } : { id, ...value });
    for (const entry of entries || []) this.add(entry, defaults);
    return this;
  }
  get(id) { return this.entries.get(String(id)) || null; }
  has(id) { return this.entries.has(String(id)); }
  values() { return this.entries.values(); }
  freeze() { this.frozen = true; return this; }
  resolve(input) {
    if (input instanceof AssetDescriptor) return input;
    if (typeof input === 'string' && this.has(input)) return this.get(input);
    return asset(input);
  }
  merge(other, options = {}) { const next = new AssetManifest(this.values(), { id: options.id || this.id, buildId: options.buildId || this.buildId, base: options.base || this.base }); next.addMany(other instanceof AssetManifest ? other.values() : other, { replace: options.replace }); return next; }
  toJSON() { return { id: this.id, buildId: this.buildId, base: this.base, assets: [...this.entries.values()].map((entry) => entry.toJSON()) }; }
  static from(value) { if (value instanceof AssetManifest) return value; if (value?.assets) return new AssetManifest(value.assets, value); return new AssetManifest(value || []); }
}
