'use strict';

import { deepFreeze } from './safe.js';

export class HighlighterMetrics {
  constructor(options = {}) {
    this.enabled = options.enabled !== false;
    this.prefix = String(options.prefix || 'rawnode_code_highlighter').replace(/[^a-z0-9_:]/gi, '_');
    this.slowMs = Math.max(0, Number(options.slowMs) || 25);
    this.counters = Object.create(null);
    this.gauges = Object.create(null);
    this.histograms = Object.create(null);
  }

  inc(name, amount = 1) { if (this.enabled) this.counters[name] = (this.counters[name] || 0) + Number(amount || 0); return this; }
  gauge(name, value) { if (this.enabled) this.gauges[name] = Number(value) || 0; return this; }
  observe(name, value) {
    if (!this.enabled) return this;
    const number = Number(value) || 0;
    const current = this.histograms[name] || { count: 0, sum: 0, min: Infinity, max: -Infinity };
    current.count++; current.sum += number; current.min = Math.min(current.min, number); current.max = Math.max(current.max, number);
    this.histograms[name] = current;
    return this;
  }

  snapshot() {
    const histograms = Object.fromEntries(Object.entries(this.histograms).map(([name, value]) => [name, {
      ...value,
      min: Number.isFinite(value.min) ? value.min : 0,
      max: Number.isFinite(value.max) ? value.max : 0,
      average: value.count ? value.sum / value.count : 0,
    }]));
    return deepFreeze({ enabled: this.enabled, prefix: this.prefix, counters: { ...this.counters }, gauges: { ...this.gauges }, histograms });
  }

  prometheus() {
    const lines = [];
    const metric = (name) => `${this.prefix}_${String(name).replace(/[^a-z0-9_:]/gi, '_')}`;
    for (const [name, value] of Object.entries(this.counters)) {
      lines.push(`# TYPE ${metric(name)} counter`, `${metric(name)} ${Number(value) || 0}`);
    }
    for (const [name, value] of Object.entries(this.gauges)) {
      lines.push(`# TYPE ${metric(name)} gauge`, `${metric(name)} ${Number(value) || 0}`);
    }
    for (const [name, value] of Object.entries(this.histograms)) {
      const base = metric(name);
      lines.push(`# TYPE ${base} summary`, `${base}_sum ${value.sum}`, `${base}_count ${value.count}`);
    }
    return `${lines.join('\n')}\n`;
  }

  reset() { this.counters = Object.create(null); this.gauges = Object.create(null); this.histograms = Object.create(null); }
}

export default HighlighterMetrics;
