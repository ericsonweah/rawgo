'use strict';

import { signal, computed } from '../libs/reactivity.js';
import { createId, composeAbortSignals } from '../internal/utils.js';
import { ResourceCache } from './ResourceCache.js';

export class Resource {
  constructor(loader, options = {}) {
    if (typeof loader !== 'function') throw new TypeError('Resource loader must be a function.');
    this.id = options.id || createId('resource'); this.key = options.key ?? this.id; this.loader = loader;
    this.cache = options.cache || new ResourceCache(options.cacheOptions); this.ttlMs = duration(options.ttlMs); this.staleMs = duration(options.staleMs); this.scope = options.scope || null;
    this.data = signal(options.initialValue); this.error = signal(null); this.status = signal(options.initialValue === undefined ? 'idle' : 'success'); this.updatedAt = signal(0);
    this.generation = 0; this.controller = null; this._inflight = null; this.closed = false; this._freshness = signal(0); this._expiryTimer = null;
    this.isIdle = computed(() => this.status() === 'idle'); this.isLoading = computed(() => this.status() === 'loading'); this.isRefreshing = computed(() => this.status() === 'refreshing');
    this.isStale = computed(() => { this._freshness(); const entry = this.cache.get(this.key, { allowStale: true }); return !!entry && isStale(entry); });
    this.scope?.defer?.(() => this.close(), { type: 'resource' });
  }
  _assertOpen() { if (this.closed) throw new Error('Resource is closed.'); }
  _track(entry) {
    clearTimeout(this._expiryTimer); this._freshness.set(this._freshness() + 1);
    const deadlines = [entry?.staleAt, entry?.expiresAt].filter(at => at > Date.now());
    if (deadlines.length) { this._expiryTimer = setTimeout(() => this._track(entry), Math.min(2 ** 31 - 1, Math.max(1, Math.min(...deadlines) - Date.now()))); this._expiryTimer.unref?.(); }
  }
  async load(options = {}) {
    this._assertOpen();
    const cached = this.cache.get(this.key, { allowStale: options.allowStale === true });
    if (cached && options.force !== true) {
      this.data.set(cached.value); this.updatedAt.set(cached.updatedAt); this.error.set(null); this._track(cached);
      this.status.set(isStale(cached) ? 'refreshing' : 'success');
      if (this.status() === 'refreshing') void this.load({ ...options, force: true, background: true }).catch(() => {});
      return cached.value;
    }
    const generation = ++this.generation; this.controller?.abort(new Error('Resource load superseded.'));
    const controller = this.controller = new AbortController();
    const signals = composeAbortSignals([controller.signal, this.scope?.signal, options.signal]);
    this.status.set(this.data() === undefined ? 'loading' : 'refreshing'); this.error.set(null);
    const runPromise = (async () => {
      try {
        const value = await abortable(() => this.loader({ ...options, signal: signals.signal, resource: this, previous: this.data() }), signals.signal);
        if (generation !== this.generation || signals.signal?.aborted || this.closed) {
          await Promise.resolve();
          if (this._inflight && this._inflight !== runPromise) {
            try { return await this._inflight; } catch { return this.data(); }
          }
          return this.data();
        }
        const entry = this.cache.set(this.key, value, { ttlMs: this.ttlMs, staleMs: this.staleMs });
        this.data.set(value); this.updatedAt.set(entry.updatedAt); this.status.set('success'); this._track(entry); return value;
      } catch (error) {
        if (generation !== this.generation || signals.signal?.aborted || this.closed) {
          if (generation === this.generation && !this.closed) this.status.set(this.data() === undefined ? 'idle' : 'success');
          await Promise.resolve();
          if (this._inflight && this._inflight !== runPromise) {
            try { return await this._inflight; } catch { return this.data(); }
          }
          return this.data();
        }
        this.error.set(error); this.status.set('error'); throw error;
      } finally {
        signals.dispose();
        if (this.controller === controller) this.controller = null;
        if (this._inflight === runPromise) this._inflight = null;
      }
    })();
    this._inflight = runPromise;
    return runPromise;
  }
  refresh(options = {}) { return this.load({ ...options, force: true }); }
  prefetch(options = {}) { return this.load({ ...options, background: true }); }
  invalidate(options = {}) {
    this._assertOpen();
    this._inflight = null;
    this.cancel(new Error('Resource invalidated.'));
    this.cache.delete(this.key);
    if (options.preserveData !== true) {
      this.data.set(undefined);
      this.updatedAt.set(0);
    }
    this.error.set(null);
    this.status.set('idle');
    this._track(null);
  }
  async mutate(updater, options = {}) {
    this._assertOpen(); this._inflight = null; this.cancel(new Error('Resource mutated.'));
    const generation = ++this.generation, previous = this.data(), previousUpdatedAt = this.updatedAt(), previousEntry = this.cache.get(this.key, { allowStale: true });
    const optimistic = typeof updater === 'function' ? updater(previous) : updater;
    this.data.set(optimistic); this.error.set(null); this.status.set('success'); this._track(this.cache.set(this.key, optimistic, { ttlMs: this.ttlMs, staleMs: this.staleMs }));
    try {
      const committed = options.commit ? await options.commit(optimistic, previous) : optimistic;
      if (generation !== this.generation || this.closed) return this.data();
      const entry = this.cache.set(this.key, committed, { ttlMs: this.ttlMs, staleMs: this.staleMs }); this.data.set(committed); this.updatedAt.set(entry.updatedAt); this._track(entry); return committed;
    } catch (error) {
      if (generation === this.generation && !this.closed && options.rollback !== false) {
        this.data.set(previous);
        this.updatedAt.set(previousUpdatedAt);
        if (previousEntry !== undefined || previous !== undefined) {
          this.status.set('success');
          this._track(this.cache.set(this.key, previous, { ttlMs: this.ttlMs, staleMs: this.staleMs }));
        } else {
          this.cache.delete(this.key);
          this.status.set('idle');
          this._track(null);
        }
      }
      throw error;
    }
  }
  cancel(reason) { this.generation++; this._inflight = null; this.controller?.abort(reason); this.controller = null; this.status.set(this.data() === undefined ? 'idle' : 'success'); }
  dehydrate() { const entry = this.cache.get(this.key, { allowStale: true }); return { id: this.id, key: this.key, value: this.data(), status: this.status(), updatedAt: this.updatedAt(), expiresAt: entry?.expiresAt || 0, staleAt: entry?.staleAt || 0 }; }
  hydrate(state) {
    this._assertOpen(); if (!state || state.key !== this.key) return false;
    this.cancel(new Error('Resource hydrated.')); this.data.set(state.value); this.status.set(state.status || 'success'); this.error.set(null); this.updatedAt.set(state.updatedAt ?? Date.now());
    this._track(this.cache.set(this.key, state.value, { ttlMs: this.ttlMs, staleMs: this.staleMs, updatedAt: state.updatedAt, expiresAt: state.expiresAt, staleAt: state.staleAt })); return true;
  }
  close() { if (this.closed) return; this.closed = true; this.cancel(new Error('Resource closed.')); clearTimeout(this._expiryTimer); }
}
export function createResource(loader, options) { return new Resource(loader, options); }
function duration(value) { const n = Number(value); return Number.isFinite(n) && n > 0 ? n : 0; }
function isStale(entry) { return !!((entry.staleAt && entry.staleAt <= Date.now()) || (entry.expiresAt && entry.expiresAt <= Date.now())); }
function abortable(operation, signal) {
  if (signal?.aborted) return Promise.reject(signal.reason);
  return new Promise((resolve, reject) => {
    const abort = () => { cleanup(); reject(signal.reason); };
    const cleanup = () => signal?.removeEventListener('abort', abort);
    signal?.addEventListener('abort', abort, { once: true });
    Promise.resolve().then(() => { if (signal?.aborted) throw signal.reason; return operation(); }).then(value => { cleanup(); resolve(value); }, error => { cleanup(); reject(error); });
  });
}
