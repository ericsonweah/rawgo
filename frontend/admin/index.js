'use strict';

import {
  MOVETREE_ROOT_ID,
  MoveTree,
  PeritextDoc,
} from '../crdt/index.js';

/**
 * RawGo Admin Isomorphic & Browser Enhancement Module (`@rawgo/frontend/admin`)
 * Zero external dependencies. Bridges primitives/admin HTML/JSON contracts with
 * StudioBlock (<raw-editor>), Command Palette navigation, and Bulk Selection state.
 */

const ALLOWED_BLOCK_TYPES = new Set([
  'paragraph',
  'heading',
  'quote',
  'code',
  'list',
  'callout',
  'image',
  'divider',
]);

export function isSafeAdminURL(rawUrl) {
  const u = String(rawUrl ?? '').trim();
  if (!u) return true;
  const low = u.toLowerCase();
  return (
    low.startsWith('http://') ||
    low.startsWith('https://') ||
    low.startsWith('mailto:') ||
    (low.startsWith('/') && !low.startsWith('//')) ||
    low.startsWith('#')
  );
}

export function computeBlockReadingStats(blocks = []) {
  let words = 0;
  const count = (s) =>
    String(s ?? '')
      .trim()
      .split(/\s+/)
      .filter(Boolean).length;
  for (const blk of Array.isArray(blocks) ? blocks : []) {
    words += count(blk?.text) + count(blk?.caption);
    if (Array.isArray(blk?.items)) {
      for (const it of blk.items) words += count(it);
    }
  }
  return {
    words,
    readingMinutes: words > 0 ? Math.max(1, Math.ceil(words / 200)) : 0,
  };
}

export class AdminBlockComposerState {
  #blocks = [];
  #seq = 0;

  constructor(initialBlocks = []) {
    if (Array.isArray(initialBlocks)) {
      for (const blk of initialBlocks) {
        this.insertBlock(blk);
      }
    }
  }

  get length() {
    return this.#blocks.length;
  }

  snapshot() {
    return this.#blocks.map((b) => ({
      ...b,
      items: Array.isArray(b.items) ? [...b.items] : undefined,
      attrs: b.attrs ? { ...b.attrs } : undefined,
    }));
  }

  insertBlock(spec = {}, index = this.#blocks.length) {
    const type = String(spec.type || 'paragraph').toLowerCase().trim();
    if (!ALLOWED_BLOCK_TYPES.has(type)) {
      throw new Error(`Unsupported admin block type: ${type}`);
    }
    if (spec.url && !isSafeAdminURL(spec.url)) {
      throw new Error(`Unsafe URL scheme in admin block: ${spec.url}`);
    }
    this.#seq += 1;
    const block = {
      id: String(spec.id || `blk_${this.#seq}`),
      type,
      level: type === 'heading' ? Math.min(6, Math.max(1, Number(spec.level) || 2)) : undefined,
      text: spec.text != null ? String(spec.text) : '',
      language: spec.language ? String(spec.language) : undefined,
      url: spec.url ? String(spec.url) : undefined,
      alt: spec.alt ? String(spec.alt) : undefined,
      caption: spec.caption ? String(spec.caption) : undefined,
      tone: spec.tone ? String(spec.tone) : undefined,
      ordered: type === 'list' ? Boolean(spec.ordered) : undefined,
      items: Array.isArray(spec.items) ? spec.items.map(String) : undefined,
    };
    const clamped = Math.max(0, Math.min(this.#blocks.length, Number(index)));
    this.#blocks.splice(clamped, 0, block);
    return { ...block };
  }

  duplicateBlock(id) {
    const idx = this.#blocks.findIndex((b) => b.id === id);
    if (idx < 0) return null;
    const src = this.#blocks[idx];
    return this.insertBlock(
      {
        ...src,
        id: undefined,
        items: Array.isArray(src.items) ? [...src.items] : undefined,
      },
      idx + 1,
    );
  }

  updateBlock(id, patch = {}) {
    const idx = this.#blocks.findIndex((b) => b.id === id);
    if (idx < 0) return null;
    if (patch.url && !isSafeAdminURL(patch.url)) {
      throw new Error(`Unsafe URL scheme in admin block: ${patch.url}`);
    }
    const next = { ...this.#blocks[idx] };
    if (patch.text !== undefined) next.text = String(patch.text);
    if (patch.level !== undefined && next.type === 'heading') {
      next.level = Math.min(6, Math.max(1, Number(patch.level) || 2));
    }
    if (patch.language !== undefined) next.language = String(patch.language);
    if (patch.url !== undefined) next.url = String(patch.url);
    if (patch.alt !== undefined) next.alt = String(patch.alt);
    if (patch.caption !== undefined) next.caption = String(patch.caption);
    if (patch.tone !== undefined) next.tone = String(patch.tone);
    this.#blocks[idx] = next;
    return { ...next };
  }

  moveBlock(fromIndex, toIndex) {
    if (
      fromIndex < 0 ||
      fromIndex >= this.#blocks.length ||
      toIndex < 0 ||
      toIndex >= this.#blocks.length
    ) {
      return false;
    }
    const [moved] = this.#blocks.splice(fromIndex, 1);
    this.#blocks.splice(toIndex, 0, moved);
    return true;
  }

  removeBlock(id) {
    const idx = this.#blocks.findIndex((b) => b.id === id);
    if (idx < 0) return false;
    this.#blocks.splice(idx, 1);
    return true;
  }

  toStudioBlocks() {
    return this.#blocks.map((b) => ({
      id: b.id,
      type: b.type,
      level: b.level,
      language: b.language,
      code: b.type === 'code' ? b.text : undefined,
      spans: b.type !== 'code' && b.type !== 'divider' ? [{ text: b.text || '' }] : [],
      attrs: {
        ...(b.url ? { url: b.url } : {}),
        ...(b.alt ? { alt: b.alt } : {}),
        ...(b.tone ? { tone: b.tone } : {}),
      },
    }));
  }

  static fromStudioBlocks(studioBlocks = []) {
    const state = new AdminBlockComposerState();
    for (const sb of studioBlocks) {
      const spanText = Array.isArray(sb.spans)
        ? sb.spans.map((s) => s?.text || '').join('')
        : '';
      state.insertBlock({
        id: sb.id,
        type: sb.type || 'paragraph',
        level: sb.level,
        language: sb.language,
        text: sb.type === 'code' ? sb.code || spanText : spanText,
        url: sb.attrs?.url,
        alt: sb.attrs?.alt,
        tone: sb.attrs?.tone,
      });
    }
    return state;
  }

  serializeJSON() {
    return JSON.stringify(this.snapshot(), null, 2);
  }
}

export class AdminBulkSelectionModel {
  #selected = new Set();

  toggle(id, force) {
    const key = String(id || '').trim();
    if (!key) return false;
    const shouldSelect = force !== undefined ? Boolean(force) : !this.#selected.has(key);
    if (shouldSelect) {
      this.#selected.add(key);
    } else {
      this.#selected.delete(key);
    }
    return shouldSelect;
  }

  selectAll(ids = []) {
    for (const id of ids) {
      const key = String(id || '').trim();
      if (key) this.#selected.add(key);
    }
    return this.size;
  }

  clear() {
    this.#selected.clear();
  }

  get size() {
    return this.#selected.size;
  }

  selectedIds() {
    return Array.from(this.#selected).sort();
  }

  canSubmitAction({ confirmDestructive = false, confirmed = false } = {}) {
    if (this.#selected.size === 0) return false;
    if (confirmDestructive && !confirmed) return false;
    return true;
  }
}

export class AdminCommandPaletteController {
  #results = [];
  #activeIndex = 0;

  setResults(items = []) {
    this.#results = Array.isArray(items) ? items.slice() : [];
    this.#activeIndex = 0;
    return this.#results.length;
  }

  rankClientSide(items = [], query = '') {
    const q = String(query || '').toLowerCase().trim();
    if (!q) {
      return this.setResults(items);
    }
    const scored = [];
    for (const it of items) {
      const title = String(it?.title || '').toLowerCase();
      const sub = String(it?.subtitle || '').toLowerCase();
      let score = 0;
      if (title === q) score = 100;
      else if (title.startsWith(q)) score = 75;
      else if (title.includes(q)) score = 50;
      else if (sub.includes(q)) score = 25;
      if (score > 0) scored.push({ item: it, score });
    }
    scored.sort((a, b) => b.score - a.score);
    return this.setResults(scored.map((s) => s.item));
  }

  moveSelection(delta) {
    if (this.#results.length === 0) return -1;
    const len = this.#results.length;
    this.#activeIndex = (((this.#activeIndex + Number(delta || 0)) % len) + len) % len;
    return this.#activeIndex;
  }

  get activeIndex() {
    return this.#results.length === 0 ? -1 : this.#activeIndex;
  }

  get activeItem() {
    if (this.#results.length === 0) return null;
    return this.#results[this.#activeIndex] || null;
  }

  results() {
    return this.#results.slice();
  }
}

export function mountRawGoAdminEnhancements(rootDoc = globalThis.document, options = {}) {
  if (!rootDoc || typeof rootDoc.querySelector !== 'function') {
    return { mounted: false };
  }
  const prefix = options.prefix || rootDoc.body?.dataset?.adminPrefix || '/admin';
  const palette = new AdminCommandPaletteController();
  const selection = new AdminBulkSelectionModel();
  return {
    mounted: true,
    prefix,
    palette,
    selection,
  };
}

/**
 * V2 Multi-Author Collaborative CMS Studio Session combining:
 * - `PeritextDoc` per block for Fugue character convergence + inline bold/italic/link marks
 * - `MoveTree` for Kleppmann cycle-free concurrent block/section hierarchy reorganizations
 */
export class AdminCollaborativeStudioSession {
  #peerId;
  #tree;
  #blocks = new Map();

  constructor(peerId = 'editor_1') {
    this.#peerId = String(peerId || 'editor_1');
    this.#tree = new MoveTree(this.#peerId);
  }

  get peerId() {
    return this.#peerId;
  }

  #ensureBlockDoc(blockId) {
    let doc = this.#blocks.get(blockId);
    if (!doc) {
      doc = new PeritextDoc(this.#peerId);
      this.#blocks.set(blockId, doc);
    }
    return doc;
  }

  createOrMoveBlock(blockId, parentId = MOVETREE_ROOT_ID, meta = { type: 'paragraph' }) {
    this.#ensureBlockDoc(blockId);
    return this.#tree.moveNode(blockId, parentId, meta);
  }

  insertBlockText(blockId, index, text) {
    const doc = this.#ensureBlockDoc(blockId);
    return doc.insertText(index, text);
  }

  deleteBlockText(blockId, index, count = 1) {
    const doc = this.#ensureBlockDoc(blockId);
    return doc.deleteText(index, count);
  }

  markBlockRange(blockId, start, end, markType, options = {}) {
    const doc = this.#ensureBlockDoc(blockId);
    return doc.addMark(start, end, markType, options);
  }

  exportBundle() {
    const blockOps = {};
    for (const [blockId, doc] of this.#blocks.entries()) {
      blockOps[blockId] = doc.exportOps();
    }
    return {
      treeOps: this.#tree.exportOps(),
      blockOps,
    };
  }

  mergeBundle(remoteBundle = {}) {
    if (Array.isArray(remoteBundle.treeOps)) {
      for (const op of remoteBundle.treeOps) {
        this.#tree.applyOp(op);
      }
    }
    if (remoteBundle.blockOps && typeof remoteBundle.blockOps === 'object') {
      for (const [blockId, ops] of Object.entries(remoteBundle.blockOps)) {
        if (!Array.isArray(ops)) continue;
        const doc = this.#ensureBlockDoc(blockId);
        for (const op of ops) {
          doc.applyOp(op);
        }
      }
    }
  }

  blockPlainText(blockId) {
    return this.#blocks.get(blockId)?.toPlainText() ?? '';
  }

  blockAnnotatedRuns(blockId) {
    return this.#blocks.get(blockId)?.toAnnotatedRuns() ?? [];
  }

  hierarchy(rootId = MOVETREE_ROOT_ID) {
    return this.#tree.toHierarchy(rootId);
  }
}

/**
 * V3 Headless Content Delivery Client with automatic ETag / If-None-Match (304 Not Modified) caching.
 */
export class AdminDeliveryClient {
  #baseUrl;
  #token;
  #fetchFn;
  #cache = new Map();

  constructor({ baseUrl = '/admin/delivery', token = '', fetchImpl = globalThis.fetch } = {}) {
    this.#baseUrl = String(baseUrl || '/admin/delivery').replace(/\/+$/, '');
    this.#token = String(token || '').trim();
    this.#fetchFn = fetchImpl;
  }

  async #getCachedJSON(relPath) {
    if (typeof this.#fetchFn !== 'function') {
      throw new Error('AdminDeliveryClient requires a fetch implementation');
    }
    const url = `${this.#baseUrl}${relPath}`;
    const headers = { Accept: 'application/json' };
    if (this.#token) {
      headers.Authorization = `Bearer ${this.#token}`;
    }
    const entry = this.#cache.get(url);
    if (entry?.etag) {
      headers['If-None-Match'] = entry.etag;
    }
    const resp = await this.#fetchFn(url, { method: 'GET', headers });
    if (resp.status === 304 && entry) {
      return { data: entry.data, fromCache: true, etag: entry.etag };
    }
    if (!resp.ok) {
      throw new Error(`Delivery API HTTP ${resp.status}`);
    }
    const data = await resp.json();
    const etag = resp.headers?.get?.('ETag') || resp.headers?.get?.('etag') || '';
    if (etag) {
      this.#cache.set(url, { etag, data });
    }
    return { data, fromCache: false, etag };
  }

  async listPublished(contentType = 'post') {
    const clean = String(contentType || '').trim();
    return this.#getCachedJSON(clean ? `/content/${encodeURIComponent(clean)}` : '/content');
  }

  async getPublished(contentType, slugOrId) {
    return this.#getCachedJSON(
      `/content/${encodeURIComponent(contentType)}/${encodeURIComponent(slugOrId)}`,
    );
  }

  async getMenu(location = 'primary') {
    return this.#getCachedJSON(`/menus/${encodeURIComponent(location)}`);
  }
}

/**
 * V4 Zero-Cookie Privacy-First Content Analytics Beacon Client.
 */
export class AdminPrivacyBeaconClient {
  #beaconUrl;
  #fetchFn;
  #sendBeaconFn;

  constructor({
    beaconUrl = '/admin/beacon',
    fetchImpl = globalThis.fetch,
    sendBeaconImpl = globalThis.navigator?.sendBeacon?.bind(globalThis.navigator),
  } = {}) {
    this.#beaconUrl = String(beaconUrl || '/admin/beacon');
    this.#fetchFn = fetchImpl;
    this.#sendBeaconFn = sendBeaconImpl;
  }

  async trackView({ contentId = '', path = '/', title = '', tenantId = '', referrer = '' } = {}) {
    return this.#emit({
      tenant_id: tenantId || undefined,
      content_id: contentId || undefined,
      path,
      title: title || undefined,
      event: 'view',
      referrer: referrer || undefined,
    });
  }

  async trackReadComplete({ contentId = '', path = '/', readSeconds = 0, tenantId = '' } = {}) {
    return this.#emit({
      tenant_id: tenantId || undefined,
      content_id: contentId || undefined,
      path,
      event: 'complete',
      read_seconds: Math.max(0, Math.round(Number(readSeconds) || 0)),
    });
  }

  async #emit(payload) {
    const body = JSON.stringify(payload);
    if (typeof this.#sendBeaconFn === 'function' && typeof Blob !== 'undefined') {
      const ok = this.#sendBeaconFn(
        this.#beaconUrl,
        new Blob([body], { type: 'application/json' }),
      );
      if (ok) return { sent: true, transport: 'beacon' };
    }
    if (typeof this.#fetchFn === 'function') {
      const resp = await this.#fetchFn(this.#beaconUrl, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body,
        keepalive: true,
      });
      return { sent: resp.status >= 200 && resp.status < 300, transport: 'fetch' };
    }
    return { sent: false, transport: 'none' };
  }
}
