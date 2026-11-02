'use strict';

import { redact } from '../internal/utils.js';

export class FrontendLifecycleInspector extends EventTarget {
  constructor() { super(); this.records = []; this.limit = 1000; }
  record(type, details = {}) {
    const safeDetails = redact({ ...details });
    const item = Object.freeze({ type, at: Date.now(), details: Object.freeze(safeDetails && typeof safeDetails === 'object' ? safeDetails : {}) });
    this.records.push(item);
    if (this.records.length > this.limit) this.records.splice(0, this.records.length - this.limit);
    try {
      const event = typeof CustomEvent === 'function' ? new CustomEvent('record', { detail: item }) : Object.assign(new Event('record'), { detail: item });
      this.dispatchEvent(event);
    } catch {}
    return item;
  }
  snapshot() { return Object.freeze([...this.records]); }
  clear() { this.records.length = 0; }
}
export default FrontendLifecycleInspector;
