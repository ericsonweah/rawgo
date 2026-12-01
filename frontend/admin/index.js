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
  'document_library',
  'booking_wizard',
  'scheduling_card',
  'events_calendar',
  'event_tickets',
  'meeting_poll',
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
    const rawAttrs =
      spec.attrs && typeof spec.attrs === 'object' && !Array.isArray(spec.attrs)
        ? { ...spec.attrs }
        : {};
    if (spec.library_slug !== undefined) {
      rawAttrs.library_slug = String(spec.library_slug);
    }
    const hasAttrs = Object.keys(rawAttrs).length > 0;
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
      attrs: hasAttrs ? rawAttrs : type === 'document_library' ? { library_slug: '' } : undefined,
    };
    const clamped = Math.max(0, Math.min(this.#blocks.length, Number(index)));
    this.#blocks.splice(clamped, 0, block);
    return { ...block, attrs: block.attrs ? { ...block.attrs } : undefined };
  }

  insertPattern(patternBlocks = [], index = this.#blocks.length) {
    if (!Array.isArray(patternBlocks) || patternBlocks.length === 0) {
      return [];
    }
    const inserted = [];
    let cursor = Math.max(0, Math.min(this.#blocks.length, Number(index)));
    for (const rawBlk of patternBlocks) {
      const created = this.insertBlock({ ...rawBlk, id: undefined }, cursor);
      inserted.push(created);
      cursor += 1;
    }
    return inserted;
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
        attrs: src.attrs ? { ...src.attrs } : undefined,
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
    if (patch.attrs && typeof patch.attrs === 'object' && !Array.isArray(patch.attrs)) {
      next.attrs = { ...(next.attrs || {}), ...patch.attrs };
    }
    if (patch.library_slug !== undefined) {
      next.attrs = { ...(next.attrs || {}), library_slug: String(patch.library_slug) };
    }
    this.#blocks[idx] = next;
    return { ...next, attrs: next.attrs ? { ...next.attrs } : undefined };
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
      spans:
        b.type !== 'code' && b.type !== 'divider' && b.type !== 'document_library'
          ? [{ text: b.text || '' }]
          : [],
      attrs: {
        ...(b.attrs || {}),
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
      const extraAttrs =
        sb.attrs && typeof sb.attrs === 'object' ? { ...sb.attrs } : undefined;
      if (extraAttrs) {
        delete extraAttrs.url;
        delete extraAttrs.alt;
        delete extraAttrs.tone;
      }
      state.insertBlock({
        id: sb.id,
        type: sb.type || 'paragraph',
        level: sb.level,
        language: sb.language,
        text: sb.type === 'code' ? sb.code || spanText : spanText,
        url: sb.attrs?.url,
        alt: sb.attrs?.alt,
        tone: sb.attrs?.tone,
        attrs: extraAttrs && Object.keys(extraAttrs).length > 0 ? extraAttrs : undefined,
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
  #inserterTab = 'blocks'; // 'blocks' | 'patterns' | 'media'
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

  get inserterTab() {
    return this.#inserterTab;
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

  setInserterTab(tab) {
    if (tab === 'blocks' || tab === 'patterns' || tab === 'media') {
      this.#inserterTab = tab;
    }
    return this.#inserterTab;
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

const VALID_SITE_TEMPLATES = new Set([
  'home',
  'single',
  'page',
  'archive',
  'search',
  '404',
]);

function isSafeStyleTokenJS(raw) {
  const s = String(raw ?? '').trim();
  if (!s || s.length > 220) return false;
  const low = s.toLowerCase();
  if (
    low.includes('url(') ||
    low.includes('expression(') ||
    low.includes('javascript:') ||
    low.includes('vbscript:') ||
    low.includes('@import') ||
    low.includes('</') ||
    low.includes('/*') ||
    low.includes('*/') ||
    s.includes(';') ||
    s.includes('{') ||
    s.includes('}') ||
    s.includes('\\')
  ) {
    return false;
  }
  let depth = 0;
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '(') depth++;
    else if (s[i] === ')') {
      depth--;
      if (depth < 0) return false;
    }
  }
  if (depth !== 0) return false;
  return /^[a-zA-Z0-9#\-_.%,()/+\s"']+$/.test(s);
}

/**
 * Full-Site Editor (FSE) & WordPress v3 theme.json Global Styles Controller.
 */
export class AdminSiteEditorState {
  #themeId = 'default-editorial';
  #template = 'home';
  #inspectorTab = 'styles'; // 'styles' | 'json'
  #styles = {
    background_color: '#ffffff',
    surface_color: '#f6f7f7',
    text_color: '#1d2327',
    muted_color: '#50575e',
    primary_color: '#2271b1',
    primary_hover_color: '#135e96',
    border_color: '#dcdcde',
    content_size: '650px',
    wide_size: '1200px',
    base_font_size: '1.0625rem',
    line_height: '1.7',
    font_family_body:
      '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif',
    font_family_heading: 'Georgia, Cambria, "Times New Roman", Times, serif',
  };

  #rawgoMeta = null;

  constructor({ themeId = 'default-editorial', template = 'home', styles = {}, rawgoMeta = null } = {}) {
    this.setTheme(themeId);
    this.setTemplate(template);
    this.updateStyles(styles);
    if (rawgoMeta && typeof rawgoMeta === 'object') {
      this.#rawgoMeta = structuredClone(rawgoMeta);
    }
  }

  get themeId() {
    return this.#themeId;
  }

  get template() {
    return this.#template;
  }

  get inspectorTab() {
    return this.#inspectorTab;
  }

  stylesSnapshot() {
    return { ...this.#styles };
  }

  setTheme(themeId) {
    const clean = String(themeId || '').trim().toLowerCase();
    if (clean) this.#themeId = clean;
    return this.#themeId;
  }

  setTemplate(tpl) {
    const clean = String(tpl || '').trim().toLowerCase();
    if (VALID_SITE_TEMPLATES.has(clean)) {
      this.#template = clean;
    }
    return this.#template;
  }

  setInspectorTab(tab) {
    if (tab === 'styles' || tab === 'json') {
      this.#inspectorTab = tab;
    }
    return this.#inspectorTab;
  }

  updateStyles(patch = {}) {
    for (const [k, v] of Object.entries(patch || {})) {
      if (!Object.hasOwn(this.#styles, k)) continue;
      if (!isSafeStyleTokenJS(v)) {
        throw new Error(`Unsafe CSS token for ${k}: ${v}`);
      }
      this.#styles[k] = String(v).trim();
    }
    return this.stylesSnapshot();
  }

  toThemeJSON() {
    const out = {
      $schema: 'https://schemas.wp.org/trunk/theme.json',
      version: 3,
      title: this.#themeId,
      settings: {
        layout: {
          contentSize: this.#styles.content_size,
          wideSize: this.#styles.wide_size,
        },
        color: {
          palette: [
            { slug: 'base', color: this.#styles.background_color, name: 'Base' },
            { slug: 'surface', color: this.#styles.surface_color, name: 'Surface' },
            { slug: 'contrast', color: this.#styles.text_color, name: 'Contrast' },
            { slug: 'muted', color: this.#styles.muted_color, name: 'Muted' },
            { slug: 'primary', color: this.#styles.primary_color, name: 'Primary' },
            { slug: 'primary-hover', color: this.#styles.primary_hover_color, name: 'Primary Hover' },
            { slug: 'border', color: this.#styles.border_color, name: 'Border' },
          ],
        },
        typography: {
          fontFamilies: [
            { slug: 'body', name: 'Body', fontFamily: this.#styles.font_family_body },
            { slug: 'heading', name: 'Heading', fontFamily: this.#styles.font_family_heading },
          ],
        },
      },
      styles: {
        color: {
          background: this.#styles.background_color,
          text: this.#styles.text_color,
        },
        typography: {
          fontFamily: this.#styles.font_family_body,
          fontSize: this.#styles.base_font_size,
          lineHeight: this.#styles.line_height,
        },
      },
    };
    if (this.#rawgoMeta) {
      const rg = structuredClone(this.#rawgoMeta);
      rg.tokens = rg.tokens && typeof rg.tokens === 'object' ? rg.tokens : {};
      rg.tokens.light = {
        ...(rg.tokens.light || {}),
        '--raw-bg': this.#styles.background_color,
        '--raw-surface': this.#styles.surface_color,
        '--raw-text': this.#styles.text_color,
        '--raw-text-muted': this.#styles.muted_color,
        '--raw-primary': this.#styles.primary_color,
        '--raw-primary-hover': this.#styles.primary_hover_color,
        '--raw-border': this.#styles.border_color,
      };
      out.$rawgo = rg;
    }
    return out;
  }

  static fromThemeJSON(doc = {}) {
    if (doc.version != null && Number(doc.version) < 2) {
      throw new Error(`Unsupported theme.json version: ${doc.version}`);
    }
    const patch = {};
    if (doc.settings?.layout?.contentSize) patch.content_size = doc.settings.layout.contentSize;
    if (doc.settings?.layout?.wideSize) patch.wide_size = doc.settings.layout.wideSize;
    for (const item of doc.settings?.color?.palette || []) {
      if (item.slug === 'base') patch.background_color = item.color;
      else if (item.slug === 'surface') patch.surface_color = item.color;
      else if (item.slug === 'contrast') patch.text_color = item.color;
      else if (item.slug === 'muted') patch.muted_color = item.color;
      else if (item.slug === 'primary') patch.primary_color = item.color;
      else if (item.slug === 'primary-hover') patch.primary_hover_color = item.color;
      else if (item.slug === 'border') patch.border_color = item.color;
    }
    for (const ff of doc.settings?.typography?.fontFamilies || []) {
      if (ff.slug === 'body') patch.font_family_body = ff.fontFamily;
      else if (ff.slug === 'heading') patch.font_family_heading = ff.fontFamily;
    }
    if (doc.styles?.typography?.fontSize) patch.base_font_size = doc.styles.typography.fontSize;
    if (doc.styles?.typography?.lineHeight) patch.line_height = doc.styles.typography.lineHeight;
    return new AdminSiteEditorState({
      themeId: doc.$rawgo?.id || doc.title || 'default-editorial',
      styles: patch,
      rawgoMeta: doc.$rawgo && typeof doc.$rawgo === 'object' ? doc.$rawgo : null,
    });
  }
}

// ============================================================================
// V7 Enterprise CPT Pro + ACF Pro Isomorphic State & Conditional Evaluators
// ============================================================================

/**
 * Evaluates OR-of-AND ACF Conditional Logic groups identically to Go EvaluateACFConditionalGroups.
 */
export function evaluateACFConditionalGroups(groups = [], values = {}) {
  if (!Array.isArray(groups) || groups.length === 0) return true;
  return groups.some((andGroup) => {
    if (!Array.isArray(andGroup) || andGroup.length === 0) return false;
    return andGroup.every((rule) => {
      const raw = values ? values[rule.field] : undefined;
      const op = String(rule.operator || '==').trim().toLowerCase();
      const isEmpty =
        raw === undefined ||
        raw === null ||
        raw === false ||
        raw === '' ||
        raw === '0' ||
        raw === 'false' ||
        (Array.isArray(raw) && raw.length === 0) ||
        (typeof raw === 'object' && !Array.isArray(raw) && Object.keys(raw).length === 0);
      if (op === 'empty') return isEmpty;
      if (op === 'not_empty') return !isEmpty;

      const want = String(rule.value ?? '').trim();
      const matchesString = () => {
        if (typeof raw === 'boolean') {
          return raw
            ? ['1', 'true', 'yes', 'on'].includes(want.toLowerCase())
            : ['0', '', 'false', 'no'].includes(want.toLowerCase());
        }
        if (Array.isArray(raw)) {
          return raw.some((item) => String(item).trim().toLowerCase() === want.toLowerCase());
        }
        const got = String(raw ?? '').trim();
        if (got.toLowerCase() === want.toLowerCase()) return true;
        if ((got === 'true' && want === '1') || (got === '1' && want.toLowerCase() === 'true')) return true;
        if ((got === 'false' && want === '0') || (got === '0' && want.toLowerCase() === 'false')) return true;
        return false;
      };

      if (op === '==') return matchesString();
      if (op === '!=') return !matchesString();
      if (op === 'contains') {
        if (Array.isArray(raw)) {
          return raw.some((item) => String(item).toLowerCase().includes(want.toLowerCase()));
        }
        return String(raw ?? '').toLowerCase().includes(want.toLowerCase());
      }
      if (op === 'in') {
        const candidates = want
          .split(',')
          .map((s) => s.trim().toLowerCase())
          .filter(Boolean);
        if (Array.isArray(raw)) {
          return raw.some((item) => candidates.includes(String(item).trim().toLowerCase()));
        }
        return candidates.includes(String(raw ?? '').trim().toLowerCase());
      }
      if (op === 'matches_regex') {
        if (!want || want.length > 256) return false;
        try {
          return new RegExp(want).test(String(raw ?? ''));
        } catch {
          return false;
        }
      }
      if (op === '>' || op === '<' || op === '>=' || op === '<=') {
        const gn = Number(raw);
        const wn = Number(want);
        if (!Number.isFinite(gn) || !Number.isFinite(wn)) return false;
        if (op === '>') return gn > wn;
        if (op === '<') return gn < wn;
        if (op === '>=') return gn >= wn;
        return gn <= wn;
      }
      return false;
    });
  });
}

export const evaluateACFConditionalLogic = evaluateACFConditionalGroups;

/**
 * Evaluates OR-of-AND ACF Location Rule groups identically to Go MatchFieldGroups.
 */
export function evaluateACFLocationGroups(groups = [], ctx = {}) {
  if (!Array.isArray(groups) || groups.length === 0) return false;
  const norm = (s) => String(s ?? '').trim().toLowerCase();
  return groups.some((andGroup) => {
    if (!Array.isArray(andGroup) || andGroup.length === 0) return false;
    return andGroup.every((rule) => {
      const op = norm(rule.operator || '==');
      const want = norm(rule.value);
      let eq = false;
      switch (norm(rule.param)) {
        case 'post_type':
          eq = Boolean(ctx.postType) && (norm(ctx.postType) === want || want === 'all');
          break;
        case 'page_template':
          eq = Boolean(ctx.postType) && norm(ctx.pageTemplate || 'default') === want;
          break;
        case 'post_status':
          eq = Boolean(ctx.postType) && norm(ctx.postStatus || 'draft') === want;
          break;
        case 'post_taxonomy':
          eq = Array.isArray(ctx.terms) && ctx.terms.some((t) => norm(t) === want);
          break;
        case 'options_page':
          eq = Boolean(ctx.optionsPage) && (norm(ctx.optionsPage) === want || want === 'all');
          break;
        case 'block':
          eq = Boolean(ctx.blockName) && norm(ctx.blockName).replace(/^acf\//, '') === want.replace(/^acf\//, '');
          break;
        case 'taxonomy_term':
          eq = Boolean(ctx.taxonomyTerm) && (norm(ctx.taxonomyTerm) === want || want === 'all');
          break;
        case 'user_form':
          eq = Boolean(ctx.userForm) && (norm(ctx.userForm) === want || want === 'all');
          break;
        case 'media_attachment':
          eq = Boolean(ctx.mediaAttachment) && (want === 'all' || norm(ctx.mediaMimeGroup || 'all') === want);
          break;
        case 'comment':
          eq = Boolean(ctx.commentScreen) && (want === 'all' || norm(ctx.commentScreen) === want);
          break;
        case 'nav_menu_item':
          eq = Boolean(ctx.navMenuLocation) && (want === 'all' || norm(ctx.navMenuLocation) === want);
          break;
        case 'resource':
          eq = Boolean(ctx.resourceSlug) && (norm(ctx.resourceSlug) === want || want === 'all');
          break;
        case 'user_role':
        case 'current_user_role':
          eq = Array.isArray(ctx.roles)
            ? ctx.roles.some((r) => norm(r) === want)
            : norm(ctx.userRole) === want;
          break;
        default:
          eq = false;
      }
      return op === '!=' ? !eq : eq;
    });
  });
}

/**
 * Headless state controller for ACF Pro Sortable Repeaters (minRows, maxRows, reorder, cell updates).
 */
export class ACFRepeaterState {
  #subFields = [];
  #minRows = 0;
  #maxRows = 0;
  #rows = [];

  constructor({ subFields = [], minRows = 0, maxRows = 0, initialRows = [] } = {}) {
    this.#subFields = Array.isArray(subFields) ? [...subFields] : [];
    this.#minRows = Math.max(0, Number(minRows) || 0);
    this.#maxRows = Math.max(0, Number(maxRows) || 0);
    for (const r of initialRows || []) {
      this.#rows.push({ ...r });
    }
  }

  get length() {
    return this.#rows.length;
  }

  snapshot() {
    return this.#rows.map((r) => ({ ...r }));
  }

  addRow(values = {}) {
    if (this.#maxRows > 0 && this.#rows.length >= this.#maxRows) {
      throw new Error(`Repeater allows at most ${this.#maxRows} row(s)`);
    }
    const row = {};
    for (const sf of this.#subFields) {
      row[sf.name] = Object.hasOwn(values, sf.name) ? values[sf.name] : (sf.default_value ?? '');
    }
    for (const [k, v] of Object.entries(values)) {
      row[k] = v;
    }
    this.#rows.push(row);
    return { ...row };
  }

  updateCell(rowIndex, fieldName, value) {
    if (rowIndex < 0 || rowIndex >= this.#rows.length) return false;
    this.#rows[rowIndex][fieldName] = value;
    return true;
  }

  moveRow(fromIndex, toIndex) {
    if (
      fromIndex < 0 ||
      fromIndex >= this.#rows.length ||
      toIndex < 0 ||
      toIndex >= this.#rows.length ||
      fromIndex === toIndex
    ) {
      return false;
    }
    const [moved] = this.#rows.splice(fromIndex, 1);
    this.#rows.splice(toIndex, 0, moved);
    return true;
  }

  removeRow(rowIndex) {
    if (rowIndex < 0 || rowIndex >= this.#rows.length) return false;
    if (this.#minRows > 0 && this.#rows.length <= this.#minRows) {
      throw new Error(`Repeater requires at least ${this.#minRows} row(s)`);
    }
    this.#rows.splice(rowIndex, 1);
    return true;
  }
}

/**
 * Headless state controller for ACF Pro Flexible Content multi-schema layouts.
 */
export class ACFFlexibleContentState {
  #layouts = new Map();
  #blocks = [];

  constructor({ layouts = [], initialBlocks = [] } = {}) {
    for (const lay of layouts || []) {
      if (lay && lay.name) {
        this.#layouts.set(String(lay.name), lay);
      }
    }
    for (const b of initialBlocks || []) {
      if (b && b.acf_fc_layout && this.#layouts.has(b.acf_fc_layout)) {
        this.#blocks.push({ ...b });
      }
    }
  }

  get length() {
    return this.#blocks.length;
  }

  snapshot() {
    return this.#blocks.map((b) => ({ ...b }));
  }

  addLayout(layoutName, values = {}) {
    const spec = this.#layouts.get(String(layoutName));
    if (!spec) {
      throw new Error(`Unknown flexible content layout: ${layoutName}`);
    }
    const curCount = this.#blocks.filter((b) => b.acf_fc_layout === spec.name).length;
    if (spec.max > 0 && curCount >= spec.max) {
      throw new Error(`Layout "${spec.name}" allows at most ${spec.max} instance(s)`);
    }
    const blk = { acf_fc_layout: spec.name };
    for (const sf of spec.sub_fields || []) {
      blk[sf.name] = Object.hasOwn(values, sf.name) ? values[sf.name] : (sf.default_value ?? '');
    }
    for (const [k, v] of Object.entries(values)) {
      if (k !== 'acf_fc_layout') blk[k] = v;
    }
    this.#blocks.push(blk);
    return { ...blk };
  }

  moveBlock(fromIndex, toIndex) {
    if (
      fromIndex < 0 ||
      fromIndex >= this.#blocks.length ||
      toIndex < 0 ||
      toIndex >= this.#blocks.length ||
      fromIndex === toIndex
    ) {
      return false;
    }
    const [moved] = this.#blocks.splice(fromIndex, 1);
    this.#blocks.splice(toIndex, 0, moved);
    return true;
  }

  removeBlock(index) {
    if (index < 0 || index >= this.#blocks.length) return false;
    this.#blocks.splice(index, 1);
    return true;
  }
}

/**
 * Headless state controller for ACF Pro Bidirectional Post Relationships.
 */
export class ACFRelationshipState {
  #candidates = [];
  #selected = [];
  #maxItems = 0;

  constructor({ candidates = [], selectedIds = [], maxItems = 0 } = {}) {
    this.#candidates = Array.isArray(candidates) ? [...candidates] : [];
    this.#maxItems = Math.max(0, Number(maxItems) || 0);
    for (const id of selectedIds || []) {
      const clean = String(id).trim();
      if (clean && !this.#selected.includes(clean)) {
        this.#selected.push(clean);
      }
    }
  }

  selectedIds() {
    return [...this.#selected];
  }

  filterCandidates(query = '') {
    const q = String(query || '').trim().toLowerCase();
    if (!q) return [...this.#candidates];
    return this.#candidates.filter(
      (c) =>
        String(c.title || '').toLowerCase().includes(q) ||
        String(c.type || '').toLowerCase().includes(q),
    );
  }

  toggle(id) {
    const clean = String(id || '').trim();
    if (!clean) return false;
    const idx = this.#selected.indexOf(clean);
    if (idx >= 0) {
      this.#selected.splice(idx, 1);
      return false;
    }
    if (this.#maxItems > 0 && this.#selected.length >= this.#maxItems) {
      throw new Error(`Relationship allows at most ${this.#maxItems} item(s)`);
    }
    this.#selected.push(clean);
    return true;
  }

  moveSelected(fromIndex, toIndex) {
    if (
      fromIndex < 0 ||
      fromIndex >= this.#selected.length ||
      toIndex < 0 ||
      toIndex >= this.#selected.length ||
      fromIndex === toIndex
    ) {
      return false;
    }
    const [moved] = this.#selected.splice(fromIndex, 1);
    this.#selected.splice(toIndex, 0, moved);
    return true;
  }
}

// ============================================================================
// V8 Server-Driven SPA (SDSPA), Edit Lock Coordinator & Real-Time Event Bus
// ============================================================================

/**
 * Headless SDSPA Navigation & Bounded LRU Prefetch State for RawGo Admin.
 */
export class AdminSDSPARouterState {
  #prefix;
  #layout;
  #epoch;
  #maxCacheEntries;
  #ttlMs;
  #cache = new Map();

  constructor({
    prefix = '/admin',
    layout = 'wp-admin',
    epoch = 0,
    maxCacheEntries = 24,
    ttlMs = 15000,
  } = {}) {
    this.#prefix = '/' + String(prefix || '/admin').replace(/^\/+|\/+$/g, '');
    this.#layout = String(layout || 'wp-admin');
    this.#epoch = Number(epoch) || 0;
    this.#maxCacheEntries = Math.max(1, Number(maxCacheEntries) || 24);
    this.#ttlMs = Math.max(100, Number(ttlMs) || 15000);
  }

  get layout() {
    return this.#layout;
  }

  get epoch() {
    return this.#epoch;
  }

  get cacheSize() {
    return this.#cache.size;
  }

  setLayout(nextLayout) {
    const clean = String(nextLayout || '').trim();
    if (clean && clean !== this.#layout) {
      this.#layout = clean;
      this.#cache.clear();
    }
  }

  checkEpoch(serverEpoch) {
    const next = Number(serverEpoch);
    if (!Number.isFinite(next)) return { valid: false, revoked: true };
    if (next !== this.#epoch) {
      const revoked = next > this.#epoch;
      this.#epoch = next;
      this.#cache.clear();
      return { valid: !revoked, revoked };
    }
    return { valid: true, revoked: false };
  }

  isEligiblePath(pathOrUrl, origin = 'http://localhost') {
    if (!pathOrUrl || !isSafeAdminURL(pathOrUrl)) return false;
    let u;
    try {
      u = new URL(pathOrUrl, origin);
    } catch {
      return false;
    }
    if (u.origin !== origin) return false;
    if (u.pathname !== this.#prefix && !u.pathname.startsWith(`${this.#prefix}/`)) return false;
    if (
      u.pathname.startsWith(`${this.#prefix}/api/`) ||
      u.pathname.startsWith(`${this.#prefix}/assets/`) ||
      u.pathname.startsWith(`${this.#prefix}/preview`) ||
      (u.pathname.startsWith(`${this.#prefix}/staging/`) && /\/preview(\/|$)/i.test(u.pathname)) ||
      u.pathname.startsWith(`${this.#prefix}/delivery/`) ||
      u.pathname.startsWith(`${this.#prefix}/feeds/`) ||
      u.pathname.startsWith(`${this.#prefix}/dl/file/`) ||
      /\/clone-export(\/|$)/i.test(u.pathname) ||
      /\/zip(\/|$)/i.test(u.pathname)
    ) {
      return false;
    }
    return true;
  }

  putPrefetch(pathKey, entry, nowMs = Date.now()) {
    const key = `${this.#layout}::${String(pathKey).trim()}`;
    if (this.#cache.has(key)) this.#cache.delete(key);
    while (this.#cache.size >= this.#maxCacheEntries) {
      const oldest = this.#cache.keys().next().value;
      this.#cache.delete(oldest);
    }
    this.#cache.set(key, { ...entry, ts: nowMs });
  }

  takePrefetch(pathKey, nowMs = Date.now()) {
    const key = `${this.#layout}::${String(pathKey).trim()}`;
    const hit = this.#cache.get(key);
    if (!hit) return null;
    this.#cache.delete(key);
    if (nowMs - hit.ts > this.#ttlMs) return null;
    return hit;
  }

  invalidate(urlPrefix = '') {
    if (!urlPrefix) {
      this.#cache.clear();
      return;
    }
    for (const k of Array.from(this.#cache.keys())) {
      if (k.includes(urlPrefix)) this.#cache.delete(k);
    }
  }
}

/**
 * Multi-Operator Content Edit Lock Coordinator (_edit_lock parity + Take Over).
 */
export class AdminEditLockCoordinator {
  #locks = new Map();
  #currentUserId;

  constructor({ currentUserId = '' } = {}) {
    this.#currentUserId = String(currentUserId || '').trim();
  }

  applyLockEvent({ contentType, contentId, lock = null }) {
    const key = `${String(contentType || '').trim()}:${String(contentId || '').trim()}`;
    if (!lock || !lock.user_id) {
      this.#locks.delete(key);
      return { key, lockedByOther: false, holder: null };
    }
    this.#locks.set(key, { ...lock });
    const lockedByOther = Boolean(this.#currentUserId && lock.user_id !== this.#currentUserId);
    return { key, lockedByOther, holder: { ...lock } };
  }

  isLockedByOther(contentType, contentId) {
    const key = `${String(contentType || '').trim()}:${String(contentId || '').trim()}`;
    const lk = this.#locks.get(key);
    if (!lk || !lk.user_id) return false;
    return Boolean(this.#currentUserId && lk.user_id !== this.#currentUserId);
  }

  getLock(contentType, contentId) {
    const key = `${String(contentType || '').trim()}:${String(contentId || '').trim()}`;
    return this.#locks.get(key) || null;
  }
}

/**
 * Typed Real-Time Admin SSE Event Dispatcher (`oob`, `invalidate`, `lock_updated`, `epoch_revoked`, `activity`, `storage_job`).
 */
export class AdminRealtimeEventBus {
  #listeners = new Map();

  on(type, fn) {
    if (typeof fn !== 'function') return () => {};
    const key = String(type || '*').trim();
    if (!this.#listeners.has(key)) this.#listeners.set(key, new Set());
    this.#listeners.get(key).add(fn);
    return () => {
      this.#listeners.get(key)?.delete(fn);
    };
  }

  dispatch(event) {
    if (!event || typeof event !== 'object') return 0;
    const key = String(event.type || 'activity');
    let count = 0;
    for (const bucket of [this.#listeners.get(key), this.#listeners.get('*')]) {
      if (!bucket) continue;
      for (const fn of Array.from(bucket)) {
        fn(event);
        count += 1;
      }
    }
    return count;
  }
}

// ============================================================================
// V9 Enterprise Storage Offload, Virtual Folders/Versioning & Document Library
// ============================================================================

const VALID_STORAGE_DRIVERS = new Set(['local', 'memory', 's3', 'cas', 'webdav', 'bridge']);
const VALID_STORAGE_TOPOLOGIES = new Set([
  'local',
  'dual_write',
  'tiered_offload',
  'replicated_failover',
]);
const VALID_MIME_GROUPS = new Set(['', 'image', 'video', 'audio', 'document', 'archive']);
const VALID_SMART_FILTERS = new Set([
  '',
  'all',
  'unattached',
  'offloaded',
  'encrypted',
  'large',
  'deduplicated',
]);
const VALID_DOCLIB_SORTS = new Set(['title', 'size_bytes', 'created_at', 'download_count']);

function slugifyAdminToken(raw) {
  return String(raw ?? '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

/**
 * Clamps focal-point percentages to [0, 100] rounded to 0.1 precision.
 */
export function clampFocalPoint(x, y) {
  const clampAxis = (v) => {
    const num = Number(v);
    if (!Number.isFinite(num)) return 50;
    const bounded = Math.min(100, Math.max(0, num));
    return Math.round(bounded * 10) / 10;
  };
  return {
    x: clampAxis(x),
    y: clampAxis(y),
  };
}

/**
 * Isomorphic Storage Topology, Routing Policy, Quota & Dynamic CDN/Gated URL Resolver.
 */
export class AdminStorageTopologyState {
  #prefix;
  #profiles = new Map();
  #rules = new Map();
  #usage = new Map();
  #seq = 0;

  constructor({ prefix = '/admin', profiles = [], rules = [], usage = {} } = {}) {
    this.#prefix = '/' + String(prefix || '/admin').replace(/^\/+|\/+$/g, '');
    for (const p of Array.isArray(profiles) ? profiles : []) {
      this.upsertProfile(p);
    }
    for (const r of Array.isArray(rules) ? rules : []) {
      this.upsertRule(r);
    }
    if (usage && typeof usage === 'object') {
      for (const [pid, stat] of Object.entries(usage)) {
        if (stat && typeof stat === 'object') {
          this.recordUsage(pid, {
            totalBytes: Number(stat.usedBytes ?? stat.used_bytes ?? 0),
            totalFiles: Number(stat.usedFiles ?? stat.used_files ?? 0),
          });
        }
      }
    }
  }

  static classifyMimeGroup(mimeType = '') {
    const m = String(mimeType || '')
      .trim()
      .toLowerCase()
      .split(';')[0]
      .trim();
    if (!m) return '';
    if (m.startsWith('image/')) return 'image';
    if (m.startsWith('video/')) return 'video';
    if (m.startsWith('audio/')) return 'audio';
    if (
      m === 'application/zip' ||
      m === 'application/x-zip-compressed' ||
      m === 'application/gzip' ||
      m === 'application/x-gzip' ||
      m === 'application/x-tar' ||
      m === 'application/x-7z-compressed' ||
      m === 'application/vnd.rar'
    ) {
      return 'archive';
    }
    if (
      m === 'application/pdf' ||
      m.startsWith('text/') ||
      m === 'application/rtf' ||
      m === 'application/json' ||
      m === 'application/xml' ||
      m === 'application/epub+zip' ||
      m === 'application/msword' ||
      m.startsWith('application/vnd.openxmlformats') ||
      m.startsWith('application/vnd.ms-') ||
      m.startsWith('application/vnd.oasis.opendocument')
    ) {
      return 'document';
    }
    return '';
  }

  static validateProfile(spec = {}) {
    const errors = [];
    const name = String(spec.name ?? '').trim();
    const id = String(spec.id ?? slugifyAdminToken(name)).trim();
    const driver = String(spec.driver ?? 'local').trim().toLowerCase();
    const topology = String(spec.topology ?? 'local').trim().toLowerCase();
    const endpoint = String(spec.endpoint ?? '').trim();
    const region = String(spec.region ?? '').trim();
    const bucket = String(spec.bucket ?? '').trim();
    const cdnBaseUrl = String(spec.cdnBaseUrl ?? spec.cdn_base_url ?? '').trim();
    const encrypted = Boolean(spec.encrypted);
    const encryptionKeyHex = String(spec.encryptionKeyHex ?? spec.encryption_key_hex ?? '').trim();
    const replicaProfileId = String(spec.replicaProfileId ?? spec.replica_profile_id ?? '').trim();
    const hotCacheMaxBytes = Number(spec.hotCacheMaxBytes ?? spec.hot_cache_max_bytes ?? 0);
    const maxBytesQuota = Number(spec.maxBytesQuota ?? spec.max_bytes_quota ?? 0);
    const maxFilesQuota = Number(spec.maxFilesQuota ?? spec.max_files_quota ?? 0);

    if (!id && !name) {
      errors.push('Storage profile requires an id or name');
    }
    if (!VALID_STORAGE_DRIVERS.has(driver)) {
      errors.push(`Unsupported storage driver: ${driver}`);
    }
    if (!VALID_STORAGE_TOPOLOGIES.has(topology)) {
      errors.push(`Unsupported storage topology: ${topology}`);
    }
    if (driver === 's3') {
      if (!bucket) errors.push('S3 storage profile requires a bucket');
      if (!region && !endpoint) errors.push('S3 storage profile requires a region or endpoint');
    }
    if (driver === 'webdav' && !endpoint) {
      errors.push('WebDAV storage profile requires an endpoint URL');
    }
    if (endpoint && !isSafeAdminURL(endpoint)) {
      errors.push(`Unsafe endpoint URL in storage profile: ${endpoint}`);
    }
    if (cdnBaseUrl && !isSafeAdminURL(cdnBaseUrl)) {
      errors.push(`Unsafe CDN base URL in storage profile: ${cdnBaseUrl}`);
    }
    if (encrypted && encryptionKeyHex && !/^[0-9a-fA-F]{64}$/.test(encryptionKeyHex)) {
      errors.push('Encryption key hex must be 64 hexadecimal characters (256-bit AES-GCM key)');
    }
    if (topology === 'tiered_offload' && (!Number.isFinite(hotCacheMaxBytes) || hotCacheMaxBytes < 0)) {
      errors.push('Tiered offload hotCacheMaxBytes must be non-negative');
    }
    if (replicaProfileId && id && replicaProfileId === id) {
      errors.push('replicaProfileId cannot reference the same storage profile');
    }
    if (!Number.isFinite(maxBytesQuota) || maxBytesQuota < 0) {
      errors.push('maxBytesQuota must be non-negative');
    }
    if (!Number.isFinite(maxFilesQuota) || maxFilesQuota < 0) {
      errors.push('maxFilesQuota must be non-negative');
    }
    return { valid: errors.length === 0, errors };
  }

  validateProfile(spec = {}) {
    return AdminStorageTopologyState.validateProfile(spec);
  }

  upsertProfile(spec = {}) {
    const check = AdminStorageTopologyState.validateProfile(spec);
    if (!check.valid) {
      throw new Error(check.errors.join('; '));
    }
    this.#seq += 1;
    const name = String(spec.name ?? spec.id ?? `Profile ${this.#seq}`).trim();
    const id = String(spec.id || slugifyAdminToken(name) || `prof_${this.#seq}`).trim();
    const tenantId = String(spec.tenantId ?? spec.tenant_id ?? '').trim();
    const normalized = {
      id,
      tenantId,
      name,
      driver: String(spec.driver ?? 'local').trim().toLowerCase(),
      topology: String(spec.topology ?? 'local').trim().toLowerCase(),
      endpoint: String(spec.endpoint ?? '').trim(),
      region: String(spec.region ?? '').trim(),
      bucket: String(spec.bucket ?? '').trim(),
      useVirtualHost: Boolean(spec.useVirtualHost ?? spec.use_virtual_host),
      pathPrefix: String(spec.pathPrefix ?? spec.path_prefix ?? '')
        .trim()
        .replace(/^\/+|\/+$/g, ''),
      cdnBaseUrl: String(spec.cdnBaseUrl ?? spec.cdn_base_url ?? '')
        .trim()
        .replace(/\/+$/, ''),
      cacheControl: String(spec.cacheControl ?? spec.cache_control ?? '').trim(),
      replicaProfileId: String(spec.replicaProfileId ?? spec.replica_profile_id ?? '').trim(),
      encrypted: Boolean(spec.encrypted),
      encryptionKeyHex: String(spec.encryptionKeyHex ?? spec.encryption_key_hex ?? '').trim(),
      keyId: String(spec.keyId ?? spec.key_id ?? '').trim(),
      maxBytesQuota: Math.max(0, Math.trunc(Number(spec.maxBytesQuota ?? spec.max_bytes_quota ?? 0))),
      maxFilesQuota: Math.max(0, Math.trunc(Number(spec.maxFilesQuota ?? spec.max_files_quota ?? 0))),
      removeLocalOnOffload: Boolean(spec.removeLocalOnOffload ?? spec.remove_local_on_offload),
      hotCacheMaxBytes: Math.max(
        0,
        Math.trunc(Number(spec.hotCacheMaxBytes ?? spec.hot_cache_max_bytes ?? 0)),
      ),
      isDefault: Boolean(spec.isDefault ?? spec.is_default),
    };

    const existingForTenant = this.listProfiles(tenantId);
    if (existingForTenant.length === 0 && spec.isDefault === undefined && spec.is_default === undefined) {
      normalized.isDefault = true;
    }
    if (normalized.isDefault) {
      for (const [k, p] of this.#profiles.entries()) {
        if (k !== id && p.tenantId === tenantId && p.isDefault) {
          this.#profiles.set(k, { ...p, isDefault: false });
        }
      }
    }
    this.#profiles.set(id, normalized);
    if (!this.#usage.has(id)) {
      this.#usage.set(id, { usedBytes: 0, usedFiles: 0 });
    }
    return { ...normalized };
  }

  getProfile(profileId) {
    const hit = this.#profiles.get(String(profileId || '').trim());
    return hit ? { ...hit } : null;
  }

  listProfiles(tenantId = '') {
    const tid = String(tenantId || '').trim();
    const out = [];
    for (const p of this.#profiles.values()) {
      if (!tid || !p.tenantId || p.tenantId === tid) {
        out.push({ ...p });
      }
    }
    return out;
  }

  defaultProfile(tenantId = '') {
    const list = this.listProfiles(tenantId);
    return list.find((p) => p.isDefault) || list[0] || null;
  }

  deleteProfile(profileId) {
    const key = String(profileId || '').trim();
    const existed = this.#profiles.delete(key);
    this.#usage.delete(key);
    return existed;
  }

  upsertRule(rule = {}) {
    this.#seq += 1;
    const name = String(rule.name ?? rule.id ?? `Rule ${this.#seq}`).trim();
    const id = String(rule.id || slugifyAdminToken(name) || `rule_${this.#seq}`).trim();
    const mimeGroup = String(rule.mimeGroup ?? rule.mime_group ?? '').trim().toLowerCase();
    if (!VALID_MIME_GROUPS.has(mimeGroup)) {
      throw new Error(`Unsupported routing rule mimeGroup: ${mimeGroup}`);
    }
    const targetProfileId = String(rule.targetProfileId ?? rule.target_profile_id ?? '').trim();
    if (!targetProfileId) {
      throw new Error('StorageRoutingRule requires targetProfileId');
    }
    const normalized = {
      id,
      tenantId: String(rule.tenantId ?? rule.tenant_id ?? '').trim(),
      name,
      priority: Number.isFinite(Number(rule.priority)) ? Math.trunc(Number(rule.priority)) : 100,
      mimeGroup,
      minSizeBytes: Math.max(0, Math.trunc(Number(rule.minSizeBytes ?? rule.min_size_bytes ?? 0))),
      visibility: String(rule.visibility ?? '').trim().toLowerCase(),
      contentType: String(rule.contentType ?? rule.content_type ?? '').trim().toLowerCase(),
      folderId: String(rule.folderId ?? rule.folder_id ?? '').trim(),
      targetProfileId,
      forceEncrypted: Boolean(rule.forceEncrypted ?? rule.force_encrypted),
    };
    this.#rules.set(id, normalized);
    return { ...normalized };
  }

  deleteRule(ruleId) {
    return this.#rules.delete(String(ruleId || '').trim());
  }

  listRules(tenantId = '') {
    const tid = String(tenantId || '').trim();
    const out = [];
    for (const r of this.#rules.values()) {
      if (!tid || !r.tenantId || r.tenantId === tid) {
        out.push({ ...r });
      }
    }
    out.sort((a, b) => (a.priority !== b.priority ? a.priority - b.priority : a.id.localeCompare(b.id)));
    return out;
  }

  evaluateRoute(candidate = {}) {
    const tid = String(candidate.tenantId ?? candidate.tenant_id ?? '').trim();
    const mimeGroup = String(
      candidate.mimeGroup ??
        candidate.mime_group ??
        AdminStorageTopologyState.classifyMimeGroup(candidate.mimeType ?? candidate.mime_type ?? ''),
    )
      .trim()
      .toLowerCase();
    const sizeBytes = Math.max(0, Number(candidate.sizeBytes ?? candidate.size_bytes ?? 0) || 0);
    const visibility = String(candidate.visibility ?? 'public').trim().toLowerCase();
    const contentType = String(candidate.contentType ?? candidate.content_type ?? '').trim().toLowerCase();
    const folderId = String(candidate.folderId ?? candidate.folder_id ?? '').trim();

    for (const rule of this.listRules(tid)) {
      if (rule.mimeGroup && rule.mimeGroup !== mimeGroup) continue;
      if (rule.minSizeBytes > 0 && sizeBytes < rule.minSizeBytes) continue;
      if (rule.visibility && rule.visibility !== visibility) continue;
      if (rule.contentType && rule.contentType !== contentType) continue;
      if (rule.folderId && rule.folderId !== folderId) continue;

      const profile = this.getProfile(rule.targetProfileId) || this.defaultProfile(tid);
      return {
        matched: true,
        rule,
        profile,
        profileId: profile?.id || rule.targetProfileId,
        encrypted: Boolean(profile?.encrypted || rule.forceEncrypted),
      };
    }

    const fallback = this.defaultProfile(tid);
    return {
      matched: false,
      rule: null,
      profile: fallback,
      profileId: fallback?.id || '',
      encrypted: Boolean(fallback?.encrypted),
    };
  }

  recordUsage(profileId, { bytesDelta = 0, filesDelta = 0, totalBytes, totalFiles } = {}) {
    const key = String(profileId || '').trim();
    const cur = this.#usage.get(key) || { usedBytes: 0, usedFiles: 0 };
    const nextBytes =
      totalBytes !== undefined
        ? Math.max(0, Math.trunc(Number(totalBytes) || 0))
        : Math.max(0, cur.usedBytes + Math.trunc(Number(bytesDelta) || 0));
    const nextFiles =
      totalFiles !== undefined
        ? Math.max(0, Math.trunc(Number(totalFiles) || 0))
        : Math.max(0, cur.usedFiles + Math.trunc(Number(filesDelta) || 0));
    this.#usage.set(key, { usedBytes: nextBytes, usedFiles: nextFiles });
    return this.usageSummary(key);
  }

  usageSummary(profileId) {
    const key = String(profileId || '').trim();
    const prof = this.#profiles.get(key);
    const cur = this.#usage.get(key) || { usedBytes: 0, usedFiles: 0 };
    const maxBytesQuota = prof?.maxBytesQuota || 0;
    const maxFilesQuota = prof?.maxFilesQuota || 0;
    const percentBytes =
      maxBytesQuota > 0 ? Math.min(100, Math.round((cur.usedBytes / maxBytesQuota) * 1000) / 10) : 0;
    const percentFiles =
      maxFilesQuota > 0 ? Math.min(100, Math.round((cur.usedFiles / maxFilesQuota) * 1000) / 10) : 0;
    const peakPct = Math.max(percentBytes, percentFiles);
    let tone = 'ok';
    if (
      (maxBytesQuota > 0 && cur.usedBytes >= maxBytesQuota) ||
      (maxFilesQuota > 0 && cur.usedFiles >= maxFilesQuota) ||
      peakPct >= 90
    ) {
      tone = 'danger';
    } else if (peakPct >= 75) {
      tone = 'warning';
    }
    return {
      profileId: key,
      usedBytes: cur.usedBytes,
      maxBytesQuota,
      usedFiles: cur.usedFiles,
      maxFilesQuota,
      percentBytes,
      percentFiles,
      tone,
    };
  }

  checkQuota(profileId, incomingBytes = 0, incomingFiles = 1) {
    const key = String(profileId || '').trim();
    const prof = this.#profiles.get(key);
    const cur = this.#usage.get(key) || { usedBytes: 0, usedFiles: 0 };
    const nextBytes = cur.usedBytes + Math.max(0, Math.trunc(Number(incomingBytes) || 0));
    const nextFiles = cur.usedFiles + Math.max(0, Math.trunc(Number(incomingFiles) || 0));
    const maxBytesQuota = prof?.maxBytesQuota || 0;
    const maxFilesQuota = prof?.maxFilesQuota || 0;

    if (maxBytesQuota > 0 && nextBytes > maxBytesQuota) {
      return {
        allowed: false,
        reason: 'MAX_BYTES_QUOTA_EXCEEDED',
        projectedBytes: nextBytes,
        maxBytesQuota,
        projectedFiles: nextFiles,
        maxFilesQuota,
      };
    }
    if (maxFilesQuota > 0 && nextFiles > maxFilesQuota) {
      return {
        allowed: false,
        reason: 'MAX_FILES_QUOTA_EXCEEDED',
        projectedBytes: nextBytes,
        maxBytesQuota,
        projectedFiles: nextFiles,
        maxFilesQuota,
      };
    }
    return {
      allowed: true,
      reason: '',
      projectedBytes: nextBytes,
      maxBytesQuota,
      projectedFiles: nextFiles,
      maxFilesQuota,
    };
  }

  resolveMediaUrl(item = {}) {
    const id = String(item.id ?? item.mediaId ?? item.media_id ?? '').trim();
    const visibility = String(item.visibility ?? 'public').trim().toLowerCase();
    const profId = String(item.storageProfileId ?? item.storage_profile_id ?? '').trim();
    const prof = profId ? this.#profiles.get(profId) : this.defaultProfile(item.tenantId ?? item.tenant_id);
    const encrypted = Boolean(item.encrypted || prof?.encrypted);

    if (encrypted || (visibility && visibility !== 'public')) {
      return `${this.#prefix}/dl/file/${encodeURIComponent(id)}`;
    }

    const storageKey = String(item.storageKey ?? item.storage_key ?? item.filename ?? '')
      .trim()
      .replace(/^\/+/, '');
    if (prof?.cdnBaseUrl && storageKey) {
      const prefixSeg = prof.pathPrefix ? `${prof.pathPrefix.replace(/^\/+|\/+$/g, '')}/` : '';
      const keyPath = storageKey.startsWith(prefixSeg) ? storageKey : `${prefixSeg}${storageKey}`;
      return `${prof.cdnBaseUrl}/${keyPath}`;
    }

    if (item.url && isSafeAdminURL(item.url)) {
      return String(item.url);
    }
    return `${this.#prefix}/dl/file/${encodeURIComponent(id)}`;
  }
}

/**
 * Cycle-Safe Hierarchical Virtual Folder Tree & Smart-View Evaluator.
 */
export class AdminVirtualFolderTree {
  #folders = new Map();
  #seq = 0;

  constructor(initialFolders = []) {
    for (const f of Array.isArray(initialFolders) ? initialFolders : []) {
      this.upsertFolder(f);
    }
  }

  get size() {
    return this.#folders.size;
  }

  #wouldCreateCycle(folderId, candidateParentId) {
    const pid = String(candidateParentId || '').trim();
    if (!pid) return false;
    if (pid === folderId) return true;
    const visited = new Set([folderId]);
    let cur = pid;
    while (cur) {
      if (visited.has(cur)) return true;
      visited.add(cur);
      const node = this.#folders.get(cur);
      cur = node ? node.parentId : '';
    }
    return false;
  }

  upsertFolder(spec = {}) {
    this.#seq += 1;
    const name = String(spec.name ?? '').trim();
    if (!name) {
      throw new Error('Virtual folder requires a non-empty name');
    }
    const id = String(spec.id || slugifyAdminToken(name) || `fld_${this.#seq}`).trim();
    const rawParent = String(spec.parentId ?? spec.parent_id ?? '').trim();
    const parentId = rawParent === 'root' || rawParent === 'ROOT' ? '' : rawParent;
    const smartFilter = String(spec.smartFilter ?? spec.smart_filter ?? '').trim().toLowerCase();

    if (!VALID_SMART_FILTERS.has(smartFilter)) {
      throw new Error(`Unsupported folder smartFilter: ${smartFilter}`);
    }
    if (this.#wouldCreateCycle(id, parentId)) {
      throw new Error(`Virtual folder cycle detected moving "${id}" under "${parentId}"`);
    }

    const existing = this.#folders.get(id);
    const nowIso = new Date().toISOString();
    const folder = {
      id,
      tenantId: String(spec.tenantId ?? spec.tenant_id ?? existing?.tenantId ?? '').trim(),
      parentId,
      name,
      slug: String(spec.slug || slugifyAdminToken(name) || id).trim(),
      color: String(spec.color ?? existing?.color ?? '').trim(),
      description: String(spec.description ?? existing?.description ?? '').trim(),
      smartFilter: smartFilter === 'all' ? '' : smartFilter,
      createdAt: String(spec.createdAt ?? spec.created_at ?? existing?.createdAt ?? nowIso),
      updatedAt: String(spec.updatedAt ?? spec.updated_at ?? nowIso),
    };
    this.#folders.set(id, folder);
    return { ...folder };
  }

  moveFolder(folderId, newParentId = '') {
    const id = String(folderId || '').trim();
    const cur = this.#folders.get(id);
    if (!cur) {
      throw new Error(`Folder not found: ${id}`);
    }
    const cleanParent =
      newParentId === 'root' || newParentId === 'ROOT' ? '' : String(newParentId || '').trim();
    if (cleanParent && !this.#folders.has(cleanParent)) {
      throw new Error(`Target parent folder not found: ${cleanParent}`);
    }
    if (this.#wouldCreateCycle(id, cleanParent)) {
      throw new Error(`Virtual folder cycle detected moving "${id}" under "${cleanParent}"`);
    }
    const updated = {
      ...cur,
      parentId: cleanParent,
      updatedAt: new Date().toISOString(),
    };
    this.#folders.set(id, updated);
    return { ...updated };
  }

  deleteFolder(folderId, { cascade = false } = {}) {
    const id = String(folderId || '').trim();
    const target = this.#folders.get(id);
    if (!target) return false;
    if (cascade) {
      for (const descId of this.descendantIds(id)) {
        this.#folders.delete(descId);
      }
    } else {
      for (const [k, node] of this.#folders.entries()) {
        if (node.parentId === id) {
          this.#folders.set(k, { ...node, parentId: target.parentId });
        }
      }
    }
    this.#folders.delete(id);
    return true;
  }

  getFolder(folderId) {
    const node = this.#folders.get(String(folderId || '').trim());
    return node ? { ...node } : null;
  }

  listFolders() {
    return Array.from(this.#folders.values())
      .map((f) => ({ ...f }))
      .sort((a, b) => a.name.localeCompare(b.name));
  }

  childrenOf(parentId = '') {
    const pid = parentId === 'root' || parentId === 'ROOT' ? '' : String(parentId || '').trim();
    return Array.from(this.#folders.values())
      .filter((f) => f.parentId === pid)
      .map((f) => ({ ...f }))
      .sort((a, b) => a.name.localeCompare(b.name));
  }

  breadcrumb(folderId) {
    const id = String(folderId || '').trim();
    if (!id || !this.#folders.has(id)) return [];
    const trail = [];
    const visited = new Set();
    let curId = id;
    while (curId && this.#folders.has(curId) && !visited.has(curId)) {
      visited.add(curId);
      const f = this.#folders.get(curId);
      trail.unshift({
        id: f.id,
        name: f.name,
        slug: f.slug,
        parentId: f.parentId,
      });
      curId = f.parentId;
    }
    return trail;
  }

  descendantIds(folderId) {
    const startId = String(folderId || '').trim();
    if (!startId || !this.#folders.has(startId)) return [];
    const result = [];
    const visited = new Set([startId]);
    const queue = [startId];
    while (queue.length > 0) {
      const pid = queue.shift();
      for (const node of this.#folders.values()) {
        if (node.parentId === pid && !visited.has(node.id)) {
          visited.add(node.id);
          result.push(node.id);
          queue.push(node.id);
        }
      }
    }
    return result;
  }

  toHierarchy(parentId = '') {
    return this.childrenOf(parentId).map((child) => ({
      ...child,
      children: this.toHierarchy(child.id),
    }));
  }

  static evaluateSmartFilter(filter, items = [], options = {}) {
    const f = String(filter ?? '').trim().toLowerCase();
    const list = Array.isArray(items) ? items : [];
    const largeBytes = Math.max(1, Number(options.largeThresholdBytes) || 5 * 1024 * 1024);
    switch (f) {
      case '':
      case 'all':
        return list.map((it) => ({ ...it }));
      case 'unattached':
        return list
          .filter(
            (it) =>
              !String(it?.folderId ?? it?.folder_id ?? '').trim() &&
              !String(it?.attachedTo ?? it?.post_id ?? '').trim(),
          )
          .map((it) => ({ ...it }));
      case 'offloaded':
        return list.filter((it) => Boolean(it?.offloaded)).map((it) => ({ ...it }));
      case 'encrypted':
        return list.filter((it) => Boolean(it?.encrypted)).map((it) => ({ ...it }));
      case 'large':
        return list
          .filter((it) => Number(it?.sizeBytes ?? it?.size_bytes ?? 0) >= largeBytes)
          .map((it) => ({ ...it }));
      case 'deduplicated':
        return list.filter((it) => Boolean(it?.deduplicated)).map((it) => ({ ...it }));
      default:
        throw new Error(`Unsupported smart filter: ${filter}`);
    }
  }

  evaluateSmartFilter(filter, items = [], options = {}) {
    return AdminVirtualFolderTree.evaluateSmartFilter(filter, items, options);
  }
}

const DOCLIB_TITLE_COLLATOR = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

/**
 * Isomorphic Enterprise Document Library State (filtering, sorting, bulk .zip selection,
 * focal-point clamping, and expiring/max-count signed download links).
 */
export class AdminDocumentLibraryState {
  #items = [];
  #layout = 'table';
  #sortBy = 'title';
  #sortDir = 'asc';
  #query = '';
  #allowBulkZip = true;
  #selected = new Set();
  #signedLinks = new Map();

  constructor({
    items = [],
    layout = 'table',
    sortBy = 'title',
    sortDir = 'asc',
    query = '',
    allowBulkZip = true,
  } = {}) {
    this.setItems(items);
    this.setLayout(layout);
    this.setSort(sortBy, sortDir);
    this.setQuery(query);
    this.#allowBulkZip = Boolean(allowBulkZip);
  }

  static clampFocalPoint(x, y) {
    return clampFocalPoint(x, y);
  }

  clampFocalPoint(x, y) {
    return clampFocalPoint(x, y);
  }

  get layout() {
    return this.#layout;
  }

  get sortBy() {
    return this.#sortBy;
  }

  get sortDir() {
    return this.#sortDir;
  }

  get query() {
    return this.#query;
  }

  get selectedCount() {
    return this.#selected.size;
  }

  get canDownloadZip() {
    return this.#allowBulkZip && this.#selected.size > 0;
  }

  setItems(items = []) {
    this.#items = Array.isArray(items) ? items.map((it) => ({ ...it })) : [];
    const validIds = new Set(this.#items.map((it) => String(it.id || '').trim()).filter(Boolean));
    for (const selId of Array.from(this.#selected)) {
      if (!validIds.has(selId)) this.#selected.delete(selId);
    }
    return this.#items.length;
  }

  setLayout(layout) {
    const clean = String(layout || '').trim().toLowerCase();
    if (clean === 'table' || clean === 'cards') {
      this.#layout = clean;
    }
    return this.#layout;
  }

  setQuery(query = '') {
    this.#query = String(query ?? '').trim();
    return this.#query;
  }

  setSort(sortBy, sortDir) {
    const cleanField = String(sortBy || '').trim().toLowerCase();
    if (!VALID_DOCLIB_SORTS.has(cleanField)) {
      return { sortBy: this.#sortBy, sortDir: this.#sortDir };
    }
    if (sortDir === 'asc' || sortDir === 'desc') {
      this.#sortDir = sortDir;
    } else if (sortDir === 'ascending' || sortDir === 'descending') {
      this.#sortDir = sortDir === 'descending' ? 'desc' : 'asc';
    } else if (cleanField === this.#sortBy) {
      this.#sortDir = this.#sortDir === 'asc' ? 'desc' : 'asc';
    } else {
      this.#sortDir = cleanField === 'title' ? 'asc' : 'desc';
    }
    this.#sortBy = cleanField;
    return { sortBy: this.#sortBy, sortDir: this.#sortDir };
  }

  visibleItems() {
    const q = this.#query.toLowerCase();
    const filtered = this.#items.filter((it) => {
      if (!q) return true;
      const tags = Array.isArray(it.tags) ? it.tags.join(' ') : '';
      const haystack = [
        it.title,
        it.filename,
        it.description,
        it.mime_type ?? it.mimeType,
        tags,
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase();
      return haystack.includes(q);
    });

    const factor = this.#sortDir === 'desc' ? -1 : 1;
    filtered.sort((a, b) => {
      if (this.#sortBy === 'size_bytes') {
        const av = Number(a.size_bytes ?? a.sizeBytes ?? 0) || 0;
        const bv = Number(b.size_bytes ?? b.sizeBytes ?? 0) || 0;
        if (av !== bv) return factor * (av - bv);
      } else if (this.#sortBy === 'download_count') {
        const av = Number(a.download_count ?? a.downloadCount ?? 0) || 0;
        const bv = Number(b.download_count ?? b.downloadCount ?? 0) || 0;
        if (av !== bv) return factor * (av - bv);
      } else if (this.#sortBy === 'created_at') {
        const parseCreated = (v) => {
          if (typeof v === 'number' && Number.isFinite(v)) return v;
          const s = String(v ?? '').trim();
          if (!s) return 0;
          if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
          return Date.parse(s) || 0;
        };
        const at = parseCreated(a.created_at ?? a.createdAt);
        const bt = parseCreated(b.created_at ?? b.createdAt);
        if (at !== bt) return factor * (at - bt);
      }
      const aTitle = String(a.title || a.filename || a.id || '');
      const bTitle = String(b.title || b.filename || b.id || '');
      return factor * DOCLIB_TITLE_COLLATOR.compare(aTitle, bTitle);
    });

    return filtered.map((it) => ({ ...it }));
  }

  toggleSelect(id, force) {
    const key = String(id || '').trim();
    if (!key) return false;
    const next = force !== undefined ? Boolean(force) : !this.#selected.has(key);
    if (next) this.#selected.add(key);
    else this.#selected.delete(key);
    return next;
  }

  selectAllVisible() {
    for (const it of this.visibleItems()) {
      const key = String(it.id || '').trim();
      if (key) this.#selected.add(key);
    }
    return this.#selected.size;
  }

  clearSelection() {
    this.#selected.clear();
  }

  selectedIds() {
    return Array.from(this.#selected).sort();
  }

  buildZipPayload(csrfToken = '') {
    const payload = {
      media_ids: this.selectedIds(),
    };
    if (csrfToken) payload.csrf_token = String(csrfToken);
    return payload;
  }

  recordSignedLink(link = {}) {
    const token = String(link.token || '').trim();
    if (!token) {
      throw new Error('Signed download link requires a non-empty token');
    }
    const url = String(link.url ?? link.signed_url ?? '').trim();
    if (url && !isSafeAdminURL(url)) {
      throw new Error(`Unsafe signed link URL: ${url}`);
    }
    const entry = {
      id: String(link.id || token),
      token,
      url,
      mediaId: String(link.mediaId ?? link.media_id ?? '').trim(),
      libraryId: String(link.libraryId ?? link.library_id ?? '').trim(),
      expiresAt: String(link.expiresAt ?? link.expires_at ?? '').trim(),
      maxDownloads: Math.max(0, Math.trunc(Number(link.maxDownloads ?? link.max_downloads ?? 0))),
      downloads: Math.max(0, Math.trunc(Number(link.downloads ?? 0))),
    };
    this.#signedLinks.set(token, entry);
    return { ...entry };
  }

  isSignedLinkActive(tokenOrLink, nowMs = Date.now()) {
    const link =
      typeof tokenOrLink === 'string'
        ? this.#signedLinks.get(tokenOrLink.trim())
        : tokenOrLink;
    if (!link || !link.token) return false;
    if (link.expiresAt) {
      const exp = Date.parse(link.expiresAt);
      if (Number.isFinite(exp) && exp <= nowMs) return false;
    }
    if (link.maxDownloads > 0 && link.downloads >= link.maxDownloads) {
      return false;
    }
    return true;
  }

  consumeSignedLink(token, nowMs = Date.now()) {
    const key = String(token || '').trim();
    const link = this.#signedLinks.get(key);
    if (!link) {
      return { allowed: false, reason: 'NOT_FOUND', link: null };
    }
    if (link.expiresAt) {
      const exp = Date.parse(link.expiresAt);
      if (Number.isFinite(exp) && exp <= nowMs) {
        return { allowed: false, reason: 'EXPIRED', link: { ...link } };
      }
    }
    if (link.maxDownloads > 0 && link.downloads >= link.maxDownloads) {
      return { allowed: false, reason: 'MAX_DOWNLOADS_REACHED', link: { ...link } };
    }
    link.downloads += 1;
    return { allowed: true, reason: '', link: { ...link } };
  }

  activeSignedLinks(nowMs = Date.now()) {
    const out = [];
    for (const link of this.#signedLinks.values()) {
      if (this.isSignedLinkActive(link, nowMs)) {
        out.push({ ...link });
      }
    }
    return out;
  }
}

// ============================================================================
// V10 Enterprise Backups (RFC 9162 Merkle + GFS Retention),
//     3-Way CoW Staging Diff Planner & Surrogate-Key Edge Cache Inspector
// ============================================================================

const ADMIN_UTF8_ENCODER = new TextEncoder();

// Pure-JS FIPS 180-4 SHA-256 (deterministic, synchronous, zero external dependencies)
const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

function normalizeAdminBytes(input) {
  if (input instanceof Uint8Array) return input;
  if (input instanceof ArrayBuffer) return new Uint8Array(input);
  if (ArrayBuffer.isView(input)) {
    return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
  }
  return ADMIN_UTF8_ENCODER.encode(String(input ?? ''));
}

function sha256DigestBytes(input) {
  const msg = normalizeAdminBytes(input);
  const bitLenHi = Math.floor((msg.byteLength * 8) / 0x100000000) >>> 0;
  const bitLenLo = (msg.byteLength * 8) >>> 0;
  const padLen = (((msg.byteLength + 9 + 63) >> 6) << 6);
  const padded = new Uint8Array(padLen);
  padded.set(msg, 0);
  padded[msg.byteLength] = 0x80;
  const dv = new DataView(padded.buffer);
  dv.setUint32(padLen - 8, bitLenHi, false);
  dv.setUint32(padLen - 4, bitLenLo, false);

  let h0 = 0x6a09e667;
  let h1 = 0xbb67ae85;
  let h2 = 0x3c6ef372;
  let h3 = 0xa54ff53a;
  let h4 = 0x510e527f;
  let h5 = 0x9b05688c;
  let h6 = 0x1f83d9ab;
  let h7 = 0x5be0cd19;
  const w = new Uint32Array(64);

  for (let off = 0; off < padLen; off += 64) {
    for (let i = 0; i < 16; i += 1) {
      w[i] = dv.getUint32(off + i * 4, false);
    }
    for (let i = 16; i < 64; i += 1) {
      const x = w[i - 15];
      const s0 = ((x >>> 7) | (x << 25)) ^ ((x >>> 18) | (x << 14)) ^ (x >>> 3);
      const y = w[i - 2];
      const s1 = ((y >>> 17) | (y << 15)) ^ ((y >>> 19) | (y << 13)) ^ (y >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }

    let a = h0;
    let b = h1;
    let c = h2;
    let d = h3;
    let e = h4;
    let f = h5;
    let g = h6;
    let h = h7;

    for (let i = 0; i < 64; i += 1) {
      const S1 = ((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7));
      const ch = (e & f) ^ (~e & g);
      const temp1 = (h + S1 + ch + SHA256_K[i] + w[i]) >>> 0;
      const S0 = ((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10));
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (S0 + maj) >>> 0;

      h = g;
      g = f;
      f = e;
      e = (d + temp1) >>> 0;
      d = c;
      c = b;
      b = a;
      a = (temp1 + temp2) >>> 0;
    }

    h0 = (h0 + a) >>> 0;
    h1 = (h1 + b) >>> 0;
    h2 = (h2 + c) >>> 0;
    h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0;
    h5 = (h5 + f) >>> 0;
    h6 = (h6 + g) >>> 0;
    h7 = (h7 + h) >>> 0;
  }

  const out = new Uint8Array(32);
  const outDv = new DataView(out.buffer);
  outDv.setUint32(0, h0, false);
  outDv.setUint32(4, h1, false);
  outDv.setUint32(8, h2, false);
  outDv.setUint32(12, h3, false);
  outDv.setUint32(16, h4, false);
  outDv.setUint32(20, h5, false);
  outDv.setUint32(24, h6, false);
  outDv.setUint32(28, h7, false);
  return out;
}

function bytesToLowerHex(bytes) {
  let out = '';
  for (let i = 0; i < bytes.byteLength; i += 1) {
    out += bytes[i].toString(16).padStart(2, '0');
  }
  return out;
}

function hexToBytes32(hexStr) {
  const clean = String(hexStr || '').trim().toLowerCase();
  if (!/^[0-9a-f]{64}$/.test(clean)) {
    throw new Error(`Expected 64-char SHA-256 hex digest, got "${hexStr}"`);
  }
  const out = new Uint8Array(32);
  for (let i = 0; i < 32; i += 1) {
    out[i] = Number.parseInt(clean.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

function constantTimeHexEqual(aHex, bHex) {
  const a = String(aHex || '').trim().toLowerCase();
  const b = String(bHex || '').trim().toLowerCase();
  if (a.length !== b.length || a.length === 0) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i += 1) {
    diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  }
  return diff === 0;
}

function rfc9162LargestPowerOfTwoLessThan(n) {
  let k = 1;
  while ((k << 1) < n && (k << 1) > 0) {
    k <<= 1;
  }
  return k;
}

function rfc9162LeafDigestBytes(payloadBytes) {
  const raw = normalizeAdminBytes(payloadBytes);
  const buf = new Uint8Array(1 + raw.byteLength);
  buf[0] = 0x00;
  buf.set(raw, 1);
  return sha256DigestBytes(buf);
}

function rfc9162InteriorDigestBytes(left32, right32) {
  const buf = new Uint8Array(65);
  buf[0] = 0x01;
  buf.set(left32, 1);
  buf.set(right32, 33);
  return sha256DigestBytes(buf);
}

function rfc9162MTHFromLeafHashes(leafHashes) {
  const n = leafHashes.length;
  if (n === 0) {
    return sha256DigestBytes(new Uint8Array(0));
  }
  if (n === 1) {
    return leafHashes[0];
  }
  const k = rfc9162LargestPowerOfTwoLessThan(n);
  const left = rfc9162MTHFromLeafHashes(leafHashes.slice(0, k));
  const right = rfc9162MTHFromLeafHashes(leafHashes.slice(k));
  return rfc9162InteriorDigestBytes(left, right);
}

function isoWeekBucketUTC(ms) {
  const d = new Date(ms);
  const utc = new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()));
  const dayNum = utc.getUTCDay() || 7;
  utc.setUTCDate(utc.getUTCDate() + 4 - dayNum);
  const yearStart = new Date(Date.UTC(utc.getUTCFullYear(), 0, 1));
  const weekNo = Math.ceil(((utc - yearStart) / 86400000 + 1) / 7);
  return `${utc.getUTCFullYear()}-W${String(weekNo).padStart(2, '0')}`;
}

/**
 * V10 RFC 9162 Domain-Separated Merkle Snapshot Verifier, Incremental Deduplication
 * Calculator, and Grandfather-Father-Son (GFS) Retention Policy Evaluator.
 */
export class AdminBackupMerkleInspector {
  static sha256Hex(input) {
    return bytesToLowerHex(sha256DigestBytes(input));
  }

  static leafHashHex(payload) {
    return bytesToLowerHex(rfc9162LeafDigestBytes(payload));
  }

  static nodeHashHex(leftHex, rightHex) {
    return bytesToLowerHex(
      rfc9162InteriorDigestBytes(hexToBytes32(leftHex), hexToBytes32(rightHex)),
    );
  }

  sha256Hex(input) {
    return AdminBackupMerkleInspector.sha256Hex(input);
  }

  leafHashHex(payload) {
    return AdminBackupMerkleInspector.leafHashHex(payload);
  }

  nodeHashHex(leftHex, rightHex) {
    return AdminBackupMerkleInspector.nodeHashHex(leftHex, rightHex);
  }

  /**
   * Computes RFC 9162 (`0x00` leaf / `0x01` interior) Merkle root over either raw leaf payloads
   * (`Uint8Array | string`) or structured `BackupLeafDigest` records sorted lexicographically by `key`.
   */
  computeMerkleRoot(leaves = [], options = {}) {
    if (!Array.isArray(leaves)) {
      throw new TypeError('leaves must be an Array');
    }
    if (leaves.length === 0) {
      return {
        merkleRoot: bytesToLowerHex(rfc9162MTHFromLeafHashes([])),
        leafCount: 0,
        sortedKeys: [],
      };
    }

    const isStructured =
      typeof leaves[0] === 'object' &&
      leaves[0] !== null &&
      !(leaves[0] instanceof Uint8Array) &&
      !(leaves[0] instanceof ArrayBuffer) &&
      !ArrayBuffer.isView(leaves[0]);

    if (!isStructured) {
      const hashes = leaves.map((item) => rfc9162LeafDigestBytes(item));
      return {
        merkleRoot: bytesToLowerHex(rfc9162MTHFromLeafHashes(hashes)),
        leafCount: leaves.length,
        sortedKeys: [],
      };
    }

    const sorted = leaves
      .map((lf) => ({
        key: String(lf.key ?? lf.Key ?? '').trim(),
        sha256: String(lf.sha256 ?? lf.SHA256 ?? '').trim().toLowerCase(),
        payload: lf.payload ?? lf.bytes ?? undefined,
      }))
      .sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));

    const encoding = options.leafEncoding || 'key\\0sha256';
    const hashes = sorted.map((lf) => {
      const digest =
        lf.sha256 || (lf.payload !== undefined ? AdminBackupMerkleInspector.sha256Hex(lf.payload) : '');
      if (encoding === 'payload' && lf.payload !== undefined) {
        return rfc9162LeafDigestBytes(lf.payload);
      }
      if (encoding === 'sha256-bytes') {
        return rfc9162LeafDigestBytes(hexToBytes32(digest));
      }
      if (encoding === 'key:sha256') {
        return rfc9162LeafDigestBytes(`${lf.key}:${digest}`);
      }
      // Wire-identical to primitives/admin ComputeBackupMerkleRoot: SHA-256(0x00 || key || 0x00 || sha256hex)
      return rfc9162LeafDigestBytes(`${lf.key}\x00${digest}`);
    });

    return {
      merkleRoot: bytesToLowerHex(rfc9162MTHFromLeafHashes(hashes)),
      leafCount: sorted.length,
      sortedKeys: sorted.map((s) => s.key),
    };
  }

  /**
   * Verifies a snapshot manifest and its leaves against tamper / missing chunks and RFC 9162 Merkle root.
   */
  verifySnapshot(manifest = {}, leaves = [], options = {}) {
    const expectedRoot = String(
      manifest.merkleRoot ?? manifest.merkle_root ?? manifest.MerkleRoot ?? '',
    )
      .trim()
      .toLowerCase();
    const expectedTotal = Number(
      manifest.totalLeaves ?? manifest.total_leaves ?? manifest.TotalLeaves ?? leaves.length,
    );

    const missingOrCorruptKeys = [];
    const normalizedLeaves = [];

    for (let i = 0; i < leaves.length; i += 1) {
      const lf = leaves[i];
      if (
        typeof lf === 'object' &&
        lf !== null &&
        !(lf instanceof Uint8Array) &&
        !(lf instanceof ArrayBuffer) &&
        !ArrayBuffer.isView(lf)
      ) {
        const key = String(lf.key ?? lf.Key ?? `leaf_${i}`).trim();
        const declaredSha = String(lf.sha256 ?? lf.SHA256 ?? '').trim().toLowerCase();
        if (lf.missing === true) {
          missingOrCorruptKeys.push(key);
          continue;
        }
        if (lf.payload !== undefined || lf.bytes !== undefined) {
          const actualSha = AdminBackupMerkleInspector.sha256Hex(lf.payload ?? lf.bytes);
          if (declaredSha && !constantTimeHexEqual(actualSha, declaredSha)) {
            missingOrCorruptKeys.push(key);
          }
          normalizedLeaves.push({ key, sha256: actualSha, payload: lf.payload ?? lf.bytes });
        } else if (!declaredSha || !/^[0-9a-f]{64}$/.test(declaredSha)) {
          missingOrCorruptKeys.push(key);
        } else {
          normalizedLeaves.push({ key, sha256: declaredSha });
        }
      } else {
        normalizedLeaves.push(lf);
      }
    }

    const { merkleRoot: computedMerkleRoot, leafCount } = this.computeMerkleRoot(
      normalizedLeaves,
      options,
    );
    const countMatches = !Number.isFinite(expectedTotal) || leafCount === expectedTotal;
    const rootMatches = expectedRoot
      ? constantTimeHexEqual(computedMerkleRoot, expectedRoot)
      : missingOrCorruptKeys.length === 0;
    const ok = missingOrCorruptKeys.length === 0 && countMatches && rootMatches;

    return {
      snapshotId: String(manifest.id ?? manifest.ID ?? ''),
      ok,
      computedMerkleRoot,
      expectedMerkleRoot: expectedRoot,
      verifiedLeaves: ok ? leafCount : Math.max(0, leafCount - missingOrCorruptKeys.length),
      missingOrCorruptKeys,
    };
  }

  /**
   * Computes incremental chunk deduplication savings from a manifest or leaf set.
   */
  calculateDedupSavings(manifestOrLeaves = {}, parentLeaves = null) {
    if (Array.isArray(manifestOrLeaves)) {
      const parentDigests = new Set(
        Array.isArray(parentLeaves)
          ? parentLeaves
              .map((p) => String(p?.sha256 ?? p?.SHA256 ?? '').trim().toLowerCase())
              .filter(Boolean)
          : [],
      );
      let logicalBytes = 0;
      let transferredBytes = 0;
      let newLeaves = 0;
      let reusedLeaves = 0;
      for (const lf of manifestOrLeaves) {
        const sz = Math.max(0, Number(lf?.sizeBytes ?? lf?.size_bytes ?? lf?.SizeBytes ?? 0) || 0);
        const sha = String(lf?.sha256 ?? lf?.SHA256 ?? '').trim().toLowerCase();
        const reused =
          Boolean(lf?.reusedFromParent ?? lf?.reused_from_parent ?? lf?.ReusedFromParent) ||
          (sha !== '' && parentDigests.has(sha));
        logicalBytes += sz;
        if (reused) {
          reusedLeaves += 1;
        } else {
          newLeaves += 1;
          transferredBytes += sz;
        }
      }
      const savedBytes = Math.max(0, logicalBytes - transferredBytes);
      const dedupRatio = logicalBytes > 0 ? savedBytes / logicalBytes : 0;
      return {
        totalLeaves: manifestOrLeaves.length,
        newLeaves,
        reusedLeaves,
        logicalBytes,
        transferredBytes,
        savedBytes,
        dedupRatio,
        dedupPercent: Math.round(dedupRatio * 1000) / 10,
      };
    }

    const m = manifestOrLeaves || {};
    const logicalBytes = Math.max(
      0,
      Number(m.logicalBytes ?? m.logical_bytes ?? m.LogicalBytes ?? 0) || 0,
    );
    const transferredBytes = Math.max(
      0,
      Number(m.transferredBytes ?? m.transferred_bytes ?? m.TransferredBytes ?? 0) || 0,
    );
    const totalLeaves = Math.max(
      0,
      Number(m.totalLeaves ?? m.total_leaves ?? m.TotalLeaves ?? 0) || 0,
    );
    const reusedLeaves = Math.max(
      0,
      Number(m.reusedLeaves ?? m.reused_leaves ?? m.ReusedLeaves ?? 0) || 0,
    );
    const newLeaves = Math.max(
      0,
      Number(m.newLeaves ?? m.new_leaves ?? m.NewLeaves ?? totalLeaves - reusedLeaves) || 0,
    );
    const savedBytes = Math.max(0, logicalBytes - transferredBytes);
    const dedupRatio = logicalBytes > 0 ? savedBytes / logicalBytes : 0;
    return {
      totalLeaves,
      newLeaves,
      reusedLeaves,
      logicalBytes,
      transferredBytes,
      savedBytes,
      dedupRatio,
      dedupPercent: Math.round(dedupRatio * 1000) / 10,
    };
  }

  /**
   * Evaluates a GFS (`hourly` / `daily` / `weekly` + `maxTotalSnapshots`) retention policy.
   */
  evaluateRetentionPolicy(snapshots = [], policy = {}) {
    const keepHourly = Math.max(0, Math.trunc(Number(policy.keepHourly ?? policy.keep_hourly ?? policy.KeepHourly ?? 0)));
    const keepDaily = Math.max(0, Math.trunc(Number(policy.keepDaily ?? policy.keep_daily ?? policy.KeepDaily ?? 0)));
    const keepWeekly = Math.max(0, Math.trunc(Number(policy.keepWeekly ?? policy.keep_weekly ?? policy.KeepWeekly ?? 0)));
    const maxTotal = Math.max(
      0,
      Math.trunc(Number(policy.maxTotalSnapshots ?? policy.max_total_snapshots ?? policy.MaxTotalSnapshots ?? 0)),
    );

    const parsed = (Array.isArray(snapshots) ? snapshots : [])
      .map((s, idx) => {
        const id = String(s.id ?? s.ID ?? `snap_${idx}`);
        const rawTs = s.createdAt ?? s.created_at ?? s.CreatedAt ?? 0;
        const ts = typeof rawTs === 'number' ? rawTs : Date.parse(String(rawTs)) || 0;
        const kind = String(s.kind ?? s.Kind ?? 'manual').toLowerCase();
        return { raw: s, id, ts, kind };
      })
      .sort((a, b) => (b.ts !== a.ts ? b.ts - a.ts : a.id.localeCompare(b.id)));

    const keptIds = new Set();
    const seenHours = new Set();
    const seenDays = new Set();
    const seenWeeks = new Set();

    // Always retain the newest snapshot so continuity never drops to zero snapshots
    if (parsed.length > 0) {
      keptIds.add(parsed[0].id);
    }

    for (const item of parsed) {
      const iso = new Date(item.ts).toISOString();
      const hourBucket = iso.slice(0, 13); // YYYY-MM-DDTHH
      const dayBucket = iso.slice(0, 10); // YYYY-MM-DD
      const weekBucket = isoWeekBucketUTC(item.ts);

      let retain = false;
      if (keepHourly > 0 && seenHours.size < keepHourly && !seenHours.has(hourBucket)) {
        seenHours.add(hourBucket);
        retain = true;
      }
      if (keepDaily > 0 && seenDays.size < keepDaily && !seenDays.has(dayBucket)) {
        seenDays.add(dayBucket);
        retain = true;
      }
      if (keepWeekly > 0 && seenWeeks.size < keepWeekly && !seenWeeks.has(weekBucket)) {
        seenWeeks.add(weekBucket);
        retain = true;
      }
      if (retain) {
        keptIds.add(item.id);
      }
    }

    const orderedKeep = [];
    const orderedPrune = [];
    for (const item of parsed) {
      if (keptIds.has(item.id) && (maxTotal === 0 || orderedKeep.length < maxTotal)) {
        orderedKeep.push(item);
      } else {
        orderedPrune.push(item);
      }
    }

    return {
      keepIds: orderedKeep.map((x) => x.id),
      pruneIds: orderedPrune.map((x) => x.id),
      kept: orderedKeep.map((x) => ({ ...x.raw })),
      pruned: orderedPrune.map((x) => ({ ...x.raw })),
    };
  }
}

const PROTECTED_OPERATIONAL_DOMAINS = Object.freeze([
  'comments',
  'users',
  'form_submissions',
  'analytics',
]);
const PROTECTED_OPERATIONAL_DOMAIN_SET = new Set(PROTECTED_OPERATIONAL_DOMAINS);

function canonicalizeStagingEntityValue(val) {
  if (val === undefined) return '';
  if (typeof val === 'string') return val;
  const sortRec = (v) => {
    if (Array.isArray(v)) return v.map(sortRec);
    if (v && typeof v === 'object') {
      const out = {};
      for (const k of Object.keys(v).sort()) {
        if (k === 'entityKey' || k === 'entity_key' || k === 'domain' || k === 'Domain') continue;
        out[k] = sortRec(v[k]);
      }
      return out;
    }
    return v;
  };
  return JSON.stringify(sortRec(val), null, 2);
}

function computeLineDiffHunks(beforeStr, afterStr) {
  const a = beforeStr === '' ? [] : String(beforeStr).split('\n');
  const b = afterStr === '' ? [] : String(afterStr).split('\n');
  const m = a.length;
  const n = b.length;
  const dp = Array.from({ length: m + 1 }, () => new Uint32Array(n + 1));
  for (let i = m - 1; i >= 0; i -= 1) {
    for (let j = n - 1; j >= 0; j -= 1) {
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
    }
  }
  const hunks = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      hunks.push({ op: 'equal', line: a[i] });
      i += 1;
      j += 1;
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      hunks.push({ op: 'delete', line: a[i] });
      i += 1;
    } else {
      hunks.push({ op: 'insert', line: b[j] });
      j += 1;
    }
  }
  while (i < m) {
    hunks.push({ op: 'delete', line: a[i] });
    i += 1;
  }
  while (j < n) {
    hunks.push({ op: 'insert', line: b[j] });
    j += 1;
  }
  return hunks;
}

function normalizeEntityMap(source) {
  const map = new Map();
  if (!source) return map;
  if (source instanceof Map) {
    for (const [k, v] of source.entries()) {
      map.set(String(k), v);
    }
    return map;
  }
  if (Array.isArray(source)) {
    for (const item of source) {
      if (!item || typeof item !== 'object') continue;
      const key = String(item.entityKey ?? item.entity_key ?? item.key ?? item.id ?? '').trim();
      if (key) map.set(key, item);
    }
    return map;
  }
  if (typeof source === 'object') {
    for (const [k, v] of Object.entries(source)) {
      map.set(String(k), v);
    }
  }
  return map;
}

function inferEntityDomainAndTitle(entityKey, rec) {
  const rawDomain =
    (rec && typeof rec === 'object' ? rec.domain ?? rec.Domain : '') ||
    (String(entityKey).includes(':') ? String(entityKey).split(':')[0] : 'content');
  const domain = String(rawDomain || 'content').trim().toLowerCase();
  const title =
    (rec && typeof rec === 'object' ? rec.title ?? rec.Title ?? rec.name ?? rec.Name : '') ||
    String(entityKey);
  const bodyVal =
    rec && typeof rec === 'object' && ('value' in rec || 'content' in rec || 'body' in rec)
      ? rec.value ?? rec.content ?? rec.body
      : rec;
  return {
    domain,
    title: String(title),
    serialized: canonicalizeStagingEntityValue(bodyVal),
  };
}

/**
 * V10 3-Way CoW Staging Structural Diff Engine & Selective Promotion Planner.
 */
export class AdminStagingDiffPlanner {
  static get protectedOperationalDomains() {
    return PROTECTED_OPERATIONAL_DOMAINS;
  }

  /**
   * Computes a 3-way structural diff (`base`, `staging`, `live`), flagging `conflict: true`
   * strictly when `staging != base && live != base && staging != live`.
   */
  diff({ base = {}, staging = {}, live = {}, envId = '', envSlug = '', preservedLiveCounts = {} } = {}) {
    const baseMap = normalizeEntityMap(base);
    const stagingMap = normalizeEntityMap(staging);
    const liveMap = normalizeEntityMap(live);

    const allKeys = new Set([...baseMap.keys(), ...stagingMap.keys(), ...liveMap.keys()]);
    const sortedKeys = Array.from(allKeys).sort();

    const changes = [];
    let addedCount = 0;
    let modifiedCount = 0;
    let deletedCount = 0;
    let conflictCount = 0;

    for (const key of sortedKeys) {
      const inBase = baseMap.has(key);
      const inStaging = stagingMap.has(key);
      const inLive = liveMap.has(key);

      const baseMeta = inBase ? inferEntityDomainAndTitle(key, baseMap.get(key)) : null;
      const stagingMeta = inStaging ? inferEntityDomainAndTitle(key, stagingMap.get(key)) : null;
      const liveMeta = inLive ? inferEntityDomainAndTitle(key, liveMap.get(key)) : null;

      const baseSer = inBase ? baseMeta.serialized : null;
      const stagingSer = inStaging ? stagingMeta.serialized : null;
      const liveSer = inLive ? liveMeta.serialized : null;

      // Staging untouched since base -> not a staged change
      if (stagingSer === baseSer) {
        continue;
      }

      let changeType = 'modified';
      if (!inBase && inStaging) {
        changeType = 'added';
        addedCount += 1;
      } else if (inBase && !inStaging) {
        changeType = 'deleted';
        deletedCount += 1;
      } else {
        modifiedCount += 1;
      }

      // True 3-way conflict: both Staging and Live diverged from Base to different states
      const conflict = stagingSer !== baseSer && liveSer !== baseSer && stagingSer !== liveSer;
      let conflictReason = '';
      if (conflict) {
        conflictCount += 1;
        if (!inLive && inStaging) {
          conflictReason = 'Modified in Staging while deleted in Live Production';
        } else if (inLive && !inStaging) {
          conflictReason = 'Deleted in Staging while modified in Live Production';
        } else {
          conflictReason = 'Concurrent divergent edits in both Staging and Live Production';
        }
      }

      const refMeta = stagingMeta || baseMeta || liveMeta;
      const beforeText = liveSer ?? baseSer ?? '';
      const afterText = stagingSer ?? '';

      changes.push({
        entityKey: key,
        domain: refMeta.domain,
        title: refMeta.title,
        changeType,
        conflict,
        conflictReason,
        hunks: computeLineDiffHunks(beforeText, afterText),
      });
    }

    return {
      envId: String(envId || ''),
      envSlug: String(envSlug || ''),
      changes,
      addedCount,
      modifiedCount,
      deletedCount,
      conflictCount,
      preservedLiveCounts: { ...preservedLiveCounts },
    };
  }

  /**
   * Builds a selective promotion execution plan guaranteeing live operational domains
   * (`comments`, `users`, `form_submissions`, `analytics`) are preserved.
   */
  buildPromotionPlan(
    diffReport = {},
    {
      entityKeys = [],
      allowOverwriteConflicts = false,
      preserveLiveOperationalData = true,
    } = {},
  ) {
    const allChanges = Array.isArray(diffReport.changes) ? diffReport.changes : [];
    const requestedSet =
      Array.isArray(entityKeys) && entityKeys.length > 0
        ? new Set(entityKeys.map((k) => String(k || '').trim()).filter(Boolean))
        : null;

    const promoteEntities = [];
    const skippedConflicts = [];
    const skippedOperationalKeys = [];

    for (const ch of allChanges) {
      const key = String(ch.entityKey ?? ch.EntityKey ?? '').trim();
      if (!key) continue;
      if (requestedSet && !requestedSet.has(key)) continue;

      const domain = String(ch.domain ?? ch.Domain ?? '').trim().toLowerCase();
      const keyPrefix = key.includes(':') ? key.split(':')[0].toLowerCase() : '';

      if (
        preserveLiveOperationalData &&
        (PROTECTED_OPERATIONAL_DOMAIN_SET.has(domain) ||
          PROTECTED_OPERATIONAL_DOMAIN_SET.has(keyPrefix))
      ) {
        skippedOperationalKeys.push(key);
        continue;
      }

      const isConflict = Boolean(ch.conflict ?? ch.Conflict);
      if (isConflict && !allowOverwriteConflicts) {
        skippedConflicts.push(key);
        continue;
      }

      promoteEntities.push({ ...ch });
    }

    const explicitConflictSelected =
      requestedSet !== null && skippedConflicts.length > 0 && !allowOverwriteConflicts;

    return {
      canPromote: !explicitConflictSelected && promoteEntities.length > 0,
      blockedByConflicts: explicitConflictSelected,
      requiresSafetyCheckpoint: true,
      preserveLiveOperationalData: Boolean(preserveLiveOperationalData),
      preservedOperationalDomains: preserveLiveOperationalData
        ? [...PROTECTED_OPERATIONAL_DOMAINS]
        : [],
      promoteKeys: promoteEntities.map((e) => String(e.entityKey ?? e.EntityKey)),
      promoteEntities,
      skippedConflicts,
      skippedOperationalKeys,
    };
  }
}

const DEFAULT_BYPASS_QUERY_PARAMS = new Set(['preview', 'rg_env', 'token']);
const SESSION_COOKIE_PATTERN = /(?:^|;\s*)(?:rawgo_|session|auth|wp_logged_in)/i;

/**
 * V10 Surrogate-Key Edge Cache Dependency Graph, Web-Cache-Deception Request Classifier,
 * and Latency/Hit-Ratio Telemetry Formatter.
 */
export class AdminEdgeCacheInspector {
  #routeToTags = new Map();
  #tagToRoutes = new Map();
  #adminPrefix;
  #bypassQueryParams;

  constructor({ adminPrefix = '/admin', bypassQueryParams = [] } = {}) {
    this.#adminPrefix = String(adminPrefix || '/admin').replace(/\/+$/, '') || '/admin';
    this.#bypassQueryParams = new Set([
      ...DEFAULT_BYPASS_QUERY_PARAMS,
      ...(Array.isArray(bypassQueryParams)
        ? bypassQueryParams.map((p) => String(p || '').trim().toLowerCase()).filter(Boolean)
        : []),
    ]);
  }

  recordRouteTags(routeKey, tags = []) {
    const cleanRoute = String(routeKey || '').trim();
    if (!cleanRoute) {
      throw new Error('recordRouteTags requires a non-empty routeKey');
    }
    const prevTags = this.#routeToTags.get(cleanRoute);
    if (prevTags) {
      for (const oldTag of prevTags) {
        const set = this.#tagToRoutes.get(oldTag);
        if (set) {
          set.delete(cleanRoute);
          if (set.size === 0) this.#tagToRoutes.delete(oldTag);
        }
      }
    }

    const cleanTags = new Set(
      (Array.isArray(tags) ? tags : [tags])
        .map((t) => String(t || '').trim())
        .filter(Boolean),
    );
    this.#routeToTags.set(cleanRoute, cleanTags);
    for (const tag of cleanTags) {
      let set = this.#tagToRoutes.get(tag);
      if (!set) {
        set = new Set();
        this.#tagToRoutes.set(tag, set);
      }
      set.add(cleanRoute);
    }
    return Array.from(cleanTags).sort();
  }

  affectedRoutesForTags(tags = []) {
    const queryTags = (Array.isArray(tags) ? tags : [tags])
      .map((t) => String(t || '').trim())
      .filter(Boolean);
    const affected = new Set();
    for (const tag of queryTags) {
      const routes = this.#tagToRoutes.get(tag);
      if (routes) {
        for (const r of routes) affected.add(r);
      }
    }
    return Array.from(affected).sort();
  }

  invalidateTags(tags = []) {
    const affectedRoutes = this.affectedRoutesForTags(tags);
    for (const route of affectedRoutes) {
      const boundTags = this.#routeToTags.get(route);
      if (boundTags) {
        for (const t of boundTags) {
          const rSet = this.#tagToRoutes.get(t);
          if (rSet) {
            rSet.delete(route);
            if (rSet.size === 0) this.#tagToRoutes.delete(t);
          }
        }
      }
      this.#routeToTags.delete(route);
    }
    return {
      invalidatedCount: affectedRoutes.length,
      affectedRoutes,
    };
  }

  purgeAll() {
    const count = this.#routeToTags.size;
    this.#routeToTags.clear();
    this.#tagToRoutes.clear();
    return count;
  }

  get cachedRouteCount() {
    return this.#routeToTags.size;
  }

  tagCounts() {
    const out = {};
    for (const [tag, routes] of this.#tagToRoutes.entries()) {
      out[tag] = routes.size;
    }
    return out;
  }

  static shouldBypassEdgeCache(req = {}, options = {}) {
    const method = String(req.method || 'GET').trim().toUpperCase();
    if (method !== 'GET' && method !== 'HEAD') {
      return { bypass: true, reason: 'UNSAFE_METHOD' };
    }

    if (Boolean(req.hasAuthHeader) || String(req.authorization || '').trim() !== '') {
      return { bypass: true, reason: 'AUTHORIZATION_HEADER' };
    }

    const rawCookie = String(req.cookie || '').trim();
    if (Boolean(req.hasSessionCookie) || (rawCookie !== '' && SESSION_COOKIE_PATTERN.test(rawCookie))) {
      return { bypass: true, reason: 'SESSION_COOKIE' };
    }

    const adminPrefix =
      String(options.adminPrefix || '/admin').replace(/\/+$/, '') || '/admin';
    let pathname = String(req.path || '/').trim() || '/';
    let rawQuery = String(req.query || '').trim();
    const qIdx = pathname.indexOf('?');
    if (qIdx >= 0) {
      if (!rawQuery) rawQuery = pathname.slice(qIdx + 1);
      pathname = pathname.slice(0, qIdx) || '/';
    }

    if (
      pathname === adminPrefix ||
      pathname.startsWith(`${adminPrefix}/`) ||
      pathname.startsWith('/dl/file/')
    ) {
      return { bypass: true, reason: 'PROTECTED_PATH' };
    }

    const bypassParams =
      options.bypassQueryParams instanceof Set
        ? options.bypassQueryParams
        : new Set([
            ...DEFAULT_BYPASS_QUERY_PARAMS,
            ...(Array.isArray(options.bypassQueryParams)
              ? options.bypassQueryParams.map((k) => String(k || '').toLowerCase())
              : []),
          ]);

    if (rawQuery) {
      const sp = new URLSearchParams(rawQuery.startsWith('?') ? rawQuery.slice(1) : rawQuery);
      for (const k of sp.keys()) {
        if (bypassParams.has(k.toLowerCase())) {
          return { bypass: true, reason: 'BYPASS_QUERY_PARAM' };
        }
      }
    } else if (req.query && typeof req.query === 'object' && !(req.query instanceof URLSearchParams)) {
      for (const k of Object.keys(req.query)) {
        if (bypassParams.has(k.toLowerCase()) && req.query[k] !== undefined && req.query[k] !== '') {
          return { bypass: true, reason: 'BYPASS_QUERY_PARAM' };
        }
      }
    }

    if (Boolean(req.hasSetCookie)) {
      return { bypass: true, reason: 'RESPONSE_SET_COOKIE' };
    }
    if (req.statusCode !== undefined && Number(req.statusCode) !== 200) {
      return { bypass: true, reason: 'NON_200_STATUS' };
    }

    return { bypass: false, reason: '' };
  }

  shouldBypassEdgeCache(req = {}) {
    return AdminEdgeCacheInspector.shouldBypassEdgeCache(req, {
      adminPrefix: this.#adminPrefix,
      bypassQueryParams: this.#bypassQueryParams,
    });
  }

  static formatLatencyMicros(micros) {
    const us = Math.max(0, Number(micros) || 0);
    if (us < 1000) {
      return `${Math.round(us)} µs`;
    }
    if (us < 1_000_000) {
      return `${(us / 1000).toFixed(2)} ms`;
    }
    return `${(us / 1_000_000).toFixed(2)} s`;
  }

  formatLatencyMicros(micros) {
    return AdminEdgeCacheInspector.formatLatencyMicros(micros);
  }

  formatTelemetry(stats = {}) {
    const hits = Math.max(0, Number(stats.hits ?? stats.Hits ?? 0) || 0);
    const staleHits = Math.max(0, Number(stats.staleHits ?? stats.stale_hits ?? stats.StaleHits ?? 0) || 0);
    const misses = Math.max(0, Number(stats.misses ?? stats.Misses ?? 0) || 0);
    const coalesced = Math.max(
      0,
      Number(stats.coalescedWaiters ?? stats.coalesced_waiters ?? stats.CoalescedWaiters ?? 0) || 0,
    );
    const totalServed = hits + staleHits;
    const totalLookups = totalServed + misses;
    const hitRatio =
      stats.hitRatio !== undefined || stats.HitRatio !== undefined
        ? Number(stats.hitRatio ?? stats.HitRatio) || 0
        : totalLookups > 0
          ? totalServed / totalLookups
          : 0;
    const normalizedRatio = hitRatio > 1 ? hitRatio / 100 : Math.max(0, Math.min(1, hitRatio));

    return {
      hitRatio: normalizedRatio,
      hitRatioLabel: `${(normalizedRatio * 100).toFixed(1)}%`,
      p50Label: AdminEdgeCacheInspector.formatLatencyMicros(
        stats.p50LatencyMicros ?? stats.p50_latency_micros ?? stats.P50LatencyMicros ?? 0,
      ),
      p95Label: AdminEdgeCacheInspector.formatLatencyMicros(
        stats.p95LatencyMicros ?? stats.p95_latency_micros ?? stats.P95LatencyMicros ?? 0,
      ),
      p99Label: AdminEdgeCacheInspector.formatLatencyMicros(
        stats.p99LatencyMicros ?? stats.p99_latency_micros ?? stats.P99LatencyMicros ?? 0,
      ),
      coalescedWaiters: coalesced,
      totalLookups,
    };
  }
}

// ============================================================================
// V11 Visual Content Modeling Studio, Safe Computed Formulas, WCAG Contrast
//     & Interactive Entity-Relationship Schema Graph Navigator
// ============================================================================

/**
 * Deterministic recursive-descent evaluator for ACF `computed` formulas.
 * Uses zero `eval` or `Function()` constructors; matches Go `EvaluateComputedFormula`.
 */
export function evaluateACFComputedFormula(formula, values = {}) {
  const src = String(formula ?? '').trim();
  if (!src) return '';
  if (src.length > 1024) {
    throw new Error('Computed formula exceeds 1024 character safety limit');
  }

  const tokens = [];
  let i = 0;
  while (i < src.length) {
    const ch = src[i];
    if (/\s/.test(ch)) {
      i += 1;
      continue;
    }
    if ('()+-*/,'.includes(ch)) {
      tokens.push({ type: 'sym', value: ch });
      i += 1;
      continue;
    }
    if (ch === '"' || ch === "'") {
      const quote = ch;
      i += 1;
      let buf = '';
      while (i < src.length && src[i] !== quote) {
        if (src[i] === '\\' && i + 1 < src.length) {
          i += 1;
        }
        buf += src[i];
        i += 1;
      }
      if (i >= src.length) {
        throw new Error('Unterminated string literal in computed formula');
      }
      i += 1;
      tokens.push({ type: 'str', value: buf });
      continue;
    }
    if (/[0-9.]/.test(ch)) {
      let numStr = '';
      while (i < src.length && /[0-9.]/.test(src[i])) {
        numStr += src[i];
        i += 1;
      }
      const n = Number(numStr);
      if (!Number.isFinite(n)) {
        throw new Error(`Invalid numeric literal: ${numStr}`);
      }
      tokens.push({ type: 'num', value: n });
      continue;
    }
    if (/[A-Za-z_$]/.test(ch)) {
      let id = '';
      while (i < src.length && /[A-Za-z0-9_$.]/.test(src[i])) {
        id += src[i];
        i += 1;
      }
      tokens.push({ type: 'ident', value: id });
      continue;
    }
    throw new Error(`Unexpected character "${ch}" in computed formula`);
  }

  let pos = 0;
  let depth = 0;
  const peek = () => tokens[pos] || null;
  const consume = () => tokens[pos++] || null;

  const toNum = (v) => {
    if (typeof v === 'number') return Number.isFinite(v) ? v : 0;
    if (typeof v === 'boolean') return v ? 1 : 0;
    if (v && typeof v === 'object' && 'amount_minor' in v) {
      return (Number(v.amount_minor) || 0) / 100;
    }
    const n = Number(v);
    return Number.isFinite(n) ? n : 0;
  };

  const resolveField = (path) => {
    const parts = String(path).split('.');
    let cur = values;
    for (const p of parts) {
      if (cur == null || typeof cur !== 'object') return '';
      cur = cur[p];
    }
    return cur === undefined || cur === null ? '' : cur;
  };

  function parseExpr() {
    depth += 1;
    if (depth > 32) throw new Error('Formula expression nesting exceeds safety depth');
    let left = parseTerm();
    while (peek()?.type === 'sym' && (peek().value === '+' || peek().value === '-')) {
      const op = consume().value;
      const right = parseTerm();
      if (op === '+' && (typeof left === 'string' || typeof right === 'string')) {
        const lNum = Number(left);
        const rNum = Number(right);
        if (left !== '' && right !== '' && Number.isFinite(lNum) && Number.isFinite(rNum) && typeof left !== 'string' && typeof right !== 'string') {
          left = lNum + rNum;
        } else if (typeof left === 'number' && right !== '' && Number.isFinite(rNum)) {
          left = left + rNum;
        } else if (typeof right === 'number' && left !== '' && Number.isFinite(lNum)) {
          left = lNum + right;
        } else {
          left = String(left ?? '') + String(right ?? '');
        }
      } else {
        left = op === '+' ? toNum(left) + toNum(right) : toNum(left) - toNum(right);
      }
    }
    depth -= 1;
    return left;
  }

  function parseTerm() {
    let left = parseFactor();
    while (peek()?.type === 'sym' && (peek().value === '*' || peek().value === '/')) {
      const op = consume().value;
      const right = parseFactor();
      const rn = toNum(right);
      left = op === '*' ? toNum(left) * rn : rn === 0 ? 0 : toNum(left) / rn;
    }
    return left;
  }

  function parseFactor() {
    const tok = peek();
    if (!tok) return 0;
    if (tok.type === 'sym' && (tok.value === '-' || tok.value === '+')) {
      consume();
      const v = toNum(parseFactor());
      return tok.value === '-' ? -v : v;
    }
    if (tok.type === 'sym' && tok.value === '(') {
      consume();
      const val = parseExpr();
      if (peek()?.type === 'sym' && peek().value === ')') consume();
      return val;
    }
    if (tok.type === 'num' || tok.type === 'str') {
      consume();
      return tok.value;
    }
    if (tok.type === 'ident') {
      consume();
      const name = tok.value;
      if (name === 'true') return true;
      if (name === 'false') return false;
      if (peek()?.type === 'sym' && peek().value === '(') {
        consume(); // '('
        const args = [];
        while (peek() && !(peek().type === 'sym' && peek().value === ')')) {
          args.push(parseExpr());
          if (peek()?.type === 'sym' && peek().value === ',') consume();
        }
        if (peek()?.type === 'sym' && peek().value === ')') consume();
        const fn = name.toLowerCase();
        switch (fn) {
          case 'round': {
            const val = toNum(args[0]);
            const dec = Math.max(0, Math.min(8, Math.trunc(toNum(args[1] ?? 0))));
            const factor = 10 ** dec;
            return Math.round(val * factor) / factor;
          }
          case 'min':
            return args.length ? Math.min(...args.map(toNum)) : 0;
          case 'max':
            return args.length ? Math.max(...args.map(toNum)) : 0;
          case 'coalesce': {
            for (const a of args) {
              if (a !== '' && a !== null && a !== undefined && a !== 0 && a !== false) return a;
            }
            return args[args.length - 1] ?? '';
          }
          case 'concat':
            return args.map((a) => String(a ?? '')).join('');
          case 'upper':
            return String(args[0] ?? '').toUpperCase();
          case 'lower':
            return String(args[0] ?? '').toLowerCase();
          case 'len':
            return Array.isArray(args[0]) ? args[0].length : String(args[0] ?? '').length;
          case 'if':
            return Boolean(args[0]) && args[0] !== '0' && args[0] !== 'false' ? (args[1] ?? '') : (args[2] ?? '');
          default:
            throw new Error(`Unsupported computed formula function: ${name}`);
        }
      }
      return resolveField(name);
    }
    throw new Error(`Unexpected token in computed formula`);
  }

  const out = parseExpr();
  if (typeof out === 'number') {
    return Number.isFinite(out) ? Math.round(out * 1e6) / 1e6 : 0;
  }
  return out;
}

/**
 * Computes WCAG 2.2 relative luminance contrast ratio (1.0 .. 21.0) between two hex colors.
 */
export function computeWCAGContrastRatio(foregroundHex, backgroundHex = '#ffffff') {
  const clamp01 = (v) => Math.max(0, Math.min(1, v));
  const parseColor = (raw) => {
    const s = String(raw || '').trim().toLowerCase();
    if (!s) return null;
    if (s.startsWith('#')) {
      let clean = s.slice(1);
      if (clean.length === 3 || clean.length === 4) {
        clean = clean[0] + clean[0] + clean[1] + clean[1] + clean[2] + clean[2];
      } else if (clean.length === 8) {
        clean = clean.slice(0, 6);
      }
      if (!/^[0-9a-f]{6}$/.test(clean)) return null;
      return [
        Number.parseInt(clean.slice(0, 2), 16) / 255,
        Number.parseInt(clean.slice(2, 4), 16) / 255,
        Number.parseInt(clean.slice(4, 6), 16) / 255,
      ];
    }
    if (/^[0-9a-f]{3}([0-9a-f]{3})?$/.test(s)) {
      return parseColor('#' + s);
    }
    const fnMatch = s.match(/^([a-z]+)\(([^)]+)\)$/);
    if (!fnMatch) return null;
    const [, fn, inner] = fnMatch;
    const toks = inner.split('/')[0].trim().split(/[\s,]+/).filter(Boolean);
    if (toks.length < 3) return null;
    if (fn === 'rgb' || fn === 'rgba') {
      const ch = toks.slice(0, 3).map((t) =>
        t.endsWith('%') ? clamp01(Number.parseFloat(t) / 100) : clamp01(Number.parseFloat(t) / 255)
      );
      return ch.some(Number.isNaN) ? null : ch;
    }
    if (fn === 'hsl' || fn === 'hsla') {
      const h = (((Number.parseFloat(toks[0]) % 360) + 360) % 360) / 360;
      const sat = clamp01(Number.parseFloat(toks[1]) / 100);
      const l = clamp01(Number.parseFloat(toks[2]) / 100);
      if ([h, sat, l].some(Number.isNaN)) return null;
      if (sat === 0) return [l, l, l];
      const q = l < 0.5 ? l * (1 + sat) : l + sat - l * sat;
      const p = 2 * l - q;
      const hue2rgb = (t) => {
        let tc = t;
        if (tc < 0) tc += 1;
        if (tc > 1) tc -= 1;
        if (tc < 1 / 6) return p + (q - p) * 6 * tc;
        if (tc < 1 / 2) return q;
        if (tc < 2 / 3) return p + (q - p) * (2 / 3 - tc) * 6;
        return p;
      };
      return [hue2rgb(h + 1 / 3), hue2rgb(h), hue2rgb(h - 1 / 3)];
    }
    if (fn === 'oklch' || fn === 'oklab') {
      const L = toks[0].endsWith('%') ? clamp01(Number.parseFloat(toks[0]) / 100) : clamp01(Number.parseFloat(toks[0]));
      let a = 0;
      let b = 0;
      if (fn === 'oklch') {
        const C = Math.max(0, toks[1].endsWith('%') ? Number.parseFloat(toks[1]) * 0.004 : Number.parseFloat(toks[1]));
        const hRad = (Number.parseFloat(toks[2]) * Math.PI) / 180;
        if ([L, C, hRad].some(Number.isNaN)) return null;
        a = C * Math.cos(hRad);
        b = C * Math.sin(hRad);
      } else {
        a = toks[1].endsWith('%') ? Number.parseFloat(toks[1]) * 0.004 : Number.parseFloat(toks[1]);
        b = toks[2].endsWith('%') ? Number.parseFloat(toks[2]) * 0.004 : Number.parseFloat(toks[2]);
        if ([L, a, b].some(Number.isNaN)) return null;
      }
      const l_ = L + 0.3963377774 * a + 0.2158037573 * b;
      const m_ = L - 0.1055613458 * a - 0.0638541728 * b;
      const s_ = L - 0.0894841775 * a - 1.2914855480 * b;
      const l3 = l_ ** 3;
      const m3 = m_ ** 3;
      const s3 = s_ ** 3;
      const toSrgb = (lin) => {
        const c = clamp01(lin);
        return c <= 0.0031308 ? 12.92 * c : 1.055 * c ** (1 / 2.4) - 0.055;
      };
      return [
        toSrgb(4.0767416621 * l3 - 3.3077115913 * m3 + 0.2309699292 * s3),
        toSrgb(-1.2684380046 * l3 + 2.6097574011 * m3 - 0.3413193965 * s3),
        toSrgb(-0.0041960863 * l3 - 0.7034186147 * m3 + 1.7076147010 * s3),
      ];
    }
    return null;
  };
  const fg = parseColor(foregroundHex);
  const bg = parseColor(backgroundHex);
  if (!fg || !bg) return 0;
  const lum = ([r, g, b]) => {
    const lin = (c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
    return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
  };
  const l1 = lum(fg);
  const l2 = lum(bg);
  const lighter = Math.max(l1, l2);
  const darker = Math.min(l1, l2);
  return Math.round(((lighter + 0.05) / (darker + 0.05)) * 100) / 100;
}

function slugifyFieldIdentifier(raw) {
  return String(raw || '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '');
}

/**
 * Headless / isomorphic state model for the V11 100% Visual Recursive Field Group & Meta Box Studio.
 * Supports arbitrary nesting (`sub_fields`, Flexible Content `layouts`, Relationship `pivot_sub_fields`),
 * bulk choices parsing, keyboard/drag reordering, 1-click field duplication, and cycle-safe `clone` checks.
 */
export class AdminFieldGroupStudioModel {
  #groupKey;
  #fields;
  #knownGroups;

  constructor({ groupKey = '', fields = [], knownGroups = {} } = {}) {
    this.#groupKey = String(groupKey || '').trim();
    this.#fields = structuredClone(Array.isArray(fields) ? fields : []);
    this.#knownGroups = structuredClone(knownGroups && typeof knownGroups === 'object' ? knownGroups : {});
  }

  get groupKey() {
    return this.#groupKey;
  }

  get fields() {
    return structuredClone(this.#fields);
  }

  toJSONString() {
    return JSON.stringify(this.#fields, null, 2);
  }

  static parseBulkChoices(text = '') {
    const out = [];
    for (const rawLine of String(text || '').split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line) continue;
      const parts = line.split(':').map((p) => p.trim());
      if (parts.length >= 3) {
        out.push({ value: parts[0], label: parts[1], tone: parts[2] });
      } else if (parts.length === 2) {
        out.push({ value: parts[0], label: parts[1] });
      } else {
        const slug = slugifyFieldIdentifier(parts[0]) || parts[0];
        out.push({ value: slug, label: parts[0] });
      }
    }
    return out;
  }

  #resolveList(parentPath = []) {
    if (!Array.isArray(parentPath) || parentPath.length === 0) {
      return this.#fields;
    }
    let curList = this.#fields;
    for (let i = 0; i < parentPath.length; i += 1) {
      const step = parentPath[i];
      if (typeof step === 'number') {
        const field = curList[step];
        if (!field) throw new Error(`Invalid field path index: ${step}`);
        const nextStep = parentPath[i + 1];
        if (nextStep && typeof nextStep === 'object' && nextStep.kind === 'layout') {
          field.layouts = Array.isArray(field.layouts) ? field.layouts : [];
          const lay = field.layouts[nextStep.index];
          if (!lay) throw new Error(`Invalid layout index: ${nextStep.index}`);
          lay.sub_fields = Array.isArray(lay.sub_fields) ? lay.sub_fields : [];
          curList = lay.sub_fields;
          i += 1;
        } else if (nextStep === 'pivot_sub_fields') {
          field.pivot_sub_fields = Array.isArray(field.pivot_sub_fields) ? field.pivot_sub_fields : [];
          curList = field.pivot_sub_fields;
          i += 1;
        } else {
          field.sub_fields = Array.isArray(field.sub_fields) ? field.sub_fields : [];
          curList = field.sub_fields;
        }
      }
    }
    return curList;
  }

  addField(spec = {}, parentPath = []) {
    const list = this.#resolveList(parentPath);
    const label = String(spec.label || 'New Field').trim();
    const name = slugifyFieldIdentifier(spec.name || label) || `field_${list.length + 1}`;
    const key = String(spec.key || `field_${name}`).trim();
    const normalized = {
      key,
      name,
      label,
      type: String(spec.type || 'text').trim().toLowerCase(),
      required: Boolean(spec.required),
      ...structuredClone(spec),
    };
    normalized.key = key;
    normalized.name = name;
    normalized.label = label;
    if (normalized.type === 'clone' && Array.isArray(normalized.clone_targets)) {
      this.#assertCloneCycleSafe(normalized.clone_targets);
    }
    list.push(normalized);
    return structuredClone(normalized);
  }

  updateField(index, patch = {}, parentPath = []) {
    const list = this.#resolveList(parentPath);
    if (index < 0 || index >= list.length) {
      throw new Error(`Field index out of bounds: ${index}`);
    }
    const next = { ...list[index], ...structuredClone(patch) };
    if (next.type === 'clone' && Array.isArray(next.clone_targets)) {
      this.#assertCloneCycleSafe(next.clone_targets);
    }
    list[index] = next;
    return structuredClone(next);
  }

  moveField(fromIndex, toIndex, parentPath = []) {
    const list = this.#resolveList(parentPath);
    if (
      fromIndex < 0 ||
      fromIndex >= list.length ||
      toIndex < 0 ||
      toIndex >= list.length ||
      fromIndex === toIndex
    ) {
      return false;
    }
    const [item] = list.splice(fromIndex, 1);
    list.splice(toIndex, 0, item);
    return true;
  }

  duplicateField(index, parentPath = []) {
    const list = this.#resolveList(parentPath);
    if (index < 0 || index >= list.length) {
      throw new Error(`Field index out of bounds: ${index}`);
    }
    const copy = structuredClone(list[index]);
    copy.name = `${copy.name}_copy`;
    copy.key = `${copy.key}_copy`;
    copy.label = `${copy.label} (Copy)`;
    list.splice(index + 1, 0, copy);
    return structuredClone(copy);
  }

  removeField(index, parentPath = []) {
    const list = this.#resolveList(parentPath);
    if (index < 0 || index >= list.length) return false;
    list.splice(index, 1);
    return true;
  }

  addLayout(fieldIndex, layoutSpec = {}, parentPath = []) {
    const list = this.#resolveList(parentPath);
    const field = list[fieldIndex];
    if (!field || field.type !== 'flexible_content') {
      throw new Error('Layouts can only be added to flexible_content fields');
    }
    field.layouts = Array.isArray(field.layouts) ? field.layouts : [];
    const label = String(layoutSpec.label || 'Section').trim();
    const name = slugifyFieldIdentifier(layoutSpec.name || label) || `layout_${field.layouts.length + 1}`;
    const lay = {
      name,
      label,
      display: String(layoutSpec.display || 'block'),
      icon: String(layoutSpec.icon || 'layers'),
      min: Math.max(0, Number(layoutSpec.min) || 0),
      max: Math.max(0, Number(layoutSpec.max) || 0),
      sub_fields: Array.isArray(layoutSpec.sub_fields) ? structuredClone(layoutSpec.sub_fields) : [],
    };
    field.layouts.push(lay);
    return structuredClone(lay);
  }

  filterFields(query = '') {
    const q = String(query || '').trim().toLowerCase();
    if (!q) return this.fields;
    return this.#fields
      .filter(
        (f) =>
          String(f.name || '').toLowerCase().includes(q) ||
          String(f.label || '').toLowerCase().includes(q) ||
          String(f.type || '').toLowerCase().includes(q),
      )
      .map((f) => structuredClone(f));
  }

  #assertCloneCycleSafe(targets = []) {
    const extractGroupRef = (raw) => String(raw || '').trim().split(':')[0];
    const visited = new Set();
    const dfs = (gk, stack) => {
      if (!gk) return;
      if (stack.has(gk)) {
        throw new Error(`Circular clone reference detected involving "${gk}"`);
      }
      if (visited.has(gk)) return;
      visited.add(gk);
      stack.add(gk);
      const refFields = gk === this.#groupKey ? this.#fields : this.#knownGroups[gk] || [];
      for (const f of refFields) {
        if (f?.type === 'clone' && Array.isArray(f.clone_targets)) {
          for (const ct of f.clone_targets) {
            dfs(extractGroupRef(ct), stack);
          }
        }
      }
      stack.delete(gk);
    };

    const rootStack = this.#groupKey ? new Set([this.#groupKey]) : new Set();
    for (const rawTarget of targets) {
      const refGroup = extractGroupRef(rawTarget);
      if (this.#groupKey && refGroup === this.#groupKey) {
        throw new Error(`Field group "${this.#groupKey}" cannot clone itself`);
      }
      dfs(refGroup, new Set(rootStack));
    }
  }
}

/**
 * Interactive navigator for the V11 Visual Entity-Relationship & Schema Graph.
 */
export class AdminSchemaGraphNavigator {
  #nodes = new Map();
  #edges = [];
  #prefix;

  constructor(graph = {}, { prefix = '/admin' } = {}) {
    this.#prefix = String(prefix || '/admin').replace(/\/+$/, '');
    for (const n of graph.nodes || []) {
      if (n && n.id) {
        this.#nodes.set(String(n.id), structuredClone(n));
      }
    }
    this.#edges = structuredClone(Array.isArray(graph.edges) ? graph.edges : []);
  }

  get nodeCount() {
    return this.#nodes.size;
  }

  get edgeCount() {
    return this.#edges.length;
  }

  getNode(nodeId) {
    const n = this.#nodes.get(String(nodeId || ''));
    return n ? structuredClone(n) : null;
  }

  searchNodes(query = '', kind = '') {
    const q = String(query || '').trim().toLowerCase();
    const k = String(kind || '').trim().toLowerCase();
    const out = [];
    for (const n of this.#nodes.values()) {
      if (k && String(n.kind || '').toLowerCase() !== k) continue;
      if (
        !q ||
        String(n.label || '').toLowerCase().includes(q) ||
        String(n.slug || '').toLowerCase().includes(q) ||
        String(n.id || '').toLowerCase().includes(q)
      ) {
        out.push(structuredClone(n));
      }
    }
    return out;
  }

  neighborhood(nodeId) {
    const id = String(nodeId || '');
    const center = this.getNode(id);
    if (!center) return { node: null, incoming: [], outgoing: [], neighborNodes: [] };
    const incoming = [];
    const outgoing = [];
    const neighborIds = new Set();
    for (const e of this.#edges) {
      if (e.from === id) {
        outgoing.push(structuredClone(e));
        neighborIds.add(e.to);
      }
      if (e.to === id) {
        incoming.push(structuredClone(e));
        neighborIds.add(e.from);
      }
    }
    const neighborNodes = [...neighborIds]
      .map((nid) => this.getNode(nid))
      .filter(Boolean);
    return { node: center, incoming, outgoing, neighborNodes };
  }

  quickActionsForNode(nodeId) {
    const n = this.getNode(nodeId);
    if (!n) return [];
    const actions = [];
    if (n.kind === 'content_type') {
      actions.push(
        {
          id: 'add_field_group',
          label: '+ Add Field Group to CPT',
          href: `${this.#prefix}/acf/field-groups?new=1&for_cpt=${encodeURIComponent(n.slug)}`,
        },
        {
          id: 'attach_taxonomy',
          label: '+ Attach Taxonomy',
          href: `${this.#prefix}/acf/taxonomies?for_cpt=${encodeURIComponent(n.slug)}`,
        },
        {
          id: 'inspect_types',
          label: 'Inspect Generated Go/OpenAPI Types',
          href: `${this.#prefix}/acf/tools`,
        },
      );
    } else if (n.kind === 'field_group') {
      actions.push({
        id: 'edit_field_group',
        label: 'Open in Visual Field Group Studio',
        href: `${this.#prefix}/acf/field-groups?edit=${encodeURIComponent(n.slug)}`,
      });
    }
    return actions;
  }
}

/**
 * Unified Multi-View Calendar Workspace Model (Month, Week Time-Grid, Day Gantt Resource Board, Agenda, Table).
 */
export class AdminCalendarWorkspaceModel {
  #view = 'week';
  #filters = { location: '', staff: '', service: '', resource: '', status: '' };
  #items = [];

  constructor({ view = 'week', items = [] } = {}) {
    this.setView(view);
    this.#items = Array.isArray(items) ? structuredClone(items) : [];
  }

  get view() {
    return this.#view;
  }

  get filters() {
    return { ...this.#filters };
  }

  setView(nextView) {
    const v = String(nextView || 'week').toLowerCase().trim();
    if (['month', 'week', 'day', 'agenda', 'table'].includes(v)) {
      this.#view = v;
    }
    return this.#view;
  }

  setFilter(key, value) {
    if (Object.hasOwn(this.#filters, key)) {
      this.#filters[key] = String(value || '').trim();
    }
    return this.filters;
  }

  filteredItems() {
    return this.#items.filter((it) => {
      if (this.#filters.location && it.location_id !== this.#filters.location) return false;
      if (
        this.#filters.staff &&
        !(Array.isArray(it.provider_ids) && it.provider_ids.includes(this.#filters.staff))
      ) {
        return false;
      }
      if (this.#filters.service && it.service_id !== this.#filters.service) return false;
      if (
        this.#filters.resource &&
        !(it.allocated_resources && it.allocated_resources[this.#filters.resource] > 0)
      ) {
        return false;
      }
      if (this.#filters.status && it.status !== this.#filters.status) return false;
      return true;
    });
  }

  upsertRealtimeItem(item) {
    if (!item || !item.id) return;
    const idx = this.#items.findIndex((x) => x.id === item.id);
    if (idx >= 0) {
      this.#items[idx] = structuredClone(item);
    } else {
      this.#items.push(structuredClone(item));
    }
  }
}

/**
 * Visual Weekly Availability Grid Model (shift toggles, Copy Monday -> Friday, date overrides & holidays).
 */
export class AdminAvailabilityGridModel {
  #weekly = {
    monday: [],
    tuesday: [],
    wednesday: [],
    thursday: [],
    friday: [],
    saturday: [],
    sunday: [],
  };
  #overrides = [];
  #holidays = new Set();

  constructor({ weekly = {}, overrides = [], holidays = [] } = {}) {
    for (const day of Object.keys(this.#weekly)) {
      if (Array.isArray(weekly[day])) {
        this.#weekly[day] = structuredClone(weekly[day]);
      }
    }
    if (Array.isArray(overrides)) {
      this.#overrides = structuredClone(overrides);
    }
    for (const h of Array.isArray(holidays) ? holidays : []) {
      if (h) this.#holidays.add(String(h));
    }
  }

  setDayShifts(day, shifts = []) {
    const key = String(day || '').toLowerCase().trim();
    if (!Object.hasOwn(this.#weekly, key)) return false;
    this.#weekly[key] = shifts.map((s) => ({
      start_clock: String(s.start_clock || '09:00'),
      end_clock: String(s.end_clock || '17:00'),
      location_id: s.location_id ? String(s.location_id) : undefined,
    }));
    return true;
  }

  copyMondayToWeekdays() {
    const mon = structuredClone(this.#weekly.monday);
    for (const d of ['tuesday', 'wednesday', 'thursday', 'friday']) {
      this.#weekly[d] = structuredClone(mon);
    }
    return this.snapshot();
  }

  addHoliday(dateYMD) {
    const d = String(dateYMD || '').trim();
    if (/^\d{4}-\d{2}-\d{2}$/.test(d)) {
      this.#holidays.add(d);
    }
  }

  snapshot() {
    return {
      weekly_shifts: structuredClone(this.#weekly),
      date_overrides: structuredClone(this.#overrides),
      holidays: [...this.#holidays].sort(),
    };
  }
}

export {
  BookingWizardState,
  VenueSeatSelectionModel,
  COMMON_IANA_TIMEZONES,
  detectVisitorTimeZone,
  searchTimeZones,
  coordinateZonedEvent,
  formatInstantInZone,
  computeCollisionLanes,
  describeRRULEHuman,
  bindSpatialRovingFocus,
  mountRawGoBookingWidgets,
} from '../booking/index.js';

