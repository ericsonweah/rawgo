'use strict';

import { DocsCode } from './DocsCode.js';

export class CodeTerminal extends DocsCode {
  connectedCallback() {
    if (!this.hasAttribute('lang')) {
      this.setAttribute('lang', 'bash');
    }
    super.connectedCallback();
  }
}

if (typeof customElements !== 'undefined' && !customElements.get('code-terminal')) {
  customElements.define('code-terminal', CodeTerminal);
}

export default CodeTerminal;
