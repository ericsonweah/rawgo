// resources/assets/js/editor/RawEditor.js

import DocsCode from '../components/DocsCode.js';
import { RawEditorState } from './RawEditorState.js';
import {
  createClientId,
  updateBlockOperation,
  insertBlockOperation,
  removeBlockOperation,
  applyClientOperation,
} from './operations.js';
import { EditorRealtimeClient } from './EditorRealtimeClient.js';
if (typeof customElements !== 'undefined' && !customElements.get('docs-code')) {
  customElements.define('docs-code', DocsCode);
}

function escapeHtml(value) {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#039;');
}

function escapeAttr(value) {
  return escapeHtml(value).replace(/`/g, '&#096;');
}

function escapeScriptText(value) {
  return String(value ?? '').replace(/<\/script/gi, '<\\/script');
}

function blockText(block) {
  return Array.isArray(block?.children)
    ? block.children.map((child) => child?.text || '').join('')
    : '';
}

function textChildren(text) {
  return [{ text: String(text ?? '') }];
}

function debounce(fn, ms) {
  let timer = null;

  return (...args) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), ms);
  };
}

const BaseElement = typeof HTMLElement === 'function' ? HTMLElement : class {};

export class RawEditor extends BaseElement {
   static get observedAttributes() {
    return ['document-id', 'endpoint', 'readonly', 'realtime', 'realtime-url', 'actor-id'];
  }

  constructor() {
    super();

    if (!this.shadowRoot) {
      this.attachShadow({ mode: 'open' });
    }

    this.state = new RawEditorState(null);
       this.endpoint = '';
    this.documentId = '';
    this.readonly = false;
    this.pending = new Map();

    this.clientId = createClientId('client');
    this.actorId = '';
    this.realtimeEnabled = false;
    this.realtimeUrl = '';
    this.realtimeClient = null;

    this.operationQueue = [];
    this.operationFlushActive = false;

    this._saveDebounced = debounce((operation) => this.sendOperation(operation), 350);
    this._unsubscribe = null;
  }

  connectedCallback() {
    this.documentId = this.getAttribute('document-id') || this.getAttribute('doc') || 'demo';
       this.endpoint = this.getAttribute('endpoint') || `/api/editor/${encodeURIComponent(this.documentId)}`;
    this.readonly = this.hasAttribute('readonly');
    this.realtimeEnabled = this.hasAttribute('realtime');
    this.realtimeUrl = this.getAttribute('realtime-url') || window.RawNodeEditor?.realtimeUrl || '';
    this.actorId = this.getAttribute('actor-id') || this.clientId;

    this._unsubscribe = this.state.subscribe(() => this.render());

    this.load();
  }

  disconnectedCallback() {
    if (this._unsubscribe) this._unsubscribe();
    this._unsubscribe = null;

    this.realtimeClient?.close?.();
    this.realtimeClient = null;
  }

  attributeChangedCallback() {
    if (!this.isConnected) return;

    this.documentId = this.getAttribute('document-id') || this.getAttribute('doc') || this.documentId;
    this.endpoint = this.getAttribute('endpoint') || `/api/editor/${encodeURIComponent(this.documentId)}`;
    this.readonly = this.hasAttribute('readonly');

    this.load();
  }

  async load() {
    try {
      const response = await fetch(this.endpoint, {
        headers: { accept: 'application/json' },
      });

      const payload = await response.json();

         if (payload?.document) {
        this.state.set(payload.document);
        this.setupRealtime();
      }
    } catch (error) {
      console.error('[raw-editor] load failed', error);
      this.renderError(error);
    }
  }

   async sendOperation(operation) {
    if (!operation || this.readonly) return;

    const op = {
      ...operation,
      actorId: operation.actorId || this.actorId || this.clientId,
    };

    if (op.type === 'update_block' && op.blockId) {
      const existing = this.operationQueue.find((queued) => (
        queued.type === 'update_block' &&
        queued.blockId === op.blockId
      ));

      if (existing) {
        existing.patch = {
          ...(existing.patch || {}),
          ...(op.patch || {}),
        };
        existing.timestamp = Date.now();
        return this.flushOperations();
      }
    }

    this.operationQueue.push(op);
    return this.flushOperations();
  }

  async flushOperations() {
    if (this.operationFlushActive) return;
    this.operationFlushActive = true;

    try {
      while (this.operationQueue.length) {
        const current = this.state.get();
        const raw = this.operationQueue.shift();

        const op = {
          ...raw,
          documentId: current?.id || raw.documentId || this.documentId,
          baseVersion: Number.isFinite(Number(current?.version))
            ? current.version
            : raw.baseVersion,
          actorId: raw.actorId || this.actorId || this.clientId,
        };

        const payload = await this.postOperation(op);

        if (payload?.document) {
          this.state.set(payload.document);
        }
      }
    } catch (error) {
      console.error('[raw-editor] operation failed', error);
      this.operationQueue.length = 0;
      await this.load();
    } finally {
      this.operationFlushActive = false;
    }
  }

  async postOperation(operation) {
    const response = await fetch(`${this.endpoint}/ops`, {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        accept: 'application/json',
      },
      body: JSON.stringify({ operation }),
    });

    const payload = await response.json();

    if (!response.ok || payload?.ok === false) {
      const error = new Error(payload?.error?.message || 'Editor operation failed');
      error.payload = payload;
      throw error;
    }

    return payload;
  }

  setupRealtime() {
    if (!this.realtimeEnabled || this.realtimeClient || !this.documentId) return;

    this.realtimeClient = new EditorRealtimeClient({
      url: this.realtimeUrl,
      documentId: this.documentId,
      actorId: this.actorId || this.clientId,

      onJoined: (payload) => {
        const current = this.state.get();

        if (
          payload?.document &&
          (!current || Number(payload.document.version || 0) > Number(current.version || 0))
        ) {
          this.state.set(payload.document);
        }
      },

      onOperation: (payload) => {
        this.handleRemoteOperation(payload);
      },

      onError: (error) => {
        console.warn('[raw-editor] realtime error', error);
      },
    });

    this.realtimeClient.connect();
  }

  handleRemoteOperation(payload = {}) {
    const operation = payload.operation || null;
    if (!operation) return;

    const actorId = payload.actorId || operation.actorId || null;
    if (actorId && actorId === (this.actorId || this.clientId)) return;

    const current = this.state.get();
    if (!current) return;

    const next = applyClientOperation(current, operation, payload.version);
    this.state.set(next);
  }

  render() {
    const doc = this.state.get();

    if (!doc) {
      this.shadowRoot.innerHTML = this.styles() + `<div class="rn-editor-shell">Loading editor...</div>`;
      return;
    }

    this.shadowRoot.innerHTML = [
      this.styles(),
      `<section class="rn-editor-shell" data-document="${escapeAttr(doc.id)}">`,
      this.toolbar(),
      `<div class="rn-editor-canvas" part="canvas">`,
      doc.blocks.map((block, index) => this.renderBlock(block, index)).join(''),
      `</div>`,
      `</section>`,
    ].join('');

    this.bindEvents();
  }

  renderError(error) {
    this.shadowRoot.innerHTML = [
      this.styles(),
      `<div class="rn-editor-error">`,
      `<strong>Editor failed to load.</strong>`,
      `<span>${escapeHtml(error?.message || error)}</span>`,
      `</div>`,
    ].join('');
  }

  toolbar() {
    if (this.readonly) return '';

    return [
      `<div class="rn-editor-toolbar" part="toolbar">`,
      `<button type="button" data-rn-add="paragraph">Paragraph</button>`,
      `<button type="button" data-rn-add="heading">Heading</button>`,
      `<button type="button" data-rn-add="quote">Quote</button>`,
      `<button type="button" data-rn-add="code">Code</button>`,
      `</div>`,
    ].join('');
  }

  renderBlock(block, index) {
    const type = block?.type || 'paragraph';

    if (type === 'heading') return this.renderTextBlock(block, index, 'h2');
    if (type === 'quote') return this.renderTextBlock(block, index, 'blockquote');
    if (type === 'code') return this.renderCodeBlock(block, index);

    return this.renderTextBlock(block, index, 'p');
  }

  renderTextBlock(block, index, tag) {
    const text = blockText(block);
    const level = block?.type === 'heading' ? Math.max(1, Math.min(6, Number(block.level || 2))) : null;
    const realTag = level ? `h${level}` : tag;

    return [
      `<div class="rn-editor-block" data-block-id="${escapeAttr(block.id)}" data-index="${index}" data-type="${escapeAttr(block.type)}">`,
      `<${realTag} class="rn-editor-text" contenteditable="${this.readonly ? 'false' : 'true'}" data-rn-edit="text">${escapeHtml(text)}</${realTag}>`,
      this.blockControls(block),
      `</div>`,
    ].join('');
  }

  renderCodeBlock(block, index) {
    const attrs = block.attrs || {};
    const lang = attrs.lang || 'js';
    const theme = attrs.theme || 'vs-modern';
    const code = String(block.code || '');

    return [
      `<div class="rn-editor-block rn-editor-block--code" data-block-id="${escapeAttr(block.id)}" data-index="${index}" data-type="code">`,
      `<textarea class="rn-editor-code-input" data-rn-edit="code" spellcheck="false" ${this.readonly ? 'readonly' : ''}>${escapeHtml(code)}</textarea>`,
      `<docs-code lang="${escapeAttr(lang)}" theme="${escapeAttr(theme)}" line-numbers ssr>`,
      `<script type="text/plain">${escapeScriptText(code)}</script>`,
      `</docs-code>`,
      this.blockControls(block),
      `</div>`,
    ].join('');
  }

  blockControls(block) {
    if (this.readonly) return '';

        return [
      `<div class="rn-editor-block-controls">`,
      `<button type="button" data-rn-move-up="${escapeAttr(block.id)}" aria-label="Move block up">↑</button>`,
      `<button type="button" data-rn-move-down="${escapeAttr(block.id)}" aria-label="Move block down">↓</button>`,
      `<button type="button" data-rn-remove="${escapeAttr(block.id)}" aria-label="Remove block">×</button>`,
      `</div>`,
    ].join('');
  }

  bindEvents() {
    if (this.readonly) return;

    this.shadowRoot.querySelectorAll('[data-rn-edit="text"]').forEach((node) => {
      node.addEventListener('input', (event) => {
        const blockEl = event.currentTarget.closest('.rn-editor-block');
        const blockId = blockEl?.getAttribute('data-block-id');
        if (!blockId) return;

        const doc = this.state.get();
        const block = this.state.block(blockId);
        const text = event.currentTarget.textContent || '';

        const patch = {
          children: textChildren(text),
        };

        // this.state.replaceBlock(blockId, { ...block, ...patch });

        // const op = updateBlockOperation(doc, blockId, patch);
        // this._saveDebounced(op);

                this.state.replaceBlock(blockId, { ...block, ...patch }, { emit: false });

        const op = updateBlockOperation(doc, blockId, patch);
        this._saveDebounced(op);
      });
    });

    this.shadowRoot.querySelectorAll('[data-rn-edit="code"]').forEach((node) => {
      node.addEventListener('input', (event) => {
        const blockEl = event.currentTarget.closest('.rn-editor-block');
        const blockId = blockEl?.getAttribute('data-block-id');
        if (!blockId) return;

        const doc = this.state.get();
        const block = this.state.block(blockId);
        const code = event.currentTarget.value || '';

        const patch = { code };


                this.state.replaceBlock(blockId, { ...block, ...patch }, { emit: false });

        const op = updateBlockOperation(doc, blockId, patch);
        this._saveDebounced(op);
      });
    });

    this.shadowRoot.querySelectorAll('[data-rn-add]').forEach((button) => {
      button.addEventListener('click', () => {
        const type = button.getAttribute('data-rn-add');
        this.addBlock(type);
      });
    });

        this.shadowRoot.querySelectorAll('[data-rn-move-up]').forEach((button) => {
      button.addEventListener('click', () => {
        const blockId = button.getAttribute('data-rn-move-up');
        this.moveBlock(blockId, 'up');
      });
    });

    this.shadowRoot.querySelectorAll('[data-rn-move-down]').forEach((button) => {
      button.addEventListener('click', () => {
        const blockId = button.getAttribute('data-rn-move-down');
        this.moveBlock(blockId, 'down');
      });
    });

    this.shadowRoot.querySelectorAll('[data-rn-remove]').forEach((button) => {
      button.addEventListener('click', () => {
        const blockId = button.getAttribute('data-rn-remove');
        this.removeBlock(blockId);
      });
    });
  }

  addBlock(type) {
    const doc = this.state.get();
    if (!doc) return;

    const block = this.createBlock(type);
    const index = doc.blocks.length;

    this.state.set({
      ...doc,
      blocks: [...doc.blocks, block],
    });

    const op = insertBlockOperation(doc, index, block);
    this.sendOperation(op);
  }

  removeBlock(blockId) {
    const doc = this.state.get();
    if (!doc || doc.blocks.length <= 1) return;

    this.state.set({
      ...doc,
      blocks: doc.blocks.filter((block) => block.id !== blockId),
    });

    const op = removeBlockOperation(doc, blockId);
    this.sendOperation(op);
  }

    moveBlock(blockId, direction) {
    const doc = this.state.get();
    if (!doc || !Array.isArray(doc.blocks)) return;

    const from = doc.blocks.findIndex((block) => block.id === blockId);
    if (from === -1) return;

    const to = direction === 'up'
      ? Math.max(0, from - 1)
      : Math.min(doc.blocks.length - 1, from + 1);

    if (from === to) return;

    const blocks = [...doc.blocks];
    const [block] = blocks.splice(from, 1);
    blocks.splice(to, 0, block);

    this.state.set({
      ...doc,
      blocks,
    });

    const op = {
      id: createClientId('op'),
      type: 'move_block',
      documentId: doc.id,
      blockId,
      toIndex: to,
      baseVersion: doc.version,
      timestamp: Date.now(),
    };

    this.sendOperation(op);
  }

  createBlock(type) {
    const id = `blk_${Date.now().toString(36)}_${Math.floor(Math.random() * 0xfffff).toString(36)}`;

    if (type === 'heading') {
      return {
        id,
        type: 'heading',
        level: 2,
        children: [{ text: 'Heading' }],
      };
    }

    if (type === 'quote') {
      return {
        id,
        type: 'quote',
        children: [{ text: 'Quote' }],
      };
    }

    if (type === 'code') {
      return {
        id,
        type: 'code',
        code: `console.log('RawNode Editor');`,
        attrs: {
          lang: 'js',
          theme: 'vs-modern',
          lineNumbers: true,
        },
      };
    }

    return {
      id,
      type: 'paragraph',
      children: [{ text: 'New paragraph' }],
    };
  }

  styles() {
    return `
<style>
:host {
  display: block;
  font-family: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  color: #111827;
}

.rn-editor-shell {
  border: 1px solid rgba(15, 23, 42, .12);
  border-radius: 16px;
  background: #fff;
  overflow: hidden;
}

.rn-editor-toolbar {
  display: flex;
  gap: 8px;
  align-items: center;
  padding: 10px;
  border-bottom: 1px solid rgba(15, 23, 42, .1);
  background: #f8fafc;
}

.rn-editor-toolbar button,
.rn-editor-block-controls button {
  border: 1px solid rgba(15, 23, 42, .16);
  background: #fff;
  border-radius: 999px;
  padding: 6px 10px;
  cursor: pointer;
  font: inherit;
}

.rn-editor-canvas {
  padding: 24px;
}

.rn-editor-block {
  position: relative;
  margin: 0 0 14px;
  border-radius: 12px;
}

.rn-editor-block:hover {
  outline: 1px dashed rgba(37, 99, 235, .35);
  outline-offset: 6px;
}

.rn-editor-text {
  outline: none;
  margin: 0;
  line-height: 1.7;
}

h1.rn-editor-text,
h2.rn-editor-text,
h3.rn-editor-text,
h4.rn-editor-text,
h5.rn-editor-text,
h6.rn-editor-text {
  line-height: 1.22;
  margin: 0;
}

blockquote.rn-editor-text {
  border-left: 4px solid rgba(37, 99, 235, .35);
  padding-left: 14px;
  color: #475569;
}

.rn-editor-code-input {
  width: 100%;
  min-height: 120px;
  box-sizing: border-box;
  border: 1px solid rgba(15, 23, 42, .12);
  border-radius: 12px;
  padding: 12px;
  resize: vertical;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  margin-bottom: 10px;
}

.rn-editor-block-controls {
  position: absolute;
  top: -10px;
  right: -10px;
  display: none;
}

.rn-editor-block:hover .rn-editor-block-controls {
  display: block;
}

.rn-editor-error {
  padding: 16px;
  border: 1px solid #fecaca;
  border-radius: 12px;
  background: #fef2f2;
  color: #991b1b;
}

docs-code {
  display: block;
}
</style>
`;
  }
}