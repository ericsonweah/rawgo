
'use strict';

export class InterceptorManager {
  constructor() { this.handlers = []; }
  use(fulfilled, rejected = null, options = {}) { const record = { fulfilled, rejected, priority: Number(options.priority) || 0 }; this.handlers.push(record); this.handlers.sort((a, b) => b.priority - a.priority); return () => { const index = this.handlers.indexOf(record); if (index >= 0) this.handlers.splice(index, 1); }; }
  async run(value, context = {}) { let current = value; for (const handler of this.handlers) { try { current = typeof handler.fulfilled === 'function' ? await handler.fulfilled(current, context) : current; } catch (error) { if (typeof handler.rejected === 'function') current = await handler.rejected(error, context); else throw error; } } return current; }
  clear() { this.handlers.length = 0; }
}
