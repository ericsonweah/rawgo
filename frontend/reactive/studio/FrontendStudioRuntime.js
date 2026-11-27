'use strict';

import { redact } from '../internal/utils.js';

export class FrontendStudioRuntime {
  constructor(options = {}) {
    this.autoAttach = options.autoAttach === true;
    this.runtime = options.runtime || (this.autoAttach ? (globalThis.RawNode?.reactive || null) : null);
    this.manifest = options.manifest || null;
    this.startedAt = Date.now();
    this.closed = false;
  }
  attach(runtime) {
    if (this.closed) throw new Error('FrontendStudioRuntime is closed.');
    this.runtime = runtime || null;
    return this;
  }
  detach() {
    this.runtime = null;
    return this;
  }
  close() {
    this.closed = true;
    this.runtime = null;
    return this;
  }
  reopen(runtime = null) {
    this.closed = false;
    this.startedAt = Date.now();
    if (runtime) this.runtime = runtime;
    return this;
  }
  snapshot() {
    const rawRuntime = !this.closed ? (this.runtime?.snapshot?.() || this.runtime?.health?.() || null) : null;
    return Object.freeze({
      version: '1.0.0',
      closed: this.closed,
      runtime: rawRuntime ? redact(rawRuntime) : null,
      manifest: this.manifest ? { buildId: this.manifest.buildId, schemaVersion: this.manifest.schemaVersion } : null,
      customElements: typeof customElements !== 'undefined' ? true : false,
      documentReady: typeof document !== 'undefined' ? document.readyState : 'unavailable',
      uptimeMs: Date.now() - this.startedAt,
    });
  }
  components() { return Object.freeze(redact([...(this.manifest?.components || [])])); }
  routes() { return Object.freeze(redact([...(this.manifest?.routes || [])])); }
  hydration() { return Object.freeze(redact(this.manifest?.hydration || { plans: [], issues: [] })); }
}
export default FrontendStudioRuntime;
