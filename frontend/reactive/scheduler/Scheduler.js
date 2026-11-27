
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { byteLength, composeAbortSignals, createId, deferred, now, throwIfAborted } from '../internal/utils.js';

export const SchedulerLane = Object.freeze({
  IMMEDIATE: 'immediate', USER_BLOCKING: 'user-blocking', RENDER: 'render', NORMAL: 'normal', FRAME: 'frame', IDLE: 'idle', BACKGROUND: 'background',
});

const ORDER = [SchedulerLane.IMMEDIATE, SchedulerLane.USER_BLOCKING, SchedulerLane.RENDER, SchedulerLane.NORMAL, SchedulerLane.FRAME, SchedulerLane.IDLE, SchedulerLane.BACKGROUND];
const DEFAULTS = Object.freeze({
  budgetMs: 6, maxTasksPerSlice: 256, maxQueuedTasks: 20_000, maxQueuedBytes: 32 * 1024 * 1024,
  overflow: 'reject', agingMs: 100, idleTimeoutMs: 100,
});

export class SchedulerTask {
  constructor(scheduler, fn, options) {
    this.scheduler = scheduler;
    this.id = options.id || createId('task');
    this.key = options.key || null;
    this.owner = options.owner || null;
    this.owners = new Set(options.owner ? [options.owner] : []);
    this.callerSignals = new Map();
    this.hasUnscopedCaller = !options.owner && !options.signal;
    this.lane = ORDER.includes(options.lane) ? options.lane : SchedulerLane.NORMAL;
    this.fn = fn;
    this.controller = new AbortController();
    this.abortScope = composeAbortSignals([this.controller.signal]);
    this.signal = this.abortScope.signal;
    this.size = Math.max(1, Number(options.size) || byteLength(options.payload) || 1);
    this.createdAt = now();
    this.state = 'queued';
    this.deferred = deferred();
    this.promise = this.deferred.promise;
    this.promise.catch(() => {});
  }
  cancel(reason = new Error('Scheduled task cancelled.')) { return this.scheduler.cancel(this, reason); }
}

export class Scheduler extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 200, errorHandler: options.errorHandler });
    this.options = { ...DEFAULTS, ...options };
    for (const key of ['budgetMs', 'maxTasksPerSlice', 'maxQueuedTasks', 'maxQueuedBytes']) {
      if (!(typeof this.options[key] === 'number' && this.options[key] > 0)) throw new RangeError(`${key} must be greater than zero.`);
    }
    if (!['reject', 'throw', 'drop-oldest'].includes(this.options.overflow)) throw new TypeError('Unknown scheduler overflow policy.');
    this.queues = new Map(ORDER.map((lane) => [lane, new Map()]));
    this.keyed = new Map();
    this.ownerTasks = new Map();
    this.queuedTasks = 0;
    this.queuedBytes = 0;
    this.running = false;
    this.scheduled = false;
    this.closed = false;
    this._flushPromise = null;
    this._activeTask = null;
    this.stats = { scheduled: 0, executed: 0, cancelled: 0, rejected: 0, failed: 0, yielded: 0, maxDepth: 0 };
  }

  _addOwner(task, owner) {
    if (!owner) return;
    task.owners.add(owner);
    if (!task.owner) task.owner = owner;
    let set = this.ownerTasks.get(owner);
    if (!set) this.ownerTasks.set(owner, set = new Set());
    set.add(task);
  }

  _attachCallerSignal(task, signal, owner = null) {
    if (!signal || task.callerSignals.has(signal)) return;
    const onAbort = () => {
      task.callerSignals.delete(signal);
      if (owner) {
        task.owners.delete(owner);
        const set = this.ownerTasks.get(owner);
        set?.delete(task);
        if (!set?.size) this.ownerTasks.delete(owner);
      }
      if (!task.hasUnscopedCaller && task.owners.size === 0 && task.callerSignals.size === 0) {
        this.cancel(task, signal.reason);
      }
    };
    task.callerSignals.set(signal, onAbort);
    signal.addEventListener('abort', onAbort, { once: true });
  }

  schedule(fn, options = {}) {
    if (this.closed) throw new Error('Scheduler is closed.');
    if (typeof fn !== 'function') throw new TypeError('Scheduled task must be a function.');
    if (options.signal?.aborted) throw options.signal.reason || new Error('Task signal is already aborted.');
    if (options.key && this.keyed.has(options.key)) {
      const existing = this.keyed.get(options.key);
      if (!options.owner && !options.signal) existing.hasUnscopedCaller = true;
      this._addOwner(existing, options.owner);
      this._attachCallerSignal(existing, options.signal, options.owner);
      const requestedLane = ORDER.includes(options.lane) ? options.lane : SchedulerLane.NORMAL;
      if (existing.state === 'queued' && ORDER.indexOf(requestedLane) < ORDER.indexOf(existing.lane)) {
        this.queues.get(existing.lane)?.delete(existing.id);
        existing.lane = requestedLane;
        this.queues.get(requestedLane)?.set(existing.id, existing);
        if (requestedLane === SchedulerLane.IMMEDIATE && !this.running) void this.flush({ lanes: [SchedulerLane.IMMEDIATE] });
      }
      return existing;
    }
    if (options.id && (this.find(options.id) || this._activeTask?.id === options.id)) throw new Error(`Scheduler task id already exists: ${options.id}`);
    const task = new SchedulerTask(this, fn, options);
    if (!this._admit(task)) return task;
    this.queues.get(task.lane)?.set(task.id, task) || this.queues.get(SchedulerLane.NORMAL).set(task.id, task);
    if (task.key) this.keyed.set(task.key, task);
    this._addOwner(task, task.owner);
    this._attachCallerSignal(task, options.signal, task.owner);
    this.queuedTasks++; this.queuedBytes += task.size; this.stats.scheduled++;
    this.stats.maxDepth = Math.max(this.stats.maxDepth, this.queuedTasks);
    this.emit('scheduled', task);
    if (task.lane === SchedulerLane.IMMEDIATE && !this.running) void this.flush({ lanes: [SchedulerLane.IMMEDIATE] });
    else this._requestFlush();
    return task;
  }

  _admit(task) {
    const over = this.queuedTasks + 1 > this.options.maxQueuedTasks || this.queuedBytes + task.size > this.options.maxQueuedBytes;
    if (!over) return true;
    if (this.options.overflow === 'drop-oldest' && task.size <= this.options.maxQueuedBytes) {
      while (this.queuedTasks + 1 > this.options.maxQueuedTasks || this.queuedBytes + task.size > this.options.maxQueuedBytes) {
        const oldest = this._oldest();
        if (!oldest) break;
        this.cancel(oldest, new Error('Dropped by scheduler overflow policy.'));
      }
      if (this.queuedTasks + 1 <= this.options.maxQueuedTasks && this.queuedBytes + task.size <= this.options.maxQueuedBytes) return true;
    }
    this.stats.rejected++;
    task.state = 'rejected';
    task.deferred.reject(new Error('Scheduler queue capacity exceeded.'));
    task.abortScope.dispose();
    if (this.options.overflow === 'throw') throw new Error('Scheduler queue capacity exceeded.');
    return false;
  }

  _oldest() {
    let candidate = null;
    for (const queue of this.queues.values()) for (const task of queue.values()) if (!candidate || task.createdAt < candidate.createdAt) candidate = task;
    return candidate;
  }

  _requestFlush() {
    if (this.scheduled || this.running || this.closed) return;
    this.scheduled = true;
    queueMicrotask(() => { this.scheduled = false; void this.flush(); });
  }

  _take(lanes = ORDER) {
    if (lanes.includes(SchedulerLane.IMMEDIATE)) {
      const immQueue = this.queues.get(SchedulerLane.IMMEDIATE);
      const immIt = immQueue?.values().next();
      if (immIt && !immIt.done) { immQueue.delete(immIt.value.id); return immIt.value; }
    }
    if (this.options.agingMs > 0) {
      const currentNow = now();
      let agedQueue = null;
      let agedTask = null;
      for (const lane of lanes) {
        const queue = this.queues.get(lane);
        const it = queue?.values().next();
        if (it && !it.done) {
          const candidate = it.value;
          if (currentNow - candidate.createdAt >= this.options.agingMs) {
            if (!agedTask || candidate.createdAt < agedTask.createdAt) {
              agedTask = candidate;
              agedQueue = queue;
            }
          }
        }
      }
      if (agedTask && agedQueue) {
        agedQueue.delete(agedTask.id);
        return agedTask;
      }
    }
    for (const lane of lanes) {
      const queue = this.queues.get(lane);
      const iterator = queue?.values().next();
      if (iterator && !iterator.done) { queue.delete(iterator.value.id); return iterator.value; }
    }
    return null;
  }

  _removeAccounting(task) {
    this.queuedTasks = Math.max(0, this.queuedTasks - 1);
    this.queuedBytes = Math.max(0, this.queuedBytes - task.size);
  }

  _release(task) {
    if (task.key && this.keyed.get(task.key) === task) this.keyed.delete(task.key);
    for (const owner of task.owners) {
      const set = this.ownerTasks.get(owner); set?.delete(task); if (!set?.size) this.ownerTasks.delete(owner);
    }
    task.owners.clear();
    for (const [signal, onAbort] of task.callerSignals.entries()) {
      signal.removeEventListener('abort', onAbort);
    }
    task.callerSignals.clear();
    task.abortScope.dispose();
  }

  async flush({ lanes = ORDER, budgetMs = this.options.budgetMs, maxTasks = this.options.maxTasksPerSlice } = {}) {
    if (this.running) return this._flushPromise;
    if (this.closed) return;
    if (!(budgetMs > 0) || !(maxTasks > 0)) throw new RangeError('Flush budget and task limit must be greater than zero.');
    const completion = deferred();
    this._flushPromise = completion.promise;
    this.running = true;
    const started = now();
    let count = 0;
    try {
      while (!this.closed && count < maxTasks && now() - started < budgetMs) {
        const task = this._take(lanes);
        if (!task) break;
        this._removeAccounting(task);
        // _take removed this queued task, so account for it only once.
        task.state = 'running';
        if (task.signal?.aborted) { this.cancel(task, task.signal.reason); continue; }
        task.state = 'running';
        this._activeTask = task;
        try {
          throwIfAborted(task.signal);
          const result = await task.fn({ signal: task.signal, scheduler: this, task });
          if (task.state !== 'cancelled') {
            task.state = 'fulfilled'; task.deferred.resolve(result); this.stats.executed++; this.emit('executed', task, result);
          }
        } catch (error) {
          if (task.state !== 'cancelled') {
            task.state = 'rejected'; task.deferred.reject(error); this.stats.failed++; this.emit('taskError', error, task);
          }
        } finally {
          this._activeTask = null;
          this._release(task);
        }
        count++;
      }
    } finally {
      this.running = false;
      this._flushPromise = null;
      completion.resolve();
    }
    if (this.queuedTasks) { this.stats.yielded++; this._yield(); }
    else this.emit('idle', this.snapshot());
  }

  _yield() {
    const hasUrgent = [SchedulerLane.IMMEDIATE, SchedulerLane.USER_BLOCKING, SchedulerLane.RENDER, SchedulerLane.NORMAL]
      .some((lane) => this.queues.get(lane).size > 0);
    const isHidden = globalThis.document?.visibilityState === 'hidden';
    const hasFrame = this.queues.get(SchedulerLane.FRAME).size;
    const hasIdle = this.queues.get(SchedulerLane.IDLE).size || this.queues.get(SchedulerLane.BACKGROUND).size;
    if (!hasUrgent && !isHidden && hasFrame && typeof requestAnimationFrame === 'function') requestAnimationFrame(() => this._requestFlush());
    else if (!hasUrgent && !isHidden && hasIdle && typeof requestIdleCallback === 'function') requestIdleCallback(() => this._requestFlush(), { timeout: this.options.idleTimeoutMs });
    else setTimeout(() => this._requestFlush(), 0);
  }

  cancel(taskOrId, reason = new Error('Scheduled task cancelled.')) {
    const task = typeof taskOrId === 'object' ? taskOrId : this.find(taskOrId);
    if (!task || ['fulfilled', 'rejected', 'cancelled'].includes(task.state)) return false;
    this.queues.get(task.lane)?.delete(task.id);
    if (task.state === 'queued') this._removeAccounting(task);
    task.state = 'cancelled';
    task.controller.abort(reason);
    task.deferred.reject(reason);
    this._release(task);
    this.stats.cancelled++; this.emit('cancelled', task, reason); return true;
  }

  cancelOwner(owner, reason) {
    const tasks = [...(this.ownerTasks.get(owner) || [])];
    let cancelled = 0;
    for (const task of tasks) {
      task.owners.delete(owner);
      const set = this.ownerTasks.get(owner);
      set?.delete(task);
      if (!set?.size) this.ownerTasks.delete(owner);
      if (!task.hasUnscopedCaller && task.owners.size === 0) {
        if (this.cancel(task, reason)) cancelled++;
      }
    }
    return cancelled;
  }
  find(id) { for (const queue of this.queues.values()) if (queue.has(id)) return queue.get(id); return null; }

  async flushAll() { while ((this.queuedTasks || this.running) && !this.closed) await this.flush({ budgetMs: Infinity, maxTasks: Infinity }); }
  snapshot() { return { closed: this.closed, running: this.running, queuedTasks: this.queuedTasks, queuedBytes: this.queuedBytes, lanes: Object.fromEntries([...this.queues].map(([k, v]) => [k, v.size])), stats: { ...this.stats } }; }

  async close(reason = new Error('Scheduler closed.')) {
    if (this.closed) return;
    this.closed = true;
    if (this._activeTask) this.cancel(this._activeTask, reason);
    for (const queue of this.queues.values()) for (const task of [...queue.values()]) this.cancel(task, reason);
    this.queues.forEach((queue) => queue.clear());
    super.close();
  }
}

export default Scheduler;
