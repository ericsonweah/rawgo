'use strict';

// resources/assets/js/reactive/core/MvcSupport.js
// Shared zero-dependency primitives for the RawNode Reactive browser MVC layer.

export const BLOCKED_KEYS = new Set(['__proto__', 'prototype', 'constructor']);

export function isPlainObject(value) {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

export function isPromiseLike(value) {
  return value != null && typeof value.then === 'function';
}

export function nowMs() {
  return globalThis.performance?.now?.() ?? Date.now();
}

let sequence = 0;
export function createId(prefix = 'rn') {
  sequence = (sequence + 1) >>> 0;
  const random = globalThis.crypto?.randomUUID?.()
    || `${Date.now().toString(36)}-${sequence.toString(36)}-${Math.random().toString(36).slice(2)}`;
  return `${prefix}:${random}`;
}

export function byteLength(value) {
  if (value == null) return 0;
  if (typeof value === 'string') {
    if (typeof TextEncoder === 'function') return new TextEncoder().encode(value).byteLength;
    if (typeof Buffer !== 'undefined') return Buffer.byteLength(value);
    return value.length * 2;
  }
  if (value instanceof ArrayBuffer) return value.byteLength;
  if (ArrayBuffer.isView(value)) return value.byteLength;
  try { return byteLength(JSON.stringify(value)); } catch { return 0; }
}

export function cloneStructured(value) {
  if (value == null || typeof value !== 'object') return value;
  try {
    if (typeof structuredClone === 'function') return structuredClone(value);
  } catch {}

  const seen = new WeakMap();
  const clone = (input) => {
    if (input == null || typeof input !== 'object') return input;
    if (seen.has(input)) return seen.get(input);
    if (input instanceof Date) return new Date(input.getTime());
    if (input instanceof RegExp) return new RegExp(input.source, input.flags);
    if (input instanceof URL) return new URL(input.href);
    if (input instanceof Map) {
      const output = new Map();
      seen.set(input, output);
      for (const [key, item] of input) output.set(clone(key), clone(item));
      return output;
    }
    if (input instanceof Set) {
      const output = new Set();
      seen.set(input, output);
      for (const item of input) output.add(clone(item));
      return output;
    }
    if (ArrayBuffer.isView(input)) return input.slice?.() || new input.constructor(input);
    if (input instanceof ArrayBuffer) return input.slice(0);
    const output = Array.isArray(input) ? [] : Object.create(Object.getPrototypeOf(input) === null ? null : Object.prototype);
    seen.set(input, output);
    for (const key of Object.keys(input)) {
      if (!BLOCKED_KEYS.has(key)) output[key] = clone(input[key]);
    }
    return output;
  };

  return clone(value);
}

export function deepEqual(left, right, seen = new WeakMap()) {
  if (Object.is(left, right)) return true;
  if (left == null || right == null || typeof left !== 'object' || typeof right !== 'object') return false;
  const leftPrototype = Object.getPrototypeOf(left);
  const rightPrototype = Object.getPrototypeOf(right);
  const leftPlain = leftPrototype === null || leftPrototype === Object.prototype;
  const rightPlain = rightPrototype === null || rightPrototype === Object.prototype;
  // structuredClone() is allowed to normalize null-prototype dictionaries into
  // ordinary objects. Treat both dictionary shapes as structurally equivalent,
  // while retaining constructor checks for dates, maps, typed arrays, etc.
  if (!(leftPlain && rightPlain) && left.constructor !== right.constructor) return false;
  if (left instanceof Date) return left.getTime() === right.getTime();
  if (left instanceof RegExp) return left.source === right.source && left.flags === right.flags;
  if (ArrayBuffer.isView(left)) {
    if (left.byteLength !== right.byteLength) return false;
    const a = new Uint8Array(left.buffer, left.byteOffset, left.byteLength);
    const b = new Uint8Array(right.buffer, right.byteOffset, right.byteLength);
    for (let index = 0; index < a.length; index++) if (a[index] !== b[index]) return false;
    return true;
  }
  if (left instanceof ArrayBuffer) return deepEqual(new Uint8Array(left), new Uint8Array(right), seen);

  let rights = seen.get(left);
  if (!rights) seen.set(left, rights = new WeakSet());
  else if (rights.has(right)) return true;
  rights.add(right);

  if (Array.isArray(left)) {
    if (left.length !== right.length) return false;
    for (let index = 0; index < left.length; index++) if (!deepEqual(left[index], right[index], seen)) return false;
    return true;
  }

  if (left instanceof Map) {
    if (left.size !== right.size) return false;
    for (const [key, value] of left) {
      if (!right.has(key) || !deepEqual(value, right.get(key), seen)) return false;
    }
    return true;
  }

  if (left instanceof Set) {
    if (left.size !== right.size) return false;
    for (const value of left) if (!right.has(value)) return false;
    return true;
  }

  const leftKeys = Object.keys(left).filter((key) => !BLOCKED_KEYS.has(key)).sort();
  const rightKeys = Object.keys(right).filter((key) => !BLOCKED_KEYS.has(key)).sort();
  if (leftKeys.length !== rightKeys.length) return false;
  for (let index = 0; index < leftKeys.length; index++) {
    const key = leftKeys[index];
    if (key !== rightKeys[index] || !deepEqual(left[key], right[key], seen)) return false;
  }
  return true;
}

/** Freeze plain configuration data without freezing injected functions, hosts or services. */
export function deepFreeze(value, seen = new WeakSet()) {
  if (!value || typeof value !== 'object' || (!Array.isArray(value) && !isPlainObject(value)) || seen.has(value)) return value;
  seen.add(value);
  for (const descriptor of Object.values(Object.getOwnPropertyDescriptors(value))) {
    if ('value' in descriptor) deepFreeze(descriptor.value, seen);
  }
  return Object.freeze(value);
}

export function safeObject(input = null) {
  const output = Object.create(null);
  if (!input || typeof input !== 'object') return output;
  for (const [key, value] of Object.entries(input)) {
    if (!BLOCKED_KEYS.has(key)) output[key] = value;
  }
  return output;
}

export function mergeSafe(...inputs) {
  const output = Object.create(null);
  for (const input of inputs) {
    if (!input || typeof input !== 'object') continue;
    for (const [key, value] of Object.entries(input)) {
      if (BLOCKED_KEYS.has(key)) continue;
      if (isPlainObject(value) && isPlainObject(output[key])) output[key] = mergeSafe(output[key], value);
      else if (isPlainObject(value)) output[key] = mergeSafe(value);
      else if (Array.isArray(value)) output[key] = value.slice();
      else output[key] = value;
    }
  }
  return output;
}

export function normalizeMethod(method = 'GET') {
  const value = String(method || 'GET').trim().toUpperCase();
  if (!/^[A-Z][A-Z0-9_-]{0,31}$/.test(value)) throw new TypeError(`Invalid route method '${method}'.`);
  return value;
}


function findRouteDelimiter(value, delimiter) {
  let parentheses = 0;
  let braces = 0;
  let escaped = false;
  for (let index = 0; index < String(value).length; index++) {
    const character = value[index];
    if (escaped) { escaped = false; continue; }
    if (character === '\\') { escaped = true; continue; }
    if (character === '(') parentheses++;
    else if (character === ')' && parentheses > 0) parentheses--;
    else if (character === '{') braces++;
    else if (character === '}' && braces > 0) braces--;
    else if (character === delimiter && parentheses === 0 && braces === 0) return index;
  }
  return -1;
}

function findRouteQueryIndex(value) {
  const text = String(value);
  let parentheses = 0;
  let braces = 0;
  let escaped = false;
  let segmentStart = 0;
  for (let index = 0; index < text.length; index++) {
    const character = text[index];
    if (escaped) { escaped = false; continue; }
    if (character === '\\') { escaped = true; continue; }
    if (character === '/') segmentStart = index + 1;
    if (character === '(') { parentheses++; continue; }
    if (character === ')' && parentheses > 0) { parentheses--; continue; }
    if (character === '{') { braces++; continue; }
    if (character === '}' && braces > 0) { braces--; continue; }
    if (character !== '?' || parentheses > 0 || braces > 0) continue;

    const segment = text.slice(segmentStart, index);
    // `:id?` is an optional route parameter. Any other `?` starts the URL
    // query string. Laravel-style `{id?}` is already protected by brace depth.
    if (/^:[A-Za-z_$][A-Za-z0-9_$-]*(?:\([^)]*\))?$/.test(segment)) continue;
    return index;
  }
  return -1;
}

function normalizeRouteSeparators(value) {
  let output = '';
  let constraintDepth = 0;
  let escaped = false;
  for (const character of String(value)) {
    if (escaped) {
      output += character;
      escaped = false;
      continue;
    }
    if (character === '\\') {
      if (constraintDepth > 0) {
        output += character;
        escaped = true;
      } else output += '/';
      continue;
    }
    if (character === '(') constraintDepth++;
    else if (character === ')' && constraintDepth > 0) constraintDepth--;
    output += character;
  }
  return output;
}

export function normalizePath(path = '/', options = {}) {
  let value = path instanceof URL ? path.pathname : String(path ?? '/').trim();
  if (!value) value = '/';
  if (options.allowUrl !== false && /^(?:https?:)?\/\//i.test(value)) {
    value = new URL(value, options.base || 'http://rawnode.local').pathname;
  }
  const hashIndex = findRouteDelimiter(value, '#');
  if (hashIndex >= 0) value = value.slice(0, hashIndex);
  const queryIndex = findRouteQueryIndex(value);
  if (queryIndex >= 0) value = value.slice(0, queryIndex);
  value = normalizeRouteSeparators(value).replace(/\/{2,}/g, '/');
  if (!value.startsWith('/')) value = `/${value}`;
  if (options.trailingSlash !== true && value.length > 1) value = value.replace(/\/+$/, '');
  if (byteLength(value) > (options.maxBytes || 16 * 1024)) throw new RangeError('Route path exceeds the configured byte limit.');
  return value || '/';
}

export function splitPath(path, options = {}) {
  const normalized = normalizePath(path, options);
  if (normalized === '/') return [];
  const segments = normalized.slice(1).split('/');
  if (segments.length > (options.maxDepth || 256)) throw new RangeError('Route path exceeds the configured segment depth.');
  return segments;
}

export function safeDecode(value, options = {}) {
  if (options.decode === false) return String(value);
  try { return decodeURIComponent(String(value)); }
  catch (error) {
    if (options.invalidEncoding === 'raw') return String(value);
    const wrapped = new URIError(`Invalid percent-encoding in route segment '${String(value)}'.`);
    wrapped.cause = error;
    wrapped.code = 'ROUTE_INVALID_ENCODING';
    throw wrapped;
  }
}

export function queryObject(searchParams) {
  const output = Object.create(null);
  const params = searchParams instanceof URLSearchParams ? searchParams : new URLSearchParams(searchParams || '');
  for (const [key, value] of params) {
    if (BLOCKED_KEYS.has(key)) continue;
    if (!(key in output)) output[key] = value;
    else output[key] = Array.isArray(output[key]) ? [...output[key], value] : [output[key], value];
  }
  return output;
}

export function appendQuery(path, query = null) {
  if (!query || typeof query !== 'object') return path;
  const params = new URLSearchParams();
  for (const [key, raw] of Object.entries(query)) {
    if (BLOCKED_KEYS.has(key)) continue;
    for (const value of Array.isArray(raw) ? raw : [raw]) {
      if (value != null) params.append(key, String(value));
    }
  }
  const text = params.toString();
  return text ? `${path}${path.includes('?') ? '&' : '?'}${text}` : path;
}

export function abortError(message = 'The operation was aborted.', reason = undefined) {
  const error = typeof DOMException === 'function'
    ? new DOMException(message, 'AbortError')
    : Object.assign(new Error(message), { name: 'AbortError' });
  if (reason !== undefined) {
    try { error.cause = reason; } catch {}
  }
  return error;
}

export function throwIfAborted(signal) {
  if (!signal?.aborted) return;
  throw signal.reason instanceof Error ? signal.reason : abortError('The operation was aborted.', signal.reason);
}

export function composeAbortSignals(signals = []) {
  const active = signals.filter(Boolean);
  if (!active.length) return { signal: undefined, dispose() {} };
  if (active.length === 1) return { signal: active[0], dispose() {} };
  const controller = new AbortController();
  const listeners = [];
  const abort = (signal) => {
    if (!controller.signal.aborted) controller.abort(signal.reason ?? abortError());
  };
  for (const signal of active) {
    if (signal.aborted) { abort(signal); break; }
    const listener = () => abort(signal);
    signal.addEventListener('abort', listener, { once: true });
    listeners.push([signal, listener]);
  }
  return {
    signal: controller.signal,
    dispose() {
      for (const [signal, listener] of listeners) signal.removeEventListener('abort', listener);
    },
  };
}

export async function withDeadline(operation, options = {}) {
  const timeoutMs = Number(options.timeoutMs) || 0;
  const local = new AbortController();
  const composed = composeAbortSignals([options.signal, local.signal]);
  let timer = null;
  if (timeoutMs > 0) {
    timer = setTimeout(() => {
      const error = new Error(options.message || `Operation timed out after ${timeoutMs}ms.`);
      error.name = 'TimeoutError';
      error.code = options.code || 'MVC_OPERATION_TIMEOUT';
      local.abort(error);
    }, timeoutMs);
    timer.unref?.();
  }
  try {
    throwIfAborted(composed.signal);
    const work = typeof operation === 'function' ? operation(composed.signal) : operation;
    if (!composed.signal) return await work;
    return await Promise.race([
      work,
      new Promise((_, reject) => composed.signal.addEventListener('abort', () => reject(
        composed.signal.reason instanceof Error ? composed.signal.reason : abortError()
      ), { once: true })),
    ]);
  } finally {
    if (timer) clearTimeout(timer);
    composed.dispose();
  }
}

export function onceAsync(fn) {
  let called = false;
  let result;
  return function onceAsyncWrapper(...args) {
    if (!called) {
      called = true;
      result = Promise.resolve().then(() => fn.apply(this, args));
    }
    return result;
  };
}

export class AsyncCleanupStack {
  constructor(options = {}) {
    this.name = options.name || 'cleanup';
    this.closed = false;
    this.stack = [];
  }

  defer(cleanup) {
    if (typeof cleanup !== 'function') return cleanup;
    if (this.closed) {
      void Promise.resolve().then(cleanup).catch(() => {});
      return cleanup;
    }
    let called = false;
    const wrapped = async (...args) => {
      if (called) return;
      called = true;
      return await cleanup(...args);
    };
    this.stack.push(wrapped);
    return wrapped;
  }

  use(resource) {
    if (resource == null) return resource;
    const cleanup = typeof resource === 'function'
      ? resource
      : resource[Symbol.asyncDispose]?.bind(resource)
        || resource[Symbol.dispose]?.bind(resource)
        || resource.close?.bind(resource)
        || resource.destroy?.bind(resource)
        || resource.dispose?.bind(resource)
        || resource.abort?.bind(resource);
    if (cleanup) this.defer(cleanup);
    return resource;
  }

  move() {
    const moved = new AsyncCleanupStack({ name: this.name });
    moved.stack = this.stack;
    this.stack = [];
    this.closed = true;
    return moved;
  }

  async dispose(reason = undefined, options = {}) {
    if (this.closed) return;
    this.closed = true;
    const errors = [];
    while (this.stack.length) {
      const cleanup = this.stack.pop();
      try { await cleanup(reason); }
      catch (error) {
        errors.push(error);
        options.onError?.(error);
      }
    }
    if (options.throwErrors === false || !errors.length) return;
    if (errors.length === 1) throw errors[0];
    throw new AggregateError(errors, `${this.name} failed to dispose cleanly.`);
  }
}

export class LruMap {
  constructor(maxItems = 1024) {
    this.maxItems = Math.max(1, Number(maxItems) || 1024);
    this.map = new Map();
  }
  get size() { return this.map.size; }
  has(key) { return this.map.has(key); }
  get(key) {
    if (!this.map.has(key)) return undefined;
    const value = this.map.get(key);
    this.map.delete(key);
    this.map.set(key, value);
    return value;
  }
  peek(key) { return this.map.get(key); }
  set(key, value) {
    if (this.map.has(key)) this.map.delete(key);
    this.map.set(key, value);
    while (this.map.size > this.maxItems) this.map.delete(this.map.keys().next().value);
    return this;
  }
  delete(key) { return this.map.delete(key); }
  clear() { this.map.clear(); }
  keys() { return this.map.keys(); }
  values() { return this.map.values(); }
  entries() { return this.map.entries(); }
  [Symbol.iterator]() { return this.map[Symbol.iterator](); }
}

export function normalizeViewName(input, options = {}) {
  let value = String(input ?? '').trim().replace(/\\/g, '/');
  if (!value) throw new TypeError('View name is required.');
  if (value.includes('\0')) throw new TypeError('View name contains a null byte.');
  value = value.replace(/\.(?:rnv|html?)$/i, '').replace(/\./g, '/').replace(/\/{2,}/g, '/').replace(/^\/+|\/+$/g, '');
  const segments = [];
  for (const segment of value.split('/')) {
    if (!segment || segment === '.') continue;
    if (segment === '..') {
      if (!segments.length) {
        if (options.strict !== false) throw new TypeError('View path escapes the configured view root.');
        continue;
      }
      segments.pop();
      continue;
    }
    if (!/^[A-Za-z0-9_@-]+$/.test(segment)) throw new TypeError(`Invalid view path segment '${segment}'.`);
    segments.push(segment);
  }
  if (!segments.length) throw new TypeError('View name resolves to an empty path.');
  return segments.join('/');
}

export function cooperativeYield(mode = 'microtask') {
  if (mode === 'raf' && typeof requestAnimationFrame === 'function') {
    return new Promise((resolve) => requestAnimationFrame(() => resolve()));
  }
  if (mode === 'idle' && typeof requestIdleCallback === 'function') {
    return new Promise((resolve) => requestIdleCallback(() => resolve(), { timeout: 50 }));
  }
  return Promise.resolve();
}
