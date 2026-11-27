'use strict';

import { DocsCode } from './DocsCode.js';

export class CodeFile extends DocsCode {
  connectedCallback() {
    if (!this.hasAttribute('line-numbers') && !this.hasAttribute('ln')) {
      this.setAttribute('line-numbers', '');
    }
    super.connectedCallback();
  }
}

if (typeof customElements !== 'undefined' && !customElements.get('code-file')) {
  customElements.define('code-file', CodeFile);
}

export default CodeFile;
