// resources/assets/js/rawFetch.js
// Enterprise browser-only WebSocket client wrapper used by resources/assets/js/live.js
// Zero dependencies. Backward-compatible with the original WebSocketClient API.
"use strict";

const DEFAULTS = Object.freeze({
  reconnect: true,
  reconnectDelay: 500,
  maxReconnectDelay: 5000,
  reconnectFactor: 1.5,
  reconnectJitter: 0.18,
  maxReconnectAttempts: 1_000_000,
  parseJson: true,
  binaryType: undefined,
  protocols: undefined,
  queue: {
    maxPackets: 1000,
    maxBytes: 2 * 1024 * 1024,
    overflow: "drop-oldest", // drop-oldest | drop-new | error
  },
});

const WS_OPEN = 1;
const WS_CONNECTING = 0;
const WS_CLOSING = 2;
const WS_CLOSED = 3;

function now() {
  try { return performance.now(); } catch { return Date.now(); }
}

function byteLength(value) {
  if (value == null) return 0;
  if (typeof value === "string") {
    try { return new TextEncoder().encode(value).byteLength; } catch { return value.length * 2; }
  }
  if (value instanceof ArrayBuffer) return value.byteLength;
  if (typeof Blob !== "undefined" && value instanceof Blob) return value.size;
  if (ArrayBuffer.isView(value)) return value.byteLength;
  try { return byteLength(JSON.stringify(value)); } catch { return 1024; }
}

function clampPositiveNumber(value, fallback) {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? n : fallback;
}

function queueOptions(opts = {}) {
  const q = opts.queue && typeof opts.queue === "object" ? opts.queue : {};
  return {
    maxPackets: Math.trunc(clampPositiveNumber(q.maxPackets ?? opts.maxQueuePackets, DEFAULTS.queue.maxPackets)),
    maxBytes: Math.trunc(clampPositiveNumber(q.maxBytes ?? opts.maxQueueBytes, DEFAULTS.queue.maxBytes)),
    overflow: q.overflow === "drop-new" || q.overflow === "drop-oldest" || q.overflow === "error"
      ? q.overflow
      : DEFAULTS.queue.overflow,
  };
}

function safeJsonParse(raw) {
  if (typeof raw !== "string") return raw;
  try { return JSON.parse(raw); } catch { return raw; }
}

function normalizeCloseReason(event) {
  if (!event) return null;
  return {
    code: event.code,
    reason: event.reason,
    wasClean: event.wasClean,
  };
}

export class WebSocketClient {
  constructor(url, opts = {}) {
    this.url = String(url || "");
    this.opts = { ...DEFAULTS, ...(opts || {}) };
    this.opts.queue = queueOptions(opts || {});
    this.ws = null;

    this._handlers = {
      open: new Set(),
      close: new Set(),
      message: new Set(),
      error: new Set(),
      reconnect: new Set(),
      reconnecting: new Set(),
      state: new Set(),
      queued: new Set(),
      drain: new Set(),
      backpressure: new Set(),
      rawmessage: new Set(),
    };

    this._queue = [];
    this._queueBytes = 0;
    this._reconnect = opts.reconnect !== false;
    this._closedByUser = false;
    this._reconnectDelay = clampPositiveNumber(opts.reconnectDelay, DEFAULTS.reconnectDelay);
    this._baseReconnectDelay = this._reconnectDelay;
    this._maxReconnectDelay = clampPositiveNumber(opts.maxReconnectDelay ?? opts.reconnectMaxDelay, DEFAULTS.maxReconnectDelay);
    this._reconnectFactor = clampPositiveNumber(opts.reconnectFactor, DEFAULTS.reconnectFactor);
    this._reconnectJitter = Math.max(0, Number.isFinite(Number(opts.reconnectJitter)) ? Number(opts.reconnectJitter) : DEFAULTS.reconnectJitter);
    this._maxReconnectAttempts = Math.trunc(clampPositiveNumber(opts.maxReconnectAttempts, DEFAULTS.maxReconnectAttempts));
    this._attempts = 0;
    this._timer = null;
    this._state = "cold";
    this._lastOpenAt = 0;
    this._lastCloseAt = 0;

    this._metrics = {
      createdAt: Date.now(),
      opens: 0,
      closes: 0,
      reconnects: 0,
      messagesIn: 0,
      messagesOut: 0,
      bytesIn: 0,
      bytesOut: 0,
      queued: 0,
      dropped: 0,
      sendErrors: 0,
      parseErrors: 0,
      lastError: null,
    };
  }

  on(event, fn) {
    if (!this._handlers[event]) this._handlers[event] = new Set();
    if (typeof fn === "function") this._handlers[event].add(fn);
    return this;
  }

  off(event, fn) {
    const set = this._handlers[event];
    if (!set) return this;
    if (fn) set.delete(fn);
    else set.clear();
    return this;
  }

  once(event, fn) {
    if (typeof fn !== "function") return this;
    const off = (...args) => {
      this.off(event, off);
      fn(...args);
    };
    return this.on(event, off);
  }

  _emit(event, ...args) {
    const set = this._handlers[event];
    if (!set || !set.size) return;
    for (const fn of Array.from(set)) {
      try { fn(...args); } catch (_) {}
    }
  }

  _setState(state, detail = {}) {
    if (this._state === state) return;
    const previous = this._state;
    this._state = state;
    this._emit("state", { state, previous, client: this, ...detail });
  }

  connect(url = undefined) {
    if (url) this.url = String(url);
    this._closedByUser = false;

    if (this.ws && (this.ws.readyState === WS_OPEN || this.ws.readyState === WS_CONNECTING)) return this;

    this._openWs();
    return this;
  }

  _openWs() {
    if (this._closedByUser) return;
    if (!this.url) {
      const err = new Error("WebSocketClient requires a URL.");
      this._metrics.lastError = err.message;
      this._emit("error", err);
      return;
    }

    const WebSocketCtor = this.opts.WebSocket || this.opts.WebSocketCtor || (typeof WebSocket !== "undefined" ? WebSocket : null);
    if (!WebSocketCtor) {
      const err = new Error("WebSocket is not available in this environment.");
      this._metrics.lastError = err.message;
      this._emit("error", err);
      return;
    }

    this._setState(this._attempts > 0 ? "reconnecting" : "connecting", { attempt: this._attempts });

    let socket;
    try {
      socket = this.opts.protocols
        ? new WebSocketCtor(this.url, this.opts.protocols)
        : new WebSocketCtor(this.url);
    } catch (error) {
      this._metrics.lastError = error?.message || String(error);
      this._emit("error", error);
      this._scheduleReconnect({ error });
      return;
    }

    this.ws = socket;

    if (this.opts.binaryType && "binaryType" in socket) {
      try { socket.binaryType = this.opts.binaryType; } catch (_) {}
    }

    socket.addEventListener("open", (event) => {
      this._attempts = 0;
      this._reconnectDelay = this._baseReconnectDelay;
      this._lastOpenAt = Date.now();
      this._metrics.opens++;
      this._setState("open");
      this._flushQueue();
      this._emit("open", event, this);
    });

    socket.addEventListener("close", (event) => {
      this._lastCloseAt = Date.now();
      this._metrics.closes++;
      this._setState(this._closedByUser ? "closed" : "offline", normalizeCloseReason(event) || {});
      this._emit("close", event, this);

      if (!this._closedByUser && this._reconnect) this._scheduleReconnect(event);
    });

    socket.addEventListener("error", (event) => {
      this._metrics.lastError = event?.message || event?.type || "websocket error";
      this._emit("error", event, this);
    });

    socket.addEventListener("message", (event) => {
      const raw = event.data;
      this._metrics.messagesIn++;
      this._metrics.bytesIn += byteLength(raw);
      this._emit("rawmessage", raw, event, this);

      if (this.opts.parseJson !== false && typeof raw === "string") {
        try {
          this._emit("message", JSON.parse(raw), event, this);
          return;
        } catch {
          this._metrics.parseErrors++;
          this._emit("message", raw, event, this);
          return;
        }
      }

      this._emit("message", this.opts.parseJson === false ? raw : safeJsonParse(raw), event, this);
    });
  }

  _scheduleReconnect(reason = {}) {
    if (this._closedByUser || !this._reconnect) return;
    if (this._attempts >= this._maxReconnectAttempts) {
      this._setState("failed", { attempts: this._attempts, reason });
      return;
    }

    this._attempts++;
    this._metrics.reconnects++;

    const baseDelay = Math.min(this._reconnectDelay, this._maxReconnectDelay);
    const jitter = baseDelay * this._reconnectJitter * (Math.random() * 2 - 1);
    const delay = Math.max(0, Math.trunc(baseDelay + jitter));

    this._reconnectDelay = Math.min(this._reconnectDelay * this._reconnectFactor, this._maxReconnectDelay);
    clearTimeout(this._timer);

    const detail = { attempt: this._attempts, delay, reason, client: this };
    this._emit("reconnecting", detail);
    this._emit("reconnect", detail);

    this._timer = setTimeout(() => this._openWs(), delay);
  }

  _encode(packet) {
    if (typeof packet === "string" || packet instanceof ArrayBuffer) return packet;
    if (typeof Blob !== "undefined" && packet instanceof Blob) return packet;
    if (ArrayBuffer.isView(packet)) return packet;
    return JSON.stringify(packet);
  }

  _enqueue(data, bytes) {
    const cfg = this.opts.queue || DEFAULTS.queue;
    if (cfg.maxPackets <= 0 || cfg.maxBytes <= 0 || bytes > cfg.maxBytes) {
      this._metrics.dropped++;
      this._emit("backpressure", { reason: "too-large", bytes, maxBytes: cfg.maxBytes, client: this });
      return false;
    }

    while ((this._queue.length >= cfg.maxPackets || this._queueBytes + bytes > cfg.maxBytes) && this._queue.length) {
      if (cfg.overflow === "drop-new" || cfg.overflow === "error") {
        this._metrics.dropped++;
        this._emit("backpressure", { reason: cfg.overflow, dropped: "new", bytes, client: this });
        if (cfg.overflow === "error") this._emit("error", new Error("WebSocket send queue overflow."), this);
        return false;
      }

      const dropped = this._queue.shift();
      this._queueBytes -= dropped?.bytes || 0;
      this._metrics.dropped++;
      this._emit("backpressure", { reason: cfg.overflow, dropped: "oldest", bytes: dropped?.bytes || 0, client: this });
    }

    this._queue.push({ data, bytes, queuedAt: now() });
    this._queueBytes += bytes;
    this._metrics.queued++;
    this._emit("queued", { bytes, queuedPackets: this._queue.length, queuedBytes: this._queueBytes, client: this });
    return true;
  }

  _flushQueue() {
    if (!this.isOpen() || !this._queue.length) return false;

    let flushed = 0;
    while (this._queue.length && this.isOpen()) {
      const entry = this._queue.shift();
      this._queueBytes -= entry.bytes || 0;
      try {
        this.ws.send(entry.data);
        this._metrics.messagesOut++;
        this._metrics.bytesOut += entry.bytes || 0;
        flushed++;
      } catch (error) {
        this._metrics.sendErrors++;
        this._metrics.lastError = error?.message || String(error);
        this._queue.unshift(entry);
        this._queueBytes += entry.bytes || 0;
        this._emit("error", error, this);
        break;
      }
    }

    if (flushed) this._emit("drain", { flushed, queuedPackets: this._queue.length, queuedBytes: this._queueBytes, client: this });
    return flushed > 0;
  }

  send(packet) {
    let data;
    try {
      data = this._encode(packet);
    } catch (error) {
      this._metrics.sendErrors++;
      this._metrics.lastError = error?.message || String(error);
      this._emit("error", error, this);
      return false;
    }

    const bytes = byteLength(data);

    if (this.isOpen()) {
      try {
        this.ws.send(data);
        this._metrics.messagesOut++;
        this._metrics.bytesOut += bytes;
        return true;
      } catch (error) {
        this._metrics.sendErrors++;
        this._metrics.lastError = error?.message || String(error);
        this._emit("error", error, this);
        return this._enqueue(data, bytes);
      }
    }

    return this._enqueue(data, bytes);
  }

  rawSend(packet) {
    return this.send(packet);
  }

  emit(event, data) {
    return this.send([String(event), data]);
  }

  ping(data = { t: Date.now() }) {
    return this.emit("ping", data);
  }

  isOpen() {
    return !!this.ws && this.ws.readyState === WS_OPEN;
  }

  isConnecting() {
    return !!this.ws && this.ws.readyState === WS_CONNECTING;
  }

  get readyState() {
    return this.ws ? this.ws.readyState : WS_CLOSED;
  }

  get state() {
    return this._state;
  }

  status() {
    return {
      url: this.url,
      state: this._state,
      readyState: this.readyState,
      connected: this.isOpen(),
      reconnect: this._reconnect,
      reconnectAttempts: this._attempts,
      queue: {
        packets: this._queue.length,
        bytes: this._queueBytes,
        maxPackets: this.opts.queue.maxPackets,
        maxBytes: this.opts.queue.maxBytes,
        overflow: this.opts.queue.overflow,
      },
      openedAt: this._lastOpenAt || null,
      closedAt: this._lastCloseAt || null,
    };
  }

  stats() {
    return {
      ...this._metrics,
      uptimeMs: Date.now() - this._metrics.createdAt,
      status: this.status(),
    };
  }

  reconnect() {
    this._closedByUser = false;
    clearTimeout(this._timer);
    try {
      if (this.ws && (this.ws.readyState === WS_OPEN || this.ws.readyState === WS_CONNECTING)) {
        this.ws.close(4000, "client reconnect");
        return this;
      }
    } catch (_) {}
    this._openWs();
    return this;
  }

  close(code = 1000, reason = "client close") {
    this._closedByUser = true;
    clearTimeout(this._timer);
    this._setState("closing");
    try { this.ws?.close?.(code, reason); } catch (_) {}
    return this;
  }

  disconnect(code = 1000, reason = "client disconnect") {
    return this.close(code, reason);
  }

  destroy() {
    this.close();
    this._queue.length = 0;
    this._queueBytes = 0;
    for (const set of Object.values(this._handlers)) set.clear();
  }
}

export function createWebSocketClient(url, opts = {}) {
  return new WebSocketClient(url, opts);
}