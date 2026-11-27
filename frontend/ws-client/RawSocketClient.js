'use strict';
// src/ws/client/RawSocketClient.js

import ClientWsRouter from './routing/ClientWsRouter.js';

/**
 * RawNode RawSocketClient
 * ---------------------------------------------------------------------------
 * Browser-first, zero-dependency client for RawNode's native WebSocket protocol.
 *
 * Compatibility:
 * - Existing new RawSocketClient(url).on(...).emit(...) behavior is preserved.
 * - The wire protocol remains RawNode-native: [event, data, ackId?].
 * - This is API/behaviorally familiar to socket.io-client, but it is NOT the
 *   official Socket.IO / Engine.IO wire protocol.
 *
 * Browser constraints:
 * - Browsers cannot set arbitrary WebSocket headers.
 * - Auth should use cookies, query params, subprotocols, or first-message auth.
 * - Compression is negotiated by browser/server; per-message compress(false)
 *   is exposed as a no-op compatibility flag.
 */

export const RAW_SOCKET_CLIENT_VERSION = '2.1.0';

export const ACK_EVENT = '__ack__';

export const RAW_SOCKET_STATE = Object.freeze({
  IDLE: 'idle',
  CONNECTING: 'connecting',
  OPEN: 'open',
  CLOSING: 'closing',
  CLOSED: 'closed',
  RECONNECTING: 'reconnecting'
});

const DEFAULTS = Object.freeze({
  protocols: undefined,
  autoConnect: true,

  /**
   * socket.io-client option compatibility.
   */
  reconnection: true,
  reconnectionAttempts: Infinity,
  reconnectionDelay: 500,
  reconnectionDelayMax: 10_000,
  randomizationFactor: 0.5,

  timeout: 20_000,
  ackTimeout: 30_000,

  /**
   * Offline queue.
   */
  offlineQueue: true,
  maxQueueMessages: 1024,
  maxQueueBytes: 1024 * 1024,
  queueOverflow: 'drop-oldest', // drop-oldest | drop-newest | error

  /**
   * Browser WebSocket backpressure guard.
   */
  maxBufferedAmount: 4 * 1024 * 1024,

  /**
   * App-level heartbeat is disabled by default to preserve compatibility.
   * Enable explicitly if your server handles __rn:ping.
   */
  heartbeat: false,
  heartbeatEvent: '__rn:ping',
  heartbeatIntervalMs: 25_000,
  heartbeatTimeoutMs: 10_000,

  /**
   * Auth and recovery.
   * auth can be object or function returning object.
   */
  auth: null,
  authTransport: 'message', // message | query | none
  authEvent: '__rn:auth',
  authOnConnect: true,

  recovery: false,
  recoveryEvent: '__rn:recover',
  recoveryToken: null,

  query: null,
  namespace: null,

  /**
   * ACK layout:
   * - legacy:    ["__ack__", ackId, response]
   * - canonical: ["__ack__", response, ackId]
   *
   * Default legacy preserves the current RawSocketClient behavior.
   */
  ackLayout: 'legacy',

  binary: true,
  binaryEvent: 'binary',

  debug: false,
  WebSocket: null,

  browserEvents: true,

  /**
   * Optional browser-side WebSocket routing.
   *
   * Existing applications pay no route registration or dispatch cost unless
   * routes are explicitly mounted through this option or useRoutes().
   */
  routes: null,
  routeManifest: null,
  routeOptions: null,

  /**
   * Optional hooks:
   * onDebug(message, details, client)
   * onError(error, details, client)
   * onMetric(name, value, tags, client)
   */
  onDebug: null,
  onError: null,
  onMetric: null
});

function isFn(x) {
  return typeof x === 'function';
}

function now() {
  return Date.now();
}

function isPromiseLike(value) {
  return value && (typeof value === 'object' || typeof value === 'function') && typeof value.then === 'function';
}

function toPositiveInt(value, fallback) {
  const n = Number(value);
  if (!Number.isFinite(n) || n <= 0) return fallback;
  return Math.trunc(n);
}

function toNonNegativeInt(value, fallback) {
  const n = Number(value);
  if (!Number.isFinite(n) || n < 0) return fallback;
  return Math.trunc(n);
}

function byteLength(value) {
  if (value == null) return 0;
  if (typeof value === 'string') return stringByteLength(value);
  if (typeof Blob !== 'undefined' && value instanceof Blob) return value.size;
  if (value instanceof ArrayBuffer) return value.byteLength;
  if (ArrayBuffer.isView(value)) return value.byteLength;
  return stringByteLength(String(value));
}

function stringByteLength(value) {
  if (typeof TextEncoder !== 'undefined') {
    return new TextEncoder().encode(String(value)).length;
  }

  try {
    return unescape(encodeURIComponent(String(value))).length;
  } catch {
    return String(value).length * 2;
  }
}

function safeJsonStringify(value) {
  try {
    return JSON.stringify(value, (_key, item) => {
      if (typeof item === 'bigint') return item.toString();
      return item;
    });
  } catch {
    return null;
  }
}

function safeJsonParse(value) {
  try {
    return JSON.parse(value);
  } catch {
    return null;
  }
}

function normalizeOptions(options = {}) {
  const raw = options && typeof options === 'object' ? options : {};

  return {
    ...DEFAULTS,
    ...raw,

    reconnection: raw.reconnection !== false,
    reconnectionAttempts:
      raw.reconnectionAttempts === undefined || raw.reconnectionAttempts === null
        ? DEFAULTS.reconnectionAttempts
        : Number(raw.reconnectionAttempts),

    reconnectionDelay: toPositiveInt(raw.reconnectionDelay, DEFAULTS.reconnectionDelay),
    reconnectionDelayMax: toPositiveInt(raw.reconnectionDelayMax, DEFAULTS.reconnectionDelayMax),
    randomizationFactor: Math.max(0, Number(raw.randomizationFactor ?? DEFAULTS.randomizationFactor)),

    timeout: toNonNegativeInt(raw.timeout, DEFAULTS.timeout),
    ackTimeout: toPositiveInt(raw.ackTimeout ?? raw.ackTimeoutMs, DEFAULTS.ackTimeout),

    maxQueueMessages: toNonNegativeInt(raw.maxQueueMessages, DEFAULTS.maxQueueMessages),
    maxQueueBytes: toNonNegativeInt(raw.maxQueueBytes, DEFAULTS.maxQueueBytes),

    maxBufferedAmount: toPositiveInt(raw.maxBufferedAmount, DEFAULTS.maxBufferedAmount),

    heartbeat: raw.heartbeat === true,
    heartbeatIntervalMs: toPositiveInt(raw.heartbeatIntervalMs, DEFAULTS.heartbeatIntervalMs),
    heartbeatTimeoutMs: toPositiveInt(raw.heartbeatTimeoutMs, DEFAULTS.heartbeatTimeoutMs),

    authTransport: raw.authTransport || DEFAULTS.authTransport,
    authOnConnect: raw.authOnConnect !== false,

    recovery: raw.recovery === true,
    browserEvents: raw.browserEvents !== false,

    debug: raw.debug === true
  };
}

function isBrowserLocationAvailable() {
  return typeof location !== 'undefined' && location && location.host;
}

function currentOriginIsSecure() {
  return isBrowserLocationAvailable() && location.protocol === 'https:';
}

function normalizeUrl(inputUrl, options = {}) {
  let url = String(inputUrl || '').trim();

  if (!url) {
    url = '/';
  }

  const query = {
    ...(options.query && typeof options.query === 'object' ? options.query : {})
  };

  if (options.namespace && !query.nsp) {
    query.nsp = options.namespace;
  }

  if (options.authTransport === 'query') {
    const auth = resolveMaybeSync(options.auth, null);

    if (auth && typeof auth === 'object') {
      for (const [key, value] of Object.entries(auth)) {
        if (value !== undefined && value !== null) {
          query[key] = value;
        }
      }
    }
  }

  let parsed;

  if (/^wss?:\/\//i.test(url)) {
    parsed = new URL(url);
  } else if (/^https?:\/\//i.test(url)) {
    const httpUrl = new URL(url);
    httpUrl.protocol = httpUrl.protocol === 'https:' ? 'wss:' : 'ws:';
    parsed = httpUrl;
  } else if (isBrowserLocationAvailable()) {
    const scheme = currentOriginIsSecure() ? 'wss:' : 'ws:';
    parsed = new URL(url, `${scheme}//${location.host}`);
  } else {
    /**
     * Non-browser/test fallback.
     * An injected WebSocket implementation may still understand this.
     */
    parsed = new URL(url, 'ws://localhost');
  }

  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null) continue;
    parsed.searchParams.set(key, String(value));
  }

  return parsed.toString();
}

function resolveMaybeSync(value, client) {
  if (isFn(value)) {
    try {
      return value(client);
    } catch {
      return null;
    }
  }

  return value;
}

function createError(code, message, details = null) {
  const err = new Error(message || code || 'RawSocketClient error');
  err.name = 'RawSocketClientError';
  err.code = code || 'RAW_SOCKET_CLIENT_ERROR';
  err.details = details;
  return err;
}

function pack(event, data, ackId) {
  if (typeof event !== 'string' || !event) {
    throw createError('BAD_EVENT_NAME', 'event name must be a non-empty string');
  }

  const encoded = safeJsonStringify(
    ackId !== undefined && ackId !== null
      ? [event, data, ackId]
      : [event, data]
  );

  if (encoded === null) {
    throw createError('PACKET_ENCODE_FAILED', `failed to encode event "${event}"`);
  }

  return encoded;
}

function packAck(ackId, data, layout = 'legacy') {
  const encoded = layout === 'canonical'
    ? safeJsonStringify([ACK_EVENT, data, ackId])
    : safeJsonStringify([ACK_EVENT, ackId, data]);

  if (encoded === null) {
    throw createError('ACK_ENCODE_FAILED', 'failed to encode ACK packet');
  }

  return encoded;
}

function unpack(raw) {
  const parsed = safeJsonParse(raw);

  if (!Array.isArray(parsed) || parsed.length < 2) {
    throw createError('BAD_PACKET', 'invalid RawNode socket packet');
  }

  return {
    tuple: parsed,
    event: parsed[0],
    data: parsed[1],
    ackId: parsed.length >= 3 ? parsed[2] : undefined
  };
}

class TinyEmitter {
  constructor() {
    this._events = new Map();
    this._anyListeners = new Set();
  }

  on(event, fn) {
    if (!isFn(fn)) return this;

    const key = String(event);
    const list = this._events.get(key) || [];

    list.push(fn);
    this._events.set(key, list);

    return this;
  }

  once(event, fn) {
    if (!isFn(fn)) return this;

    const wrapper = (...args) => {
      this.off(event, wrapper);
      fn(...args);
    };

    wrapper._raw = fn;

    return this.on(event, wrapper);
  }

  off(event, fn) {
    const key = String(event);

    if (!this._events.has(key)) return this;

    if (!fn) {
      this._events.delete(key);
      return this;
    }

    const list = this._events.get(key) || [];
    this._events.set(
      key,
      list.filter((x) => x !== fn && x._raw !== fn)
    );

    return this;
  }

  removeListener(event, fn) {
    return this.off(event, fn);
  }

  removeAllListeners(event = null) {
    if (event === null || event === undefined) {
      this._events.clear();
      return this;
    }

    this._events.delete(String(event));
    return this;
  }

  listeners(event) {
    return Array.from(this._events.get(String(event)) || []);
  }

  hasListeners(event) {
    return this.listeners(event).length > 0;
  }

  listenerCount(event) {
    return this.listeners(event).length;
  }

  onAny(fn) {
    if (isFn(fn)) this._anyListeners.add(fn);
    return this;
  }

  offAny(fn) {
    this._anyListeners.delete(fn);
    return this;
  }

  removeAllAnyListeners() {
    this._anyListeners.clear();
    return this;
  }

  emitLocal(event, ...args) {
    const key = String(event);
    const list = this._events.get(key) || [];

    for (const fn of Array.from(list)) {
      try {
        fn(...args);
      } catch {
        // listener errors must not break the client runtime
      }
    }

    for (const fn of Array.from(this._anyListeners)) {
      try {
        fn(key, ...args);
      } catch {
        // ignore
      }
    }

    return list.length > 0;
  }
}

class RawSocketOperator {
  constructor(socket, flags = {}) {
    this.socket = socket;
    this.flags = flags;
  }

  get volatile() {
    return new RawSocketOperator(this.socket, {
      ...this.flags,
      volatile: true
    });
  }

  timeout(ms) {
    return new RawSocketOperator(this.socket, {
      ...this.flags,
      timeoutMs: toPositiveInt(ms, this.socket.options.ackTimeout),
      errorFirst: true
    });
  }

  compress(enabled = true) {
    return new RawSocketOperator(this.socket, {
      ...this.flags,
      compress: enabled !== false
    });
  }

  emit(event, data, callback) {
    return this.socket._emitWithFlags(event, data, callback, this.flags);
  }

  emitWithAck(event, data, options = {}) {
    return this.socket.emitWithAck(event, data, {
      ...options,
      ...this.flags
    });
  }

  send(data, options = {}) {
    return this.socket.send(data, {
      ...options,
      ...this.flags
    });
  }
}

export class RawSocketClient extends TinyEmitter {
  static io(url, options = {}) {
    return new RawSocketClient(url, options);
  }

  constructor(url, options = {}) {
    super();

    this.url = url;
    this.options = normalizeOptions(options);

    this.io = {
      opts: this.options,
      uri: url,
      engine: 'rawnode-websocket',
      protocol: 'rawnode-event'
    };

    this.auth = this.options.auth;
    this.id = null;
    this.sid = null;

    this.ws = null;

    this.state = RAW_SOCKET_STATE.IDLE;
    this.active = false;
    this.recovered = false;

    this.ackCallbacks = new Map();
    this.ackCounter = 0;

    this._queue = [];
    this._queueBytes = 0;

    this._manualClose = false;
    this._connectAttempt = 0;
    this._reconnectTimer = null;
    this._connectTimer = null;

    this._heartbeatTimer = null;
    this._heartbeatTimeoutTimer = null;
    this._lastHeartbeatAt = 0;
    this._lastPongAt = 0;

    this._lastPacketAt = 0;
    this._lastConnectAt = 0;
    this._lastDisconnectAt = 0;

    this._recoveryToken = this.options.recoveryToken || null;

    /*
     * Browser route integration is additive and lazy. The router is created
     * only when routes are supplied or useRoutes() is called.
     */
    this._routeRouter = null;

    this._metrics = {
      connects: 0,
      disconnects: 0,
      reconnectAttempts: 0,
      reconnects: 0,

      packetsIn: 0,
      packetsOut: 0,
      bytesIn: 0,
      bytesOut: 0,

      acksCreated: 0,
      acksResolved: 0,
      ackTimeouts: 0,

      queued: 0,
      queueDropped: 0,
      volatileDropped: 0,

      errors: 0,
      parseErrors: 0,
      backpressure: 0,
      heartbeatTimeouts: 0
    };

    this._boundOnline = () => {
      this.emitLocal('online');
      if (this.disconnected && this.options.reconnection) this.reconnect();
    };

    this._boundOffline = () => {
      this.emitLocal('offline');
    };

    this._boundVisibility = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
        this.emitLocal('visible');
        if (this.disconnected && this.options.reconnection) this.reconnect();
      }
    };

    if (this.options.browserEvents && typeof window !== 'undefined') {
      try {
        window.addEventListener('online', this._boundOnline);
        window.addEventListener('offline', this._boundOffline);
      } catch {}

      try {
        document?.addEventListener?.('visibilitychange', this._boundVisibility);
      } catch {}
    }

    if (this.options.routes) {
      this.useRoutes(
        this.options.routes,
        {
          ...(this.options.routeOptions || {}),
          manifest:
            this.options.routeManifest ||
            this.options.routeOptions?.manifest ||
            null,
        },
      );
    } else if (this.options.routeManifest) {
      this.useRoutes(
        () => {},
        {
          ...(this.options.routeOptions || {}),
          manifest: this.options.routeManifest,
        },
      );
    }

    if (this.options.autoConnect) this.connect();
  }

  // ---------------------------------------------------------------------------
  // State
  // ---------------------------------------------------------------------------

  get connected() {
    return !!this.ws && this.ws.readyState === this._OPEN;
  }

  get disconnected() {
    return !this.connected;
  }

  get connecting() {
    return !!this.ws && this.ws.readyState === this._CONNECTING;
  }

  get bufferedAmount() {
    return Number(this.ws?.bufferedAmount || 0);
  }

  get queueSize() {
    return this._queue.length;
  }

  get queueBytes() {
    return this._queueBytes;
  }

  get _WebSocket() {
    return this.options.WebSocket ||
      (typeof WebSocket !== 'undefined' ? WebSocket : null);
  }

  get _OPEN() {
    return this._WebSocket?.OPEN ?? 1;
  }

  get _CONNECTING() {
    return this._WebSocket?.CONNECTING ?? 0;
  }

  get _CLOSING() {
    return this._WebSocket?.CLOSING ?? 2;
  }

  get _CLOSED() {
    return this._WebSocket?.CLOSED ?? 3;
  }

  // ---------------------------------------------------------------------------
  // Lifecycle
  // ---------------------------------------------------------------------------

  connect() {
    if (this.connected || this.connecting) return this;

    const WS = this._WebSocket;

    if (!WS) {
      this._error(createError('NO_WEBSOCKET', 'WebSocket implementation is not available.'));
      return this;
    }

    this._manualClose = false;
    this.active = true;
    this.state = RAW_SOCKET_STATE.CONNECTING;

    const finalUrl = normalizeUrl(this.url, {
      ...this.options,
      auth: this.auth
    });

    this.io.uri = finalUrl;

    let ws;

    try {
      ws = this.options.protocols
        ? new WS(finalUrl, this.options.protocols)
        : new WS(finalUrl);
    } catch (error) {
      this._error(error, { phase: 'connect' });
      this._scheduleReconnect();
      return this;
    }

    this.ws = ws;

    this._debug('connect:start', { url: finalUrl });

    if (this.options.timeout > 0) {
      this._connectTimer = setTimeout(() => {
        if (!this.connected) {
          this._error(createError('CONNECT_TIMEOUT', `connection timed out after ${this.options.timeout}ms`));
          try {
            ws.close();
          } catch {}
        }
      }, this.options.timeout);

      this._connectTimer.unref?.();
    }

    ws.onopen = () => this._onOpen();
    ws.onclose = (event) => this._onClose(event);
    ws.onerror = (event) => this._onErrorEvent(event);
    ws.onmessage = (event) => this._onMessage(event);

    return this;
  }

  reconnect() {
    this._clearReconnectTimer();

    if (this.connected || this.connecting) return this;

    this._manualClose = false;
    this.state = RAW_SOCKET_STATE.RECONNECTING;
    this.connect();

    return this;
  }

  disconnect(code = 1000, reason = '') {
    this._manualClose = true;
    this.active = false;
    this.state = RAW_SOCKET_STATE.CLOSING;

    this._clearReconnectTimer();
    this._clearConnectTimer();
    this._stopHeartbeat();

    const ws = this.ws;
    this.ws = null;

    if (ws) {
      try {
        ws.close(code, reason);
      } catch {
        // ignore
      }
    }

    this._rejectAllAcks(createError('DISCONNECTED', 'socket disconnected before ACK was received'));

    this.state = RAW_SOCKET_STATE.CLOSED;
    this.emitLocal('disconnect', {
      code,
      reason,
      manual: true
    });

    return this;
  }

  close(code = 1000, reason = '') {
    return this.disconnect(code, reason);
  }

  destroy() {
    this.disconnect(1000, 'destroy');

    this._routeRouter?.close?.();
    this._routeRouter = null;

    if (this.options.browserEvents && typeof window !== 'undefined') {
      try {
        window.removeEventListener('online', this._boundOnline);
        window.removeEventListener('offline', this._boundOffline);
      } catch {}

      try {
        document?.removeEventListener?.('visibilitychange', this._boundVisibility);
      } catch {}
    }

    this.removeAllListeners();
    this.removeAllAnyListeners();

    return this;
  }

  // ---------------------------------------------------------------------------
  // Sending
  // ---------------------------------------------------------------------------

  emit(event, data, callback) {
    return this._emitWithFlags(event, data, callback, {});
  }

  emitWithAck(event, data, options = {}) {
    return new Promise((resolve, reject) => {
      /*
       * timeout(ms) intentionally enables Socket.IO-style error-first callback
       * semantics for callback-based emit():
       *
       *   socket.timeout(ms).emit(event, data, (error, reply) => {})
       *
       * Promise-based emitWithAck() must adapt that callback shape. The former
       * implementation accepted only the first callback argument, so a valid
       * ACK resolved as null because _handleAck() invoked callback(null, reply).
       */
      const callback =
        options.errorFirst === true
          ? (error, reply) => {
              if (error) {
                reject(error);
                return;
              }

              resolve(reply);
            }
          : (reply) => resolve(reply);

      const ok = this._emitWithFlags(
        event,
        data,
        callback,
        {
          ...options,
          reject
        }
      );

      if (!ok && options.rejectOnSendFailure !== false) {
        reject(createError('SEND_FAILED', `failed to send event "${event}"`));
      }
    });
  }

  _emitWithFlags(event, data, callback, flags = {}) {
    if (typeof event !== 'string' || !event) {
      this._error(createError('BAD_EVENT_NAME', 'event name must be a non-empty string'));
      return false;
    }

    const job = {
      type: 'event',
      event,
      data,
      callback: isFn(callback) ? callback : null,
      flags: { ...(flags || {}) },
      createdAt: now()
    };

    return this._sendOrQueue(job);
  }

  send(data, options = {}) {
    const job = {
      type: 'raw',
      data,
      flags: { ...(options || {}) },
      createdAt: now()
    };

    return this._sendOrQueue(job);
  }

  rawSend(data, options = {}) {
    return this.send(data, options);
  }

  json(value, options = {}) {
    const encoded = safeJsonStringify(value);

    if (encoded === null) {
      this._error(createError('JSON_ENCODE_FAILED', 'failed to encode JSON payload'));
      return false;
    }

    return this.send(encoded, options);
  }

  join(room, callback) {
    return this.emit('join', room, callback);
  }

  leave(room, callback) {
    return this.emit('leave', room, callback);
  }

  systemJoin(room, callback) {
    return this.emit('__rn:join', { room }, callback);
  }

  systemLeave(room, callback) {
    return this.emit('__rn:leave', { room }, callback);
  }

  timeout(ms) {
    return new RawSocketOperator(this).timeout(ms);
  }

  compress(enabled = true) {
    return new RawSocketOperator(this).compress(enabled);
  }

  get volatile() {
    return new RawSocketOperator(this, { volatile: true });
  }

  _sendOrQueue(job) {
    if (this.connected && this._canWrite(job.flags)) {
      return this._sendJob(job);
    }

    if (job.flags?.volatile) {
      this._metrics.volatileDropped++;
      this.emitLocal('packet:dropped', {
        reason: 'volatile-disconnected-or-backpressured',
        job
      });
      return false;
    }

    if (this.options.offlineQueue) {
      return this._queueJob(job);
    }

    return false;
  }

  _sendJob(job) {
    if (!this.connected || !this.ws) return false;

    if (job.flags?.volatile && !this._canWrite(job.flags)) {
      this._metrics.volatileDropped++;
      return false;
    }

    let payload;

    if (job.type === 'raw') {
      payload = this._encodeRaw(job.data);
    } else {
      let ackId;

      if (job.callback) {
        ackId = this._createAck(job.event, job.callback, job.flags);
      }

      try {
        payload = pack(job.event, job.data, ackId);
      } catch (error) {
        if (ackId !== undefined) this._clearAck(ackId, error);
        this._error(error, { phase: 'pack', event: job.event });
        return false;
      }
    }

    if (payload === null || payload === undefined) return false;

    const bytes = byteLength(payload);

    try {
      this.ws.send(payload);
    } catch (error) {
      this._error(error, { phase: 'send' });
      return false;
    }

    this._metrics.packetsOut++;
    this._metrics.bytesOut += bytes;
    this._metric('rawsocket.packet.out', 1, { type: job.type });

    return true;
  }

  _encodeRaw(value) {
    if (typeof value === 'string') return value;

    if (
      this.options.binary &&
      (
        value instanceof ArrayBuffer ||
        ArrayBuffer.isView(value) ||
        (typeof Blob !== 'undefined' && value instanceof Blob)
      )
    ) {
      return value;
    }

    if (value && typeof value === 'object') {
      const encoded = safeJsonStringify(value);
      return encoded === null ? String(value) : encoded;
    }

    return String(value ?? '');
  }

  _canWrite(flags = {}) {
    if (!this.ws || this.ws.readyState !== this._OPEN) return false;

    const buffered = Number(this.ws.bufferedAmount || 0);

    if (buffered > this.options.maxBufferedAmount) {
      this._metrics.backpressure++;
      this.emitLocal('backpressure', {
        bufferedAmount: buffered,
        maxBufferedAmount: this.options.maxBufferedAmount,
        volatile: flags.volatile === true
      });

      return false;
    }

    return true;
  }

  // ---------------------------------------------------------------------------
  // Offline queue
  // ---------------------------------------------------------------------------

  _queueJob(job) {
    const approx = this._jobSize(job);

    if (
      this.options.maxQueueMessages > 0 &&
      this._queue.length >= this.options.maxQueueMessages
    ) {
      return this._handleQueueOverflow(job, approx);
    }

    if (
      this.options.maxQueueBytes > 0 &&
      this._queueBytes + approx > this.options.maxQueueBytes
    ) {
      return this._handleQueueOverflow(job, approx);
    }

    this._queue.push(job);
    this._queueBytes += approx;
    this._metrics.queued++;

    this.emitLocal('queue', {
      size: this._queue.length,
      bytes: this._queueBytes,
      job
    });

    return false;
  }

  _handleQueueOverflow(job, bytes) {
    this._metrics.queueDropped++;

    if (this.options.queueOverflow === 'drop-newest') {
      this.emitLocal('queue:drop', {
        reason: 'drop-newest',
        job
      });

      return false;
    }

    if (this.options.queueOverflow === 'error') {
      this._error(createError('OFFLINE_QUEUE_FULL', 'offline queue is full'), {
        job
      });

      return false;
    }

    /**
     * drop-oldest default
     */
    const old = this._queue.shift();

    if (old) {
      this._queueBytes = Math.max(0, this._queueBytes - this._jobSize(old));
    }

    this._queue.push(job);
    this._queueBytes += bytes;

    this.emitLocal('queue:drop', {
      reason: 'drop-oldest',
      dropped: old,
      job
    });

    return false;
  }

  _flushQueue() {
    if (!this.connected || this._queue.length === 0) return 0;

    const queue = this._queue;
    this._queue = [];
    this._queueBytes = 0;

    let sent = 0;

    for (const job of queue) {
      if (!this.connected) {
        this._queueJob(job);
        continue;
      }

      if (this._sendJob(job)) sent++;
    }

    this.emitLocal('queue:flush', {
      sent,
      remaining: this._queue.length
    });

    return sent;
  }

  _jobSize(job) {
    if (job.type === 'raw') return byteLength(job.data);

    const encoded = safeJsonStringify([job.event, job.data, job.callback ? 'ack' : null]);
    return encoded ? byteLength(encoded) : 64;
  }

  clearQueue() {
    const dropped = this._queue.length;

    this._queue = [];
    this._queueBytes = 0;

    this.emitLocal('queue:clear', { dropped });

    return this;
  }

  // ---------------------------------------------------------------------------
  // Incoming packets
  // ---------------------------------------------------------------------------

  _onOpen() {
    this._clearConnectTimer();

    const wasReconnecting = this.state === RAW_SOCKET_STATE.RECONNECTING || this._connectAttempt > 0;

    this.state = RAW_SOCKET_STATE.OPEN;
    this.active = true;

    this._lastConnectAt = now();
    this._lastPongAt = this._lastConnectAt;

    this._metrics.connects++;
    if (wasReconnecting) {
      this._metrics.reconnects++;
      this.emitLocal('reconnect', this._connectAttempt);
    }

    this._connectAttempt = 0;

    this.emitLocal('connect');
    this.emitLocal('open');

    this._debug('connect:open', { url: this.io.uri });

    this._sendAuthIfNeeded();
    this._sendRecoveryIfNeeded();

    this._flushQueue();
    this._startHeartbeat();
  }

  _onClose(event = {}) {
    this._clearConnectTimer();
    this._stopHeartbeat();

    const code = event.code ?? 1006;
    const reason = event.reason || '';

    this.ws = null;
    this.state = RAW_SOCKET_STATE.CLOSED;
    this.active = false;

    this._lastDisconnectAt = now();
    this._metrics.disconnects++;

    this._rejectAllAcks(createError('DISCONNECTED', 'socket disconnected before ACK was received', {
      code,
      reason
    }));

    this.emitLocal('disconnect', event);
    this.emitLocal('close', event);

    this._debug('connect:close', { code, reason });

    if (!this._manualClose && this.options.reconnection) {
      this._scheduleReconnect();
    }
  }

  _onErrorEvent(event) {
    this._metrics.errors++;
    this.emitLocal('error', event);
    this._callHook('onError', event, { phase: 'websocket:error' });
  }

  _onMessage(message) {
    const value = message?.data;

    if (typeof value !== 'string') {
      this._metrics.packetsIn++;
      this._metrics.bytesIn += byteLength(value);
      this.emitLocal(this.options.binaryEvent, value);
      return;
    }

    this._metrics.bytesIn += byteLength(value);

    let packetObj;

    try {
      packetObj = unpack(value);
    } catch (error) {
      this._metrics.parseErrors++;
      this._error(error, {
        phase: 'unpack',
        raw: value
      });
      return;
    }

    this._lastPacketAt = now();
    this._metrics.packetsIn++;

    const { event, data, ackId } = packetObj;

    if (event === ACK_EVENT) {
      this._handleAck(data, ackId);
      return;
    }

    if (event === '__rn:hello' && data && typeof data === 'object') {
      this._handleHello(data);
    }

    if (event === '__rn:pong') {
      this._lastPongAt = now();
      this.emitLocal('heartbeat:pong', data);
      return;
    }

    if (event === '__rn:error') {
      this.emitLocal('server:error', data);
    }

    if (event === '__rn:disconnect') {
      this.emitLocal('server:disconnect', data);
      if (data?.code) this.disconnect(data.code, data.reason || 'Server disconnect');
      return;
    }

    const ack = ackId !== undefined && ackId !== null
      ? (reply) => this._sendAck(ackId, reply)
      : null;

    if (ack) this.emitLocal(event, data, ack);
    else this.emitLocal(event, data);
  }

  _handleHello(data) {
    if (data.id || data.sid) {
      this.id = data.id || data.sid;
      this.sid = this.id;
    }

    if (data.recovered !== undefined) {
      this.recovered = data.recovered === true;
    }

    if (data.recoveryToken) {
      this._recoveryToken = data.recoveryToken;
    }

    const routeFingerprint =
      data.routesFingerprint ||
      data.wsRoutesFingerprint ||
      data.routeFingerprint ||
      null;

    if (routeFingerprint) {
      this._routeRouter?.verifyFingerprint?.(routeFingerprint);
    }

    this.emitLocal('hello', data);
  }

  // ---------------------------------------------------------------------------
  // ACKs
  // ---------------------------------------------------------------------------

  _createAck(event, callback, flags = {}) {
    const ackId = ++this.ackCounter;
    const timeoutMs = toPositiveInt(flags.timeoutMs, this.options.ackTimeout);
    const errorFirst = flags.errorFirst === true;
    const createdAt = now();

    const timer = setTimeout(() => {
      const record = this.ackCallbacks.get(ackId);
      if (!record) return;

      this.ackCallbacks.delete(ackId);
      this._metrics.ackTimeouts++;

      const error = createError('ACK_TIMEOUT', `ACK timeout for event "${event}"`, {
        ackId,
        event,
        timeoutMs
      });

      if (record.errorFirst) {
        record.callback(error);
      }

      if (isFn(record.reject)) {
        record.reject(error);
      }

      this.emitLocal('ack:timeout', {
        ackId,
        event,
        timeoutMs
      });
    }, timeoutMs);

    timer.unref?.();

    this.ackCallbacks.set(ackId, {
      ackId,
      event,
      callback,
      reject: flags.reject,
      errorFirst,
      timer,
      createdAt
    });

    this._metrics.acksCreated++;

    return ackId;
  }

  _handleAck(dataField, ackIdField) {
    /**
     * Supports both:
     *   legacy:    ["__ack__", ackId, response]
     *   canonical: ["__ack__", response, ackId]
     */
    let ackId = ackIdField;
    let response = dataField;

    let record = this.ackCallbacks.get(ackId);

    if (!record && this.ackCallbacks.has(dataField)) {
      ackId = dataField;
      response = ackIdField;
      record = this.ackCallbacks.get(ackId);
    }

    const numeric = Number(ackId);
    if (!record && Number.isFinite(numeric)) {
      ackId = numeric;
      record = this.ackCallbacks.get(ackId);
    }

    if (!record) {
      this.emitLocal('ack:unknown', {
        ackId: ackIdField,
        data: dataField
      });
      return;
    }

    this.ackCallbacks.delete(ackId);
    clearTimeout(record.timer);

    this._metrics.acksResolved++;

    if (record.errorFirst) {
      record.callback(null, response);
    } else {
      record.callback(response);
    }

    this.emitLocal('ack', {
      ackId,
      event: record.event,
      ageMs: now() - record.createdAt
    });
  }

  _sendAck(ackId, response) {
    if (!this.connected || !this.ws) return false;

    let encoded;

    try {
      encoded = packAck(ackId, response, this.options.ackLayout);
    } catch (error) {
      this._error(error, { phase: 'ack:pack' });
      return false;
    }

    try {
      this.ws.send(encoded);
      this._metrics.packetsOut++;
      this._metrics.bytesOut += byteLength(encoded);
      return true;
    } catch (error) {
      this._error(error, { phase: 'ack:send' });
      return false;
    }
  }

  _clearAck(ackId, error = null) {
    const record = this.ackCallbacks.get(ackId);
    if (!record) return false;

    clearTimeout(record.timer);
    this.ackCallbacks.delete(ackId);

    if (error && isFn(record.reject)) {
      record.reject(error);
    }

    return true;
  }

  _rejectAllAcks(error) {
    for (const [ackId, record] of Array.from(this.ackCallbacks.entries())) {
      clearTimeout(record.timer);

      if (isFn(record.reject)) {
        record.reject(error);
      }

      this.ackCallbacks.delete(ackId);
    }
  }

  // ---------------------------------------------------------------------------
  // Reconnection
  // ---------------------------------------------------------------------------

  _scheduleReconnect() {
    if (this._manualClose || !this.options.reconnection) return;

    if (this._connectAttempt >= this.options.reconnectionAttempts) {
      this.emitLocal('reconnect_failed');
      return;
    }

    this._connectAttempt++;
    this.state = RAW_SOCKET_STATE.RECONNECTING;

    const delay = this._reconnectDelay(this._connectAttempt);

    this._metrics.reconnectAttempts++;

    this.emitLocal('reconnect_attempt', this._connectAttempt, delay);
    this.emitLocal('reconnecting', this._connectAttempt, delay);

    this._clearReconnectTimer();

    this._reconnectTimer = setTimeout(() => {
      this._reconnectTimer = null;
      this.connect();
    }, delay);

    this._reconnectTimer.unref?.();
  }

  _reconnectDelay(attempt) {
    const base = Math.min(
      this.options.reconnectionDelayMax,
      this.options.reconnectionDelay * Math.pow(2, Math.max(0, attempt - 1))
    );

    const jitter = base * this.options.randomizationFactor * Math.random();

    return Math.floor(base + jitter);
  }

  _clearReconnectTimer() {
    if (this._reconnectTimer) {
      clearTimeout(this._reconnectTimer);
      this._reconnectTimer = null;
    }
  }

  _clearConnectTimer() {
    if (this._connectTimer) {
      clearTimeout(this._connectTimer);
      this._connectTimer = null;
    }
  }

  // ---------------------------------------------------------------------------
  // Heartbeat / auth / recovery
  // ---------------------------------------------------------------------------

  _startHeartbeat() {
    this._stopHeartbeat();

    if (!this.options.heartbeat) return;

    this._heartbeatTimer = setInterval(() => {
      if (!this.connected) return;

      this._lastHeartbeatAt = now();

      this.emitWithAck(
        this.options.heartbeatEvent,
        { t: this._lastHeartbeatAt },
        { timeoutMs: this.options.heartbeatTimeoutMs }
      )
        .then((reply) => {
          this._lastPongAt = now();
          this.emitLocal('heartbeat:pong', reply);
        })
        .catch((error) => {
          this._metrics.heartbeatTimeouts++;
          this.emitLocal('heartbeat:timeout', error);

          try {
            this.ws?.close?.(4000, 'Heartbeat timeout');
          } catch {}
        });
    }, this.options.heartbeatIntervalMs);

    this._heartbeatTimer.unref?.();
  }

  _stopHeartbeat() {
    if (this._heartbeatTimer) {
      clearInterval(this._heartbeatTimer);
      this._heartbeatTimer = null;
    }

    if (this._heartbeatTimeoutTimer) {
      clearTimeout(this._heartbeatTimeoutTimer);
      this._heartbeatTimeoutTimer = null;
    }
  }

  _sendAuthIfNeeded() {
    if (!this.options.authOnConnect) return;
    if (this.options.authTransport !== 'message') return;

    const auth = resolveMaybeSync(this.auth, this);
    if (!auth) return;

    this.systemEmit(this.options.authEvent, auth, (reply) => {
      this.emitLocal('auth', reply);
    });
  }

  _sendRecoveryIfNeeded() {
    if (!this.options.recovery) return;

    this.systemEmit(this.options.recoveryEvent, {
      token: this._recoveryToken,
      id: this.id,
      sid: this.sid
    }, (reply) => {
      if (reply?.ok && reply.recoveryToken) {
        this._recoveryToken = reply.recoveryToken;
      }

      if (reply?.recovered !== undefined) {
        this.recovered = reply.recovered === true;
      }

      this.emitLocal('recovery', reply);
    });
  }

  systemEmit(event, data, callback) {
    return this._emitWithFlags(event, data, callback, {
      system: true
    });
  }

  setAuth(auth) {
    this.auth = auth;
    this.options.auth = auth;
    return this;
  }

  setRecoveryToken(token) {
    this._recoveryToken = token;
    return this;
  }

  getRecoveryToken() {
    return this._recoveryToken;
  }

  // ---------------------------------------------------------------------------
  // Namespace / URL helpers
  // ---------------------------------------------------------------------------

  of(namespace, options = {}) {
    const nsp = String(namespace || '/');

    const nextOptions = {
      ...this.options,
      ...(options || {}),
      namespace: nsp
    };

    return new RawSocketClient(this.url, nextOptions);
  }

  namespace(namespace, options = {}) {
    return this.of(namespace, options);
  }

  // ---------------------------------------------------------------------------
  // Optional browser WebSocket routing
  // ---------------------------------------------------------------------------

  useRoutes(definition, options = {}) {
    if (!this._routeRouter) {
      this._routeRouter = new ClientWsRouter({
        socket: this,
        ...(this.options.routeOptions || {}),
        ...(options || {}),
      });
    } else if (options.manifest) {
      this._routeRouter.loadManifest(options.manifest, options);
    }

    if (definition) {
      this._routeRouter.mount(definition, options);
    }

    return this;
  }

  unuseRoutes() {
    this._routeRouter?.close?.();
    this._routeRouter = null;
    return this;
  }

  route(name, params = {}) {
    if (!this._routeRouter) {
      throw createError(
        'CLIENT_WS_ROUTES_NOT_MOUNTED',
        'No WebSocket client routes have been mounted.',
        {
          route: String(name || ''),
        },
      );
    }

    return this._routeRouter.route(name, params);
  }

  hasRoute(name) {
    return this._routeRouter?.has?.(name) === true;
  }

  routeList(options = {}) {
    return this._routeRouter?.list?.(options) || [];
  }

  routeSnapshot() {
    return this._routeRouter?.snapshot?.() || null;
  }

  routeHealth() {
    return this._routeRouter?.health?.() || {
      ok: true,
      mounted: false,
      attached: false,
      routes: 0,
      contracts: 0,
      at: now(),
    };
  }

  // ---------------------------------------------------------------------------
  // Observability
  // ---------------------------------------------------------------------------

  snapshot() {
    return {
      version: RAW_SOCKET_CLIENT_VERSION,
      url: this.url,
      uri: this.io.uri,
      state: this.state,
      connected: this.connected,
      disconnected: this.disconnected,
      active: this.active,
      recovered: this.recovered,
      id: this.id,
      sid: this.sid,

      bufferedAmount: this.bufferedAmount,

      queue: {
        messages: this._queue.length,
        bytes: this._queueBytes,
        maxMessages: this.options.maxQueueMessages,
        maxBytes: this.options.maxQueueBytes
      },

      ack: {
        pending: this.ackCallbacks.size,
        nextId: this.ackCounter + 1
      },

      reconnect: {
        attempt: this._connectAttempt,
        enabled: this.options.reconnection,
        maxAttempts: this.options.reconnectionAttempts
      },

      heartbeat: {
        enabled: this.options.heartbeat,
        lastHeartbeatAt: this._lastHeartbeatAt,
        lastPongAt: this._lastPongAt
      },

      timing: {
        lastConnectAt: this._lastConnectAt,
        lastDisconnectAt: this._lastDisconnectAt,
        lastPacketAt: this._lastPacketAt
      },

      routes: this._routeRouter?.snapshot?.() || null,

      metrics: { ...this._metrics }
    };
  }

  metrics() {
    return this.snapshot();
  }

  health() {
    const queuePressure = this.options.maxQueueMessages > 0
      ? this._queue.length / this.options.maxQueueMessages
      : 0;

    const bufferedPressure = this.options.maxBufferedAmount > 0
      ? this.bufferedAmount / this.options.maxBufferedAmount
      : 0;

    return {
      ok: this.connected && queuePressure < 0.9 && bufferedPressure < 0.9,
      connected: this.connected,
      state: this.state,
      queuePressure,
      bufferedPressure,
      pendingAcks: this.ackCallbacks.size,
      at: now()
    };
  }

  compat() {
    return {
      client: 'RawSocketClient',
      version: RAW_SOCKET_CLIENT_VERSION,
      apiCompatibility: 'socket.io-client-like ergonomic API',
      behavioralCompatibility: 'similar reconnect/ack/events where RawNode protocol supports it',
      wireCompatibility: 'RawNode-native; not official Socket.IO/Engine.IO wire protocol',
      supported: {
        connect: true,
        disconnect: true,
        emit: true,
        emitWithAck: true,
        timeoutEmit: true,
        volatileEmit: true,
        reconnect: true,
        auth: true,
        offlineQueue: true,
        roomsHelpers: 'application-level helper events',
        clientRouting: true,
        namedRoutes: true,
        routeManifests: true
      },
      different: {
        officialSocketIoWireProtocol: false,
        longPollingFallback: false,
        engineIoHandshake: false,
        browserCustomHeaders: false
      }
    };
  }

  migrationGuide() {
    return [
      ['io(url, options)', 'io(url, options) from RawSocketClient module'],
      ['socket.emit(event, data, ack)', 'socket.emit(event, data, ack)'],
      ['socket.timeout(ms).emit(...)', 'socket.timeout(ms).emit(...)'],
      ['socket.volatile.emit(...)', 'socket.volatile.emit(...)'],
      ['socket.auth', 'socket.auth / socket.setAuth(auth)'],
      ['socket.connected', 'socket.connected'],
      ['socket.io.opts', 'socket.io.opts'],
      ['namespaces', 'socket.of(namespace) or constructor query namespace'],
      ['rooms', 'socket.join(room) / socket.leave(room) helper events'],
      ['reconnection', 'reconnection options with exponential backoff + jitter'],
      ['wire protocol', 'RawNode [event,data,ackId?], not Socket.IO protocol'],
      ['named client routes', 'socket.useRoutes(...); socket.route(name).request(payload)']
    ];
  }

  _debug(message, details = null) {
    if (!this.options.debug) return;

    this.emitLocal('debug', message, details);

    this._callHook('onDebug', message, details);
  }

  _metric(name, value = 1, tags = {}) {
    this._callHook('onMetric', name, value, tags);
  }

  _error(error, details = null) {
    this._metrics.errors++;

    this.emitLocal('error', error, details);
    this._callHook('onError', error, details);
  }

  _callHook(name, ...args) {
    const fn = this.options[name];

    if (!isFn(fn)) return;

    try {
      fn(...args, this);
    } catch {
      // ignore hook failures
    }
  }
}

export function io(url, options = {}) {
  return new RawSocketClient(url, options);
}

export function connect(url, options = {}) {
  return io(url, options);
}

export default RawSocketClient;

if (typeof window !== 'undefined') {
  try {
    window.RawSocketClient = window.RawSocketClient || RawSocketClient;
    window.rawnodeSocket = window.rawnodeSocket || io;
  } catch {
    // ignore readonly globals
  }
}
