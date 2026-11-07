'use strict';

import { resolveThemeKey } from '../themes.js';

const STORAGE_KEY = 'rawnode-docs-code-theme';

export class CodeThemeController extends EventTarget {
  constructor(options = {}) {
    super();
    this.storageKey = options.storageKey || STORAGE_KEY;
    this.channelName = options.channelName || 'rawnode.code-highlighter.theme';
    this.components = new Set();
    this.channel = null;
    this.started = false;
    this.theme = '';
    this._storageHandler = (event) => { if (event.key === this.storageKey && event.newValue) this.apply(event.newValue, { broadcast: false, persist: false, source: 'storage' }); };
  }

  start() {
    if (this.started) return this;
    this.started = true;
    try {
      if (typeof BroadcastChannel === 'function') {
        this.channel = new BroadcastChannel(this.channelName);
        this.channel.addEventListener('message', (event) => { if (event.data?.theme) this.apply(event.data.theme, { broadcast: false, persist: false, source: 'broadcast' }); });
      }
    } catch {}
    globalThis.addEventListener?.('storage', this._storageHandler);
    return this;
  }

  register(component) { this.start(); this.components.add(component); return () => this.unregister(component); }
  unregister(component) { this.components.delete(component); }

  set(theme, options = {}) { return this.apply(theme, { persist: options.persist !== false, broadcast: options.broadcast !== false, source: options.source || 'application' }); }

  apply(theme, options = {}) {
    const canonical = resolveThemeKey(theme, 'rawnode-auto');
    this.theme = canonical;
    if (options.persist) { try { localStorage.setItem(this.storageKey, canonical); } catch {} }
    if (options.broadcast && this.channel) { try { this.channel.postMessage({ theme: canonical, at: Date.now() }); } catch {} }
    for (const component of [...this.components]) {
      if (!component?.isConnected) { this.components.delete(component); continue; }
      if (component.hasAttribute?.('theme-lock')) continue;
      component.applyCoordinatedTheme?.(canonical, options.source || 'controller');
    }
    const event = new CustomEvent('rawnode:code:theme-change', { detail: { theme: canonical, source: options.source || 'controller' } });
    this.dispatchEvent(event);
    globalThis.document?.dispatchEvent?.(new CustomEvent('rawnode:code:theme-change', { detail: event.detail }));
    return canonical;
  }

  snapshot() { return Object.freeze({ started: this.started, theme: this.theme || null, components: this.components.size, transport: this.channel ? 'broadcast-channel' : 'storage' }); }
  close() { this.channel?.close?.(); this.channel = null; globalThis.removeEventListener?.('storage', this._storageHandler); this.components.clear(); this.started = false; }
}

export const codeThemeController = new CodeThemeController();
export default codeThemeController;
