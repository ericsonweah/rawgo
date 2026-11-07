
// resources/assets/js/editor/index.js

import { RawEditor } from './RawEditor.js';

if (typeof customElements !== 'undefined' && !customElements.get('raw-editor')) {
  customElements.define('raw-editor', RawEditor);
}

const g = typeof window !== 'undefined' ? window : globalThis;
g.RawNodeEditor = {
  ...(g.RawNodeEditor || {}),
  RawEditor,
};
g.RawGoEditor = {
  ...(g.RawGoEditor || {}),
  RawEditor,
};
g.RawGo = g.RawGo || {};
g.RawGo.editor = g.RawGo.editor || g.RawGoEditor;
g.RawNode = g.RawNode || {};
g.RawNode.editor = g.RawNode.editor || g.RawNodeEditor;

export { RawEditor };

export * as Enterprise from './enterprise/index.js';

export * as Studio from './studio/index.js';
