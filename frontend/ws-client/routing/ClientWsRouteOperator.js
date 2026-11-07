'use strict';

import ClientWsRoutePattern from './ClientWsRoutePattern.js';
import {
  ClientWsAckRequiredError,
  ClientWsNamespaceMismatchError,
  ClientWsPayloadTooLargeError,
  ClientWsRouteDirectionError,
  ClientWsRouteError,
} from './errors/ClientWsRouteError.js';
import {
  estimateBytes,
  normalizeNamespace,
} from './safe.js';

export class ClientWsRouteOperator {
  constructor(router, descriptor, params = {}, flags = {}) {
    this.router = router;
    this.socket = router.socket;
    this.descriptor = descriptor;
    this.params = params && typeof params === 'object'
      ? { ...params }
      : Object.create(null);
    this.flags = { ...flags };
    this.pattern = descriptor.eventPattern || (
      /(^|[:/])[:*]/u.test(descriptor.event || descriptor.eventValue || '')
        ? new ClientWsRoutePattern(
            descriptor.event || descriptor.eventValue,
            {
              separator: String(descriptor.event || descriptor.eventValue).includes('/')
                ? '/'
                : ':',
            },
          )
        : null
    );
  }

  get name() {
    return this.descriptor.name || this.descriptor.routeName || null;
  }

  get direction() {
    return this.descriptor.direction;
  }

  get namespace() {
    return normalizeNamespace(
      this.descriptor.namespace ||
      this.descriptor.namespaceValue ||
      '/',
    );
  }

  get event() {
    const value = this.descriptor.event || this.descriptor.eventValue;
    return this.pattern
      ? this.pattern.build(this.params, this.descriptor.constraints)
      : String(value || '');
  }

  get volatile() {
    return new ClientWsRouteOperator(
      this.router,
      this.descriptor,
      this.params,
      {
        ...this.flags,
        volatile: true,
      },
    );
  }

  timeout(value) {
    return new ClientWsRouteOperator(
      this.router,
      this.descriptor,
      this.params,
      {
        ...this.flags,
        timeoutMs: Math.max(1, Math.trunc(Number(value) || 1)),
      },
    );
  }

  compress(enabled = true) {
    return new ClientWsRouteOperator(
      this.router,
      this.descriptor,
      this.params,
      {
        ...this.flags,
        compress: enabled !== false,
      },
    );
  }

  emit(payload, callback = null) {
    this._assertDirection('client-to-server', 'emit');
    this._assertNamespace();
    this._assertPayload(payload);

    const ack = this._ackPolicy();

    if (ack.mode === 'required' && typeof callback !== 'function') {
      throw new ClientWsAckRequiredError(
        `WebSocket route '${this.name || this.event}' requires an acknowledgement callback or request().`,
        this._details(),
      );
    }

    const flags = {
      ...this.flags,
      timeoutMs: this.flags.timeoutMs || ack.timeoutMs,
      errorFirst: this.flags.errorFirst === true,
    };

    this.router._metric('outgoing', this.descriptor);

    return this.socket._emitWithFlags(
      this.event,
      payload,
      callback,
      flags,
    );
  }

  async request(payload, options = {}) {
    this._assertDirection('client-to-server', 'request');
    this._assertNamespace();
    this._assertPayload(payload);

    const ack = this._ackPolicy();

    if (ack.mode === 'none' && options.forceAck !== true) {
      return this.emit(payload, null);
    }

    const timeoutMs = Math.max(
      1,
      Math.trunc(Number(
        options.timeoutMs ||
        options.timeout ||
        this.flags.timeoutMs ||
        ack.timeoutMs ||
        this.socket.options.ackTimeout,
      )),
    );

    this.router._metric('requests', this.descriptor);

    const response = await this.socket.emitWithAck(
      this.event,
      payload,
      {
        ...options,
        ...this.flags,
        timeoutMs,
      },
    );

    if (
      response?.ok === false &&
      response.error &&
      options.rejectErrorResponse !== false
    ) {
      const error = new ClientWsRouteError(
        response.error.message || `WebSocket route '${this.name || this.event}' failed.`,
        {
          code: response.error.code || 'CLIENT_WS_REMOTE_ROUTE_ERROR',
          route: this.name,
          event: this.event,
          namespace: this.namespace,
          details: response.error.details || null,
          expose: true,
        },
      );

      error.remote = true;
      throw error;
    }

    return response;
  }

  send(payload, options = {}) {
    return this.request(payload, options);
  }

  on(handler) {
    this._assertDirection('server-to-client', 'on');
    this._assertNamespace();
    this.socket.on(this.event, handler);
    return this;
  }

  once(handler) {
    this._assertDirection('server-to-client', 'once');
    this._assertNamespace();
    this.socket.once(this.event, handler);
    return this;
  }

  off(handler = null) {
    this._assertDirection('server-to-client', 'off');
    this.socket.off(this.event, handler);
    return this;
  }

  snapshot() {
    return {
      name: this.name,
      direction: this.direction,
      namespace: this.namespace,
      event: this.event,
      ack: { ...this._ackPolicy() },
      maxPayloadBytes: this._maximumPayload(),
      flags: { ...this.flags },
      params: { ...this.params },
    };
  }

  _assertDirection(expected, operation) {
    if (this.direction === expected) return;

    throw new ClientWsRouteDirectionError(
      `Cannot ${operation} WebSocket route '${this.name || this.event}' because its direction is '${this.direction}'.`,
      this._details(),
    );
  }

  _assertNamespace() {
    if (this.router.options.enforceNamespace === false) return;

    const current = currentNamespace(this.socket);

    if (current === this.namespace) return;

    throw new ClientWsNamespaceMismatchError(
      `WebSocket route '${this.name || this.event}' belongs to namespace '${this.namespace}', but the client is connected to '${current}'.`,
      {
        ...this._details(),
        details: {
          expected: this.namespace,
          actual: current,
        },
      },
    );
  }

  _assertPayload(payload) {
    const maximum = this._maximumPayload();
    const bytes = estimateBytes(payload);

    if (maximum <= 0 || bytes <= maximum) return;

    this.router._metric('payloadRejected', this.descriptor);

    throw new ClientWsPayloadTooLargeError(
      `WebSocket route '${this.name || this.event}' payload exceeds ${maximum} bytes.`,
      {
        ...this._details(),
        details: {
          bytes,
          maximum,
        },
      },
    );
  }

  _ackPolicy() {
    const ack = this.descriptor.ackPolicy || this.descriptor.ack || {};

    return {
      mode: String(ack.mode || 'optional'),
      timeoutMs: Math.max(
        1,
        Math.trunc(Number(ack.timeoutMs || ack.timeout || 5_000)),
      ),
    };
  }

  _maximumPayload() {
    return Math.max(
      0,
      Number(
        this.descriptor.payloadLimitBytes ??
        this.descriptor.maxPayloadBytes ??
        0,
      ) || 0,
    );
  }

  _details() {
    return {
      route: this.name,
      event: this.event,
      namespace: this.namespace,
    };
  }
}

function currentNamespace(socket) {
  return normalizeNamespace(
    socket?.options?.namespace ||
    socket?.options?.query?.nsp ||
    '/',
  );
}

export default ClientWsRouteOperator;
