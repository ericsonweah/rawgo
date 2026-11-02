
'use strict';

import { normalizeUrl } from '../internal/utils.js';
import { TrustedModule, isTrustedModule } from './TrustedValues.js';

export class ImportPolicy {
  constructor(options = {}) {
    this.manifest = new Map(Object.entries(options.manifest || {}));
    this.allowedOrigins = new Set(options.allowedOrigins || []);
    this.allowedPrefixes = (options.allowedPrefixes || ['/']).map(String);
    this.sameOrigin = options.sameOrigin !== false;
    this.buildId = options.buildId || null;
  }
  register(id, descriptor) { this.manifest.set(String(id), descriptor); return this; }
  resolve(input, options = {}) {
    let descriptor = input;
    if (typeof input === 'string' && this.manifest.has(input)) descriptor = this.manifest.get(input);
    if (isTrustedModule(descriptor)) return { id: options.id || null, url: String(descriptor), trusted: true };
    if (typeof descriptor === 'string') descriptor = { url: descriptor };
    if (!descriptor?.url) throw new Error(`Unknown or invalid module reference: ${String(input)}`);
    if (this.buildId && descriptor.buildId && descriptor.buildId !== this.buildId) throw new Error('Module build ID does not match the active application build.');
    const base = options.base || (typeof document !== 'undefined' ? document.baseURI : 'http://rawnode.local');
    const url = normalizeUrl(descriptor.url, base);
    const currentOrigin = typeof location !== 'undefined' ? location.origin : new URL(base).origin;
    if (this.sameOrigin && url.origin !== currentOrigin && !this.allowedOrigins.has(url.origin)) throw new Error(`Module origin is not allowed: ${url.origin}`);
    if (this.allowedPrefixes.length && !this.allowedPrefixes.some((prefix) => url.pathname.startsWith(prefix))) throw new Error(`Module path is not allowed: ${url.pathname}`);
    return { ...descriptor, id: descriptor.id || (typeof input === 'string' ? input : null), url: url.href };
  }
  trust(input, metadata) { const resolved = this.resolve(input); return new TrustedModule(resolved.url, { ...metadata, id: resolved.id }); }
  async import(input, options = {}) { const resolved = this.resolve(input, options); return import(/* @vite-ignore */ resolved.url); }
}
