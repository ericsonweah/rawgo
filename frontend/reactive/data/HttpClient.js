'use strict';

import { composeAbortSignals, sleep, stableStringify } from '../internal/utils.js';
import { InterceptorManager } from './InterceptorManager.js';

export class HttpError extends Error {
  constructor(message, options = {}) {
    super(message, { cause: options.cause }); this.name = 'HttpError';
    this.code = options.code || 'HTTP_ERROR'; this.status = options.status || 0;
    this.request = options.request || null; this.response = options.response || null;
    this.retryable = options.retryable === true; this.body = options.body;
  }
}

export class HttpClient {
  constructor(baseUrl = '', options = {}) {
    if (baseUrl && typeof baseUrl === 'object') { options = baseUrl; baseUrl = options.baseUrl || ''; }
    this.baseUrl = String(baseUrl || options.baseUrl || '');
    this.defaults = { headers: {}, timeoutMs: 30_000, retries: 0, retryDelayMs: 100, retryMethods: ['GET', 'HEAD', 'OPTIONS', 'PUT', 'DELETE'], credentials: 'same-origin', ...options };
    this.interceptors = { request: new InterceptorManager(), response: new InterceptorManager(), error: new InterceptorManager() };
    this.inflight = new Map(); this.closed = false; this.scopeSignal = options.signal || null;
    this.fetchImpl = options.fetch || globalThis.fetch; this.controller = new AbortController();
    this._streamDisposers = new Set();
  }
  get(url, options) { return this.request(url, { ...options, method: 'GET' }); }
  post(url, body, options) { return this.request(url, { ...options, method: 'POST', body }); }
  put(url, body, options) { return this.request(url, { ...options, method: 'PUT', body }); }
  patch(url, body, options) { return this.request(url, { ...options, method: 'PATCH', body }); }
  delete(url, options) { return this.request(url, { ...options, method: 'DELETE' }); }
  head(url, options) { return this.request(url, { ...options, method: 'HEAD' }); }

  async request(input, options = {}) {
    this._assertOpen();
    if (typeof this.fetchImpl !== 'function') throw new HttpError('fetch() is not available.', { code: 'HTTP_FETCH_UNAVAILABLE' });
    const initial = normalizeRequest(this.baseUrl, this.defaults, input, options);
    const config = normalizeRequest(this.baseUrl, this.defaults, await this.interceptors.request.run(initial, { client: this }), {});
    this._assertOpen();
    // A caller-owned cancellation signal or parser cannot safely share an operation.
    const shareable = config.dedupe !== false && !config.signal && config.parse !== 'stream' && typeof config.parse !== 'function' && (['GET', 'HEAD'].includes(config.method) || config.dedupeKey);
    const dedupeKey = shareable ? stableStringify({
      key: config.dedupeKey || null, method: config.method, url: config.url,
      headers: [...config.headers.entries()], parse: config.parse || null,
      credentials: config.credentials, cache: config.cache, redirect: config.redirect,
      referrerPolicy: config.referrerPolicy, integrity: config.integrity, keepalive: config.keepalive,
      timeoutMs: config.timeoutMs, retries: config.retries, retryDelayMs: config.retryDelayMs,
      retryMethods: config.retryMethods, throwHttpErrors: config.throwHttpErrors,
      // Explicit keys authorize sharing a body-bearing request; default sharing is GET/HEAD only.
      body: config.body,
    }) : null;
    let record = dedupeKey && this.inflight.get(dedupeKey);
    if (!record) {
      record = { promise: this._execute(config), claimed: false };
      if (dedupeKey) this.inflight.set(dedupeKey, record);
    }
    try {
      const value = await record.promise;
      // Every caller receives an independently consumable native Response.
      if (value && typeof value.clone === 'function' && typeof value.arrayBuffer === 'function') {
        if (record.claimed) return value.clone();
        record.claimed = true;
      }
      return value;
    } finally { if (dedupeKey && this.inflight.get(dedupeKey) === record) this.inflight.delete(dedupeKey); }
  }
  _assertOpen() { if (this.closed) throw new HttpError('HTTP client is closed.', { code: 'HTTP_CLIENT_CLOSED' }); }

  async _execute(config) {
    const sources = [this.controller.signal, this.scopeSignal, config.signal].filter(Boolean);
    for (let attempt = 0; attempt <= config.retries; attempt++) {
      const controller = new AbortController();
      const signals = combine([...sources, controller.signal]);
      let timer = null; let keepBodySignal = false;
      try {
        if (config.timeoutMs > 0) timer = setTimeout(() => controller.abort(new HttpError(`HTTP request timed out after ${config.timeoutMs}ms`, { code: 'HTTP_TIMEOUT', request: config, retryable: true })), config.timeoutMs);
        const init = { method: config.method, headers: config.headers, body: config.body, signal: signals.signal, credentials: config.credentials, cache: config.cache, redirect: config.redirect, referrerPolicy: config.referrerPolicy, integrity: config.integrity, keepalive: config.keepalive };
        if (config.duplex || isStream(config.body)) init.duplex = config.duplex || 'half';
        const response = await abortable(() => this.fetchImpl(config.url, init), signals.signal);
        if (!response.ok && config.throwHttpErrors !== false) {
          const body = await abortable(() => readErrorBody(response), signals.signal);
          throw new HttpError(`HTTP ${response.status} for ${config.method} ${config.url}`, { code: 'HTTP_STATUS_ERROR', status: response.status, response, request: config, body, retryable: response.status >= 500 || response.status === 408 || response.status === 429 });
        }
        const intercepted = await abortable(() => this.interceptors.response.run(response, { client: this, request: config, attempt }), signals.signal);
        if (config.parse && config.parse !== 'stream') return await abortable(() => parseResponse(intercepted, config.parse), signals.signal);
        // Raw Response/stream ownership transfers to the caller at headers. Its body
        // stays connected to caller/scope/client cancellation, but the header deadline ends.
        keepBodySignal = true;
        if (signals.needsDispose) this._streamDisposers.add(signals.dispose);
        return config.parse === 'stream' ? intercepted.body : intercepted;
      } catch (error) {
        const aborted = sources.some(signal => signal.aborted);
        const failure = error instanceof HttpError ? error : new HttpError(error?.message || String(error), { cause: error, code: aborted || error?.name === 'AbortError' ? 'HTTP_ABORTED' : 'HTTP_NETWORK_ERROR', request: config, retryable: !aborted && error?.name !== 'AbortError' });
        controller.abort(failure);
        if (aborted || !shouldRetry(failure, config, attempt)) throw await this._handleError(failure, config, attempt);
        clearTimeout(timer); timer = null;
        const header = failure.response?.headers?.get?.('retry-after');
        const retryAfter = header == null ? NaN : (/^\d+(\.\d+)?$/.test(header) ? Number(header) * 1000 : Date.parse(header) - Date.now());
        const wait = Number.isFinite(retryAfter) && retryAfter > 0 ? retryAfter : config.retryDelayMs * 2 ** attempt;
        const retrySignals = combine(sources);
        try { await sleep(wait, { signal: retrySignals.signal }); }
        catch (cause) { throw await this._handleError(new HttpError('HTTP request aborted.', { code: 'HTTP_ABORTED', cause, request: config }), config, attempt); }
        finally { retrySignals.dispose(); }
      } finally { clearTimeout(timer); if (!keepBodySignal) signals.dispose(); }
    }
  }
  async _handleError(error, request, attempt) {
    if (!this.interceptors.error.handlers.length) return error;
    const result = await this.interceptors.error.run(error, { client: this, request, attempt });
    return result instanceof Error ? result : error;
  }
  close() {
    if (this.closed) return;
    this.closed = true; this.controller.abort(new HttpError('HTTP client is closed.', { code: 'HTTP_CLIENT_CLOSED' }));
    for (const dispose of this._streamDisposers) dispose(); this._streamDisposers.clear();
    this.inflight.clear(); for (const manager of Object.values(this.interceptors)) manager.clear();
  }
}

function combine(signals) {
  if (typeof AbortSignal.any === 'function') return { signal: AbortSignal.any(signals), dispose() {}, needsDispose: false };
  return { ...composeAbortSignals(signals), needsDispose: true };
}
function abortable(operation, signal) {
  if (signal?.aborted) return Promise.reject(signal.reason);
  return new Promise((resolve, reject) => {
    const abort = () => { cleanup(); reject(signal.reason); };
    const cleanup = () => signal?.removeEventListener('abort', abort);
    signal?.addEventListener('abort', abort, { once: true });
    Promise.resolve().then(() => { if (signal?.aborted) throw signal.reason; return operation(); }).then(value => { cleanup(); resolve(value); }, error => { cleanup(); reject(error); });
  });
}
function isStream(value) { return typeof globalThis.ReadableStream === 'function' && value instanceof globalThis.ReadableStream; }
function normalizeRequest(baseUrl, defaults, input, options) {
  const source = input && typeof input === 'object' && !(input instanceof URL) ? { ...input, ...options } : { ...options, url: input };
  const url = new URL(String(source.url || input), baseUrl || (typeof document !== 'undefined' ? document.baseURI : 'http://rawnode.local')).href;
  const method = String(source.method || defaults.method || 'GET').toUpperCase();
  const headers = new Headers(defaults.headers || {}); new Headers(source.headers || {}).forEach((value, key) => headers.set(key, value));
  let body = source.body;
  const nativeBody = ['FormData', 'Blob', 'ArrayBuffer', 'URLSearchParams'].some(name => typeof globalThis[name] === 'function' && body instanceof globalThis[name]);
  if (body != null && !nativeBody && !ArrayBuffer.isView(body) && typeof body !== 'string' && !isStream(body)) { body = JSON.stringify(body); if (!headers.has('content-type')) headers.set('content-type', 'application/json'); }
  const config = { ...defaults, ...source, url, method, headers, body };
  config.retries = finiteNonnegative(config.retries, 0, true); config.timeoutMs = finiteNonnegative(config.timeoutMs, 0); config.retryDelayMs = finiteNonnegative(config.retryDelayMs, 100);
  config.retryMethods = (Array.isArray(config.retryMethods) ? config.retryMethods : defaults.retryMethods).map(value => String(value).toUpperCase());
  if (config.idempotencyKey && !headers.has('idempotency-key')) headers.set('idempotency-key', String(config.idempotencyKey));
  return config;
}
function finiteNonnegative(value, fallback, integer = false) { const number = Number(value); return Number.isFinite(number) && number >= 0 ? (integer ? Math.floor(number) : number) : fallback; }
function shouldRetry(error, config, attempt) { return attempt < config.retries && (config.retryMethods.includes(config.method) || config.idempotencyKey) && error.retryable === true && !isStream(config.body); }
async function readErrorBody(response) { try { const type = response.headers.get('content-type') || ''; return type.includes('json') ? await response.clone().json() : await response.clone().text(); } catch { return null; } }
async function parseResponse(response, mode) { if (typeof mode === 'function') return mode(response); if (['json', 'text', 'blob', 'arrayBuffer', 'formData'].includes(mode)) return response[mode](); return response; }
