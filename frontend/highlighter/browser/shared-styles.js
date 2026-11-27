'use strict';

import { applyCspNonce } from './TrustedDom.js';

export const DOCS_CODE_BASE_CSS = `
:host {
  display: block;
  margin: 1.5rem 0;
  position: relative;
  overflow: hidden;
  box-sizing: border-box;
  color: var(--rp-text);
  color-scheme: var(--rp-scheme, dark);
  background: radial-gradient(circle at 12% -20%, var(--rp-accent-soft), transparent 22rem), var(--rp-bg);
  border: 1px solid var(--rp-border);
  border-radius: .875rem;
  font-family: var(--rp-font);
  box-shadow: 0 .85rem 2.2rem var(--rp-shadow);
  transition: border-color 150ms ease, box-shadow 150ms ease, transform 150ms ease;
  contain: content;
}
:host(:focus-within) { border-color: var(--rp-accent); box-shadow: 0 0 0 .2rem var(--rp-focus), 0 .85rem 2.2rem var(--rp-shadow); }
:host([hidden]) { display: none !important; }
:host([collapsed]) pre { display: none; }
*, *::before, *::after { box-sizing: border-box; }
::selection { color: var(--rp-text); background: var(--rp-selection); }
.header { display:flex; justify-content:space-between; align-items:center; min-height:2.9rem; padding:.55rem .8rem .55rem .9rem; gap:.75rem; color:var(--rp-text); background:linear-gradient(90deg,var(--rp-accent-soft),transparent 34%),var(--rp-header); border-bottom:1px solid var(--rp-border); }
.title-group { display:flex; align-items:center; gap:.6rem; min-width:0; }
.lang-pill { flex:0 0 auto; padding:.24rem .52rem; color:var(--rp-accent); background:var(--rp-accent-soft); border:1px solid var(--rp-border); border-radius:999px; font-family:var(--rp-font); font-size:.67rem; font-weight:700; letter-spacing:.075em; line-height:1; text-transform:uppercase; }
.file-name { min-width:0; overflow:hidden; color:var(--rp-text); font-family:var(--rp-font); font-size:.76rem; font-weight:650; text-overflow:ellipsis; white-space:nowrap; }
.right { display:flex; align-items:center; justify-content:flex-end; gap:.45rem; min-width:0; }
.theme-label { max-width:11rem; overflow:hidden; color:var(--rp-muted); font-size:.69rem; text-overflow:ellipsis; white-space:nowrap; }
select.theme-picker, button.action { min-height:1.95rem; color:var(--rp-text); background:var(--rp-button-bg); border:1px solid var(--rp-border); border-radius:.5rem; font:600 .69rem/1 var(--rp-font); outline:none; transition:color 120ms ease,background 120ms ease,border-color 120ms ease,transform 120ms ease; }
select.theme-picker { max-width:11.5rem; padding:.36rem 1.8rem .36rem .52rem; }
button.action { cursor:pointer; padding:.42rem .58rem; user-select:none; }
button.action:hover, select.theme-picker:hover { color:var(--rp-accent); background:var(--rp-button-hover-bg); border-color:var(--rp-accent); transform:translateY(-1px); }
button.action:active { transform:translateY(0); }
button.action[data-state='success'] { color:var(--rp-success); border-color:var(--rp-success); background:var(--rp-accent-soft); }
button.action[data-state='error'] { color:var(--rp-danger); border-color:var(--rp-danger); }
button.action[aria-pressed='true'] { color:var(--rp-accent); border-color:var(--rp-accent); background:var(--rp-accent-soft); }
pre { margin:0; padding:1rem 1.05rem 1.1rem; overflow:auto; color:var(--rp-text); background:transparent; font-family:var(--rp-font); font-size:clamp(.78rem,.76rem + .12vw,.9rem); line-height:1.72; tab-size:2; white-space:pre; scrollbar-color:var(--rp-scrollbar-thumb) var(--rp-scrollbar-track); scrollbar-width:thin; unicode-bidi:plaintext; direction:ltr; }
pre::-webkit-scrollbar { width:.65rem; height:.65rem; }
pre::-webkit-scrollbar-track { background:var(--rp-scrollbar-track); }
pre::-webkit-scrollbar-thumb { background:var(--rp-scrollbar-thumb); border:.15rem solid transparent; border-radius:999px; background-clip:padding-box; }
:host([wrap]) pre { white-space:pre-wrap; overflow-wrap:anywhere; word-break:break-word; }
code { display:block; min-width:max-content; color:inherit; background:transparent; font:inherit; }
:host([wrap]) code { min-width:0; }
.rp-line { display:block; position:relative; min-height:1.72em; padding-inline:.28rem; border-left:2px solid transparent; }
.rp-line--hl { background:var(--rp-line-hl-bg); border-left-color:var(--rp-accent); border-radius:.35rem; }
.rp-line--added { background:color-mix(in srgb,var(--rp-success) 12%,transparent); border-left-color:var(--rp-success); }
.rp-line--removed { background:color-mix(in srgb,var(--rp-danger) 12%,transparent); border-left-color:var(--rp-danger); }
.rp-line--warning { background:color-mix(in srgb,var(--rp-c-constant) 14%,transparent); border-left-color:var(--rp-c-constant); }
.rp-line--error { background:color-mix(in srgb,var(--rp-danger) 18%,transparent); border-left-color:var(--rp-danger); text-decoration:underline wavy var(--rp-danger); text-decoration-thickness:1px; }
.rp-line--focused { opacity:1; }
.rp-line--dim { opacity:.42; }
.rp-line[data-annotation]::after { content:attr(data-annotation); float:right; margin-inline-start:1rem; padding:.08rem .35rem; color:var(--rp-muted); background:var(--rp-button-bg); border:1px solid var(--rp-border); border-radius:.35rem; font-size:.7em; font-style:normal; }
:host([ln]) .rp-line, :host([line-numbers]) .rp-line, :host([linenumbers]) .rp-line { padding-left:4.1em; }
:host([ln]) .rp-line::before, :host([line-numbers]) .rp-line::before, :host([linenumbers]) .rp-line::before { content:attr(data-line); position:absolute; left:0; width:3.25em; padding-right:.8em; color:var(--rp-c-linenumber); border-right:1px solid var(--rp-border); font-variant-numeric:tabular-nums; opacity:.9; text-align:right; user-select:none; }
.rp-token-comment { color:var(--rp-c-comment); font-style:italic; }
.rp-token-string { color:var(--rp-c-string); }
.rp-token-keyword { color:var(--rp-c-keyword); font-weight:600; }
.rp-token-variable { color:var(--rp-c-variable); }
.rp-token-func,.rp-token-function { color:var(--rp-c-func); }
.rp-token-classname,.rp-token-type,.rp-token-component { color:var(--rp-c-class); }
.rp-token-property { color:var(--rp-c-property); }
.rp-token-constant { color:var(--rp-c-constant); }
.rp-token-boolean { color:var(--rp-c-boolean); }
.rp-token-null { color:var(--rp-c-boolean); opacity:.92; }
.rp-token-number { color:var(--rp-c-number); }
.rp-token-operator { color:var(--rp-c-operator); }
.rp-token-punctuation { color:var(--rp-c-punctuation); opacity:.95; }
.rp-token-tag { color:var(--rp-c-tag); }
.rp-token-attr { color:var(--rp-c-attr); }
.rp-token-directive { color:var(--rp-c-directive); font-weight:600; }
.rp-token-echo { color:var(--rp-c-echo); }
.rp-token-live { color:var(--rp-c-live); font-weight:600; }
.status { position:absolute; width:1px; height:1px; padding:0; margin:-1px; overflow:hidden; clip:rect(0,0,0,0); white-space:nowrap; border:0; }
.loading { position:absolute; inset:2.9rem 0 auto; height:2px; overflow:hidden; opacity:0; pointer-events:none; }
.loading::before { content:''; display:block; width:35%; height:100%; background:var(--rp-accent); animation:rn-code-loading 1.1s ease-in-out infinite; }
:host([aria-busy='true']) .loading { opacity:1; }
@keyframes rn-code-loading { from { transform:translateX(-120%); } to { transform:translateX(340%); } }
@media (max-width:640px) { .header { align-items:flex-start; padding:.58rem .65rem; } .theme-label { display:none; } .file-name { max-width:38vw; } select.theme-picker { max-width:8.5rem; } button.action[data-secondary='true'] { display:none; } }
@media (prefers-reduced-motion:reduce) { :host, select.theme-picker, button.action, .loading::before { transition:none !important; animation:none !important; } }
@media (forced-colors:active) { :host { border:1px solid CanvasText; box-shadow:none; } button.action, select.theme-picker { border-color:ButtonText; } .rp-line--hl { outline:1px solid Highlight; } }
`;

let SHARED_SHEET = null;
export function applyDocsCodeSharedStyles(shadowRoot, host = null) {
  if (!shadowRoot) return null;
  if (typeof CSSStyleSheet === 'function' && typeof Document !== 'undefined' && 'adoptedStyleSheets' in Document.prototype) {
    if (!SHARED_SHEET) { SHARED_SHEET = new CSSStyleSheet(); SHARED_SHEET.replaceSync(DOCS_CODE_BASE_CSS); }
    if (!shadowRoot.adoptedStyleSheets.includes(SHARED_SHEET)) shadowRoot.adoptedStyleSheets = [...shadowRoot.adoptedStyleSheets, SHARED_SHEET];
    return null;
  }
  const style = document.createElement('style'); style.dataset.rnDocsCodeBase = '1'; applyCspNonce(style, host); style.textContent = DOCS_CODE_BASE_CSS; shadowRoot.prepend(style); return style;
}

export default DOCS_CODE_BASE_CSS;
