'use strict';

// resources/assets/js/reactive/core/Store.js

import { createCache } from '../libs/create-cache.js';
import { idbPersistence } from '../libs/persistenceidb.js';
import { attachLiveSyncedCache } from '../libs/live-sync-cache.js';
import { untrack } from '../libs/reactivity.js';
import { EventBus } from '../internal/EventBus.js';
import {
  AsyncCleanupStack,
  BLOCKED_KEYS,
  byteLength,
  cloneStructured,
  composeAbortSignals,
  cooperativeYield,
  createId,
  isPlainObject,
  safeObject,
  throwIfAborted,
} from './MvcSupport.js';

const DEFAULT_UI_KEYS = Object.freeze(['notifications', 'errors', 'old']);
const STORE_PROFILES = Object.freeze({
  compat: Object.freeze({ strictParams: false, remoteFailFast: false, vaultFailFast: false }),
  enterprise: Object.freeze({ strictParams: true, remoteFailFast: false, vaultFailFast: true }),
  production: Object.freeze({ strictParams: true, remoteFailFast: false, vaultFailFast: true }),
  strict: Object.freeze({ strictParams: true, remoteFailFast: true, vaultFailFast: true }),
});

export class StoreError extends Error {
  constructor(message, options = {}) {
    super(message, options.cause ? { cause: options.cause } : undefined);
    this.name = options.name || 'StoreError';
    this.code = options.code || 'STORE_ERROR';
    this.details = options.details || null;
    this.recoverable = options.recoverable ?? true;
  }
}

export class StoreParamError extends StoreError {
  constructor(name, message, options = {}) {
    super(message || `Unable to resolve store parameter '${name}'.`, {
      ...options,
      name: 'StoreParamError',
      code: options.code || 'STORE_PARAM_ERROR',
      details: { ...(options.details || {}), name },
    });
    this.param = name;
  }
}

function resolveProfile(profile = 'compat') {
  const name = String(profile || 'compat').toLowerCase();
  return { ...(STORE_PROFILES[name] || STORE_PROFILES.compat), name };
}

function createRoutedCache(appCache, uiCache, uiKeys) {
  const keys = uiKeys instanceof Set ? uiKeys : new Set(uiKeys || DEFAULT_UI_KEYS);
  const isUiKey = (key) => typeof key !== 'symbol' && keys.has(String(key));
  const pick = (key) => isUiKey(key) ? uiCache : appCache;
  return {
    app: appCache,
    ui: uiCache,
    uiKeys: keys,
    isUiKey,
    get(key, fallback) { const value = pick(key).get(key); return value === undefined ? fallback : value; },
    peek(key, fallback) { const value = pick(key).peek?.(key) ?? pick(key).get(key); return value === undefined ? fallback : value; },
    set(key, value, options) { pick(key).set(key, value, options); return value; },
    del(key) { return pick(key).del(key); },
    delete(key) { return pick(key).del(key); },
    has(key) { return pick(key).has(key); },
    select(key) { return pick(key).select(key); },
    keys() {
      const app = appCache.keys?.()();
      const ui = uiCache.keys?.()();
      return [...new Set([...(app || []), ...(ui || [])])];
    },
    subscribe(pattern, listener) {
      const offApp = appCache.subscribe(pattern, listener);
      const offUi = uiCache.subscribe(pattern, listener);
      return () => { try { offApp?.(); } catch {} try { offUi?.(); } catch {} };
    },
    clear(kind = 'all') { appCache.clear(kind); uiCache.clear(kind); },
    serialize(options) { return appCache.serialize(options); },
    hydrate(snapshot, options) { return appCache.hydrate(snapshot, options); },
    serializeAll() { return { app: appCache.serialize(), ui: uiCache.serialize() }; },
    info() { return { app: appCache.info?.(), ui: uiCache.info?.(), uiKeys: [...keys] }; },
  };
}

function browserCrypto() {
  return globalThis.crypto?.subtle ? globalThis.crypto : null;
}

async function deriveAesGcmKey(secret, options = {}) {
  const crypto = browserCrypto();
  if (!crypto) throw new StoreError('WebCrypto is unavailable.', { code: 'STORE_VAULT_CRYPTO_UNAVAILABLE', recoverable: false });
  if (typeof CryptoKey !== 'undefined' && secret instanceof CryptoKey) return secret;
  const encoder = new TextEncoder();
  const material = await crypto.subtle.importKey('raw', encoder.encode(String(secret)), 'PBKDF2', false, ['deriveKey']);
  return crypto.subtle.deriveKey({
    name: 'PBKDF2',
    salt: encoder.encode(String(options.salt || 'rawnode-store-vault')),
    iterations: Math.max(100_000, Number(options.iterations) || 210_000),
    hash: options.hash || 'SHA-256',
  }, material, { name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']);
}

export class EncryptedVault extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 100, errorHandler: options.onError });
    this.options = {
      key: String(options.key || 'app_vault'),
      throttleMs: Math.max(0, Number(options.throttleMs) || 350),
      maxItems: Math.max(1, Number(options.maxItems || options.maxSize) || 200),
      maxBytes: Math.max(1024, Number(options.maxBytes) || 8 * 1024 * 1024),
      salt: options.salt || 'rawnode-store-vault',
      iterations: Math.max(100_000, Number(options.iterations) || 210_000),
      failFast: options.failFast !== false,
    };
    this.cache = createCache({ maxSize: this.options.maxItems, maxBytes: this.options.maxBytes, ttl: 0, persist: false, broadcast: false });
    this.persistence = options.persistence || idbPersistence({
      key: this.options.key,
      channel: options.channel || `${this.options.key}:bc`,
      throttleMs: this.options.throttleMs,
      payload: { useCompression: true, useEncryption: true },
      crypto: { deriveKey: async () => {
        if (!this.cryptoKey) throw new StoreError('Vault is locked.', { code: 'STORE_VAULT_LOCKED' });
        return this.cryptoKey;
      } },
    });
    this.cryptoKey = null;
    this.state = 'locked';
    this.dirty = false;
    this.saveTimer = null;
    this.unsubscribe = null;
    this.closePromise = null;
  }

  isUnlocked() { return this.state === 'unlocked' && !!this.cryptoKey; }

  async unlock(secret, options = {}) {
    if (!secret) throw new StoreError('unlock(secret) requires a passphrase or CryptoKey.', { code: 'STORE_VAULT_SECRET_REQUIRED' });
    if (this.state === 'closed') throw new StoreError('Vault is closed.', { code: 'STORE_VAULT_CLOSED' });
    this.state = 'unlocking';
    const key = await deriveAesGcmKey(secret, { ...this.options, ...options });
    this.cryptoKey = key;
    try {
      const snapshot = await this.persistence.get('snapshot', null);
      if (snapshot && typeof snapshot === 'object') this.cache.hydrate(snapshot);
    } catch (error) {
      this.cryptoKey = null;
      this.state = 'locked';
      this.emit('unlockFailed', error);
      if (options.failFast ?? this.options.failFast) throw new StoreError('Unable to decrypt the vault. The key may be incorrect or the snapshot may be corrupt.', { code: 'STORE_VAULT_DECRYPT_FAILED', cause: error, recoverable: false });
      return false;
    }
    this.state = 'unlocked';
    if (!this.unsubscribe) this.unsubscribe = this.cache.subscribe('*', () => this._scheduleSave());
    this.emit('unlocked');
    return true;
  }

  _scheduleSave() {
    if (!this.isUnlocked()) return;
    this.dirty = true;
    if (this.saveTimer) return;
    this.saveTimer = setTimeout(() => {
      this.saveTimer = null;
      void this.saveNow().catch((error) => this.emit('error', error));
    }, this.options.throttleMs);
    this.saveTimer.unref?.();
  }

  async saveNow() {
    if (!this.isUnlocked() || !this.dirty) return false;
    const snapshot = this.cache.serialize();
    if (byteLength(snapshot) > this.options.maxBytes) throw new StoreError('Vault snapshot exceeds the configured byte limit.', { code: 'STORE_VAULT_TOO_LARGE' });
    await this.persistence.set('snapshot', snapshot);
    this.dirty = false;
    this.emit('saved');
    return true;
  }

  /**
   * Lock synchronously for backwards compatibility. The historical Store API
   * made lock() immediately observable through isUnlocked(). Use lockAsync()
   * when a durable flush must complete before the key is released.
   */
  lock(options = {}) {
    if (options.flush === true) return this.lockAsync(options);
    if (this.saveTimer) { clearTimeout(this.saveTimer); this.saveTimer = null; }
    try { this.unsubscribe?.(); } catch {}
    this.unsubscribe = null;
    this.cryptoKey = null;
    this.state = 'locked';
    this.dirty = false;
    if (options.clearMemory !== false) this.cache.clear();
    this.emit('locked');
    return true;
  }

  async lockAsync(options = {}) {
    if (this.saveTimer) { clearTimeout(this.saveTimer); this.saveTimer = null; }
    if (options.flush !== false) await this.saveNow().catch((error) => {
      if (options.failFast) throw error;
      this.emit('error', error);
    });
    return this.lock({ ...options, flush: false });
  }

  async wipe() {
    this.lock({ clearMemory: true, flush: false });
    await this.persistence.clear();
    this.emit('wiped');
  }

  get(key, fallback) { const value = this.cache.get(key); return value === undefined ? fallback : value; }
  set(key, value, options) {
    if (!this.isUnlocked()) throw new StoreError('Vault is locked.', { code: 'STORE_VAULT_LOCKED' });
    this.cache.set(key, value, options);
    return value;
  }
  del(key) { return this.cache.del(key); }
  has(key) { return this.cache.has(key); }
  select(key) { return this.cache.select(key); }

  async close() {
    if (this.closePromise) return this.closePromise;
    this.closePromise = (async () => {
      if (this.state === 'closed') return;
      await this.lockAsync({ flush: true, clearMemory: true }).catch((error) => this.emit('error', error));
      await this.persistence.close?.();
      this.state = 'closed';
      super.close();
    })();
    return this.closePromise;
  }

  snapshot() { return { state: this.state, unlocked: this.isUnlocked(), dirty: this.dirty, cache: this.cache.info?.() || null }; }
}

export class RemoteSnapshotSync extends EventBus {
  constructor(cache, options = {}) {
    super({ maxListeners: options.maxListeners || 100, errorHandler: options.onError });
    if (!cache) throw new TypeError('RemoteSnapshotSync requires a cache.');
    this.cache = cache;
    this.options = {
      pullUrl: String(options.pullUrl || '/api/store/snapshot'),
      pushUrl: String(options.pushUrl || options.pullUrl || '/api/store/snapshot'),
      pullOnStart: options.pullOnStart !== false,
      pushOnChange: options.pushOnChange !== false,
      pushThrottleMs: Math.max(0, Number(options.pushThrottleMs) || 1200),
      pushIntervalMs: Math.max(0, Number(options.pushIntervalMs) || 0),
      strategy: options.strategy === 'replace' ? 'replace' : 'merge',
      credentials: options.credentials || 'same-origin',
      timeoutMs: Math.max(1, Number(options.timeoutMs) || 15_000),
      maxBytes: Math.max(1024, Number(options.maxBytes) || 8 * 1024 * 1024),
      retries: Math.max(0, Number(options.retries) || 2),
      failFast: options.failFast === true,
      conflict: options.conflict || 'etag',
    };
    this.headers = typeof options.headers === 'function' ? options.headers : () => options.headers || {};
    this.allow = Array.isArray(options.allow) ? new Set(options.allow.map(String)) : null;
    this.deny = new Set((options.deny || ['errors', 'old', 'notifications']).map(String));
    this.unsubscribe = null;
    this.interval = null;
    this.pushTimer = null;
    this.pullController = null;
    this.pushController = null;
    this.runningPush = null;
    this.pushDirty = false;
    this.started = false;
    this.closed = false;
    this.etag = null;
    this.stats = { pulls: 0, pushes: 0, skipped: 0, conflicts: 0, failures: 0, bytesIn: 0, bytesOut: 0 };
  }

  start() {
    if (this.started || this.closed) return this;
    this.started = true;
    if (this.options.pullOnStart) void this.pull().catch((error) => this._handleError(error, 'pull'));
    if (this.options.pushOnChange) this.unsubscribe = this.cache.subscribe('*', () => this.schedulePush());
    if (this.options.pushIntervalMs > 0) {
      this.interval = setInterval(() => this.schedulePush(0), this.options.pushIntervalMs);
      this.interval.unref?.();
    }
    this.emit('started');
    return this;
  }

  schedulePush(delay = this.options.pushThrottleMs) {
    if (this.closed) return false;
    this.pushDirty = true;
    if (this.pushTimer || this.runningPush) return true;
    this.pushTimer = setTimeout(() => {
      this.pushTimer = null;
      void this.push().catch((error) => this._handleError(error, 'push'));
    }, Math.max(0, delay));
    this.pushTimer.unref?.();
    return true;
  }

  _filter(snapshot) {
    if (!snapshot || !Array.isArray(snapshot.entries)) return snapshot;
    return {
      ...snapshot,
      entries: snapshot.entries.filter(([key]) => {
        const name = String(key);
        if (this.allow && !this.allow.has(name)) return false;
        return !this.deny.has(name) && !BLOCKED_KEYS.has(name);
      }),
    };
  }

  async pull(options = {}) {
    if (this.closed) return false;
    if (this.pullController) return false;
    const controller = new AbortController();
    const combined = composeAbortSignals([options.signal, controller.signal]);
    this.pullController = controller;
    try {
      const response = await fetchWithRetry(this.options.pullUrl, {
        method: 'GET',
        credentials: this.options.credentials,
        headers: { Accept: 'application/json', ...this.headers(), ...(this.etag ? { 'If-None-Match': this.etag } : {}) },
        signal: combined.signal,
      }, this.options);
      if (response.status === 304) { this.stats.skipped++; return false; }
      if (!response.ok) throw new StoreError(`Remote store pull failed with HTTP ${response.status}.`, { code: 'STORE_REMOTE_PULL_FAILED', details: { status: response.status } });
      const text = await response.text();
      this.stats.bytesIn += byteLength(text);
      if (byteLength(text) > this.options.maxBytes) throw new StoreError('Remote store snapshot exceeds the configured byte limit.', { code: 'STORE_REMOTE_TOO_LARGE' });
      const snapshot = this._filter(JSON.parse(text));
      if (this.options.strategy === 'replace') this.cache.hydrate(snapshot);
      else if (snapshot && Array.isArray(snapshot.entries)) {
        for (const [key, value, metadata] of snapshot.entries) if (!this.cache.has(key)) this.cache.set(key, value, metadata);
      }
      this.etag = response.headers.get('etag') || this.etag;
      this.stats.pulls++;
      this.emit('pulled', { etag: this.etag, entries: snapshot?.entries?.length || 0 });
      return true;
    } catch (error) {
      this.stats.failures++;
      if (this.options.failFast) throw error;
      this.emit('error', error);
      return false;
    } finally {
      combined.dispose();
      this.pullController = null;
    }
  }

  async push(options = {}) {
    if (this.closed) return false;
    this.pushDirty = true;
    if (this.runningPush) return this.runningPush;
    this.runningPush = (async () => {
      let pushed = false;
      while (this.pushDirty && !this.closed) {
        this.pushDirty = false;
        const snapshot = this._filter(this.cache.serialize());
        const body = JSON.stringify(snapshot);
        const bytes = byteLength(body);
        if (bytes > this.options.maxBytes) throw new StoreError('Remote store snapshot exceeds the configured byte limit.', { code: 'STORE_REMOTE_TOO_LARGE' });
        const controller = new AbortController();
        this.pushController = controller;
        const combined = composeAbortSignals([options.signal, controller.signal]);
        try {
          const headers = { 'Content-Type': 'application/json', Accept: 'application/json', ...this.headers() };
          if (this.options.conflict === 'etag' && this.etag) headers['If-Match'] = this.etag;
          const response = await fetchWithRetry(this.options.pushUrl, {
            method: 'PUT', credentials: this.options.credentials, headers, body, signal: combined.signal,
          }, { ...this.options, retries: options.retries ?? this.options.retries });
          if (response.status === 409 || response.status === 412) {
            this.stats.conflicts++;
            this.emit('conflict', { status: response.status, etag: this.etag });
            if (options.resolveConflict === 'pull') { await this.pull(options); continue; }
          }
          if (!response.ok) throw new StoreError(`Remote store push failed with HTTP ${response.status}.`, { code: 'STORE_REMOTE_PUSH_FAILED', details: { status: response.status } });
          this.etag = response.headers.get('etag') || this.etag;
          this.stats.pushes++;
          this.stats.bytesOut += bytes;
          pushed = true;
          this.emit('pushed', { etag: this.etag, bytes });
        } finally {
          combined.dispose();
          this.pushController = null;
        }
        await cooperativeYield('microtask');
      }
      return pushed;
    })().catch((error) => {
      this.stats.failures++;
      this.pushDirty = true;
      if (this.options.failFast) throw error;
      this.emit('error', error);
      return false;
    }).finally(() => { this.runningPush = null; });
    return this.runningPush;
  }

  _handleError(error, operation) {
    this.emit('error', error, { operation });
    if (this.options.failFast) queueMicrotask(() => { throw error; });
  }

  async close(options = {}) {
    if (this.closed) return;
    this.closed = true;
    if (this.pushTimer) clearTimeout(this.pushTimer);
    if (this.interval) clearInterval(this.interval);
    try { this.unsubscribe?.(); } catch {}
    this.unsubscribe = null;
    this.pullController?.abort(new StoreError('Remote snapshot sync closed.', { code: 'STORE_REMOTE_CLOSED' }));
    this.pushController?.abort(new StoreError('Remote snapshot sync closed.', { code: 'STORE_REMOTE_CLOSED' }));
    if (options.flush !== false && this.pushDirty) {
      this.closed = false;
      try { await this.push(); } finally { this.closed = true; }
    }
    await this.runningPush?.catch(() => {});
    this.emit('closed');
    super.close();
  }

  snapshot() { return { started: this.started, closed: this.closed, dirty: this.pushDirty, etag: this.etag, stats: { ...this.stats } }; }
}

export class GlobalStore extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 500, errorHandler: options.onError });
    this.id = options.id || createId('store');
    this.profile = resolveProfile(options.profile || globalThis.__RAWNODE_STORE_PROFILE__ || 'compat');
    this.options = options;
    this.closed = false;
    this.closePromise = null;
    this.cleanup = new AsyncCleanupStack({ name: `store:${this.id}` });
    this.notificationTimers = new Map();
    this.paramInflight = new Map();
    this.signalCache = new Map();
    this.modules = new Map();
    this.liveSyncHandles = new Set();
    this.metrics = {
      gets: 0, sets: 0, deletes: 0, transactions: 0, rollbacks: 0,
      paramResolutions: 0, paramCacheHits: 0, notifications: 0,
    };

    this.uiKeys = new Set((options.uiKeys || DEFAULT_UI_KEYS).map(String));
    const browserRuntime = typeof window !== 'undefined' && typeof document !== 'undefined';
    this.appCache = options.appCache || createCache({
      maxSize: options.app?.maxItems || 500,
      maxBytes: options.app?.maxBytes || 16 * 1024 * 1024,
      ttl: options.app?.ttl || 0,
      // Persistence and cross-tab channels are browser facilities. Defaulting
      // them on in Node SSR created BroadcastChannels that could outlive a
      // request and keep the process open.
      persist: options.app?.persist ?? browserRuntime,
      persistKey: options.app?.persistKey || 'app_state',
      broadcast: options.app?.broadcast ?? browserRuntime,
      schedule: options.schedule,
    });
    this.uiCache = options.uiCache || createCache({
      maxSize: options.ui?.maxItems || 500,
      maxBytes: options.ui?.maxBytes || 4 * 1024 * 1024,
      ttl: options.ui?.ttl || 0,
      persist: false,
      broadcast: false,
      schedule: options.schedule,
    });
    for (const key of this.uiKeys) if (this.appCache.has(key)) this.appCache.del(key);
    this.cache = createRoutedCache(this.appCache, this.uiCache, this.uiKeys);
    this.models = options.modelsCache || createCache({
      maxSize: options.models?.maxItems || 5000,
      maxBytes: options.models?.maxBytes || 64 * 1024 * 1024,
      ttl: options.models?.ttl ?? 10 * 60 * 1000,
      persist: options.models?.persist ?? browserRuntime,
      persistKey: options.models?.persistKey || 'app_models',
      broadcast: options.models?.broadcast ?? browserRuntime,
      schedule: options.schedule,
    });
    this.vault = options.vault === false ? null : new EncryptedVault({
      key: options.vault?.key || 'app_vault',
      throttleMs: options.vault?.throttleMs || 350,
      maxItems: options.vault?.maxItems || 200,
      maxBytes: options.vault?.maxBytes,
      failFast: options.vault?.failFast ?? this.profile.vaultFailFast,
    });
    this._params = new Map();
    this._paramAliases = new Map();
    this._remote = null;
    this._ensureDefaults(options.defaults);

    this.cleanup.defer(this.cache.subscribe('*', (event) => {
      this.emit('change', event);
      this.emit(`change:${String(event?.key)}`, event);
    }));
  }

  _assertOpen() { if (this.closed) throw new StoreError('Store is closed.', { code: 'STORE_CLOSED' }); }

  _ensureDefaults(defaults = {}) {
    const values = {
      user: null,
      theme: 'light',
      notifications: [],
      errors: {},
      old: {},
      ...(defaults || {}),
    };
    for (const [key, value] of Object.entries(values)) if (this.cache.get(key) === undefined) this.cache.set(key, cloneStructured(value));
  }

  get(key, fallback = undefined) {
    this._assertOpen();
    this.metrics.gets++;
    return untrack(() => this.cache.get(key, fallback));
  }
  set(key, value, options = {}) {
    this._assertOpen();
    const name = String(key);
    if (BLOCKED_KEYS.has(name)) throw new StoreError(`Unsafe store key '${name}'.`, { code: 'STORE_UNSAFE_KEY' });
    this.metrics.sets++;
    untrack(() => this.cache.set(name, value, options));
    return value;
  }
  del(key) {
    this._assertOpen();
    this.metrics.deletes++;
    this.signalCache.delete(String(key));
    return untrack(() => this.cache.del(key));
  }
  delete(key) { return this.del(key); }
  has(key) {
    this._assertOpen();
    return untrack(() => this.cache.has(key));
  }
  select(key) {
    this._assertOpen();
    const name = String(key);
    if (!this.signalCache.has(name)) this.signalCache.set(name, this.cache.select(name));
    return this.signalCache.get(name);
  }
  subscribe(pattern, listener) { this._assertOpen(); return this.cache.subscribe(pattern, listener); }

  setErrors(errors = {}) { return this.set('errors', safeObject(errors)); }
  setOldInput(input = {}) { return this.set('old', safeObject(input)); }
  clearFlash() { this.set('errors', {}); this.set('old', {}); return this; }
  login(user) { this.set('user', user); if (user?.name) this.addNotification(`Welcome back, ${user.name}!`, 'success'); return user; }
  logout() { this.set('user', null); this.addNotification('You have been logged out.', 'info'); return true; }
  toggleTheme() { const next = this.get('theme') === 'light' ? 'dark' : 'light'; this.set('theme', next); return next; }

  addNotification(message, type = 'info', ttlMs = 3000, options = {}) {
    this._assertOpen();
    const note = {
      id: options.id || createId('notification'),
      text: String(message ?? ''),
      type: String(type || 'info'),
      createdAt: Date.now(),
      ttlMs: Math.max(0, Number(ttlMs) || 0),
      meta: safeObject(options.meta),
    };
    const current = this.get('notifications', []);
    const maxItems = Math.max(1, Number(options.maxItems || this.options.notifications?.maxItems) || 100);
    this.set('notifications', [...current, note].slice(-maxItems));
    this.metrics.notifications++;
    if (note.ttlMs > 0) {
      const timer = setTimeout(() => this.removeNotification(note.id), note.ttlMs);
      timer.unref?.();
      this.notificationTimers.set(note.id, timer);
    }
    this.emit('notification', note);
    return note;
  }

  removeNotification(id) {
    const timer = this.notificationTimers.get(id);
    if (timer) clearTimeout(timer);
    this.notificationTimers.delete(id);
    const current = this.get('notifications', []);
    const next = current.filter((notification) => notification.id !== id);
    if (next.length !== current.length) this.set('notifications', next);
    return next.length !== current.length;
  }

  async transaction(callback, options = {}) {
    this._assertOpen();
    if (typeof callback !== 'function') throw new TypeError('Store.transaction requires a callback.');
    const appSnapshot = this.appCache.serialize();
    const uiSnapshot = this.uiCache.serialize();
    const modelSnapshot = options.includeModels ? this.models.serialize() : null;
    this.metrics.transactions++;
    this.emit('transaction:start');
    try {
      const result = await callback(this);
      this.emit('transaction:commit', result);
      return result;
    } catch (error) {
      this.appCache.clear(); this.uiCache.clear();
      this.appCache.hydrate(appSnapshot); this.uiCache.hydrate(uiSnapshot);
      if (modelSnapshot) { this.models.clear(); this.models.hydrate(modelSnapshot); }
      this.metrics.rollbacks++;
      this.emit('transaction:rollback', error);
      throw error;
    }
  }

  namespace(prefix) {
    const store = this;
    const normalized = String(prefix || '').replace(/:+$/, '');
    const key = (name) => `${normalized}:${String(name)}`;
    return Object.freeze({
      get(name, fallback) { return store.get(key(name), fallback); },
      set(name, value, options) { return store.set(key(name), value, options); },
      del(name) { return store.del(key(name)); },
      has(name) { return store.has(key(name)); },
      select(name) { return store.select(key(name)); },
      subscribe(pattern, listener) { return store.subscribe(key(pattern), listener); },
      key,
    });
  }

  registerModule(name, module, options = {}) {
    this._assertOpen();
    const key = String(name || '').trim();
    if (!key) throw new TypeError('Store module name is required.');
    if (this.modules.has(key) && options.replace !== true) throw new StoreError(`Store module '${key}' is already registered.`, { code: 'STORE_MODULE_DUPLICATE' });
    const instance = typeof module === 'function' ? module({ store: this, namespace: this.namespace(key) }) : module;
    this.modules.set(key, instance);
    this.emit('module:registered', key, instance);
    return instance;
  }

  module(name) { return this.modules.get(String(name)) || null; }

  param(name, loader, options = {}) {
    this._assertOpen();
    const normalized = String(name || '').trim();
    if (!normalized) throw new TypeError('store.param(name, loader) requires a name.');
    const load = typeof loader === 'function' ? loader : loader?.load;
    if (typeof load !== 'function') throw new TypeError(`store.param('${normalized}', loader) loader must be a function.`);
    const cache = options.cache === 'cache' ? this.cache
      : options.cache === 'models' || options.cache == null ? this.models
        : options.cache === 'none' || options.cache === false ? null
          : options.cache;
    const entry = {
      load,
      where: options.where,
      key: typeof options.key === 'function' ? options.key : null,
      cacheKey: typeof options.cacheKey === 'function' ? options.cacheKey : (raw) => `${normalized}:${String(raw)}`,
      ttlMs: Number.isFinite(options.ttlMs) ? options.ttlMs : undefined,
      timeoutMs: Math.max(0, Number(options.timeoutMs) || 15_000),
      cache,
      dedupe: options.dedupe !== false,
      maxInflight: Math.max(1, Number(options.maxInflight) || 10_000),
    };
    this._params.set(normalized, entry);
    const aliases = toArray(options.aliases ?? options.alias ?? options.routeParams ?? options.routeParam ?? options.param ?? options.params ?? options.field);
    for (const alias of aliases) {
      const key = String(alias ?? '').trim();
      if (key) this._paramAliases.set(key, normalized);
    }
    return this;
  }

  _resolveParamName(name) {
    const normalized = String(name ?? '').trim();
    if (!normalized) return '';
    if (this._params.has(normalized)) return normalized;
    return this._paramAliases.get(normalized) || normalized;
  }

  getParam(name) { const key = this._resolveParamName(name); return key ? this._params.get(key) : undefined; }

  serializeParam(name, value) {
    const entry = this.getParam(name);
    if (value == null) return value;
    if (!entry) {
      if (value && typeof value === 'object') return value.toRouteKey?.() ?? value.getRouteKey?.() ?? value.toParam?.(name);
      return undefined;
    }
    if (['string', 'number', 'boolean'].includes(typeof value)) return value;
    if (!entry.key) return undefined;
    try { const result = entry.key(value); return result == null ? undefined : result; }
    catch (error) { this.emit('param:serialize:error', error, { name, value }); return undefined; }
  }

  async resolveParam(name, raw, context = {}) {
    this._assertOpen();
    const normalized = this._resolveParamName(name);
    const entry = this._params.get(normalized);
    if (!entry) {
      if (this.profile.strictParams) throw new StoreParamError(normalized, `No parameter resolver is registered for '${normalized}'.`, { code: 'STORE_PARAM_NOT_REGISTERED' });
      return raw;
    }
    let value = raw;
    if (raw && typeof raw === 'object' && entry.key) value = entry.key(raw);
    await validateParam(normalized, value, entry.where, context);
    const cacheKey = entry.cacheKey(value);
    if (entry.cache?.has?.(cacheKey)) { this.metrics.paramCacheHits++; return entry.cache.get(cacheKey); }
    const inflightKey = `${normalized}:${String(cacheKey)}`;
    if (entry.dedupe && this.paramInflight.has(inflightKey)) return subscribeShared(this.paramInflight.get(inflightKey), context.signal);
    if (this.paramInflight.size >= entry.maxInflight) throw new StoreParamError(normalized, 'Parameter resolver concurrency limit exceeded.', { code: 'STORE_PARAM_CONCURRENCY_EXCEEDED' });

    const controller = new AbortController();
    const linked = composeAbortSignals([context.signal, controller.signal]);
    let timer = null;
    if (entry.timeoutMs > 0) {
      timer = setTimeout(() => controller.abort(new StoreParamError(normalized, `Parameter resolution timed out after ${entry.timeoutMs}ms.`, { code: 'STORE_PARAM_TIMEOUT' })), entry.timeoutMs);
      timer.unref?.();
    }
    const shared = {
      controller,
      subscribers: 0,
      settled: false,
      promise: Promise.resolve().then(() => entry.load(value, { ...context, signal: linked.signal, store: this, name: normalized })),
    };
    shared.promise = shared.promise.then((result) => {
      if (entry.cache?.set) entry.cache.set(cacheKey, result, entry.ttlMs ? { ttlMs: entry.ttlMs } : undefined);
      this.metrics.paramResolutions++;
      this.emit('param:resolved', { name: normalized, raw: value, result });
      return result;
    }).finally(() => {
      shared.settled = true;
      if (timer) clearTimeout(timer);
      linked.dispose();
      this.paramInflight.delete(inflightKey);
    });
    if (entry.dedupe) this.paramInflight.set(inflightKey, shared);
    return subscribeShared(shared, context.signal);
  }

  paramMiddleware(paramName, paramField = paramName, options = {}) {
    return async (req, res, next) => {
      try {
        const raw = req?.params?.[paramField];
        const model = await this.resolveParam(paramName, raw, { req, res, signal: req?.signal, ...options });
        req.models ||= Object.create(null);
        req.models[paramName] = model;
        if (options.replaceParam !== false && req.params) req.params[paramField] = model;
        return next?.();
      } catch (error) { return next ? next(error) : Promise.reject(error); }
    };
  }

  enableRemotePersistence(options = {}) {
    const previous = this._remote;
    this._remote = null;
    if (previous) {
      Promise.resolve(previous.close?.({ flush: false })).catch((error) => this.emit('error', error));
    }
    this._remote = new RemoteSnapshotSync(this.appCache, { ...options, failFast: options.failFast ?? this.profile.remoteFailFast });
    this._remote.start();
    return this;
  }

  async disableRemotePersistence(options = {}) {
    const remote = this._remote;
    this._remote = null;
    await remote?.close?.(options);
  }
  pullRemoteSnapshot(options = {}) { return this._remote ? this._remote.pull(options) : Promise.resolve(false); }
  pushRemoteSnapshot(options = {}) { return this._remote ? this._remote.push(options) : Promise.resolve(false); }

  enableLiveSync(options = {}) {
    const handle = attachLiveSyncedCache(this.appCache, {
      room: options.room || 'app',
      allow: Array.isArray(options.allow) ? options.allow : ['user', 'theme'],
      deny: Array.isArray(options.deny) ? options.deny : [...this.uiKeys],
      ...options,
    });
    this.liveSyncHandles.add(handle);
    return handle;
  }

  disableLiveSync(handle = undefined) {
    const targets = handle ? [handle] : [...this.liveSyncHandles];
    for (const target of targets) {
      try { target?.close?.(); target?.stop?.(); target?.unsubscribe?.(); if (typeof target === 'function') target(); } catch {}
      this.liveSyncHandles.delete(target);
    }
  }

  getAsSignals() {
    if (this._signalProxy) return this._signalProxy;
    this._signalProxy = new Proxy(this, {
      get: (target, property, receiver) => {
        if (typeof property === 'symbol' || Reflect.has(target, property)) return Reflect.get(target, property, receiver);
        return target.select(property);
      },
    });
    return this._signalProxy;
  }

  snapshot(options = {}) {
    return {
      id: this.id,
      profile: this.profile.name,
      closed: this.closed,
      cache: this.cache.info(),
      models: this.models.info?.() || null,
      vault: this.vault?.snapshot?.() || null,
      remote: this._remote?.snapshot?.() || null,
      params: [...this._params.keys()],
      aliases: Object.fromEntries(this._paramAliases),
      modules: [...this.modules.keys()],
      liveSyncs: this.liveSyncHandles.size,
      notificationTimers: this.notificationTimers.size,
      inflightParams: this.paramInflight.size,
      metrics: { ...this.metrics },
      state: options.includeState ? this.cache.serializeAll() : undefined,
    };
  }

  health() {
    const snapshot = this.snapshot();
    return {
      ok: !this.closed,
      status: this.closed ? 'closed' : 'healthy',
      checks: {
        vault: !this.vault || this.vault.state !== 'unlocking',
        remote: !this._remote || !this._remote.closed,
        params: this.paramInflight.size < 10_000,
      },
      snapshot,
    };
  }

  async close(reason = 'store closed') {
    if (this.closePromise) return this.closePromise;
    this.closePromise = (async () => {
      if (this.closed) return;
      this.closed = true;
      for (const timer of this.notificationTimers.values()) clearTimeout(timer);
      this.notificationTimers.clear();
      for (const shared of this.paramInflight.values()) shared.controller.abort(new StoreError(reason, { code: 'STORE_CLOSED' }));
      await Promise.allSettled([...this.paramInflight.values()].map((shared) => shared.promise));
      this.paramInflight.clear();
      await this.disableRemotePersistence({ flush: true }).catch((error) => this.emit('error', error));
      this.disableLiveSync();
      await this.vault?.close?.();
      for (const module of this.modules.values()) {
        try { await module?.close?.(reason); } catch (error) { this.emit('error', error); }
      }
      this.modules.clear();
      await this.cleanup.dispose(reason, { throwErrors: false, onError: (error) => this.emit('error', error) });
      this.signalCache.clear();
      this.emit('closed', reason);
      super.close();
    })();
    return this.closePromise;
  }
}

export function createStore(options = {}) { return new GlobalStore(options); }

function toArray(value) { return value == null ? [] : Array.isArray(value) ? value : [value]; }
async function validateParam(name, value, rule, context) {
  if (!rule) return true;
  let valid = true;
  if (rule instanceof RegExp) { rule.lastIndex = 0; valid = rule.test(String(value)); }
  else if (typeof rule === 'function') valid = await rule(value, context) === true;
  else if (Array.isArray(rule)) valid = rule.some((candidate) => String(candidate) === String(value));
  else valid = String(rule) === String(value);
  if (!valid) throw new StoreParamError(name, `Parameter '${name}' failed its constraint.`, { code: 'STORE_PARAM_CONSTRAINT_FAILED', details: { value } });
  return true;
}
function subscribeShared(shared, signal) {
  shared.subscribers++;
  if (!signal) return shared.promise.finally(() => { shared.subscribers = Math.max(0, shared.subscribers - 1); });
  if (signal.aborted) {
    shared.subscribers = Math.max(0, shared.subscribers - 1);
    return Promise.reject(signal.reason instanceof Error ? signal.reason : new StoreError('Parameter resolution aborted.', { code: 'STORE_PARAM_ABORTED' }));
  }
  return new Promise((resolve, reject) => {
    let finished = false;
    const done = (fn, value) => {
      if (finished) return;
      finished = true;
      signal.removeEventListener('abort', onAbort);
      shared.subscribers = Math.max(0, shared.subscribers - 1);
      if (!shared.settled && shared.subscribers === 0) shared.controller.abort(new StoreError('Parameter resolution no longer has subscribers.', { code: 'STORE_PARAM_UNUSED' }));
      fn(value);
    };
    const onAbort = () => done(reject, signal.reason instanceof Error ? signal.reason : new StoreError('Parameter resolution aborted.', { code: 'STORE_PARAM_ABORTED' }));
    signal.addEventListener('abort', onAbort, { once: true });
    shared.promise.then((value) => done(resolve, value), (error) => done(reject, error));
  });
}
async function fetchWithRetry(url, init, options) {
  const controller = new AbortController();
  const combined = composeAbortSignals([init.signal, controller.signal]);
  const timeout = setTimeout(() => controller.abort(new StoreError(`Remote store request timed out after ${options.timeoutMs}ms.`, { code: 'STORE_REMOTE_TIMEOUT' })), options.timeoutMs);
  timeout.unref?.();
  let attempt = 0;
  try {
    while (true) {
      throwIfAborted(combined.signal);
      try {
        const response = await fetch(url, { ...init, signal: combined.signal });
        if (attempt < options.retries && (response.status === 408 || response.status === 429 || response.status >= 500)) {
          attempt++;
          await delay(Math.min(5000, 100 * (2 ** attempt)), combined.signal);
          continue;
        }
        return response;
      } catch (error) {
        if (combined.signal?.aborted) throw combined.signal.reason instanceof Error ? combined.signal.reason : error;
        if (attempt >= options.retries) throw error;
        attempt++;
        await delay(Math.min(5000, 100 * (2 ** attempt)), combined.signal);
      }
    }
  } finally { clearTimeout(timeout); combined.dispose(); }
}
function delay(ms, signal) {
  return new Promise((resolve, reject) => {
    const cleanup = () => signal?.removeEventListener?.('abort', onAbort);
    const timer = setTimeout(() => { cleanup(); resolve(); }, ms);
    timer.unref?.();
    const onAbort = () => { clearTimeout(timer); cleanup(); reject(signal.reason instanceof Error ? signal.reason : new StoreError('Operation aborted.', { code: 'STORE_ABORTED' })); };
    signal?.addEventListener?.('abort', onAbort, { once: true });
  });
}

export const store = new GlobalStore();
export default store;


