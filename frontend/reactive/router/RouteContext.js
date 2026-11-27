'use strict';

// resources/assets/js/reactive/router/RouteContext.js
// Canonical, zero-dependency navigation context shared by guards, middleware,
// loaders, actions, views, components, prefetchers and diagnostics.

const BLOCKED_KEYS = new Set(['__proto__', 'prototype', 'constructor']);

function dictionary(value = null) {
  const output = Object.create(null);
  if (!value || typeof value !== 'object') return output;
  for (const [key, item] of Object.entries(value)) {
    if (!BLOCKED_KEYS.has(key)) output[key] = item;
  }
  return output;
}

function createId() {
  return globalThis.crypto?.randomUUID?.()
    || `route-context:${Date.now().toString(36)}:${Math.random().toString(36).slice(2)}`;
}

function abortError(reason = undefined) {
  if (reason instanceof Error) return reason;
  const error = typeof DOMException === 'function'
    ? new DOMException('Route context was aborted.', 'AbortError')
    : Object.assign(new Error('Route context was aborted.'), { name: 'AbortError' });
  if (reason !== undefined) {
    try { error.cause = reason; } catch {}
  }
  return error;
}

function currentUrl(input) {
  if (input instanceof URL) return input;
  const base = typeof location !== 'undefined'
    ? location.href
    : 'http://rawnode.local/';
  return new URL(String(input || '/'), base);
}

/**
 * Stable public route context.
 *
 * The object remains intentionally mutable for compatibility (`context.data`,
 * `context.locals`, and bindings are commonly filled by middleware), while its
 * constructor normalizes all dangerous dictionary keys and centralizes abort,
 * cleanup, redirect, dependency-resolution, and snapshot behavior.
 */
export class RouteContext {
  constructor(input = {}) {
    this.id = String(input.id || input.transaction?.id || createId());
    this.router = input.router || null;
    this.runtime = input.runtime || this.router?.runtime || null;
    this.transaction = input.transaction || null;
    this.request = input.request || input.req || null;
    this.response = input.response || input.res || null;
    this.route = input.route || input.match?.route || null;
    this.match = input.match || null;
    this.chain = Array.isArray(input.chain || input.match?.chain)
      ? [...(input.chain || input.match.chain)]
      : [];
    this.params = dictionary(input.params || input.match?.params);
    this.query = dictionary(input.query || input.match?.query);
    this.bindings = dictionary(input.bindings);
    this.locals = dictionary(input.locals);
    this.meta = dictionary(input.meta || this.route?.meta);
    this.url = currentUrl(input.url || input.match?.url || this.request?.url || '/');
    this.from = input.from ?? this.router?.current?.() ?? null;
    this.data = input.data ?? this.transaction?.data ?? null;
    this.state = input.state ?? input.options?.state ?? null;
    this.options = dictionary(input.options);
    this.signal = input.signal || this.transaction?.signal || this.request?.signal || null;
    this.source = input.source || input.options?.source || this.transaction?.source || 'programmatic';
    this.createdAt = Number(input.createdAt) || Date.now();
  }

  assertActive() {
    if (this.signal?.aborted) throw abortError(this.signal.reason);
    this.transaction?.assertCurrent?.();
    return this;
  }

  setData(value) {
    this.assertActive();
    this.data = value;
    if (this.transaction) this.transaction.data = value;
    return value;
  }

  param(name, fallback = undefined) {
    const key = String(name || '');
    return Object.prototype.hasOwnProperty.call(this.params, key)
      ? this.params[key]
      : fallback;
  }

  input(name, fallback = undefined) {
    const key = String(name || '');
    if (Object.prototype.hasOwnProperty.call(this.params, key)) return this.params[key];
    if (Object.prototype.hasOwnProperty.call(this.query, key)) return this.query[key];
    return fallback;
  }

  bind(name, value) {
    if (BLOCKED_KEYS.has(String(name))) return this;
    this.bindings[String(name)] = value;
    return this;
  }

  resolve(name, fallback = undefined) {
    const key = String(name || '');
    const candidates = [
      this.runtime,
      this.router?.app,
      this.router?.container,
      this.request?.app,
      this.request?.container,
    ];
    for (const target of candidates) {
      try {
        const value = target?.resolve?.(key) ?? target?.container?.resolve?.(key);
        if (value !== undefined) return value;
      } catch {}
    }
    return fallback;
  }

  defer(cleanup) {
    if (typeof cleanup !== 'function') return cleanup;
    if (typeof this.transaction?.defer === 'function') return this.transaction.defer(cleanup);
    if (typeof this.transaction?.cleanup?.defer === 'function') return this.transaction.cleanup.defer(cleanup);
    if (typeof this.scope?.defer === 'function') return this.scope.defer(cleanup);
    return cleanup;
  }

  async redirect(target, options = {}) {
    this.assertActive();
    if (typeof this.router?.navigate !== 'function') {
      const error = new Error('Route context cannot redirect because its router has no navigate() method.');
      error.code = 'ROUTE_CONTEXT_REDIRECT_UNAVAILABLE';
      throw error;
    }
    return await this.router.navigate(target, {
      ...options,
      source: options.source || 'redirect',
      replace: options.replace !== false,
    });
  }

  abort(reason = undefined) {
    const error = abortError(reason);
    if (typeof this.transaction?.abort === 'function') {
      this.transaction.abort(error);
      return error;
    }
    throw error;
  }

  snapshot() {
    return {
      id: this.id,
      source: this.source,
      url: this.url.href,
      route: this.route?.name || this.route?.path || null,
      params: { ...this.params },
      query: { ...this.query },
      bindings: { ...this.bindings },
      meta: { ...this.meta },
      navigationId: this.transaction?.id || null,
      aborted: this.signal?.aborted === true,
      ageMs: Math.max(0, Date.now() - this.createdAt),
    };
  }

  toJSON() {
    return this.snapshot();
  }
}

export function createRouteContext(input = {}) {
  return input instanceof RouteContext ? input : new RouteContext(input);
}

export default RouteContext;
