
'use strict';

const BLOCKED_KEYS = new Set(['__proto__', 'prototype', 'constructor']);

export function isPlainObject(value) {
  if (value === null || typeof value !== 'object') return false;
  const proto = Object.getPrototypeOf(value);
  return proto === Object.prototype || proto === null;
}

export function deepMerge(base, ...sources) {
  const output = isPlainObject(base) ? { ...base } : {};
  for (const source of sources) {
    if (!isPlainObject(source)) continue;
    for (const [key, value] of Object.entries(source)) {
      if (BLOCKED_KEYS.has(key)) continue;
      if (isPlainObject(value) && isPlainObject(output[key])) output[key] = deepMerge(output[key], value);
      else if (isPlainObject(value)) output[key] = deepMerge({}, value);
      else if (Array.isArray(value)) output[key] = value.slice();
      else output[key] = value;
    }
  }
  return output;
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

export function cloneStructured(value) {
  if (typeof structuredClone === 'function') return structuredClone(value);
  return JSON.parse(JSON.stringify(value));
}

export function byteLength(value) {
  if (value == null) return 0;
  if (typeof value === 'string') {
    if (typeof TextEncoder !== 'undefined') return new TextEncoder().encode(value).byteLength;
    if (typeof Buffer !== 'undefined') return Buffer.byteLength(value);
    return value.length * 2;
  }
  if (value instanceof ArrayBuffer) return value.byteLength;
  if (ArrayBuffer.isView(value)) return value.byteLength;
  try { return byteLength(JSON.stringify(value)); } catch { return 0; }
}

export function now() {
  return globalThis.performance?.now?.() ?? Date.now();
}

let sequence = 0;
export function createId(prefix = 'rn') {
  sequence = (sequence + 1) >>> 0;
  const random = globalThis.crypto?.randomUUID?.() || `${Date.now().toString(36)}-${sequence.toString(36)}-${Math.random().toString(36).slice(2)}`;
  return `${prefix}:${random}`;
}

export function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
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
  const list = signals.filter(Boolean);
  if (!list.length) return { signal: undefined, dispose() {} };
  if (list.length === 1) return { signal: list[0], dispose() {} };
  const controller = new AbortController();
  const listeners = [];
  const abort = (signal) => {
    if (!controller.signal.aborted) controller.abort(signal.reason ?? abortError());
  };
  for (const signal of list) {
    if (signal.aborted) { abort(signal); break; }
    const listener = () => abort(signal);
    signal.addEventListener('abort', listener, { once: true });
    listeners.push([signal, listener]);
  }
  return {
    signal: controller.signal,
    dispose() { for (const [signal, listener] of listeners) signal.removeEventListener('abort', listener); },
  };
}

export function sleep(ms, { signal, unref = false } = {}) {
  throwIfAborted(signal);
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => { cleanup(); resolve(); }, Math.max(0, ms | 0));
    if (unref) timer.unref?.();
    const onAbort = () => { clearTimeout(timer); cleanup(); reject(signal.reason instanceof Error ? signal.reason : abortError()); };
    const cleanup = () => signal?.removeEventListener?.('abort', onAbort);
    signal?.addEventListener?.('abort', onAbort, { once: true });
  });
}

export async function withTimeout(promise, timeoutMs, options = {}) {
  if (!(timeoutMs > 0)) return promise;
  const controller = new AbortController();
  const combined = composeAbortSignals([options.signal, controller.signal]);
  const timer = setTimeout(() => controller.abort(new Error(options.message || `Operation timed out after ${timeoutMs}ms`)), timeoutMs);
  timer.unref?.();
  try {
    return await Promise.race([
      typeof promise === 'function' ? promise(combined.signal) : promise,
      new Promise((_, reject) => combined.signal.addEventListener('abort', () => reject(combined.signal.reason), { once: true })),
    ]);
  } finally {
    clearTimeout(timer);
    combined.dispose();
  }
}

export function normalizeUrl(input, base = undefined) {
  if (input instanceof URL) return input;
  const fallback = base || (typeof document !== 'undefined' ? document.baseURI : 'http://rawnode.local/');
  return new URL(String(input), fallback);
}

export function stableStringify(value) {
  const seen = new WeakSet();
  const visit = (input) => {
    if (!input || typeof input !== 'object') return input;
    if (seen.has(input)) return '[Circular]';
    seen.add(input);
    if (Array.isArray(input)) return input.map(visit);
    const output = {};
    for (const key of Object.keys(input).sort()) {
      if (!BLOCKED_KEYS.has(key)) output[key] = visit(input[key]);
    }
    return output;
  };
  return JSON.stringify(visit(value));
}

export function once(fn) {
  let called = false;
  let result;
  return function onceWrapper(...args) {
    if (!called) { called = true; result = fn.apply(this, args); }
    return result;
  };
}

export function toArray(value) {
  if (value == null) return [];
  return Array.isArray(value) ? value : [value];
}

export function escapeHtml(value) {
  return String(value ?? '').replace(/[&<>"']/g, (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[char]));
}

export function redact(value, keys = ['password', 'secret', 'token', 'authorization', 'cookie', 'apikey', 'api_key', 'api-key'], seen = new WeakSet()) {
  if (!value || typeof value !== 'object' || seen.has(value)) return value;
  seen.add(value);
  const output = Array.isArray(value) ? [] : {};
  for (const [key, item] of Object.entries(value)) {
    output[key] = keys.some((candidate) => key.toLowerCase().includes(candidate)) ? '[redacted]' : redact(item, keys, seen);
  }
  return output;
}

export { BLOCKED_KEYS };
