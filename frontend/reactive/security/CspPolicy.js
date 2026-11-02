
'use strict';

export class CspPolicy {
  constructor(options = {}) { this.nonce = options.nonce || null; this.strict = options.strict === true; this.allowEval = options.allowEval === true; this.trustedTypesPolicy = options.trustedTypesPolicy || 'rawnode-reactive'; }
  apply(element) { if (this.nonce && element?.setAttribute && ['SCRIPT', 'STYLE'].includes(element.tagName)) element.setAttribute('nonce', this.nonce); return element; }
  assertEvalAllowed() { if (this.strict && !this.allowEval) throw new Error('Dynamic code evaluation is disabled by the active CSP policy.'); }
  snapshot() { return { nonceConfigured: !!this.nonce, strict: this.strict, allowEval: this.allowEval, trustedTypesPolicy: this.trustedTypesPolicy }; }
}
