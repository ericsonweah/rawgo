'use strict';

const ALLOWED_MODES = new Set(['plain-text', 'markdown', 'block', 'structured', 'template', 'collaborative']);

export class EditorDefinitionClient {
  constructor(options = {}) {
    this.fetch = options.fetch || globalThis.fetch?.bind(globalThis);
    this.source = options.definition || null;
    this.url = options.url || null;
    this.required = options.required === true;
    this.manifest = null;
  }

  async load(options = {}) {
    if (this.manifest && options.refresh !== true) return this.manifest;
    let input = options.definition || this.source;
    if (!input && (options.url || this.url)) {
      if (!this.fetch) throw new Error('EditorDefinitionClient cannot fetch a manifest in this runtime.');
      const response = await this.fetch(options.url || this.url, { headers: { Accept: 'application/json' }, credentials: 'same-origin', signal: options.signal });
      if (!response.ok) throw new Error(`Editor definition manifest request failed (${response.status}).`);
      input = await response.json();
    }
    if (!input) {
      if (this.required) throw new Error('Editor definition manifest is required.');
      return null;
    }
    this.manifest = Object.freeze(validate(input));
    return this.manifest;
  }

  apply(editor, options = {}) {
    const manifest = options.manifest || this.manifest;
    if (!manifest || !editor) return false;
    editor.dataset.definition = manifest.id;
    editor.dataset.definitionVersion = String(manifest.version || 1);
    editor.dataset.schemaVersion = String(manifest.documentSchemaVersion || manifest.schemaVersion || 1);
    editor.dataset.editorMode = manifest.mode;
    if (typeof editor.setDefinition === 'function') editor.setDefinition(manifest);
    return true;
  }

  allowsPanel(id) { const panels = this.manifest?.client?.panels; return !Array.isArray(panels) || panels.includes(id); }
  allowsCommand(id) { const commands = this.manifest?.commands; return !Array.isArray(commands) || !commands.length || commands.some((entry) => (entry?.id || entry) === id); }
  snapshot() { return this.manifest ? { id: this.manifest.id, version: this.manifest.version, mode: this.manifest.mode, fingerprint: this.manifest.fingerprint, blocks: this.manifest.blocks?.length || 0, marks: this.manifest.marks?.length || 0 } : null; }
}

function validate(input) {
  if (!input || typeof input !== 'object' || Array.isArray(input)) throw new TypeError('Editor definition manifest must be an object.');
  const id = String(input.id || '').trim();
  const mode = String(input.mode || 'block').toLowerCase();
  if (!id) throw new TypeError('Editor definition manifest id is required.');
  if (!ALLOWED_MODES.has(mode)) throw new TypeError(`Unsupported editor definition mode [${mode}].`);
  const blocks = Object.freeze(normalizeTypes(input.blocks));
  const marks = Object.freeze(normalizeTypes(input.marks));
  const client = Object.freeze({ ...(input.client || {}), panels: Object.freeze([...(input.client?.panels || [])]) });
  return { ...input, id, mode, version: positive(input.version, 1), documentSchemaVersion: positive(input.documentSchemaVersion ?? input.schemaVersion, 1), blocks, marks, toolbar: Object.freeze([...(input.toolbar || [])]), commands: Object.freeze([...(input.commands || [])]), client };
}
function normalizeTypes(input) { return (Array.isArray(input) ? input : []).map((entry) => typeof entry === 'string' ? Object.freeze({ type: entry }) : Object.freeze({ ...(entry || {}) })).filter((entry) => entry.type); }
function positive(value, fallback) { const number = Number(value); return Number.isSafeInteger(number) && number > 0 ? number : fallback; }

export default EditorDefinitionClient;
