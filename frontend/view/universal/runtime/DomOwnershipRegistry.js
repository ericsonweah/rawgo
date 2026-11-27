'use strict';

import { deepFreeze } from '../support/safe.js';

const DEFAULT_RULES = Object.freeze([
  Object.freeze({ owner: 'editor', selector: 'raw-editor,[data-rn-editor],[data-editor-document],[data-editor-root]' }),
  Object.freeze({ owner: 'live', selector: '[raw-live],[rn-live],[data-rn-live],[data-live-component],[data-rn-live-component],[data-rn-component-id],[data-rn-cid]' }),
]);

export class DomOwnershipRegistry {
  constructor(options = {}) {
    this.rules = [];
    this.boundaries = new WeakMap();
    for (const rule of options.rules || DEFAULT_RULES) this.register(rule.owner, rule.selector);
  }

  register(owner, selector) {
    const name = String(owner || '').trim();
    const query = String(selector || '').trim();
    if (!name || !query) throw new TypeError('DOM ownership registration requires owner and selector.');
    this.rules.push(Object.freeze({ owner: name, selector: query }));
    return this;
  }

  claim(node, owner, metadata = {}) {
    if (node && typeof node === 'object') this.boundaries.set(node, Object.freeze({ owner: String(owner), metadata: { ...metadata } }));
    return () => this.release(node, owner);
  }

  release(node, owner = null) {
    const current = this.boundaries.get(node);
    if (!current || (owner && current.owner !== owner)) return false;
    return this.boundaries.delete(node);
  }

  ownerOf(node, stopAt = null) {
    let current = node?.nodeType === 1 ? node : node?.parentElement || null;
    while (current) {
      const explicit = this.boundaries.get(current);
      if (explicit) return explicit;
      const attr = current.getAttribute?.('data-rn-owner');
      if (attr) return { owner: attr, metadata: { explicit: true }, node: current };
      for (const rule of this.rules) {
        try { if (current.matches?.(rule.selector)) return { owner: rule.owner, metadata: { selector: rule.selector }, node: current }; }
        catch {}
      }
      if (current === stopAt) break;
      current = current.parentElement;
    }
    return null;
  }

  canMutate(node, owner = 'view', root = null) {
    const record = this.ownerOf(node, root);
    return !record || record.owner === owner;
  }

  snapshot() {
    return deepFreeze({ rules: this.rules.map((rule) => ({ ...rule })) });
  }
}

export default DomOwnershipRegistry;
