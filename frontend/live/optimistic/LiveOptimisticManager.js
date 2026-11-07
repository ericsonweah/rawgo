'use strict';

import { boundedInteger, randomId } from '../shared/safe.js';

export const LIVE_OPTIMISTIC_STATE = Object.freeze({
  PENDING: 'pending', ACKNOWLEDGED: 'acknowledged', COMMITTED: 'committed', ROLLED_BACK: 'rolledBack', CONFLICTED: 'conflicted', OUTCOME_UNKNOWN: 'outcomeUnknown',
});

export class LiveOptimisticManager {
  constructor(options = {}) {
    this.transactions = new Map();
    this.maxTransactions = boundedInteger(options.maxTransactions, 1_000, 1, 100_000);
    this.defaultTimeoutMs = boundedInteger(options.timeoutMs, 30_000, 0, 24 * 60 * 60_000);
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
  }

  async begin(options = {}) {
    if (this.transactions.size >= this.maxTransactions) throw Object.assign(new Error('Optimistic transaction limit exceeded.'), { code: 'LIVE_OPTIMISTIC_LIMIT' });
    const operationId = String(options.operationId || randomId('optimistic'));
    if (this.transactions.has(operationId)) return this.transactions.get(operationId);
    const transaction = {
      operationId,
      componentId: options.componentId || null,
      baseRevision: options.baseRevision ?? null,
      state: LIVE_OPTIMISTIC_STATE.PENDING,
      apply: options.apply,
      rollback: options.rollback || options.inverse,
      reconcile: options.reconcile || null,
      createdAt: Date.now(),
      updatedAt: Date.now(),
      result: null,
      error: null,
      timer: null,
    };
    if (typeof transaction.rollback !== 'function') throw Object.assign(new Error('Optimistic transactions require a rollback function.'), { code: 'LIVE_OPTIMISTIC_ROLLBACK_REQUIRED' });
    this.transactions.set(operationId, transaction);
    if (typeof transaction.apply === 'function') await transaction.apply(transaction);
    const timeoutMs = options.timeoutMs ?? this.defaultTimeoutMs;
    if (timeoutMs > 0) transaction.timer = setTimeout(() => this.unknown(operationId, 'timeout'), timeoutMs);
    await this.lifecycle?.emit?.('optimistic:began', publicRecord(transaction));
    this.diagnostics?.inc?.('optimistic_began_total');
    return transaction;
  }

  acknowledge(operationId, meta = {}) { return this.transition(operationId, LIVE_OPTIMISTIC_STATE.ACKNOWLEDGED, meta); }

  async commit(operationId, result = null) {
    const transaction = this.transactions.get(String(operationId));
    if (!transaction) return false;
    clearTimeout(transaction.timer);
    transaction.state = LIVE_OPTIMISTIC_STATE.COMMITTED;
    transaction.result = result;
    transaction.updatedAt = Date.now();
    if (typeof transaction.reconcile === 'function') await transaction.reconcile(result, transaction);
    this.transactions.delete(transaction.operationId);
    await this.lifecycle?.emit?.('optimistic:committed', publicRecord(transaction));
    this.diagnostics?.inc?.('optimistic_committed_total');
    return true;
  }

  async rollback(operationId, error = null) {
    const transaction = this.transactions.get(String(operationId));
    if (!transaction) return false;
    clearTimeout(transaction.timer);
    transaction.error = error;
    transaction.updatedAt = Date.now();
    await transaction.rollback(error, transaction);
    transaction.state = LIVE_OPTIMISTIC_STATE.ROLLED_BACK;
    this.transactions.delete(transaction.operationId);
    await this.lifecycle?.emit?.('optimistic:rolled-back', publicRecord(transaction));
    this.diagnostics?.inc?.('optimistic_rollback_total');
    return true;
  }

  conflict(operationId, error = null) { return this.transition(operationId, LIVE_OPTIMISTIC_STATE.CONFLICTED, { error }); }
  unknown(operationId, reason = null) { return this.transition(operationId, LIVE_OPTIMISTIC_STATE.OUTCOME_UNKNOWN, { error: reason }); }

  transition(operationId, state, meta = {}) {
    const transaction = this.transactions.get(String(operationId));
    if (!transaction) return false;
    transaction.state = state;
    transaction.updatedAt = Date.now();
    if (meta.error) transaction.error = meta.error;
    void this.lifecycle?.emit?.(`optimistic:${state}`, publicRecord(transaction));
    return true;
  }

  get(operationId) { return this.transactions.get(String(operationId)) || null; }
  snapshot() { return Array.from(this.transactions.values(), publicRecord); }
  async close() { for (const id of Array.from(this.transactions.keys())) await this.rollback(id, Object.assign(new Error('Optimistic manager closed.'), { code: 'LIVE_OPTIMISTIC_CLOSED' })).catch(() => {}); }
}

function publicRecord(record) { return { operationId: record.operationId, componentId: record.componentId, baseRevision: record.baseRevision, state: record.state, createdAt: record.createdAt, updatedAt: record.updatedAt, error: record.error?.message || record.error || null }; }
export default LiveOptimisticManager;
