
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { createId } from '../internal/utils.js';

export class CrossTabBus extends EventBus {
  constructor(name = 'rawnode-reactive', options = {}) {
    super(options);
    this.id = createId('tab');
    this.name = name;
    this.channel = typeof BroadcastChannel === 'function' ? new BroadcastChannel(name) : null;
    try { this.storage = options.storage || globalThis.localStorage || null; } catch { this.storage = null; }
    this.storageKey = `__rn_bus:${name}`;
    if (this.channel) this.channel.onmessage = (event) => this._receive(event.data);
    else if (typeof window !== 'undefined') {
      this._onStorage = (event) => {
        if (event.key === this.storageKey && event.newValue) {
          try { this._receive(JSON.parse(event.newValue)); } catch {}
        }
      };
      window.addEventListener('storage', this._onStorage);
    }
  }
  publish(type, payload) {
    const message = { id: createId('message'), source: this.id, type, payload, at: Date.now() };
    if (this.channel) this.channel.postMessage(message);
    else if (this.storage) {
      try {
        this.storage.setItem(this.storageKey, JSON.stringify(message));
        this.storage.removeItem(this.storageKey);
      } catch {}
    }
    this.emit(type, payload, message);
    return message;
  }
  _receive(message) { if (!message || message.source === this.id) return; this.emit(message.type, message.payload, message); this.emit('message', message); }
  close() { this.channel?.close?.(); if (typeof window !== 'undefined' && this._onStorage) window.removeEventListener('storage', this._onStorage); super.close(); }
}
