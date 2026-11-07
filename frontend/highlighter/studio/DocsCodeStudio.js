'use strict';

import DocsCode from '../../components/DocsCode.js';
import { listLanguages, tokenizeDetailed } from '../engine.js';
import { listThemeKeys, getTheme } from '../themes.js';
import { applyCspNonce, setTrustedHtml } from '../browser/TrustedDom.js';

const BaseElement = typeof HTMLElement === 'function' ? HTMLElement : class {};

export default class DocsCodeStudio extends BaseElement {
  constructor() {
    super();
    if (!this.shadowRoot) {
      this.attachShadow({ mode: 'open' });
    }
    this._source = `<section class="card">\n  <h2>{{ title }}</h2>\n  @if ($ready)\n    <button r-on:click="save">Save</button>\n  @endif\n</section>`;
  }
  connectedCallback() { this.render(); }
  render() {
    const languages = listLanguages(); const themes = listThemeKeys();
    setTrustedHtml(this.shadowRoot, `<style>
      :host{display:block;color:#d8dee7;background:#0b111a;border:1px solid rgba(112,135,156,.28);border-radius:1rem;padding:1rem;font:14px/1.5 system-ui,sans-serif}.grid{display:grid;grid-template-columns:minmax(18rem,.8fr) minmax(20rem,1.2fr);gap:1rem}.controls{display:grid;gap:.7rem;align-content:start}textarea{min-height:22rem;resize:vertical}textarea,select{width:100%;color:#d8dee7;background:#101823;border:1px solid rgba(112,135,156,.35);border-radius:.55rem;padding:.65rem;font:13px/1.55 ui-monospace,monospace}.row{display:grid;grid-template-columns:1fr 1fr;gap:.6rem}pre{max-height:18rem;overflow:auto;margin:0;padding:.8rem;background:#080d14;border-radius:.55rem;font:12px/1.5 ui-monospace,monospace}.summary{display:flex;gap:.8rem;color:#8fa0b4;font-size:.8rem}@media(max-width:850px){.grid{grid-template-columns:1fr}}</style>
      <div class="grid"><div class="controls"><div class="row"><label>Language<select data-language>${languages.map((item)=>`<option value="${escapeAttr(item.name)}"${item.name==='rawpress'?' selected':''}>${escapeHtml(item.name)}</option>`).join('')}</select></label><label>Theme<select data-theme>${themes.map((key)=>`<option value="${escapeAttr(key)}">${escapeHtml(getTheme(key)?.name||key)}</option>`).join('')}</select></label></div><label>Source<textarea spellcheck="false">${escapeHtml(this._source)}</textarea></label><div class="summary"><span data-bytes></span><span data-tokens></span><span data-time></span></div><pre data-inspector></pre></div><div><docs-code lang="rawpress" theme="rawnode-auto" line-numbers picker toolbar="copy,wrap,collapse,download"><script type="text/plain"></script></docs-code></div></div>`);
    applyCspNonce(this.shadowRoot.querySelector('style'), this);
    this._textarea=this.shadowRoot.querySelector('textarea');this._language=this.shadowRoot.querySelector('[data-language]');this._theme=this.shadowRoot.querySelector('[data-theme]');this._preview=this.shadowRoot.querySelector('docs-code');
    for(const node of [this._textarea,this._language,this._theme]) node.addEventListener('input',()=>this.update());
    this.update();
  }
  update(){const source=this._textarea.value;const language=this._language.value;const theme=this._theme.value;this._preview.setSource(source);this._preview.setAttribute('lang',language);this._preview.setAttribute('theme',theme);const result=tokenizeDetailed(source,language,{includeTokens:true});this.shadowRoot.querySelector('[data-bytes]').textContent=`${result.sourceBytes} bytes`;this.shadowRoot.querySelector('[data-tokens]').textContent=`${result.tokens.length} tokens`;this.shadowRoot.querySelector('[data-time]').textContent=`${result.durationMs.toFixed(2)} ms`;this.shadowRoot.querySelector('[data-inspector]').textContent=JSON.stringify(result.tokens.slice(0,250),null,2);}
}
function escapeHtml(value){return String(value??'').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;');}
function escapeAttr(value){return escapeHtml(value).replace(/"/g,'&quot;');}
if(typeof window!=='undefined'&&window.customElements&&!window.customElements.get('docs-code-studio'))window.customElements.define('docs-code-studio',DocsCodeStudio);
