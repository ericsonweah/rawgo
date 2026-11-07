'use strict';

import { DocsCode } from './DocsCode.js';

export class CodeDiff extends DocsCode {
  connectedCallback() {
    if (!this.hasAttribute('lang')) {
      this.setAttribute('lang', 'diff');
    }
    super.connectedCallback();
  }
}

if (typeof customElements !== 'undefined' && !customElements.get('code-diff')) {
  customElements.define('code-diff', CodeDiff);
}

export default CodeDiff;
