
'use strict';

import { ReactiveError } from './RuntimeError.js';
import { redact } from '../internal/utils.js';

export class RuntimeErrorHandler {
  constructor(options = {}) { this.limit = Math.max(0, Number(options.historyLimit) || 256); this.throwUnhandled = options.throwUnhandled === true; this.reporter = options.reporter || null; this.history = []; }
  handle(error, context = {}) {
    const normalized = error instanceof ReactiveError
      ? (() => { error.details = redact(error.details ?? context.details ?? null); return error; })()
      : new ReactiveError(error?.message || String(error), { cause: error, code: context.code, subsystem: context.subsystem, operation: context.operation, runtimeId: context.runtimeId, navigationId: context.navigationId, componentId: context.componentId, details: redact(context.details || null) });
    const entry = { at: new Date().toISOString(), error: normalized.toJSON(), stack: normalized.stack };
    if (this.limit) { this.history.push(entry); if (this.history.length > this.limit) this.history.shift(); }
    try { this.reporter?.(normalized, redact(context)); } catch {}
    if (this.throwUnhandled && context.handled !== true) throw normalized;
    globalThis.console?.error?.(`[rawnode-reactive:${normalized.subsystem}]`, normalized);
    return normalized;
  }
  snapshot() { return this.history.slice(); }
  clear() { this.history.length = 0; }
}
