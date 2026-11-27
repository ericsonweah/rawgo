
'use strict';

export class StringRenderer {
  constructor(options = {}) { this.security = options.security || null; }
  async render(value, context = {}) { let output = typeof value === 'function' ? await value(context) : await value; if (output == null) return ''; if (typeof output === 'string') return output; if (typeof output?.toHTML === 'function') return output.toHTML(); if (typeof output?.outerHTML === 'string') return output.outerHTML; return escapeHtml(String(output)); }
}
function escapeHtml(value) { return value.replace(/[&<>"']/g, (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[char]); }
