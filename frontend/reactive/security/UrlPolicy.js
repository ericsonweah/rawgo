
'use strict';

import { TrustedUrl, isTrustedUrl } from './TrustedValues.js';

const CONTROL = /[\u0000-\u001F\u007F-\u009F]/g;
const DANGEROUS = /^(?:javascript|vbscript|file|filesystem):/i;

export class UrlPolicy {
  constructor(options = {}) {
    this.allowedProtocols = new Set((options.allowedProtocols || ['http:', 'https:', 'mailto:', 'tel:', 'ws:', 'wss:']).map((v) => String(v).toLowerCase().replace(/:?$/, ':')));
    this.allowedOrigins = options.allowedOrigins ? new Set(options.allowedOrigins.map(String)) : null;
    this.allowRelative = options.allowRelative !== false;
    this.allowDataImages = options.allowDataImages === true;
    this.allowBlob = options.allowBlob === true;
    this.fallback = options.fallback ?? null;
  }
  sanitize(value, options = {}) {
    if (isTrustedUrl(value)) return String(value);
    let raw = String(value ?? '').replace(CONTROL, '').trim();
    if (!raw) return options.fallback ?? this.fallback;
    const compact = raw.replace(/\s+/g, '').toLowerCase();
    if (DANGEROUS.test(compact)) return options.fallback ?? this.fallback;
    if (compact.startsWith('data:')) {
      return this.allowDataImages && /^data:image\/(?:png|gif|jpeg|webp|avif);/i.test(compact) ? raw : (options.fallback ?? this.fallback);
    }
    if (compact.startsWith('blob:') && !this.allowBlob) return options.fallback ?? this.fallback;
    if (/^\/(?:\/|\\)/.test(raw)) return options.fallback ?? this.fallback;
    if (/^(?:#|\.\.?\/|\/(?!\/|\\))/.test(raw)) return this.allowRelative ? raw : (options.fallback ?? this.fallback);
    try {
      const url = new URL(raw, options.base || (typeof document !== 'undefined' ? document.baseURI : 'http://rawnode.local'));
      if (!this.allowedProtocols.has(url.protocol.toLowerCase())) return options.fallback ?? this.fallback;
      if (this.allowedOrigins && !this.allowedOrigins.has(url.origin)) return options.fallback ?? this.fallback;
      return raw;
    } catch { return options.fallback ?? this.fallback; }
  }
  trust(value, metadata) { const safe = this.sanitize(value); if (safe == null) throw new Error('URL rejected by policy.'); return new TrustedUrl(safe, metadata); }
}
