'use strict';

export class ClientWsRouteError extends Error {
  constructor(message, options = {}) {
    super(
      String(message || 'RawNode WebSocket client route error'),
      options.cause ? { cause: options.cause } : undefined,
    );

    this.name = options.name || new.target.name || 'ClientWsRouteError';
    this.code = options.code || 'CLIENT_WS_ROUTE_ERROR';
    this.route = options.route || null;
    this.event = options.event || null;
    this.namespace = options.namespace || null;
    this.details = options.details || null;
    this.expose = options.expose !== false;
  }

  toJSON() {
    return {
      name: this.name,
      code: this.code,
      message: this.message,
      route: this.route,
      event: this.event,
      namespace: this.namespace,
      details: this.details,
    };
  }
}

export class ClientWsRouteConfigurationError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_ROUTE_CONFIGURATION_ERROR',
    });
  }
}

export class ClientWsRouteNotFoundError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_ROUTE_NOT_FOUND',
    });
  }
}

export class ClientWsRouteDirectionError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_ROUTE_DIRECTION_MISMATCH',
    });
  }
}

export class ClientWsNamespaceMismatchError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_NAMESPACE_MISMATCH',
    });
  }
}

export class ClientWsPayloadTooLargeError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_PAYLOAD_TOO_LARGE',
    });
  }
}

export class ClientWsAckRequiredError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_ACK_REQUIRED',
    });
  }
}

export class ClientWsRouteTimeoutError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_ROUTE_TIMEOUT',
    });
  }
}

export class ClientWsManifestError extends ClientWsRouteError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      code: options.code || 'CLIENT_WS_MANIFEST_ERROR',
    });
  }
}

export default ClientWsRouteError;
