'use strict';

// resources/assets/js/reactive/core/Model.js

import { store as defaultStore } from './Store.js';
import {
  BLOCKED_KEYS,
  byteLength,
  cloneStructured,
  composeAbortSignals,
  cooperativeYield,
  deepEqual,
  isPlainObject,
  safeObject,
  throwIfAborted,
} from './MvcSupport.js';

const MODEL_STATE = new WeakMap();
const HTTP_META = Symbol.for('RawNodeReactive.Model.HttpMeta');

export class HttpError extends Error {
  constructor(status, message, payload = null, options = {}) {
    super(message || `HTTP ${status}`, options.cause ? { cause: options.cause } : undefined);
    this.name = options.name || 'HttpError';
    this.code = options.code || 'MODEL_HTTP_ERROR';
    this.status = Number(status) || 0;
    this.payload = payload;
    this.headers = options.headers || null;
    this.url = options.url || null;
    this.method = options.method || null;
    this.retryable = options.retryable ?? isRetryableStatus(this.status);
    this.details = options.details || null;
  }
}

export class ModelValidationError extends Error {
  constructor(errors = {}, message = 'Model validation failed.', options = {}) {
    super(message, options.cause ? { cause: options.cause } : undefined);
    this.name = 'ModelValidationError';
    this.code = 'MODEL_VALIDATION_FAILED';
    this.status = 422;
    this.errors = errors;
  }
}

export class ModelNotFoundError extends Error {
  constructor(model, key, options = {}) {
    super(`${model} [${String(key)}] was not found.`, options.cause ? { cause: options.cause } : undefined);
    this.name = 'ModelNotFoundError';
    this.code = 'MODEL_NOT_FOUND';
    this.status = 404;
    this.model = model;
    this.key = key;
  }
}

class SharedOperation {
  constructor(factory, options = {}) {
    this.controller = new AbortController();
    this.subscribers = 0;
    this.settled = false;
    this.abortWhenUnused = options.abortWhenUnused !== false;
    this.promise = Promise.resolve()
      .then(() => factory(this.controller.signal))
      .finally(() => { this.settled = true; });
  }

  subscribe(signal) {
    this.subscribers++;
    if (!signal) return this.promise.finally(() => this.release());
    if (signal.aborted) {
      this.release();
      return Promise.reject(signal.reason instanceof Error ? signal.reason : abortError());
    }
    return new Promise((resolve, reject) => {
      let finished = false;
      const finish = (callback, value) => {
        if (finished) return;
        finished = true;
        signal.removeEventListener('abort', onAbort);
        this.release();
        callback(value);
      };
      const onAbort = () => finish(reject, signal.reason instanceof Error ? signal.reason : abortError());
      signal.addEventListener('abort', onAbort, { once: true });
      this.promise.then((value) => finish(resolve, value), (error) => finish(reject, error));
    });
  }

  release() {
    this.subscribers = Math.max(0, this.subscribers - 1);
    if (!this.settled && this.abortWhenUnused && this.subscribers === 0 && !this.controller.signal.aborted) {
      this.controller.abort(abortError('Shared model request no longer has subscribers.'));
    }
  }

  abort(reason) {
    if (!this.controller.signal.aborted) this.controller.abort(reason);
  }
}

function modelState(ModelClass) {
  let state = MODEL_STATE.get(ModelClass);
  if (state) return state;
  const parent = Object.getPrototypeOf(ModelClass);
  const parentState = parent && MODEL_STATE.get(parent);
  state = {
    inflight: new Map(),
    events: new Map(),
    identityMap: new Map(),
    identityUnsub: new Map(),
    identityConfig: {
      enabled: parentState?.identityConfig.enabled ?? true,
      subscribe: parentState?.identityConfig.subscribe ?? true,
      preserveDirty: parentState?.identityConfig.preserveDirty ?? true,
      maxItems: parentState?.identityConfig.maxItems ?? 5000,
    },
    stats: {
      requests: 0,
      cacheHits: 0,
      cacheMisses: 0,
      deduped: 0,
      retries: 0,
      created: 0,
      updated: 0,
      deleted: 0,
      validationFailures: 0,
    },
  };
  MODEL_STATE.set(ModelClass, state);
  // Preserve power-user compatibility with historical static maps.
  if (!Object.prototype.hasOwnProperty.call(ModelClass, '_inflight')) ModelClass._inflight = state.inflight;
  if (!Object.prototype.hasOwnProperty.call(ModelClass, '_events')) ModelClass._events = state.events;
  return state;
}

export class Model {
  static type = null;
  static endpoint = '';
  static primaryKey = 'id';
  static routeKeyName = null;
  static cachePrefix = 'model';
  static cacheTtlMs = null;
  static useProxy = true;
  static store = defaultStore;
  static cache = null;
  static fetcher = null;

  static fillable = null;
  static guarded = [];
  static hidden = [];
  static visible = null;
  static casts = {};
  static defaults = {};
  static dates = [];
  static requestTimeoutMs = 15_000;
  static maxResponseBytes = 16 * 1024 * 1024;
  static retries = 1;
  static retryDelayMs = 100;
  static eventErrorPolicy = 'isolate';
  static dedupe = true;

  static configure(options = {}) {
    for (const [key, value] of Object.entries(options || {})) {
      if (!BLOCKED_KEYS.has(key)) this[key] = value;
    }
    return this;
  }

  static useStore(store) { this.store = store; return this; }
  static useCache(cache) { this.cache = cache; return this; }
  static useFetcher(fetcher) { this.fetcher = fetcher; return this; }

  static _identityState() {
    const state = modelState(this);
    return { cfg: state.identityConfig, map: state.identityMap, unsubs: state.identityUnsub };
  }

  static identity(value = true) {
    const config = modelState(this).identityConfig;
    if (typeof value === 'boolean') config.enabled = value;
    else if (value && typeof value === 'object') {
      if ('enabled' in value) config.enabled = !!value.enabled;
      if ('subscribe' in value) config.subscribe = !!value.subscribe;
      if ('preserveDirty' in value) config.preserveDirty = !!value.preserveDirty;
      if ('maxItems' in value) config.maxItems = Math.max(1, Number(value.maxItems) || config.maxItems);
    }
    this._evictIdentityOverflow();
    return this;
  }

  static identityEnabled() { return !!modelState(this).identityConfig.enabled; }
  static _identityIdKey(id) { return String(id); }

  static getIdentity(id) {
    const state = modelState(this);
    const key = this._identityIdKey(id);
    if (!state.identityMap.has(key)) return null;
    const instance = state.identityMap.get(key);
    state.identityMap.delete(key);
    state.identityMap.set(key, instance);
    return instance;
  }

  static forgetIdentity(id) {
    const state = modelState(this);
    const key = this._identityIdKey(id);
    try { state.identityUnsub.get(key)?.(); } catch {}
    state.identityUnsub.delete(key);
    return state.identityMap.delete(key);
  }

  static clearIdentityMap() {
    const state = modelState(this);
    for (const unsubscribe of state.identityUnsub.values()) {
      try { unsubscribe?.(); } catch {}
    }
    state.identityUnsub.clear();
    state.identityMap.clear();
  }

  static _evictIdentityOverflow() {
    const state = modelState(this);
    while (state.identityMap.size > state.identityConfig.maxItems) {
      const key = state.identityMap.keys().next().value;
      this.forgetIdentity(key);
    }
  }

  static _identityAttach(id, instance) {
    const state = modelState(this);
    if (!state.identityConfig.subscribe) return;
    const cache = this.getCache();
    if (!cache || typeof cache.subscribe !== 'function') return;
    const key = this._identityIdKey(id);
    if (state.identityUnsub.has(key)) return;
    const cacheKey = this.cacheKey(id);
    const unsubscribe = cache.subscribe(cacheKey, () => {
      const raw = cache.get(cacheKey);
      if (raw == null) return this.forgetIdentity(key);
      try { instance?._identityHydrate?.(raw, { preserveDirty: state.identityConfig.preserveDirty }); }
      catch (error) { this._warn(`identity hydrate failed for #${key}`, error); }
    });
    state.identityUnsub.set(key, unsubscribe);
  }

  static on(event, listener, options = {}) {
    const name = String(event || '').trim();
    if (!name || typeof listener !== 'function') return () => {};
    const state = modelState(this);
    let listeners = state.events.get(name);
    if (!listeners) state.events.set(name, listeners = new Set());
    const record = { listener, once: options.once === true, priority: Number(options.priority) || 0 };
    listeners.add(record);
    if (options.signal) {
      const off = () => listeners.delete(record);
      if (options.signal.aborted) off();
      else options.signal.addEventListener('abort', off, { once: true });
    }
    return this;
  }

  static once(event, listener, options = {}) { return this.on(event, listener, { ...options, once: true }); }

  static listen(event, listener, options = {}) {
    this.on(event, listener, options);
    return () => this.off(event, listener);
  }

  static _emitBackground(event, ...args) {
    Promise.resolve(this.emit(event, ...args)).catch((error) => this._warn(`event '${event}' listener failed`, error));
  }

  static off(event, listener = undefined) {
    const listeners = modelState(this).events.get(String(event || '').trim());
    if (!listeners) return this;
    if (!listener) { listeners.clear(); return this; }
    let removed = false;
    for (const record of listeners) if (record.listener === listener) { listeners.delete(record); removed = true; }
    return this;
  }

  static async emit(event, ...args) {
    const name = String(event || '').trim();
    const listeners = [...(modelState(this).events.get(name) || [])].sort((a, b) => b.priority - a.priority);
    const results = [];
    for (const record of listeners) {
      if (record.once) modelState(this).events.get(name)?.delete(record);
      try { results.push(await record.listener(...args)); }
      catch (error) {
        if (this.eventErrorPolicy === 'propagate') throw error;
        this._warn(`event '${name}' listener failed`, error);
      }
    }
    return results;
  }

  static async _emitCancellable(event, ...args) {
    const results = await this.emit(event, ...args);
    if (results.some((value) => value === false)) {
      const error = new Error(`Model lifecycle '${event}' was cancelled.`);
      error.name = 'ModelLifecycleCancelledError';
      error.code = 'MODEL_LIFECYCLE_CANCELLED';
      throw error;
    }
    return results;
  }

  static modelName() { return this.type || this.name || 'Model'; }
  static pk() { return this.primaryKey || 'id'; }
  static rk() { return this.routeKeyName || this.pk(); }
  static getStore() { return this.store || defaultStore; }
  static getCache() { return this.cache || this.getStore()?.models || this.getStore()?.cache; }

  static make(attributes = {}) { return new this({ ...this.defaults, ...(attributes || {}) }, { exists: false }); }
  static cacheKey(id) { return `${this.cachePrefix}:${this.modelName()}:${String(id)}`; }
  static routeIndexKey(routeValue) { return `${this.cachePrefix}:${this.modelName()}:route:${String(routeValue)}`; }
  static listCacheKey(params = {}) { return `${this.cachePrefix}:${this.modelName()}:list:${stableStringify(params)}`; }

  static _extractId(raw) { const value = raw?.[this.pk()]; return value == null ? null : value; }
  static _extractRouteKey(raw) { const value = raw?.[this.rk()]; return value == null ? null : value; }

  static _ingestPayload(payload) {
    if (payload && typeof payload === 'object') {
      if (payload.data != null) return payload.data;
      if (payload.item != null) return payload.item;
      if (payload.result != null) return payload.result;
    }
    return payload;
  }

  static upsert(raw, options = {}) {
    if (Array.isArray(raw)) return raw.map((item) => this.upsert(item, options)).filter(Boolean);
    const object = this._ingestPayload(raw);
    if (!object || typeof object !== 'object') return null;
    const normalized = this._normalizeAttributes(object, { fromServer: true });
    const id = this._extractId(normalized);
    if (id == null) return null;
    const cache = this.getCache();
    if (!cache || typeof cache.set !== 'function') throw new Error(`[Model:${this.modelName()}] cache is unavailable.`);
    const previous = cache.get(this.cacheKey(id));
    const previousRouteKey = this._extractRouteKey(previous);
    const routeKey = this._extractRouteKey(normalized);
    const ttlMs = options.ttlMs ?? this.cacheTtlMs;
    const metadata = ttlMs != null ? { ttlMs: Number(ttlMs) } : undefined;
    cache.set(this.cacheKey(id), cloneStructured(normalized), metadata);
    if (previousRouteKey != null && routeKey !== previousRouteKey) cache.del?.(this.routeIndexKey(previousRouteKey));
    if (routeKey != null) cache.set(this.routeIndexKey(routeKey), id, metadata);
    return this.from(normalized, { exists: true, meta: options.meta });
  }

  static peek(id) {
    const raw = this.getCache()?.get?.(this.cacheKey(id));
    if (raw == null) { modelState(this).stats.cacheMisses++; return null; }
    modelState(this).stats.cacheHits++;
    return this.from(raw, { exists: true });
  }

  static select(id) {
    const signal = this.getCache().select(this.cacheKey(id));
    return () => {
      const raw = signal();
      return raw ? this.from(raw, { exists: true }) : null;
    };
  }

  static async find(id, options = {}) {
    if (!options.force) {
      const cached = this.peek(id);
      if (cached) return cached;
    }
    const key = `find:${this.modelName()}:${String(id)}`;
    let data;
    try {
      data = await this._sharedRequest(key, (signal) => this.request('GET', options.url || this.showUrl(id), {
        ...options,
        signal,
        cache: undefined,
      }), options);
    } catch (error) {
      if (error?.status === 404 && options.throwIfMissing !== true) return null;
      throw error;
    }
    if (data == null && options.nullable !== false) return null;
    const instance = this.upsert(this._ingestPayload(data), { ttlMs: options.ttlMs, meta: getHttpMeta(data) });
    if (!instance && options.throwIfMissing) throw new ModelNotFoundError(this.modelName(), id);
    return instance;
  }

  static async findOrFail(id, options = {}) {
    const model = await this.find(id, { ...options, throwIfMissing: true, nullable: false });
    if (!model) throw new ModelNotFoundError(this.modelName(), id);
    return model;
  }

  static async findByRouteKey(routeValue, options = {}) {
    const cache = this.getCache();
    const id = cache?.get?.(this.routeIndexKey(routeValue));
    if (id != null && !options.force) {
      const hit = this.peek(id);
      if (hit) return hit;
    }
    return this.find(routeValue, options);
  }

  static async list(params = {}, options = {}) {
    const cacheKey = this.listCacheKey(params);
    if (options.cache === true && !options.force) {
      const ids = this.getCache()?.get?.(cacheKey);
      if (Array.isArray(ids)) {
        const models = ids.map((id) => this.peek(id));
        if (models.every(Boolean)) return models;
      }
    }
    const operationKey = `list:${this.modelName()}:${stableStringify(params)}`;
    const payload = await this._sharedRequest(operationKey, (signal) => this.request('GET', this.indexUrl() + toQueryString(params), { ...options, signal }), options);
    const data = this._ingestPayload(payload);
    const models = Array.isArray(data)
      ? this.upsert(data, { ttlMs: options.ttlMs }) || []
      : data && typeof data === 'object' ? [this.upsert(data, { ttlMs: options.ttlMs })].filter(Boolean) : [];
    if (options.cache === true) {
      this.getCache()?.set?.(cacheKey, models.map((model) => model.id()), options.ttlMs ? { ttlMs: options.ttlMs } : undefined);
    }
    Object.defineProperty(models, 'meta', { configurable: true, enumerable: false, value: payload?.meta || getHttpMeta(payload) || null });
    return models;
  }

  static query(params = {}) { return new ModelQuery(this, params); }
  static indexUrl() {
    if (!this.endpoint) throw new Error(`[Model:${this.modelName()}] static endpoint is required.`);
    return String(this.endpoint).replace(/\/+$/, '');
  }
  static showUrl(key) { return joinUrl(this.indexUrl(), encodeURIComponent(String(key ?? ''))); }

  static async _sharedRequest(key, factory, options = {}) {
    const state = modelState(this);
    if (options.dedupe === false || this.dedupe === false) return factory(options.signal);
    let operation = state.inflight.get(key);
    if (!operation) {
      operation = new SharedOperation(factory, { abortWhenUnused: options.abortWhenUnused !== false });
      state.inflight.set(key, operation);
      operation.promise.finally(() => state.inflight.delete(key)).catch(() => {});
    } else state.stats.deduped++;
    return operation.subscribe(options.signal);
  }

  static async request(method, url, options = {}) {
    const normalizedMethod = String(method || 'GET').toUpperCase();
    if (typeof this.fetcher === 'function') return this.fetcher(normalizedMethod, url, options);
    if (typeof fetch !== 'function') throw new Error('[Model] global fetch() is unavailable.');

    const timeoutMs = Math.max(0, Number(options.timeoutMs ?? this.requestTimeoutMs) || 0);
    const local = new AbortController();
    const combined = composeAbortSignals([options.signal, local.signal]);
    let timeout = null;
    if (timeoutMs > 0) {
      timeout = setTimeout(() => {
        const error = new Error(`Model request timed out after ${timeoutMs}ms.`);
        error.name = 'TimeoutError';
        error.code = 'MODEL_REQUEST_TIMEOUT';
        local.abort(error);
      }, timeoutMs);
      timeout.unref?.();
    }

    const headers = new Headers(options.headers || {});
    headers.set('Accept', headers.get('Accept') || 'application/json, application/problem+json, text/plain;q=0.8, */*;q=0.1');
    const rawBody = options.body;
    const bodyFactory = typeof options.bodyFactory === 'function' ? options.bodyFactory : null;
    if (options.idempotencyKey && !headers.has('Idempotency-Key')) headers.set('Idempotency-Key', String(options.idempotencyKey));
    const retryableMethod = ['GET', 'HEAD', 'OPTIONS'].includes(normalizedMethod) || !!options.idempotencyKey;
    let retries = retryableMethod ? Math.max(0, Number(options.retries ?? this.retries) || 0) : 0;
    if (!bodyFactory && isOneShotBody(rawBody)) retries = 0;
    let attempt = 0;
    modelState(this).stats.requests++;

    try {
      while (true) {
        throwIfAborted(combined.signal);
        try {
          let body = bodyFactory
            ? await bodyFactory({ attempt, signal: combined.signal, method: normalizedMethod, url })
            : rawBody;
          const isForm = typeof FormData !== 'undefined' && body instanceof FormData;
          if (body != null && !isForm && !isBodyInit(body)) {
            headers.set('Content-Type', headers.get('Content-Type') || 'application/json');
            body = JSON.stringify(body);
          }
          const response = await fetch(url, {
            method: normalizedMethod,
            body,
            headers,
            credentials: options.credentials || 'same-origin',
            cache: options.cacheMode,
            redirect: options.redirect || 'follow',
            signal: combined.signal,
          });
          const payload = await parseResponse(response, {
            maxBytes: Number(options.maxResponseBytes ?? this.maxResponseBytes) || this.maxResponseBytes,
          });
          attachHttpMeta(payload, response, normalizedMethod, url);
          if (!response.ok) {
            const message = payload && typeof payload === 'object'
              ? payload.message || payload.title || response.statusText
              : response.statusText || String(payload || `HTTP ${response.status}`);
            const error = new HttpError(response.status, message, payload, {
              headers: response.headers,
              url: response.url || String(url),
              method: normalizedMethod,
              retryable: isRetryableStatus(response.status),
            });
            if (attempt < retries && error.retryable) {
              attempt++;
              modelState(this).stats.retries++;
              await retrySleep(options.retryDelayMs ?? this.retryDelayMs, attempt, combined.signal);
              continue;
            }
            throw error;
          }
          return payload;
        } catch (error) {
          if (combined.signal?.aborted) throw combined.signal.reason instanceof Error ? combined.signal.reason : error;
          const retryable = error instanceof TypeError || error?.name === 'NetworkError' || error?.retryable === true;
          if (attempt < retries && retryable) {
            attempt++;
            modelState(this).stats.retries++;
            await retrySleep(options.retryDelayMs ?? this.retryDelayMs, attempt, combined.signal);
            continue;
          }
          throw error;
        }
      }
    } finally {
      if (timeout) clearTimeout(timeout);
      combined.dispose();
    }
  }

  static _normalizeAttributes(attributes, context = {}) {
    const output = Object.create(null);
    for (const [key, value] of Object.entries(attributes || {})) {
      if (BLOCKED_KEYS.has(key)) continue;
      output[key] = this._castValue(key, value, context);
    }
    return output;
  }

  static _castValue(key, value, context = {}) {
    let cast = this.casts?.[key];
    if (!cast && this.dates?.includes?.(key)) cast = 'date';
    if (!cast) return cloneStructured(value);
    if (typeof cast === 'function') return cast(value, { key, model: this, ...context });
    switch (String(cast).toLowerCase()) {
      case 'string': return value == null ? value : String(value);
      case 'number': case 'float': return value == null || value === '' ? null : Number(value);
      case 'integer': case 'int': return value == null || value === '' ? null : Math.trunc(Number(value));
      case 'boolean': case 'bool': return value === true || value === 1 || value === '1' || String(value).toLowerCase() === 'true';
      case 'date': case 'datetime': return value == null || value instanceof Date ? value : new Date(value);
      case 'json': case 'object': if (typeof value === 'string') { try { return JSON.parse(value); } catch { return value; } } return cloneStructured(value);
      case 'array': return Array.isArray(value) ? cloneStructured(value) : value == null ? [] : [value];
      default: return cloneStructured(value);
    }
  }

  static _warn(message, error) { try { (this.logger?.warn || console.warn)(`[Model:${this.modelName()}] ${message}`, error); } catch {} }

  constructor(attributes = {}, options = {}) {
    const ModelClass = this.constructor;
    this._attrs = ModelClass._normalizeAttributes({ ...ModelClass.defaults, ...(attributes || {}) });
    this._original = cloneStructured(this._attrs);
    this.exists = options.exists === true || this._attrs[ModelClass.pk()] != null;
    this.errors = safeObject(options.errors);
    this.meta = safeObject(options.meta);
    this.relations = safeObject(options.relations);
    this._savePromise = null;
    this._deletePromise = null;
    this._proxy = null;
    if (ModelClass.useProxy !== false) {
      this._proxy = new Proxy(this, this._proxyHandler());
      return this._proxy;
    }
  }

  static from(raw, options = {}) {
    if (!raw) return null;
    if (raw instanceof this) return raw;
    const object = this._ingestPayload(raw);
    if (!object || typeof object !== 'object') return null;
    const normalized = this._normalizeAttributes(object, { fromServer: true });
    const state = modelState(this);
    const id = normalized[this.pk()];
    if (options.identity !== false && state.identityConfig.enabled && id != null) {
      const key = this._identityIdKey(id);
      const existing = this.getIdentity(id);
      if (existing) {
        existing._identityHydrate(normalized, { preserveDirty: state.identityConfig.preserveDirty, exists: options.exists, meta: options.meta });
        this._identityAttach(id, existing);
        this._emitBackground('hydrated', existing, normalized);
        return existing;
      }
      const instance = new this(normalized, options);
      state.identityMap.set(key, instance);
      this._identityAttach(id, instance);
      this._evictIdentityOverflow();
      this._emitBackground('hydrated', instance, normalized);
      return instance;
    }
    const instance = new this(normalized, options);
    this._emitBackground('hydrated', instance, normalized);
    return instance;
  }

  _proxyHandler() {
    return {
      get: (target, property, receiver) => {
        if (typeof property === 'symbol') return Reflect.get(target, property, receiver);
        if (Reflect.has(target, property)) return Reflect.get(target, property, receiver);
        return target.get(property);
      },
      set: (target, property, value, receiver) => {
        if (typeof property === 'symbol' || Reflect.has(target, property)) return Reflect.set(target, property, value, receiver);
        target.set(property, value);
        return true;
      },
      has: (target, property) => Reflect.has(target, property) || Object.prototype.hasOwnProperty.call(target._attrs, property),
      ownKeys: (target) => [...new Set([...Reflect.ownKeys(target), ...Object.keys(target._attrs)])],
      getOwnPropertyDescriptor: (target, property) => {
        const descriptor = Reflect.getOwnPropertyDescriptor(target, property);
        if (descriptor) return descriptor;
        if (typeof property === 'string' && Object.prototype.hasOwnProperty.call(target._attrs, property)) {
          return { configurable: true, enumerable: true, writable: true, value: target._attrs[property] };
        }
        return undefined;
      },
    };
  }

  get(key, fallback = undefined) {
    const value = this._attrs[String(key)];
    return value === undefined ? fallback : value;
  }

  set(key, value) {
    const name = String(key);
    if (BLOCKED_KEYS.has(name)) return this;
    this._attrs[name] = this.constructor._castValue(name, value, { instance: this });
    return this;
  }

  fill(attributes = {}, options = {}) {
    if (!attributes || typeof attributes !== 'object') return this;
    const fillable = Array.isArray(this.constructor.fillable) ? new Set(this.constructor.fillable.map(String)) : null;
    const guarded = new Set(toArray(this.constructor.guarded).map(String));
    for (const [key, value] of Object.entries(attributes)) {
      if (BLOCKED_KEYS.has(key)) continue;
      if (!options.force && ((fillable && !fillable.has(key)) || guarded.has(key))) continue;
      this.set(key, value);
    }
    return this;
  }

  forceFill(attributes = {}) { return this.fill(attributes, { force: true }); }
  has(key) { return Object.prototype.hasOwnProperty.call(this._attrs, String(key)); }
  id() { return this.get(this.constructor.pk()); }
  routeKey() { return this.get(this.constructor.rk()); }
  getRouteKey() { return this.routeKey() ?? this.id(); }
  toRouteKey() { return this.getRouteKey(); }

  toRaw() { return cloneStructured(this._attrs); }

  toJSON(options = {}) {
    const raw = serializeValue(this._attrs);
    const visible = options.visible || this.constructor.visible;
    const hidden = new Set([...(this.constructor.hidden || []), ...(options.hidden || [])].map(String));
    const output = {};
    const visibleSet = Array.isArray(visible) ? new Set(visible.map(String)) : null;
    for (const [key, value] of Object.entries(raw)) {
      if (visibleSet && !visibleSet.has(key)) continue;
      if (hidden.has(key)) continue;
      output[key] = value;
    }
    return output;
  }

  _identityHydrate(raw, options = {}) {
    const object = this.constructor._normalizeAttributes(this.constructor._ingestPayload(raw), { fromServer: true });
    if (!object || typeof object !== 'object') return this;
    if (typeof options.exists === 'boolean') this.exists = options.exists;
    if (options.meta && typeof options.meta === 'object') Object.assign(this.meta, options.meta);
    if (options.preserveDirty !== false && this.isDirty()) {
      const dirty = new Set(this.dirtyKeys());
      for (const [key, value] of Object.entries(object)) {
        if (dirty.has(key)) continue;
        this._attrs[key] = cloneStructured(value);
        this._original[key] = cloneStructured(value);
      }
    } else {
      this._attrs = cloneStructured(object);
      this._original = cloneStructured(object);
    }
    return this;
  }

  isDirty(key = undefined) {
    if (key != null) return !deepEqual(this._attrs[String(key)], this._original?.[String(key)]);
    return !deepEqual(this._attrs, this._original || {});
  }

  dirtyKeys() {
    const keys = new Set([...Object.keys(this._attrs), ...Object.keys(this._original || {})]);
    return [...keys].filter((key) => !deepEqual(this._attrs[key], this._original?.[key]));
  }

  getChanges() {
    const output = {};
    for (const key of this.dirtyKeys()) output[key] = serializeValue(this._attrs[key]);
    return output;
  }

  commit(options = {}) {
    const id = this.id();
    if (id != null) this.constructor.upsert(this.toRaw(), { ttlMs: options.ttlMs });
    this._original = cloneStructured(this._attrs);
    this.exists = true;
    return this;
  }

  rollback() { this._attrs = cloneStructured(this._original || {}); return this; }

  async validate(options = {}) {
    if (typeof this.constructor.validator === 'function') {
      const result = await this.constructor.validator(this.toJSON({ hidden: [] }), { model: this, ...options });
      if (result === true || result == null) { this.errors = {}; return true; }
      if (result === false) throw new ModelValidationError(this.errors);
      if (isPlainObject(result)) { this.errors = result; throw new ModelValidationError(result); }
    }
    return true;
  }

  async refresh(options = {}) {
    const fresh = await this.constructor.findByRouteKey(this.getRouteKey(), { force: true, ...options });
    if (!fresh) throw new ModelNotFoundError(this.constructor.modelName(), this.getRouteKey());
    this._identityHydrate(fresh.toRaw(), { preserveDirty: false, exists: true, meta: fresh.meta });
    return this;
  }

  async save(options = {}) {
    if (this._savePromise && options.concurrent !== true) return this._savePromise;
    const operation = this._performSave(options).finally(() => { if (this._savePromise === operation) this._savePromise = null; });
    this._savePromise = operation;
    return operation;
  }

  async _performSave(options) {
    const ModelClass = this.constructor;
    await this.validate(options);
    await ModelClass._emitCancellable('saving', this, options);
    await ModelClass._emitCancellable(this.exists ? 'updating' : 'creating', this, options);

    const previous = this.toRaw();
    const wasExisting = this.exists;
    const method = String(options.method || (this.exists ? 'PUT' : 'POST')).toUpperCase();
    const url = options.url || (this.exists ? ModelClass.showUrl(this.getRouteKey()) : ModelClass.indexUrl());
    const payload = options.onlyDirty && this.exists ? this.getChanges() : this.toJSON({ hidden: options.includeHidden ? [] : undefined });
    if (options.optimistic) this.commit({ ttlMs: options.ttlMs });

    try {
      const response = await ModelClass.request(method, url, {
        ...options,
        body: payload,
        idempotencyKey: options.idempotencyKey,
      });
      const saved = ModelClass.upsert(response, { ttlMs: options.ttlMs, meta: getHttpMeta(response) })
        || ModelClass.from(ModelClass._ingestPayload(response) || payload, { exists: true });
      this._identityHydrate(saved.toRaw(), { preserveDirty: false, exists: true, meta: saved.meta });
      this.exists = true;
      this.errors = {};
      const stats = modelState(ModelClass).stats;
      if (wasExisting) stats.updated++; else stats.created++;
      await ModelClass.emit(wasExisting ? 'updated' : 'created', this, response, options);
      await ModelClass.emit('saved', this, response, options);
      return this;
    } catch (error) {
      if (error?.status === 422 && error.payload?.errors) this.errors = error.payload.errors;
      if (options.optimistic) {
        this._attrs = previous;
        this._original = cloneStructured(previous);
        this.exists = wasExisting;
        if (wasExisting) this.commit({ ttlMs: options.ttlMs });
      }
      await ModelClass.emit('saveFailed', this, error, options);
      throw error;
    }
  }

  async delete(options = {}) {
    if (this._deletePromise && options.concurrent !== true) return this._deletePromise;
    const operation = this._performDelete(options).finally(() => { if (this._deletePromise === operation) this._deletePromise = null; });
    this._deletePromise = operation;
    return operation;
  }

  async _performDelete(options) {
    if (!this.exists) return false;
    const ModelClass = this.constructor;
    await ModelClass._emitCancellable('deleting', this, options);
    const snapshot = this.toRaw();
    const id = this.id();
    const routeKey = this.routeKey();
    const cache = ModelClass.getCache();
    if (options.optimistic) {
      if (id != null) cache?.del?.(ModelClass.cacheKey(id));
      if (routeKey != null) cache?.del?.(ModelClass.routeIndexKey(routeKey));
      this.exists = false;
    }
    try {
      await ModelClass.request('DELETE', options.url || ModelClass.showUrl(this.getRouteKey()), options);
      if (id != null) {
        cache?.del?.(ModelClass.cacheKey(id));
        ModelClass.forgetIdentity(id);
      }
      if (routeKey != null) cache?.del?.(ModelClass.routeIndexKey(routeKey));
      this.exists = false;
      modelState(ModelClass).stats.deleted++;
      await ModelClass.emit('deleted', this, options);
      return true;
    } catch (error) {
      if (options.optimistic) {
        this._attrs = snapshot;
        this.exists = true;
        this.commit({ ttlMs: options.ttlMs });
      }
      await ModelClass.emit('deleteFailed', this, error, options);
      throw error;
    }
  }

  static bindParam(paramName, options = {}) {
    const store = this.getStore();
    if (!store || typeof store.param !== 'function') throw new Error(`[Model:${this.modelName()}] Store.param(...) is required to bind route params.`);
    const name = String(paramName || '').trim();
    if (!name) throw new TypeError('bindParam(paramName) is required.');
    const routeParam = String(options.routeParam || options.alias || options.field || this.rk()).trim();
    store.param(name, async (raw, context) => this.findByRouteKey(raw, { ttlMs: options.ttlMs, signal: context?.signal }), {
      cache: 'none',
      alias: [routeParam],
      where: options.where,
      ttlMs: options.ttlMs,
      key: (model) => model?.toRouteKey?.() ?? model?.getRouteKey?.() ?? model?.[routeParam] ?? model?.[this.rk()] ?? model?.[this.pk()] ?? model?.id,
    });
    return this;
  }

  static stats() { return { ...modelState(this).stats, inflight: modelState(this).inflight.size, identities: modelState(this).identityMap.size }; }

  static async close(reason = 'model closed') {
    const state = modelState(this);
    for (const operation of state.inflight.values()) operation.abort(new Error(reason));
    await Promise.allSettled([...state.inflight.values()].map((operation) => operation.promise));
    state.inflight.clear();
    this.clearIdentityMap();
    state.events.clear();
  }
}

export class ModelQuery {
  constructor(ModelClass, params = {}, options = {}) {
    this.Model = ModelClass;
    this.params = { ...(params || {}) };
    this.options = { ...(options || {}) };
  }
  clone() { return new ModelQuery(this.Model, this.params, this.options); }
  where(key, value) { this.params[String(key)] = value; return this; }
  whereIn(key, values) { this.params[String(key)] = toArray(values); return this; }
  page(number) { this.params.page = number; return this; }
  limit(number) { this.params.limit = number; return this; }
  cursor(value) { this.params.cursor = value; return this; }
  orderBy(field, direction = 'asc') { this.params.sort = `${direction === 'desc' ? '-' : ''}${field}`; return this; }
  include(...relations) { this.params.include = relations.flat(Infinity).join(','); return this; }
  select(...fields) { this.params.fields = fields.flat(Infinity).join(','); return this; }
  withOptions(options = {}) { Object.assign(this.options, options); return this; }
  async get(options = {}) { return this.Model.list(this.params, { ...this.options, ...options }); }
  async first(options = {}) { return (await this.Model.list({ ...this.params, limit: 1 }, { ...this.options, ...options }))[0] || null; }
  async firstOrFail(options = {}) {
    const model = await this.first(options);
    if (!model) throw new ModelNotFoundError(this.Model.modelName(), stableStringify(this.params));
    return model;
  }
  async *stream(options = {}) {
    let cursor = this.params.cursor;
    const maxPages = Math.max(1, Number(options.maxPages) || 10_000);
    for (let page = 0; page < maxPages; page++) {
      throwIfAborted(options.signal);
      const rows = await this.Model.list({ ...this.params, cursor }, options);
      if (!rows.length) return;
      for (const row of rows) yield row;
      const next = rows.meta?.nextCursor;
      if (!next || next === cursor) return;
      cursor = next;
      await cooperativeYield(options.mode || 'microtask');
    }
  }
}

function toArray(value) { return value == null ? [] : Array.isArray(value) ? value : [value]; }
function joinUrl(left, right) { return `${String(left || '').replace(/\/+$/, '')}/${String(right || '').replace(/^\/+/, '')}`.replace(/^\/$/, '/'); }
function toQueryString(object) {
  const params = new URLSearchParams();
  for (const [key, raw] of Object.entries(object || {})) {
    for (const value of Array.isArray(raw) ? raw : [raw]) if (value != null) params.append(key, String(value));
  }
  const text = params.toString();
  return text ? `?${text}` : '';
}
function stableStringify(value) {
  const seen = new WeakSet();
  const visit = (input) => {
    if (input == null || typeof input !== 'object') return input;
    if (seen.has(input)) return '[Circular]';
    seen.add(input);
    if (Array.isArray(input)) return input.map(visit);
    const output = {};
    for (const key of Object.keys(input).sort()) if (!BLOCKED_KEYS.has(key)) output[key] = visit(input[key]);
    return output;
  };
  return JSON.stringify(visit(value));
}
function serializeValue(value, seen = new WeakSet()) {
  if (value == null || typeof value !== 'object') return typeof value === 'bigint' ? value.toString() : value;
  if (seen.has(value)) return null;
  seen.add(value);
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : value.toISOString();
  if (Array.isArray(value)) return value.map((item) => serializeValue(item, seen));
  const output = {};
  for (const [key, item] of Object.entries(value)) if (!BLOCKED_KEYS.has(key)) output[key] = serializeValue(item, seen);
  return output;
}
function isOneShotBody(value) {
  return (typeof ReadableStream !== 'undefined' && value instanceof ReadableStream)
    || (typeof Request !== 'undefined' && value instanceof Request && value.bodyUsed);
}
function isBodyInit(value) {
  return typeof value === 'string'
    || value instanceof ArrayBuffer
    || ArrayBuffer.isView(value)
    || (typeof Blob !== 'undefined' && value instanceof Blob)
    || (typeof URLSearchParams !== 'undefined' && value instanceof URLSearchParams)
    || (typeof ReadableStream !== 'undefined' && value instanceof ReadableStream);
}
async function parseResponse(response, options = {}) {
  if (response.status === 204 || response.status === 205) return null;
  const contentLength = Number(response.headers.get('content-length'));
  if (Number.isFinite(contentLength) && contentLength > options.maxBytes) throw new HttpError(response.status, 'Response exceeds the configured size limit.', null, { code: 'MODEL_RESPONSE_TOO_LARGE' });
  const type = (response.headers.get('content-type') || '').toLowerCase();
  const text = await response.text();
  if (byteLength(text) > options.maxBytes) throw new HttpError(response.status, 'Response exceeds the configured size limit.', null, { code: 'MODEL_RESPONSE_TOO_LARGE' });
  if (!text) return null;
  if (type.includes('json') || type.includes('+json')) {
    try { return JSON.parse(text); }
    catch (cause) { throw new HttpError(response.status, 'Response contains invalid JSON.', text, { code: 'MODEL_RESPONSE_INVALID_JSON', cause }); }
  }
  return text;
}
function attachHttpMeta(payload, response, method, url) {
  const metadata = Object.freeze({
    status: response.status,
    statusText: response.statusText,
    url: response.url || String(url),
    method,
    etag: response.headers.get('etag'),
    lastModified: response.headers.get('last-modified'),
    headers: response.headers,
  });
  if (payload && (typeof payload === 'object' || typeof payload === 'function')) {
    try { Object.defineProperty(payload, HTTP_META, { configurable: true, value: metadata }); } catch {}
  }
  return metadata;
}
function getHttpMeta(payload) { return payload?.[HTTP_META] || null; }
function isRetryableStatus(status) { return status === 408 || status === 425 || status === 429 || (status >= 500 && status !== 501 && status !== 505); }
async function retrySleep(base, attempt, signal) {
  throwIfAborted(signal);
  const delay = Math.min(30_000, Math.max(0, Number(base) || 100) * (2 ** Math.max(0, attempt - 1)));
  const jitter = delay * 0.2 * Math.random();
  await new Promise((resolve, reject) => {
    const cleanup = () => signal?.removeEventListener?.('abort', onAbort);
    const timer = setTimeout(() => { cleanup(); resolve(); }, delay + jitter);
    const onAbort = () => { clearTimeout(timer); cleanup(); reject(signal.reason instanceof Error ? signal.reason : abortError()); };
    signal?.addEventListener?.('abort', onAbort, { once: true });
    timer.unref?.();
  });
}
function abortError() { return typeof DOMException === 'function' ? new DOMException('The operation was aborted.', 'AbortError') : Object.assign(new Error('The operation was aborted.'), { name: 'AbortError' }); }

export { HTTP_META };
export default Model;
