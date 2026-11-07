'use strict';

import { LiveComponentScope } from '../runtime/LiveComponentScope.js';
import { boundedInteger, estimateBytes } from '../shared/safe.js';
import { readComponentId, readKey } from './LiveOwnershipRegistry.js';

const COMPONENT_SELECTOR = '[raw-live], [data-rn-live-component], [data-rn-component-id]';

function isClientOwnedNonLiveElement(el) {
  if (!el || el.nodeType !== 1) return true;
  if (el.hasAttribute?.('raw-live') || el.hasAttribute?.('data-rn-live-component')) {
    return false;
  }
  const owner = String(el.getAttribute?.('data-rn-owner') || '').trim().toLowerCase();
  if (owner === 'reactive' || owner === 'client' || owner === 'editor' || owner === 'permanent') {
    return true;
  }
  if (el.hasAttribute?.('raw-ignore') || el.hasAttribute?.('data-rn-reactive-mounted')) {
    return true;
  }
  if (el.hasAttribute?.('data-rn-component') && !el.hasAttribute?.('data-rn-cid') && !el.hasAttribute?.('raw-snapshot')) {
    return true;
  }
  return false;
}

function closestLiveComponentRoot(node) {
  if (!node) return null;
  let cur = node.nodeType === 1 && node.matches?.(COMPONENT_SELECTOR) ? node : node.closest?.(COMPONENT_SELECTOR);
  while (cur && isClientOwnedNonLiveElement(cur)) {
    cur = cur.parentElement?.closest?.(COMPONENT_SELECTOR) || null;
  }
  return cur || null;
}
const TREE_ATTRS = Object.freeze({
  treeId: 'data-rn-tree-id',
  rootId: 'data-rn-root-id',
  parentId: 'data-rn-parent-id',
  componentKey: 'data-rn-component-key',
  path: 'data-rn-tree-path',
  depth: 'data-rn-tree-depth',
  treeGeneration: 'data-rn-tree-generation',
  componentRevision: 'data-rn-component-revision',
  propsRevision: 'data-rn-props-revision',
  publicPropsRevision: 'data-rn-public-props-revision',
  stateRevision: 'data-rn-state-revision',
  renderRevision: 'data-rn-render-revision',
  childIds: 'data-rn-child-ids',
});

export class LiveComponentGraph {
  constructor(options = {}) {
    this.ownership = options.ownership || null;
    this.lifecycle = options.lifecycle || null;
    this.nodes = new Map();
    this.byRoot = new WeakMap();
    this.rootScope = options.rootScope || new LiveComponentScope({ id: 'live-browser-root' });
    this.maxNodes = boundedInteger(options.maxNodes ?? options.maxNodesPerTree, 1_024, 1, 100_000);
    this.maxChildrenPerComponent = boundedInteger(options.maxChildrenPerComponent, 256, 1, 10_000);
    this.maxSnapshotNodes = boundedInteger(options.maxSnapshotNodes, 256, 0, 10_000);
    this.maxSnapshotBytes = boundedInteger(options.maxSnapshotBytes, 512 * 1024, 1_024, 16 * 1024 * 1024);
    this.maxTreeDepth = boundedInteger(options.maxTreeDepth ?? options.maxDepth, 32, 1, 256);
    this.closed = false;
  }

  scan(root = globalThis.document) {
    if (!root || this.closed) return [];
    const elements = [];
    if (root.nodeType === 1 && root.matches?.(COMPONENT_SELECTOR) && !isClientOwnedNonLiveElement(root)) elements.push(root);
    root.querySelectorAll?.(COMPONENT_SELECTOR)?.forEach?.((element) => {
      if (!isClientOwnedNonLiveElement(element)) elements.push(element);
    });
    const records = elements.map((element) => this.adopt(element, { deferParent: true })).filter(Boolean);
    for (const record of records) this._linkParent(record);
    this._reconcileDeclaredChildren(records);
    return records;
  }

  adopt(root, options = {}) {
    if (!root || root.nodeType !== 1 || isClientOwnedNonLiveElement(root)) return null;
    let id = options.id || readComponentId(root);
    if (!id) {
      id = `component:${Math.random().toString(36).slice(2, 12)}`;
      try { root.setAttribute('data-rn-cid', id); } catch {}
    }
    id = String(id);
    const metadata = readTreeMetadata(root);
    const name = readComponentName(root);
    assertBrowserDepth(metadata.depth, this.maxTreeDepth, id);
    const existing = this.nodes.get(id);
    if (existing) {
      assertStableBrowserIdentity(existing, metadata, name, root);
      const previousRoot = existing.root;
      const previousParentId = existing.parentId;
      existing.root = root;
      existing.name = name || existing.name;
      existing.key = metadata.componentKey || readKey(root) || existing.key;
      assignTreeMetadata(existing, metadata);
      existing.revision = metadata.componentRevision ?? readRevision(root, existing.revision);
      existing.browserGeneration++;
      existing.updatedAt = Date.now();
      if (previousRoot && previousRoot !== root) this.byRoot.delete(previousRoot);
      this.byRoot.set(root, existing);
      if (!options.deferParent) this._linkParent(existing, previousParentId);
      return existing;
    }

    if (this.nodes.size >= this.maxNodes) {
      throw browserTreeError('RawNode Live browser component graph capacity has been reached.', 'LIVE_BROWSER_TREE_NODE_LIMIT', {
        count: this.nodes.size,
        max: this.maxNodes,
      });
    }
    const scope = this.rootScope.child({ id: `scope:${id}`, componentId: id });
    const record = {
      id,
      name,
      key: metadata.componentKey || readKey(root),
      root,
      treeId: metadata.treeId,
      rootId: metadata.rootId || id,
      parentId: null,
      parentDeclared: metadata.parentDeclared,
      declaredParentId: metadata.parentId,
      path: metadata.path || '/',
      depth: metadata.depth ?? 0,
      treeGeneration: metadata.treeGeneration ?? 1,
      revision: metadata.componentRevision ?? readRevision(root, null),
      componentRevision: metadata.componentRevision ?? readRevision(root, null),
      propsRevision: metadata.propsRevision,
      publicPropsRevision: metadata.publicPropsRevision,
      stateRevision: metadata.stateRevision,
      renderRevision: metadata.renderRevision,
      declaredChildIds: metadata.childIds,
      children: new Set(),
      browserGeneration: 1,
      pending: new Set(),
      scope,
      createdAt: Date.now(),
      updatedAt: Date.now(),
    };
    this.nodes.set(id, record);
    this.byRoot.set(root, record);
    this.ownership?.inspect?.(root);
    if (!options.deferParent) this._linkParent(record);
    void this.lifecycle?.emit?.('component:adopted', {
      componentId: id,
      name: record.name,
      treeId: record.treeId,
      parentId: record.parentId,
    });
    return record;
  }

  _linkParent(record, previousParentId = record.parentId) {
    const parentRoot = closestLiveComponentRoot(record.root?.parentElement);
    const inferredParentId = parentRoot ? readComponentId(parentRoot) : null;
    const candidate = record.parentDeclared ? record.declaredParentId : inferredParentId;
    const parentId = candidate && String(candidate) !== record.id ? String(candidate) : null;

    if (previousParentId && previousParentId !== parentId) this.nodes.get(previousParentId)?.children?.delete?.(record.id);
    record.parentId = parentId;
    if (!parentId) return;

    let parent = this.nodes.get(parentId) || null;
    if (!parent && parentRoot && readComponentId(parentRoot) === parentId) parent = this.adopt(parentRoot, { deferParent: true });
    if (!parent) return;
    if (record.treeId && parent.treeId && record.treeId !== parent.treeId) {
      const declaredParentId = readTreeMetadata(record.root).parentId;
      if (declaredParentId) {
        throw browserTreeError('RawNode Live declared child belongs to another browser component tree.', 'LIVE_BROWSER_TREE_SCOPE_MISMATCH', {
          componentId: record.id,
          parentId,
          treeId: record.treeId,
          parentTreeId: parent.treeId,
        });
      }
      // DOM nesting alone does not make an independently mounted Live root a
      // server-tree child. Preserve it as another root rather than bundling its
      // signed state into the owning tree.
      record.parentId = null;
      return;
    }
    assertNoBrowserCycle(this.nodes, record.id, parent.id);
    if (!parent.children.has(record.id) && parent.children.size >= this.maxChildrenPerComponent) {
      throw browserTreeError('RawNode Live browser child limit has been reached.', 'LIVE_BROWSER_TREE_CHILD_LIMIT', {
        parentId: parent.id,
        count: parent.children.size,
        max: this.maxChildrenPerComponent,
      });
    }
    parent.children.add(record.id);
  }

  _reconcileDeclaredChildren(records = Array.from(this.nodes.values())) {
    for (const record of records) {
      for (const childId of record.declaredChildIds || []) {
        const child = this.nodes.get(childId);
        if (!child) continue;
        if (child.treeId && record.treeId && child.treeId !== record.treeId) continue;
        if (child.parentDeclared && child.declaredParentId !== record.id) continue;
        if (child.parentId && child.parentId !== record.id) this.nodes.get(child.parentId)?.children?.delete?.(child.id);
        assertNoBrowserCycle(this.nodes, child.id, record.id);
        if (!record.children.has(child.id) && record.children.size >= this.maxChildrenPerComponent) {
          throw browserTreeError('RawNode Live declared child manifest exceeds the browser child limit.', 'LIVE_BROWSER_TREE_CHILD_LIMIT', {
            parentId: record.id,
            count: record.children.size,
            max: this.maxChildrenPerComponent,
          });
        }
        child.parentId = record.id;
        record.children.add(child.id);
      }
    }
  }

  get(idOrRoot) {
    if (typeof idOrRoot === 'string') return this.nodes.get(idOrRoot) || null;
    if (idOrRoot && typeof idOrRoot === 'object' && idOrRoot.id && this.nodes.get(String(idOrRoot.id)) === idOrRoot) return idOrRoot;
    return this.byRoot.get(idOrRoot) || null;
  }

  resolve(node) {
    if (!node) return null;
    const root = closestLiveComponentRoot(node);
    return root ? (this.byRoot.get(root) || this.adopt(root)) : null;
  }

  descendants(idOrRoot, options = {}) {
    const record = this.get(idOrRoot) || this.resolve(idOrRoot);
    if (!record) return [];
    const maxNodes = boundedInteger(options.maxNodes, this.maxSnapshotNodes, 0, 10_000);
    const includeSelf = options.includeSelf === true;
    const output = [];
    const seen = new Set();
    const queue = includeSelf ? [record.id] : Array.from(record.children);

    while (queue.length && output.length < maxNodes) {
      const id = String(queue.shift());
      if (seen.has(id)) continue;
      seen.add(id);
      const child = this.nodes.get(id);
      if (!child) {
        if (options.requireComplete === true) {
          throw browserTreeError('RawNode Live browser component graph is missing a declared descendant.', 'LIVE_TREE_SNAPSHOT_BUNDLE_INCOMPLETE', {
            componentId: record.id,
            missingComponentId: id,
          });
        }
        continue;
      }
      if (record.treeId && child.treeId && record.treeId !== child.treeId) continue;
      output.push(child);
      for (const childId of child.children) queue.push(childId);
    }
    if (queue.length && options.requireComplete === true) {
      throw browserTreeError('RawNode Live descendant snapshot branch exceeds the browser node limit.', 'LIVE_TREE_SNAPSHOT_NODE_LIMIT', {
        componentId: record.id,
        max: maxNodes,
      });
    }
    return output;
  }

  collectSnapshotBundle(idOrRoot, options = {}) {
    const record = this.get(idOrRoot) || this.resolve(idOrRoot);
    if (!record || !record.treeId) return [];
    this.scan(record.root);
    const maxNodes = boundedInteger(options.maxNodes, this.maxSnapshotNodes, 0, 10_000);
    const maxBytes = boundedInteger(options.maxBytes, this.maxSnapshotBytes, 1_024, 16 * 1024 * 1024);
    const output = [];
    let bytes = 0;

    for (const child of this.descendants(record, { maxNodes, requireComplete: true })) {
      const rawSnapshot = child.root?.getAttribute?.('raw-snapshot');
      const signature = child.root?.getAttribute?.('raw-signature');
      if (!rawSnapshot || !signature) {
        throw browserTreeError('RawNode Live descendant snapshot bundle is incomplete.', 'LIVE_TREE_SNAPSHOT_BUNDLE_INCOMPLETE', {
          componentId: record.id,
          missingComponentId: child.id,
          reason: !rawSnapshot ? 'missing_snapshot' : 'missing_signature',
        });
      }
      let snapshot;
      try { snapshot = JSON.parse(rawSnapshot); }
      catch {
        throw browserTreeError('RawNode Live descendant snapshot is not valid JSON.', 'LIVE_TREE_SNAPSHOT_BUNDLE_INCOMPLETE', {
          componentId: record.id,
          invalidComponentId: child.id,
          reason: 'invalid_snapshot_json',
        });
      }
      const expectedRootId = String(record.rootId || record.id);
      const valid = snapshot
        && Number(snapshot.v || 0) >= 3
        && String(snapshot.cid || '') === child.id
        && String(snapshot.treeId || '') === String(record.treeId)
        && String(snapshot.rootId || '') === expectedRootId
        && String(snapshot.parentId || '') === String(child.parentId || '')
        && String(snapshot.componentKey || '') === String(child.key || '')
        && Number(snapshot.depth) === Number(child.depth);
      if (!valid) {
        throw browserTreeError('RawNode Live descendant snapshot identity does not match the browser tree.', 'LIVE_TREE_SNAPSHOT_BUNDLE_INCOMPLETE', {
          componentId: record.id,
          invalidComponentId: child.id,
          reason: 'identity_mismatch',
        });
      }
      const entry = { snapshot, signature: String(signature) };
      bytes += estimateBytes(entry);
      if (!Number.isFinite(bytes) || bytes > maxBytes) {
        throw Object.assign(new Error('Live descendant snapshot bundle exceeds the browser byte limit.'), {
          code: 'LIVE_TREE_SNAPSHOT_BYTES_LIMIT',
          details: { componentId: record.id, bytes, maxBytes },
        });
      }
      output.push(entry);
    }
    return output;
  }

  actionMetadata(idOrRoot, options = {}) {
    const record = this.get(idOrRoot) || this.resolve(idOrRoot);
    if (!record || !record.treeId) return Object.create(null);
    return {
      treeId: record.treeId,
      rootId: record.rootId || record.id,
      parentId: record.parentId,
      componentKey: record.key,
      treeGeneration: record.treeGeneration,
      componentRevision: record.componentRevision ?? record.revision,
      propsRevision: record.propsRevision,
      publicPropsRevision: record.publicPropsRevision,
      stateRevision: record.stateRevision,
      renderRevision: record.renderRevision,
      childSnapshots: this.collectSnapshotBundle(record, options),
    };
  }

  updateMetadata(idOrRoot, metadata = {}) {
    const record = this.get(idOrRoot) || this.resolve(idOrRoot);
    if (!record) return false;
    const previousParentId = record.parentId;
    if (metadata.treeId != null) record.treeId = String(metadata.treeId);
    if (metadata.rootId != null) record.rootId = String(metadata.rootId);
    if (Object.prototype.hasOwnProperty.call(metadata, 'parentId')) {
      record.parentDeclared = true;
      record.declaredParentId = metadata.parentId == null ? null : String(metadata.parentId);
    }
    if (metadata.componentKey != null) record.key = String(metadata.componentKey);
    if (metadata.treePath != null) record.path = String(metadata.treePath);
    if (finite(metadata.depth) != null) record.depth = finite(metadata.depth);
    if (finite(metadata.treeGeneration) != null) record.treeGeneration = finite(metadata.treeGeneration);
    if (finite(metadata.componentRevision ?? metadata.revision) != null) {
      record.componentRevision = finite(metadata.componentRevision ?? metadata.revision);
      record.revision = record.componentRevision;
    }
    if (metadata.propsRevision != null) record.propsRevision = String(metadata.propsRevision);
    if (metadata.publicPropsRevision != null) record.publicPropsRevision = String(metadata.publicPropsRevision);
    if (metadata.stateRevision != null) record.stateRevision = String(metadata.stateRevision);
    if (finite(metadata.renderRevision) != null) record.renderRevision = finite(metadata.renderRevision);
    record.updatedAt = Date.now();
    this._linkParent(record, previousParentId);
    return true;
  }

  setRevision(id, revision) {
    const record = this.nodes.get(String(id));
    if (!record) return false;
    record.revision = revision;
    record.componentRevision = revision;
    record.updatedAt = Date.now();
    try {
      record.root?.setAttribute?.('data-rn-revision', String(revision));
      record.root?.setAttribute?.(TREE_ATTRS.componentRevision, String(revision));
    } catch {}
    return true;
  }

  addPending(id, operationId) { const record = this.nodes.get(String(id)); if (!record) return false; record.pending.add(String(operationId)); return true; }
  settlePending(id, operationId) { const record = this.nodes.get(String(id)); if (!record) return false; return record.pending.delete(String(operationId)); }

  async remove(idOrRoot, reason = 'component-removed') {
    const record = this.get(idOrRoot);
    if (!record) return false;
    for (const childId of Array.from(record.children)) await this.remove(childId, reason);
    this.nodes.get(record.parentId)?.children?.delete?.(record.id);
    this.nodes.delete(record.id);
    this.byRoot.delete(record.root);
    this.ownership?.forget?.(record.root);
    await record.scope.close(reason).catch(() => {});
    void this.lifecycle?.emit?.('component:removed', {
      componentId: record.id,
      treeId: record.treeId,
      parentId: record.parentId,
      reason,
    });
    return true;
  }

  prune() {
    const removed = [];
    for (const record of this.nodes.values()) {
      if (record.root?.isConnected === false) removed.push(record.id);
    }
    for (const id of removed) void this.remove(id, 'dom-detached');
    return removed.length;
  }

  snapshot() {
    return Array.from(this.nodes.values(), (record) => ({
      id: record.id,
      name: record.name,
      key: record.key,
      treeId: record.treeId,
      rootId: record.rootId,
      parentId: record.parentId,
      path: record.path,
      depth: record.depth,
      treeGeneration: record.treeGeneration,
      children: Array.from(record.children),
      declaredChildIds: Array.from(record.declaredChildIds || []),
      revision: record.revision,
      componentRevision: record.componentRevision,
      propsRevision: record.propsRevision,
      publicPropsRevision: record.publicPropsRevision,
      stateRevision: record.stateRevision,
      renderRevision: record.renderRevision,
      browserGeneration: record.browserGeneration,
      pending: Array.from(record.pending),
      connected: record.root?.isConnected !== false,
      scope: record.scope.snapshot(),
    }));
  }

  async close() {
    if (this.closed) return;
    this.closed = true;
    for (const id of Array.from(this.nodes.keys())) await this.remove(id, 'graph-closed');
    await this.rootScope.close('graph-closed').catch(() => {});
  }
}

function assignTreeMetadata(record, metadata) {
  if (metadata.treeId != null) record.treeId = metadata.treeId;
  if (metadata.rootId != null) record.rootId = metadata.rootId;
  record.parentDeclared = metadata.parentDeclared;
  record.declaredParentId = metadata.parentId;
  if (metadata.path != null) record.path = metadata.path;
  if (metadata.depth != null) record.depth = metadata.depth;
  if (metadata.treeGeneration != null) record.treeGeneration = metadata.treeGeneration;
  if (metadata.componentRevision != null) record.componentRevision = metadata.componentRevision;
  if (metadata.propsRevision != null) record.propsRevision = metadata.propsRevision;
  if (metadata.publicPropsRevision != null) record.publicPropsRevision = metadata.publicPropsRevision;
  if (metadata.stateRevision != null) record.stateRevision = metadata.stateRevision;
  if (metadata.renderRevision != null) record.renderRevision = metadata.renderRevision;
  record.declaredChildIds = metadata.childIds;
}

function readTreeMetadata(root) {
  const parentDeclared = root?.hasAttribute?.(TREE_ATTRS.parentId) === true;
  return {
    treeId: stringOrNull(root?.getAttribute?.(TREE_ATTRS.treeId)),
    rootId: stringOrNull(root?.getAttribute?.(TREE_ATTRS.rootId)),
    parentDeclared,
    parentId: parentDeclared ? stringOrNull(root?.getAttribute?.(TREE_ATTRS.parentId)) : null,
    componentKey: stringOrNull(root?.getAttribute?.(TREE_ATTRS.componentKey)),
    path: stringOrNull(root?.getAttribute?.(TREE_ATTRS.path)),
    depth: finite(root?.getAttribute?.(TREE_ATTRS.depth)),
    treeGeneration: finite(root?.getAttribute?.(TREE_ATTRS.treeGeneration)),
    componentRevision: finite(root?.getAttribute?.(TREE_ATTRS.componentRevision)),
    propsRevision: stringOrNull(root?.getAttribute?.(TREE_ATTRS.propsRevision)),
    publicPropsRevision: stringOrNull(root?.getAttribute?.(TREE_ATTRS.publicPropsRevision)),
    stateRevision: stringOrNull(root?.getAttribute?.(TREE_ATTRS.stateRevision)),
    renderRevision: finite(root?.getAttribute?.(TREE_ATTRS.renderRevision)),
    childIds: parseChildIds(root?.getAttribute?.(TREE_ATTRS.childIds)),
  };
}

function readComponentName(root) {
  return stringOrNull(root?.getAttribute?.('raw-name') || root?.getAttribute?.('data-rn-component'));
}

function readRevision(root, fallback = null) {
  const raw = root?.getAttribute?.('data-rn-revision') || root?.getAttribute?.('raw-revision');
  return finite(raw) ?? fallback;
}

function parseChildIds(value) {
  if (!value) return [];
  try {
    const parsed = JSON.parse(value);
    if (!Array.isArray(parsed)) return [];
    return Array.from(new Set(parsed.map(String).filter(Boolean))).slice(0, 10_000);
  } catch { return []; }
}

function finite(value) {
  const number = Number(value);
  return Number.isSafeInteger(number) && number >= 0 ? number : null;
}

function stringOrNull(value) { return value == null || value === '' ? null : String(value); }

function assertBrowserDepth(depth, max, componentId) {
  if (depth == null) return;
  if (!Number.isSafeInteger(Number(depth)) || Number(depth) < 0 || Number(depth) > max) {
    throw browserTreeError('RawNode Live browser component depth exceeds the configured limit.', 'LIVE_BROWSER_TREE_DEPTH_LIMIT', {
      componentId,
      depth,
      max,
    });
  }
}

function assertStableBrowserIdentity(record, metadata, name, root) {
  const checks = [
    ['treeId', metadata.treeId, record.treeId],
    ['rootId', metadata.rootId, record.rootId],
    ['componentName', name, record.name],
    ['componentKey', metadata.componentKey || readKey(root), record.key],
    ['path', metadata.path, record.path],
    ['depth', metadata.depth, record.depth],
  ];
  for (const [field, incoming, current] of checks) {
    if (incoming == null || current == null || String(incoming) === String(current)) continue;
    throw browserTreeError('RawNode Live browser component identity changed for a stable component ID.', 'LIVE_BROWSER_TREE_IDENTITY_MISMATCH', {
      componentId: record.id,
      field,
      expected: current,
      received: incoming,
    });
  }
}

function assertNoBrowserCycle(nodes, childId, parentId) {
  let cursor = parentId;
  const seen = new Set([String(childId)]);
  while (cursor) {
    const id = String(cursor);
    if (seen.has(id)) {
      throw browserTreeError('RawNode Live browser component graph contains a cycle.', 'LIVE_BROWSER_TREE_CYCLE', {
        componentId: childId,
        parentId,
      });
    }
    seen.add(id);
    cursor = nodes.get(id)?.parentId || null;
  }
}

function browserTreeError(message, code, details = null) {
  return Object.assign(new Error(message), { name: 'LiveBrowserTreeError', code, details });
}

export { COMPONENT_SELECTOR, TREE_ATTRS, readTreeMetadata };
export default LiveComponentGraph;
