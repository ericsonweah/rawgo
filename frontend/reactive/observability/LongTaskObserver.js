
'use strict';

export class LongTaskObserver {
  constructor(options = {}) { this.thresholdMs = Number(options.thresholdMs) || 50; this.onEntry = options.onEntry || null; this.observer = null; this.entries = []; this.limit = Number(options.limit) || 256; }
  start() {
    if (typeof PerformanceObserver !== 'function') return false;
    try {
      this.observer = new PerformanceObserver((list) => {
        for (const entry of list.getEntries()) {
          const value = { name: entry.name, startTime: entry.startTime, duration: entry.duration };
          this.entries.push(value); if (this.entries.length > this.limit) this.entries.shift();
          try { this.onEntry?.(value); } catch {}
        }
      });
      this.observer.observe({ entryTypes: ['longtask'] }); return true;
    } catch { return false; }
  }
  close() { this.observer?.disconnect?.(); this.observer = null; }
  snapshot() { return this.entries.slice(); }
}
