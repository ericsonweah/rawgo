'use strict';

import { randomId } from '../shared/safe.js';

export class LiveComponentScope {
  constructor(options = {}) {
    this.id = options.id || randomId('live-scope');
    this.componentId = options.componentId || null;
    this.parent = options.parent || null;
    this.controller = new AbortController();
    this.children = new Set();
    this.disposers = [];
    this.resources = new Map();
    this.createdAt = Date.now();
    this.closedAt = null;
    this.reason = null;
    this.closePromise = null;
    if (this.parent instanceof LiveComponentScope) this.parent.children.add(this);
  }

  get signal() { return this.controller.signal; }
  get closed() { return this.signal.aborted; }

  use(disposer) {
    if (!disposer) return disposer;
    if (this.closed) { void dispose(disposer); return disposer; }
    this.disposers.push(disposer);
    return disposer;
  }

  resource(name, value = undefined) {
    const key = String(name);
    if (arguments.length === 1) return this.resources.get(key);
    this.resources.set(key, value);
    if (value && (typeof value.close === 'function' || typeof value.destroy === 'function' || typeof value.dispose === 'function')) this.use(value);
    return value;
  }

  child(options = {}) { return new LiveComponentScope({ ...options, parent: this }); }

  close(reason = 'scope-closed') {
    if (this.closePromise) return this.closePromise;
    this.reason = reason;
    this.closedAt = Date.now();
    try { this.controller.abort(reason); } catch {}
    this.closePromise = (async () => {
      for (const child of Array.from(this.children)) await child.close(reason);
      this.children.clear();
      const failures = [];
      for (const value of this.disposers.splice(0).reverse()) {
        try { await dispose(value); } catch (error) { failures.push(error); }
      }
      this.resources.clear();
      this.parent?.children?.delete?.(this);
      if (failures.length) throw new AggregateError(failures, `Live component scope ${this.id} failed to close cleanly.`);
      return true;
    })();
    return this.closePromise;
  }

  snapshot() {
    return {
      id: this.id,
      componentId: this.componentId,
      closed: this.closed,
      createdAt: this.createdAt,
      closedAt: this.closedAt,
      resources: Array.from(this.resources.keys()),
      children: Array.from(this.children, (child) => child.snapshot()),
    };
  }
}

async function dispose(value) {
  if (typeof value === 'function') return await value();
  if (typeof value?.close === 'function') return await value.close();
  if (typeof value?.destroy === 'function') return await value.destroy();
  if (typeof value?.dispose === 'function') return await value.dispose();
}

export default LiveComponentScope;
