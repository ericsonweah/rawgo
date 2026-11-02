'use strict';

import { createWSClient } from './ws/client.js';

// Stable compatibility facades; importing never constructs a transport or chooses a service URL.
let client = null;
const listeners = new Map();
const unavailable = () => Object.assign(new Error('Socket is not configured. Call configureSocket({ url, WebSocket or createWebSocket }).'), { code: 'SOCKET_NOT_CONFIGURED' });

export function configureSocket(options = {}) {
  // Validate/create the replacement without disturbing the current client if options are invalid.
  const next = createWSClient({ ...options, autoConnect: false });
  try {
    for (const [event, callbacks] of listeners) for (const callback of callbacks) next.core.on(event, callback);
    if (options.autoConnect !== false) next.connect();
  } catch (error) { next.close('configuration failed'); throw error; }
  const previous = client;
  client = next;
  previous?.close('socket reconfigured');
  return next;
}

export function getSocketClient() { return client; }
export function closeSocket(reason = 'socket closed') {
  const previous = client;
  client = null;
  listeners.clear();
  previous?.close(reason);
}

export const socket = Object.freeze({
  on(event, callback) {
    if (typeof callback !== 'function') throw new TypeError('Socket listener must be a function.');
    const key = String(event);
    if (!listeners.has(key)) listeners.set(key, new Set());
    listeners.get(key).add(callback);
    client?.core.on(key, callback);
    return () => socket.off(key, callback);
  },
  off(event, callback) {
    const key = String(event);
    const callbacks = listeners.get(key);
    callbacks?.delete(callback);
    if (callbacks?.size === 0) listeners.delete(key);
    client?.core.off(key, callback);
  },
  emit(event, data, wantsAck = false) {
    if (!client) throw unavailable();
    return client.core.emit(event, data, wantsAck);
  },
  connect() { if (!client) throw unavailable(); return client.connect(); },
  close: closeSocket,
  configure: configureSocket,
  snapshot() { return client?.snapshot() || Object.freeze({ state: 'unconfigured', queuedPackets: 0, queuedBytes: 0, pendingAcks: 0, closed: true }); },
});

export const io = Object.freeze({
  join: (channel) => socket.emit('channel:subscribe', { name: channel }),
  on: (event, callback) => socket.on(event, callback),
  off: (event, callback) => socket.off(event, callback),
  emit: (channel, event, data) => socket.emit('channel:emit', { name: channel, event, data }),
  configure: configureSocket,
  close: closeSocket,
});

export { createWSClient };
