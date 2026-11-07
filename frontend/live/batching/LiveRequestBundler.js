'use strict';

import { assertPayloadBytes, boundedInteger, deferred, randomId, scheduleTask } from '../shared/safe.js';

export class LiveRequestBundler {
  constructor(options = {}) {
    this.sendBatch = options.sendBatch || null;
    this.sendOne = options.sendOne || null;
    this.supportsBatch = options.supportsBatch || (() => false);
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.maxActions = boundedInteger(options.maxActions, 64, 1, 10_000);
    this.maxBytes = boundedInteger(options.maxBytes, 256 * 1024, 1, 32 * 1024 * 1024);
    this.flushMode = options.flushMode || 'microtask';
    this.queue = [];
    this.byKey = new Map();
    this.cancelScheduled = null;
    this.flushing = null;
    this.sequence = 0;
    this.closed = false;
  }

  enqueue(operation = {}, options = {}) {
    if (this.closed) return Promise.reject(Object.assign(new Error('Request bundler is closed.'), { code: 'LIVE_BATCHER_CLOSED' }));
    const mode = options.mode || operation.mode || 'serial';
    const componentId = String(operation.componentId || operation.cid || 'global');
    const action = String(operation.action || 'action');
    const key = options.key || operation.key || `${componentId}:${action}`;
    const record = {
      id: operation.operationId || randomId('batch-op'),
      sequence: ++this.sequence,
      operation: { ...operation },
      options: { ...options, mode },
      key,
      deferred: deferred(),
      createdAt: Date.now(),
      settled: false,
    };
    record.operation.operationId ||= record.id;
    record.operation.sequence ||= record.sequence;

    if (mode === 'latest-only') {
      const previous = this.byKey.get(key);
      if (previous && !previous.settled) {
        previous.settled = true;
        previous.deferred.resolve({ status: 'superseded', operationId: previous.id, supersededBy: record.id });
        const index = this.queue.indexOf(previous);
        if (index !== -1) this.queue.splice(index, 1);
      }
      this.byKey.set(key, record);
    }

    if (mode === 'debounced') {
      const previous = this.byKey.get(key);
      if (previous && !previous.settled) {
        clearTimeout(previous.timer);
        previous.settled = true;
        previous.deferred.resolve({ status: 'superseded', operationId: previous.id, supersededBy: record.id });
        const index = this.queue.indexOf(previous);
        if (index !== -1) this.queue.splice(index, 1);
      }
      this.byKey.set(key, record);
      record.timer = setTimeout(() => { record.timer = null; this._admit(record); }, boundedInteger(options.debounceMs, 150, 0, 60_000));
    } else if (mode === 'throttled') {
      const previous = this.byKey.get(key);
      const interval = boundedInteger(options.throttleMs, 150, 0, 60_000);
      if (previous && Date.now() - previous.createdAt < interval) {
        record.settled = true;
        record.deferred.resolve({ status: 'throttled', operationId: record.id });
      } else { this.byKey.set(key, record); this._admit(record); }
    } else this._admit(record);

    return record.deferred.promise;
  }

  _admit(record) {
    if (record.settled) return;
    this.queue.push(record);
    if (this.queue.length >= this.maxActions) void this.flush();
    else this.schedule();
  }

  schedule() {
    if (this.cancelScheduled || this.flushing) return;
    this.cancelScheduled = scheduleTask(() => { this.cancelScheduled = null; void this.flush(); }, this.flushMode);
  }

  async flush(options = {}) {
    if (this.flushing) return await this.flushing;
    this.cancelScheduled?.(); this.cancelScheduled = null;
    const records = this.queue.splice(0, this.maxActions).filter((record) => !record.settled);
    if (!records.length) return [];
    for (const record of records) { clearTimeout(record.timer); if (this.byKey.get(record.key) === record) this.byKey.delete(record.key); }
    const payload = records.map((record) => record.operation);
    assertPayloadBytes(payload, this.maxBytes, 'Live action batch');
    const startedAt = now();
    this.flushing = (async () => {
      await this.lifecycle?.emit?.('batch:before', { size: records.length });
      try {
        let results;
        if (this.supportsBatch() && typeof this.sendBatch === 'function' && options.forceIndividual !== true) {
          const response = await this.sendBatch({ batchId: randomId('live-batch'), mode: options.mode || 'parallel-safe', operations: payload });
          results = normalizeResults(response, records);
        } else {
          results = [];
          for (const record of records) {
            try { results.push(await this.sendOne(record.operation, record.options)); }
            catch (error) { results.push({ error }); }
          }
        }
        for (let index = 0; index < records.length; index++) settle(records[index], results[index]);
        this.diagnostics?.inc?.('batch_flush_total');
        this.diagnostics?.inc?.('batch_operations_total', records.length);
        this.diagnostics?.time?.('batch_flush_duration_ms', now() - startedAt);
        await this.lifecycle?.emit?.('batch:after', { size: records.length, ok: true });
        return results;
      } catch (error) {
        for (const record of records) reject(record, error);
        this.diagnostics?.inc?.('batch_errors_total');
        await this.lifecycle?.emit?.('batch:after', { size: records.length, ok: false, error: error?.message || String(error) });
        throw error;
      } finally {
        this.flushing = null;
        if (this.queue.length) this.schedule();
      }
    })();
    return await this.flushing;
  }

  close(reason = 'batcher-closed') {
    if (this.closed) return;
    this.closed = true;
    this.cancelScheduled?.(); this.cancelScheduled = null;
    const error = Object.assign(new Error(reason), { code: 'LIVE_BATCHER_CLOSED' });
    for (const record of this.queue.splice(0)) reject(record, error);
    this.byKey.clear();
  }

  snapshot() { return { closed: this.closed, queued: this.queue.length, keys: this.byKey.size, flushing: !!this.flushing, sequence: this.sequence }; }
}

function settle(record, value) { if (record.settled) return; record.settled = true; record.deferred.resolve(value); }
function reject(record, error) { if (record.settled) return; record.settled = true; record.deferred.reject(error); }
function normalizeResults(response, records) {
  if (Array.isArray(response)) return response;
  if (Array.isArray(response?.results)) return response.results;
  const byId = new Map((response?.operations || []).map((entry) => [String(entry.operationId), entry]));
  return records.map((record) => byId.get(record.id) || { status: 'admitted', operationId: record.id });
}
function now() { return globalThis.performance?.now?.() ?? Date.now(); }

export default LiveRequestBundler;
