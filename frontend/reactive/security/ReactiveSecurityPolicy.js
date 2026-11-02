
'use strict';

import { DomSanitizer } from './DomSanitizer.js';
import { UrlPolicy } from './UrlPolicy.js';
import { ImportPolicy } from './ImportPolicy.js';
import { StateSanitizer } from './StateSanitizer.js';
import { CspPolicy } from './CspPolicy.js';
import { TrustedHtml, TrustedModule, TrustedStyle, TrustedUrl } from './TrustedValues.js';

export class ReactiveSecurityPolicy {
  constructor(options = {}) {
    this.profile = options.profile || 'compat';
    const strict = this.profile === 'strict' || options.strict === true;
    this.urls = new UrlPolicy(options.urls || {});
    this.imports = new ImportPolicy({ ...(options.imports || {}), sameOrigin: options.imports?.sameOrigin ?? true });
    this.state = new StateSanitizer({ mode: strict ? 'throw' : 'strip', ...(options.state || {}) });
    this.csp = new CspPolicy({ strict, ...(options.csp || {}) });
    this.dom = new DomSanitizer({ urlPolicy: this.urls, ...(options.dom || {}) });
    this.requireTrustedHtml = options.requireTrustedHtml ?? strict;
  }
  html(value, metadata) { return new TrustedHtml(this.dom.sanitize(value), metadata); }
  module(value, metadata) { const resolved = this.imports.resolve(value); return new TrustedModule(resolved.url, metadata); }
  style(value, metadata) {
    const raw = String(value ?? '');
    if (/(?:expression\s*\(|javascript\s*:|vbscript\s*:|-moz-binding\s*:|behavior\s*:|@import\b)/i.test(raw)) {
      throw new Error('Style rejected by security policy.');
    }
    return new TrustedStyle(raw, metadata);
  }
  url(value, metadata) { const safe = this.urls.sanitize(value); if (safe == null) throw new Error('URL rejected by policy.'); return new TrustedUrl(safe, metadata); }
  raw(value) { if (this.requireTrustedHtml && !(value instanceof TrustedHtml)) throw new Error('Raw HTML requires a TrustedHtml value.'); return String(value); }
  trustedHtml(value, metadata) { return this.html(value, metadata); }
  trustedModule(value, metadata) { return this.module(value, metadata); }
  trustedStyle(value, metadata) { return this.style(value, metadata); }
  trustedUrl(value, metadata) { return this.url(value, metadata); }
  snapshot() { return { profile: this.profile, requireTrustedHtml: this.requireTrustedHtml, csp: this.csp.snapshot(), importManifestEntries: this.imports.manifest.size }; }
}
