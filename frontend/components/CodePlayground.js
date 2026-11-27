'use strict';

import { DocsCode } from './DocsCode.js';

export class CodePlayground extends DocsCode {
  connectedCallback() {
    if (!this.hasAttribute('picker')) {
      this.setAttribute('picker', '');
    }
    super.connectedCallback();
  }
}

if (typeof customElements !== 'undefined' && !customElements.get('code-playground')) {
  customElements.define('code-playground', CodePlayground);
}

export default CodePlayground;
