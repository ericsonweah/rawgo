
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { createId, normalizeUrl, throwIfAborted } from '../internal/utils.js';
import { AssetManifest } from './AssetManifest.js';
import { AssetGraph } from './AssetGraph.js';
import { loadAsset } from './AssetLoaders.js';
import { HeadManager } from './HeadManager.js';

export class AssetManager extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 500, errorHandler: options.onError });
    this.manifest = AssetManifest.from(options.manifest || []);
    this.graph = new AssetGraph(this.manifest);
    this.security = options.security || null;
    this.metrics = options.metrics || null;
    this.loaders = options.loaders || null;
    this.document = options.document !== undefined ? options.document : (globalThis.document || null);
    this.base = options.base || this.manifest.base || this.document?.baseURI || 'http://rawnode.local/';
    this.maxRecords = Math.max(16, Number(options.maxRecords) || 10_000);
    this.records = new Map();
    this.ownerAssets = new Map();
    this.transactions = new Map();
    this.head = options.head || new HeadManager({ document: this.document });
    this.ssrCollected = new Map();
    this.closed = false;
  }
  register(entries, defaults = {}) { this.manifest.addMany(entries, defaults); return this; }
  plan(requested) { return this.graph.plan(requested); }
  begin(options = {}) { if (this.closed) throw new Error('AssetManager is closed.'); const transaction = new AssetTransaction(this, options); this.transactions.set(transaction.id, transaction); return transaction; }
  resolveUrl(descriptor) { return normalizeUrl(descriptor.url, this.base).href; }
  async load(input, options = {}) {
    if (this.closed) throw new Error('AssetManager is closed.');
    throwIfAborted(options.signal);
    const descriptor = this.manifest.resolve(input);
    const attachOwner = (rec) => {
      if (options.owner) {
        const ownerId = String(options.owner);
        rec.owners.add(ownerId);
        let set = this.ownerAssets.get(ownerId);
        if (!set) this.ownerAssets.set(ownerId, set = new Set());
        set.add(descriptor.id);
      }
      return rec;
    };
    let record = this.records.get(descriptor.id);
    if (record?.state === 'loaded') return attachOwner(record);
    if (!record) {
      if (this.records.size >= this.maxRecords) throw new Error('Asset record limit exceeded.');
      record = { descriptor, state: 'idle', owners: new Set(), value: null, handle: null, node: null, moduleCleanups: new Map(), error: null, promise: null, loadedAt: null, waiters: new Set(), controller: null };
      this.records.set(descriptor.id, record);
    }
    if (!record.waiters) record.waiters = new Set();
    if (!record.promise) {
      record.state = 'loading';
      record.controller = new AbortController();
      const loadSignal = record.controller.signal;
      const stop = this.metrics?.time?.('asset_load_duration_ms', { type: descriptor.type });
      record.promise = (async () => {
        try {
          throwIfAborted(loadSignal);
          const customLoader = descriptor.loader || this.loaders?.[descriptor.type];
          if (typeof customLoader === 'function') {
            const customResult = await customLoader(descriptor, { signal: loadSignal, document: this.document, manager: this });
            throwIfAborted(loadSignal);
            const value = customResult && typeof customResult === 'object' && 'value' in customResult ? customResult.value : customResult;
            const node = customResult && typeof customResult === 'object' && 'node' in customResult ? customResult.node : (typeof customResult?.remove === 'function' ? customResult : null);
            record.value = value;
            record.handle = customResult && typeof customResult === 'object' && 'handle' in customResult ? customResult.handle : value;
            record.node = node;
            record.error = null;
            record.state = 'loaded';
            record.loadedAt = Date.now();
            this.metrics?.increment?.('asset_loaded', 1, { type: descriptor.type });
            this.emit('loaded', descriptor, record);
            return record;
          }
          if (!this.document) {
            this.ssrCollected.set(descriptor.id, descriptor);
            record.error = null;
            record.state = 'loaded'; record.loadedAt = Date.now(); return record;
          }
          const loaded = await loadAsset(descriptor, { signal: loadSignal, document: this.document, resolveUrl: (value) => this.resolveUrl(value), importPolicy: this.security?.imports || { import: (value) => import(value.url || value) }, csp: this.security?.csp, moduleId: descriptor.id });
          record.value = loaded.value; record.handle = loaded.value ?? loaded.node; record.node = loaded.node; record.error = null; record.state = 'loaded'; record.loadedAt = Date.now(); this.metrics?.increment?.('asset_loaded', 1, { type: descriptor.type }); this.emit('loaded', descriptor, record); return record;
        } catch (error) {
          record.state = 'failed'; record.error = error; this.metrics?.increment?.('asset_failed', 1, { type: descriptor.type }); this.emit('assetError', error, descriptor); throw error;
        } finally { record.promise = null; record.controller = null; stop?.(); }
      })();
      record.promise.catch(() => {});
    }
    const sharedPromise = record.promise;
    const waiter = {};
    record.waiters.add(waiter);
    if (!options.signal) {
      return sharedPromise.then((res) => attachOwner(res)).finally(() => {
        record.waiters.delete(waiter);
      });
    }
    return new Promise((resolve, reject) => {
      const onAbort = () => {
        record.waiters.delete(waiter);
        if (record.waiters.size === 0 && record.controller) {
          record.controller.abort(options.signal.reason);
        }
        reject(options.signal.reason || new DOMException('The operation was aborted.', 'AbortError'));
      };
      const cleanup = () => {
        record.waiters.delete(waiter);
        options.signal.removeEventListener('abort', onAbort);
      };
      if (options.signal.aborted) {
        onAbort();
        return;
      }
      options.signal.addEventListener('abort', onAbort, { once: true });
      sharedPromise.then(
        (res) => { cleanup(); resolve(attachOwner(res)); },
        (err) => { cleanup(); reject(err); }
      );
    });
  }
  async acquire(input, owner, options = {}) {
    if (this.closed) throw new Error('AssetManager is closed.');
    throwIfAborted(options.signal);
    const descriptor = this.manifest.resolve(input); const ownerId = String(owner || 'application');
    let record = await this.load(descriptor, options);
    if (this.closed) throw new Error('AssetManager is closed.');
    throwIfAborted(options.signal);
    if (!record.owners.has(ownerId)) {
      record.owners.add(ownerId); let set = this.ownerAssets.get(ownerId); if (!set) this.ownerAssets.set(ownerId, set = new Set()); set.add(descriptor.id);
      await this._activateLifecycle(record, ownerId, options.context);
      this.emit('acquired', descriptor, ownerId);
    }
    return record;
  }
  async _activateLifecycle(record, owner, context) {
    const lifecycle = record.descriptor.lifecycle || record.value;
    const fn = lifecycle?.activate || lifecycle?.mount;
    if (typeof fn !== 'function' || record.moduleCleanups.has(owner)) return;
    const cleanup = await fn({ owner, descriptor: record.descriptor, manager: this, ...(context || {}) });
    if (typeof cleanup === 'function') record.moduleCleanups.set(owner, cleanup);
    else if (typeof lifecycle?.deactivate === 'function' || typeof lifecycle?.unmount === 'function') record.moduleCleanups.set(owner, () => (lifecycle.deactivate || lifecycle.unmount)({ owner, descriptor: record.descriptor, manager: this, ...(context || {}) }));
  }
  async release(owner, options = {}) {
    const ownerId = String(owner); const ids = this.ownerAssets.get(ownerId); if (!ids) return 0; let released = 0;
    const errors = [];
    try {
      for (const id of [...ids]) {
        const record = this.records.get(id); if (!record) continue;
        const cleanup = record.moduleCleanups.get(ownerId);
        if (cleanup) {
          record.moduleCleanups.delete(ownerId);
          try { await cleanup(); } catch (error) { errors.push(error); this.emit('assetError', error, record.descriptor); }
        }
        record.owners.delete(ownerId); released++;
        if (!record.owners.size && record.descriptor.unload === 'when-unused') {
          try { this._unload(record, options); } catch (error) { errors.push(error); this.emit('assetError', error, record.descriptor); }
        }
      }
    } finally {
      this.ownerAssets.delete(ownerId);
      try { this.head.release(ownerId); } catch (error) { errors.push(error); }
    }
    if (errors.length === 1) throw errors[0];
    if (errors.length > 1) throw new AggregateError(errors, `Asset release failed for owner ${ownerId}.`);
    return released;
  }
  _unload(record, options = {}) {
    try { if (typeof globalThis.Worker === 'function' && record.value instanceof globalThis.Worker) record.value.terminate(); } catch {}
    if (record.node && options.keepNode !== true) record.node.remove?.();
    record.node = null; record.value = null; record.state = 'idle'; record.loadedAt = null;
    if (options.forget === true) this.records.delete(record.descriptor.id);
    this.emit('unloaded', record.descriptor);
  }
  collectForSsr(requested) { for (const descriptor of this.plan(requested)) this.ssrCollected.set(descriptor.id, descriptor); return [...this.ssrCollected.values()]; }
  serializeState() { return { buildId: this.manifest.buildId, assets: [...this.records.values()].filter((r) => r.state === 'loaded').map((r) => r.descriptor.id), collected: [...this.ssrCollected.keys()] }; }
  hydrateState(state, owner = 'application') { for (const id of state?.assets || []) { const descriptor = this.manifest.get(id); if (!descriptor) continue; const record = this.records.get(id) || { descriptor, state: 'loaded', owners: new Set(), value: null, node: null, moduleCleanups: new Map(), error: null, promise: null, loadedAt: Date.now() }; record.state = 'loaded'; record.owners.add(owner); this.records.set(id, record); let set = this.ownerAssets.get(owner); if (!set) this.ownerAssets.set(owner, set = new Set()); set.add(id); } }
  snapshot() { return { records: this.records.size, loaded: [...this.records.values()].filter((r) => r.state === 'loaded').length, owners: this.ownerAssets.size, transactions: this.transactions.size, collected: this.ssrCollected.size, assets: [...this.records.values()].map((r) => ({ id: r.descriptor.id, type: r.descriptor.type, state: r.state, owners: [...r.owners], loadedAt: r.loadedAt, error: r.error?.message || null })) }; }
  async close() { if (this.closed) return; this.closed = true; for (const transaction of [...this.transactions.values()]) await transaction.rollback(); for (const owner of [...this.ownerAssets.keys()]) await this.release(owner, { forget: true }); this.records.clear(); this.ssrCollected.clear(); super.close(); }
}

export class AssetTransaction {
  constructor(manager, options = {}) { this.manager = manager; this.id = options.id || createId('asset-tx'); this.owner = String(options.owner || this.id); this.signal = options.signal; this.state = 'open'; this.descriptors = []; this.acquired = []; this.previousOwner = options.previousOwner || null; this.context = options.context || null; }
  plan(requested) { if (this.state !== 'open') throw new Error('Asset transaction is not open.'); this.descriptors = this.manager.plan(requested); return this.descriptors; }
  async preload(requested = this.descriptors) { const descriptors = requested === this.descriptors ? this.descriptors : this.manager.plan(requested); await Promise.all(descriptors.filter((d) => d.preload).map((d) => this.manager.load(d, { signal: this.signal }))); return this; }
  async acquire(requested = this.descriptors) { const descriptors = requested === this.descriptors ? this.descriptors : this.manager.plan(requested); for (const descriptor of descriptors) { throwIfAborted(this.signal); await this.manager.acquire(descriptor, this.owner, { signal: this.signal, context: this.context }); this.acquired.push(descriptor.id); } return this; }
  async commit(options = {}) { if (this.state !== 'open') return this; this.state = 'committed'; if (options.head) this.manager.head.apply(options.head, this.owner); if (options.releasePrevious !== false && this.previousOwner && this.previousOwner !== this.owner) await this.manager.release(this.previousOwner); this.manager.transactions.delete(this.id); return this; }
  async rollback() { if (this.state !== 'open') return this; this.state = 'rolled-back'; await this.manager.release(this.owner); this.manager.transactions.delete(this.id); return this; }
}
