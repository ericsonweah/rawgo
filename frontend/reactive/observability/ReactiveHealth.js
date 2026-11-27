
'use strict';

export class ReactiveHealth {
  constructor(runtime = null) { this.runtime = runtime; this.checks = new Map(); }
  register(name, check, options = {}) {
    if (typeof check !== 'function') throw new TypeError('health check must be a function');
    this.checks.set(String(name), { check, critical: options.critical !== false });
    return () => this.checks.delete(String(name));
  }
  async check() {
    const results = {};
    let ok = true;
    for (const [name, definition] of this.checks) {
      try {
        const value = await definition.check();
        const result = typeof value === 'boolean' ? { ok: value } : { ok: value?.ok !== false, ...value };
        results[name] = result;
        if (!result.ok && definition.critical) ok = false;
      } catch (error) {
        results[name] = { ok: false, error: error?.message || String(error) };
        if (definition.critical) ok = false;
      }
    }
    if (this.runtime) {
      const snap = this.runtime.snapshot?.();
      results.runtime = { ok: this.runtime.state === 'running', state: this.runtime.state, snapshot: snap };
      if (this.runtime.state !== 'running') ok = false;
    }
    return { ok, checkedAt: new Date().toISOString(), checks: results };
  }
}
