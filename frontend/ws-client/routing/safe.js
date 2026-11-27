'use strict';

import {
  ClientWsRouteConfigurationError,
} from './errors/ClientWsRouteError.js';

export const BLOCKED_KEYS = new Set([
  '__proto__',
  'prototype',
  'constructor',
]);

const BYTE_UNITS = Object.freeze({
  b: 1,
  kb: 1024,
  kib: 1024,
  mb: 1024 ** 2,
  mib: 1024 ** 2,
  gb: 1024 ** 3,
  gib: 1024 ** 3,
});

export function isPlainObject(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return false;
  }

  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

export function flatten(value, output = []) {
  if (value == null || value === false) return output;

  const source = Array.isArray(value) ? value : [value];

  for (const item of source) {
    if (Array.isArray(item)) flatten(item, output);
    else if (item != null && item !== false) output.push(item);
  }

  return output;
}

export function normalizeName(value, options = {}) {
  const name = String(value || '').trim();
  const maximum = Number.isInteger(options.maxLength)
    ? options.maxLength
    : 256;

  if (!name || name.length > maximum || /[\0\r\n]/u.test(name)) {
    throw new ClientWsRouteConfigurationError(
      `Invalid ${options.label || 'name'}.`,
      {
        details: {
          maximum,
        },
      },
    );
  }

  return name;
}

export function normalizeNamespace(value = '/') {
  let namespace = String(value || '/').trim();

  if (!namespace.startsWith('/')) namespace = `/${namespace}`;
  namespace = namespace.replace(/\/{2,}/gu, '/');

  if (namespace.length > 1) {
    namespace = namespace.replace(/\/+$/gu, '');
  }

  if (namespace.length > 256 || /[\0\r\n?#]/u.test(namespace)) {
    throw new ClientWsRouteConfigurationError(
      `Invalid WebSocket namespace '${namespace}'.`,
      {
        namespace,
      },
    );
  }

  return namespace || '/';
}

export function resolveNamespace(parent, child) {
  const current = normalizeNamespace(parent || '/');
  const value = String(child || '/').trim();

  if (value.startsWith('/')) return normalizeNamespace(value);

  return normalizeNamespace(
    `${current === '/' ? '' : current}/${value}`,
  );
}

export function parseBytes(value, fallback = 0, options = {}) {
  const minimum = Number.isFinite(options.min) ? options.min : 0;
  const maximum = Number.isFinite(options.max)
    ? options.max
    : Number.MAX_SAFE_INTEGER;

  if (typeof value === 'number' && Number.isFinite(value)) {
    return clamp(Math.trunc(value), minimum, maximum);
  }

  if (value == null || value === '') return fallback;

  const match = /^(\d+(?:\.\d+)?)\s*(b|kb|kib|mb|mib|gb|gib)?$/iu.exec(
    String(value).trim(),
  );

  if (!match) return fallback;

  const amount = Number(match[1]);
  const unit = String(match[2] || 'b').toLowerCase();
  const multiplier = BYTE_UNITS[unit] || 1;

  return clamp(
    Math.trunc(amount * multiplier),
    minimum,
    maximum,
  );
}

export function estimateBytes(value) {
  if (value == null) return 0;

  if (typeof value === 'string') return utf8Bytes(value);

  if (typeof Blob !== 'undefined' && value instanceof Blob) {
    return value.size;
  }

  if (value instanceof ArrayBuffer) return value.byteLength;
  if (ArrayBuffer.isView(value)) return value.byteLength;

  try {
    return utf8Bytes(
      JSON.stringify(value, (_key, item) => (
        typeof item === 'bigint' ? item.toString() : item
      )),
    );
  } catch {
    return Number.MAX_SAFE_INTEGER;
  }
}

export function safeClone(value, options = {}, seen = new WeakMap(), depth = 0) {
  const maximumDepth = Number.isInteger(options.maxDepth)
    ? options.maxDepth
    : 16;
  const maximumKeys = Number.isInteger(options.maxKeys)
    ? options.maxKeys
    : 2_048;

  if (depth > maximumDepth) return '[MaxDepth]';

  if (
    value == null ||
    typeof value === 'string' ||
    typeof value === 'number' ||
    typeof value === 'boolean'
  ) {
    return value;
  }

  if (typeof value === 'bigint') return `${value}n`;
  if (typeof value === 'function' || typeof value === 'symbol') return undefined;
  if (value instanceof Date) return value.toISOString();
  if (value instanceof RegExp) {
    return {
      type: 'regexp',
      source: value.source,
      flags: value.flags,
    };
  }
  if (value instanceof Error) return safeError(value, options.production === true);
  if (value instanceof ArrayBuffer) return { type: 'bytes', length: value.byteLength };
  if (ArrayBuffer.isView(value)) return { type: 'bytes', length: value.byteLength };
  if (typeof Blob !== 'undefined' && value instanceof Blob) {
    return {
      type: 'blob',
      length: value.size,
      contentType: value.type || null,
    };
  }

  if (seen.has(value)) return '[Circular]';
  seen.set(value, true);

  if (Array.isArray(value)) {
    return value
      .slice(0, maximumKeys)
      .map((item) => safeClone(item, options, seen, depth + 1));
  }

  if (!isPlainObject(value)) {
    return `[${value.constructor?.name || 'Object'}]`;
  }

  const output = Object.create(null);
  let count = 0;

  for (const [key, item] of Object.entries(value)) {
    if (BLOCKED_KEYS.has(key) || count++ >= maximumKeys) continue;
    const cloned = safeClone(item, options, seen, depth + 1);
    if (cloned !== undefined) output[key] = cloned;
  }

  return output;
}

export function safeError(error, production = true) {
  if (!error) return null;

  const output = {
    name: error.name || 'Error',
    code: error.code || 'CLIENT_WS_ROUTE_ERROR',
    message: error.expose || !production
      ? String(error.message || error)
      : 'WebSocket route failed.',
  };

  if (!production && error.stack) output.stack = String(error.stack);
  if (error.details) output.details = safeClone(error.details, { production });

  return output;
}

export function stableStringify(value) {
  return JSON.stringify(sortValue(value));
}

export function freezeClone(value) {
  return deepFreeze(safeClone(value));
}

export function deepFreeze(value, seen = new WeakSet()) {
  if (!value || typeof value !== 'object' || seen.has(value)) return value;
  seen.add(value);

  for (const child of Object.values(value)) deepFreeze(child, seen);
  return Object.freeze(value);
}

export function nextMicrotask(callback) {
  Promise.resolve()
    .then(callback)
    .catch(() => {});
}

function utf8Bytes(value) {
  if (typeof TextEncoder !== 'undefined') {
    return new TextEncoder().encode(String(value)).byteLength;
  }

  try {
    return unescape(encodeURIComponent(String(value))).length;
  } catch {
    return String(value).length * 2;
  }
}

function sortValue(value) {
  if (Array.isArray(value)) return value.map(sortValue);
  if (!isPlainObject(value)) return value;

  const output = Object.create(null);
  for (const key of Object.keys(value).sort()) {
    output[key] = sortValue(value[key]);
  }

  return output;
}

function clamp(value, minimum, maximum) {
  return Math.max(minimum, Math.min(maximum, value));
}
