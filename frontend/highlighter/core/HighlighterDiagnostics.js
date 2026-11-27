'use strict';

import { serializeHighlighterError } from './errors.js';

export class HighlighterDiagnostics {
  constructor(options = {}) {
    this.enabled = options.enabled !== false;
    this.limit = Math.max(1, Number(options.historyLimit) || 256);
    this.includeSource = options.includeSource === true;
    this.items = new Array(this.limit);
    this.cursor = 0;
    this.length = 0;
  }

  record(kind, data = {}) {
    if (!this.enabled) return null;
    const entry = Object.freeze({
      id: `${Date.now().toString(36)}-${this.cursor.toString(36)}`,
      at: Date.now(),
      kind: String(kind),
      language: data.language || null,
      sourceBytes: Number(data.sourceBytes) || 0,
      durationMs: Number(data.durationMs) || 0,
      reason: data.reason || null,
      error: data.error ? serializeHighlighterError(data.error) : null,
      metadata: data.metadata && typeof data.metadata === 'object' ? Object.freeze({ ...data.metadata }) : null,
      source: this.includeSource ? String(data.source ?? '') : undefined,
    });
    this.items[this.cursor] = entry;
    this.cursor = (this.cursor + 1) % this.limit;
    this.length = Math.min(this.limit, this.length + 1);
    return entry;
  }

  all(options = {}) {
    const output = [];
    const start = (this.cursor - this.length + this.limit) % this.limit;
    for (let index = 0; index < this.length; index++) output.push(this.items[(start + index) % this.limit]);
    const filtered = options.kind ? output.filter((item) => item.kind === options.kind) : output;
    return options.limit ? filtered.slice(-Math.max(1, Number(options.limit))) : filtered;
  }

  latest() { return this.length ? this.items[(this.cursor - 1 + this.limit) % this.limit] : null; }
  clear() { this.items.fill(undefined); this.cursor = 0; this.length = 0; }
  snapshot() { return Object.freeze({ enabled: this.enabled, limit: this.limit, length: this.length, latest: this.latest() }); }
}

export default HighlighterDiagnostics;
