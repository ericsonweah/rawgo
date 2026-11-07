'use strict';

export class LiveComponentInspector {
  constructor({ root = globalThis.document || null, engine = null } = {}) { this.root = root; this.engine = engine; }
  list() {
    if (!this.root?.querySelectorAll) return [];
    const selector = '[raw-live], [data-rn-cid], [data-live-component], [rn-live], [data-rn-live]';
    return [...this.root.querySelectorAll(selector)].map((element) => ({
      id: element.getAttribute('data-rn-cid') || element.getAttribute('data-live-id') || element.id || null,
      component: element.getAttribute('raw-name') || element.getAttribute('data-live-component') || element.getAttribute('rn-live') || element.getAttribute('data-rn-live') || null,
      key: element.getAttribute('data-rn-key') || element.getAttribute('data-live-key') || null,
      connected: element.isConnected !== false,
      children: element.querySelectorAll(selector).length,
    }));
  }
  get(identity) { return this.list().find((entry) => entry.id === identity || entry.key === identity || entry.component === identity) || null; }
}
export default LiveComponentInspector;
