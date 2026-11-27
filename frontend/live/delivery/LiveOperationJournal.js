// resources/assets/js/live/delivery/LiveOperationJournal.js
'use strict';

import {
  LIVE_CLIENT_DELIVERY_STATE,
  createOperationId,
} from '../protocol/LiveProtocolClient.js';

const TERMINAL = new Set([
  LIVE_CLIENT_DELIVERY_STATE.ACKNOWLEDGED,
  LIVE_CLIENT_DELIVERY_STATE.REJECTED,
  LIVE_CLIENT_DELIVERY_STATE.SUPERSEDED,
  LIVE_CLIENT_DELIVERY_STATE.CANCELLED,
]);

/** Bounded client-side delivery journal used for reconnect reconciliation. */
export class LiveOperationJournal {
  constructor(options = {}) {
    this.maxEntries = integer(options.maxEntries, 512, 16);
    this.ttlMs = integer(options.ttlMs, 30 * 60_000, 1_000);
    this.storageKey = String(options.storageKey || 'rawnode.live.operations.v3');
    this.persist = options.persist !== false;
    this.records = new Map();
    this.stats = { admitted: 0, transitions: 0, restored: 0, evicted: 0, expired: 0 };
    this._restore();
  }

  admit(input = {}) {
    this.prune();
    const operationId = String(input.operationId || createOperationId('action'));
    const now = Date.now();
    const record = {
      operationId,
      actionId: operationId,
      componentId: input.componentId == null ? null : String(input.componentId),
      componentName: input.componentName == null ? null : String(input.componentName),
      action: input.action == null ? null : String(input.action),
      renderId: input.renderId == null ? null : String(input.renderId),
      sequence: Number(input.sequence || 0),
      state: LIVE_CLIENT_DELIVERY_STATE.NOT_ADMITTED,
      retryPolicy: input.retryPolicy || 'status-before-retry',
      safeOffline: input.safeOffline === true,
      createdAt: now,
      updatedAt: now,
      expiresAt: now + this.ttlMs,
      error: null,
    };
    this.records.set(operationId, record);
    this.stats.admitted++;
    this._enforceBound();
    this._save();
    return Object.freeze({ ...record });
  }

  transition(operationId, state, patch = {}) {
    const id = String(operationId || '');
    const record = this.records.get(id);
    if (!record) return null;
    record.state = String(state || record.state);
    record.updatedAt = Date.now();
    record.expiresAt = record.updatedAt + this.ttlMs;
    if (patch.error) record.error = safeError(patch.error);
    if (patch.revision != null) record.revision = Number(patch.revision);
    if (patch.responseSequence != null) record.responseSequence = Number(patch.responseSequence);
    this.records.delete(id);
    this.records.set(id, record);
    this.stats.transitions++;
    this._save();
    return Object.freeze({ ...record });
  }

  reconcileAck(ack = {}) {
    const id = String(ack.operationId || ack.actionId || '');
    if (!id) return null;
    const state = ack.deliveryState || mapStatus(ack.status, ack.error);
    return this.transition(id, state, { error: ack.error ? { code: ack.code, message: ack.error } : null });
  }

  complete(response = {}) {
    const id = String(response.operationId || response.actionId || '');
    return id ? this.transition(id, LIVE_CLIENT_DELIVERY_STATE.ACKNOWLEDGED, response) : null;
  }

  timeout(operationId) {
    // Timeout after a write is ambiguous. It is never automatically converted
    // back to queued because replay must retain the original operation identity.
    return this.transition(operationId, LIVE_CLIENT_DELIVERY_STATE.OUTCOME_UNKNOWN, {
      error: { code: 'LIVE_ACTION_TIMEOUT', message: 'Action outcome is unknown; status reconciliation is required.' },
    });
  }

  pending() {
    this.prune();
    return Array.from(this.records.values())
      .filter((record) => !TERMINAL.has(record.state))
      .map((record) => Object.freeze({ ...record }));
  }

  get(operationId) {
    const record = this.records.get(String(operationId || ''));
    return record ? Object.freeze({ ...record }) : null;
  }

  remove(operationId) {
    const removed = this.records.delete(String(operationId || ''));
    if (removed) this._save();
    return removed;
  }

  prune(now = Date.now()) {
    for (const [id, record] of this.records) {
      if (record.expiresAt > now) continue;
      this.records.delete(id);
      this.stats.expired++;
    }
    this._enforceBound();
    this._save();
  }

  snapshot() {
    return Object.freeze({
      entries: this.records.size,
      pending: this.pending().length,
      maxEntries: this.maxEntries,
      ttlMs: this.ttlMs,
      stats: Object.freeze({ ...this.stats }),
      records: Object.freeze(Array.from(this.records.values(), (record) => Object.freeze({ ...record }))),
    });
  }

  clear() {
    this.records.clear();
    this._save();
  }

  _restore() {
    if (!this.persist) return;
    try {
      const parsed = JSON.parse(sessionStorage.getItem(this.storageKey) || '[]');
      if (!Array.isArray(parsed)) return;
      for (const record of parsed.slice(-this.maxEntries)) {
        if (!record?.operationId || Number(record.expiresAt) <= Date.now()) continue;
        this.records.set(String(record.operationId), { ...record });
        this.stats.restored++;
      }
    } catch {}
  }

  _save() {
    if (!this.persist) return;
    try {
      sessionStorage.setItem(this.storageKey, JSON.stringify(Array.from(this.records.values()).slice(-this.maxEntries)));
    } catch {}
  }

  _enforceBound() {
    while (this.records.size > this.maxEntries) {
      const oldest = this.records.keys().next().value;
      if (oldest === undefined) break;
      this.records.delete(oldest);
      this.stats.evicted++;
    }
  }
}

function mapStatus(status, error) {
  if (error) return LIVE_CLIENT_DELIVERY_STATE.REJECTED;
  if (status === 'queued') return LIVE_CLIENT_DELIVERY_STATE.QUEUED;
  if (status === 'accepted') return LIVE_CLIENT_DELIVERY_STATE.ACCEPTED;
  if (status === 'acknowledged' || status === 'completed') return LIVE_CLIENT_DELIVERY_STATE.ACKNOWLEDGED;
  if (status === 'cancelled') return LIVE_CLIENT_DELIVERY_STATE.CANCELLED;
  return LIVE_CLIENT_DELIVERY_STATE.POSSIBLY_EXECUTED;
}

function safeError(error) {
  return {
    code: String(error.code || 'LIVE_CLIENT_ERROR'),
    message: String(error.message || error),
  };
}

function integer(value, fallback, minimum) {
  const number = Number(value);
  return Number.isSafeInteger(number) && number >= minimum ? number : fallback;
}

export default LiveOperationJournal;
