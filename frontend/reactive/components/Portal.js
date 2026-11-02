
'use strict';

export class Portal {
  constructor(target, options = {}) {
    this.target = typeof target === 'string' ? document.querySelector(target) : target;
    if (!this.target) throw new Error('Portal target was not found.');
    this.scope = options.scope || null;
    this.nodes = [];
  }
  mount(content, scope = this.scope) {
    if (scope && scope.state && scope.state !== 'active') {
      throw new Error(`Cannot mount portal in a ${scope.state} scope.`);
    }
    const doc = this.target.ownerDocument || globalThis.document;
    const rawNodes = content?.nodeType === 11 ? [...content.childNodes] : [content];
    for (const rawNode of rawNodes) {
      if (rawNode != null) {
        const node = typeof rawNode === 'string' && doc?.createTextNode ? doc.createTextNode(rawNode) : rawNode;
        this.target.appendChild(node);
        this.nodes.push(node);
      }
    }
    const dispose = () => this.close();
    if (scope && typeof scope.defer === 'function') {
      scope.defer(dispose, { type: 'portal' });
    }
    return dispose;
  }
  close() {
    for (const node of this.nodes) node.remove?.();
    this.nodes.length = 0;
  }
}
