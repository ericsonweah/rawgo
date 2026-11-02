
'use strict';

import { TrustedHtml, isTrustedHtml } from './TrustedValues.js';
import { UrlPolicy } from './UrlPolicy.js';
import { byteLength } from '../internal/utils.js';

const BLOCKED_TAGS = new Set(['SCRIPT', 'IFRAME', 'OBJECT', 'EMBED', 'BASE', 'META', 'LINK', 'APPLET', 'FOREIGNOBJECT', 'ANIMATE', 'SET', 'ANIMATETRANSFORM', 'MACTION']);
const URL_ATTRS = new Set(['href', 'src', 'action', 'formaction', 'poster', 'xlink:href', 'data', 'ping']);

export class DomSanitizer {
  constructor(options = {}) {
    this.urlPolicy = options.urlPolicy || new UrlPolicy(options.urls);
    this.sanitizeHtml = options.sanitizeHtml || null;
    this.allowStyles = options.allowStyles === true;
    this.allowCustomElements = options.allowCustomElements !== false;
    this.maxHtmlBytes = Number(options.maxHtmlBytes) || 2 * 1024 * 1024;
  }
  sanitize(input, options = {}) {
    if (isTrustedHtml(input) && options.revalidate !== true) return String(input);
    const html = String(input ?? '');
    if (byteLength(html) > this.maxHtmlBytes) throw new Error('HTML exceeds configured sanitizer limit.');
    if (this.sanitizeHtml) {
      const result = this.sanitizeHtml(html, options);
      if (typeof result !== 'string') throw new TypeError('Injected sanitizeHtml must return a string synchronously.');
      return result;
    }
    // Node has no native HTML parser. Regex removal cannot sanitize HTML safely.
    // Preserve content as escaped text unless the host injects a trusted sanitizer.
    if (typeof document === 'undefined') return html.replace(/[&<>"']/g, character => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[character]));
    const template = document.createElement('template'); template.innerHTML = html;
    const walker = document.createTreeWalker(template.content, NodeFilter.SHOW_ELEMENT);
    const remove = [];
    while (walker.nextNode()) {
      const element = walker.currentNode;
      const tagName = String(element.tagName || '').toUpperCase();
      if (BLOCKED_TAGS.has(tagName) || (!this.allowStyles && tagName === 'STYLE')) { remove.push(element); continue; }
      if (!this.allowCustomElements && tagName.includes('-')) { remove.push(element); continue; }
      for (const attribute of [...element.attributes]) {
        const name = attribute.name.toLowerCase();
        if (name.startsWith('on') || name === 'srcdoc' || (!this.allowStyles && name === 'style')) { element.removeAttribute(attribute.name); continue; }
        if (name === 'srcset') {
          const candidates = String(attribute.value || '').split(',').map((part) => part.trim()).filter(Boolean);
          const safeCandidates = [];
          for (const candidate of candidates) {
            const [urlPart, ...descriptorParts] = candidate.split(/\s+/);
            const safeUrl = this.urlPolicy.sanitize(urlPart, { base: document.baseURI, fallback: null });
            if (safeUrl != null) safeCandidates.push([safeUrl, ...descriptorParts].join(' '));
          }
          if (!safeCandidates.length) element.removeAttribute(attribute.name);
          else element.setAttribute(attribute.name, safeCandidates.join(', '));
          continue;
        }
        if (URL_ATTRS.has(name)) {
          const safe = this.urlPolicy.sanitize(attribute.value, { base: document.baseURI, fallback: null });
          if (safe == null) element.removeAttribute(attribute.name); else element.setAttribute(attribute.name, safe);
        }
      }
    }
    for (const element of remove) element.remove();
    return template.innerHTML;
  }
  trusted(input, metadata = null) { return new TrustedHtml(this.sanitize(input), metadata); }
}
