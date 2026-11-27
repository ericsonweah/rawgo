'use strict';
export class EditorHistoryPanel {
  constructor(options = {}) { this.load = options.load || null; this.restore = options.restore || null; this.limit = options.limit || 50; this.abort = new AbortController(); }
  mount(root, context = {}) { this.root = root; this.context = context; this.renderLoading(); void this.refresh(); return () => this.destroy(); }
  async refresh() { try { const value = await this.load?.(this.context, { limit: this.limit }); this.render(Array.isArray(value) ? value : value?.revisions || value?.history || []); } catch (error) { this.renderError(error); } }
  render(items) { this.root.replaceChildren(); if (!items.length) return this.root.append(empty('No revisions yet.')); const list = document.createElement('ol'); list.className = 'rn-editor-history'; for (const item of items) { const row = document.createElement('li'); const button = document.createElement('button'); button.type = 'button'; button.textContent = `Version ${item.version ?? '?'}${item.actorId ? ` — ${item.actorId}` : ''}`; button.addEventListener('click', () => this.restore?.(item.version, this.context), { signal: this.abort.signal }); const meta = document.createElement('small'); meta.textContent = item.createdAt || item.timestamp || ''; row.append(button, meta); list.append(row); } this.root.append(list); }
  renderLoading(){ this.root.replaceChildren(empty('Loading history…')); }
  renderError(error){ this.root.replaceChildren(empty(error?.message || 'History unavailable.')); }
  destroy(){ this.abort.abort(); }
}
function empty(text){ const value=document.createElement('p'); value.className='rn-editor-panel-empty'; value.textContent=text; return value; }
export default EditorHistoryPanel;
