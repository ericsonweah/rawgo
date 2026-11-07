'use strict';

import {
  ClientWsManifestError,
} from './errors/ClientWsRouteError.js';
import {
  deepFreeze,
  normalizeName,
  normalizeNamespace,
  parseBytes,
  safeClone,
} from './safe.js';

export const CLIENT_WS_MANIFEST_SCHEMA_VERSION = 1;

const DIRECTIONS = new Set([
  'client-to-server',
  'server-to-client',
]);

export class ClientWsManifest {
  constructor(input = null, options = {}) {
    this.strict = options.strict !== false;
    this.schemaVersion = CLIENT_WS_MANIFEST_SCHEMA_VERSION;
    this.protocol = 'ws';
    this.fingerprintValue = null;
    this.entries = [];
    this.byName = new Map();
    this.byDirectionEvent = new Map();
    this.loaded = false;

    if (input) this.load(input, options);
  }

  load(input, options = {}) {
    const source = unwrap(input);
    const routes = Array.isArray(source)
      ? source
      : Array.isArray(source?.routes)
        ? source.routes
        : [];

    const schemaVersion = Number(
      source?.schemaVersion ||
      source?.version ||
      CLIENT_WS_MANIFEST_SCHEMA_VERSION,
    );

    if (schemaVersion !== CLIENT_WS_MANIFEST_SCHEMA_VERSION) {
      throw new ClientWsManifestError(
        `Unsupported WebSocket client manifest schema version '${schemaVersion}'.`,
        {
          details: {
            supported: CLIENT_WS_MANIFEST_SCHEMA_VERSION,
            received: schemaVersion,
          },
        },
      );
    }

    if (source?.protocol && source.protocol !== 'ws') {
      throw new ClientWsManifestError(
        `Expected a WebSocket route manifest, received '${source.protocol}'.`,
      );
    }

    const nextEntries = [];
    const nextByName = new Map();
    const nextByDirectionEvent = new Map();

    for (const raw of routes) {
      const entry = normalizeEntry(raw, {
        strict: options.strict ?? this.strict,
      });

      if (!entry) continue;

      if (nextByName.has(entry.name)) {
        throw new ClientWsManifestError(
          `Duplicate WebSocket client manifest route name '${entry.name}'.`,
          {
            route: entry.name,
          },
        );
      }

      const eventKey = contractKey(
        entry.direction,
        entry.namespace,
        entry.event,
      );

      if (nextByDirectionEvent.has(eventKey)) {
        throw new ClientWsManifestError(
          `Duplicate WebSocket client manifest contract '${eventKey}'.`,
          {
            route: entry.name,
            event: entry.event,
            namespace: entry.namespace,
          },
        );
      }

      nextEntries.push(entry);
      nextByName.set(entry.name, entry);
      nextByDirectionEvent.set(eventKey, entry);
    }

    this.entries = nextEntries;
    this.byName = nextByName;
    this.byDirectionEvent = nextByDirectionEvent;
    this.schemaVersion = schemaVersion;
    this.protocol = 'ws';
    this.fingerprintValue = source?.fingerprint
      ? String(source.fingerprint)
      : null;
    this.loaded = true;

    return this;
  }

  named(name) {
    return this.byName.get(String(name)) || null;
  }

  has(name) {
    return this.byName.has(String(name));
  }

  find(direction, namespace, event) {
    return this.byDirectionEvent.get(
      contractKey(direction, namespace, event),
    ) || null;
  }

  list(options = {}) {
    return this.entries
      .filter((entry) => {
        if (options.direction && entry.direction !== options.direction) {
          return false;
        }

        if (options.namespace && entry.namespace !== normalizeNamespace(options.namespace)) {
          return false;
        }

        return true;
      })
      .map((entry) => ({ ...entry }));
  }

  fingerprint() {
    return this.fingerprintValue;
  }

  snapshot() {
    return {
      loaded: this.loaded,
      schemaVersion: this.schemaVersion,
      protocol: this.protocol,
      fingerprint: this.fingerprintValue,
      count: this.entries.length,
      routes: this.list(),
    };
  }
}

export function normalizeClientWsManifest(input, options = {}) {
  return new ClientWsManifest(input, options);
}

function normalizeEntry(raw, options = {}) {
  if (!raw || typeof raw !== 'object') {
    if (options.strict) {
      throw new ClientWsManifestError(
        'WebSocket client manifest entries must be objects.',
      );
    }

    return null;
  }

  const direction = String(raw.direction || '').trim();

  if (!DIRECTIONS.has(direction)) {
    if (options.strict) {
      throw new ClientWsManifestError(
        `Unsupported WebSocket client manifest direction '${direction}'.`,
      );
    }

    return null;
  }

  const name = normalizeName(raw.name, {
    label: 'WebSocket manifest route name',
    maxLength: 512,
  });
  const namespace = normalizeNamespace(raw.namespace || raw.matcher?.namespace || '/');
  const event = normalizeName(raw.event || raw.matcher?.event, {
    label: 'WebSocket manifest event',
    maxLength: 256,
  });
  const ack = normalizeAck(raw.ack);
  const parameters = Array.isArray(raw.parameters)
    ? raw.parameters
        .filter((parameter) => parameter && typeof parameter === 'object')
        .map((parameter) => Object.freeze({
          name: normalizeName(parameter.name, {
            label: 'WebSocket manifest parameter',
            maxLength: 64,
          }),
          wildcard: parameter.wildcard === true,
        }))
    : [];

  return deepFreeze({
    name,
    direction,
    namespace,
    event,
    ack,
    maxPayloadBytes: parseBytes(
      raw.maxPayloadBytes,
      512 * 1024,
      {
        min: 1,
      },
    ),
    timeoutMs: raw.timeoutMs == null
      ? null
      : Math.max(1, Math.trunc(Number(raw.timeoutMs) || 1)),
    parameters,
    metadata: safeClone(raw.metadata || Object.create(null)),
  });
}

function normalizeAck(value) {
  const source = typeof value === 'string'
    ? { mode: value }
    : value && typeof value === 'object'
      ? value
      : Object.create(null);
  const mode = String(source.mode || 'optional');

  if (!['none', 'optional', 'required'].includes(mode)) {
    throw new ClientWsManifestError(
      `Unsupported WebSocket manifest acknowledgement mode '${mode}'.`,
    );
  }

  return Object.freeze({
    mode,
    timeoutMs: Math.max(
      1,
      Math.trunc(Number(source.timeoutMs || source.timeout || 5_000)),
    ),
  });
}

function contractKey(direction, namespace, event) {
  return `${direction}:${normalizeNamespace(namespace)}:${String(event)}`;
}

function unwrap(input) {
  if (input?.default && typeof input.default === 'object') return input.default;
  return input;
}

export default ClientWsManifest;
