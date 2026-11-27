'use strict';

import { boundedInteger } from '../shared/safe.js';

export class LiveCapabilityRegistry {
  constructor(options = {}) {
    this.definitions = new Map();
    this.loaded = new Map();
    this.loading = new Map();
    this.failures = new Map();
    this.maxCapabilities = boundedInteger(options.maxCapabilities, 128, 1, 10_000);
    this.lifecycle = options.lifecycle || null;
    this.closed = false;
  }

  define(name, loader, options = {}) {
    if (this.closed) throw Object.assign(new Error('Capability registry is closed.'), { code: 'LIVE_CAPABILITY_CLOSED' });
    const key = String(name || '').trim();
    if (!key || typeof loader !== 'function') throw new TypeError('Capability requires a name and loader function.');
    if (!this.definitions.has(key) && this.definitions.size >= this.maxCapabilities) throw Object.assign(new Error('Capability limit exceeded.'), { code: 'LIVE_CAPABILITY_LIMIT' });
    if (this.definitions.has(key) && options.replace !== true) throw Object.assign(new Error(`Capability already exists: ${key}`), { code: 'LIVE_CAPABILITY_DUPLICATE' });
    this.definitions.set(key, { loader, close: options.close || null, eager: options.eager === true, meta: options.meta || null });
    return this;
  }

  has(name) { return this.definitions.has(String(name)); }
  get(name) { return this.loaded.get(String(name)); }

  async load(name, context = {}) {
    const key = String(name);
    if (this.loaded.has(key)) return this.loaded.get(key);
    if (this.loading.has(key)) return await this.loading.get(key);
    const definition = this.definitions.get(key);
    if (!definition) throw Object.assign(new Error(`Unknown Live capability: ${key}`), { code: 'LIVE_CAPABILITY_UNKNOWN' });
    const work = Promise.resolve()
      .then(() => definition.loader({ name: key, registry: this, ...context }))
      .then((module) => {
        const value = module?.default ?? module;
        this.loaded.set(key, value);
        this.failures.delete(key);
        void this.lifecycle?.emit?.('capability:loaded', { name: key });
        return value;
      })
      .catch((error) => {
        this.failures.set(key, { at: Date.now(), error: error?.message || String(error) });
        void this.lifecycle?.emit?.('capability:failed', { name: key, error: error?.message || String(error) });
        throw error;
      })
      .finally(() => this.loading.delete(key));
    this.loading.set(key, work);
    return await work;
  }

  async loadAll(names, context = {}) { return await Promise.all(Array.from(new Set(names || []), (name) => this.load(name, context))); }
  async loadEager(context = {}) { return await this.loadAll(Array.from(this.definitions).filter(([, value]) => value.eager).map(([name]) => name), context); }

  snapshot() {
    return {
      closed: this.closed,
      defined: Array.from(this.definitions.keys()),
      loaded: Array.from(this.loaded.keys()),
      loading: Array.from(this.loading.keys()),
      failures: Object.fromEntries(this.failures),
    };
  }

  async close() {
    if (this.closed) return;
    this.closed = true;
    const failures = [];
    for (const [name, value] of Array.from(this.loaded).reverse()) {
      const definition = this.definitions.get(name);
      try {
        if (typeof definition?.close === 'function') await definition.close(value);
        else if (typeof value?.close === 'function') await value.close();
        else if (typeof value?.destroy === 'function') await value.destroy();
      } catch (error) { failures.push(error); }
    }
    this.definitions.clear(); this.loaded.clear(); this.loading.clear();
    if (failures.length) throw new AggregateError(failures, 'One or more Live capabilities failed to close.');
  }
}

export default LiveCapabilityRegistry;
