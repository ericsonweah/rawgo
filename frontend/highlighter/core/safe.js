'use strict';

import { HighlightAbortedError, HighlighterConfigurationError } from './errors.js';

const BLOCKED_KEYS = new Set(['__proto__', 'prototype', 'constructor']);
const TEXT_ENCODER = typeof TextEncoder === 'function' ? new TextEncoder() : null;

export function isPlainObject(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

export function deepFreeze(value, seen = new WeakSet()) {
  if (!value || typeof value !== 'object' || seen.has(value)) return value;
  seen.add(value);
  for (const key of Reflect.ownKeys(value)) deepFreeze(value[key], seen);
  return Object.freeze(value);
}

export function safeMerge(...inputs) {
  const output = Object.create(null);
  for (const input of inputs) mergeInto(output, input);
  return output;
}

function mergeInto(target, input) {
  if (!isPlainObject(input)) return target;
  for (const [key, value] of Object.entries(input)) {
    if (BLOCKED_KEYS.has(key)) continue;
    if (isPlainObject(value)) {
      const base = isPlainObject(target[key]) ? target[key] : Object.create(null);
      target[key] = mergeInto(base, value);
    } else if (Array.isArray(value)) {
      target[key] = value.map((item) => isPlainObject(item) ? mergeInto(Object.create(null), item) : item);
    } else target[key] = value;
  }
  return target;
}

export function boundedInteger(value, fallback, minimum = 0, maximum = Number.MAX_SAFE_INTEGER, name = 'value') {
  const number = Number(value);
  if (value == null || value === '') return fallback;
  if (!Number.isSafeInteger(number) || number < minimum || number > maximum) {
    throw new HighlighterConfigurationError(`${name} must be a safe integer between ${minimum} and ${maximum}.`, {
      details: { name, value, minimum, maximum },
    });
  }
  return number;
}

export function positiveInteger(value, fallback, maximum = Number.MAX_SAFE_INTEGER, name = 'value') {
  return boundedInteger(value, fallback, 1, maximum, name);
}

export function byteLength(value) {
  const text = String(value ?? '');
  if (TEXT_ENCODER) return TEXT_ENCODER.encode(text).byteLength;
  // UTF-8 byte count fallback without Node Buffer.
  let bytes = 0;
  for (let index = 0; index < text.length; index++) {
    const code = text.charCodeAt(index);
    if (code < 0x80) bytes++;
    else if (code < 0x800) bytes += 2;
    else if (code >= 0xD800 && code <= 0xDBFF && index + 1 < text.length) { bytes += 4; index++; }
    else bytes += 3;
  }
  return bytes;
}

export function escapeHtml(value) {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#039;');
}

export function escapeAttribute(value) {
  return escapeHtml(value).replace(/`/g, '&#096;');
}

/** Decode the HTML entities used by legacy hand-authored <docs-code> blocks without creating a DOM parsing sink. */
export function decodeHtmlEntities(value) {
  return String(value ?? '')
    .replace(/&#x([0-9a-f]+);/gi, (_match, code) => safeCodePoint(parseInt(code, 16)))
    .replace(/&#([0-9]+);/g, (_match, code) => safeCodePoint(parseInt(code, 10)))
    .replace(/&(amp|lt|gt|quot|apos|nbsp);/gi, (_match, name) => ({ amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: '\u00a0' })[String(name).toLowerCase()]);
}

function safeCodePoint(value) {
  if (!Number.isSafeInteger(value) || value < 0 || value > 0x10ffff || (value >= 0xd800 && value <= 0xdfff)) return '\ufffd';
  try { return String.fromCodePoint(value); } catch { return '\ufffd'; }
}

export function fnv1a32(value) {
  const text = String(value ?? '');
  let hash = 2166136261;
  for (let index = 0; index < text.length; index++) {
    hash ^= text.charCodeAt(index);
    hash = Math.imul(hash, 16777619);
  }
  return (hash >>> 0).toString(36);
}

export function fnv1a64(value) {
  const text = String(value ?? '');
  let hash = 0xcbf29ce484222325n;
  const prime = 0x100000001b3n;
  for (let index = 0; index < text.length; index++) {
    const code = text.charCodeAt(index);
    hash ^= BigInt(code & 0xff);
    hash = BigInt.asUintN(64, hash * prime);
    hash ^= BigInt(code >>> 8);
    hash = BigInt.asUintN(64, hash * prime);
  }
  return hash.toString(36);
}

export function stableStringify(value) {
  return JSON.stringify(stableValue(value));
}

function stableValue(value, seen = new WeakSet()) {
  if (value == null || typeof value !== 'object') {
    if (typeof value === 'bigint') return `${value}n`;
    return value;
  }
  if (seen.has(value)) return '[Circular]';
  seen.add(value);
  if (Array.isArray(value)) return value.map((entry) => stableValue(entry, seen));
  const output = Object.create(null);
  for (const key of Object.keys(value).sort()) {
    if (BLOCKED_KEYS.has(key)) continue;
    output[key] = stableValue(value[key], seen);
  }
  return output;
}

export function normalizeIdentifier(value, fallback = '') {
  const normalized = String(value ?? '').trim().toLowerCase();
  if (!normalized) return fallback;
  if (!/^[a-z0-9][a-z0-9._:+/-]*$/i.test(normalized)) return fallback;
  return normalized;
}

const CSS_DENY = /(?:<\/style|<style|url\s*\(|expression\s*\(|@import|javascript\s*:|data\s*:|\/\*|\*\/|[{}<>;\\])/i;

export function sanitizeCssValue(value, fallback = '', options = {}) {
  const input = String(value ?? '').trim();
  if (!input) return String(fallback ?? '');
  if (input.length > (options.maxLength || 1024) || CSS_DENY.test(input) || /[\u0000-\u001f\u007f]/.test(input)) {
    return String(fallback ?? '');
  }
  return input;
}

export function sanitizeColor(value, fallback = '') {
  const input = sanitizeCssValue(value, fallback, { maxLength: 512 });
  if (!input) return input;
  // Built-in themes use hex, rgb/a, hsl/a, CSS variables, named colors, and transparent.
  if (/^(?:#[0-9a-f]{3,8}|(?:rgb|rgba|hsl|hsla)\([0-9a-z.%+\-/,\s]+\)|var\(--[a-z0-9_-]+(?:\s*,\s*[^{};<>]+)?\)|transparent|currentcolor|inherit|initial|unset)$/i.test(input)) return input;
  return String(fallback ?? '');
}

export function sanitizeFontFamily(value, fallback = "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace") {
  const input = sanitizeCssValue(value, fallback, { maxLength: 512 });
  if (!input) return fallback;
  return /^[a-z0-9\s,'"._-]+$/i.test(input) ? input : fallback;
}

export function assertNotAborted(signal, message) {
  if (!signal?.aborted) return;
  if (signal.reason instanceof Error) throw signal.reason;
  throw new HighlightAbortedError(message || 'Code highlighting was aborted.', { details: { reason: signal.reason ?? null } });
}

export function now() {
  return globalThis.performance?.now?.() ?? Date.now();
}

export function scheduleTask(mode = 'macrotask') {
  if (mode === 'idle' && typeof globalThis.requestIdleCallback === 'function') {
    return new Promise((resolve) => globalThis.requestIdleCallback(() => resolve(), { timeout: 50 }));
  }
  if (mode === 'animation-frame' && typeof globalThis.requestAnimationFrame === 'function') {
    return new Promise((resolve) => globalThis.requestAnimationFrame(() => resolve()));
  }
  return new Promise((resolve) => setTimeout(resolve, 0));
}

export function normalizeNewlines(value) {
  return String(value ?? '').replace(/\r\n?/g, '\n');
}

export function countLines(value) {
  const text = String(value ?? '');
  let lines = 1;
  for (let index = 0; index < text.length; index++) if (text.charCodeAt(index) === 10) lines++;
  return lines;
}
