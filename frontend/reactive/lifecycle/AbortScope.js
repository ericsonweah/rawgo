
'use strict';

import { composeAbortSignals } from '../internal/utils.js';

export class AbortScope {
  constructor({ parentSignal = null, timeoutMs = 0 } = {}) {
    this.controller = new AbortController();
    this.composed = composeAbortSignals([parentSignal, this.controller.signal]);
    this.signal = this.composed.signal;
    this.timeout = null;
    if (timeoutMs > 0) {
      this.timeout = setTimeout(() => this.abort(new Error(`Scope timed out after ${timeoutMs}ms`)), timeoutMs);
      this.timeout.unref?.();
    }
  }
  abort(reason = undefined) { if (!this.controller.signal.aborted) this.controller.abort(reason); }
  close(reason = undefined) { this.abort(reason); if (this.timeout) clearTimeout(this.timeout); this.composed.dispose(); }
  [Symbol.dispose]() { this.close(); }
}
