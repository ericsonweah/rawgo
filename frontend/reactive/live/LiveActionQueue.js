
'use strict';

import { byteLength } from '../internal/utils.js';

export class LiveActionQueue {
  constructor(options = {}) { this.maxItems = Math.max(1, Number(options.maxItems) || 1000); this.maxBytes = Math.max(1024, Number(options.maxBytes) || 2 * 1024 * 1024); this.overflow = options.overflow || 'reject'; this.items = []; this.bytes = 0; }
  push(value, ackId = null, onDrop = null) {
    const bytes = byteLength(value);
    if (bytes > this.maxBytes) throw new Error('Live packet exceeds queue byte limit.');
    while (this.items.length >= this.maxItems || this.bytes + bytes > this.maxBytes) {
      if (this.overflow !== 'drop-oldest') return false;
      const removed = this.items.shift();
      this.bytes -= removed.bytes;
      if (typeof onDrop === 'function') onDrop(removed);
    }
    this.items.push({ value, bytes, ackId });
    this.bytes += bytes;
    return true;
  }
  removeByAckId(ackId) {
    if (!ackId) return false;
    let removed = false;
    for (let index = this.items.length - 1; index >= 0; index -= 1) {
      if (this.items[index].ackId === ackId) {
        const [item] = this.items.splice(index, 1);
        this.bytes = Math.max(0, this.bytes - item.bytes);
        removed = true;
      }
    }
    return removed;
  }
  shift() { const item = this.items.shift(); if (!item) return undefined; this.bytes -= item.bytes; return item.value; }
  clear() { this.items.length = 0; this.bytes = 0; }
  get length() { return this.items.length; }
  snapshot() { return { items: this.items.length, bytes: this.bytes, maxItems: this.maxItems, maxBytes: this.maxBytes }; }
}
