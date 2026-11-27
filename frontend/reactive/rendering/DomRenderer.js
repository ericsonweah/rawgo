
'use strict';

import { MorphCoordinator } from './MorphCoordinator.js';
import { DomSanitizer } from '../security/DomSanitizer.js';
export class DomRenderer {
  constructor(options = {}) {
    this.morpher = options.morpher || new MorphCoordinator(options);
    this.sanitizer = options.security?.dom || this.morpher?.security?.dom || new DomSanitizer();
  }
  async render(target, value, options = {}) {
    if (typeof target === 'string' && value && typeof value === 'object' && value.nodeType != null) {
      [target, value] = [value, target];
    }
    if (options.morph && target.firstChild) return this.morpher.morph(target.firstChild, value, options);
    if (value?.nodeType != null) target.replaceChildren(value);
    else if (typeof value === 'string' && value.trim().startsWith('<')) {
      const sanitizer = options.security?.dom || this.morpher?.security?.dom || this.sanitizer;
      const html = options.sanitize === false ? value : (sanitizer ? sanitizer.sanitize(value) : value);
      const template = target.ownerDocument.createElement('template');
      template.innerHTML = html;
      target.replaceChildren(template.content.cloneNode(true));
    } else target.textContent = value == null ? '' : String(value);
    return target;
  }
}
