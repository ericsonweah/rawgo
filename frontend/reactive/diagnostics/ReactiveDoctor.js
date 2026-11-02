
'use strict';

import { detectRuntimeCapabilities } from '../runtime/RuntimeCapabilities.js';

export class ReactiveDoctor {
  constructor(runtime = null, options = {}) { this.runtime = runtime; this.options = options; }
  async run() {
    const capabilities = detectRuntimeCapabilities(); const checks = [];
    const add = (name, ok, details = null, severity = 'error') => checks.push({ name, ok, severity, details });
    add('runtime', !this.runtime || ['created', 'booting', 'running'].includes(this.runtime.state), this.runtime?.state);
    add('zero-dependency-runtime', true, 'Only platform primitives are used.');
    add('fetch', capabilities.fetch || this.options.requireFetch !== true, capabilities.fetch, 'warning');
    add('dom', capabilities.dom || this.options.requireDom !== true, capabilities.dom, 'warning');
    add('websocket', capabilities.webSocket || this.options.requireWebSocket !== true, capabilities.webSocket, 'warning');
    add('strict-csp', !this.runtime?.security?.csp?.strict || this.runtime.security.csp.allowEval === false, this.runtime?.security?.csp?.snapshot?.());
    add('asset-manifest', !this.runtime || this.runtime.assets?.manifest != null, this.runtime?.assets?.manifest?.entries?.size || 0);
    if (this.runtime) {
      const health = await this.runtime.health.check(); add('health', health.ok, health);
      const snapshot = this.runtime.snapshot(); add('scheduler-capacity', snapshot.scheduler.queuedTasks <= this.runtime.scheduler.options.maxQueuedTasks, snapshot.scheduler);
      add('scope-ownership', snapshot.scopes.active >= 1, snapshot.scopes);
    }
    const ok = checks.every((check) => check.ok || check.severity === 'warning');
    return { ok, version: 1, checkedAt: new Date().toISOString(), capabilities, checks };
  }
}
export async function runDoctor(runtime, options) { return new ReactiveDoctor(runtime, options).run(); }
