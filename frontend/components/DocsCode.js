'use strict';

import { highlight, parseHighlightLines } from '../highlighter/engine.js';
import {
  applyScopeStylesCss,
  getTheme,
  listThemeKeys,
  resolveThemeKey,
} from '../highlighter/themes.js';
import { applyDocsCodeSharedStyles } from '../highlighter/browser/shared-styles.js';
import { applyCspNonce, setTrustedHtml } from '../highlighter/browser/TrustedDom.js';
import { codeThemeController } from '../highlighter/browser/CodeThemeController.js';

function buildThemeCssVars(themeObj) {
  const c = themeObj?.colors || {};
  const font = themeObj?.font || "'Fira Code', ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace";
  return `:host {
    --rp-font: ${font};
    --rp-bg: ${c.bg || '#1e1e1e'};
    --rp-header: ${c.header || '#252526'};
    --rp-border: ${c.border || '#454545'};
    --rp-text: ${c.text || '#d4d4d4'};
    --rp-c-comment: ${c.comment || '#6a9955'};
    --rp-c-string: ${c.string || '#ce9178'};
    --rp-c-keyword: ${c.keyword || '#569cd6'};
    --rp-c-variable: ${c.variable || '#9cdcfe'};
    --rp-c-func: ${c.func || '#dcdcaa'};
    --rp-c-class: ${c.class || '#4ec9b0'};
    --rp-c-property: ${c.property || '#9cdcfe'};
    --rp-c-constant: ${c.constant || '#4fc1ff'};
    --rp-c-boolean: ${c.boolean || '#569cd6'};
    --rp-c-number: ${c.number || '#b5cea8'};
    --rp-c-operator: ${c.operator || '#d4d4d4'};
    --rp-c-punctuation: ${c.punctuation || '#d4d4d4'};
    --rp-c-tag: ${c.tag || '#569cd6'};
    --rp-c-attr: ${c.attr || '#9cdcfe'};
    --rp-c-directive: ${c.directive || '#c586c0'};
    --rp-c-echo: ${c.echo || '#dcdcaa'};
    --rp-c-live: ${c.live || '#4ec9b0'};
    --rp-c-linenumber: ${c.lineNumber || 'rgba(255,255,255,0.35)'};
    --rp-line-hl-bg: ${c.lineHighlight || 'rgba(255,255,255,0.05)'};
    --rp-accent: ${c.accent || '#69b957'};
    --rp-accent-soft: ${c.accentSoft || 'rgba(105,185,87,0.12)'};
    --rp-muted: ${c.muted || '#8b96a5'};
    --rp-selection: ${c.selection || 'rgba(105,185,87,0.24)'};
    --rp-focus: ${c.focus || 'rgba(105,185,87,0.42)'};
    --rp-shadow: ${c.shadow || 'rgba(0,0,0,0.30)'};
    --rp-button-bg: ${c.buttonBg || 'rgba(255,255,255,0.025)'};
    --rp-button-hover-bg: ${c.buttonHoverBg || 'rgba(105,185,87,0.12)'};
    --rp-scrollbar-thumb: ${c.scrollbarThumb || 'rgba(105,185,87,0.30)'};
    --rp-scrollbar-track: ${c.scrollbarTrack || 'transparent'};
    --rp-success: ${c.success || '#7fc466'};
    --rp-danger: ${c.danger || '#ff7b72'};
  }`;
}

function escapeHtml(value) {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#039;');
}

const BaseElement = typeof HTMLElement === 'function' ? HTMLElement : class {};

export class DocsCode extends BaseElement {
  static observedAttributes = [
    'lang',
    'language',
    'theme',
    'title',
    'filename',
    'line-numbers',
    'ln',
    'wrap',
    'collapsed',
    'highlight-lines',
    'picker',
    'toolbar',
  ];

  constructor() {
    super();
    // Reuse a pre-rendered Declarative Shadow Root if present; only attach if absent.
    if (!this.shadowRoot) {
      this.attachShadow({ mode: 'open' });
    }
    this._source = null;
    this._unregisterTheme = null;
    this._abort = null;
  }

  get lang() {
    return this.getAttribute('lang') || this.getAttribute('language') || 'text';
  }
  set lang(value) {
    if (value) this.setAttribute('lang', String(value));
    else this.removeAttribute('lang');
  }

  get theme() {
    return resolveThemeKey(this.getAttribute('theme') || 'vs-modern', 'vs-modern');
  }
  set theme(value) {
    if (value) this.setAttribute('theme', String(value));
    else this.removeAttribute('theme');
  }

  connectedCallback() {
    this._unregisterTheme?.();
    this._unregisterTheme = codeThemeController.register(this);
    if (this._source === null) {
      this._source = this._extractInitialSource();
    }
    this.render();
  }

  disconnectedCallback() {
    this._unregisterTheme?.();
    this._unregisterTheme = null;
    this._abort?.abort();
    this._abort = null;
  }

  attributeChangedCallback(name, oldValue, newValue) {
    if (oldValue === newValue || !this.isConnected) return;
    this.render();
  }

  setSource(code) {
    this._source = String(code ?? '');
    if (this.isConnected) this.render();
    return this;
  }

  getSource() {
    if (this._source !== null) return this._source;
    return this._extractInitialSource();
  }

  applyCoordinatedTheme(themeKey) {
    if (this.hasAttribute('theme-lock')) return;
    this.setAttribute('theme', themeKey);
  }

  async reconcile() {
    this.render();
    return this;
  }

  async refresh() {
    this.render();
    return this;
  }

  _extractInitialSource() {
    const script = this.querySelector('script[type="text/plain"]');
    if (script) return script.textContent || '';
    const code = this.querySelector('code, pre');
    if (code) return code.textContent || '';
    return this.textContent || '';
  }

  render() {
    if (!this.shadowRoot) return;
    this._abort?.abort();
    this._abort = new AbortController();
    const { signal } = this._abort;

    const source = this.getSource();
    const lang = this.lang;
    const themeKey = this.theme;
    const themeObj = getTheme(themeKey) || getTheme('vs-modern');
    const varsCss = buildThemeCssVars(themeObj);
    const scopeCss = applyScopeStylesCss(themeObj);
    const showLineNumbers =
      this.hasAttribute('line-numbers') ||
      this.hasAttribute('ln') ||
      this.hasAttribute('linenumbers');
    const highlightSpec = this.getAttribute('highlight-lines') || '';
    const hlSet = highlightSpec ? parseHighlightLines(highlightSpec) : null;
    const highlightedHtml = highlight(source, lang, {
      lineNumbers: showLineNumbers,
      wrapLines: true,
      highlightLines: hlSet,
    });

    const title = this.getAttribute('title') || this.getAttribute('filename') || '';
    const showPicker = this.hasAttribute('picker');
    const toolbarSpec = (this.getAttribute('toolbar') || 'copy').split(',').map((s) => s.trim().toLowerCase()).filter(Boolean);

    const pickerHtml = showPicker
      ? `<select class="theme-picker" aria-label="Code theme">${listThemeKeys()
          .map(
            (k) =>
              `<option value="${escapeHtml(k)}"${k === themeKey ? ' selected' : ''}>${escapeHtml(
                getTheme(k)?.name || k
              )}</option>`
          )
          .join('')}</select>`
      : '';

    const actionsHtml = toolbarSpec
      .map((action) => {
        if (action === 'copy') return `<button type="button" class="action" data-action="copy">Copy</button>`;
        if (action === 'wrap')
          return `<button type="button" class="action" data-action="wrap" aria-pressed="${
            this.hasAttribute('wrap') ? 'true' : 'false'
          }">Wrap</button>`;
        if (action === 'collapse')
          return `<button type="button" class="action" data-action="collapse" aria-pressed="${
            this.hasAttribute('collapsed') ? 'true' : 'false'
          }">Collapse</button>`;
        if (action === 'download') return `<button type="button" class="action" data-action="download">Download</button>`;
        return '';
      })
      .join('');

    setTrustedHtml(
      this.shadowRoot,
      `<style data-rn-theme-vars>${varsCss}\n${scopeCss}</style>
      <div class="header" part="header">
        <div class="title-group">
          <span class="lang-pill">${escapeHtml(lang)}</span>
          ${title ? `<span class="file-name">${escapeHtml(title)}</span>` : ''}
        </div>
        <div class="right">
          ${pickerHtml}
          ${actionsHtml}
        </div>
      </div>
      <div class="loading" aria-hidden="true"></div>
      <pre part="pre"><code part="code">${highlightedHtml}</code></pre>
      <div class="status" role="status" aria-live="polite"></div>`
    );

    applyDocsCodeSharedStyles(this.shadowRoot, this);
    const styleEl = this.shadowRoot.querySelector('style[data-rn-theme-vars]');
    if (styleEl) applyCspNonce(styleEl, this);

    const picker = this.shadowRoot.querySelector('select.theme-picker');
    if (picker) {
      picker.addEventListener(
        'change',
        () => {
          codeThemeController.set(picker.value);
          this.setAttribute('theme', picker.value);
        },
        { signal }
      );
    }

    this.shadowRoot.querySelectorAll('button.action').forEach((btn) => {
      btn.addEventListener(
        'click',
        async () => {
          const action = btn.dataset.action;
          if (action === 'copy') {
            try {
              await navigator.clipboard?.writeText?.(this.getSource());
              btn.dataset.state = 'success';
              btn.textContent = 'Copied';
              setTimeout(() => {
                btn.dataset.state = '';
                btn.textContent = 'Copy';
              }, 1200);
            } catch {
              btn.dataset.state = 'error';
            }
          } else if (action === 'wrap') {
            this.toggleAttribute('wrap');
          } else if (action === 'collapse') {
            this.toggleAttribute('collapsed');
          }
        },
        { signal }
      );
    });
  }
}

if (typeof customElements !== 'undefined' && !customElements.get('docs-code')) {
  customElements.define('docs-code', DocsCode);
}

export default DocsCode;
