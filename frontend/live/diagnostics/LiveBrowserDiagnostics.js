'use strict';

import { boundedInteger, cloneBounded, ringBuffer } from '../shared/safe.js';
import { ReactiveMetrics } from '../../reactive/observability/ReactiveMetrics.js';
import { TraceContext } from '../../reactive/observability/TraceContext.js';

export class LiveBrowserDiagnostics {
  constructor(options = {}) {
    this.enabled = options.enabled !== false;
    this.events = ringBuffer(options.historyLimit || options.maxEvents || 512);
    this.counters = new Map();
    this.gauges = new Map();
    this.timings = new Map();
    this.metrics = options.metrics || new ReactiveMetrics({ prefix: 'rawnode_live_browser' });
    this.traces = options.traces || new TraceContext({ maxSpans: options.maxSpans || 512 });
    this.maxTimingSamples = boundedInteger(options.maxTimingSamples, 256, 1, 10_000);
    this.startedAt = Date.now();
    this.closed = false;
  }

  record(type, detail = {}) {
    if (!this.enabled || this.closed) return null;
    const safeDetail = redact(cloneBounded(detail, { maxDepth: 12, maxKeys: 2_000, maxBytes: 256 * 1024 }));
    const event = Object.freeze({ type: String(type), at: Date.now(), detail: safeDetail });
    this.events.push(event);
    return event;
  }

  startSpan(name, options = {}) {
    if (!this.enabled || this.closed) return null;
    return this.traces.start(String(name), options);
  }

  inc(name, amount = 1, labels = {}) {
    const key = String(name);
    const delta = Number(amount || 0);
    const value = (this.counters.get(key) || 0) + delta;
    this.counters.set(key, value);
    this.metrics.increment(key, delta, labels);
    return value;
  }

  gauge(name, value, labels = {}) {
    const key = String(name);
    const num = Number(value) || 0;
    this.gauges.set(key, num);
    this.metrics.gauge(key, num, labels);
    return num;
  }

  time(name, durationMs, labels = {}) {
    const key = String(name);
    const num = Number(durationMs) || 0;
    let list = this.timings.get(key);
    if (!list) this.timings.set(key, list = []);
    list.push(num);
    if (list.length > this.maxTimingSamples) list.splice(0, list.length - this.maxTimingSamples);
    this.metrics.observe(key, num, labels);
    return num;
  }

  measure(name, start, labels = {}) {
    return this.time(name, now() - start, labels);
  }

  snapshot(options = {}) {
    const timings = Object.create(null);
    for (const [name, samples] of this.timings) {
      const sorted = samples.slice().sort((a, b) => a - b);
      timings[name] = {
        count: samples.length,
        min: sorted[0] ?? 0,
        max: sorted.at(-1) ?? 0,
        avg: samples.length ? samples.reduce((a, b) => a + b, 0) / samples.length : 0,
        p95: sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95))] ?? 0,
      };
    }
    return {
      enabled: this.enabled,
      closed: this.closed,
      uptimeMs: Date.now() - this.startedAt,
      counters: Object.fromEntries(this.counters),
      gauges: Object.fromEntries(this.gauges),
      timings,
      reactiveMetrics: this.metrics.snapshot(),
      traces: options.traces === false ? undefined : this.traces.snapshot(),
      events: options.events === false ? undefined : this.events.values(),
    };
  }

  prometheus() {
    return this.metrics.prometheus();
  }

  toPrometheus() {
    return this.metrics.prometheus();
  }

  close() {
    this.closed = true;
    this.events.clear();
    this.counters.clear();
    this.gauges.clear();
    this.timings.clear();
    this.metrics.reset();
    this.traces.clear();
  }
}

function now() { return globalThis.performance?.now?.() ?? Date.now(); }
function redact(value) {
  if (!value || typeof value !== 'object') return value;
  for (const [key, child] of Object.entries(value)) {
    if (/token|secret|password|cookie|authorization|credential|private/i.test(key)) value[key] = '[redacted]';
    else if (child && typeof child === 'object') redact(child);
  }
  return value;
}

export default LiveBrowserDiagnostics;
