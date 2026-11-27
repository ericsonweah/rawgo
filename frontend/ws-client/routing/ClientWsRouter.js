'use strict';

import ClientWsRoute from './ClientWsRoute.js';
import ClientWsRouteCollection from './ClientWsRouteCollection.js';
import ClientWsControllerDispatcher from './ClientWsControllerDispatcher.js';
import ClientWsManifest from './ClientWsManifest.js';
import ClientWsRouteOperator from './ClientWsRouteOperator.js';
import {
  ClientWsRouteConfigurationError,
  ClientWsRouteNotFoundError,
} from './errors/ClientWsRouteError.js';
import {
  flatten,
  nextMicrotask,
  normalizeNamespace,
  resolveNamespace,
  safeClone,
} from './safe.js';
import {
  compareClientWsRoutePatterns,
} from './ClientWsRoutePattern.js';

export class ClientWsRouter {
  constructor(options = {}) {
    if (!options.socket) {
      throw new ClientWsRouteConfigurationError(
        'ClientWsRouter requires a RawSocketClient instance.',
      );
    }

    this.socket = options.socket;
    this.options = normalizeOptions(options, this.socket);
    this.app = options.app || null;
    this.container = options.container || this.app?.container || null;
    this.routes = new ClientWsRouteCollection({
      duplicatePolicy: this.options.duplicatePolicy,
    });
    this.manifest = new ClientWsManifest(
      options.manifest || null,
      {
        strict: this.options.strictManifest,
      },
    );
    this.globalMiddleware = [];
    this.groups = [createGroup({
      namespace: currentNamespace(this.socket),
    })];
    this.dispatcher = new ClientWsControllerDispatcher({
      router: this,
      socket: this.socket,
      app: this.app,
      container: this.container,
      production: this.options.production,
      timeoutMs: this.options.timeoutMs,
      middlewareTimeoutMs: this.options.middlewareTimeoutMs,
      middlewareMaxDepth: this.options.middlewareMaxDepth,
      middlewareAliases: this.options.middlewareAliases,
      controllerFactory: this.options.controllerFactory,
    });
    this.mounted = false;
    this.attached = false;
    this.frozen = false;
    this.closed = false;
    this._definitions = new Set();
    this._detach = [];
    this._dynamicHandler = null;
    this._metrics = {
      mountedDefinitions: 0,
      attachedRoutes: 0,
      incoming: 0,
      outgoing: 0,
      requests: 0,
      completed: 0,
      failed: 0,
      payloadRejected: 0,
      manifestLoads: this.manifest.loaded ? 1 : 0,
      manifestMismatches: 0,
      lastError: null,
    };

    if (this.options.autoAttach) this.attach();
  }

  use(...middleware) {
    this._assertMutable();
    this.globalMiddleware.push(...flatten(middleware));
    return this;
  }

  namespace(name, options, callback) {
    this._assertMutable();

    if (typeof options === 'function') {
      callback = options;
      options = {};
    }

    if (typeof callback !== 'function') {
      throw new ClientWsRouteConfigurationError(
        'Client WebSocket namespace() requires a callback.',
      );
    }

    const current = this._group();
    const namespace = resolveNamespace(current.namespace, name);

    return this._runGroup(
      {
        ...(options || {}),
        namespace,
      },
      () => callback(this),
    );
  }

  group(options, callback) {
    this._assertMutable();

    if (typeof callback !== 'function') {
      throw new ClientWsRouteConfigurationError(
        'Client WebSocket group() requires a callback.',
      );
    }

    return this._runGroup(options || {}, () => callback(this));
  }

  event(event, handler) {
    return this._register('event', event, handler);
  }

  on(event, handler) {
    return this.event(event, handler);
  }

  command(event, options = {}) {
    const route = this._register('command', event, null);

    if (options.name) route.name(options.name);
    if (options.ack) route.ack(options.ack);
    if (options.maxPayloadBytes) route.maxPayload(options.maxPayloadBytes);
    if (options.timeoutMs) route.timeout(options.timeoutMs);

    return route;
  }

  connection(handler) {
    return this._register('connection', null, handler);
  }

  disconnect(handler) {
    return this._register('disconnect', null, handler);
  }

  error(handler) {
    return this._register('error', null, handler);
  }

  socketError(handler) {
    return this.error(handler);
  }

  loadManifest(manifest, options = {}) {
    this._assertOpen();
    this.manifest.load(manifest, {
      strict: options.strict ?? this.options.strictManifest,
    });
    this._metrics.manifestLoads++;

    for (const route of this.routes.list({ kind: 'event' })) {
      this._applyManifestContract(route);
    }

    this.socket.emitLocal?.('routes:manifest', this.manifest.snapshot());
    return this;
  }

  mount(definition, options = {}) {
    this._assertOpen();

    if (options.manifest) this.loadManifest(options.manifest, options);

    const target = unwrapDefinition(definition);

    if (!target) {
      throw new ClientWsRouteConfigurationError(
        'WebSocket client route definition is required.',
      );
    }

    if (this._definitions.has(target) && options.remount !== true) {
      return this;
    }

    const wasAttached = this.attached;
    if (wasAttached) this.detach();

    if (target.__rawnodeClientWsRoutes && typeof target.register === 'function') {
      target.register(this);
    } else if (typeof target === 'function') {
      target(this);
    } else if (typeof target.register === 'function') {
      target.register(this);
    } else {
      throw new ClientWsRouteConfigurationError(
        'Unsupported WebSocket client route definition.',
      );
    }

    this._definitions.add(target);
    this._metrics.mountedDefinitions++;
    this.mounted = true;

    this.compile();
    if (this.options.autoAttach || wasAttached) this.attach();

    return this;
  }

  compile() {
    this._assertOpen();

    for (const route of this.routes.list()) {
      this._applyManifestContract(route);
      if (route.kind === 'command' || route._dispatch) continue;
      this.dispatcher.compile(route, this.globalMiddleware);
    }

    return this;
  }

  attach() {
    this._assertOpen();

    if (this.attached) return this;

    this.compile();

    const namespace = currentNamespace(this.socket);
    const eligible = this.routes
      .list()
      .filter((route) => route.namespaceValue === namespace);
    const connectionRoute = eligible.find((route) => route.kind === 'connection');
    const disconnectRoute = eligible.find((route) => route.kind === 'disconnect');
    const errorRoute = eligible.find((route) => route.kind === 'error');
    const events = eligible.filter((route) => route.kind === 'event');
    const exact = events.filter((route) => !route.eventPattern);
    const dynamic = events
      .filter((route) => route.eventPattern)
      .sort((left, right) => compareClientWsRoutePatterns(
        left.eventPattern,
        right.eventPattern,
      ));

    if (connectionRoute) {
      const handler = () => {
        void this._dispatch(connectionRoute, {
          event: 'connect',
          payload: null,
          namespace,
        });
      };

      this.socket.on('connect', handler);
      this._detach.push(() => this.socket.off('connect', handler));

      if (this.socket.connected) nextMicrotask(handler);
    }

    if (disconnectRoute) {
      const handler = (payload) => {
        void this._dispatch(disconnectRoute, {
          event: 'disconnect',
          payload,
          namespace,
        });
      };

      this.socket.on('disconnect', handler);
      this._detach.push(() => this.socket.off('disconnect', handler));
    }

    if (errorRoute) {
      const handler = (payload, details) => {
        void this._dispatch(errorRoute, {
          event: 'error',
          payload,
          context: { details },
          namespace,
        });
      };

      this.socket.on('error', handler);
      this._detach.push(() => this.socket.off('error', handler));
    }

    for (const route of exact) {
      const handler = (payload, ack) => {
        void this._dispatch(route, {
          event: route.eventValue,
          payload,
          ack,
          namespace,
        });
      };

      this.socket.on(route.eventValue, handler);
      this._detach.push(() => this.socket.off(route.eventValue, handler));
    }

    if (dynamic.length) {
      this._dynamicHandler = (event, payload, ack) => {
        for (const route of dynamic) {
          const params = route.match(event);

          if (params) {
            void this._dispatch(route, {
              event,
              payload,
              ack,
              params,
              namespace,
            });
            break;
          }
        }
      };

      this.socket.onAny(this._dynamicHandler);
      this._detach.push(() => this.socket.offAny(this._dynamicHandler));
    }

    this.attached = true;
    this._metrics.attachedRoutes = eligible.length;
    this.socket.emitLocal?.('routes:attached', this.snapshot());

    return this;
  }

  detach() {
    for (const dispose of this._detach.splice(0)) {
      try {
        dispose();
      } catch {
        // Route teardown must not break the socket.
      }
    }

    this._dynamicHandler = null;
    this.attached = false;
    this._metrics.attachedRoutes = 0;

    return this;
  }

  route(name, params = {}) {
    this._assertOpen();

    const routeName = String(name || '');
    const local = this.routes.named(routeName);
    const contract = this.manifest.named(routeName);
    const descriptor = local || contract;

    if (!descriptor) {
      throw new ClientWsRouteNotFoundError(
        `WebSocket client route '${routeName}' is not defined.`,
        {
          route: routeName,
        },
      );
    }

    if (local && contract) this._assertContractCompatibility(local, contract);

    return new ClientWsRouteOperator(
      this,
      descriptor,
      params,
    );
  }

  has(name) {
    return this.routes.has(name) || this.manifest.has(name);
  }

  list(options = {}) {
    const local = this.routes.manifest(options).map((route) => ({
      ...route,
      source: 'client',
    }));
    const remote = this.manifest.list(options).map((route) => ({
      ...route,
      source: 'server-manifest',
    }));
    const byKey = new Map();

    for (const route of [...remote, ...local]) {
      const key = route.name || [
        route.direction,
        route.namespace,
        route.event,
      ].join(':');
      byKey.set(key, route);
    }

    return Array.from(byKey.values());
  }

  named(name) {
    return this.routes.named(name) || this.manifest.named(name);
  }

  freeze() {
    this.compile();
    this.routes.seal();
    this.frozen = true;
    return this;
  }

  verifyFingerprint(received) {
    const expected = this.manifest.fingerprint();
    const actual = received == null ? null : String(received);

    if (!expected || !actual) {
      return {
        ok: true,
        checked: false,
        expected,
        actual,
      };
    }

    const ok = expected === actual;

    if (!ok) {
      this._metrics.manifestMismatches++;

      const diagnostic = {
        ok: false,
        checked: true,
        expected,
        actual,
      };

      this.socket.emitLocal?.('routes:mismatch', diagnostic);

      if (this.options.strictFingerprint) {
        this.socket.disconnect?.(1008, 'WebSocket route manifest mismatch');
      }

      return diagnostic;
    }

    return {
      ok: true,
      checked: true,
      expected,
      actual,
    };
  }

  snapshot() {
    return {
      mounted: this.mounted,
      attached: this.attached,
      frozen: this.frozen,
      closed: this.closed,
      namespace: currentNamespace(this.socket),
      routes: this.routes.manifest(),
      manifest: this.manifest.snapshot(),
      metrics: { ...this._metrics },
    };
  }

  health() {
    const namespace = currentNamespace(this.socket);
    const routeCount = this.routes
      .list({ namespace })
      .filter((route) => route.kind !== 'command')
      .length;

    return {
      ok: !this.options.required || (this.attached && routeCount > 0),
      mounted: this.mounted,
      attached: this.attached,
      namespace,
      routes: routeCount,
      contracts: this.manifest.entries.length,
      manifestFingerprint: this.manifest.fingerprint(),
      mismatches: this._metrics.manifestMismatches,
      at: Date.now(),
    };
  }

  close() {
    if (this.closed) return this;

    this.detach();
    this.closed = true;
    this.socket.emitLocal?.('routes:closed');

    return this;
  }

  _register(kind, event, handler) {
    this._assertMutable();

    const group = this._group();
    const route = new ClientWsRoute(
      kind,
      group.namespace,
      event,
      handler,
      {
        timeoutMs: group.timeoutMs,
        maxPayloadBytes: this.options.maxPayloadBytes,
      },
    );

    if (group.middleware.length) route.middleware(...group.middleware);
    if (group.name) route._groupNamePrefix = group.name;
    if (Object.keys(group.meta).length) route.meta(group.meta);
    if (group.tags.length) route.tags(group.tags);

    const originalName = route.name.bind(route);
    route.name = (value) => originalName(`${group.name || ''}${value}`);

    this.routes.add(route);
    return route;
  }

  async _dispatch(route, native) {
    this._metric('incoming', route);

    try {
      const result = await this.dispatcher.dispatch(route, {
        ...native,
        socket: this.socket,
        app: this.app,
        container: this.container,
      });

      this._metrics.completed++;
      return result;
    } catch (error) {
      this._metrics.failed++;
      this._metrics.lastError = {
        code: error?.code || null,
        message: error?.message || String(error),
        route: route.nameOrSignature,
        at: Date.now(),
      };

      this.socket.emitLocal?.('route:error', error, {
        route: route.nameOrSignature,
        event: native.event,
        namespace: route.namespaceValue,
      });

      return false;
    }
  }

  _applyManifestContract(route) {
    if (
      !route.routeName ||
      !['event', 'command'].includes(route.kind)
    ) {
      return;
    }

    const contract = this.manifest.named(route.routeName);
    if (!contract) return;

    this._assertContractCompatibility(route, contract);

    route.ack(contract.ack);
    route.maxPayload(contract.maxPayloadBytes);

    if (contract.timeoutMs != null) {
      route.timeout(contract.timeoutMs);
    }
  }

  _assertContractCompatibility(route, contract) {
    const namespace = route.namespaceValue || route.namespace;
    const event = route.eventValue || route.event;

    if (
      normalizeNamespace(namespace) !== normalizeNamespace(contract.namespace) ||
      String(event) !== String(contract.event) ||
      String(route.direction) !== String(contract.direction)
    ) {
      throw new ClientWsRouteConfigurationError(
        `WebSocket route '${contract.name}' does not match its server manifest contract.`,
        {
          route: contract.name,
          event: String(event),
          namespace: String(namespace),
          details: {
            client: {
              direction: route.direction,
              namespace,
              event,
            },
            server: {
              direction: contract.direction,
              namespace: contract.namespace,
              event: contract.event,
            },
          },
        },
      );
    }
  }

  _runGroup(options, callback) {
    const parent = this._group();
    const next = mergeGroup(parent, options || {});
    this.groups.push(next);

    try {
      return callback();
    } finally {
      this.groups.pop();
    }
  }

  _group() {
    return this.groups[this.groups.length - 1];
  }

  _assertMutable() {
    this._assertOpen();

    if (this.frozen) {
      throw new ClientWsRouteConfigurationError(
        'WebSocket client route registry is frozen.',
      );
    }
  }

  _assertOpen() {
    if (this.closed) {
      throw new ClientWsRouteConfigurationError(
        'WebSocket client route registry is closed.',
      );
    }
  }

  _metric(name, route = null) {
    if (name in this._metrics && typeof this._metrics[name] === 'number') {
      this._metrics[name]++;
    }

    this.socket._metric?.(
      `rawsocket.routes.${name}`,
      1,
      {
        direction: route?.direction || 'unknown',
        kind: route?.kind || 'unknown',
      },
    );
  }
}

function normalizeOptions(options, socket) {
  return {
    duplicatePolicy: options.duplicatePolicy || 'error',
    autoAttach: options.autoAttach !== false,
    required: options.required === true,
    production: options.production === true,
    strictManifest: options.strictManifest !== false,
    strictFingerprint: options.strictFingerprint === true,
    enforceNamespace: options.enforceNamespace !== false,
    timeoutMs: Math.max(0, Number(options.timeoutMs) || 30_000),
    middlewareTimeoutMs: Math.max(0, Number(options.middlewareTimeoutMs) || 0),
    middlewareMaxDepth: Math.max(1, Number(options.middlewareMaxDepth) || 64),
    middlewareAliases: options.middlewareAliases || Object.create(null),
    controllerFactory: options.controllerFactory || null,
    maxPayloadBytes: Math.max(
      1,
      Number(options.maxPayloadBytes) || 512 * 1024,
    ),
    namespace: options.namespace || currentNamespace(socket),
  };
}

function createGroup(options = {}) {
  return {
    namespace: normalizeNamespace(options.namespace || '/'),
    middleware: flatten(options.middleware || []),
    name: String(options.name || options.namePrefix || ''),
    meta: options.meta && typeof options.meta === 'object'
      ? { ...options.meta }
      : Object.create(null),
    tags: flatten(options.tags || []).map(String),
    timeoutMs: options.timeoutMs ?? options.timeout ?? null,
  };
}

function mergeGroup(parent, child) {
  const source = child && typeof child === 'object'
    ? child
    : Object.create(null);

  return createGroup({
    namespace: source.namespace
      ? resolveNamespace(parent.namespace, source.namespace)
      : parent.namespace,
    middleware: [
      ...parent.middleware,
      ...flatten(source.middleware || []),
    ],
    name: `${parent.name}${source.name || source.namePrefix || ''}`,
    meta: {
      ...parent.meta,
      ...(source.meta || {}),
    },
    tags: [
      ...parent.tags,
      ...flatten(source.tags || []),
    ],
    timeoutMs: source.timeoutMs ?? source.timeout ?? parent.timeoutMs,
  });
}

function currentNamespace(socket) {
  return normalizeNamespace(
    socket?.options?.namespace ||
    socket?.options?.query?.nsp ||
    '/',
  );
}

function unwrapDefinition(definition) {
  if (definition?.default) return definition.default;
  return definition;
}

export default ClientWsRouter;
