'use strict';

const OWNER_ATTR = 'data-rn-owner';
const COMPONENT_SELECTORS = '[raw-live], [data-rn-live-component], [data-rn-component-id]';
const MODES = new Set(['live', 'reactive', 'client', 'editor', 'hybrid', 'permanent']);

export class LiveOwnershipRegistry {
  constructor(options = {}) {
    this.defaultOwner = MODES.has(options.defaultOwner) ? options.defaultOwner : 'live';
    this.boundaries = new WeakMap();
    this.roots = new Set();
    this.lifecycle = options.lifecycle || null;
    this.closed = false;
  }

  normalize(value, fallback = this.defaultOwner) {
    const owner = String(value || '').trim().toLowerCase();
    return MODES.has(owner) ? owner : fallback;
  }

  inspect(node) {
    if (!node || node.nodeType !== 1) return null;
    const rawIgnore = Boolean(node.hasAttribute?.('raw-ignore') || node.hasAttribute?.('data-rn-nomorph'));
    const permanent = rawIgnore || node.hasAttribute?.('data-rn-permanent') || node.getAttribute?.(OWNER_ATTR) === 'permanent';
    const owner = permanent ? 'permanent' : this.normalize(node.getAttribute?.(OWNER_ATTR), this.defaultOwner);
    const component = !rawIgnore && node.matches?.(COMPONENT_SELECTORS) === true;
    const record = Object.freeze({
      node,
      owner,
      component,
      permanent,
      componentId: readComponentId(node),
      key: readKey(node),
    });
    this.boundaries.set(node, record);
    if (component || node.hasAttribute?.(OWNER_ATTR) || permanent) this.roots.add(node);
    return record;
  }

  scan(root = globalThis.document) {
    if (!root || this.closed) return [];
    const nodes = [];
    if (root.nodeType === 1 && (root.matches?.(COMPONENT_SELECTORS) || root.hasAttribute?.(OWNER_ATTR) || root.hasAttribute?.('data-rn-permanent'))) nodes.push(root);
    root.querySelectorAll?.(`${COMPONENT_SELECTORS}, [${OWNER_ATTR}], [data-rn-permanent]`)?.forEach?.((node) => nodes.push(node));
    const records = [];
    for (const node of nodes) records.push(this.inspect(node));
    return records;
  }

  ownerOf(node) {
    const boundary = this.boundaryFor(node);
    return boundary?.owner || this.defaultOwner;
  }

  boundaryFor(node, options = {}) {
    if (!node) return null;
    let cursor = node.nodeType === 1 ? node : node.parentElement;
    const stop = options.stop || null;
    while (cursor) {
      if (this.boundaries.has(cursor)) return this.boundaries.get(cursor);
      if (cursor.matches?.(COMPONENT_SELECTORS) || cursor.hasAttribute?.(OWNER_ATTR) || cursor.hasAttribute?.('data-rn-permanent')) return this.inspect(cursor);
      if (cursor === stop) break;
      cursor = cursor.parentElement;
    }
    return null;
  }

  isOpaque(node, actorRoot = null) {
    const boundary = this.boundaryFor(node, { stop: actorRoot });
    if (!boundary) return false;
    if (actorRoot && boundary.node === actorRoot) return false;
    return boundary.permanent || boundary.owner === 'reactive' || boundary.owner === 'client' || boundary.owner === 'editor' || boundary.component;
  }

  canMutate(node, options = {}) {
    if (!node) return false;
    const actorRoot = options.actorRoot || null;
    const actorOwner = this.normalize(options.actorOwner || 'live');
    const boundary = this.boundaryFor(node, { stop: actorRoot });
    if (!boundary) return actorOwner === 'live';
    if (actorRoot && boundary.node === actorRoot) return true;
    if (boundary.permanent) return false;
    if (actorOwner === 'live') return boundary.owner === 'live' || boundary.owner === 'hybrid';
    if (actorOwner === 'reactive') return boundary.owner === 'reactive' || boundary.owner === 'hybrid';
    if (actorOwner === 'client') return boundary.owner === 'client';
    if (actorOwner === 'editor') return boundary.owner === 'editor';
    return false;
  }

  shouldPreserve(fromNode, actorRoot = null) {
    if (!fromNode || fromNode.nodeType !== 1) return false;
    const record = this.inspect(fromNode);
    if (actorRoot && fromNode === actorRoot) return false;
    return record.permanent || record.owner === 'reactive' || record.owner === 'client' || record.owner === 'editor' || record.component;
  }

  forget(root) {
    if (!root) return 0;
    let count = 0;
    for (const node of Array.from(this.roots)) {
      if (node === root || root.contains?.(node)) { this.roots.delete(node); this.boundaries.delete(node); count++; }
    }
    return count;
  }

  snapshot() {
    return Array.from(this.roots).filter((node) => node?.isConnected !== false).map((node) => {
      const record = this.boundaries.get(node) || this.inspect(node);
      return { owner: record.owner, component: record.component, permanent: record.permanent, componentId: record.componentId, key: record.key };
    });
  }

  close() { this.closed = true; this.roots.clear(); this.boundaries = new WeakMap(); }
}

export function readComponentId(node) {
  return node?.getAttribute?.('data-rn-cid') || node?.getAttribute?.('data-rn-component-id') || node?.getAttribute?.('raw-cid') || null;
}

export function readKey(node) {
  return node?.getAttribute?.('data-rn-key') || node?.getAttribute?.('data-rn-stream-key') || node?.id || null;
}

export { OWNER_ATTR, COMPONENT_SELECTORS };
export default LiveOwnershipRegistry;
