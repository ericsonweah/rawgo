'use strict';

import { UniversalViewModuleError } from '../errors/UniversalViewBrowserError.js';
import { deepFreeze } from '../support/safe.js';

function globalPath(...names) {
  return async () => {
    for (const name of names) {
      const value = name.split('.').reduce((current, part) => current?.[part], globalThis);
      if (value) return value;
    }
    return null;
  };
}

export class BrowserCapabilityRegistry {
  constructor(options = {}) {
    this.modulePolicy = options.modulePolicy || null;
    this.entries = new Map();
    this.values = new Map();
    this.inflight = new Map();
    this.closed = false;
    this.frozen = false;
    this.metrics = { resolves: 0, hits: 0, failures: 0 };
    if (options.defaults !== false) this.registerDefaults();
    for (const [name, definition] of Object.entries(options.capabilities || {})) this.register(name, definition, { replace: true });
  }

  registerDefaults() {
    this.register('reactivity', { specifier: '#reactivity', required: true });
    this.register('directives', { specifier: '#directives' });
    this.register('resources', { specifier: '#resource' });
    this.register('cache', { specifier: '#cache' });
    this.register('persistence', { specifier: '#storage' });
    this.register('cross-tab', { specifier: '#cache-observer' });
    this.register('offline', { specifier: '#offline-queue' });
    this.register('mvc', { specifier: '#mvc' });
    this.register('realtime', { specifier: '#ws', construct: false });
    this.register('live', { loader: globalPath('RawGo.live', 'RawNode.live', 'rawgo.live', 'rawnode.live', 'RawGoLive', 'RawNodeLive') });
    this.register('sdspa', { loader: globalPath('RawGo.sdspa', 'RawNode.sdspa', 'rawgo.sdspa', 'rawnode.sdspa', 'RawGoSdspa', 'RawNodeSdspa') });
    this.register('editor', { loader: globalPath('RawGo.editor', 'RawNode.editor', 'rawgo.editor', 'rawnode.editor', 'RawGoEditor', 'RawNodeEditor') });
    this.register('islands', { value: true });
    this.register('companions', { value: true });
    return this;
  }

  register(name, definition, options = {}) {
    if (this.closed) throw new UniversalViewModuleError('Capability registry is closed.', { code: 'UNIVERSAL_VIEW_CAPABILITY_REGISTRY_CLOSED' });
    if (this.frozen) throw new UniversalViewModuleError('Capability registry is frozen.', { code: 'UNIVERSAL_VIEW_CAPABILITY_REGISTRY_FROZEN' });
    const key = String(name || '').trim();
    if (!key) throw new TypeError('Capability name is required.');
    if (this.entries.has(key) && options.replace !== true) throw new Error(`Universal View capability already exists: ${key}.`);
    const record = typeof definition === 'function'
      ? { loader: definition }
      : definition && typeof definition === 'object'
        ? { ...definition }
        : { value: definition };
    if (record.specifier) this.modulePolicy?.authorize?.(record.specifier);
    this.entries.set(key, Object.freeze({ owned: false, ...record }));
    this.values.delete(key);
    this.inflight.delete(key);
    return this;
  }

  freeze() { this.frozen = true; return this; }

  has(name) { return this.entries.has(String(name)); }
  loaded(name) { return this.values.has(String(name)); }
  get(name, fallback = null) { return this.values.get(String(name)) ?? fallback; }

  async resolve(name, context = {}) {
    if (this.closed) throw new UniversalViewModuleError('Capability registry is closed.', { code: 'UNIVERSAL_VIEW_CAPABILITY_REGISTRY_CLOSED' });
    const key = String(name);
    if (this.values.has(key)) { this.metrics.hits++; return this.values.get(key); }
    if (this.inflight.has(key)) return await this.inflight.get(key);
    const definition = this.entries.get(key);
    if (!definition) throw new UniversalViewModuleError(`Universal View capability is not registered: ${key}.`, { code: 'UNIVERSAL_VIEW_CAPABILITY_UNREGISTERED', details: { capability: key } });
    const operation = (async () => {
      this.metrics.resolves++;
      let value;
      if (Object.prototype.hasOwnProperty.call(definition, 'value')) value = definition.value;
      else if (typeof definition.loader === 'function') value = await definition.loader({ ...context, capability: key, registry: this });
      else if (definition.specifier) {
        if (!this.modulePolicy) throw new UniversalViewModuleError('Capability module policy is unavailable.', { code: 'UNIVERSAL_VIEW_MODULE_POLICY_MISSING' });
        value = await this.modulePolicy.import(definition.specifier, { ...context, capability: key });
      }
      if (value == null && definition.required === true) throw new UniversalViewModuleError(`Required Universal View capability '${key}' is unavailable.`, { code: 'UNIVERSAL_VIEW_CAPABILITY_REQUIRED' });
      this.values.set(key, value);
      return value;
    })().catch((error) => {
      this.metrics.failures++;
      throw error;
    }).finally(() => this.inflight.delete(key));
    this.inflight.set(key, operation);
    return await operation;
  }

  async resolveMany(names = [], context = {}) {
    const unique = [...new Set((names || []).map(String))];
    const values = await Promise.all(unique.map((name) => this.resolve(name, context)));
    return Object.fromEntries(unique.map((name, index) => [name, values[index]]));
  }

  snapshot() {
    return deepFreeze({
      closed: this.closed,
      frozen: this.frozen,
      registered: [...this.entries.keys()].sort(),
      loaded: [...this.values.keys()].sort(),
      inflight: [...this.inflight.keys()].sort(),
      metrics: { ...this.metrics },
    });
  }

  async close() {
    if (this.closed) return;
    this.closed = true;
    const names = [...this.values.keys()].reverse();
    for (const name of names) {
      const definition = this.entries.get(name);
      if (definition?.owned !== true) continue;
      const value = this.values.get(name);
      try {
        if (typeof value?.[Symbol.asyncDispose] === 'function') await value[Symbol.asyncDispose]();
        else if (typeof value?.dispose === 'function') await value.dispose();
        else if (typeof value?.close === 'function') await value.close();
      } catch {}
    }
    this.entries.clear();
    this.values.clear();
    this.inflight.clear();
  }
}

export default BrowserCapabilityRegistry;
