
'use strict';

export class ErrorBoundary {
  constructor(handler = null) { this.handler = handler; this.error = null; this.retries = 0; }
  async capture(error, context = {}) { this.error = error; if (typeof this.handler === 'function') return this.handler(error, { ...context, retry: () => { this.retries++; return context.retry?.(); }, reset: () => this.reset() }); throw error; }
  reset() { this.error = null; }
}
