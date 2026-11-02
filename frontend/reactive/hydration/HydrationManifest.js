'use strict';

import { deepFreeze } from '../internal/utils.js';

function cleanObject(obj) {
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return obj || {};
  const out = {};
  for (const [k, v] of Object.entries(obj)) {
    if (k === '__proto__' || k === 'constructor' || k === 'prototype') continue;
    out[k] = v;
  }
  return out;
}

export class HydrationManifest {
  constructor(options = {}) { this.version = options.version || 1; this.buildId = options.buildId || null; this.boundaries = new Map(); this.sequence = 0; }
  add(input = {}) {
    let id = input.id == null ? null : String(input.id);
    if (id === null) do { id = `rn-h-${++this.sequence}`; } while (this.boundaries.has(id));
    if (!id) throw new TypeError('Hydration boundary ID must not be empty.');
    if (this.boundaries.has(id)) throw new Error(`Duplicate hydration boundary: ${id}`);
    if (input.dependencies != null && !Array.isArray(input.dependencies)) throw new TypeError('Hydration dependencies must be an array.');
    const record = deepFreeze({ id, selector: input.selector || `[data-rn-hydrate="${quoteAttribute(id)}"]`, module: input.module || null, component: input.component || null, props: cleanObject(input.props), state: input.state ?? null, policy: input.policy || input.hydrate || 'immediate', dependencies: [...(input.dependencies || [])].map(String), media: input.media || null, metadata: cleanObject(input.metadata) });
    this.boundaries.set(id, record); return record;
  }
  get(id) { return this.boundaries.get(String(id)) || null; }
  toJSON() { return { version: this.version, buildId: this.buildId, boundaries: [...this.boundaries.values()] }; }
  static from(value = {}) { const manifest = new HydrationManifest(value); for (const boundary of value.boundaries || []) manifest.add(boundary); return manifest; }
}
function quoteAttribute(value) { return value.replace(/[\\"\n\r\f\0]/g, character => `\\${character.codePointAt(0).toString(16)} `); }
