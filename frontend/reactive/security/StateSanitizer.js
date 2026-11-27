
'use strict';

import { BLOCKED_KEYS, byteLength, isPlainObject } from '../internal/utils.js';

export class StateSanitizer {
  constructor(options = {}) {
    this.maxDepth = Math.max(1, Number(options.maxDepth) || 32);
    this.maxKeys = Math.max(1, Number(options.maxKeys) || 10_000);
    this.maxBytes = Math.max(1024, Number(options.maxBytes) || 2 * 1024 * 1024);
    this.maxStringBytes = Math.max(256, Number(options.maxStringBytes) || 256 * 1024);
    this.sensitive = new Set((options.sensitiveKeys || ['password', 'secret', 'token', 'authorization', 'cookie']).map((v) => String(v).toLowerCase()));
    this.mode = options.mode || 'strip';
  }
  sanitize(input) {
    let keys = 0;
    const seen = new WeakMap();
    const visit = (value, depth, keyName = '') => {
      if (depth > this.maxDepth) return this._violation('Maximum state depth exceeded.');
      if (typeof value === 'string') return byteLength(value) > this.maxStringBytes ? this._violation('String exceeds state limit.') : value;
      if (value == null || typeof value === 'number' || typeof value === 'boolean') return value;
      if (typeof value === 'bigint') return `${value}n`;
      if (typeof value === 'function' || typeof value === 'symbol') return undefined;
      if (value instanceof Date) return { $date: value.toISOString() };
      if (value instanceof URL) return value.toString();
      if (ArrayBuffer.isView(value)) return { $binary: Array.from(new Uint8Array(value.buffer, value.byteOffset, value.byteLength)) };
      if (typeof value !== 'object') return String(value);
      if (seen.has(value)) return this._violation('Circular state is not serializable.');
      const output = Array.isArray(value) ? [] : Object.create(null);
      seen.set(value, output);
      const entries = Array.isArray(value) ? value.entries() : Object.entries(value);
      for (const [rawKey, item] of entries) {
        const key = String(rawKey);
        if (++keys > this.maxKeys) return this._violation('Maximum state key count exceeded.');
        if (BLOCKED_KEYS.has(key)) { this._violation(`Blocked state key: ${key}`); continue; }
        if ([...this.sensitive].some((needle) => key.toLowerCase().includes(needle))) { if (!Array.isArray(output)) output[key] = '[redacted]'; continue; }
        const next = visit(item, depth + 1, key);
        if (next !== undefined) output[key] = next;
      }
      return output;
    };
    const result = visit(input, 0);
    const size = byteLength(JSON.stringify(result));
    if (size > this.maxBytes) return this._violation(`Serialized state exceeds ${this.maxBytes} bytes.`);
    return result;
  }
  _violation(message) { if (this.mode === 'throw') throw new Error(message); return this.mode === 'null' ? null : '[stripped]'; }
}
