'use strict';

export class LiveTreeInspector {
  constructor({ root = document } = {}) { this.root = root; }
  snapshot() {
    const selector = '[data-live-component], [rn-live], [data-rn-live]';
    const nodes = [...this.root.querySelectorAll(selector)];
    return nodes.map((element) => {
      let parent = element.parentElement?.closest?.(selector) || null;
      return {
        component: element.getAttribute('data-live-component') || element.getAttribute('rn-live') || element.getAttribute('data-rn-live'),
        id: element.getAttribute('data-live-id') || element.id || null,
        key: element.getAttribute('data-live-key') || null,
        parent: parent?.getAttribute('data-live-id') || parent?.id || null,
        depth: this.#depth(element, selector),
      };
    });
  }
  #depth(element, selector) { let depth = 0; let current = element.parentElement?.closest?.(selector); while (current) { depth++; current = current.parentElement?.closest?.(selector); } return depth; }
}
export default LiveTreeInspector;
