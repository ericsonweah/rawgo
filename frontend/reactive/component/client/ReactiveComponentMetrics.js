'use strict';

const COUNTERS = Object.freeze([
  'registered',
  'mounts',
  'updates',
  'unmounts',
  'disposals',
  'actionCalls',
  'actionFailures',
  'duplicateMountsPrevented',
  'errors',
  'leakWarnings',
  'liveBridgeCalls',
  'liveAckTimeouts',
  'liveReconnects',
  'serverPatchReconciliations',
]);

export class ReactiveComponentMetrics {
  constructor(options = {}) {
    this.startedAt = Date.now();
    this.maxSamples = Math.max(16, Number(options.maxSamples) || 1024);
    this.counters = Object.fromEntries(COUNTERS.map((name) => [name, 0]));
    this.activeInstances = 0;
    this.durations = new Map();
  }

  increment(name, amount = 1) {
    const key = String(name);
    if (!(key in this.counters)) this.counters[key] = 0;
    this.counters[key] += Number(amount) || 0;
    return this.counters[key];
  }

  gaugeActive(value) {
    this.activeInstances = Math.max(0, Number(value) || 0);
    return this.activeInstances;
  }

  observe(name, value) {
    const key = String(name);
    const number = Number(value);
    if (!Number.isFinite(number)) return;
    let record = this.durations.get(key);
    if (!record) {
      record = { count: 0, total: 0, min: Infinity, max: -Infinity, samples: [] };
      this.durations.set(key, record);
    }
    record.count += 1;
    record.total += number;
    record.min = Math.min(record.min, number);
    record.max = Math.max(record.max, number);
    record.samples.push(number);
    if (record.samples.length > this.maxSamples) record.samples.splice(0, record.samples.length - this.maxSamples);
  }

  snapshot() {
    const durations = Object.create(null);
    for (const [name, record] of this.durations) {
      const sorted = [...record.samples].sort((a, b) => a - b);
      durations[name] = Object.freeze({
        count: record.count,
        total: record.total,
        average: record.count ? record.total / record.count : 0,
        min: record.count ? record.min : 0,
        max: record.count ? record.max : 0,
        p50: percentile(sorted, 0.50),
        p95: percentile(sorted, 0.95),
        p99: percentile(sorted, 0.99),
      });
    }
    return Object.freeze({
      startedAt: this.startedAt,
      uptimeMs: Date.now() - this.startedAt,
      activeInstances: this.activeInstances,
      counters: Object.freeze({ ...this.counters }),
      durations: Object.freeze(durations),
    });
  }

  reset() {
    for (const key of Object.keys(this.counters)) this.counters[key] = 0;
    this.activeInstances = 0;
    this.durations.clear();
    this.startedAt = Date.now();
  }
}

function percentile(values, ratio) {
  if (!values.length) return 0;
  const index = Math.min(values.length - 1, Math.max(0, Math.ceil(values.length * ratio) - 1));
  return values[index];
}

export default ReactiveComponentMetrics;
