
'use strict';

export class HookBus {
  constructor(options = {}) { this.hooks = new Map(); this.errorPolicy = options.errorPolicy || 'isolate'; this.onError = options.onError || null; this.sequence = 0; }
  on(name, listener, options = {}) {
    if (typeof listener !== 'function') throw new TypeError('hook listener must be a function');
    const key = String(name); let list = this.hooks.get(key); if (!list) this.hooks.set(key, list = []);
    const record = { id: ++this.sequence, listener, priority: Number(options.priority) || 0, once: options.once === true };
    list.push(record); list.sort((a, b) => b.priority - a.priority || a.id - b.id);
    return () => { const index = list.indexOf(record); if (index >= 0) list.splice(index, 1); };
  }
  async emit(name, payload, context = {}) {
    const list = [...(this.hooks.get(String(name)) || []), ...(this.hooks.get('*') || [])]; const results = [];
    for (const record of list) {
      try { results.push(await record.listener(payload, { ...context, hook: name })); }
      catch (error) {
        try { this.onError?.(error, { hook: name, payload, context }); } catch {}
        if (this.errorPolicy === 'throw') throw error;
        results.push(undefined);
      } finally {
        if (record.once) {
          for (const key of [String(name), '*']) {
            const stored = this.hooks.get(key);
            const index = stored?.indexOf(record) ?? -1;
            if (index >= 0) stored.splice(index, 1);
          }
        }
      }
    }
    return results;
  }
  clear(name = undefined) { if (name === undefined) this.hooks.clear(); else this.hooks.delete(String(name)); }
}
