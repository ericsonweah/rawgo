
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { deferred } from '../internal/utils.js';
import { LiveConnection } from './LiveConnection.js';
import { LivePatchCoordinator } from './LivePatchCoordinator.js';
import { LiveStateRecovery } from './LiveStateRecovery.js';

export class LiveRuntime extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 500, errorHandler: options.onError }); this.runtime = options.runtime || null; this.connection = options.connection || new LiveConnection(options); this.patches = options.patches || new LivePatchCoordinator({ security: this.runtime?.security || options.security, ...options }); this.recovery = options.recovery || new LiveStateRecovery(options); this.components = new Map(); this._maxGenerations = new Map(); this.ignoredPatches = []; this.rooms = new Set(); this.started = false; this.closePromise = null;
    this.closeTimeoutMs = Number.isFinite(Number(options.closeTimeoutMs)) && Number(options.closeTimeoutMs) > 0 ? Number(options.closeTimeoutMs) : 2000;
    this.connectionDisposers = [this.connection.on('patch', (payload, packet) => void this._patch(payload, packet)), this.connection.on('packet', (packet) => { if (!this.closed) this.emit('packet', packet); }), this.connection.on('open', () => { void this._recover().catch((error) => { if (!this.closed) this.emit('liveError', error); }); })]; this.runtime && (this.runtime.live = this); this.runtime?.provide?.('live', this);
  }
  async start() { if (this.closed) throw new Error('Live runtime is closed.'); if (this.started) return this; this.started = true; await this.recovery.restore(); if (this.closed) throw new Error('Live runtime is closed.'); await this.connection.connect(); if (this.closed) throw new Error('Live runtime is closed.'); return this; }
  register(id, component, options = {}) {
    if (this.closed) throw new Error('Live runtime is closed.');
    const key = String(id);
    const generation = (this._maxGenerations.get(key) || 0) + 1;
    this._maxGenerations.set(key, generation);
    this.patches.generations?.set?.(key, generation);
    this.components.set(key, { component, generation, options });
    return () => {
      const current = this.components.get(key);
      if (current && current.generation === generation) {
        this.components.delete(key);
        this.patches.generations?.set?.(key, generation + 1);
      }
    };
  }
  async action(id, action, params = [], options = {}) {
    if (this.closed) throw new Error('Live runtime is closed.');
    const key = String(id);
    const record = this.components.get(key);
    const sentGeneration = record?.generation;
    const response = await this.connection.action(key, action, params, { ...options, generation: sentGeneration, state: options.state ?? record?.component?.state });
    if (sentGeneration != null) {
      const current = this.components.get(key);
      if (!current || current.generation !== sentGeneration || current.component?.status === 'closed' || current.component?.status === 'unmounting') {
        const ignored = { applied: false, reason: 'stale-action-response', componentId: key, generation: sentGeneration };
        this.ignoredPatches.push(ignored);
        if (!this.closed) this.emit('actionIgnored', ignored, response);
      }
    }
    return response;
  }
  async join(room, metadata = {}) { if (this.closed) throw new Error('Live runtime is closed.'); await this.connection.join(room, metadata); if (this.closed) throw new Error('Live runtime is closed.'); this.rooms.add(room); await this.recovery.save({ rooms: [...this.rooms] }); }
  async leave(room) { if (this.closed) throw new Error('Live runtime is closed.'); await this.connection.leave(room); if (this.closed) throw new Error('Live runtime is closed.'); this.rooms.delete(room); await this.recovery.save({ rooms: [...this.rooms] }); }
  async _patch(payload, packet) {
    if (this.closed) return { applied: false, reason: 'runtime-closed' };
    const id = packet?.componentId || payload?.componentId || null;
    if (id != null) {
      const key = String(id);
      const record = this.components.get(key);
      if ((this._maxGenerations.has(key) && !record) || record?.component?.status === 'closed' || record?.component?.status === 'unmounting') {
        const ignored = { applied: false, reason: 'component-disposed', componentId: key };
        this.ignoredPatches.push(ignored);
        if (!this.closed) this.emit('patchIgnored', ignored, packet);
        return ignored;
      }
    }
    try {
      const result = await this.patches.apply({ ...packet, payload });
      if (result && result.applied === false) {
        this.ignoredPatches.push(result);
        if (!this.closed) this.emit('patchIgnored', result, packet);
        return result;
      }
      if (!this.closed) this.emit('patched', result, packet);
      return result;
    } catch (error) {
      if (!this.closed) this.emit('liveError', error, packet);
      return { applied: false, reason: 'patch-error', error };
    }
  }
  async _recover() {
    if (this.closed) return;
    for (const room of this.recovery.state.rooms || []) {
      try { await this.connection.join(room); if (!this.closed) this.rooms.add(room); } catch {}
      if (this.closed) return;
    }
    if (!this.closed) this.connection.send('recovery_sync', { token: this.recovery.state.token, components: [...this.components.keys()] });
  }
  snapshot() { return { started: this.started, components: this.components.size, ignoredPatches: this.ignoredPatches.length, rooms: [...this.rooms], connection: this.connection.snapshot() }; }
  close() {
    if (this.closePromise) return this.closePromise;
    const pending = deferred(); this.closePromise = pending.promise; this.closed = true; this.started = false;
    void this._close().then(pending.resolve, pending.reject);
    return this.closePromise;
  }
  async _close() {
    const snapshot = { rooms: [...this.rooms], components: Object.fromEntries([...this.components].map(([id, value]) => [id, { generation: value.generation }])) };
    const errors = [];
    try {
      // Neither persistence nor an injected transport may prevent the other cleanup.
      const results = await Promise.allSettled([
        this._closeOperation('recovery save', () => this.recovery.save(snapshot)),
        this._closeOperation('connection close', () => this.connection.close()),
      ]);
      for (const result of results) if (result.status === 'rejected') errors.push(result.reason);
    } finally {
      for (const dispose of this.connectionDisposers.splice(0)) { try { if (typeof dispose === 'function') dispose(); } catch (error) { errors.push(error); } }
      this.components.clear(); this.rooms.clear(); super.close();
    }
    if (errors.length === 1) throw errors[0];
    if (errors.length) throw new AggregateError(errors, 'Live runtime cleanup failed.');
  }
  async _closeOperation(operation, callback) {
    let timer;
    try {
      return await Promise.race([
        Promise.resolve().then(callback),
        new Promise((_, reject) => { timer = setTimeout(() => reject(Object.assign(new Error(`Live ${operation} timed out after ${this.closeTimeoutMs}ms.`), { code: 'LIVE_CLOSE_TIMEOUT', operation })), this.closeTimeoutMs); }),
      ]);
    } finally { clearTimeout(timer); }
  }
}
export function createLiveRuntime(options) { return new LiveRuntime(options); }
