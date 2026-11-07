'use strict';

export const BLOCKED_PATH_SEGMENTS = Object.freeze(new Set(['__proto__', 'prototype', 'constructor']));

export function isPlainObject(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

export function boundedInteger(value, fallback, min = 0, max = Number.MAX_SAFE_INTEGER) {
  const number = Number(value);
  return Number.isSafeInteger(number) && number >= min && number <= max ? number : fallback;
}

export function estimateBytes(value) {
  if (value == null) return 0;
  if (typeof value === 'string') {
    try { return new TextEncoder().encode(value).byteLength; }
    catch { return value.length * 2; }
  }
  if (value instanceof ArrayBuffer) return value.byteLength;
  if (ArrayBuffer.isView(value)) return value.byteLength;
  if (typeof Blob !== 'undefined' && value instanceof Blob) return value.size;
  try { return estimateBytes(JSON.stringify(value)); }
  catch { return Number.POSITIVE_INFINITY; }
}

export function assertPayloadBytes(value, maxBytes, label = 'payload') {
  const bytes = estimateBytes(value);
  if (!Number.isFinite(bytes) || bytes > maxBytes) {
    throw Object.assign(new Error(`${label} exceeds the ${maxBytes}-byte limit.`), {
      code: 'LIVE_BROWSER_PAYLOAD_LIMIT',
      details: { label, bytes, maxBytes },
    });
  }
  return bytes;
}

export function normalizePath(path) {
  const parts = Array.isArray(path) ? path.map(String) : String(path || '').split('.');
  const normalized = parts.map((part) => part.trim()).filter(Boolean);
  if (!normalized.length) throw Object.assign(new Error('State path is required.'), { code: 'LIVE_BROWSER_PATH_REQUIRED' });
  for (const part of normalized) {
    if (BLOCKED_PATH_SEGMENTS.has(part)) {
      throw Object.assign(new Error(`Unsafe state path segment: ${part}`), { code: 'LIVE_BROWSER_PATH_UNSAFE' });
    }
  }
  return normalized;
}

export function getPath(target, path, fallback = undefined) {
  const parts = Array.isArray(path) ? path : normalizePath(path);
  let cursor = target;
  for (const part of parts) {
    if (cursor == null) return fallback;
    cursor = cursor[part];
  }
  return cursor === undefined ? fallback : cursor;
}

export function setPath(target, path, value, options = {}) {
  if (!target || typeof target !== 'object') throw new TypeError('State target must be an object.');
  const parts = normalizePath(path);
  let cursor = target;
  for (let index = 0; index < parts.length - 1; index++) {
    const part = parts[index];
    const current = cursor[part];
    if (!isPlainObject(current) && !Array.isArray(current)) {
      if (options.create === false) return false;
      cursor[part] = Object.create(null);
    }
    cursor = cursor[part];
  }
  cursor[parts.at(-1)] = value;
  return true;
}

export function deletePath(target, path) {
  const parts = normalizePath(path);
  let cursor = target;
  for (let index = 0; index < parts.length - 1; index++) {
    cursor = cursor?.[parts[index]];
    if (!cursor || typeof cursor !== 'object') return false;
  }
  return delete cursor[parts.at(-1)];
}

export function cloneBounded(value, options = {}, state = null) {
  const maxDepth = boundedInteger(options.maxDepth, 32, 1, 256);
  const maxKeys = boundedInteger(options.maxKeys, 10_000, 1, 1_000_000);
  const maxBytes = boundedInteger(options.maxBytes, 2 * 1024 * 1024, 1, 128 * 1024 * 1024);
  const tracker = state || { keys: 0, seen: new WeakSet() };

  function visit(input, depth) {
    if (depth > maxDepth) throw Object.assign(new Error('Object exceeds clone depth limit.'), { code: 'LIVE_BROWSER_DEPTH_LIMIT' });
    if (input == null || typeof input === 'string' || typeof input === 'boolean') return input;
    if (typeof input === 'number') return Number.isFinite(input) ? input : null;
    if (typeof input === 'bigint') return String(input);
    if (input instanceof Date) return input.toISOString();
    if (typeof input !== 'object') return undefined;
    if (tracker.seen.has(input)) throw Object.assign(new Error('Cyclic values are not supported.'), { code: 'LIVE_BROWSER_CYCLE' });
    tracker.seen.add(input);
    let output;
    if (Array.isArray(input)) {
      output = input.map((entry) => visit(entry, depth + 1));
    } else {
      output = Object.create(null);
      for (const [key, entry] of Object.entries(input)) {
        if (BLOCKED_PATH_SEGMENTS.has(key)) continue;
        tracker.keys++;
        if (tracker.keys > maxKeys) throw Object.assign(new Error('Object exceeds clone key limit.'), { code: 'LIVE_BROWSER_KEY_LIMIT' });
        const cloned = visit(entry, depth + 1);
        if (cloned !== undefined) output[key] = cloned;
      }
    }
    tracker.seen.delete(input);
    return output;
  }

  const result = visit(value, 0);
  assertPayloadBytes(result, maxBytes, 'cloned value');
  return result;
}

export function randomId(prefix = 'rn') {
  try { return `${prefix}:${crypto.randomUUID()}`; }
  catch {
    const entropy = Math.random().toString(36).slice(2);
    return `${prefix}:${Date.now().toString(36)}:${entropy}`;
  }
}

export function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

export function abortError(reason = 'Operation aborted.') {
  if (reason instanceof Error) return reason;
  return Object.assign(new Error(String(reason)), { name: 'AbortError', code: 'LIVE_BROWSER_ABORTED' });
}

export function throwIfAborted(signal) {
  if (signal?.aborted) throw abortError(signal.reason);
}

export function linkAbortSignals(signals = []) {
  const controller = new AbortController();
  const listeners = [];
  const abort = (signal) => {
    if (!controller.signal.aborted) controller.abort(signal?.reason || abortError());
  };
  for (const signal of signals.filter(Boolean)) {
    if (signal.aborted) { abort(signal); break; }
    const listener = () => abort(signal);
    signal.addEventListener('abort', listener, { once: true });
    listeners.push([signal, listener]);
  }
  return {
    signal: controller.signal,
    controller,
    close() { for (const [signal, listener] of listeners) signal.removeEventListener('abort', listener); },
  };
}

export async function withTimeout(task, timeoutMs, options = {}) {
  if (!(timeoutMs > 0)) return await task(options.signal);
  const controller = new AbortController();
  const linked = linkAbortSignals([options.signal, controller.signal]);
  const timer = setTimeout(() => controller.abort(Object.assign(new Error(options.message || 'Operation timed out.'), {
    code: options.code || 'LIVE_BROWSER_TIMEOUT',
  })), timeoutMs);
  try { return await task(linked.signal); }
  finally { clearTimeout(timer); linked.close(); }
}

export function scheduleTask(callback, mode = 'microtask') {
  if (mode === 'raf' && typeof requestAnimationFrame === 'function') {
    const id = requestAnimationFrame(callback);
    return () => cancelAnimationFrame?.(id);
  }
  if (mode === 'idle' && typeof requestIdleCallback === 'function') {
    const id = requestIdleCallback(callback, { timeout: 100 });
    return () => cancelIdleCallback?.(id);
  }
  let cancelled = false;
  queueMicrotask(() => { if (!cancelled) callback(); });
  return () => { cancelled = true; };
}

export function safeUrl(value, options = {}) {
  const base = options.base || globalThis.location?.href || 'http://localhost/';
  const url = new URL(String(value || ''), base);
  const allowed = new Set(options.protocols || ['http:', 'https:']);
  if (!allowed.has(url.protocol)) throw Object.assign(new Error(`URL protocol is not allowed: ${url.protocol}`), { code: 'LIVE_BROWSER_URL_PROTOCOL' });
  const expectedOrigin = options.origin || globalThis.location?.origin || new URL(base).origin;
  if (options.sameOrigin !== false && expectedOrigin && url.origin !== expectedOrigin) {
    throw Object.assign(new Error('Cross-origin URL is not allowed.'), { code: 'LIVE_BROWSER_URL_ORIGIN' });
  }
  return url;
}

export function ringBuffer(limit = 256) {
  const max = boundedInteger(limit, 256, 1, 100_000);
  const items = [];
  return Object.freeze({
    push(value) { items.push(value); if (items.length > max) items.splice(0, items.length - max); return value; },
    values() { return items.slice(); },
    clear() { items.length = 0; },
    get size() { return items.length; },
    get limit() { return max; },
  });
}
