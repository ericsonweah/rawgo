'use strict';

import {
  ClientWsAckRequiredError,
  ClientWsRouteDirectionError,
} from './errors/ClientWsRouteError.js';
import { safeError } from './safe.js';

export class ClientWsResponse {
  constructor(options = {}) {
    this.socket = options.socket || null;
    this.router = options.router || null;
    this.routeDefinition = options.route || null;
    this.acknowledge = typeof options.ack === 'function'
      ? options.ack
      : null;
    this.production = options.production === true;
    this.sent = false;
    this.acknowledged = false;
  }

  ack(payload = null) {
    if (this.acknowledged) {
      const error = new ClientWsAckRequiredError(
        'WebSocket client acknowledgement has already been sent.',
        {
          route: this.routeDefinition?.nameOrSignature,
          event: this.routeDefinition?.eventValue,
          namespace: this.routeDefinition?.namespaceValue,
          code: 'CLIENT_WS_ACK_ALREADY_SENT',
        },
      );

      throw error;
    }

    if (!this.acknowledge) {
      if (this.routeDefinition?.ackPolicy?.mode === 'required') {
        throw new ClientWsAckRequiredError(
          'Required WebSocket client acknowledgement channel is missing.',
          {
            route: this.routeDefinition?.nameOrSignature,
            event: this.routeDefinition?.eventValue,
            namespace: this.routeDefinition?.namespaceValue,
          },
        );
      }

      return false;
    }

    this.acknowledged = true;
    this.sent = true;
    this.acknowledge(payload);

    return true;
  }

  emit(event, payload, callback = null) {
    if (!this.socket) return false;

    const result = this.socket.emit(
      String(event),
      payload,
      callback,
    );

    this.sent = result !== false;
    return result;
  }

  request(event, payload, options = {}) {
    if (!this.socket?.emitWithAck) {
      return Promise.reject(
        new ClientWsRouteDirectionError(
          'RawSocketClient does not expose emitWithAck().',
          {
            event: String(event),
          },
        ),
      );
    }

    this.sent = true;

    return this.socket.emitWithAck(
      String(event),
      payload,
      options,
    );
  }

  route(name, params = {}) {
    return this.router?.route?.(name, params);
  }

  disconnect(code = 1000, reason = 'client route disconnect') {
    this.sent = true;
    return this.socket?.disconnect?.(code, reason) ?? false;
  }

  error(error) {
    const body = {
      ok: false,
      error: safeError(error, this.production),
    };

    if (this.acknowledge && !this.acknowledged) {
      return this.ack(body);
    }

    /*
     * The owning ClientWsRouter emits the isolated route:error diagnostic.
     * Keeping that responsibility in one place prevents duplicate events.
     */
    return false;
  }
}

export default ClientWsResponse;
