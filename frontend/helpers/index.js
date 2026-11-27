'use strict';

/** RawNode Helper Fabric — reviewed browser/worker-safe subset. Zero dependencies. */
const BLOCKED_KEYS = new Set(['__proto__', 'prototype', 'constructor']);
const DURATION = Object.freeze({ ms: 1, s: 1_000, m: 60_000, h: 3_600_000, d: 86_400_000, w: 604_800_000 });
const BYTES = Object.freeze({ b: 1, kb: 1_000, mb: 1_000_000, gb: 1_000_000_000, tb: 1_000_000_000_000, kib: 1_024, mib: 1_048_576, gib: 1_073_741_824, tib: 1_099_511_627_776 });

export function value(input, ...args) { return typeof input === 'function' ? input(...args) : input; }
export function tap(input, callback) { callback?.(input); return input; }
export function blank(input) {
  if (input == null) return true;
  if (typeof input === 'string') return input.trim().length === 0;
  if (Array.isArray(input) || input instanceof Map || input instanceof Set) return input.size === 0 || input.length === 0;
  if (isPlainObject(input)) return Object.keys(input).length === 0;
  return false;
}
export function filled(input) { return !blank(input); }
export function optional(input, callback = null, fallback = null) { return input == null ? value(fallback) : callback ? callback(input) : input; }
export function rescue(callback, fallback = null, report = null) { try { return callback(); } catch (error) { report?.(error); return value(fallback, error); } }

export function parseDataPath(path, options = {}) {
  if (Array.isArray(path)) return path.map(assertSafeKey);
  const source = String(path ?? '');
  if (source.length > (options.maxPathLength || 4_096)) throw range('HELPER_PATH_LENGTH', 'Data path is too long.');
  const parts = source === '' ? [] : source.split('.');
  if (parts.length > (options.maxDepth || 64)) throw range('HELPER_PATH_DEPTH', 'Data path is too deep.');
  return parts.map(assertSafeKey);
}
export function dataGet(target, path, fallback = undefined, options = {}) {
  const parts = parseDataPath(path, options); let cursor = target;
  for (const part of parts) {
    if (cursor == null || !Object.prototype.hasOwnProperty.call(Object(cursor), part)) return value(fallback);
    cursor = cursor[part];
  }
  return cursor === undefined ? value(fallback) : cursor;
}
export function dataHas(target, path, options = {}) {
  const sentinel = Symbol('missing'); return dataGet(target, path, sentinel, options) !== sentinel;
}
export function dataSet(target, path, input, options = {}) {
  if (!target || typeof target !== 'object') throw new TypeError('dataSet() target must be an object.');
  const parts = parseDataPath(path, options);
  if (!parts.length) return input;
  let cursor = target;
  for (let index = 0; index < parts.length - 1; index++) {
    const part = parts[index];
    const owns = Object.prototype.hasOwnProperty.call(cursor, part);
    const current = owns ? cursor[part] : undefined;
    if (!isPlainObject(current) && !Array.isArray(current)) cursor[part] = Object.create(null);
    cursor = cursor[part];
  }
  cursor[parts.at(-1)] = input;
  return target;
}
export function dataForget(target, path, options = {}) {
  const parts = parseDataPath(path, options);
  if (!parts.length || !target || typeof target !== 'object') return false;
  let cursor = target;
  for (let index = 0; index < parts.length - 1; index++) {
    const part = parts[index];
    if (!Object.prototype.hasOwnProperty.call(cursor, part)) return false;
    cursor = cursor[part];
    if (!cursor || typeof cursor !== 'object') return false;
  }
  const final = parts.at(-1);
  return Object.prototype.hasOwnProperty.call(cursor, final) ? delete cursor[final] : false;
}
export function deepMerge(...inputs) {
  const output = Object.create(null);
  for (const input of inputs) mergeInto(output, input, 0, 64);
  return output;
}
export function cloneData(input) { return cloneValue(input, new WeakMap(), 0, 64); }
export function stableStringify(input, space = 0) { return JSON.stringify(stableValue(input, new WeakSet(), 0, 64), null, space); }

export function arrayWrap(input) { return input == null ? [] : Array.isArray(input) ? input : [input]; }
export function arrayFirst(values, callback = null, fallback = null) { for (const item of values || []) if (!callback || callback(item)) return item; return value(fallback); }
export function arrayLast(values, callback = null, fallback = null) { const list = Array.isArray(values) ? values : [...(values || [])]; for (let index = list.length - 1; index >= 0; index--) if (!callback || callback(list[index])) return list[index]; return value(fallback); }
export function unique(values, selector = (item) => item) { const seen = new Set(); const output = []; for (const item of values || []) { const key = selector(item); if (!seen.has(key)) { seen.add(key); output.push(item); } } return output; }
export function groupBy(values, selector) { const output = new Map(); for (const item of values || []) { const key = selector(item); const list = output.get(key) || []; list.push(item); output.set(key, list); } return output; }
export function keyBy(values, selector) { return new Map([...(values || [])].map((item) => [selector(item), item])); }
export function chunk(values, size = 1) { const list = Array.isArray(values) ? values : [...(values || [])]; const length = Math.max(1, Math.trunc(Number(size) || 1)); const output = []; for (let index = 0; index < list.length; index += length) output.push(list.slice(index, index + length)); return output; }
export function flatten(values, depth = Infinity) { return arrayWrap(values).flat(depth); }

export function words(input) { return String(input ?? '').trim().replace(/([a-z0-9])([A-Z])/g, '$1 $2').split(/[^\p{L}\p{N}]+/u).filter(Boolean); }
export function slug(input, separator = '-') { return words(input).join(separator).toLocaleLowerCase(); }
export function camel(input) { const parts = words(input); return (parts.shift()?.toLocaleLowerCase() || '') + parts.map(capitalize).join(''); }
export function snake(input) { return words(input).map((part) => part.toLocaleLowerCase()).join('_'); }
export function kebab(input) { return slug(input, '-'); }
export function studly(input) { return words(input).map(capitalize).join(''); }
export function headline(input) { return words(input).map(capitalize).join(' '); }
export function limit(input, max = 100, suffix = '…') { const source = String(input ?? ''); const length = Math.max(0, Math.trunc(Number(max) || 0)); return [...source].length <= length ? source : `${[...source].slice(0, length).join('')}${suffix}`; }
export function mask(input, character = '*', start = 0, length = null) { const values = [...String(input ?? '')]; const offset = Math.trunc(Number(start) || 0); const begin = offset < 0 ? Math.max(0, values.length + offset) : Math.min(values.length, offset); const count = length == null ? values.length - begin : Math.max(0, Math.min(values.length - begin, Math.trunc(Number(length) || 0))); const symbol = [...String(character || '*')][0] || '*'; values.splice(begin, count, ...Array(count).fill(symbol)); return values.join(''); }
export function randomString(length = 32, alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789') {
  const count = Math.max(0, Math.min(1_000_000, Math.trunc(Number(length) || 0)));
  const symbols = [...String(alphabet)];
  if (!symbols.length) throw new TypeError('randomString() alphabet cannot be empty.');
  const crypto = globalThis.crypto;
  if (!crypto || typeof crypto.getRandomValues !== 'function') {
    throw Object.assign(new Error('Secure random generation is unavailable in this runtime.'), {
      code: 'HELPER_SECURE_RANDOM_UNAVAILABLE',
    });
  }
  const domain = 0x1_0000_0000;
  const ceiling = Math.floor(domain / symbols.length) * symbols.length;
  const buffer = new Uint32Array(Math.min(Math.max(1, count), 256));
  const output = [];
  while (output.length < count) {
    crypto.getRandomValues(buffer);
    for (const number of buffer) {
      if (number >= ceiling) continue;
      output.push(symbols[number % symbols.length]);
      if (output.length === count) break;
    }
  }
  return output.join('');
}

export function clamp(input, minimum, maximum) { const number = Number(input); return Math.min(Number(maximum), Math.max(Number(minimum), number)); }
export function between(input, minimum, maximum, inclusive = true) { const number = Number(input); return inclusive ? number >= minimum && number <= maximum : number > minimum && number < maximum; }
export function normalizeNumber(input, fallback = 0) { const number = Number(input); return Number.isFinite(number) ? number : fallback; }
export function percentage(value, total, precision = 2) { return total ? Number(((Number(value) / Number(total)) * 100).toFixed(precision)) : 0; }
export function now() { return new Date(); }
export function unix(input = Date.now()) { return Math.floor(new Date(input).getTime() / 1_000); }
export function isExpired(input, at = Date.now()) { return new Date(input).getTime() <= new Date(at).getTime(); }

export class Duration {
  constructor(milliseconds = 0) { this.milliseconds = Math.max(0, Math.trunc(Number(milliseconds) || 0)); Object.freeze(this); }
  get seconds() { return this.milliseconds / 1_000; }
  get minutes() { return this.milliseconds / 60_000; }
  add(input) { return new Duration(this.milliseconds + parseDurationMs(input)); }
  subtract(input) { return new Duration(Math.max(0, this.milliseconds - parseDurationMs(input))); }
  valueOf() { return this.milliseconds; }
  toJSON() { return this.milliseconds; }
  toString() { return formatDuration(this.milliseconds); }
}
export function parseDurationMs(input, fallback = 0) {
  if (input instanceof Duration) return input.milliseconds;
  if (typeof input === 'number' && Number.isFinite(input)) return Math.max(0, Math.trunc(input));
  const match = String(input ?? '').trim().match(/^(\d+(?:\.\d+)?)\s*(ms|s|m|h|d|w)?$/i);
  return match ? Math.max(0, Math.trunc(Number(match[1]) * DURATION[(match[2] || 'ms').toLowerCase()])) : fallback;
}
export function duration(input, fallback = 0) { return new Duration(parseDurationMs(input, fallback)); }
export function formatDuration(milliseconds) { const ms = Math.max(0, Number(milliseconds) || 0); for (const [unit, multiplier] of [['w', DURATION.w], ['d', DURATION.d], ['h', DURATION.h], ['m', DURATION.m], ['s', DURATION.s]]) if (ms >= multiplier && ms % multiplier === 0) return `${ms / multiplier}${unit}`; return `${ms}ms`; }

export class ByteSize {
  constructor(value = 0) { this.bytes = Math.max(0, Math.trunc(Number(value) || 0)); Object.freeze(this); }
  valueOf() { return this.bytes; }
  toJSON() { return this.bytes; }
  toString() { return this.format(); }
  format(options = {}) { return formatBytes(this.bytes, options); }
}
export function parseBytes(input, fallback = 0) {
  if (input instanceof ByteSize) return input.bytes;
  if (typeof input === 'number' && Number.isFinite(input)) return Math.max(0, Math.trunc(input));
  const match = String(input ?? '').trim().match(/^(\d+(?:\.\d+)?)\s*(b|kb|mb|gb|tb|kib|mib|gib|tib)?$/i);
  return match ? Math.max(0, Math.trunc(Number(match[1]) * BYTES[(match[2] || 'b').toLowerCase()])) : fallback;
}
export function bytes(input, fallback = 0) { return new ByteSize(parseBytes(input, fallback)); }
export function formatBytes(input, options = {}) { const value = Math.max(0, Number(input) || 0); const units = options.binary === false ? [['TB', BYTES.tb], ['GB', BYTES.gb], ['MB', BYTES.mb], ['KB', BYTES.kb]] : [['TiB', BYTES.tib], ['GiB', BYTES.gib], ['MiB', BYTES.mib], ['KiB', BYTES.kib]]; for (const [unit, multiplier] of units) if (value >= multiplier) return `${(value / multiplier).toFixed(options.precision ?? 2).replace(/\.0+$|(?<=\.[0-9]*?)0+$/g, '')} ${unit}`; return `${value} B`; }

export function normalizePath(input = '/') { const source = String(input || '/'); const [path, suffix = ''] = source.split(/(?=[?#])/, 2); const normalized = `/${path}`.replace(/\/{2,}/g, '/').replace(/\/$/, '') || '/'; return `${normalized}${suffix}`; }
export function urlJoin(...parts) { const values = parts.flat().filter((item) => item != null && item !== '').map(String); if (!values.length) return ''; const first = values.shift(); return [first.replace(/\/+$/, ''), ...values.map((item) => item.replace(/^\/+|\/+$/g, ''))].filter(Boolean).join('/'); }
export function withQuery(input, query = {}) { const base = typeof location !== 'undefined' ? location.href : 'http://rawnode.invalid/'; const url = new URL(String(input), base); for (const [key, item] of Object.entries(query || {})) { if (item == null) url.searchParams.delete(key); else if (Array.isArray(item)) { url.searchParams.delete(key); for (const value of item) url.searchParams.append(key, value); } else url.searchParams.set(key, item); } return /^[a-z][a-z0-9+.-]*:/i.test(String(input)) ? url.href : `${url.pathname}${url.search}${url.hash}`; }

export class Stringable {
  constructor(input = '') { this.value = String(input ?? ''); Object.freeze(this); }
  slug(separator = '-') { return new Stringable(slug(this.value, separator)); }
  camel() { return new Stringable(camel(this.value)); }
  snake() { return new Stringable(snake(this.value)); }
  kebab() { return new Stringable(kebab(this.value)); }
  studly() { return new Stringable(studly(this.value)); }
  headline() { return new Stringable(headline(this.value)); }
  limit(max, suffix = '…') { return new Stringable(limit(this.value, max, suffix)); }
  append(...values) { return new Stringable(this.value + values.join('')); }
  prepend(...values) { return new Stringable(values.join('') + this.value); }
  lower() { return new Stringable(this.value.toLocaleLowerCase()); }
  upper() { return new Stringable(this.value.toLocaleUpperCase()); }
  when(condition, callback) { if (!condition) return this; const result = callback(this); return result instanceof Stringable ? result : new Stringable(result); }
  toString() { return this.value; }
  valueOf() { return this.value; }
  toJSON() { return this.value; }
}
export function str(input = '') { return new Stringable(input); }

export class Sequence {
  constructor(factory) { this.factory = typeof factory === 'function' ? factory : function* () { yield* factory || []; }; Object.freeze(this); }
  static from(input) { return input instanceof Sequence ? input : new Sequence(function* () { yield* input || []; }); }
  map(callback) { const source = this; return new Sequence(function* () { let index = 0; for (const item of source) yield callback(item, index++); }); }
  filter(callback) { const source = this; return new Sequence(function* () { let index = 0; for (const item of source) if (callback(item, index++)) yield item; }); }
  take(count) { const source = this; const limit = Math.max(0, Math.trunc(Number(count) || 0)); return new Sequence(function* () { let index = 0; for (const item of source) { if (index++ >= limit) return; yield item; } }); }
  chunk(size) { const source = this; const length = Math.max(1, Math.trunc(Number(size) || 1)); return new Sequence(function* () { let group = []; for (const item of source) { group.push(item); if (group.length >= length) { yield group; group = []; } } if (group.length) yield group; }); }
  reduce(callback, initial) { let accumulator = initial; let index = 0; for (const item of this) accumulator = callback(accumulator, item, index++); return accumulator; }
  first(fallback = null) { for (const item of this) return item; return value(fallback); }
  toArray() { return [...this]; }
  [Symbol.iterator]() { return this.factory(); }
}
export function seq(input = []) { return Sequence.from(input); }

export class AsyncSequence {
  constructor(factory) { this.factory = typeof factory === 'function' ? factory : async function* () { yield* factory || []; }; Object.freeze(this); }
  static from(input) { return input instanceof AsyncSequence ? input : new AsyncSequence(async function* () { for await (const item of input || []) yield item; }); }
  map(callback) { const source = this; return new AsyncSequence(async function* () { let index = 0; for await (const item of source) yield await callback(item, index++); }); }
  filter(callback) { const source = this; return new AsyncSequence(async function* () { let index = 0; for await (const item of source) if (await callback(item, index++)) yield item; }); }
  take(count) { const source = this; const limit = Math.max(0, Math.trunc(Number(count) || 0)); return new AsyncSequence(async function* () { let index = 0; for await (const item of source) { if (index++ >= limit) return; yield item; } }); }
  async toArray() { const output = []; for await (const item of this) output.push(item); return output; }
  [Symbol.asyncIterator]() { return this.factory(); }
}
export function asyncSeq(input = []) { return AsyncSequence.from(input); }

export async function sleep(input, options = {}) {
  const milliseconds = parseDurationMs(input, Number(input) || 0);
  return await new Promise((resolve, reject) => {
    if (options.signal?.aborted) return reject(options.signal.reason || abortError());
    let settled = false;
    const cleanup = () => options.signal?.removeEventListener?.('abort', abort);
    const finish = (callback, value) => {
      if (settled) return;
      settled = true;
      cleanup();
      callback(value);
    };
    const timer = setTimeout(() => finish(resolve, options.value), milliseconds);
    const abort = () => {
      clearTimeout(timer);
      finish(reject, options.signal.reason || abortError());
    };
    options.signal?.addEventListener?.('abort', abort, { once: true });
  });
}
export async function timeout(input, operation, options = {}) {
  if (typeof operation !== 'function') throw new TypeError('timeout() requires an operation function.');
  const milliseconds = parseDurationMs(input, Number(input) || 0);
  const controller = new AbortController();
  const timeoutError = Object.assign(
    new Error(options.message || `Operation exceeded ${milliseconds}ms.`),
    { code: 'HELPER_OPERATION_TIMEOUT' },
  );
  let rejectTimeout;
  const timeoutPromise = new Promise((_resolve, reject) => { rejectTimeout = reject; });
  const timer = setTimeout(() => {
    controller.abort(timeoutError);
    rejectTimeout(timeoutError);
  }, milliseconds);
  const parentAbort = () => {
    const reason = options.signal.reason || abortError();
    controller.abort(reason);
    rejectTimeout(reason);
  };
  if (options.signal?.aborted) parentAbort();
  else options.signal?.addEventListener?.('abort', parentAbort, { once: true });
  try {
    return await Promise.race([
      Promise.resolve().then(() => {
        if (controller.signal.aborted) throw controller.signal.reason || abortError();
        return operation(controller.signal);
      }),
      timeoutPromise,
    ]);
  } finally {
    clearTimeout(timer);
    options.signal?.removeEventListener?.('abort', parentAbort);
  }
}
export async function retry(operation, options = {}) {
  if (typeof operation !== 'function') throw new TypeError('retry() requires an operation callback.');
  const attempts = Math.max(1, Math.trunc(Number(options.attempts ?? options.times ?? 3) || 3));
  const baseDelay = Math.max(0, parseDurationMs(options.delay ?? '25ms', 25));
  const maximumDelay = Math.max(baseDelay, parseDurationMs(options.maxDelay ?? '5s', 5_000));
  const factor = Math.max(1, Number(options.factor ?? 2) || 2);
  const jitter = Math.max(0, Math.min(1, Number(options.jitter ?? 0.2) || 0));
  const deadlineAt = options.deadlineAt || (options.deadline ? Date.now() + parseDurationMs(options.deadline, 0) : null);
  let lastError;
  for (let attempt = 1; attempt <= attempts; attempt++) {
    if (options.signal?.aborted) throw options.signal.reason || abortError();
    if (deadlineAt && Date.now() >= deadlineAt) throw timeoutError('Retry deadline expired.');
    try {
      return await operation({ attempt, attempts, signal: options.signal || null, deadlineAt });
    } catch (error) {
      lastError = error;
      const delivery = error?.delivery || error?.details?.delivery;
      const uncertain = ['written', 'possiblyExecuted', 'outcomeUnknown', 'acknowledged'].includes(delivery);
      const safe = options.idempotent === true || options.retrySafe === true || options.retryUnsafe === true;
      if (uncertain && !safe) throw error;
      if (attempt >= attempts || (typeof options.when === 'function' && await options.when(error, attempt) !== true)) throw error;
      const computed = Math.min(maximumDelay, baseDelay * factor ** (attempt - 1));
      const wait = Math.max(0, Math.round(computed * (1 + ((Math.random() * 2 - 1) * jitter))));
      const remaining = deadlineAt ? deadlineAt - Date.now() : Infinity;
      if (remaining <= 0) throw timeoutError('Retry deadline expired.', error);
      await sleep(Math.min(wait, remaining), { signal: options.signal });
    }
  }
  throw lastError;
}
export function defer(callback, options = {}) { return new Promise((resolve, reject) => { const run = () => Promise.resolve().then(callback).then(resolve, reject); if (options.mode === 'animation' && typeof requestAnimationFrame === 'function') requestAnimationFrame(run); else queueMicrotask(run); }); }
export function onceAsync(callback) { let promise = null; return (...args) => promise ||= Promise.resolve().then(() => callback(...args)); }
export async function mapConcurrent(iterable, callback, options = {}) { const values = [...iterable]; const output = new Array(values.length); let cursor = 0; let failure = null; const workers = Math.max(1, Math.min(values.length || 1, Math.trunc(Number(options.concurrency || 8)))); await Promise.all(Array.from({ length: workers }, async () => { while (!failure) { const index = cursor++; if (index >= values.length) return; if (options.signal?.aborted) { failure = options.signal.reason || abortError(); return; } try { output[index] = await callback(values[index], index, { signal: options.signal }); } catch (error) { failure = error; } } })); if (failure) throw failure; return output; }
export async function eachConcurrent(iterable, callback, options = {}) { await mapConcurrent(iterable, async (item, index, context) => { await callback(item, index, context); }, options); }
export async function filterConcurrent(iterable, callback, options = {}) { const values = [...iterable]; const matches = await mapConcurrent(values, callback, options); return values.filter((_item, index) => matches[index]); }
export function yieldToEventLoop(options = {}) { return new Promise((resolve) => { if (options.mode === 'animation' && typeof requestAnimationFrame === 'function') requestAnimationFrame(resolve); else setTimeout(resolve, 0); }); }
export async function cooperativeForEach(iterable, callback, options = {}) { const budgetMs = Math.max(0.1, Number(options.budgetMs || 6)); const maxPerSlice = Math.max(1, Math.trunc(Number(options.maxPerSlice || 256))); let started = performance.now(); let index = 0; for (const item of iterable) { if (options.signal?.aborted) throw options.signal.reason || abortError(); await callback(item, index++); if (index % maxPerSlice === 0 || performance.now() - started >= budgetMs) { await yieldToEventLoop(options); started = performance.now(); } } return index; }

export function installRawNodeHelpers(options = {}) { const root = options.root || (globalThis.RawNode ||= {}); if (root.helpers && options.replace !== true) return root.helpers; Object.defineProperty(root, 'helpers', { configurable: true, enumerable: false, writable: false, value: helpers }); return helpers; }

function isPlainObject(input) { if (!input || typeof input !== 'object' || Array.isArray(input)) return false; const prototype = Object.getPrototypeOf(input); return prototype === Object.prototype || prototype === null; }
function assertSafeKey(input) { const key = String(input); if (!key || BLOCKED_KEYS.has(key)) throw Object.assign(new TypeError(`Unsafe data path segment '${key}'.`), { code: 'HELPER_UNSAFE_PATH' }); return key; }
function mergeInto(target, source, depth, maxDepth) { if (!isPlainObject(source)) return target; if (depth > maxDepth) throw range('HELPER_MERGE_DEPTH', 'Deep merge depth exceeded.'); for (const key of Object.keys(source)) { if (BLOCKED_KEYS.has(key)) continue; const descriptor = Object.getOwnPropertyDescriptor(source, key); if (!descriptor || !('value' in descriptor)) continue; const item = descriptor.value; if (isPlainObject(item)) { if (!isPlainObject(target[key])) target[key] = Object.create(null); mergeInto(target[key], item, depth + 1, maxDepth); } else if (Array.isArray(item)) target[key] = item.map((entry) => cloneValue(entry, new WeakMap(), depth + 1, maxDepth)); else target[key] = item; } return target; }
function cloneValue(input, seen, depth, maxDepth) { if (input == null || typeof input !== 'object') return input; if (depth > maxDepth) throw range('HELPER_CLONE_DEPTH', 'Clone depth exceeded.'); if (seen.has(input)) return seen.get(input); if (input instanceof Date) return new Date(input); if (Array.isArray(input)) { const output = []; seen.set(input, output); for (let index = 0; index < input.length; index++) { const descriptor = Object.getOwnPropertyDescriptor(input, String(index)); output.push(descriptor && 'value' in descriptor ? cloneValue(descriptor.value, seen, depth + 1, maxDepth) : undefined); } return output; } if (!isPlainObject(input)) return input; const output = Object.create(null); seen.set(input, output); for (const key of Object.keys(input)) { if (BLOCKED_KEYS.has(key)) continue; const descriptor = Object.getOwnPropertyDescriptor(input, key); if (descriptor && 'value' in descriptor) output[key] = cloneValue(descriptor.value, seen, depth + 1, maxDepth); } return output; }
function stableValue(input, seen, depth, maxDepth) { if (input == null || ['string', 'boolean'].includes(typeof input)) return input; if (typeof input === 'number') return Number.isFinite(input) ? input : String(input); if (typeof input === 'bigint') return `${input}n`; if (typeof input === 'function') return `[Function ${input.name || 'anonymous'}]`; if (typeof input !== 'object') return String(input); if (depth >= maxDepth) return '[depth-limit]'; if (seen.has(input)) return '[circular]'; seen.add(input); if (Array.isArray(input)) { const output = []; for (let index = 0; index < input.length; index++) { const descriptor = Object.getOwnPropertyDescriptor(input, String(index)); const item = descriptor && 'value' in descriptor ? descriptor.value : '[accessor]'; output.push(stableValue(item, seen, depth + 1, maxDepth)); } seen.delete(input); return output; } if (input instanceof Date) { seen.delete(input); return input.toISOString(); } const output = Object.create(null); for (const key of Object.keys(input).sort()) { if (BLOCKED_KEYS.has(key)) continue; const descriptor = Object.getOwnPropertyDescriptor(input, key); const item = descriptor && 'value' in descriptor ? descriptor.value : '[accessor]'; output[key] = stableValue(item, seen, depth + 1, maxDepth); } seen.delete(input); return output; }
function capitalize(input) { const source = String(input || '').toLocaleLowerCase(); return source ? source[0].toLocaleUpperCase() + source.slice(1) : ''; }
function range(code, message) { return Object.assign(new RangeError(message), { code }); }
function abortError() { return Object.assign(new Error('Operation was aborted.'), { name: 'AbortError', code: 'HELPER_OPERATION_ABORTED' }); }
function timeoutError(message, cause = undefined) { return Object.assign(new Error(message), { name: 'TimeoutError', code: 'HELPER_OPERATION_TIMEOUT', cause }); }

export const helpers = Object.freeze({ value, tap, blank, filled, optional, rescue, dataGet, dataSet, dataHas, dataForget, deepMerge, cloneData, stableStringify, arrayWrap, arrayFirst, arrayLast, unique, groupBy, keyBy, chunk, flatten, str, slug, camel, snake, kebab, studly, headline, limit, mask, randomString, clamp, between, normalizeNumber, percentage, now, unix, isExpired, duration, parseDurationMs, bytes, parseBytes, formatBytes, normalizePath, urlJoin, withQuery, seq, asyncSeq, sleep, timeout, retry, defer, onceAsync, mapConcurrent, eachConcurrent, filterConcurrent, cooperativeForEach, yieldToEventLoop });
export default helpers;
