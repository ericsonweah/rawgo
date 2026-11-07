'use strict';

import { assertPayloadBytes, boundedInteger, cloneBounded, randomId } from '../shared/safe.js';

export const LIVE_OFFLINE_POLICY = Object.freeze({
  REJECT: 'reject', LOCAL_ONLY: 'local-only', QUEUE: 'queue', OPTIMISTIC: 'optimistic', OPTIMISTIC_AND_QUEUE: 'optimistic-and-queue',
});

const ALLOWED = new Set(Object.values(LIVE_OFFLINE_POLICY));

export class LiveOfflineCoordinator {
  constructor(options = {}) {
    this.storageKey = options.storageKey || 'rawnode.live.offline.v4';
    this.maxEntries = boundedInteger(options.maxEntries, 1_000, 1, 100_000);
    this.maxBytes = boundedInteger(options.maxBytes, 2 * 1024 * 1024, 1, 128 * 1024 * 1024);
    this.ttlMs = boundedInteger(options.ttlMs, 24 * 60 * 60_000, 1_000, 30 * 24 * 60 * 60_000);
    this.storage = options.storage || resolveStorage();
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.optimistic = options.optimistic || null;
    this.entries = new Map();
    this.online = globalThis.navigator?.onLine !== false;
    this.listeners = [];
    this.closed = false;
    this.load();
  }

  start() {
    if (globalThis.addEventListener) {
      const online = () => { this.online = true; void this.lifecycle?.emit?.('offline:online', { queued: this.entries.size }); };
      const offline = () => { this.online = false; void this.lifecycle?.emit?.('offline:offline', { queued: this.entries.size }); };
      addEventListener('online', online); addEventListener('offline', offline);
      this.listeners.push(['online', online], ['offline', offline]);
    }
    return this;
  }

  admit(operation = {}, options = {}) {
    const policy = normalizePolicy(options.policy || operation.offlinePolicy || LIVE_OFFLINE_POLICY.REJECT);
    if (this.online && options.force !== true) return { queued: false, policy, online: true };
    if (policy === LIVE_OFFLINE_POLICY.REJECT) throw Object.assign(new Error('This Live action is not available offline.'), { code: 'LIVE_OFFLINE_REJECTED' });
    if (policy === LIVE_OFFLINE_POLICY.LOCAL_ONLY || policy === LIVE_OFFLINE_POLICY.OPTIMISTIC) return { queued: false, local: true, policy };
    if (operation.idempotent !== true && options.idempotent !== true) {
      throw Object.assign(new Error('Offline replay requires an explicitly idempotent action.'), { code: 'LIVE_OFFLINE_IDEMPOTENCY_REQUIRED' });
    }
    if (this.entries.size >= this.maxEntries) this.prune({ forceOldest: true });
    const now = Date.now();
    const record = cloneBounded({
      operationId: operation.operationId || randomId('offline-op'),
      componentId: operation.componentId || operation.cid || null,
      componentName: operation.componentName || operation.name || null,
      action: operation.action || null,
      params: operation.params || [],
      payload: operation.payload || null,
      baseRevision: operation.baseRevision ?? operation.rev ?? null,
      createdAt: now,
      expiresAt: now + boundedInteger(options.ttlMs, this.ttlMs, 1_000, 30 * 24 * 60 * 60_000),
      policy,
      idempotent: true,
      state: 'queued',
      attempts: 0,
    }, { maxDepth: 24, maxKeys: 5_000, maxBytes: this.maxBytes });
    this.entries.set(record.operationId, record);
    this.persist();
    this.diagnostics?.inc?.('offline_queued_total');
    void this.lifecycle?.emit?.('offline:queued', record);
    return { queued: true, policy, record };
  }

  async reconcile(options = {}) {
    if (!this.online || this.closed) return { replayed: 0, retained: this.entries.size, offline: !this.online };
    const status = options.status;
    const replay = options.replay;
    if (typeof status !== 'function' || typeof replay !== 'function') throw new TypeError('Offline reconciliation requires status() and replay() callbacks.');
    this.prune();
    let replayed = 0;
    const results = [];
    for (const record of Array.from(this.entries.values()).sort((a, b) => a.createdAt - b.createdAt)) {
      let current = null;
      try { current = await status(record.operationId, record); } catch {}
      if (current?.state === 'acknowledged' || current?.state === 'committed') {
        this.entries.delete(record.operationId);
        await this.optimistic?.commit?.(record.operationId, current.result);
        results.push({ operationId: record.operationId, state: current.state, replayed: false });
        continue;
      }
      if (current?.state === 'serverRejected' || current?.state === 'rejected') {
        this.entries.delete(record.operationId);
        await this.optimistic?.rollback?.(record.operationId, current.error);
        results.push({ operationId: record.operationId, state: current.state, replayed: false });
        continue;
      }
      record.attempts++;
      record.state = 'replaying';
      try {
        const result = await replay(record);
        replayed++;
        record.state = 'outcomeUnknown';
        results.push({ operationId: record.operationId, state: record.state, replayed: true, result });
      } catch (error) {
        record.state = error?.delivery === 'notAdmitted' ? 'queued' : 'outcomeUnknown';
        record.error = { code: error?.code || null, message: error?.message || String(error) };
        results.push({ operationId: record.operationId, state: record.state, replayed: false, error: record.error });
      }
    }
    this.persist();
    this.diagnostics?.inc?.('offline_replayed_total', replayed);
    void this.lifecycle?.emit?.('offline:reconciled', { replayed, retained: this.entries.size });
    return { replayed, retained: this.entries.size, results };
  }

  remove(operationId) { const removed = this.entries.delete(String(operationId)); if (removed) this.persist(); return removed; }

  prune(options = {}) {
    const now = Date.now();
    let removed = 0;
    for (const [id, record] of this.entries) {
      if (record.expiresAt <= now) { this.entries.delete(id); removed++; void this.optimistic?.rollback?.(id, Object.assign(new Error('Offline action expired.'), { code: 'LIVE_OFFLINE_EXPIRED' })); }
    }
    if (options.forceOldest && this.entries.size >= this.maxEntries) {
      const first = Array.from(this.entries.values()).sort((a, b) => a.createdAt - b.createdAt)[0];
      if (first) { this.entries.delete(first.operationId); removed++; }
    }
    if (removed) this.persist();
    return removed;
  }

  load() {
    try {
      const raw = this.storage?.getItem?.(this.storageKey);
      if (!raw) return;
      const decoded = JSON.parse(raw);
      for (const record of Array.isArray(decoded?.entries) ? decoded.entries : []) {
        if (record?.operationId) this.entries.set(String(record.operationId), record);
      }
      this.prune();
    } catch { this.entries.clear(); }
  }

  persist() {
    try {
      const value = JSON.stringify({ version: 1, entries: Array.from(this.entries.values()) });
      assertPayloadBytes(value, this.maxBytes, 'offline journal');
      this.storage?.setItem?.(this.storageKey, value);
    } catch (error) {
      this.diagnostics?.record?.('offline:persist:error', { error: error?.message || String(error) });
    }
  }

  snapshot() { return { online: this.online, storageKey: this.storageKey, entries: Array.from(this.entries.values()).map((record) => ({ ...record, payload: record.payload ? '[stored]' : null })) }; }

  close() {
    this.closed = true;
    for (const [event, listener] of this.listeners.splice(0)) globalThis.removeEventListener?.(event, listener);
    this.persist();
  }
}

function normalizePolicy(value) { const policy = String(value || LIVE_OFFLINE_POLICY.REJECT); if (!ALLOWED.has(policy)) throw Object.assign(new Error(`Invalid offline policy: ${policy}`), { code: 'LIVE_OFFLINE_POLICY_INVALID' }); return policy; }
function resolveStorage() { try { return globalThis.localStorage || null; } catch { return null; } }
export default LiveOfflineCoordinator;
