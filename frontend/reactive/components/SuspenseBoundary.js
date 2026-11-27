
'use strict';

export class SuspenseBoundary {
  constructor(options = {}) { this.fallback = options.fallback || null; this.timeoutMs = Number(options.timeoutMs) || 0; this.pending = new Set(); }
  async run(operation, context = {}) {
    const promise = Promise.resolve().then(operation); this.pending.add(promise); context.onPending?.(this.fallback);
    let timer;
    try {
      if (this.timeoutMs > 0) return await Promise.race([promise, new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(`Suspense boundary timed out after ${this.timeoutMs}ms`)), this.timeoutMs); })]);
      return await promise;
    } finally { clearTimeout(timer); this.pending.delete(promise); if (!this.pending.size) context.onResolved?.(); }
  }
}
