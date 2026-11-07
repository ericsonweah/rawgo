'use strict';

export const BLOCKED_KEYS = Object.freeze(new Set(['__proto__', 'prototype', 'constructor']));

export function isPlainObject(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

export function utf8Bytes(value) {
  const text = String(value ?? '');
  if (typeof TextEncoder === 'function') return new TextEncoder().encode(text).byteLength;
  return unescape(encodeURIComponent(text)).length;
}

export function deepFreeze(value, seen = new WeakSet()) {
  if (!value || typeof value !== 'object' || seen.has(value)) return value;
  seen.add(value);
  for (const child of Object.values(value)) deepFreeze(child, seen);
  return Object.freeze(value);
}

export function stableValue(value) {
  if (Array.isArray(value)) return value.map(stableValue);
  if (!isPlainObject(value)) return value;
  return Object.fromEntries(Object.keys(value).sort().map((key) => [key, stableValue(value[key])]));
}

export function stableStringify(value) { return JSON.stringify(stableValue(value)); }

export function clonePublicValue(value, options = {}, state = null) {
  const limits = {
    maxDepth: options.maxDepth || 24,
    maxKeys: options.maxKeys || 4_096,
    maxArrayItems: options.maxArrayItems || 20_000,
    maxStringBytes: options.maxStringBytes || 128 * 1024,
  };
  const runtime = state || { depth: 0, keys: 0, seen: new WeakSet() };
  if (value == null || typeof value === 'boolean' || typeof value === 'number') return Number.isFinite(value) || value == null || typeof value !== 'number' ? value : null;
  if (typeof value === 'string') {
    if (utf8Bytes(value) > limits.maxStringBytes) throw Object.assign(new RangeError('Public state string limit exceeded.'), { code: 'UNIVERSAL_VIEW_STATE_STRING_LIMIT' });
    return value;
  }
  if (typeof value !== 'object') throw Object.assign(new TypeError(`Unsupported public state type: ${typeof value}.`), { code: 'UNIVERSAL_VIEW_STATE_TYPE' });
  if (runtime.seen.has(value)) throw Object.assign(new TypeError('Cyclic public state is not supported.'), { code: 'UNIVERSAL_VIEW_STATE_CYCLE' });
  if (runtime.depth >= limits.maxDepth) throw Object.assign(new RangeError('Public state depth limit exceeded.'), { code: 'UNIVERSAL_VIEW_STATE_DEPTH_LIMIT' });
  runtime.seen.add(value);
  runtime.depth++;
  try {
    if (Array.isArray(value)) {
      if (value.length > limits.maxArrayItems) throw Object.assign(new RangeError('Public state array limit exceeded.'), { code: 'UNIVERSAL_VIEW_STATE_ARRAY_LIMIT' });
      return value.map((item) => clonePublicValue(item, limits, runtime));
    }
    if (!isPlainObject(value)) throw Object.assign(new TypeError('Public state must contain plain objects.'), { code: 'UNIVERSAL_VIEW_STATE_OBJECT_TYPE' });
    const output = Object.create(null);
    for (const [key, child] of Object.entries(value)) {
      if (BLOCKED_KEYS.has(key)) throw Object.assign(new TypeError(`Unsafe public state key: ${key}.`), { code: 'UNIVERSAL_VIEW_STATE_KEY' });
      runtime.keys++;
      if (runtime.keys > limits.maxKeys) throw Object.assign(new RangeError('Public state key limit exceeded.'), { code: 'UNIVERSAL_VIEW_STATE_KEY_LIMIT' });
      output[key] = clonePublicValue(child, limits, runtime);
    }
    return output;
  } finally {
    runtime.depth--;
    runtime.seen.delete(value);
  }
}

export function parseBoundedJson(text, options = {}) {
  const source = String(text ?? '');
  if (utf8Bytes(source) > (options.maxBytes || 256 * 1024)) throw Object.assign(new RangeError('JSON payload exceeds the configured byte limit.'), { code: 'UNIVERSAL_VIEW_JSON_BYTES' });
  return clonePublicValue(JSON.parse(source || '{}'), options);
}

export async function sha256(value) {
  const bytes = typeof value === 'string' ? new TextEncoder().encode(value) : value;
  if (!globalThis.crypto?.subtle) return null;
  const digest = await globalThis.crypto.subtle.digest('SHA-256', bytes);
  return Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, '0')).join('');
}

export function timeoutPromise(promise, milliseconds, options = {}) {
  const timeout = Number(milliseconds) || 0;
  if (timeout <= 0) return Promise.resolve(promise);
  return new Promise((resolve, reject) => {
    let settled = false;
    const timer = setTimeout(() => {
      if (settled) return;
      settled = true;
      options.controller?.abort?.(Object.assign(new Error(options.message || 'Operation timed out.'), { code: options.code || 'UNIVERSAL_VIEW_TIMEOUT' }));
      reject(Object.assign(new Error(options.message || 'Operation timed out.'), { code: options.code || 'UNIVERSAL_VIEW_TIMEOUT' }));
    }, timeout);
    Promise.resolve(promise).then(
      (value) => { if (settled) return; settled = true; clearTimeout(timer); resolve(value); },
      (error) => { if (settled) return; settled = true; clearTimeout(timer); reject(error); },
    );
  });
}

export function emit(target, name, detail = {}) {
  try {
    target?.dispatchEvent?.(new CustomEvent(name, { detail }));
    if (target !== globalThis.document) globalThis.document?.dispatchEvent?.(new CustomEvent(name, { detail }));
  } catch {}
}

export function randomId(prefix = 'rnuv') {
  try { return `${prefix}-${crypto.randomUUID()}`; }
  catch { return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`; }
}
