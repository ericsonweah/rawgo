
'use strict';

import { deepFreeze, deepMerge } from '../internal/utils.js';

const BASE = Object.freeze({
  profile: 'compat', id: null, buildId: null, environment: 'production', server: false,
  scheduler: { budgetMs: 6, maxTasksPerSlice: 256, maxQueuedTasks: 20_000, maxQueuedBytes: 32 * 1024 * 1024, overflow: 'reject' },
  assets: { maxRecords: 10_000 },
  security: { profile: 'compat', requireTrustedHtml: false },
  metrics: { enabled: true, maxSeries: 2048 },
  errors: { historyLimit: 256, throwUnhandled: false },
  compatibility: { globals: false, legacyEquality: true },
});

const PROFILES = Object.freeze({
  compat: {},
  development: { environment: 'development', security: { profile: 'compat' }, metrics: { enabled: true }, errors: { throwUnhandled: true } },
  production: { environment: 'production', security: { profile: 'production', requireTrustedHtml: false }, scheduler: { overflow: 'reject' } },
  strict: { environment: 'production', security: { profile: 'strict', requireTrustedHtml: true, csp: { strict: true, allowEval: false } }, compatibility: { globals: false, legacyEquality: false } },
  test: { environment: 'test', scheduler: { budgetMs: Infinity, maxTasksPerSlice: Infinity }, metrics: { enabled: false }, errors: { throwUnhandled: true } },
});

export class RuntimeConfiguration {
  constructor(options = {}) {
    const profile = options.profile || 'compat';
    if (!PROFILES[profile]) throw new TypeError(`Unknown RawNode Reactive profile: ${profile}`);
    this.value = deepFreeze(deepMerge(BASE, PROFILES[profile], options, { profile }));
    this.validate();
  }
  validate() {
    const value = this.value;
    for (const [path, number] of [
      ['scheduler.maxQueuedTasks', value.scheduler.maxQueuedTasks], ['scheduler.maxQueuedBytes', value.scheduler.maxQueuedBytes], ['assets.maxRecords', value.assets.maxRecords],
    ]) if (!(Number(number) > 0)) throw new RangeError(`${path} must be greater than zero.`);
    return this;
  }
  get(path, fallback = undefined) {
    let value = this.value;
    for (const part of String(path).split('.')) {
      if (part === '__proto__' || part === 'constructor' || part === 'prototype') return fallback;
      if (value == null || typeof value !== 'object' || !Object.hasOwn(value, part)) return fallback;
      value = value[part];
    }
    return value === undefined ? fallback : value;
  }
  toJSON() { return this.value; }
  static profile(name, overrides = {}) { return new RuntimeConfiguration({ ...overrides, profile: name }); }
}
