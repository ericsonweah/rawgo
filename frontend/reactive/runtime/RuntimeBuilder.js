
'use strict';

import { deepMerge } from '../internal/utils.js';
import { ReactiveRuntime } from './ReactiveRuntime.js';

export class RuntimeBuilder {
  constructor(options = {}) { this.options = { ...options }; this.plugins = []; this.services = []; this.assets = []; }
  profile(value) { this.options.profile = value; return this; }
  buildId(value) { this.options.buildId = value; return this; }
  environment(value) { this.options.environment = value; return this; }
  server(value = true) { this.options.server = value; return this; }
  configure(pathOrObject, value = undefined) {
    if (typeof pathOrObject === 'object') this.options = deepMerge(this.options, pathOrObject);
    else { const parts = String(pathOrObject).split('.'); let target = this.options; while (parts.length > 1) { const part = parts.shift(); target = target[part] ||= {}; } target[parts[0]] = value; }
    return this;
  }
  use(plugin, options = {}) { this.plugins.push([plugin, options]); return this; }
  provide(name, value) { this.services.push([name, value]); return this; }
  manifest(entries) { this.assets.push(...(Array.isArray(entries) ? entries : [entries])); return this; }
  async create({ boot = true } = {}) {
    const runtime = new ReactiveRuntime({ ...this.options, assets: { ...(this.options.assets || {}), manifest: this.assets } });
    for (const [name, value] of this.services) runtime.provide(name, value);
    for (const [plugin, options] of this.plugins) await runtime.use(plugin, options);
    if (boot) await runtime.boot();
    return runtime;
  }
}
export function runtime(options = {}) { return new RuntimeBuilder(options); }
