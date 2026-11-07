'use strict';

import ClientWsRoutePattern from './ClientWsRoutePattern.js';
import {
  ClientWsRouteConfigurationError,
} from './errors/ClientWsRouteError.js';
import {
  flatten,
  normalizeName,
  normalizeNamespace,
  parseBytes,
  safeClone,
} from './safe.js';

let registrationSequence = 0;

const DIRECTIONS = new Set([
  'client-to-server',
  'server-to-client',
  'lifecycle',
]);

export class ClientWsRoute {
  constructor(kind, namespace, event, handler = null, options = {}) {
    this.protocol = 'ws';
    this.kind = normalizeKind(kind);
    this.direction = normalizeDirection(
      options.direction || directionForKind(this.kind),
    );
    this.namespaceValue = normalizeNamespace(namespace || '/');
    this.eventValue = event == null
      ? null
      : normalizeName(event, {
          label: 'WebSocket event',
          maxLength: options.maxEventNameLength || 256,
        });
    this.handler = handler;
    this.order = ++registrationSequence;
    this.routeName = options.name ? String(options.name) : null;
    this.middlewares = [];
    this.timeoutMs = normalizeTimeout(options.timeoutMs, null);
    this.ackPolicy = normalizeAck(
      options.ack,
      this.kind === 'command' ? 'optional' : this.kind === 'event' ? 'optional' : 'none',
    );
    this.payloadLimitBytes = parseBytes(
      options.maxPayloadBytes,
      512 * 1024,
      {
        min: 1,
      },
    );
    this.constraints = new Map();
    this.metadata = Object.create(null);
    this.routeTags = new Set();
    this.schemaDefinition = options.schema || null;
    this._sealed = false;
    this._dispatch = null;

    this.eventPattern = this.eventValue && /(^|[:/])[:*]/u.test(this.eventValue)
      ? new ClientWsRoutePattern(this.eventValue, {
          separator: this.eventValue.includes('/') ? '/' : ':',
          maxSegments: 32,
        })
      : null;
  }

  get nameValue() {
    return this.routeName;
  }

  get nameOrSignature() {
    return this.routeName || this.signature();
  }

  get sealed() {
    return this._sealed;
  }

  name(value) {
    this._assertMutable();
    this.routeName = normalizeName(value, {
      label: 'WebSocket route name',
      maxLength: 512,
    });
    return this;
  }

  middleware(...values) {
    this._assertMutable();
    this.middlewares.push(...flatten(values));
    return this;
  }

  timeout(value) {
    this._assertMutable();
    this.timeoutMs = normalizeTimeout(value, null, true);
    return this;
  }

  ack(options = {}) {
    this._assertMutable();
    this.ackPolicy = normalizeAck(options, this.ackPolicy.mode);
    return this;
  }

  maxPayload(value) {
    this._assertMutable();
    this.payloadLimitBytes = parseBytes(
      value,
      this.payloadLimitBytes,
      {
        min: 1,
      },
    );
    return this;
  }

  where(parameter, constraint) {
    this._assertMutable();

    const name = String(parameter || '').trim();

    if (!/^[A-Za-z_][A-Za-z0-9_]*$/u.test(name)) {
      throw new ClientWsRouteConfigurationError(
        `Invalid WebSocket route parameter '${name}'.`,
        {
          route: this.nameOrSignature,
        },
      );
    }

    if (
      !(constraint instanceof RegExp) &&
      typeof constraint !== 'function' &&
      !Array.isArray(constraint) &&
      typeof constraint !== 'string' &&
      typeof constraint !== 'number'
    ) {
      throw new ClientWsRouteConfigurationError(
        `Invalid constraint for WebSocket route parameter '${name}'.`,
        {
          route: this.nameOrSignature,
        },
      );
    }

    this.constraints.set(name, constraint);
    return this;
  }

  meta(key, value) {
    this._assertMutable();

    if (
      arguments.length === 1 &&
      key &&
      typeof key === 'object' &&
      !Array.isArray(key)
    ) {
      for (const [name, item] of Object.entries(key)) {
        this._setMeta(name, item);
      }
    } else {
      this._setMeta(key, value);
    }

    return this;
  }

  tags(...values) {
    this._assertMutable();

    for (const value of flatten(values)) {
      this.routeTags.add(String(value));
    }

    return this;
  }

  schema(value) {
    this._assertMutable();
    this.schemaDefinition = value;
    return this;
  }

  eventName(params = {}) {
    if (!this.eventValue) return null;
    if (!this.eventPattern) return this.eventValue;
    return this.eventPattern.build(params, this.constraints);
  }

  match(event) {
    if (!this.eventValue) return null;
    if (!this.eventPattern) {
      return this.eventValue === String(event)
        ? Object.create(null)
        : null;
    }

    return this.eventPattern.match(event, this.constraints);
  }

  setDispatch(dispatch) {
    this._assertMutable();

    if (typeof dispatch !== 'function') {
      throw new ClientWsRouteConfigurationError(
        'Compiled WebSocket client route dispatch must be callable.',
        {
          route: this.nameOrSignature,
        },
      );
    }

    this._dispatch = dispatch;
    return this;
  }

  dispatch(native) {
    if (!this._dispatch) {
      throw new ClientWsRouteConfigurationError(
        `WebSocket client route '${this.nameOrSignature}' has not been compiled.`,
        {
          route: this.nameOrSignature,
        },
      );
    }

    return this._dispatch(native);
  }

  seal() {
    if (this._sealed) return this;

    this._sealed = true;
    Object.freeze(this.middlewares);
    Object.freeze(this.metadata);
    Object.freeze(this.ackPolicy);

    return this;
  }

  signature() {
    return [
      'ws-client',
      this.direction,
      this.kind,
      this.namespaceValue,
      this.eventValue || '',
    ].join(':');
  }

  manifest() {
    return Object.freeze({
      protocol: 'ws',
      runtime: 'browser',
      kind: this.kind,
      direction: this.direction,
      name: this.routeName,
      namespace: this.namespaceValue,
      event: this.eventValue,
      ack: { ...this.ackPolicy },
      maxPayloadBytes: this.payloadLimitBytes,
      timeoutMs: this.timeoutMs,
      middleware: this.middlewares.map(describe),
      controller: describeHandler(this.handler),
      parameters: this.eventPattern?.parameters?.() || [],
      tags: Array.from(this.routeTags),
      metadata: safeClone(this.metadata),
      order: this.order,
    });
  }

  _setMeta(key, value) {
    const name = String(key || '').trim();

    if (!name || ['__proto__', 'prototype', 'constructor'].includes(name)) {
      throw new ClientWsRouteConfigurationError(
        'Invalid WebSocket client route metadata key.',
        {
          route: this.nameOrSignature,
        },
      );
    }

    this.metadata[name] = value;
  }

  _assertMutable() {
    if (this._sealed) {
      throw new ClientWsRouteConfigurationError(
        `WebSocket client route '${this.nameOrSignature}' is sealed.`,
        {
          route: this.nameOrSignature,
        },
      );
    }
  }
}

function normalizeKind(value) {
  const kind = String(value || 'event');

  if (!['event', 'command', 'connection', 'disconnect', 'error'].includes(kind)) {
    throw new ClientWsRouteConfigurationError(
      `Unsupported WebSocket client route kind '${kind}'.`,
    );
  }

  return kind;
}

function directionForKind(kind) {
  if (kind === 'command') return 'client-to-server';
  if (kind === 'event') return 'server-to-client';
  return 'lifecycle';
}

function normalizeDirection(value) {
  const direction = String(value || 'server-to-client');

  if (!DIRECTIONS.has(direction)) {
    throw new ClientWsRouteConfigurationError(
      `Unsupported WebSocket route direction '${direction}'.`,
    );
  }

  return direction;
}

function normalizeAck(value, fallbackMode = 'optional') {
  const options = typeof value === 'string'
    ? { mode: value }
    : value && typeof value === 'object'
      ? value
      : Object.create(null);

  const mode = String(options.mode || fallbackMode || 'optional');

  if (!['none', 'optional', 'required'].includes(mode)) {
    throw new ClientWsRouteConfigurationError(
      `Unsupported WebSocket acknowledgement mode '${mode}'.`,
    );
  }

  return Object.freeze({
    mode,
    timeoutMs: Math.max(
      1,
      Number(options.timeoutMs || options.timeout || 5_000),
    ),
  });
}

function normalizeTimeout(value, fallback = null, required = false) {
  if (value == null || value === '') return fallback;

  const number = Number(value);

  if (!Number.isFinite(number) || number <= 0) {
    if (!required) return fallback;
    throw new ClientWsRouteConfigurationError(
      'WebSocket client route timeout must be greater than zero.',
    );
  }

  return Math.trunc(number);
}

function describe(value) {
  if (typeof value === 'string') return value;
  if (typeof value === 'function') return value.name || 'anonymous';
  return value?.constructor?.name || 'object';
}

function describeHandler(handler) {
  if (Array.isArray(handler)) {
    return {
      controller: describe(handler[0]),
      action: String(handler[1] || 'handle'),
    };
  }

  if (typeof handler === 'string') {
    const [controller, action] = handler.split('@');
    return {
      controller,
      action: action || 'handle',
    };
  }

  if (typeof handler === 'function') {
    return {
      controller: handler.name || 'anonymous',
      action: isClass(handler) ? 'handle' : null,
    };
  }

  if (handler && typeof handler === 'object') {
    return {
      controller: handler.constructor?.name || 'object',
      action: typeof handler.handle === 'function' ? 'handle' : null,
    };
  }

  return null;
}

function isClass(value) {
  if (typeof value !== 'function') return false;
  return /^class\s/u.test(Function.prototype.toString.call(value));
}

export default ClientWsRoute;
