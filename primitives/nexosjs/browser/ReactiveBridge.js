'use strict';

export class RuntimeScope {
  constructor(options = {}) {
    this.name = options.name || options.label || 'scope';
    this.type = options.type || 'scope';
    this.parent = options.parent || null;
    this.state = 'active';
    this.cleanups = [];
    this.children = new Set();
    if (this.parent && this.parent.children) {
      this.parent.children.add(this);
    }
  }
  defer(fn) {
    if (typeof fn === 'function') this.cleanups.push(fn);
    return fn;
  }
  addCleanup(fn) {
    return this.defer(fn);
  }
  async close() {
    if (this.state === 'closed') return;
    this.state = 'closed';
    if (this.parent && this.parent.children) {
      this.parent.children.delete(this);
    }
    for (const child of [...this.children]) {
      await child.close();
    }
    while (this.cleanups.length > 0) {
      const fn = this.cleanups.pop();
      try {
        await fn();
      } catch {
        // Best-effort cleanup
      }
    }
  }
  dispose() {
    return this.close();
  }
}

export class HydrationManifest {
  constructor(options = {}) {
    this.version = options.version || 1;
    this.buildId = options.buildId || null;
    this.boundaries = new Map();
  }
  add(entry = {}) {
    const id = String(entry.id || '');
    if (!id) throw new TypeError('Hydration boundary ID must not be empty.');
    const record = Object.freeze({ ...entry, id });
    this.boundaries.set(id, record);
    return record;
  }
  addEntry(entry = {}) {
    return this.add(entry);
  }
  get(id) {
    return this.boundaries.get(String(id)) || null;
  }
}

export class CspPolicy {
  constructor(options = {}) {
    this.nonce = options.nonce || null;
    this.allowedOrigins = Object.freeze([...(options.allowedOrigins || options.allowedScriptOrigins || [])]);
  }
}

export class AssetManager {
  constructor(options = {}) {
    this.document = options.document || options.documentRef || null;
  }
}

export class ReactiveRuntime {
  constructor(options = {}) {
    this.buildId = options.buildId || null;
    this.state = 'created';
  }
  async boot() {
    this.state = 'running';
    return this;
  }
  async close() {
    this.state = 'closed';
  }
  destroy() {
    return this.close();
  }
}
