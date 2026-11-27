
'use strict';

import { createId, now, redact } from '../internal/utils.js';

export class TraceSpan {
  constructor(name, options = {}) {
    this.id = options.id || createId('span'); this.traceId = options.traceId || createId('trace');
    this.parentId = options.parentId || null; this.name = name; this.startedAt = now(); this.endedAt = null;
    this.attributes = { ...(options.attributes || {}) }; this.events = []; this.status = 'running';
  }
  set(key, value) { this.attributes[key] = value; return this; }
  event(name, attributes = {}) { this.events.push({ name, at: now(), attributes }); return this; }
  end(status = 'ok', attributes = {}) { if (!this.endedAt) { this.endedAt = now(); this.status = status; Object.assign(this.attributes, attributes); } return this; }
  snapshot() { return { id: this.id, traceId: this.traceId, parentId: this.parentId, name: this.name, status: this.status, durationMs: (this.endedAt ?? now()) - this.startedAt, attributes: redact({ ...this.attributes }), events: this.events.map((e) => ({ ...e, attributes: redact(e.attributes) })) }; }
}

export class TraceContext {
  constructor(options = {}) { this.maxSpans = Math.max(16, Number(options.maxSpans) || 1024); this.spans = []; }
  start(name, options = {}) { const span = new TraceSpan(name, options); this.spans.push(span); if (this.spans.length > this.maxSpans) this.spans.shift(); return span; }
  snapshot() { return this.spans.map((span) => span.snapshot()); }
  clear() { this.spans.length = 0; }
}
