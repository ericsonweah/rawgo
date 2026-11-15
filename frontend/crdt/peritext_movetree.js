'use strict';

/**
 * Zero-dependency Isomorphic Collaborative Rich-Text & Hierarchy CRDTs (`@rawgo/frontend/crdt` v1.11.0):
 * 1. `PeritextDoc` — Fugue causal character tree (Weidner, Gentle & Kleppmann 2023) +
 *    Peritext inline mark spans (Litt, Lim, Kleppmann & van Hardenberg 2022) with `'before'`/`'after'`
 *    boundary anchors, deterministic `toPlainText()` & `toAnnotatedRuns()`, and commutative JSON op merge.
 * 2. `MoveTree` — Kleppmann et al. (2021/2022) causal-ordered replicated tree (`moveNode`) with
 *    automatic undo-do-redo log guaranteeing zero cycles and identical converged state across
 *    all operation arrival permutations.
 *
 * Pure vanilla ES2022 — 0 npm dependencies, 0 `node:*` imports, inert on module import.
 */

export const PERITEXT_HEAD_ID = '0@ROOT';
export const PERITEXT_TAIL_ID = '9007199254740991@ TAIL';
export const MOVETREE_ROOT_ID = 'ROOT';
export const MOVETREE_TRASH_ID = 'TRASH';

function isPlainObject(v) {
  return Boolean(v) && typeof v === 'object' && !Array.isArray(v);
}

function cloneJSONValue(v) {
  if (v === undefined || v === null || typeof v !== 'object') {
    return v;
  }
  return structuredClone(v);
}

/**
 * Parses `"counter@peer"` into `{ counter, peer }`.
 */
export function parseCRDTOpId(opId) {
  if (typeof opId !== 'string') {
    throw new TypeError(`Invalid CRDT opId: expected string, got ${typeof opId}`);
  }
  const atIdx = opId.indexOf('@');
  if (atIdx <= 0 || atIdx === opId.length - 1) {
    throw new Error(`Malformed CRDT opId "${opId}" (expected "<counter>@<peer>")`);
  }
  const counter = Number(opId.slice(0, atIdx));
  if (!Number.isInteger(counter) || counter < 0) {
    throw new Error(`Invalid Lamport counter in opId "${opId}"`);
  }
  const peer = opId.slice(atIdx + 1);
  return { counter, peer };
}

/**
 * Total Lamport order on CRDT operation IDs (`counter` ascending, tie-broken by `peer` code-unit order).
 */
export function compareCRDTOpId(aId, bId) {
  if (aId === bId) return 0;
  const a = typeof aId === 'string' ? parseCRDTOpId(aId) : aId;
  const b = typeof bId === 'string' ? parseCRDTOpId(bId) : bId;
  if (a.counter !== b.counter) {
    return a.counter - b.counter;
  }
  return a.peer < b.peer ? -1 : a.peer > b.peer ? 1 : 0;
}

function insertSortedById(arr, item, getId = (x) => x.id) {
  const itemId = getId(item);
  let lo = 0;
  let hi = arr.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    const cmp = compareCRDTOpId(getId(arr[mid]), itemId);
    if (cmp < 0) {
      lo = mid + 1;
    } else {
      hi = mid;
    }
  }
  arr.splice(lo, 0, item);
  return lo;
}

function canonicalStringify(value) {
  if (value === null || typeof value !== 'object') {
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) {
    return `[${value.map((x) => canonicalStringify(x)).join(',')}]`;
  }
  const keys = Object.keys(value).sort();
  return `{${keys.map((k) => `${JSON.stringify(k)}:${canonicalStringify(value[k])}`).join(',')}}`;
}

// ============================================================================
// 1. `PeritextDoc` — Fugue Causal Character Tree + Peritext Inline Mark Spans
// ============================================================================

function validateAnchorFlag(flag, label) {
  if (flag !== 'before' && flag !== 'after') {
    throw new Error(`Invalid Peritext ${label} "${flag}": expected "before" or "after"`);
  }
  return flag;
}

function resolveAnchorFlags(options = {}) {
  if (typeof options.expand === 'string') {
    switch (options.expand) {
      case 'after':
        return { startAnchor: 'before', endAnchor: 'before' };
      case 'before':
        return { startAnchor: 'after', endAnchor: 'after' };
      case 'both':
        return { startAnchor: 'after', endAnchor: 'before' };
      case 'none':
        return { startAnchor: 'before', endAnchor: 'after' };
      default:
        throw new Error(`Unsupported Peritext expand mode "${options.expand}"`);
    }
  }
  const startAnchor = validateAnchorFlag(options.startAnchor ?? 'before', 'startAnchor');
  const endAnchor = validateAnchorFlag(options.endAnchor ?? 'after', 'endAnchor');
  return { startAnchor, endAnchor };
}

/**
 * Isomorphic Rich-Text CRDT combining Fugue's maximal non-interleaving sequence tree
 * with Peritext's boundary-anchored inline formatting spans.
 */
export class PeritextDoc {
  constructor(peerId = 'peer-1') {
    if (typeof peerId !== 'string' || !peerId.trim()) {
      throw new Error('PeritextDoc requires a non-empty peerId string');
    }
    this.peerId = peerId.trim();
    this.clock = 0;

    const headNode = {
      id: PERITEXT_HEAD_ID,
      char: '',
      parentId: null,
      side: 'R',
      deleted: true,
      leftChildren: [],
      rightChildren: [],
    };
    const tailNode = {
      id: PERITEXT_TAIL_ID,
      char: '',
      parentId: null,
      side: 'R',
      deleted: true,
      leftChildren: [],
      rightChildren: [],
    };

    this._head = headNode;
    this._tail = tailNode;
    this._nodes = new Map([
      [PERITEXT_HEAD_ID, headNode],
      [PERITEXT_TAIL_ID, tailNode],
    ]);
    this._pendingChildren = new Map();
    this._tombstoneIds = new Set();
    this._markOps = [];
    this._opsById = new Map();

    this._cacheDirty = true;
    this._cachedFullSeq = null;
    this._cachedFullIndexById = null;
    this._cachedVisibleNodes = null;
  }

  _nextOpId() {
    this.clock += 1;
    return `${this.clock}@${this.peerId}`;
  }

  _observeOpId(opId) {
    const { counter } = parseCRDTOpId(opId);
    if (counter > this.clock) {
      this.clock = counter;
    }
  }

  _invalidateCache() {
    this._cacheDirty = true;
    this._cachedFullSeq = null;
    this._cachedFullIndexById = null;
    this._cachedVisibleNodes = null;
  }

  _ensureSequenceCache() {
    if (!this._cacheDirty && this._cachedFullSeq) {
      return;
    }
    const fullSeq = [];
    const fullIndexById = new Map();
    const visibleNodes = [];

    // Iterative explicit-stack in-order traversal of Fugue tree so deep documents never overflow JS call stack
    const stack = [{ node: this._head, stage: 0 }];
    while (stack.length > 0) {
      const frame = stack[stack.length - 1];
      const { node, stage } = frame;
      if (stage === 0) {
        frame.stage = 1;
        for (let i = node.leftChildren.length - 1; i >= 0; i--) {
          stack.push({ node: node.leftChildren[i], stage: 0 });
        }
      } else if (stage === 1) {
        frame.stage = 2;
        fullIndexById.set(node.id, fullSeq.length);
        fullSeq.push(node);
        if (!node.deleted && node.id !== PERITEXT_HEAD_ID && node.id !== PERITEXT_TAIL_ID) {
          visibleNodes.push(node);
        }
        // Right children generated concurrently at the same origin: sort descending by Lamport ID
        // so higher Lamport IDs appear first (matching RGA/Fugue tie-breaking) while keeping subtrees intact.
        for (let i = 0; i < node.rightChildren.length; i++) {
          stack.push({ node: node.rightChildren[i], stage: 0 });
        }
      } else {
        stack.pop();
      }
    }

    fullIndexById.set(PERITEXT_TAIL_ID, fullSeq.length);
    fullSeq.push(this._tail);

    this._cachedFullSeq = fullSeq;
    this._cachedFullIndexById = fullIndexById;
    this._cachedVisibleNodes = visibleNodes;
    this._cacheDirty = false;
  }

  get length() {
    this._ensureSequenceCache();
    return this._cachedVisibleNodes.length;
  }

  _attachToParent(parentNode, childNode) {
    if (childNode.side === 'L') {
      insertSortedById(parentNode.leftChildren, childNode, (n) => n.id);
    } else {
      insertSortedById(parentNode.rightChildren, childNode, (n) => n.id);
    }
  }

  _integrateInsertOp(op) {
    if (this._nodes.has(op.id)) {
      return;
    }
    const node = {
      id: op.id,
      char: op.char,
      parentId: op.parentId,
      side: op.side === 'L' ? 'L' : 'R',
      deleted: this._tombstoneIds.has(op.id),
      leftChildren: [],
      rightChildren: [],
    };
    this._nodes.set(op.id, node);

    const parent = this._nodes.get(op.parentId);
    if (parent) {
      this._attachToParent(parent, node);
    } else {
      let waiting = this._pendingChildren.get(op.parentId);
      if (!waiting) {
        waiting = [];
        this._pendingChildren.set(op.parentId, waiting);
      }
      waiting.push(node);
    }

    // Attach any children that arrived out-of-order before this node
    const bufferedChildren = this._pendingChildren.get(op.id);
    if (bufferedChildren) {
      this._pendingChildren.delete(op.id);
      for (const child of bufferedChildren) {
        this._attachToParent(node, child);
      }
    }

    this._invalidateCache();
  }

  _integrateDeleteOp(op) {
    this._tombstoneIds.add(op.targetId);
    const target = this._nodes.get(op.targetId);
    if (target && !target.deleted) {
      target.deleted = true;
      this._invalidateCache();
    }
  }

  _integrateMarkOp(op) {
    insertSortedById(this._markOps, {
      id: op.id,
      action: op.type === 'removeMark' ? 'removeMark' : 'addMark',
      markType: op.markType,
      attrs: op.attrs !== undefined ? cloneJSONValue(op.attrs) : true,
      start: { opId: op.start.opId, anchor: validateAnchorFlag(op.start.anchor, 'start.anchor') },
      end: { opId: op.end.opId, anchor: validateAnchorFlag(op.end.anchor, 'end.anchor') },
    });
  }

  /**
   * Applies a single JSON-serializable CRDT operation (`insert`, `delete`, `addMark`, `removeMark`).
   * Commutative, associative, and idempotent across arbitrary arrival orders.
   */
  applyOp(op) {
    if (!isPlainObject(op) || typeof op.id !== 'string' || typeof op.type !== 'string') {
      throw new Error('PeritextDoc.applyOp requires a valid operation object with id and type');
    }
    if (this._opsById.has(op.id)) {
      return false;
    }
    this._observeOpId(op.id);
    const storedOp = cloneJSONValue(op);
    this._opsById.set(op.id, storedOp);

    switch (op.type) {
      case 'insert':
        if (typeof op.char !== 'string' || !op.parentId) {
          throw new Error('Invalid Peritext insert op');
        }
        this._integrateInsertOp(storedOp);
        break;
      case 'delete':
        if (typeof op.targetId !== 'string' || !op.targetId) {
          throw new Error('Invalid Peritext delete op');
        }
        this._integrateDeleteOp(storedOp);
        break;
      case 'addMark':
      case 'removeMark':
        if (typeof op.markType !== 'string' || !op.markType.trim() || !isPlainObject(op.start) || !isPlainObject(op.end)) {
          throw new Error(`Invalid Peritext ${op.type} op`);
        }
        this._integrateMarkOp(storedOp);
        break;
      default:
        throw new Error(`Unsupported PeritextDoc operation type "${op.type}"`);
    }
    return true;
  }

  /**
   * Merges an iterable/array of operations from remote peers in any arrival order.
   */
  mergeOps(ops) {
    if (!Array.isArray(ops)) {
      throw new TypeError('PeritextDoc.mergeOps expects an array of operations');
    }
    let appliedCount = 0;
    for (const op of ops) {
      if (this.applyOp(op)) {
        appliedCount += 1;
      }
    }
    return appliedCount;
  }

  /**
   * Exports all known operations in canonical Lamport order as plain JSON objects.
   */
  exportOps() {
    const all = [...this._opsById.values()];
    all.sort((a, b) => compareCRDTOpId(a.id, b.id));
    return cloneJSONValue(all);
  }

  /**
   * Creates an independent replica forked from the current document state under `newPeerId`.
   */
  fork(newPeerId) {
    const copy = new PeritextDoc(newPeerId);
    copy.mergeOps(this.exportOps());
    return copy;
  }

  /**
   * Inserts `text` (split by Unicode code point) at visible index `index` using Fugue's
   * non-interleaving tree placement rule, returning the generated operations array.
   */
  insertText(index, text) {
    if (typeof text !== 'string') {
      throw new TypeError('insertText requires a string');
    }
    const chars = Array.from(text);
    if (chars.length === 0) return [];

    this._ensureSequenceCache();
    const visibleLen = this._cachedVisibleNodes.length;
    if (!Number.isInteger(index) || index < 0 || index > visibleLen) {
      throw new RangeError(`insertText index ${index} out of bounds [0, ${visibleLen}]`);
    }

    const generated = [];
    let curIndex = index;
    for (const ch of chars) {
      this._ensureSequenceCache();
      const leftNode = curIndex === 0 ? this._head : this._cachedVisibleNodes[curIndex - 1];
      let parentId;
      let side;
      if (leftNode.rightChildren.length === 0) {
        parentId = leftNode.id;
        side = 'R';
      } else {
        const leftFullIdx = this._cachedFullIndexById.get(leftNode.id);
        const nextFullNode = this._cachedFullSeq[leftFullIdx + 1];
        parentId = nextFullNode.id;
        side = 'L';
      }

      const op = {
        type: 'insert',
        id: this._nextOpId(),
        char: ch,
        parentId,
        side,
      };
      this.applyOp(op);
      generated.push(op);
      curIndex += 1;
    }
    return generated;
  }

  /**
   * Deletes `count` visible characters starting at `index`, returning the generated tombstoning ops.
   */
  deleteText(index, count = 1) {
    this._ensureSequenceCache();
    const visibleLen = this._cachedVisibleNodes.length;
    if (!Number.isInteger(index) || index < 0 || !Number.isInteger(count) || count < 0 || index + count > visibleLen) {
      throw new RangeError(`deleteText(${index}, ${count}) out of bounds for length ${visibleLen}`);
    }
    if (count === 0) return [];

    const targets = this._cachedVisibleNodes.slice(index, index + count).map((n) => n.id);
    const ops = [];
    for (const targetId of targets) {
      const op = {
        type: 'delete',
        id: this._nextOpId(),
        targetId,
      };
      this.applyOp(op);
      ops.push(op);
    }
    return ops;
  }

  _resolveBoundaryAnchors(start, end, options = {}) {
    this._ensureSequenceCache();
    const visible = this._cachedVisibleNodes;
    const visibleLen = visible.length;
    if (!Number.isInteger(start) || !Number.isInteger(end) || start < 0 || end < start || end > visibleLen) {
      throw new RangeError(`Mark range [${start}, ${end}] out of bounds for length ${visibleLen}`);
    }

    const { startAnchor, endAnchor } = resolveAnchorFlags(options);

    // Peritext boundary anchor resolution (Litt et al. 2022 §4.1 Table 2):
    // - At start index `s`:
    //   * 'before': anchored immediately before `visible[s]` (or TAIL if s === visibleLen) -> does NOT expand left
    //   * 'after':  anchored immediately after `visible[s - 1]` (or HEAD if s === 0) -> DOES expand left
    // - At end index `e`:
    //   * 'after':  anchored immediately after `visible[e - 1]` (or HEAD if e === 0) -> does NOT expand right
    //   * 'before': anchored immediately before `visible[e]` (or TAIL if e === visibleLen) -> DOES expand right
    const startRef = startAnchor === 'before'
      ? { opId: start < visibleLen ? visible[start].id : PERITEXT_TAIL_ID, anchor: 'before' }
      : { opId: start > 0 ? visible[start - 1].id : PERITEXT_HEAD_ID, anchor: 'after' };

    const endRef = endAnchor === 'after'
      ? { opId: end > 0 ? visible[end - 1].id : PERITEXT_HEAD_ID, anchor: 'after' }
      : { opId: end < visibleLen ? visible[end].id : PERITEXT_TAIL_ID, anchor: 'before' };

    return { startRef, endRef };
  }

  /**
   * Adds an inline mark span over visible slice `[start, end)` with Peritext `'before'`/`'after'`
   * boundary anchor flags (or `expand: 'after' | 'before' | 'both' | 'none'`).
   */
  addMark(start, end, markType, options = {}) {
    if (typeof markType !== 'string' || !markType.trim()) {
      throw new Error('addMark requires a non-empty markType string');
    }
    const { startRef, endRef } = this._resolveBoundaryAnchors(start, end, options);
    const attrs = options.attrs !== undefined ? cloneJSONValue(options.attrs) : true;
    const op = {
      type: 'addMark',
      id: this._nextOpId(),
      markType: markType.trim(),
      attrs,
      start: startRef,
      end: endRef,
    };
    this.applyOp(op);
    return op;
  }

  /**
   * Removes an inline mark `markType` over visible slice `[start, end)` with Peritext `'before'`/`'after'`
   * boundary anchor flags (defaulting to `{ startAnchor: 'after', endAnchor: 'before' }` so boundary
   * extensions are cleanly severed unless overridden).
   */
  removeMark(start, end, markType, options = {}) {
    if (typeof markType !== 'string' || !markType.trim()) {
      throw new Error('removeMark requires a non-empty markType string');
    }
    const effectiveOpts = {
      startAnchor: options.startAnchor ?? 'after',
      endAnchor: options.endAnchor ?? 'before',
      ...(options.expand ? { expand: options.expand } : {}),
    };
    const { startRef, endRef } = this._resolveBoundaryAnchors(start, end, effectiveOpts);
    const op = {
      type: 'removeMark',
      id: this._nextOpId(),
      markType: markType.trim(),
      start: startRef,
      end: endRef,
    };
    this.applyOp(op);
    return op;
  }

  _anchorHalfPosition(anchorObj) {
    const fullIdx = this._cachedFullIndexById.get(anchorObj.opId);
    if (fullIdx === undefined) {
      return null;
    }
    return anchorObj.anchor === 'before' ? fullIdx * 2 : fullIdx * 2 + 1;
  }

  /**
   * Materializes the converged plain-text string.
   */
  toPlainText() {
    this._ensureSequenceCache();
    let out = '';
    for (const node of this._cachedVisibleNodes) {
      out += node.char;
    }
    return out;
  }

  /**
   * Materializes minimal deterministic rich-text runs:
   * `Array<{ text: string, marks: Record<string, true | Record<string, unknown>> }>`.
   */
  toAnnotatedRuns() {
    this._ensureSequenceCache();
    const visible = this._cachedVisibleNodes;
    if (visible.length === 0) {
      return [];
    }

    // Pre-resolve mark intervals in half-step coordinates over the full Fugue sequence
    const resolvedMarks = [];
    for (const m of this._markOps) {
      const startPos = this._anchorHalfPosition(m.start);
      const endPos = this._anchorHalfPosition(m.end);
      if (startPos === null || endPos === null || endPos < startPos) {
        continue;
      }
      resolvedMarks.push({
        action: m.action,
        markType: m.markType,
        attrs: m.attrs,
        startPos,
        endPos,
      });
    }

    const runs = [];
    let currentSig = null;
    let currentMarksObj = null;
    let currentText = '';

    for (const node of visible) {
      const fullIdx = this._cachedFullIndexById.get(node.id);
      const charPos = fullIdx * 2 + 0.5;

      const active = new Map();
      for (const m of resolvedMarks) {
        if (charPos >= m.startPos && charPos <= m.endPos) {
          if (m.action === 'addMark') {
            active.set(m.markType, m.attrs);
          } else {
            active.delete(m.markType);
          }
        }
      }

      const sortedKeys = [...active.keys()].sort();
      const marksObj = {};
      for (const k of sortedKeys) {
        marksObj[k] = cloneJSONValue(active.get(k));
      }
      const sig = canonicalStringify(marksObj);

      if (sig === currentSig) {
        currentText += node.char;
      } else {
        if (currentSig !== null) {
          runs.push({ text: currentText, marks: currentMarksObj });
        }
        currentSig = sig;
        currentMarksObj = marksObj;
        currentText = node.char;
      }
    }

    if (currentSig !== null) {
      runs.push({ text: currentText, marks: currentMarksObj });
    }
    return runs;
  }
}

// ============================================================================
// 2. `MoveTree` — Kleppmann Causal-Ordered Cycle-Free Replicated Tree
// ============================================================================

function compareMoveOp(a, b) {
  if (a.counter !== b.counter) {
    return a.counter - b.counter;
  }
  if (a.peer !== b.peer) {
    return a.peer < b.peer ? -1 : 1;
  }
  return 0;
}

/**
 * Kleppmann et al. (2021/2022) Replicated Tree CRDT supporting concurrent `moveNode`
 * operations with provably zero cycles and strong eventual consistency regardless of
 * network delivery order.
 */
export class MoveTree {
  constructor(peerId = 'peer-1') {
    if (typeof peerId !== 'string' || !peerId.trim()) {
      throw new Error('MoveTree requires a non-empty peerId string');
    }
    this.peerId = peerId.trim();
    this.clock = 0;

    // nodeId -> { parentId: string, meta: unknown }
    this._state = new Map();
    // Sorted log of { op, oldExisted, oldParentId, oldMeta, applied }
    this._log = [];
    this._seenIds = new Set();
  }

  _nextOpId() {
    this.clock += 1;
    return { counter: this.clock, peer: this.peerId, id: `${this.clock}@${this.peerId}` };
  }

  /**
   * Returns `true` iff `ancestorId` is an ancestor of `nodeId` (or `ancestorId === nodeId`)
   * in the current materialized tree state.
   */
  isAncestor(ancestorId, nodeId) {
    if (ancestorId === nodeId) {
      return true;
    }
    let cur = nodeId;
    const visited = new Set();
    while (cur && cur !== MOVETREE_ROOT_ID && cur !== MOVETREE_TRASH_ID) {
      if (visited.has(cur)) {
        // Defensive guard — unreachable under Kleppmann invariant
        return true;
      }
      visited.add(cur);
      const entry = this._state.get(cur);
      if (!entry) {
        return false;
      }
      if (entry.parentId === ancestorId) {
        return true;
      }
      cur = entry.parentId;
    }
    return false;
  }

  /**
   * Verifies that no node in the materialized state participates in a parent cycle.
   */
  hasCycle() {
    for (const nodeId of this._state.keys()) {
      const seen = new Set([nodeId]);
      let cur = this._state.get(nodeId)?.parentId;
      while (cur && cur !== MOVETREE_ROOT_ID && cur !== MOVETREE_TRASH_ID) {
        if (seen.has(cur)) {
          return true;
        }
        seen.add(cur);
        cur = this._state.get(cur)?.parentId;
      }
    }
    return false;
  }

  _doEntry(logEntry) {
    const { op } = logEntry;
    const existing = this._state.get(op.nodeId);
    if (existing) {
      logEntry.oldExisted = true;
      logEntry.oldParentId = existing.parentId;
      logEntry.oldMeta = cloneJSONValue(existing.meta);
    } else {
      logEntry.oldExisted = false;
      logEntry.oldParentId = null;
      logEntry.oldMeta = undefined;
    }

    // Built-in roots cannot be moved, and moving `nodeId` under itself or any descendant is rejected
    if (
      op.nodeId === MOVETREE_ROOT_ID ||
      op.nodeId === MOVETREE_TRASH_ID ||
      op.nodeId === op.newParentId ||
      this.isAncestor(op.nodeId, op.newParentId)
    ) {
      logEntry.applied = false;
      return;
    }

    const effectiveMeta = op.hasMeta
      ? cloneJSONValue(op.meta)
      : (logEntry.oldExisted ? cloneJSONValue(logEntry.oldMeta) : null);

    this._state.set(op.nodeId, {
      parentId: op.newParentId,
      meta: effectiveMeta,
    });
    logEntry.applied = true;
  }

  _undoEntry(logEntry) {
    if (!logEntry.applied) {
      return;
    }
    if (logEntry.oldExisted) {
      this._state.set(logEntry.op.nodeId, {
        parentId: logEntry.oldParentId,
        meta: cloneJSONValue(logEntry.oldMeta),
      });
    } else {
      this._state.delete(logEntry.op.nodeId);
    }
    logEntry.applied = false;
  }

  _normalizeOp(rawOp) {
    if (!isPlainObject(rawOp)) {
      throw new Error('MoveTree operation must be a plain object');
    }
    let counter = rawOp.counter;
    let peer = rawOp.peer;
    let id = rawOp.id;
    if (typeof id === 'string' && (counter === undefined || peer === undefined)) {
      const parsed = parseCRDTOpId(id);
      counter = parsed.counter;
      peer = parsed.peer;
    } else if (Number.isInteger(counter) && counter >= 0 && typeof peer === 'string' && peer) {
      id = `${counter}@${peer}`;
    } else {
      throw new Error('MoveTree operation requires id ("<counter>@<peer>") or { counter, peer }');
    }
    if (typeof rawOp.nodeId !== 'string' || !rawOp.nodeId) {
      throw new Error('MoveTree operation requires non-empty nodeId');
    }
    if (typeof rawOp.newParentId !== 'string' || !rawOp.newParentId) {
      throw new Error('MoveTree operation requires non-empty newParentId');
    }
    const hasMeta = 'hasMeta' in rawOp ? Boolean(rawOp.hasMeta) : rawOp.meta !== undefined;
    return {
      type: 'move',
      id,
      counter,
      peer,
      nodeId: rawOp.nodeId,
      newParentId: rawOp.newParentId,
      hasMeta,
      meta: hasMeta ? cloneJSONValue(rawOp.meta) : undefined,
    };
  }

  /**
   * Integrates a local or remote move operation using Kleppmann's undo-do-redo log:
   * 1. Undo all log entries strictly newer than `op`
   * 2. Execute `op` (rejecting cycle-forming moves as safe no-ops)
   * 3. Redo all newer log entries in canonical Lamport order
   */
  applyOp(rawOp) {
    const op = this._normalizeOp(rawOp);
    if (this._seenIds.has(op.id)) {
      return false;
    }
    this._seenIds.add(op.id);
    if (op.counter > this.clock) {
      this.clock = op.counter;
    }

    // Binary search insertion position in `this._log`
    let lo = 0;
    let hi = this._log.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (compareMoveOp(this._log[mid].op, op) < 0) {
        lo = mid + 1;
      } else {
        hi = mid;
      }
    }
    const insertIdx = lo;

    // 1. Undo suffix in reverse chronological order
    for (let i = this._log.length - 1; i >= insertIdx; i--) {
      this._undoEntry(this._log[i]);
    }

    // 2. Splice new log entry
    const entry = {
      op,
      oldExisted: false,
      oldParentId: null,
      oldMeta: undefined,
      applied: false,
    };
    this._log.splice(insertIdx, 0, entry);

    // 3. Do/Redo from insertIdx forward in canonical Lamport order
    for (let i = insertIdx; i < this._log.length; i++) {
      this._doEntry(this._log[i]);
    }

    return true;
  }

  mergeOps(ops) {
    if (!Array.isArray(ops)) {
      throw new TypeError('MoveTree.mergeOps expects an array of move operations');
    }
    let applied = 0;
    for (const op of ops) {
      if (this.applyOp(op)) {
        applied += 1;
      }
    }
    return applied;
  }

  exportOps() {
    return this._log.map((entry) => cloneJSONValue(entry.op));
  }

  getLogSnapshot() {
    return this._log.map((entry) => ({
      op: cloneJSONValue(entry.op),
      applied: entry.applied,
      oldExisted: entry.oldExisted,
      oldParentId: entry.oldParentId,
    }));
  }

  fork(newPeerId) {
    const replica = new MoveTree(newPeerId);
    replica.mergeOps(this.exportOps());
    return replica;
  }

  /**
   * Generates and applies a causal move operation moving (or creating) `nodeId` under `newParentId`.
   */
  moveNode(nodeId, newParentId, meta = undefined) {
    if (typeof nodeId !== 'string' || !nodeId.trim()) {
      throw new Error('moveNode requires a non-empty nodeId');
    }
    if (typeof newParentId !== 'string' || !newParentId.trim()) {
      throw new Error('moveNode requires a non-empty newParentId');
    }
    const { counter, peer, id } = this._nextOpId();
    const hasMeta = arguments.length >= 3 && meta !== undefined;
    const op = {
      type: 'move',
      id,
      counter,
      peer,
      nodeId: nodeId.trim(),
      newParentId: newParentId.trim(),
      hasMeta,
      ...(hasMeta ? { meta: cloneJSONValue(meta) } : {}),
    };
    this.applyOp(op);
    return cloneJSONValue(op);
  }

  createNode(nodeId, parentId = MOVETREE_ROOT_ID, meta = {}) {
    return this.moveNode(nodeId, parentId, meta);
  }

  deleteNode(nodeId, meta = undefined) {
    return meta === undefined
      ? this.moveNode(nodeId, MOVETREE_TRASH_ID)
      : this.moveNode(nodeId, MOVETREE_TRASH_ID, meta);
  }

  getParent(nodeId) {
    return this._state.get(nodeId)?.parentId ?? null;
  }

  getMeta(nodeId) {
    const entry = this._state.get(nodeId);
    return entry ? cloneJSONValue(entry.meta) : undefined;
  }

  getNode(nodeId) {
    const entry = this._state.get(nodeId);
    if (!entry) return null;
    return {
      id: nodeId,
      parentId: entry.parentId,
      meta: cloneJSONValue(entry.meta),
    };
  }

  getChildren(parentId = MOVETREE_ROOT_ID) {
    const children = [];
    for (const [nodeId, entry] of this._state.entries()) {
      if (entry.parentId === parentId) {
        children.push(nodeId);
      }
    }
    children.sort();
    return children;
  }

  /**
   * Materializes a deterministic nested tree snapshot rooted at `rootId` (default `"ROOT"`).
   */
  toHierarchy(rootId = MOVETREE_ROOT_ID) {
    const childrenByParent = new Map();
    for (const [nodeId, entry] of this._state.entries()) {
      let list = childrenByParent.get(entry.parentId);
      if (!list) {
        list = [];
        childrenByParent.set(entry.parentId, list);
      }
      list.push(nodeId);
    }
    for (const list of childrenByParent.values()) {
      list.sort();
    }

    const buildSubtree = (id) => {
      const entry = this._state.get(id);
      const childIds = childrenByParent.get(id) || [];
      return {
        id,
        meta: entry ? cloneJSONValue(entry.meta) : null,
        children: childIds.map((cid) => buildSubtree(cid)),
      };
    };

    return buildSubtree(rootId);
  }
}
