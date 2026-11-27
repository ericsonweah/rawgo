
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { deferred } from '../internal/utils.js';
import { createLiveEnvelope, decodeLiveEnvelope, encodeLiveEnvelope } from './LiveProtocol.js';
import { LiveActionQueue } from './LiveActionQueue.js';

export class LiveConnection extends EventBus {
  constructor(urlOrOptions = {}, options = {}) {
    if (typeof urlOrOptions === 'string' || urlOrOptions instanceof URL) options = { ...options, url: String(urlOrOptions) }; else options = { ...urlOrOptions };
    super({ maxListeners: options.maxListeners || 500, errorHandler: options.onError });
    this.url = options.url || null; this.protocols = options.protocols; this.WebSocket = options.WebSocket || globalThis.WebSocket; this.protocolVersion = options.protocolVersion || 2;
    this.maxPacketBytes = Number(options.maxPacketBytes) || 512 * 1024; this.actionTimeoutMs = Number(options.actionTimeoutMs) || 15_000;
    this.reconnect = { enabled: options.reconnect !== false, maxAttempts: Number(options.maxReconnectAttempts) || Infinity, baseDelayMs: Number(options.reconnectDelayMs) || 250, maxDelayMs: Number(options.maxReconnectDelayMs) || 10_000, jitter: options.reconnectJitter ?? 0.2 };
    this.heartbeat = { enabled: options.heartbeat !== false, intervalMs: Number(options.heartbeatIntervalMs) || 25_000, timeoutMs: Number(options.heartbeatTimeoutMs) || 75_000 };
    this.ackResult = options.ackResult || (options.enterprise === true ? 'payload' : 'envelope');
    this.queue = new LiveActionQueue(options.queue); this.socket = null; this.state = 'idle'; this.closed = false; this.attempt = 0; this.pendingAcks = new Map(); this.sequences = new Map(); this.lastSeenAt = 0; this.heartbeatTimer = null; this.reconnectTimer = null; this.connectPromise = null; this.connectPending = null; this.closePromise = null; this.socketCleanup = null;
  }
  connect() {
    if (this.closed) return Promise.reject(new Error('Live connection is closed.')); if (this.state === 'open') return Promise.resolve(this); if (this.connectPromise) return this.connectPromise; if (!this.WebSocket) return Promise.reject(new Error('WebSocket is not available.'));
    const pending = deferred(); this.connectPromise = pending.promise; this.connectPending = pending; this.state = 'connecting';
    let socket;
    try { socket = new this.WebSocket(this.url, this.protocols); } catch (error) { if (this.connectPending === pending) { this.connectPromise = null; this.connectPending = null; } if (!this.closed) this.state = 'disconnected'; pending.reject(error); return pending.promise; }
    if (this.closed || this.connectPending !== pending) {
      try { if (socket.readyState < 2) socket.close(1000, 'closed'); } catch {}
      return pending.promise;
    }
    this.socket = socket;
    let ended = false;
    const current = () => !ended && this.socket === socket;
    const listeners = {
      open: () => {
        if (!current() || this.closed || this.state !== 'connecting') return;
        this.state = 'open'; this.attempt = 0; this.lastSeenAt = Date.now(); this.connectPromise = null; this.connectPending = null;
        pending.resolve(this); this._startHeartbeat(); this._flushQueue(); if (!this.closed) this.emit('open', this);
      },
      message: (event) => { if (current() && !this.closed) this._receive(event.data); },
      error: (event) => { if (current() && !this.closed) this.emit('connectionError', event.error || event); },
      close: (event) => {
        if (!current()) return;
        cleanup(); this._stopHeartbeat(); this.state = this.closed ? 'closed' : 'disconnected'; this.connectPromise = null; this.connectPending = null;
        pending.reject(new Error(`Live connection closed before opening${event?.code ? ` (${event.code})` : ''}.`));
        this.emit('close', event); if (!this.closed && this.reconnect.enabled) this._scheduleReconnect();
      },
    };
    const cleanup = () => {
      ended = true;
      for (const [type, listener] of Object.entries(listeners)) socket.removeEventListener?.(type, listener);
      if (this.socketCleanup === cleanup) this.socketCleanup = null;
    };
    this.socketCleanup = cleanup;
    for (const [type, listener] of Object.entries(listeners)) socket.addEventListener?.(type, listener);
    return pending.promise;
  }
  send(type, payload = null, options = {}) { const envelope = typeof type === 'object' ? type : createLiveEnvelope(type, payload, { version: this.protocolVersion, componentId: options.componentId, generation: options.generation, sequence: options.sequence, ackId: options.ackId, traceId: options.traceId, maxBytes: this.maxPacketBytes }); return this.sendEnvelope(envelope, options); }
  sendEnvelope(envelope, options = {}) {
    if (this.closed) throw new Error('Live connection is closed.');
    const ackId = options.ack ? (envelope.ackId || envelope.id) : null;
    if (ackId) envelope.ackId = ackId;
    const encoded = encodeLiveEnvelope(envelope); if (new TextEncoder().encode(encoded).byteLength > this.maxPacketBytes) throw new Error('Live packet exceeds configured limit.');
    let pending; let timer;
    if (ackId) {
      pending = deferred();
      timer = setTimeout(() => {
        this.pendingAcks.delete(ackId);
        this.queue.removeByAckId(ackId);
        pending.reject(new Error(`Live acknowledgement timed out after ${options.timeoutMs || this.actionTimeoutMs}ms`));
      }, options.timeoutMs || this.actionTimeoutMs);
      this.pendingAcks.set(ackId, { ...pending, timer });
    }
    try {
      if (this.state === 'open' && this.socket?.readyState === 1) {
        this.socket.send(encoded);
      } else if (!this.queue.push(encoded, ackId, (removed) => {
        if (removed?.ackId && this.pendingAcks.has(removed.ackId)) {
          const dropped = this.pendingAcks.get(removed.ackId);
          clearTimeout(dropped.timer);
          this.pendingAcks.delete(removed.ackId);
          dropped.reject(new Error('Live action dropped by queue overflow policy.'));
        }
      })) {
        throw new Error('Live outgoing queue capacity exceeded.');
      }
    } catch (error) { if (pending) { clearTimeout(timer); this.pendingAcks.delete(ackId); void pending.promise.catch(() => {}); } throw error; }
    this.emit('sent', envelope); return pending ? pending.promise : envelope;
  }
  action(componentId, action, params = [], options = {}) { return this.send('action', { action, params, state: options.state }, { ...options, componentId, ack: options.ack !== false }); }
  join(room, metadata = {}) { return this.send('join', { room, metadata }, { ack: true }); }
  leave(room) { return this.send('leave', { room }, { ack: true }); }
  _flushQueue() { while (this.state === 'open' && this.queue.length) this.socket.send(this.queue.shift()); }
  _receive(raw) {
    this.lastSeenAt = Date.now(); let packet; try { packet = decodeLiveEnvelope(raw, { versions: [1, 2], maxBytes: this.maxPacketBytes }); } catch (error) { this.emit('protocolError', error, raw); return; }
    if (packet.type === 'pong') return;
    if (packet.type === 'ack' || packet.ackId) {
      const id = packet.ackId || packet.payload?.ackId || packet.id;
      const pending = id ? this.pendingAcks.get(id) : null;
      if (pending) {
        clearTimeout(pending.timer);
        this.pendingAcks.delete(id);
        if (packet.payload?.error || packet.error) pending.reject(Object.assign(new Error(packet.payload?.error?.message || packet.error?.message || 'Live action failed.'), packet.payload?.error || packet.error));
        else pending.resolve(this.ackResult === 'payload' ? packet.payload : packet);
      } else if (packet.type === 'ack') {
        this.emit('staleAck', packet);
        return;
      }
    }
    if (packet.componentId && packet.sequence != null) { const previous = this.sequences.get(packet.componentId) ?? -1; if (packet.sequence <= previous) { this.emit('stale', packet); return; } this.sequences.set(packet.componentId, packet.sequence); }
    this.emit(packet.type, packet.payload, packet); this.emit('packet', packet);
  }
  _startHeartbeat() { this._stopHeartbeat(); if (this.closed || !this.heartbeat.enabled) return; this.heartbeatTimer = setInterval(() => { if (Date.now() - this.lastSeenAt > this.heartbeat.timeoutMs) { this.socket?.close?.(4000, 'heartbeat timeout'); return; } try { this.send('ping', { at: Date.now() }); } catch {} }, this.heartbeat.intervalMs); this.heartbeatTimer.unref?.(); }
  _stopHeartbeat() { if (this.heartbeatTimer) clearInterval(this.heartbeatTimer); this.heartbeatTimer = null; }
  _scheduleReconnect() { if (this.closed || this.reconnectTimer || this.attempt >= this.reconnect.maxAttempts) return; const base = Math.min(this.reconnect.maxDelayMs, this.reconnect.baseDelayMs * 2 ** this.attempt++); const jitter = base * this.reconnect.jitter * (Math.random() * 2 - 1); this.reconnectTimer = setTimeout(() => { this.reconnectTimer = null; if (this.closed) return; void this.connect().catch((error) => { if (!this.closed) { this.emit('connectionError', error); this._scheduleReconnect(); } }); }, Math.max(0, base + jitter)); this.reconnectTimer.unref?.(); }
  snapshot() { return { url: this.url, state: this.state, attempt: this.attempt, queued: this.queue.snapshot(), pendingAcks: this.pendingAcks.size, sequences: this.sequences.size, lastSeenAt: this.lastSeenAt, ackResult: this.ackResult }; }
  close(code = 1000, reason = 'closed') {
    if (this.closePromise) return this.closePromise;
    const pending = deferred(); this.closePromise = pending.promise;
    void this._close(code, reason).then(pending.resolve, pending.reject);
    return this.closePromise;
  }
  async _close(code, reason) {
    this.closed = true; this.state = 'closing'; this._stopHeartbeat(); clearTimeout(this.reconnectTimer); this.reconnectTimer = null; this.queue.clear();
    // A connection attempt must settle even when its transport never emits close.
    this.connectPending?.reject(new Error('Live connection closed.')); this.connectPending = null; this.connectPromise = null;
    for (const pending of this.pendingAcks.values()) { clearTimeout(pending.timer); pending.reject(new Error('Live connection closed.')); } this.pendingAcks.clear();
    const socket = this.socket; let timer; let onClose;
    try {
      if (socket && socket.readyState < 3) {
        const closed = new Promise((resolve) => { onClose = resolve; socket.addEventListener?.('close', onClose, { once: true }); timer = setTimeout(resolve, 1000); });
        if (socket.readyState < 2) socket.close(code, reason);
        await closed;
      }
    } finally {
      clearTimeout(timer); if (onClose) socket.removeEventListener?.('close', onClose);
      this.socketCleanup?.(); this.state = 'closed'; super.close();
    }
  }
}
