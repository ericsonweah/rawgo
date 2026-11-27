
'use strict';

export class LeakDetector {
  constructor(runtime, options = {}) { this.runtime = runtime; this.tolerance = Number(options.tolerance) || 0; this.baseline = null; }
  capture() { this.baseline = this._counts(); return this.baseline; }
  compare() {
    const current = this._counts(); const baseline = this.baseline || {};
    const deltas = {}; let ok = true;
    for (const key of new Set([...Object.keys(baseline), ...Object.keys(current)])) {
      deltas[key] = (current[key] || 0) - (baseline[key] || 0);
      if (deltas[key] > this.tolerance) ok = false;
    }
    return { ok, baseline, current, deltas };
  }
  _counts() {
    const snap = this.runtime?.snapshot?.() || {};
    return {
      scopes: snap.scopes?.active ?? snap.scopeCount ?? 0,
      scheduledTasks: snap.scheduler?.queuedTasks || 0,
      assets: snap.assets?.records || snap.assets?.loaded || 0,
      components: snap.components?.instances || 0,
      liveConnections: snap.live?.connections || 0,
      resources: snap.resources?.size || 0,
    };
  }
}
