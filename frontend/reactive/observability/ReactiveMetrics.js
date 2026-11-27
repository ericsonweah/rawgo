
'use strict';

import { stableStringify } from '../internal/utils.js';

function labelKey(labels = {}) {
  const normalized = {};
  for (const key of Object.keys(labels).sort()) normalized[key] = String(labels[key]);
  return stableStringify(normalized);
}
function metricName(name) { return String(name).replace(/[^a-zA-Z0-9_:]/g, '_'); }
function escapeLabel(value) { return String(value).replace(/\\/g, '\\\\').replace(/"/g, '\\"').replace(/\n/g, '\\n'); }

export class ReactiveMetrics {
  constructor(options = {}) {
    this.prefix = metricName(options.prefix || 'rawnode_reactive');
    this.maxSeries = Math.max(16, Number(options.maxSeries) || 2048);
    this.maxLabels = Math.max(1, Number(options.maxLabels) || 12);
    this.counters = new Map();
    this.gauges = new Map();
    this.histograms = new Map();
    this.droppedSeries = 0;
  }

  _series(map, name, labels, factory) {
    const safeLabels = Object.fromEntries(Object.entries(labels || {}).slice(0, this.maxLabels));
    const key = `${name}|${labelKey(safeLabels)}`;
    if (!map.has(key)) {
      const total = this.counters.size + this.gauges.size + this.histograms.size;
      if (total >= this.maxSeries) { this.droppedSeries++; return null; }
      map.set(key, { name: metricName(name), labels: safeLabels, ...factory() });
    }
    return map.get(key);
  }

  increment(name, value = 1, labels = {}) {
    const series = this._series(this.counters, name, labels, () => ({ value: 0 }));
    if (series) series.value += Number(value) || 0;
    return series?.value ?? 0;
  }
  counter(name, labels = {}) { return this.increment(name, 0, labels); }
  gauge(name, value, labels = {}) {
    const series = this._series(this.gauges, name, labels, () => ({ value: 0 }));
    if (series) series.value = Number(value) || 0;
    return series?.value ?? 0;
  }
  observe(name, value, labels = {}, buckets = [1, 5, 10, 25, 50, 100, 250, 500, 1000, 5000]) {
    const series = this._series(this.histograms, name, labels, () => ({ count: 0, sum: 0, buckets: buckets.map((le) => ({ le, count: 0 })) }));
    if (!series) return;
    const number = Number(value) || 0;
    series.count++; series.sum += number;
    for (const bucket of series.buckets) if (number <= bucket.le) bucket.count++;
  }
  time(name, labels = {}) {
    const start = globalThis.performance?.now?.() ?? Date.now();
    return () => this.observe(name, (globalThis.performance?.now?.() ?? Date.now()) - start, labels);
  }
  snapshot() {
    return {
      prefix: this.prefix,
      counters: [...this.counters.values()].map((v) => ({ ...v, labels: { ...v.labels } })),
      gauges: [...this.gauges.values()].map((v) => ({ ...v, labels: { ...v.labels } })),
      histograms: [...this.histograms.values()].map((v) => ({ ...v, labels: { ...v.labels }, buckets: v.buckets.map((b) => ({ ...b })) })),
      droppedSeries: this.droppedSeries,
    };
  }
  prometheus() {
    const lines = [];
    const labels = (value) => {
      const entries = Object.entries(value || {});
      return entries.length ? `{${entries.map(([k, v]) => `${metricName(k)}="${escapeLabel(v)}"`).join(',')}}` : '';
    };
    for (const item of this.counters.values()) lines.push(`${this.prefix}_${item.name}_total${labels(item.labels)} ${item.value}`);
    for (const item of this.gauges.values()) lines.push(`${this.prefix}_${item.name}${labels(item.labels)} ${item.value}`);
    for (const item of this.histograms.values()) {
      for (const bucket of item.buckets) lines.push(`${this.prefix}_${item.name}_bucket${labels({ ...item.labels, le: bucket.le })} ${bucket.count}`);
      lines.push(`${this.prefix}_${item.name}_count${labels(item.labels)} ${item.count}`);
      lines.push(`${this.prefix}_${item.name}_sum${labels(item.labels)} ${item.sum}`);
    }
    lines.push(`${this.prefix}_metrics_dropped_series_total ${this.droppedSeries}`);
    return `${lines.join('\n')}\n`;
  }
  reset() { this.counters.clear(); this.gauges.clear(); this.histograms.clear(); this.droppedSeries = 0; }
}
