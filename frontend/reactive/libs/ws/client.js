'use strict';

import { liveBus as defaultLiveBus } from '../live/LiveBus.js';
import { QoSManager } from './qos/QoSManager.js';

const failure = (message, code) => Object.assign(new Error(message), { code });

/** Native WebSocket client with explicit URL, injectable transport, bounded buffering and owned teardown. */
export function createWSClient(options = {}) {
  const { url, protocols, live = false, qos = [] } = options;
  if (url == null || String(url).trim() === '') throw new TypeError('createWSClient requires an explicit url.');
  const listeners = new Map();
  const pending = new Map();
  const queue = [];
  const qosManager = new QoSManager();
  for (const plugin of qos) qosManager.use(plugin);
  const bus = options.liveBus || defaultLiveBus;
  const timers = options.timers || globalThis;
  const maximumPackets = Math.max(1, Number(options.maxQueuedPackets) || 1000);
  const maximumBytes = Math.max(1, Number(options.maxQueuedBytes) || 1024 * 1024);
  const maximumMessageBytes = Math.max(1, Number(options.maxMessageBytes) || 1024 * 1024);
  const maximumPendingAcks = Math.max(1, Number(options.maxPendingAcks) || 1024);
  const reconnectDelayMs = Math.max(0, Number(options.reconnectDelayMs ?? 3000));
  const ackTimeoutMs = Math.max(1, Number(options.ackTimeoutMs) || 1500);
  let ws = null;
  let reconnectTimer = null;
  let closed = false;
  let generation = 0;
  let sequence = 0;
  let queuedBytes = 0;
  let state = 'idle';
  let abortListener = null;
  const byteLength = (value) => new TextEncoder().encode(String(value)).byteLength;

  function report(error) {
    try { options.onError?.(error); } catch {}
    dispatch('error', error);
    if (live) bus.emit?.('live:error', error);
  }
  function dispatch(event, ...args) {
    for (const listener of [...(listeners.get(String(event)) || [])]) {
      try { listener(...args); } catch (error) { try { options.onError?.(error); } catch {} }
    }
  }
  function clearReconnect() {
    if (reconnectTimer !== null) timers.clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  function rejectPending(id, error) {
    const record = pending.get(id);
    if (!record) return;
    pending.delete(id);
    timers.clearTimeout(record.timer);
    for (let index = queue.length - 1; index >= 0; index--) {
      if (queue[index].packet.id === id) queuedBytes -= queue.splice(index, 1)[0].bytes;
    }
    record.reject(error);
  }
  function sendNow(record) {
    if (qosManager.send(record.packet, { client, core, retry: (packet) => send(packet) }) === false) return false;
    ws.send(JSON.stringify(record.packet));
    return true;
  }
  function send(packet) {
    if (closed) throw failure('WebSocket client is closed.', 'SOCKET_CLOSED');
    const bytes = byteLength(JSON.stringify(packet));
    if (bytes > maximumMessageBytes) throw failure('WebSocket packet exceeds maxMessageBytes.', 'SOCKET_MESSAGE_TOO_LARGE');
    const record = { packet, bytes };
    if (state === 'open' && ws?.readyState === 1) return sendNow(record);
    if (options.offline === false) return false;
    if (queue.length >= maximumPackets || queuedBytes + bytes > maximumBytes) throw failure('WebSocket offline queue capacity exceeded.', 'SOCKET_QUEUE_FULL');
    queue.push(record);
    queuedBytes += bytes;
    return true;
  }
  function flush() {
    while (queue.length && state === 'open' && !closed && ws?.readyState === 1) {
      const record = queue.shift();
      queuedBytes -= record.bytes;
      try {
        if (!sendNow(record) && record.packet.id != null) rejectPending(record.packet.id, failure('WebSocket packet was vetoed by a plugin.', 'SOCKET_SEND_REJECTED'));
      } catch (error) { if (record.packet.id != null) rejectPending(record.packet.id, error); report(error); }
    }
  }
  function receive(packet) {
    if (closed || packet == null) return;
    qosManager.ack(packet, { client, core });
    const ackId = packet.t === 'a' ? packet.id : packet.ackId;
    if (ackId != null && pending.has(ackId)) {
      const record = pending.get(ackId);
      pending.delete(ackId);
      timers.clearTimeout(record.timer);
      record.resolve(Object.hasOwn(packet, 'd') ? packet.d : packet.data);
      return;
    }
    const event = Array.isArray(packet) ? packet[0] : (packet.n ?? packet.event);
    if (typeof event !== 'string') return;
    const data = Array.isArray(packet) ? packet[1] : (Object.hasOwn(packet, 'd') ? packet.d : packet.data);
    let replied = false;
    const reply = packet.id == null ? undefined : (value) => {
      if (replied || closed) return false;
      replied = true;
      return send({ t: 'a', id: packet.id, d: value });
    };
    dispatch(event, data, reply, packet);
    if (live) {
      bus.emit?.('live:after-receive', packet);
      if (event === 'dom:patch') {
        // The caller owns DOM execution; choose a direct injected patcher or the opt-in Live runtime bus.
        if (typeof options.applyPatch === 'function') options.applyPatch(data);
        else bus.emit?.('live:patch', data);
      }
    }
    if (options.autoAck === true && reply) reply();
  }
  async function decodeMessage(data, version) {
    try {
      let text = data;
      if (typeof data?.text === 'function') text = await data.text();
      else if (data instanceof ArrayBuffer || ArrayBuffer.isView(data)) text = new TextDecoder().decode(data);
      if (closed || version !== generation) return;
      if (typeof text !== 'string') throw failure('WebSocket message must contain JSON text.', 'SOCKET_INVALID_MESSAGE');
      if (byteLength(text) > maximumMessageBytes) throw failure('WebSocket message exceeds maxMessageBytes.', 'SOCKET_MESSAGE_TOO_LARGE');
      receive(JSON.parse(text));
    } catch (error) { if (!closed && version === generation) report(error); }
  }
  function connect() {
    if (closed) throw failure('WebSocket client is closed.', 'SOCKET_CLOSED');
    if (state === 'open' || state === 'connecting') return client;
    clearReconnect();
    const factory = options.createWebSocket || ((target, selectedProtocols) => {
      const Constructor = options.WebSocket || globalThis.WebSocket;
      if (typeof Constructor !== 'function') throw failure('WebSocket is unavailable; inject WebSocket or createWebSocket.', 'SOCKET_TRANSPORT_UNAVAILABLE');
      return new Constructor(target, selectedProtocols);
    });
    state = 'connecting';
    const version = ++generation;
    try {
      ws = factory(String(url), protocols);
      if (!ws || typeof ws.send !== 'function' || typeof ws.close !== 'function') throw new TypeError('WebSocket factory must return a socket with send() and close().');
    } catch (error) { state = 'idle'; throw error; }
    const socket = ws;
    socket.onopen = () => {
      if (closed || version !== generation) return;
      state = 'open';
      for (const plugin of qosManager.plugins) plugin.setReady?.(true, (packet) => send(packet));
      dispatch('connection', { status: 'connected' });
      if (live) bus.emit?.('live:connect', { client });
      flush();
    };
    socket.onmessage = (event) => { void decodeMessage(event.data, version); };
    socket.onerror = (error) => { if (!closed && version === generation) report(error); };
    socket.onclose = (event) => {
      if (closed || version !== generation) return;
      state = 'disconnected';
      for (const plugin of qosManager.plugins) plugin.setReady?.(false);
      dispatch('connection', { status: 'disconnected', event });
      if (live) bus.emit?.('live:disconnect', { client, event });
      if (options.reconnect !== false) {
        clearReconnect();
        const reconnect = () => {
          reconnectTimer = null;
          if (closed) return;
          try { connect(); } catch (error) {
            report(error);
            if (!closed) { reconnectTimer = timers.setTimeout(reconnect, reconnectDelayMs); reconnectTimer?.unref?.(); }
          }
        };
        reconnectTimer = timers.setTimeout(reconnect, reconnectDelayMs);
        reconnectTimer?.unref?.();
      }
    };
    return client;
  }
  function close(code = 1000, reason = 'client closed') {
    if (closed) return;
    if (typeof code === 'string') { reason = code; code = 1000; }
    closed = true;
    state = 'closed';
    generation++;
    clearReconnect();
    options.signal?.removeEventListener('abort', abortListener);
    const error = failure(String(reason), 'SOCKET_CLOSED');
    for (const id of [...pending.keys()]) rejectPending(id, error);
    queue.length = 0;
    queuedBytes = 0;
    if (ws) {
      ws.onopen = ws.onmessage = ws.onerror = ws.onclose = null;
      try { ws.close?.(code, String(reason)); } catch (error) { report(error); }
    }
    listeners.clear();
  }
  const core = {
    listeners, acks: pending,
    on(event, callback) {
      if (closed) throw failure('WebSocket client is closed.', 'SOCKET_CLOSED');
      if (typeof callback !== 'function') throw new TypeError('WebSocket listener must be a function.');
      const key = String(event);
      if (!listeners.has(key)) listeners.set(key, new Set());
      listeners.get(key).add(callback);
      return () => core.off(key, callback);
    },
    off(event, callback) { const set = listeners.get(String(event)); set?.delete(callback); if (set?.size === 0) listeners.delete(String(event)); },
    emit(event, data, wantsAck = false) {
      if (closed) throw failure('WebSocket client is closed.', 'SOCKET_CLOSED');
      if (wantsAck && pending.size >= maximumPendingAcks) return Promise.reject(failure('WebSocket pending acknowledgment capacity exceeded.', 'SOCKET_ACK_CAPACITY'));
      const id = wantsAck ? ++sequence : null;
      const packet = options.protocol === 'compact' ? { t: 'e', n: String(event), d: data, id } : { event: String(event), data, ...(wantsAck ? { id } : {}) };
      if (!wantsAck) return send(packet);
      return new Promise((resolve, reject) => {
        const timer = timers.setTimeout(() => {
          const error = failure('WebSocket acknowledgment timed out.', 'SOCKET_ACK_TIMEOUT');
          rejectPending(id, error);
          try { qosManager.timeout(packet, { client, core }); } catch (error) { report(error); }
        }, ackTimeoutMs);
        timer?.unref?.();
        pending.set(id, { resolve, reject, timer });
        try { if (!send(packet)) rejectPending(id, failure('WebSocket packet was not accepted.', 'SOCKET_SEND_REJECTED')); }
        catch (error) { rejectPending(id, error); }
      });
    },
    receive, send,
  };
  const client = {
    core, connect, close, flush,
    usePlugin(plugin) { qosManager.use(plugin); return client; },
    get socket() { return ws; },
    get state() { return state; },
    snapshot() { return Object.freeze({ state, queuedPackets: queue.length, queuedBytes, pendingAcks: pending.size, closed }); },
  };
  if (options.signal) {
    abortListener = () => close('aborted');
    if (options.signal.aborted) close('aborted');
    else options.signal.addEventListener('abort', abortListener, { once: true });
  }
  if (options.autoConnect !== false && !closed) {
    try { connect(); } catch (error) { close('connection setup failed'); throw error; }
  }
  return client;
}

/** Preserved historical secondary factory name; compact packets, QoS and Live remain available. */
export function createWSClientasdfdsaf(options = {}) {
  return createWSClient({ ...options, protocol: 'compact' });
}
