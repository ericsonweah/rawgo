// resources/assets/js/live/transport/LiveClientTransport.js
'use strict';

import { RawSocketClient } from '../../ws-client/index.js';
import {
  LIVE_CLIENT_PROTOCOL_VERSION,
  helloPayload,
} from '../protocol/LiveProtocolClient.js';

const POOL_KEY = Symbol.for('RawNode.RawSocketClient.ConnectionPool.v1');
const pool = globalThis[POOL_KEY] instanceof Map ? globalThis[POOL_KEY] : new Map();
if (!(globalThis[POOL_KEY] instanceof Map)) {
  try {
    Object.defineProperty(globalThis, POOL_KEY, {
      configurable: false,
      enumerable: false,
      writable: false,
      value: pool,
    });
  } catch { globalThis[POOL_KEY] = pool; }
}

const LOCAL_EVENTS = new Set([
  'connect', 'open', 'disconnect', 'close', 'error', 'reconnect',
  'reconnect_attempt', 'reconnecting', 'reconnect_failed', 'online', 'offline',
  'visible', 'queue', 'queue:drop', 'queue:flush', 'queue:clear',
  'backpressure', 'packet:dropped', 'debug', 'heartbeat:pong', 'heartbeat:timeout',
  'auth', 'recovery', 'hello', 'server:error', 'server:disconnect',
]);

/**
 * RawNode Live adapter over the canonical RawSocketClient.
 *
 * The adapter never constructs a second socket for an already pooled
 * origin/path/namespace. RawSocketClient owns reconnection, ACK correlation,
 * browser backpressure and the sole bounded offline queue.
 */
export class LiveClientTransport {
  constructor(url, options = {}) {
    this.url = String(url || '');
    this.options = options && typeof options === 'object' ? options : {};
    const identity = connectionIdentity(this.url, this.options);
    this.poolKey = identity.publicKey;
    this._poolKeyInternal = identity.internalKey;
    this.listeners = new Map();
    this.closed = false;
    this.ownsOfflineQueue = true;
    this.ownsHeartbeat = true;
    this.protocolVersion = 1;
    this.capabilities = [];
    this.connectionId = null;
    this.recovered = false;
    this.lastDeliveryState = 'notAdmitted';
    this._opened = false;
    this.resumeToken = readSession(this.options.resumeStorageKey || 'rawnode.live.resumeToken');
    this._record = acquire(this._poolKeyInternal, this.url, {
      ...this.options,
      publicPoolKey: this.poolKey,
    });
    this._record.owners.add(this);
    if (this._record.opened || this.socket?.connected === true) queueMicrotask(() => this._handleOpen());
  }

  get socket() { return this._record?.socket || null; }
  get ws() { return this.socket?.ws || null; }
  get connected() { return this.socket?.connected === true; }
  get disconnected() { return !this.connected; }

  on(event, callback) {
    if (typeof callback !== 'function') return this;
    const name = String(event);
    const set = this.listeners.get(name) || new Set();
    set.add(callback);
    this.listeners.set(name, set);
    return this;
  }

  off(event, callback = null) {
    const name = String(event);
    if (!callback) this.listeners.delete(name);
    else this.listeners.get(name)?.delete(callback);
    return this;
  }

  connect() {
    if (this.closed) return this;
    if (this.socket?.connected === true) queueMicrotask(() => this._handleOpen());
    else this.socket?.connect?.();
    return this;
  }

  reconnect() {
    if (!this.closed) this.socket?.reconnect?.();
    return this;
  }

  disconnect(code = 1000, reason = 'live-owner-release') {
    if (this.closed) return this;
    this.closed = true;
    this.listeners.clear();
    release(this._record, this, code, reason);
    this._record = null;
    return this;
  }

  close(code = 1000, reason = 'live-owner-release') { return this.disconnect(code, reason); }
  destroy() { return this.disconnect(1000, 'live-destroy'); }

  emit(event, data, callback) {
    if (this.closed || !this.socket) {
      this.lastDeliveryState = 'notAdmitted';
      return false;
    }
    const before = this.socket.queueSize;
    const wasConnected = this.socket.connected === true;
    const result = this.socket.emit(String(event), data, callback);
    const queued = this.socket.queueSize > before;
    const admitted = result === true || queued;
    this.lastDeliveryState = !admitted ? 'notAdmitted' : queued || !wasConnected ? 'queued' : 'written';
    return admitted;
  }

  send(first, second = undefined) {
    if (Array.isArray(first) && typeof first[0] === 'string') return this.emit(first[0], first[1]);
    if (typeof first === 'string' && second !== undefined) return this.emit(first, second);
    if (typeof first === 'string') {
      try {
        const parsed = JSON.parse(first);
        if (Array.isArray(parsed) && typeof parsed[0] === 'string') return this.emit(parsed[0], parsed[1]);
      } catch {}
    }
    if (this.closed || !this.socket) {
      this.lastDeliveryState = 'notAdmitted';
      return false;
    }
    const before = this.socket.queueSize;
    const wasConnected = this.socket.connected === true;
    const result = this.socket.send(first);
    const queued = this.socket.queueSize > before;
    const admitted = result === true || queued;
    this.lastDeliveryState = !admitted ? 'notAdmitted' : queued || !wasConnected ? 'queued' : 'written';
    return admitted;
  }

  rawSend(data) { return this.send(data); }

  setAuth(token) {
    const auth = token && typeof token === 'object' ? token : token ? { token: String(token) } : null;
    this.socket?.setAuth?.(auth);
    return this;
  }

  isConnected() { return this.connected; }

  status() {
    if (this.closed) return 'closed';
    if (this.connected) return 'open';
    return this.socket?.state || 'cold';
  }

  stats() {
    return {
      adapter: 'LiveClientTransport',
      pooled: true,
      poolKey: this.poolKey,
      owners: this._record?.owners?.size || 0,
      protocolVersion: this.protocolVersion,
      capabilities: this.capabilities.slice(),
      recovered: this.recovered,
      connectionId: this.connectionId,
      lastDeliveryState: this.lastDeliveryState,
      socket: this.socket?.snapshot?.() || null,
    };
  }

  _handleOpen() {
    if (this.closed || this._opened) return;
    this._opened = true;
    this._negotiate();
    this._emit('open');
  }

  _handleClose(event) {
    this._opened = false;
    this._emit('close', event);
  }
  _handleError(event) { this._emit('error', event); }

  _handleLocal(event, ...args) {
    if (event === 'queue') this._emit('queued', args[0]);
    else if (event === 'queue:flush') this._emit('drain', args[0]);
    else if (event === 'backpressure' || event === 'queue:drop' || event === 'packet:dropped') this._emit('backpressure', args[0]);
    else if (event === 'reconnect' || event === 'reconnecting' || event === 'reconnect_attempt') this._emit(event, ...args);
    else if (event === 'offline' || event === 'online') this._emit(event, ...args);
  }

  _handleInbound(event, data) {
    if (event === 'live:hello_ack' && data && typeof data === 'object') {
      this.protocolVersion = Number(data.protocolVersion || 1);
      this.capabilities = Array.isArray(data.capabilities) ? data.capabilities.map(String) : [];
      this.connectionId = data.connectionId || null;
      this.recovered = data.recovered === true;
      if (data.resumeToken) {
        this.resumeToken = String(data.resumeToken);
        writeSession(this.options.resumeStorageKey || 'rawnode.live.resumeToken', this.resumeToken);
      }
      this._emit('negotiated', data);
    }
    this._emit('message', [event, data]);
  }

  _negotiate() {
    const pendingOperationIds = typeof this.options.pendingOperationIds === 'function'
      ? this.options.pendingOperationIds()
      : this.options.pendingOperationIds || [];
    this.emit('live:hello', helloPayload({
      clientVersion: this.options.clientVersion,
      resumeToken: this.resumeToken,
      pendingOperationIds,
      lastClientSequence: this.options.lastClientSequence || 0,
    }));
  }

  _emit(event, ...args) {
    for (const callback of Array.from(this.listeners.get(String(event)) || [])) {
      try { callback(...args); } catch {}
    }
  }
}

/** Existing WebSocketClient-shaped imports can migrate without opening a socket. */
export class WebSocketClientCompatibilityAdapter extends LiveClientTransport {}

function acquire(key, url, options) {
  let record = pool.get(key);
  if (record) return record;

  const socket = new RawSocketClient(url, {
    WebSocket: options.WebSocket,
    autoConnect: false,
    reconnection: options.reconnect !== false && options.reconnection !== false,
    reconnectionAttempts: number(options.maxReconnectAttempts ?? options.reconnectionAttempts, Infinity),
    reconnectionDelay: number(options.reconnectDelay ?? options.reconnectionDelay, 500),
    reconnectionDelayMax: number(options.maxReconnectDelay ?? options.reconnectionDelayMax, 10_000),
    randomizationFactor: number(options.reconnectJitter ?? options.randomizationFactor, 0.25),
    timeout: number(options.connectTimeoutMs ?? options.timeout, 20_000),
    ackTimeout: number(options.ackTimeoutMs ?? options.ackTimeout, 30_000),
    offlineQueue: true,
    maxQueueMessages: number(options.queue?.maxPackets ?? options.maxQueueMessages, 1_000),
    maxQueueBytes: number(options.queue?.maxBytes ?? options.maxQueueBytes, 2 * 1024 * 1024),
    queueOverflow: normalizeOverflow(options.queue?.overflow ?? options.queueOverflow),
    maxBufferedAmount: number(options.maxBufferedAmount, 4 * 1024 * 1024),
    heartbeat: false,
    auth: options.auth || (options.token ? { token: options.token } : null),
    authTransport: options.authMode === 'token' || options.authMode === 'both' ? 'message' : 'none',
    query: options.query || null,
    namespace: options.namespace || null,
    debug: options.debug === true,
  });

  record = {
    key,
    publicKey: String(options.publicPoolKey || 'rawnode-live-pool'),
    socket,
    owners: new Set(),
    opened: false,
    closed: false,
    any: null,
    heartbeatTimer: null,
    lastPongAt: 0,
    heartbeat: normalizeHeartbeat(options.heartbeat),
  };
  record.any = (event, ...args) => {
    if (event === 'open') {
      if (record.opened) return;
      record.opened = true;
      record.closed = false;
      startHeartbeat(record);
      for (const owner of record.owners) owner._handleOpen();
      return;
    }
    if (event === 'close') {
      if (record.closed) return;
      record.closed = true;
      record.opened = false;
      stopHeartbeat(record);
      for (const owner of record.owners) owner._handleClose(args[0]);
      return;
    }
    if (event === 'error') {
      for (const owner of record.owners) owner._handleError(args[0]);
      return;
    }
    if (LOCAL_EVENTS.has(event)) {
      for (const owner of record.owners) owner._handleLocal(event, ...args);
      return;
    }
    if (event === 'pong') record.lastPongAt = Date.now();
    for (const owner of record.owners) owner._handleInbound(event, args[0]);
  };
  socket.onAny(record.any);
  pool.set(key, record);
  return record;
}

function release(record, owner, code, reason) {
  if (!record) return;
  record.owners.delete(owner);
  if (record.owners.size) return;
  stopHeartbeat(record);
  record.socket.offAny?.(record.any);
  record.socket.destroy?.(code, reason);
  pool.delete(record.key);
}

function connectionIdentity(url, options) {
  try {
    const parsed = new URL(url, globalThis.location?.href || 'http://rawnode.local');
    const namespace = String(options.namespace || parsed.searchParams.get('nsp') || '/');
    const query = Array.from(parsed.searchParams.entries())
      .sort(([leftKey, leftValue], [rightKey, rightValue]) => leftKey.localeCompare(rightKey) || leftValue.localeCompare(rightValue));
    const endpoint = `${parsed.protocol}//${parsed.host}${parsed.pathname}|${namespace}`;
    const authMaterial = stableIdentityString({
      query,
      token: options.token || null,
      auth: options.auth || null,
      authPoolKey: options.authPoolKey || null,
      authMode: options.authMode || null,
    });
    return {
      // The full identity is deliberately kept only as an in-memory Map key.
      // A short digest is used solely for diagnostics and never for isolation.
      internalKey: `${endpoint}|auth-material:${authMaterial}`,
      publicKey: `${endpoint}|auth:${fingerprint(authMaterial)}`,
    };
  } catch {
    const endpoint = `${url}|${String(options.namespace || '/')}`;
    const authMaterial = stableIdentityString({
      token: options.token || null,
      auth: options.auth || null,
      authPoolKey: options.authPoolKey || null,
      authMode: options.authMode || null,
    });
    return {
      internalKey: `${endpoint}|auth-material:${authMaterial}`,
      publicKey: `${endpoint}|auth:${fingerprint(authMaterial)}`,
    };
  }
}

function stableIdentityString(value) {
  const seen = new WeakSet();
  const encode = (input) => {
    if (input == null || typeof input !== 'object') return input;
    if (seen.has(input)) throw new TypeError('Live transport authentication identity cannot contain cycles.');
    seen.add(input);
    if (Array.isArray(input)) {
      const output = input.map(encode);
      seen.delete(input);
      return output;
    }
    const output = Object.create(null);
    for (const key of Object.keys(input).sort()) {
      if (key === '__proto__' || key === 'prototype' || key === 'constructor') continue;
      const item = input[key];
      if (item === undefined || typeof item === 'function' || typeof item === 'symbol') continue;
      output[key] = encode(item);
    }
    seen.delete(input);
    return output;
  };
  return JSON.stringify(encode(value));
}

function fingerprint(value) {
  // Redacted diagnostic fingerprint only. Pool isolation uses the complete
  // private auth identity above, so fingerprint collisions cannot merge sockets.
  let hash = 0x811c9dc5;
  const text = String(value || '');
  for (let index = 0; index < text.length; index++) {
    hash ^= text.charCodeAt(index);
    hash = Math.imul(hash, 0x01000193);
  }
  return (hash >>> 0).toString(16).padStart(8, '0');
}

function normalizeOverflow(value) {
  if (value === 'drop-new') return 'drop-newest';
  if (value === 'drop-oldest' || value === 'drop-newest' || value === 'error') return value;
  return 'drop-oldest';
}

function normalizeHeartbeat(value) {
  const source = value && typeof value === 'object' ? value : {};
  return {
    enabled: source.enabled === true,
    intervalMs: Math.max(5_000, Number(source.intervalMs || 25_000)),
    timeoutMs: Math.max(10_000, Number(source.timeoutMs || 75_000)),
  };
}

function startHeartbeat(record) {
  stopHeartbeat(record);
  if (!record.heartbeat.enabled) return;
  record.lastPongAt = Date.now();
  record.heartbeatTimer = setInterval(() => {
    if (!record.socket.connected) return;
    const now = Date.now();
    if (now - record.lastPongAt > record.heartbeat.timeoutMs) {
      try { record.socket.ws?.close?.(4000, 'Live heartbeat timeout'); } catch {}
      return;
    }
    record.socket.emit('ping', { t: now });
  }, record.heartbeat.intervalMs);
}

function stopHeartbeat(record) {
  if (!record?.heartbeatTimer) return;
  clearInterval(record.heartbeatTimer);
  record.heartbeatTimer = null;
}

function number(value, fallback) {
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : fallback;
}

function readSession(key) {
  try { return sessionStorage.getItem(key); } catch { return null; }
}

function writeSession(key, value) {
  try { sessionStorage.setItem(key, value); } catch {}
}

export function liveConnectionPoolSnapshot() {
  return Array.from(pool.values(), (record) => Object.freeze({
    key: record.publicKey,
    owners: record.owners.size,
    socket: record.socket.snapshot?.() || null,
  }));
}

export default LiveClientTransport;
