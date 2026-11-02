
'use strict';

export class LiveStateRecovery {
  constructor(options = {}) { this.persistence = options.persistence || null; this.key = options.key || 'live-recovery'; this.maxComponents = Math.max(1, Number(options.maxComponents) || 1000); this.state = { token: null, rooms: [], components: {} }; }
  async restore() { const value = await this.persistence?.get?.(this.key); if (value) this.state = value; return this.state; }
  async save(patch = {}) { this.state = { ...this.state, ...patch }; const entries = Object.entries(this.state.components || {}); if (entries.length > this.maxComponents) this.state.components = Object.fromEntries(entries.slice(-this.maxComponents)); await this.persistence?.set?.(this.key, this.state); return this.state; }
  async clear() { this.state = { token: null, rooms: [], components: {} }; await this.persistence?.delete?.(this.key); }
}
