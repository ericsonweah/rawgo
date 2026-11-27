'use strict';

let INTERNAL_POLICY = undefined;

export function trustedTypesPolicy() {
  const configured = globalThis.RawNodeDocsCode?.trustedTypesPolicy
    || globalThis.RawNode?.codeHighlighter?.trustedTypesPolicy
    || null;
  if (configured && typeof configured.createHTML === 'function') return configured;
  if (INTERNAL_POLICY !== undefined) return INTERNAL_POLICY;
  const factory = globalThis.trustedTypes;
  if (!factory?.createPolicy) return (INTERNAL_POLICY = null);
  try {
    INTERNAL_POLICY = factory.createPolicy('rawnode-code-highlighter', {
      createHTML: (value) => String(value),
    });
  } catch {
    INTERNAL_POLICY = null;
  }
  return INTERNAL_POLICY;
}

/** Assign engine-generated or fully escaped markup through an application or internal Trusted Types policy. */
export function setTrustedHtml(target, html) {
  if (!target) return false;
  const value = String(html ?? '');
  const policy = trustedTypesPolicy();
  target.innerHTML = policy ? policy.createHTML(value) : value;
  return true;
}

export function cspNonce(host = null) {
  const explicit = host?.getAttribute?.('csp-nonce')
    || host?.getAttribute?.('nonce')
    || globalThis.RawNodeDocsCode?.cspNonce
    || globalThis.RawNode?.cspNonce
    || globalThis.$raw?.cspNonce
    || null;
  if (explicit) return String(explicit);
  try { return document.querySelector('meta[name="csp-nonce"]')?.content || ''; }
  catch { return ''; }
}

export function applyCspNonce(element, host = null) {
  const nonce = cspNonce(host);
  if (nonce && element?.setAttribute) element.setAttribute('nonce', nonce);
  return nonce;
}

export function setStyleText(styleElement, css, host = null) {
  if (!styleElement) return false;
  applyCspNonce(styleElement, host);
  styleElement.textContent = String(css ?? '');
  return true;
}

export function resetTrustedTypesPolicyForTesting() { INTERNAL_POLICY = undefined; }

export default Object.freeze({ trustedTypesPolicy, setTrustedHtml, cspNonce, applyCspNonce, setStyleText });
