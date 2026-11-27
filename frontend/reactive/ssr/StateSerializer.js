
'use strict';

import { byteLength } from '../internal/utils.js';
import { StateSanitizer } from '../security/StateSanitizer.js';

export class StateSerializer {
  constructor(options = {}) { this.version = options.version || 1; this.buildId = options.buildId || null; this.sanitizer = options.sanitizer || new StateSanitizer({ mode: 'throw', ...options }); this.maxBytes = Number(options.maxBytes) || 2 * 1024 * 1024; }
  serialize(value, metadata = {}) { const payload = { version: this.version, buildId: this.buildId, createdAt: Date.now(), metadata, state: this.sanitizer.sanitize(value) }; const json = JSON.stringify(payload).replace(/</g, '\\u003c').replace(/\u2028/g, '\\u2028').replace(/\u2029/g, '\\u2029'); if (byteLength(json) > this.maxBytes) throw new Error('SSR state exceeds configured limit.'); return json; }
  deserialize(input) { const payload = typeof input === 'string' ? JSON.parse(input) : input; if (payload.version !== this.version) throw new Error(`Unsupported state version: ${payload.version}`); if (this.buildId && payload.buildId && payload.buildId !== this.buildId) throw new Error('Serialized state build ID does not match.'); return payload; }
  script(value, options = {}) { const id = options.id || '__RAWNODE_STATE__'; const nonce = options.nonce ? ` nonce="${escapeAttribute(options.nonce)}"` : ''; return `<script type="application/json" id="${escapeAttribute(id)}"${nonce}>${this.serialize(value, options.metadata)}</script>`; }
}
function escapeAttribute(value) { return String(value).replace(/[&"<>]/g, (c) => ({ '&': '&amp;', '"': '&quot;', '<': '&lt;', '>': '&gt;' })[c]); }
