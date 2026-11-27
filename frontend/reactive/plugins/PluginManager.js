
'use strict';

import { HookBus } from './HookBus.js';

export class PluginManager {
  constructor(runtime = null, options = {}) { this.runtime = runtime; this.plugins = new Map(); this.hooks = options.hooks || new HookBus({ errorPolicy: options.errorPolicy, onError: options.onError }); this.started = false; this.closing = false; this.closed = false; }
  async use(plugin, options = {}) {
    if (this.closing || this.closed || this.runtime?.state === 'closing' || this.runtime?.state === 'closed') {
      throw new Error('Cannot register plugin on a closing or closed runtime.');
    }
    if (!plugin) return this;
    const value = typeof plugin === 'function' ? await plugin(this.runtime, options) : plugin;
    const name = String(value.name || options.name || `plugin:${this.plugins.size + 1}`);
    if (this.plugins.has(name) && options.replace !== true) throw new Error(`Plugin already registered: ${name}`);
    if (this.plugins.has(name)) await this.remove(name);
    const cleanups = [];
    const registerHook = (hook, listener, hookOptions) => { const off = this.hooks.on(hook, listener, hookOptions); cleanups.push(off); return off; };
    const context = {
      runtime: this.runtime, hooks: this.hooks,
      on: registerHook,
      hook: registerHook,
      provide: (key, service) => this.runtime?.provide?.(key, service),
    };
    try {
      const registerFn = value.register || value.setup;
      if (typeof registerFn === 'function') await registerFn.call(value, context);
      this.plugins.set(name, { name, plugin: value, cleanups, state: 'registered' });
      if (this.started) await this._start(name);
    } catch (error) {
      this.plugins.delete(name);
      for (const off of cleanups.reverse()) { try { off(); } catch {} }
      throw error;
    }
    return this;
  }
  async _start(name) { const record = this.plugins.get(name); if (!record || record.state === 'started') return; await record.plugin.start?.({ runtime: this.runtime, hooks: this.hooks }); record.state = 'started'; }
  async start() { if (this.started) return; for (const name of this.plugins.keys()) await this._start(name); this.started = true; }
  async remove(name) { const record = this.plugins.get(String(name)); if (!record) return false; try { const stopFn = record.plugin.stop || record.plugin.teardown; if (typeof stopFn === 'function') await stopFn.call(record.plugin, { runtime: this.runtime, hooks: this.hooks }); } finally { for (const off of record.cleanups.reverse()) { try { off(); } catch {} } this.plugins.delete(String(name)); } return true; }
  async close() {
    this.closing = true;
    const errors = [];
    try {
      for (const name of [...this.plugins.keys()].reverse()) {
        try { await this.remove(name); } catch (error) { errors.push(error); }
      }
    } finally {
      this.hooks.clear();
      this.started = false;
      this.closing = false;
      this.closed = true;
    }
    if (errors.length === 1) throw errors[0];
    if (errors.length > 1) throw new AggregateError(errors, 'PluginManager failed to close cleanly.');
  }
  snapshot() { return { started: this.started, plugins: [...this.plugins.values()].map((r) => ({ name: r.name, state: r.state })) }; }
}
