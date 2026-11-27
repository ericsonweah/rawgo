'use strict';

import { safeClone } from './safe.js';

export class ClientWsRequest {
  constructor(options = {}) {
    this.id = options.id || createRequestId(options.socket, options.sequence);
    this.event = String(
      options.event ||
      options.route?.eventValue ||
      options.route?.kind ||
      'event',
    );
    this.payload = options.payload;
    this.body = options.payload;
    this.socket = options.socket || null;
    this.namespace = options.namespace || options.route?.namespaceValue || '/';
    this.route = options.route || null;
    this.params = options.params || Object.create(null);
    this.signal = options.signal || null;
    this.app = options.app || null;
    this.container = options.container || this.app?.container || null;
    this.context = options.context || Object.create(null);
    this.receivedAt = options.receivedAt || Date.now();
    this.connected = this.socket?.connected === true;
    this.recovered = this.socket?.recovered === true;
    this.socketId = this.socket?.id || this.socket?.sid || null;
    this.user = options.user ?? this.socket?.data?.user ?? null;
    this.tenant = options.tenant ?? this.socket?.data?.tenant ?? null;
  }

  get routeName() {
    return this.route?.nameValue || this.route?.routeName || null;
  }

  input(key, fallback = undefined) {
    if (
      this.payload &&
      typeof this.payload === 'object' &&
      !Array.isArray(this.payload) &&
      key in this.payload
    ) {
      return this.payload[key];
    }

    return fallback;
  }

  param(key, fallback = undefined) {
    return key in this.params ? this.params[key] : fallback;
  }

  abortReason() {
    return this.signal?.aborted ? this.signal.reason : null;
  }

  safe() {
    return safeClone({
      id: this.id,
      event: this.event,
      namespace: this.namespace,
      route: this.routeName,
      params: this.params,
      connected: this.connected,
      recovered: this.recovered,
      socketId: this.socketId,
      receivedAt: this.receivedAt,
    });
  }
}

function createRequestId(socket, sequence = 0) {
  return [
    socket?.id || socket?.sid || 'ws-client',
    Date.now(),
    Number(sequence) || 0,
  ].join(':');
}

export default ClientWsRequest;
