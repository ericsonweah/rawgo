'use strict';

import { HighlightAbortedError, WorkerHighlightError } from '../core/errors.js';
import { assertNotAborted, byteLength } from '../core/safe.js';

export class WorkerHighlighter {
  constructor(options = {}) {
    this.url = options.url || new URL('./highlighter.worker.js', import.meta.url);
    this.timeoutMs = Math.max(100, Number(options.timeoutMs) || 30_000);
    this.maxQueued = Math.max(1, Number(options.maxQueued) || 128);
    this.workerOptions = { type: 'module', name: 'rawnode-code-highlighter', ...(options.workerOptions || {}) };
    this.worker = options.worker || null;
    this.pending = new Map();
    this.sequence = 0;
    this.closed = false;
    this._boundWorker = null;
    this._workerListeners = null;
    this.stats = { submitted: 0, completed: 0, failed: 0, aborted: 0, timedOut: 0, rejected: 0, restarts: 0, bytes: 0 };
  }

  available() { return !this.closed && (this.worker || typeof Worker === 'function'); }

  ensureWorker() {
    if (this.closed) throw new WorkerHighlightError('Worker highlighter is closed.', { code: 'HIGHLIGHTER_WORKER_CLOSED' });
    if (!this.worker) {
      if (typeof Worker !== 'function') throw new WorkerHighlightError('Module workers are unavailable in this runtime.', { code: 'HIGHLIGHTER_WORKER_UNAVAILABLE' });
      this.worker = new Worker(this.url, this.workerOptions);
    }
    this.attachWorker(this.worker);
    return this.worker;
  }

  attachWorker(worker) {
    if (!worker || this._boundWorker === worker) return;
    this.detachWorker();
    const onMessage = (event) => this.receive(event.data);
    const onError = (event) => this.resetWorker(new WorkerHighlightError(event.message || 'Code-highlighter worker failed.', { cause: event.error }));
    const onMessageError = () => this.resetWorker(new WorkerHighlightError('Code-highlighter worker returned an unreadable message.'));
    worker.addEventListener?.('message', onMessage);
    worker.addEventListener?.('error', onError);
    worker.addEventListener?.('messageerror', onMessageError);
    this._boundWorker = worker;
    this._workerListeners = { onMessage, onError, onMessageError };
  }

  detachWorker() {
    if (!this._boundWorker || !this._workerListeners) { this._boundWorker = null; this._workerListeners = null; return; }
    const { onMessage, onError, onMessageError } = this._workerListeners;
    this._boundWorker.removeEventListener?.('message', onMessage);
    this._boundWorker.removeEventListener?.('error', onError);
    this._boundWorker.removeEventListener?.('messageerror', onMessageError);
    this._boundWorker = null;
    this._workerListeners = null;
  }

  highlight(source, language = 'rawpress', options = {}) {
    assertNotAborted(options.signal);
    if (this.pending.size >= (options.maxQueued || this.maxQueued)) {
      this.stats.rejected++;
      return Promise.reject(new WorkerHighlightError('Code-highlighter worker queue is full.', {
        code: 'HIGHLIGHTER_WORKER_QUEUE_FULL', details: { queued: this.pending.size, maxQueued: options.maxQueued || this.maxQueued },
      }));
    }
    const worker = this.ensureWorker();
    const id = `rnch-${Date.now().toString(36)}-${(++this.sequence).toString(36)}`;
    const text = String(source ?? '');
    const timeoutMs = Math.max(100, Number(options.timeoutMs) || this.timeoutMs);
    const serializable = serializeOptions(options);
    this.stats.submitted++;
    this.stats.bytes += byteLength(text);

    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        if (!this.pending.delete(id)) return;
        cleanup();
        this.stats.timedOut++;
        this.stats.failed++;
        const error = new WorkerHighlightError(`Code highlighting exceeded ${timeoutMs}ms.`, {
          code: 'HIGHLIGHTER_WORKER_TIMEOUT', details: { timeoutMs },
        });
        reject(error);
        if (options.restartOnTimeout !== false) this.resetWorker(new WorkerHighlightError(
          'Code-highlighter worker was restarted after a task timeout.',
          { code: 'HIGHLIGHTER_WORKER_RESTARTED', cause: error },
        ));
      }, timeoutMs);

      const onAbort = () => {
        if (!this.pending.delete(id)) return;
        cleanup();
        this.stats.aborted++;
        reject(options.signal?.reason instanceof Error ? options.signal.reason : new HighlightAbortedError());
        // When no other operation depends on this worker, terminating it is the
        // only reliable way to stop a synchronous tokenizer already in flight.
        if (options.terminateOnAbort !== false && this.pending.size === 0) this.disposeWorker();
      };
      const cleanup = () => {
        clearTimeout(timer);
        options.signal?.removeEventListener?.('abort', onAbort);
      };
      options.signal?.addEventListener?.('abort', onAbort, { once: true });
      this.pending.set(id, { resolve, reject, cleanup });

      try {
        worker.postMessage({ type: 'highlight', id, source: text, language, options: serializable });
      } catch (cause) {
        if (this.pending.delete(id)) cleanup();
        this.stats.failed++;
        reject(new WorkerHighlightError('Code-highlighter worker request could not be serialized.', {
          code: 'HIGHLIGHTER_WORKER_POST_FAILED', cause,
        }));
      }
    });
  }

  receive(message) {
    if (message?.type !== 'highlight:result') return;
    const pending = this.pending.get(message.id);
    if (!pending) return;
    this.pending.delete(message.id);
    pending.cleanup();
    if (message.ok) {
      this.stats.completed++;
      pending.resolve(message.result);
    } else {
      this.stats.failed++;
      pending.reject(rehydrateError(message.error));
    }
  }

  failAll(error) {
    const count = this.pending.size;
    for (const pending of this.pending.values()) {
      pending.cleanup();
      pending.reject(error);
    }
    this.stats.failed += count;
    this.pending.clear();
  }

  resetWorker(error) {
    this.failAll(error);
    this.disposeWorker();
    if (!this.closed) this.stats.restarts++;
  }

  disposeWorker() {
    const worker = this.worker;
    this.detachWorker();
    this.worker = null;
    try { worker?.terminate?.(); } catch {}
  }

  snapshot() {
    return Object.freeze({
      available: this.available(),
      active: !!this.worker,
      queued: this.pending.size,
      timeoutMs: this.timeoutMs,
      maxQueued: this.maxQueued,
      stats: Object.freeze({ ...this.stats }),
    });
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    this.failAll(new WorkerHighlightError('Worker highlighter closed.', { code: 'HIGHLIGHTER_WORKER_CLOSED' }));
    this.disposeWorker();
  }
}

function serializeOptions(options) {
  const serializable = { ...options };
  delete serializable.worker;
  delete serializable.signal;
  delete serializable.ssrVerifier;
  delete serializable.theme;
  if (serializable.highlightLines && typeof serializable.highlightLines !== 'string') {
    serializable.highlightLines = serializable.highlightLines.toString?.() || '';
  }
  if (serializable.lineStates && typeof serializable.lineStates === 'object') {
    serializable.lineStates = Object.fromEntries(Object.entries(serializable.lineStates).map(([key, value]) => [
      key,
      typeof value === 'string' ? value : value?.toString?.() || '',
    ]));
  }
  if (serializable.lineAnnotations instanceof Map) {
    serializable.lineAnnotations = Object.fromEntries(serializable.lineAnnotations);
  }
  return serializable;
}

function rehydrateError(value) {
  const error = new WorkerHighlightError(value?.message || 'Worker highlighting failed.', {
    code: value?.code || 'HIGHLIGHTER_WORKER_REMOTE_ERROR', details: value?.details,
  });
  error.name = value?.name || error.name;
  error.status = value?.status || error.status;
  return error;
}

let SHARED = null;
export function sharedWorkerHighlighter(options = {}) {
  if (!SHARED || SHARED.closed) SHARED = new WorkerHighlighter(options);
  return SHARED;
}
export default WorkerHighlighter;
