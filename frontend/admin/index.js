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
  'table',
  'button',
  'columns',
  'markdown',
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
    if (Array.isArray(blk?.headers)) {
      for (const h of blk.headers) words += count(h);
    }
    if (Array.isArray(blk?.rows)) {
      for (const row of blk.rows) {
        if (Array.isArray(row)) {
          for (const cell of row) words += count(cell);
        }
      }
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
      headers: Array.isArray(b.headers) ? [...b.headers] : undefined,
      rows: Array.isArray(b.rows)
        ? b.rows.map((r) => (Array.isArray(r) ? [...r] : []))
        : undefined,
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
      headers: Array.isArray(spec.headers) ? spec.headers.map(String) : undefined,
      rows: Array.isArray(spec.rows)
        ? spec.rows.map((r) => (Array.isArray(r) ? r.map(String) : []))
        : undefined,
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
        headers: Array.isArray(src.headers) ? [...src.headers] : undefined,
        rows: Array.isArray(src.rows)
          ? src.rows.map((r) => (Array.isArray(r) ? [...r] : []))
          : undefined,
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
    if (Array.isArray(patch.items)) next.items = patch.items.map(String);
    if (Array.isArray(patch.headers)) next.headers = patch.headers.map(String);
    if (Array.isArray(patch.rows)) {
      next.rows = patch.rows.map((r) => (Array.isArray(r) ? r.map(String) : []));
    }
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

/**
 * V5 Editorial Autosave & Stale-Update Conflict Controller.
 * Coordinates per-user server autosaves, offline local backup fallback,
 * and optimistic concurrency (`base_revision` -> HTTP 409 `EDIT_CONFLICT`).
 */
export class AdminAutosaveController {
  #prefix;
  #contentType;
  #contentId;
  #baseRevision;
  #csrfToken;
  #fetchFn;
  #storage;
  #onStatus;
  #onConflict;
  #status = 'saved';
  #lastSavedAt = null;
  #debounceTimer = null;

  constructor({
    prefix = '/admin',
    contentType = 'post',
    contentId = '',
    baseRevision = 0,
    csrfToken = '',
    fetchImpl = globalThis.fetch,
    storage = globalThis.localStorage ?? null,
    onStatus = null,
    onConflict = null,
  } = {}) {
    this.#prefix = String(prefix || '/admin').replace(/\/+$/, '');
    this.#contentType = String(contentType || 'post').trim();
    this.#contentId = String(contentId || '').trim();
    this.#baseRevision = Math.max(0, Number(baseRevision) || 0);
    this.#csrfToken = String(csrfToken || '');
    this.#fetchFn = fetchImpl;
    this.#storage = storage;
    this.#onStatus = typeof onStatus === 'function' ? onStatus : null;
    this.#onConflict = typeof onConflict === 'function' ? onConflict : null;
  }

  get status() {
    return this.#status;
  }

  get baseRevision() {
    return this.#baseRevision;
  }

  get lastSavedAt() {
    return this.#lastSavedAt;
  }

  get storageKey() {
    return `rawgo.admin.autosave.${this.#contentType}.${this.#contentId || 'new'}`;
  }

  #setStatus(next, detail = null) {
    this.#status = next;
    if (this.#onStatus) {
      this.#onStatus({ status: next, baseRevision: this.#baseRevision, detail });
    }
  }

  #headers() {
    const h = {
      Accept: 'application/json',
      'Content-Type': 'application/json',
    };
    if (this.#csrfToken) {
      h['X-CSRF-Token'] = this.#csrfToken;
    }
    return h;
  }

  #autosaveURL() {
    const ct = encodeURIComponent(this.#contentType);
    if (this.#contentId) {
      return `${this.#prefix}/api/cms/${ct}/${encodeURIComponent(this.#contentId)}/autosave`;
    }
    return `${this.#prefix}/api/cms/${ct}/autosave`;
  }

  scheduleAutosave(payload, delayMs = 800) {
    if (this.#debounceTimer) {
      clearTimeout(this.#debounceTimer);
    }
    this.#setStatus('dirty');
    return new Promise((resolve) => {
      this.#debounceTimer = setTimeout(async () => {
        this.#debounceTimer = null;
        resolve(await this.autosave(payload));
      }, Math.max(0, Number(delayMs) || 0));
    });
  }

  readLocalBackup() {
    if (!this.#storage || typeof this.#storage.getItem !== 'function') return null;
    try {
      const raw = this.#storage.getItem(this.storageKey);
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  }

  clearLocalBackup() {
    if (this.#storage && typeof this.#storage.removeItem === 'function') {
      try {
        this.#storage.removeItem(this.storageKey);
      } catch {
        // ignore quota/security errors
      }
    }
  }

  async autosave(payload = {}) {
    this.#setStatus('saving');
    const body = {
      ...payload,
      base_revision: this.#baseRevision,
    };
    if (typeof this.#fetchFn !== 'function') {
      this.#persistLocalBackup(body);
      this.#setStatus('offline-backup');
      return { ok: false, offline: true };
    }
    try {
      const resp = await this.#fetchFn(this.#autosaveURL(), {
        method: 'POST',
        headers: this.#headers(),
        body: JSON.stringify(body),
      });
      if (!resp.ok) {
        this.#persistLocalBackup(body);
        this.#setStatus('offline-backup', { httpStatus: resp.status });
        return { ok: false, offline: true, status: resp.status };
      }
      const data = await resp.json();
      this.#lastSavedAt = data?.autosave?.updated_at || new Date().toISOString();
      this.clearLocalBackup();
      this.#setStatus('autosaved', data?.autosave || null);
      return { ok: true, autosave: data?.autosave || null };
    } catch (err) {
      this.#persistLocalBackup(body);
      this.#setStatus('offline-backup', { error: String(err?.message || err) });
      return { ok: false, offline: true, error: err };
    }
  }

  async save(payload = {}, { forceOverwrite = false } = {}) {
    if (typeof this.#fetchFn !== 'function') {
      throw new Error('AdminAutosaveController.save requires a fetch implementation');
    }
    this.#setStatus('saving');
    const ct = encodeURIComponent(this.#contentType);
    const url = this.#contentId
      ? `${this.#prefix}/api/cms/${ct}/${encodeURIComponent(this.#contentId)}`
      : `${this.#prefix}/api/cms/${ct}`;
    const method = this.#contentId ? 'PUT' : 'POST';
    const body = {
      ...payload,
      base_revision: forceOverwrite ? 0 : this.#baseRevision,
    };
    const resp = await this.#fetchFn(url, {
      method,
      headers: this.#headers(),
      body: JSON.stringify(body),
    });
    const data = await resp.json().catch(() => ({}));
    if (resp.status === 409) {
      const conflict = data?.conflict || data;
      this.#setStatus('conflict', conflict);
      if (this.#onConflict) {
        this.#onConflict(conflict);
      }
      return { ok: false, conflict: true, detail: conflict };
    }
    if (!resp.ok) {
      this.#setStatus('error', data);
      return { ok: false, conflict: false, status: resp.status, detail: data };
    }
    const item = data?.item || data;
    if (item?.id) {
      this.#contentId = String(item.id);
    }
    if (Number(item?.current_revision) > 0) {
      this.#baseRevision = Number(item.current_revision);
    }
    this.#lastSavedAt = item?.updated_at || new Date().toISOString();
    this.clearLocalBackup();
    this.#setStatus('saved', item);
    return { ok: true, conflict: false, item };
  }

  async restoreAutosave() {
    if (!this.#contentId || typeof this.#fetchFn !== 'function') {
      return { ok: false };
    }
    const url = `${this.#autosaveURL()}/restore`;
    const resp = await this.#fetchFn(url, {
      method: 'POST',
      headers: this.#headers(),
    });
    if (!resp.ok) return { ok: false, status: resp.status };
    const data = await resp.json();
    if (Number(data?.item?.current_revision) > 0) {
      this.#baseRevision = Number(data.item.current_revision);
    }
    this.clearLocalBackup();
    this.#setStatus('saved', data?.item || null);
    return { ok: true, item: data?.item || null };
  }

  async discardAutosave() {
    this.clearLocalBackup();
    if (typeof this.#fetchFn !== 'function') return { ok: true };
    const resp = await this.#fetchFn(this.#autosaveURL(), {
      method: 'DELETE',
      headers: this.#headers(),
    });
    return { ok: resp.ok };
  }

  #persistLocalBackup(payload) {
    if (!this.#storage || typeof this.#storage.setItem !== 'function') return;
    try {
      this.#storage.setItem(
        this.storageKey,
        JSON.stringify({ savedAt: new Date().toISOString(), payload }),
      );
    } catch {
      // ignore storage quota failure
    }
  }
}

/**
 * V5 Resumable Chunked Media Uploader.
 * Supports byte-offset progress reporting, `abort()` via native `AbortController`,
 * and lossless `resume()` from server `received_bytes` after interrupted connections.
 */
export class AdminResumableUploader {
  #prefix;
  #chunkSize;
  #csrfToken;
  #fetchFn;
  #onProgress;
  #sessionId = '';
  #bytes = null;
  #meta = {};
  #receivedBytes = 0;
  #state = 'idle';
  #abortCtrl = null;

  constructor({
    prefix = '/admin',
    chunkSize = 256 * 1024,
    csrfToken = '',
    fetchImpl = globalThis.fetch,
    onProgress = null,
  } = {}) {
    this.#prefix = String(prefix || '/admin').replace(/\/+$/, '');
    this.#chunkSize = Math.max(1024, Number(chunkSize) || 256 * 1024);
    this.#csrfToken = String(csrfToken || '');
    this.#fetchFn = fetchImpl;
    this.#onProgress = typeof onProgress === 'function' ? onProgress : null;
  }

  get state() {
    return this.#state;
  }

  get sessionId() {
    return this.#sessionId;
  }

  get receivedBytes() {
    return this.#receivedBytes;
  }

  #headers(extra = {}) {
    const h = { Accept: 'application/json', ...extra };
    if (this.#csrfToken) {
      h['X-CSRF-Token'] = this.#csrfToken;
    }
    return h;
  }

  #reportProgress(total) {
    if (this.#onProgress) {
      this.#onProgress({
        sessionId: this.#sessionId,
        receivedBytes: this.#receivedBytes,
        totalBytes: total,
        percent: total > 0 ? Math.min(100, Math.round((this.#receivedBytes / total) * 100)) : 100,
      });
    }
  }

  async upload(bytesInput, meta = {}) {
    if (typeof this.#fetchFn !== 'function') {
      throw new Error('AdminResumableUploader requires a fetch implementation');
    }
    this.#bytes = bytesInput instanceof Uint8Array ? bytesInput : new Uint8Array(bytesInput || []);
    this.#meta = { ...meta };
    this.#receivedBytes = 0;
    this.#state = 'initializing';
    this.#abortCtrl = new AbortController();

    const initResp = await this.#fetchFn(`${this.#prefix}/api/media/uploads`, {
      method: 'POST',
      headers: this.#headers({ 'Content-Type': 'application/json' }),
      body: JSON.stringify({
        filename: String(meta.filename || 'upload.bin'),
        title: String(meta.title || ''),
        alt_text: String(meta.altText || ''),
        caption: String(meta.caption || ''),
        description: String(meta.description || ''),
        total_bytes: this.#bytes.byteLength,
      }),
      signal: this.#abortCtrl.signal,
    });
    if (!initResp.ok) {
      this.#state = 'failed';
      throw new Error(`Upload init failed: HTTP ${initResp.status}`);
    }
    const initData = await initResp.json();
    this.#sessionId = String(initData?.session?.id || '');
    this.#receivedBytes = Number(initData?.session?.received_bytes) || 0;
    return this.#pumpChunksFromOffset();
  }

  async resume() {
    if (!this.#sessionId || !this.#bytes) {
      throw new Error('No interrupted upload session available to resume');
    }
    this.#abortCtrl = new AbortController();
    const statusResp = await this.#fetchFn(
      `${this.#prefix}/api/media/uploads/${encodeURIComponent(this.#sessionId)}`,
      {
        method: 'GET',
        headers: this.#headers(),
        signal: this.#abortCtrl.signal,
      },
    );
    if (!statusResp.ok) {
      this.#state = 'failed';
      throw new Error(`Upload session query failed: HTTP ${statusResp.status}`);
    }
    const statusData = await statusResp.json();
    this.#receivedBytes = Number(statusData?.session?.received_bytes) || 0;
    return this.#pumpChunksFromOffset();
  }

  async abort() {
    this.#state = 'aborted';
    if (this.#abortCtrl) {
      this.#abortCtrl.abort();
      this.#abortCtrl = null;
    }
    if (this.#sessionId && typeof this.#fetchFn === 'function') {
      const sid = this.#sessionId;
      this.#sessionId = '';
      await this.#fetchFn(`${this.#prefix}/api/media/uploads/${encodeURIComponent(sid)}`, {
        method: 'DELETE',
        headers: this.#headers(),
      }).catch(() => {});
    }
    return { aborted: true };
  }

  async #pumpChunksFromOffset() {
    const total = this.#bytes.byteLength;
    this.#state = 'uploading';
    this.#reportProgress(total);

    while (this.#receivedBytes < total) {
      const end = Math.min(total, this.#receivedBytes + this.#chunkSize);
      const slice = this.#bytes.subarray(this.#receivedBytes, end);
      let resp;
      try {
        resp = await this.#fetchFn(
          `${this.#prefix}/api/media/uploads/${encodeURIComponent(this.#sessionId)}/chunk?offset=${this.#receivedBytes}`,
          {
            method: 'PATCH',
            headers: this.#headers({ 'Content-Type': 'application/octet-stream' }),
            body: slice,
            signal: this.#abortCtrl?.signal,
          },
        );
      } catch (err) {
        if (this.#state !== 'aborted') {
          this.#state = 'interrupted';
        }
        throw err;
      }
      if (resp.status === 409) {
        const conflictData = await resp.json().catch(() => ({}));
        if (Number(conflictData?.session?.received_bytes) >= 0) {
          this.#receivedBytes = Number(conflictData.session.received_bytes);
          continue;
        }
      }
      if (!resp.ok) {
        this.#state = 'interrupted';
        throw new Error(`Chunk upload failed at offset ${this.#receivedBytes}: HTTP ${resp.status}`);
      }
      const chunkData = await resp.json();
      this.#receivedBytes = Number(chunkData?.session?.received_bytes ?? end);
      this.#reportProgress(total);
    }

    const doneResp = await this.#fetchFn(
      `${this.#prefix}/api/media/uploads/${encodeURIComponent(this.#sessionId)}/complete`,
      {
        method: 'POST',
        headers: this.#headers(),
        signal: this.#abortCtrl?.signal,
      },
    );
    if (!doneResp.ok) {
      this.#state = 'failed';
      throw new Error(`Upload finalize failed: HTTP ${doneResp.status}`);
    }
    const doneData = await doneResp.json();
    this.#state = 'completed';
    return doneData?.item || doneData;
  }
}

/**
 * 1:1 WordPress Block Editor (Gutenberg) UI State Controller.
 * Coordinates Fullscreen mode, 350px left Inserter / Document Overview pane,
 * 280px right Settings Inspector (Post/Block tabs), Pre-Publish drawer,
 * device preview viewport, and selected contextual block index.
 */
export class AdminGutenbergState {
  #fullscreen = true;
  #leftPane = ''; // '' | 'inserter' | 'overview'
  #overviewTab = 'listview'; // 'listview' | 'outline'
  #inspectorOpen = true;
  #inspectorTab = 'document'; // 'document' | 'block'
  #prePublishOpen = false;
  #viewport = 'desktop'; // 'desktop' | 'tablet' | 'mobile'
  #selectedBlockIndex = -1;

  constructor({ fullscreen = true, inspectorOpen = true } = {}) {
    this.#fullscreen = Boolean(fullscreen);
    this.#inspectorOpen = Boolean(inspectorOpen);
  }

  get fullscreen() {
    return this.#fullscreen;
  }

  get leftPane() {
    return this.#leftPane;
  }

  get overviewTab() {
    return this.#overviewTab;
  }

  get inspectorOpen() {
    return this.#inspectorOpen;
  }

  get inspectorTab() {
    return this.#inspectorTab;
  }

  get prePublishOpen() {
    return this.#prePublishOpen;
  }

  get viewport() {
    return this.#viewport;
  }

  get selectedBlockIndex() {
    return this.#selectedBlockIndex;
  }

  toggleFullscreen() {
    this.#fullscreen = !this.#fullscreen;
    return this.#fullscreen;
  }

  toggleLeftPane(pane) {
    if (pane !== 'inserter' && pane !== 'overview') {
      this.#leftPane = '';
      return this.#leftPane;
    }
    this.#leftPane = this.#leftPane === pane ? '' : pane;
    return this.#leftPane;
  }

  setOverviewTab(tab) {
    if (tab === 'listview' || tab === 'outline') {
      this.#overviewTab = tab;
    }
    return this.#overviewTab;
  }

  toggleInspector() {
    this.#inspectorOpen = !this.#inspectorOpen;
    return this.#inspectorOpen;
  }

  setInspectorTab(tab) {
    if (tab === 'document' || tab === 'block') {
      this.#inspectorTab = tab;
    }
    return this.#inspectorTab;
  }

  openPrePublish() {
    this.#inspectorOpen = true;
    this.#prePublishOpen = true;
    return true;
  }

  closePrePublish() {
    this.#prePublishOpen = false;
    return false;
  }

  setViewport(vp) {
    if (vp === 'desktop' || vp === 'tablet' || vp === 'mobile') {
      this.#viewport = vp;
    }
    return this.#viewport;
  }

  selectBlock(index) {
    this.#selectedBlockIndex = Number.isInteger(index) && index >= -1 ? index : -1;
    return this.#selectedBlockIndex;
  }
}
