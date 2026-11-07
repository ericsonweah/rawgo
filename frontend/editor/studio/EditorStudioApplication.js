import { StudioCommandRegistry } from './CommandRegistry.js';
import { CommandPalette } from './CommandPalette.js';
import { defineRawEditorStudio } from './RawEditorStudioElement.js';
import { StudioPanelRegistry } from './StudioPanelRegistry.js';
import { BlockInserter } from './BlockInserter.js';
import { DocumentOutline } from './DocumentOutline.js';
import { InspectorPanel } from './InspectorPanel.js';
import { CommentsPanel } from './CommentsPanel.js';
import { SlashCommandController } from './SlashCommandController.js';
import { AutosaveCoordinator } from './AutosaveCoordinator.js';
import { EditorPluginHost } from './EditorPluginHost.js';
import { EditorDefinitionClient } from './EditorDefinitionClient.js';
import { EditorHistoryPanel } from './EditorHistoryPanel.js';
import { EditorPresencePanel } from './EditorPresencePanel.js';
import { EditorWorkflowPanel } from './EditorWorkflowPanel.js';
import { EditorPreviewPanel } from './EditorPreviewPanel.js';
import { EditorDefinitionPanel } from './EditorDefinitionPanel.js';

export class EditorStudioApplication {
  #off = [];
  #destroyed = false;
  #shortcut;

  constructor({
    root,
    editor,
    realtime = null,
    definition = null,
    definitionUrl = null,
    definitionRequired = false,
    commands = [],
    extensions = null,
    panels = [],
    plugins = [],
    capabilities = ['editor', 'commands', 'panels'],
    autosave = 1_500,
    onSave = null,
    onPublish = null,
    onPreview = null,
    onHistory = null,
    onRestore = null,
    onWorkflow = null,
    onTransition = null,
  } = {}) {
    if (!root) throw new TypeError('EditorStudioApplication requires a root element.');
    this.root = root;
    this.editor = editor ?? root.editorElement ?? root.querySelector('raw-editor');
    if (!this.editor) throw new TypeError('Studio requires a <raw-editor> instance.');
    this.realtime = realtime;
    this.extensions = extensions;
    this.plugins = plugins;
    this.onSave = onSave;
    this.onPublish = onPublish;
    this.onPreview = onPreview;
    this.onHistory = onHistory;
    this.onRestore = onRestore;
    this.onWorkflow = onWorkflow;
    this.onTransition = onTransition;
    this.definitionClient = new EditorDefinitionClient({ definition, url: definitionUrl, required: definitionRequired });
    this.definition = null;
    this.registry = new StudioCommandRegistry();
    this.panels = new StudioPanelRegistry();
    this.pluginHost = new EditorPluginHost({ capabilities: new Set(capabilities) });
    this.#registerCommands();
    this.registry.registerMany(commands);
    this.#registerPanels();
    for (const panel of panels) this.panels.register(panel);
    this.palette = new CommandPalette({ registry: this.registry, context: () => this.context() });
    this.slash = new SlashCommandController({ editor: this.editor, registry: this.registry, palette: this.palette });
    this.autosave = new AutosaveCoordinator({ delay: autosave, save: (document) => this.#performSave(document), onStatus: (status) => this.#autosaveStatus(status) });
    this.#shortcut = (event) => this.#handleShortcut(event);
  }

  async boot() {
    if (this.#destroyed) throw new Error('Studio application is destroyed.');
    this.definition = await this.definitionClient.load({ signal: this.root.ownerDocument?.defaultView?.AbortSignal?.timeout?.(15_000) });
    if (this.definition) {
      this.definitionClient.apply(this.editor, { manifest: this.definition });
      this.root.dataset.definition = this.definition.id;
      this.root.setDefinition?.(this.definition);
      this.#registerDefinitionCommands(this.definition);
    }
    this.palette.mount(this.root);
    this.panels.mount(this.root, this.context());
    this.#off.push(this.slash.mount());

    const command = (event) => this.execute(event.detail.id).catch((error) => this.#error(error));
    this.root.addEventListener('editor-studio:command', command);
    this.#off.push(() => this.root.removeEventListener('editor-studio:command', command));

    const title = (event) => { this.editor.setTitle?.(event.detail.title); this.#changed(); };
    this.root.addEventListener('editor-studio:title', title);
    this.#off.push(() => this.root.removeEventListener('editor-studio:title', title));

    const change = () => this.#changed();
    this.editor.addEventListener?.('change', change);
    this.#off.push(() => this.editor.removeEventListener?.('change', change));

    document.addEventListener('keydown', this.#shortcut);
    this.#off.push(() => document.removeEventListener('keydown', this.#shortcut));

    if (this.realtime) {
      this.#off.push(this.realtime.on('status', ({ status }) => this.root.setStatus?.(status, status === 'online' ? 'All changes synced' : status)));
      this.#off.push(this.realtime.on('presence', (value) => this.#presence(value)));
      this.#off.push(this.realtime.on('transaction', () => this.#refreshPanels()));
      await this.realtime.connect();
    }

    for (const plugin of this.plugins) await this.pluginHost.install(plugin, this.context());
    this.root.setStatus?.('ready', 'Ready');
    this.root.dispatchEvent(new CustomEvent('editor-studio:ready', { detail: { studio: this, definition: this.definition }, bubbles: true }));
    return this;
  }

  context() {
    return {
      studio: this,
      root: this.root,
      editor: this.editor,
      realtime: this.realtime,
      extensions: this.extensions,
      definition: this.definition,
      selection: this.editor.getSelection?.(),
      document: this.editor.getDocument?.() ?? this.editor.value,
      commands: this.registry,
      panels: this.panels,
    };
  }

  async execute(id, ...args) {
    this.root.dispatchEvent(new CustomEvent('editor-studio:command-before', { detail: { id } }));
    const result = await this.registry.execute(id, this.context(), ...args);
    this.root.dispatchEvent(new CustomEvent('editor-studio:command-after', { detail: { id, result } }));
    return result;
  }
  async save() { return this.autosave.flush(this.editor.getDocument?.() ?? this.editor.value); }
  async destroy() { if (this.#destroyed) return; this.#destroyed = true; this.autosave.destroy(); for (const off of this.#off.splice(0)) off?.(); this.panels.destroy(); await this.pluginHost.destroy(); this.palette.destroy(); await this.realtime?.destroy?.(); }

  #registerPanels() {
    this.panels.register({ id: 'inserter', slot: 'studio-inserter', side: 'left', order: 10, mount: (root) => new BlockInserter({ nodes: this.#extensionNodes(), onInsert: (node) => this.#insertBlock(node) }).mount(root) });
    this.panels.register({ id: 'outline', slot: 'studio-outline', side: 'left', order: 20, mount: (root) => new DocumentOutline({ editor: this.editor }).mount(root) });
    this.panels.register({ id: 'block', slot: 'studio-block-inspector', side: 'right', order: 10, mount: (root) => new InspectorPanel({ editor: this.editor, schema: this.extensions, onPatch: (blockId, patch) => this.#patchBlock(blockId, patch) }).mount(root) });
    this.panels.register({ id: 'definition', slot: 'studio-definition', side: 'right', order: 15, mount: (root) => new EditorDefinitionPanel({ manifest: this.definition }).mount(root) });
    this.panels.register({ id: 'comments', slot: 'studio-comments', side: 'right', order: 30, mount: (root) => new CommentsPanel({ client: this.realtime, documentId: this.realtime?.documentId ?? this.root.dataset.documentId }).mount(root) });
    this.panels.register({ id: 'history', slot: 'studio-history', side: 'right', order: 40, mount: (root, context) => new EditorHistoryPanel({ load: this.onHistory, restore: this.onRestore }).mount(root, context) });
    this.panels.register({ id: 'workflow', slot: 'studio-workflow', side: 'right', order: 50, mount: (root, context) => new EditorWorkflowPanel({ workflow: this.definition?.workflow, state: context.document?.status || 'draft', transition: this.onTransition }).mount(root, context) });
    this.panels.register({ id: 'presence', slot: 'studio-presence', side: 'right', order: 60, mount: (root) => new EditorPresencePanel({ client: this.realtime }).mount(root) });
    this.panels.register({ id: 'preview', slot: 'studio-preview', side: 'right', order: 70, mount: (root, context) => new EditorPreviewPanel({ render: this.onPreview }).mount(root, context) });
  }

  #extensionNodes() { const nodes = this.extensions?.nodes; if (nodes instanceof Map) return [...nodes.values()]; if (nodes && typeof nodes === 'object') return Object.values(nodes); return (this.definition?.blocks || []).map((entry) => ({ name: entry.type, text: entry.capabilities?.includes?.('text') !== false })); }
  #insertBlock(node) { const block = { id: crypto.randomUUID(), type: node.name, attrs: {}, text: node.text ? '' : undefined }; if (typeof this.editor.insertBlock === 'function') this.editor.insertBlock(block); else this.editor.dispatchEvent(new CustomEvent('editor:insert-block', { detail: { block }, bubbles: true })); this.editor.focus?.(); }
  #patchBlock(blockId, patch) { if (typeof this.editor.updateBlock === 'function') this.editor.updateBlock(blockId, patch); else this.editor.dispatchEvent(new CustomEvent('editor:update-block', { detail: { blockId, patch }, bubbles: true })); }
  #refreshPanels() { this.editor.dispatchEvent?.(new CustomEvent('change', { detail: { remote: true } })); }
  #changed() { this.autosave.schedule(this.editor.getDocument?.() ?? this.editor.value); }
  async #performSave(document) { const result = await (this.onSave?.(document, this.context()) ?? this.editor.save?.(document)); return result ?? document; }
  #autosaveStatus(status) { const labels = { dirty: 'Unsaved changes', saving: 'Saving…', saved: 'All changes saved', retrying: 'Save interrupted; retrying…', error: 'Save failed' }; this.root.setStatus?.(status, labels[status] ?? status); }
  #error(error) { this.root.dispatchEvent(new CustomEvent('editor-studio:error', { detail: error, bubbles: true })); console.error('[RawNode Editor Studio]', error); }
  #presence(value) { const target = this.root.querySelector('[data-studio-presence]'); const members = value?.members ?? (value?.member ? [value.member] : []); if (target) target.textContent = members.length ? `${members.length} collaborator${members.length === 1 ? '' : 's'}` : ''; }
  #handleShortcut(event) { if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') { event.preventDefault(); this.palette.open(); } else if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 's') { event.preventDefault(); this.save().catch((error) => this.#error(error)); } }
  #registerDefinitionCommands(manifest) { for (const item of manifest.commands || []) { const command = typeof item === 'string' ? { id: item, label: item } : item; if (!command?.id || this.registry.has?.(command.id)) continue; this.registry.register({ ...command, execute: (context, ...args) => context.editor?.commands?.execute?.(command.action || command.id, ...args) }); } }
  #registerCommands() { this.registry.registerMany([
    { id: 'studio.palette', label: 'Open command palette', group: 'Studio', shortcut: 'Mod-K', execute: () => this.palette.open() },
    { id: 'studio.toggleInspector', label: 'Toggle inspector', group: 'Studio', execute: () => this.root.togglePanel?.('inspector') },
    { id: 'studio.insert', label: 'Open block inserter', group: 'Studio', execute: () => this.root.togglePanel?.('left', true) },
    { id: 'document.save', label: 'Save document', group: 'Document', shortcut: 'Mod-S', execute: () => this.save() },
    { id: 'document.publish', label: 'Publish document', group: 'Document', execute: (context) => this.onPublish?.(context.document, context) },
    { id: 'document.preview', label: 'Preview document', group: 'Document', execute: (context) => this.onPreview?.(context.document, context) },
    { id: 'history.undo', label: 'Undo', group: 'History', execute: ({ editor }) => editor.undo?.() ?? editor.commands?.execute?.('undo') },
    { id: 'history.redo', label: 'Redo', group: 'History', execute: ({ editor }) => editor.redo?.() ?? editor.commands?.execute?.('redo') },
    { id: 'mark.bold', label: 'Bold', group: 'Format', execute: ({ editor }) => editor.commands?.execute?.('toggleBold') ?? editor.toggleMark?.('bold') },
    { id: 'mark.italic', label: 'Italic', group: 'Format', execute: ({ editor }) => editor.commands?.execute?.('toggleItalic') ?? editor.toggleMark?.('italic') },
    { id: 'block.link', label: 'Insert link', group: 'Insert', execute: ({ editor }) => editor.commands?.execute?.('link') },
  ]); }
}

export async function bootEditorStudio(options = {}) { defineRawEditorStudio(); const root = typeof options.root === 'string' ? document.querySelector(options.root) : options.root; if (!root) throw new Error('RawNode Editor Studio root not found.'); const application = new EditorStudioApplication({ ...options, root }); await application.boot(); return application; }
