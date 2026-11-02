'use strict';

// resources/assets/js/reactive/core/Router.js
// Transactional, abortable, zero-dependency browser MVC router.

import { RadixRouter } from './RadixRouter.js';
import { Route } from './Route.js';
import {
  AsyncCleanupStack,
  abortError,
  composeAbortSignals,
  createId,
  deepFreeze,
  isPlainObject,
  mergeSafe,
  normalizeMethod,
  normalizePath,
  nowMs,
  queryObject,
  throwIfAborted,
  withDeadline,
} from './MvcSupport.js';

const ROUTER_RESPONSE = Symbol.for('RawNodeReactive.RouterResponse');
const ROUTER_REQUEST = Symbol.for('RawNodeReactive.RouterRequest');
const SAFE_METHODS = new Set(['GET', 'HEAD', 'OPTIONS']);
const REDIRECT_STATUS = new Set([301, 302, 303, 307, 308]);
const STRONG_SDSPA_SELECTOR = '[data-rn-sdspa-shell], [data-rn-sdspa-target]';

export class RouterError extends Error {
  constructor(message, options = {}) {
    super(message, options.cause ? { cause: options.cause } : undefined);
    this.name = options.name || 'RouterError';
    this.code = options.code || 'ROUTER_ERROR';
    this.status = Number.isInteger(options.status) ? options.status : 500;
    this.recoverable = options.recoverable !== false;
    this.details = options.details || null;
  }
}

export class NavigationAbortedError extends RouterError {
  constructor(message = 'Navigation was aborted.', options = {}) {
    super(message, {
      ...options,
      name: 'NavigationAbortedError',
      code: options.code || 'ROUTER_NAVIGATION_ABORTED',
      status: 499,
      recoverable: true,
    });
  }
}

export class NavigationCancelledError extends RouterError {
  constructor(message = 'Navigation was cancelled.', options = {}) {
    super(message, {
      ...options,
      name: 'NavigationCancelledError',
      code: options.code || 'ROUTER_NAVIGATION_CANCELLED',
      status: 409,
      recoverable: true,
    });
  }
}

class RouterEvents {
  constructor(options = {}) {
    this.maxListenersPerEvent = positiveInteger(options.maxListenersPerEvent, 256);
    this.listeners = new Map();
  }

  on(event, listener, options = {}) {
    if (typeof listener !== 'function') throw new TypeError('Router listener must be a function.');
    const name = String(event || '').trim();
    if (!name) throw new TypeError('Router event name is required.');
    let set = this.listeners.get(name);
    if (!set) this.listeners.set(name, set = new Set());
    if (set.size >= this.maxListenersPerEvent) {
      throw new RouterError(`Router event '${name}' exceeded its listener limit.`, {
        code: 'ROUTER_LISTENER_LIMIT',
        details: { event: name, max: this.maxListenersPerEvent },
      });
    }
    const record = { listener, once: options.once === true };
    set.add(record);
    if (options.signal) {
      if (options.signal.aborted) set.delete(record);
      else options.signal.addEventListener('abort', () => set.delete(record), { once: true });
    }
    return () => this.off(name, listener);
  }

  once(event, listener, options = {}) {
    return this.on(event, listener, { ...options, once: true });
  }

  off(event, listener) {
    const set = this.listeners.get(String(event || ''));
    if (!set) return false;
    let removed = false;
    for (const record of set) {
      if (record.listener !== listener) continue;
      set.delete(record);
      removed = true;
    }
    if (!set.size) this.listeners.delete(String(event || ''));
    return removed;
  }

  async emit(event, payload, options = {}) {
    const set = this.listeners.get(String(event || ''));
    if (!set?.size) return [];
    const results = [];
    for (const record of [...set]) {
      if (record.once) set.delete(record);
      try { results.push(await record.listener(payload)); }
      catch (error) {
        options.onError?.(error, event);
        if (options.errorPolicy === 'propagate') throw error;
      }
    }
    if (!set.size) this.listeners.delete(String(event || ''));
    return results;
  }

  clear() { this.listeners.clear(); }
  snapshot() {
    return Object.fromEntries([...this.listeners].map(([event, listeners]) => [event, listeners.size]));
  }
}

class NavigationTransaction {
  constructor(router, input = {}) {
    this.router = router;
    this.id = createId('navigation');
    this.sequence = ++router._sequence;
    this.controller = new AbortController();
    this.signal = this.controller.signal;
    this.startedAt = nowMs();
    this.endedAt = 0;
    this.state = 'created';
    this.source = input.source || 'programmatic';
    this.url = input.url;
    this.method = input.method;
    this.history = input.history || 'none';
    this.historyState = input.historyState || null;
    this.replace = input.replace === true;
    this.request = null;
    this.response = null;
    this.match = null;
    this.result = undefined;
    this.cleanup = new AsyncCleanupStack({ name: `navigation:${this.id}` });
    this.error = null;
    this.committed = false;
    this.redirects = Number(input.redirects) || 0;
  }

  transition(state) {
    if (this.state === 'closed') return this;
    this.state = state;
    return this;
  }

  assertCurrent() {
    throwIfAborted(this.signal);
    if (this.router._activeNavigation !== this) {
      throw new NavigationAbortedError('A newer navigation superseded this navigation.', {
        code: 'ROUTER_NAVIGATION_SUPERSEDED',
        details: { id: this.id, sequence: this.sequence },
      });
    }
  }

  abort(reason = undefined) {
    if (this.signal.aborted) return false;
    const error = reason instanceof Error
      ? reason
      : new NavigationAbortedError(String(reason || 'Navigation was aborted.'));
    this.controller.abort(error);
    this.state = 'aborted';
    return true;
  }

  async close(reason = undefined) {
    if (this.state === 'closed') return;
    this.endedAt ||= nowMs();
    this.state = 'closed';
    await this.cleanup.dispose(reason, {
      throwErrors: false,
      onError: (error) => this.router._report(error, { phase: 'navigation.cleanup', transaction: this }),
    });
  }

  snapshot() {
    return {
      id: this.id,
      sequence: this.sequence,
      state: this.state,
      source: this.source,
      method: this.method,
      url: this.url?.href || String(this.url || ''),
      route: this.match?.route?.name || this.match?.route?.path || null,
      committed: this.committed,
      durationMs: (this.endedAt || nowMs()) - this.startedAt,
      error: this.error ? { name: this.error.name, code: this.error.code || null, message: this.error.message } : null,
    };
  }
}

/**
 * RawNode Reactive browser MVC Router.
 *
 * Compatibility:
 * - constructor(engine, outlet)
 * - get/post/put/delete/add
 * - alias(), beforeEach(), navigate(), resolve(), resolveRequest()
 * - response render/redirect/json semantics
 *
 * New capabilities are additive and remain dormant in SDSPA/server mode.
 */
export class Router {
  constructor(engine, appContainer, options = {}) {
    if (isPlainObject(appContainer) && !looksLikeOutlet(appContainer) && arguments.length < 3) {
      options = appContainer;
      appContainer = options.outlet || options.app || null;
    }

    this.engine = engine || options.engine || null;
    this.app = resolveOutlet(appContainer || options.outlet || options.app);
    this.options = normalizeRouterOptions(options);
    this.mode = resolveRouterMode(this.options);
    this.trie = options.trie instanceof RadixRouter
      ? options.trie
      : new RadixRouter(this.options.radix);

    this.guards = [];
    this.middlewareRegistry = new Map();
    this.locals = Object.create(null);
    this.events = new RouterEvents(this.options.events);
    this.groupStack = [createGroup()];
    this.currentCleanup = null;
    this.currentPage = null;
    this.currentRoute = null;
    this.currentRequest = null;
    this.currentResponse = null;
    this._activeNavigation = null;
    this._sequence = 0;
    this._started = false;
    this._closed = false;
    this._listeners = [];
    this._notFound = options.notFound || null;
    this._errorBoundary = options.errorBoundary || null;
    this._redirectDepth = 0;
    this._historyStateKey = options.historyStateKey || '__rawnode_router';
    this._stats = {
      createdAt: Date.now(),
      registered: 0,
      navigations: 0,
      committed: 0,
      cancelled: 0,
      aborted: 0,
      redirects: 0,
      notFound: 0,
      errors: 0,
      staleCommitsPrevented: 0,
      middlewareRuns: 0,
      maxNavigationMs: 0,
      lastNavigationMs: 0,
      lastError: null,
    };

    if (this.options.autoStart && isBrowser()) this.start();
  }

  /* ------------------------------------------------------------------------ */
  /* Route registration                                                       */
  /* ------------------------------------------------------------------------ */

  get(path, handler, meta) { return this._register('GET', path, handler, meta); }
  post(path, handler, meta) { return this._register('POST', path, handler, meta); }
  put(path, handler, meta) { return this._register('PUT', path, handler, meta); }
  patch(path, handler, meta) { return this._register('PATCH', path, handler, meta); }
  delete(path, handler, meta) { return this._register('DELETE', path, handler, meta); }
  options(path, handler, meta) { return this._register('OPTIONS', path, handler, meta); }
  head(path, handler, meta) { return this._register('HEAD', path, handler, meta); }
  any(path, handler, meta) { return this._register('ALL', path, handler, meta); }

  match(methods, path, handler, meta) {
    const list = Array.isArray(methods) ? methods : [methods];
    return list.map((method) => this._register(method, path, handler, meta));
  }

  /** Compatibility wrapper: add(path, handler, meta) maps to GET. */
  add(path, handler, meta) { return this.get(path, handler, meta); }

  route(definition, handler = undefined, meta = undefined) {
    if (definition instanceof Route) {
      return this._register(definition.method, definition.path, definition.handler, {
        ...definition.meta,
        middleware: definition.middleware,
        where: definition.where,
        name: definition.name,
        timeoutMs: definition.timeoutMs,
        assets: definition.assets,
        cache: definition.cache,
        defaults: definition.defaults,
      });
    }
    if (isPlainObject(definition)) {
      return this._register(definition.method || 'GET', definition.path, definition.handler, definition);
    }
    return this._register('GET', definition, handler, meta);
  }

  async routes(definitions = [], options = {}) {
    this._assertOpen();
    const list = Array.isArray(definitions) ? definitions : Array.from(definitions || []);
    const normalized = list.map((definition) => {
      if (definition instanceof Route) {
        return {
          method: definition.method,
          path: joinRoutePath(this._group().prefix, definition.path),
          handler: definition.handler,
          meta: this._mergeRouteMeta({
            ...definition.meta,
            middleware: definition.middleware,
            where: definition.where,
            name: definition.name,
            timeoutMs: definition.timeoutMs,
            assets: definition.assets,
            cache: definition.cache,
            defaults: definition.defaults,
          }),
        };
      }
      if (!isPlainObject(definition)) return definition;
      const sourceMeta = isPlainObject(definition.meta)
        ? { ...definition, ...definition.meta }
        : definition;
      return {
        method: definition.method || 'GET',
        path: joinRoutePath(this._group().prefix, definition.path),
        handler: definition.handler,
        meta: this._mergeRouteMeta(sourceMeta),
      };
    });
    const before = this.trie.routeCount;
    const records = await this.trie.addMany(normalized, options);
    this._stats.registered += Math.max(0, this.trie.routeCount - before);
    return records;
  }

  _register(method, path, handler, meta = {}) {
    this._assertOpen();
    if (typeof handler !== 'function') {
      throw new RouterError(`Route '${method} ${path}' requires a handler function.`, {
        code: 'ROUTER_HANDLER_INVALID',
      });
    }
    const group = this._group();
    const mergedPath = joinRoutePath(group.prefix, path);
    const mergedMeta = this._mergeRouteMeta(meta);
    const record = this.trie.add(normalizeMethod(method), mergedPath, handler, mergedMeta);
    this._stats.registered++;
    return record;
  }

  _mergeRouteMeta(meta = {}) {
    const group = this._group();
    const source = isPlainObject(meta) ? meta : {};
    const middleware = [
      ...group.middleware,
      ...toArray(source.middleware),
    ].filter(Boolean);
    const name = source.name ? `${group.namePrefix}${source.name}` : null;
    return {
      ...group.meta,
      ...source,
      middleware,
      where: { ...group.where, ...(source.where || {}) },
      name,
    };
  }

  name(record, name, options = {}) {
    return this.trie.name(Array.isArray(record) ? record[0] : record, `${this._group().namePrefix}${name}`, options);
  }

  url(name, params = {}, query = {}) { return this.trie.url(name, params, query); }
  routeUrl(name, params = {}, query = {}) { return this.url(name, params, query); }
  has(method, path) { return this.trie.has(method, path); }
  remove(recordOrMethod, path) { return this.trie.remove(recordOrMethod, path); }
  freeze() { this.trie.freeze(); return this; }
  unfreeze() { this.trie.unfreeze(); return this; }

  group(options, callback) {
    if (typeof options === 'function') { callback = options; options = {}; }
    if (typeof callback !== 'function') throw new TypeError('Router.group requires a callback.');
    const parent = this._group();
    const child = createGroup(parent, options || {});
    this.groupStack.push(child);
    try { return callback(this); }
    finally { this.groupStack.pop(); }
  }

  prefix(prefix, callback) { return this.group({ prefix }, callback); }
  namePrefix(prefix, callback) { return this.group({ name: prefix }, callback); }
  middleware(middleware, callback) {
    if (typeof callback === 'function') return this.group({ middleware }, callback);
    return this.beforeEach(middleware);
  }
  where(where, callback) { return this.group({ where }, callback); }
  _group() { return this.groupStack[this.groupStack.length - 1]; }

  /* ------------------------------------------------------------------------ */
  /* Middleware and hooks                                                      */
  /* ------------------------------------------------------------------------ */

  alias(name, handler) {
    const normalized = String(name || '').trim();
    if (!normalized) throw new TypeError('Middleware alias name is required.');
    if (!isMiddlewareLike(handler)) throw new TypeError(`Middleware '${normalized}' is not callable.`);
    if (this.middlewareRegistry.has(normalized) && this.options.duplicateMiddleware === 'error') {
      throw new RouterError(`Middleware alias '${normalized}' is already registered.`, {
        code: 'ROUTER_MIDDLEWARE_DUPLICATE',
      });
    }
    this.middlewareRegistry.set(normalized, handler);
    return this;
  }

  middlewareAlias(name, handler) { return this.alias(name, handler); }

  beforeEach(handler) {
    if (!isMiddlewareLike(handler)) throw new TypeError('Router.beforeEach requires middleware.');
    this.guards.push(handler);
    return () => {
      const index = this.guards.indexOf(handler);
      if (index >= 0) this.guards.splice(index, 1);
    };
  }

  use(handler) { this.beforeEach(handler); return this; }
  afterEach(handler) { return this.on('navigation:committed', handler); }
  onError(handler) { return this.on('navigation:error', handler); }

  on(event, handler, options = {}) { return this.events.on(event, handler, options); }
  once(event, handler, options = {}) { return this.events.once(event, handler, options); }
  off(event, handler) { return this.events.off(event, handler); }

  notFound(handler) { this._notFound = handler; return this; }
  errorBoundary(handler) { this._errorBoundary = handler; return this; }
  share(values) {
    if (values && typeof values === 'object') Object.assign(this.locals, values);
    return this;
  }

  /* ------------------------------------------------------------------------ */
  /* Browser lifecycle                                                         */
  /* ------------------------------------------------------------------------ */

  start() {
    this._assertOpen();
    if (this._started || !isBrowser()) return this;
    this._started = true;

    // A strong SDSPA shell belongs to the RawNode server navigation runtime.
    // This router remains available for explicit resolution, but never installs
    // a competing full-page click/popstate owner unless forceClient is enabled.
    if (this.mode !== 'client' && !this.options.forceClient) {
      void this._emit('router:passive', { router: this, mode: this.mode });
      return this;
    }

    const popstate = (event) => {
      void this.resolve(location.href, 'GET', {
        source: 'popstate',
        history: 'none',
        historyState: event.state,
      });
    };
    this._listen(window, 'popstate', popstate);

    const click = (event) => {
      const anchor = findAnchor(event);
      if (!anchor || !shouldHandleAnchor(event, anchor, this.options)) return;
      event.preventDefault();
      void this.navigate(anchor.href, {
        source: 'link',
        state: extractLinkState(anchor),
      });
    };
    this._listen(document, 'click', click, { capture: this.options.captureLinks });

    if (this.options.captureForms) {
      const submit = (event) => {
        const form = event.target?.closest?.('form');
        if (!form || !shouldHandleForm(event, form, this.options)) return;
        event.preventDefault();
        void this._navigateForm(form, event.submitter).catch((error) => {
          this._report(error, { phase: 'form.navigation' });
        });
      };
      this._listen(document, 'submit', submit, { capture: true });
    }

    void this._emit('router:started', { router: this, mode: this.mode });
    return this;
  }

  stop() {
    for (const dispose of this._listeners.splice(0)) {
      try { dispose(); } catch {}
    }
    this._started = false;
    return this;
  }

  _listen(target, event, listener, options = undefined) {
    target?.addEventListener?.(event, listener, options);
    this._listeners.push(() => target?.removeEventListener?.(event, listener, options));
  }

  async _navigateForm(form, submitter = null) {
    const method = normalizeMethod(submitter?.formMethod || form.method || 'GET');
    const action = new URL(submitter?.formAction || form.action || location.href, location.href);
    const data = new FormData(form, submitter || undefined);
    if (method === 'GET' || method === 'HEAD') {
      for (const [key, value] of data) {
        if (typeof value === 'string') action.searchParams.append(key, value);
      }
      return this.navigate(action, { source: 'form', method, form, submitter });
    }
    const request = new Request(action, {
      method,
      body: data,
      credentials: 'same-origin',
      headers: { 'X-RawNode-Router': '1' },
    });
    return this.resolveRequest(request, {
      source: 'form',
      history: 'push',
      form,
      submitter,
    });
  }

  /* ------------------------------------------------------------------------ */
  /* Navigation                                                                */
  /* ------------------------------------------------------------------------ */

  async navigate(path, options = {}) {
    this._assertOpen();
    const url = new URL(path instanceof URL ? path.href : String(path), baseUrl());
    if (!this.options.allowCrossOrigin && isBrowser() && url.origin !== location.origin) {
      location.assign(url.href);
      return { external: true, url: url.href };
    }
    if (this.mode !== 'client' && !this.options.forceClient) {
      if (isBrowser()) {
        if (options.replace) location.replace(url.href);
        else location.assign(url.href);
        return { server: true, url: url.href };
      }
      throw new RouterError('Client navigation is disabled in server/SDSPA mode.', {
        code: 'ROUTER_CLIENT_NAVIGATION_DISABLED',
      });
    }
    return this.resolve(url, options.method || 'GET', {
      ...options,
      source: options.source || 'programmatic',
      history: options.history || (options.replace ? 'replace' : 'push'),
      historyState: options.state || options.historyState || null,
    });
  }

  resolve(url, method = 'GET', options = {}) {
    const target = new URL(url instanceof URL ? url.href : String(url), baseUrl());
    const request = new Request(target, {
      method: normalizeMethod(method),
      credentials: options.credentials || 'same-origin',
      headers: options.headers,
      signal: options.signal,
    });
    return this.resolveRequest(request, options);
  }

  async resolveRequest(nativeRequest, options = {}) {
    this._assertOpen();
    const url = new URL(nativeRequest.url, baseUrl());
    const method = normalizeMethod(nativeRequest.method || options.method || 'GET');

    if (this._activeNavigation && !this._activeNavigation.signal.aborted) {
      this._activeNavigation.abort(new NavigationAbortedError('Navigation was superseded.', {
        code: 'ROUTER_NAVIGATION_SUPERSEDED',
      }));
    }

    const transaction = new NavigationTransaction(this, {
      source: options.source,
      url,
      method,
      history: options.history,
      historyState: options.historyState,
      replace: options.replace,
      redirects: options.redirects,
    });
    this._activeNavigation = transaction;
    this._stats.navigations++;

    const linked = composeAbortSignals([nativeRequest.signal, options.signal, transaction.signal]);
    transaction.cleanup.defer(linked.dispose);

    try {
      transaction.transition('matching');
      await this._emit('navigation:start', { router: this, transaction, url, method });
      transaction.assertCurrent();

      const match = await this.trie.lookup(method, url.pathname, {
        signal: linked.signal,
        methodNotAllowed: true,
        context: { url, request: nativeRequest, router: this },
      });
      transaction.match = match;

      if (!match || match.methodNotAllowed) {
        transaction.transition('not-found');
        return await this._handleNotFound(nativeRequest, transaction, match, options);
      }

      const req = augmentRequest(nativeRequest, {
        router: this,
        transaction,
        url,
        method,
        params: match.params || {},
        query: queryObject(url.searchParams),
        meta: match.meta || {},
        route: match.route,
        signal: linked.signal,
        form: options.form,
        submitter: options.submitter,
      });
      const res = this._createResponse(req, transaction);
      transaction.request = req;
      transaction.response = res;

      transaction.transition('middleware');
      const middleware = this._resolveMiddleware(match.meta?.middleware || []);
      const destination = async () => {
        transaction.transition('handling');
        const result = await withDeadline(
          (signal) => match.handler(req, res, createRouteContext(this, transaction, signal)),
          {
            signal: linked.signal,
            timeoutMs: positiveNumber(match.meta?.timeoutMs ?? match.meta?.timeout ?? this.options.navigationTimeoutMs, 0),
            code: 'ROUTER_HANDLER_TIMEOUT',
            message: `Route '${match.route?.name || match.route?.path || url.pathname}' timed out.`,
          },
        );
        transaction.result = result;
        return result;
      };

      const result = await this._runMiddleware(
        [...this.guards, ...middleware],
        req,
        res,
        match.meta || {},
        destination,
        transaction,
      );

      transaction.assertCurrent();
      if (result === false || res.cancelled) {
        throw new NavigationCancelledError(res.cancelReason || 'Navigation middleware cancelled the request.');
      }
      if (typeof result === 'string' && !res.hasBody && !res.redirected) res.redirect(result);

      if (res.redirected) {
        transaction.transition('redirecting');
        return await this._followRedirect(res.redirected, transaction, options);
      }

      captureHandlerResult(res, result);
      transaction.transition('committing');
      const committed = await this._commit(transaction, req, res, match, options);
      transaction.transition('committed');
      transaction.committed = true;
      transaction.endedAt = nowMs();
      this._stats.committed++;
      this._recordNavigationDuration(transaction);
      await this._emit('navigation:committed', committed);
      return committed;
    } catch (error) {
      transaction.error = error;
      transaction.endedAt = nowMs();
      this._recordNavigationDuration(transaction);

      if (isAbortLike(error) || transaction.signal.aborted) {
        this._stats.aborted++;
        transaction.transition('aborted');
        await this._emit('navigation:aborted', { router: this, transaction, error });
        return { ok: false, aborted: true, transaction: transaction.snapshot(), error };
      }

      if (error instanceof NavigationCancelledError) {
        this._stats.cancelled++;
        transaction.transition('cancelled');
        await this._emit('navigation:cancelled', { router: this, transaction, error });
        return { ok: false, cancelled: true, transaction: transaction.snapshot(), error };
      }

      this._stats.errors++;
      this._stats.lastError = summarizeError(error);
      transaction.transition('failed');
      this._report(error, { phase: 'navigation', transaction });
      return await this._handleError(error, transaction, options);
    } finally {
      if (!transaction.committed) await transaction.close(transaction.error || transaction.signal.reason);
      if (this._activeNavigation === transaction) this._activeNavigation = null;
    }
  }

  async _handleNotFound(nativeRequest, transaction, match, options) {
    this._stats.notFound++;
    const url = transaction.url;
    const req = augmentRequest(nativeRequest, {
      router: this,
      transaction,
      url,
      method: transaction.method,
      params: {},
      query: queryObject(url.searchParams),
      meta: {},
      route: null,
      signal: transaction.signal,
    });
    const res = this._createResponse(req, transaction).status(match?.methodNotAllowed ? 405 : 404);
    if (match?.methodNotAllowed) res.header('Allow', (match.allowedMethods || []).join(', '));

    if (typeof this._notFound === 'function') {
      const result = await this._notFound(req, res, {
        router: this,
        transaction,
        allowedMethods: match?.allowedMethods || [],
      });
      captureHandlerResult(res, result);
    } else {
      res.node(createDefaultMessage(
        match?.methodNotAllowed ? '405 — Method Not Allowed' : '404 — Not Found',
        match?.methodNotAllowed
          ? `The route does not accept ${transaction.method}.`
          : `No route matched ${url.pathname}.`,
      ));
    }

    transaction.assertCurrent();
    const committed = await this._commit(transaction, req, res, null, options);
    transaction.committed = true;
    transaction.transition('committed');
    transaction.endedAt = nowMs();
    this._stats.committed++;
    this._recordNavigationDuration(transaction);
    await this._emit('navigation:not-found', committed);
    return committed;
  }

  async _handleError(error, transaction, options) {
    await this._emit('navigation:error', { router: this, transaction, error });

    if (typeof this._errorBoundary !== 'function') {
      if (this.options.throwUnhandled) throw error;
      return { ok: false, error, transaction: transaction.snapshot(), preserved: true };
    }

    try {
      const req = transaction.request || augmentRequest(new Request(transaction.url, { method: transaction.method }), {
        router: this,
        transaction,
        url: transaction.url,
        method: transaction.method,
        params: transaction.match?.params || {},
        query: queryObject(transaction.url.searchParams),
        meta: transaction.match?.meta || {},
        route: transaction.match?.route || null,
        signal: transaction.signal,
      });
      const res = transaction.response || this._createResponse(req, transaction).status(error.status || 500);
      const result = await this._errorBoundary(error, req, res, {
        router: this,
        transaction,
        retry: () => this.resolveRequest(req.raw || req, options),
      });
      captureHandlerResult(res, result);
      if (!res.hasBody && !res.redirected) return { ok: false, error, preserved: true, transaction: transaction.snapshot() };
      if (res.redirected) return await this._followRedirect(res.redirected, transaction, options);
      transaction.assertCurrent();
      const committed = await this._commit(transaction, req, res, transaction.match, options);
      transaction.committed = true;
      transaction.transition('committed-error-boundary');
      return { ...committed, recovered: true, error };
    } catch (boundaryError) {
      this._report(boundaryError, { phase: 'error-boundary', transaction });
      if (this.options.throwUnhandled) throw boundaryError;
      return { ok: false, error, boundaryError, preserved: true, transaction: transaction.snapshot() };
    }
  }

  async _followRedirect(redirect, transaction, options) {
    if (transaction.redirects >= this.options.maxRedirects) {
      throw new RouterError('Router redirect limit exceeded.', {
        code: 'ROUTER_REDIRECT_LIMIT',
        details: { maxRedirects: this.options.maxRedirects },
      });
    }
    this._stats.redirects++;
    const url = new URL(redirect.to, transaction.url);
    await transaction.close('redirect');
    if (this._activeNavigation === transaction) this._activeNavigation = null;
    return this.resolve(url, redirect.method || redirectMethod(transaction.method, redirect.status), {
      ...options,
      source: 'redirect',
      history: redirect.replace || redirect.status === 301 || redirect.status === 308 ? 'replace' : 'push',
      redirects: transaction.redirects + 1,
    });
  }

  async _commit(transaction, req, res, match, options = {}) {
    transaction.assertCurrent();
    if (!this.app && res.hasBody) throw new RouterError('Router outlet is not available.', { code: 'ROUTER_OUTLET_MISSING' });

    const oldPage = this.currentPage;
    const newCleanup = new AsyncCleanupStack({ name: `page:${transaction.id}` });
    collectCleanup(newCleanup, transaction.result);
    for (const cleanup of res.cleanups) newCleanup.defer(cleanup);

    if (res.hasBody) {
      const body = await resolveBody(res.body, res.bodyType, this.app?.ownerDocument || globalThis.document);
      transaction.assertCurrent();
      commitBody(this.app, body, {
        preserveFocus: this.options.preserveFocus,
        focusTarget: this.options.focusTarget,
      });
    }

    transaction.assertCurrent();
    if (transaction.history !== 'none' && isBrowser()) {
      const state = {
        ...(transaction.historyState && typeof transaction.historyState === 'object' ? transaction.historyState : {}),
        [this._historyStateKey]: {
          id: transaction.id,
          sequence: transaction.sequence,
          route: match?.route?.name || null,
        },
      };
      if (transaction.history === 'replace' || transaction.replace) history.replaceState(state, '', transaction.url.href);
      else history.pushState(state, '', transaction.url.href);
    }

    this.currentPage = {
      id: transaction.id,
      route: match?.route || null,
      match,
      request: req,
      response: res,
      cleanup: newCleanup,
      url: transaction.url.href,
      mountedAt: Date.now(),
    };
    this.currentCleanup = async (reason) => newCleanup.dispose(reason, {
      throwErrors: false,
      onError: (error) => this._report(error, { phase: 'page.cleanup', page: this.currentPage }),
    });
    this.currentRoute = match?.route || null;
    this.currentRequest = req;
    this.currentResponse = res;
    res.committed = true;

    // The previous page is disposed only after the replacement is safely in the
    // DOM and history has been committed. Failed navigation never tears it down.
    if (oldPage?.cleanup) {
      await oldPage.cleanup.dispose('navigation committed', {
        throwErrors: false,
        onError: (error) => this._report(error, { phase: 'page.cleanup.previous', page: oldPage }),
      });
    }

    await transaction.close('committed');
    return {
      ok: true,
      status: res.statusCode,
      headers: Object.fromEntries(res.headers.entries()),
      route: match?.route || null,
      match,
      request: req,
      response: res,
      transaction: transaction.snapshot(),
      result: transaction.result,
    };
  }

  async _runMiddleware(stack, req, res, meta, destination, transaction) {
    const middleware = stack.map((entry) => this._resolveMiddlewareEntry(entry)).filter(Boolean);
    let index = -1;

    const dispatch = async (position) => {
      transaction.assertCurrent();
      if (position <= index) {
        throw new RouterError('Router middleware called next() more than once.', {
          code: 'ROUTER_NEXT_CALLED_TWICE',
          details: { position },
        });
      }
      index = position;
      const entry = middleware[position];
      if (!entry) return destination();
      this._stats.middlewareRuns++;

      const handler = middlewareHandler(entry);
      let called = false;
      const next = async (value = undefined) => {
        if (called) throw new RouterError('Router middleware called next() more than once.', { code: 'ROUTER_NEXT_CALLED_TWICE' });
        called = true;
        if (value !== undefined) return value;
        return dispatch(position + 1);
      };

      const context = createRouteContext(this, transaction, transaction.signal, meta);
      const result = handler.length >= 3
        ? await handler.call(entry, req, res, next, context)
        : await handler.call(entry, req, res, meta, context);

      if (result === false || typeof result === 'string' || res.cancelled || res.redirected) return result;
      if (!called && result === undefined && this.options.autoContinueMiddleware) return dispatch(position + 1);
      return result;
    };

    return dispatch(0);
  }

  _resolveMiddleware(entries) {
    return toArray(entries).flat(Infinity).map((entry) => this._resolveMiddlewareEntry(entry)).filter(Boolean);
  }

  _resolveMiddlewareEntry(entry) {
    if (typeof entry === 'string') {
      const [name, ...params] = entry.split(':');
      const registered = this.middlewareRegistry.get(name);
      if (!registered) {
        if (this.options.missingMiddleware === 'ignore') return null;
        throw new RouterError(`Router middleware '${name}' is not registered.`, {
          code: 'ROUTER_MIDDLEWARE_NOT_FOUND',
          details: { name },
        });
      }
      if (!params.length) return registered;
      return {
        handle: (req, res, next, context) => middlewareHandler(registered)(req, res, next, { ...context, parameters: params }),
      };
    }
    if (typeof entry === 'function' && isClass(entry)) {
      return resolveFromContainer(this.options.container, entry) || new entry();
    }
    return entry;
  }

  _createResponse(req, transaction) {
    const router = this;
    const headers = new Headers();
    const cleanups = [];
    const response = {
      [ROUTER_RESPONSE]: true,
      __rawnodeClientResponse: true,
      router,
      transaction,
      request: req,
      locals: { ...router.locals },
      headers,
      statusCode: 200,
      body: null,
      bodyType: null,
      hasBody: false,
      committed: false,
      redirected: null,
      cancelled: false,
      cancelReason: null,
      cleanups,

      status(code) {
        const value = Number(code);
        if (!Number.isInteger(value) || value < 100 || value > 599) throw new RangeError(`Invalid response status '${code}'.`);
        this.statusCode = value;
        return this;
      },

      header(name, value) { headers.set(String(name), String(value)); return this; },
      set(name, value) { return this.header(name, value); },
      get(name) { return headers.get(String(name)); },
      type(value) { headers.set('Content-Type', String(value)); return this; },

      share(values) {
        if (values && typeof values === 'object') Object.assign(this.locals, values);
        return this;
      },

      onCleanup(cleanup) {
        if (typeof cleanup === 'function') cleanups.push(cleanup);
        return cleanup;
      },

      cancel(reason = 'Navigation cancelled') {
        this.cancelled = true;
        this.cancelReason = String(reason);
        return false;
      },

      async render(viewName, data = {}, renderOptions = {}) {
        transaction.assertCurrent();
        if (!router.engine || typeof router.engine.render !== 'function') {
          throw new RouterError('Router view engine does not expose render().', { code: 'ROUTER_ENGINE_INVALID' });
        }
        if (router.mode !== 'client' && !router.options.forceClient) {
          throw new RouterError(`Client view rendering is disabled in '${router.mode}' mode.`, {
            code: 'ROUTER_CLIENT_VIEW_RENDER_DISABLED',
            details: { view: viewName, mode: router.mode },
          });
        }
        const finalData = mergeSafe(router.locals, this.locals, data, {
          $request: req,
          $router: router,
          $route: transaction.match?.route || null,
          $params: req.params,
          $query: req.query,
          $signal: req.signal,
        });
        const rendered = await withDeadline(
          () => router.engine.render(viewName, finalData, renderOptions),
          {
            signal: transaction.signal,
            timeoutMs: positiveNumber(renderOptions.timeoutMs ?? router.options.renderTimeoutMs, 0),
            code: 'ROUTER_RENDER_TIMEOUT',
            message: `Rendering '${String(viewName)}' timed out.`,
          },
        );
        transaction.assertCurrent();
        this.body = rendered;
        this.bodyType = 'view';
        this.hasBody = true;
        return rendered;
      },

      node(value) { this.body = value; this.bodyType = 'node'; this.hasBody = true; return this; },
      html(value) { this.body = String(value ?? ''); this.bodyType = 'html'; this.hasBody = true; return this; },
      text(value) {
        this.body = String(value ?? '');
        this.bodyType = 'text';
        this.hasBody = true;
        if (!headers.has('Content-Type')) headers.set('Content-Type', 'text/plain; charset=utf-8');
        return this;
      },
      json(value, options = {}) {
        this.body = options.pretty === false ? JSON.stringify(value) : JSON.stringify(value, null, 2);
        this.bodyType = 'json';
        this.hasBody = true;
        if (!headers.has('Content-Type')) headers.set('Content-Type', 'application/json; charset=utf-8');
        return this;
      },
      send(value) {
        if (isNodeLike(value)) return this.node(value);
        if (typeof value === 'object' && value !== null) return this.json(value);
        return this.text(value);
      },

      redirect(to, status = 302, redirectOptions = {}) {
        const code = Number(status) || 302;
        if (!REDIRECT_STATUS.has(code)) throw new RangeError(`Invalid redirect status '${status}'.`);
        this.statusCode = code;
        this.redirected = {
          to: String(to),
          status: code,
          replace: redirectOptions.replace === true,
          method: redirectOptions.method,
        };
        return this;
      },
    };
    return response;
  }

  /* ------------------------------------------------------------------------ */
  /* Diagnostics and shutdown                                                  */
  /* ------------------------------------------------------------------------ */

  async prefetch(path, options = {}) {
    const url = new URL(path instanceof URL ? path.href : String(path), baseUrl());
    const match = await this.trie.lookup(options.method || 'GET', url.pathname, {
      signal: options.signal,
      context: { url, prefetch: true, router: this },
    });
    if (!match) return null;
    const hook = match.meta?.prefetch;
    if (typeof hook === 'function') await hook({ router: this, match, url, signal: options.signal });
    await this._emit('route:prefetched', { router: this, match, url });
    return match;
  }

  snapshot() {
    return {
      mode: this.mode,
      started: this._started,
      closed: this._closed,
      outlet: describeOutlet(this.app),
      current: this.currentPage ? {
        id: this.currentPage.id,
        url: this.currentPage.url,
        route: this.currentPage.route?.name || this.currentPage.route?.path || null,
        mountedAt: this.currentPage.mountedAt,
      } : null,
      activeNavigation: this._activeNavigation?.snapshot?.() || null,
      middlewareAliases: [...this.middlewareRegistry.keys()].sort(),
      globalMiddleware: this.guards.length,
      events: this.events.snapshot(),
      stats: { ...this._stats, uptimeMs: Date.now() - this._stats.createdAt },
      trie: this.trie.snapshot(),
      options: publicOptions(this.options),
    };
  }

  doctor() {
    const diagnostics = [];
    const trie = this.trie.doctor();
    diagnostics.push(...trie.diagnostics);
    if (!this.app && this.mode === 'client') diagnostics.push({ level: 'error', code: 'ROUTER_OUTLET_MISSING' });
    if (this.mode === 'client' && hasStrongSdspaShell() && !this.options.forceClient) {
      diagnostics.push({ level: 'error', code: 'ROUTER_SDSPA_OWNERSHIP_CONFLICT' });
    }
    if (this.guards.length > this.options.maxGlobalMiddleware) diagnostics.push({ level: 'warning', code: 'ROUTER_GLOBAL_MIDDLEWARE_HIGH', count: this.guards.length });
    return {
      ok: !diagnostics.some((item) => item.level === 'error'),
      diagnostics,
      snapshot: this.snapshot(),
    };
  }

  async close(reason = 'router closed') {
    if (this._closed) return;
    this._closed = true;
    this.stop();
    this._activeNavigation?.abort(new NavigationAbortedError(String(reason), { code: 'ROUTER_CLOSED' }));
    if (this._activeNavigation) await this._activeNavigation.close(reason);
    this._activeNavigation = null;
    if (this.currentPage?.cleanup) {
      await this.currentPage.cleanup.dispose(reason, {
        throwErrors: false,
        onError: (error) => this._report(error, { phase: 'router.close.page' }),
      });
    }
    this.currentPage = null;
    this.currentCleanup = null;
    this.currentRoute = null;
    this.currentRequest = null;
    this.currentResponse = null;
    await this._emit('router:closed', { router: this, reason });
    this.events.clear();
  }

  _assertOpen() {
    if (this._closed) throw new RouterError('Router is closed.', { code: 'ROUTER_CLOSED' });
  }

  _recordNavigationDuration(transaction) {
    const duration = (transaction.endedAt || nowMs()) - transaction.startedAt;
    this._stats.lastNavigationMs = duration;
    this._stats.maxNavigationMs = Math.max(this._stats.maxNavigationMs, duration);
  }

  async _emit(event, payload) {
    return this.events.emit(event, payload, {
      errorPolicy: this.options.hookErrorPolicy,
      onError: (error, emittedEvent) => this._report(error, { phase: 'router.event', event: emittedEvent }),
    });
  }

  _report(error, context = {}) {
    const normalized = error instanceof Error ? error : new Error(String(error));
    this.options.onError?.(normalized, context);
    try { this.options.logger?.error?.('[RawNode Reactive Router]', normalized, context); }
    catch {}
  }
}

/* -------------------------------------------------------------------------- */
/* Request/response helpers                                                    */
/* -------------------------------------------------------------------------- */

function augmentRequest(raw, input) {
  const values = {
    [ROUTER_REQUEST]: true,
    raw,
    router: input.router,
    transaction: input.transaction,
    urlObject: input.url,
    params: Object.freeze({ ...(input.params || {}) }),
    query: deepFreeze({ ...(input.query || {}) }),
    meta: deepFreeze({ ...(input.meta || {}) }),
    route: input.route || null,
    signal: input.signal,
    form: input.form || null,
    submitter: input.submitter || null,
    method: input.method,
    path: input.url.pathname,
    href: input.url.href,
    state: input.transaction?.historyState || null,
  };

  if (Object.isExtensible(raw)) {
    for (const [key, value] of Reflect.ownKeys(values).map((key) => [key, values[key]])) {
      try { Object.defineProperty(raw, key, { value, configurable: true, writable: true }); }
      catch { try { raw[key] = value; } catch {} }
    }
    return raw;
  }

  const facade = Object.create(null);
  Object.assign(facade, values);
  for (const key of ['headers', 'body', 'bodyUsed', 'credentials', 'destination', 'integrity', 'keepalive', 'mode', 'redirect', 'referrer', 'referrerPolicy']) {
    try { facade[key] = raw[key]; } catch {}
  }
  for (const method of ['arrayBuffer', 'blob', 'clone', 'formData', 'json', 'text']) {
    if (typeof raw[method] === 'function') facade[method] = raw[method].bind(raw);
  }
  return facade;
}

function captureHandlerResult(res, result) {
  if (result == null || result === res || res.hasBody || res.redirected || res.cancelled) return;
  if (typeof result === 'function') return;
  if (isNodeLike(result) || isDocumentFragmentLike(result)) res.node(result);
  else if (typeof result === 'string') res.html(result);
  else if (result && typeof result === 'object' && 'body' in result) {
    if (result.status) res.status(result.status);
    if (result.headers) for (const [name, value] of Object.entries(result.headers)) res.header(name, value);
    if (result.type === 'json') res.json(result.body);
    else if (result.type === 'text') res.text(result.body);
    else res.send(result.body);
    if (typeof result.cleanup === 'function') res.onCleanup(result.cleanup);
  }
}

function collectCleanup(stack, result) {
  if (typeof result === 'function') stack.defer(result);
  else if (result && typeof result === 'object') {
    if (typeof result.cleanup === 'function') stack.defer(result.cleanup);
    if (typeof result.unmount === 'function') stack.defer(() => result.unmount());
    else if (typeof result.close === 'function') stack.defer(() => result.close());
    else if (typeof result.dispose === 'function') stack.defer(() => result.dispose());
  }
}

async function resolveBody(body, bodyType, documentObject) {
  const value = await body;
  if (value == null) return documentObject?.createDocumentFragment?.() || null;
  if (isNodeLike(value) || isDocumentFragmentLike(value)) return value;

  // Explicit text and JSON responses are never interpreted as markup. This
  // prevents response helpers from becoming accidental HTML injection sinks.
  if (bodyType === 'text' || bodyType === 'json') {
    return documentObject?.createTextNode?.(String(value)) || String(value);
  }

  if (!documentObject) return String(value);
  const template = documentObject.createElement('template');
  template.innerHTML = String(value);
  return template.content;
}

function commitBody(outlet, body, options = {}) {
  if (!outlet) return;
  const documentObject = outlet.ownerDocument || globalThis.document;
  const active = options.preserveFocus ? documentObject?.activeElement : null;
  const activeId = active?.id || active?.getAttribute?.('data-rn-focus-key') || null;
  if (typeof outlet.replaceChildren === 'function') {
    if (body == null) outlet.replaceChildren();
    else if (typeof body === 'string') outlet.textContent = body;
    else outlet.replaceChildren(body);
  } else {
    outlet.innerHTML = '';
    if (typeof body === 'string') outlet.textContent = body;
    else if (body) outlet.appendChild(body);
  }
  if (activeId && documentObject) {
    const selector = active?.id
      ? `#${cssEscape(activeId)}`
      : `[data-rn-focus-key="${cssEscape(activeId)}"]`;
    documentObject.querySelector(selector)?.focus?.({ preventScroll: true });
  } else if (options.focusTarget) {
    outlet.querySelector?.(options.focusTarget)?.focus?.({ preventScroll: true });
  }
}

function createDefaultMessage(title, message) {
  if (typeof document === 'undefined') return `${title}\n${message}`;
  const section = document.createElement('section');
  section.setAttribute('role', 'alert');
  const heading = document.createElement('h1');
  heading.textContent = title;
  const paragraph = document.createElement('p');
  paragraph.textContent = message;
  section.append(heading, paragraph);
  return section;
}

/* -------------------------------------------------------------------------- */
/* Configuration and browser predicates                                        */
/* -------------------------------------------------------------------------- */

function normalizeRouterOptions(options = {}) {
  const profile = String(options.profile || 'compat').toLowerCase();
  const production = profile === 'production' || profile === 'enterprise' || profile === 'strict';
  return {
    profile,
    mode: options.mode || 'auto',
    autoStart: options.autoStart !== false,
    forceClient: options.forceClient === true,
    captureLinks: options.captureLinks !== false,
    captureForms: options.captureForms === true,
    allowCrossOrigin: options.allowCrossOrigin === true,
    allowHashNavigation: options.allowHashNavigation === true,
    navigationTimeoutMs: positiveNumber(options.navigationTimeoutMs, production ? 30_000 : 0),
    renderTimeoutMs: positiveNumber(options.renderTimeoutMs, production ? 30_000 : 0),
    maxRedirects: positiveInteger(options.maxRedirects, 10),
    maxGlobalMiddleware: positiveInteger(options.maxGlobalMiddleware, 256),
    duplicateMiddleware: options.duplicateMiddleware || (production ? 'error' : 'replace'),
    missingMiddleware: options.missingMiddleware || (production ? 'error' : 'warn'),
    autoContinueMiddleware: options.autoContinueMiddleware !== false,
    preserveFocus: options.preserveFocus !== false,
    focusTarget: options.focusTarget || '[autofocus], h1, [role="main"]',
    hookErrorPolicy: options.hookErrorPolicy || (production ? 'isolate' : 'propagate'),
    throwUnhandled: options.throwUnhandled === true,
    logger: options.logger || console,
    onError: typeof options.onError === 'function' ? options.onError : null,
    container: options.container || null,
    events: options.events || {},
    radix: {
      duplicate: options.duplicateRoutes || options.radix?.duplicate || (production ? 'error' : 'replace'),
      maxRoutes: positiveInteger(options.radix?.maxRoutes, 100_000),
      maxDepth: positiveInteger(options.radix?.maxDepth, 256),
      maxMatchSteps: positiveInteger(options.radix?.maxMatchSteps, 16_384),
      maxOptionalVariants: positiveInteger(options.radix?.maxOptionalVariants, 32),
      cacheSize: positiveInteger(options.radix?.cacheSize, 4096),
      decodeParams: options.radix?.decodeParams !== false,
      invalidEncoding: options.radix?.invalidEncoding || 'throw',
    },
  };
}

function resolveRouterMode(options) {
  const explicit = String(options.mode || 'auto').toLowerCase();
  if (explicit === 'client' || explicit === 'spa') return 'client';
  if (explicit === 'server' || explicit === 'sdspa' || explicit === 'passive') return 'server';
  if (globalThis.__RAWNODE_CLIENT_ROUTES__ === true) return 'client';
  if (globalThis.__RAWNODE_CLIENT_ROUTES__ === false) return 'server';
  if (globalThis.__RAWNODE_VIEW_MODE__ === 'server' || hasStrongSdspaShell()) return 'server';
  return 'client';
}

function hasStrongSdspaShell() {
  if (typeof document === 'undefined') return false;
  return document.body?.dataset?.sdspa === '1'
    || document.documentElement?.dataset?.sdspa === '1'
    || Boolean(document.querySelector(STRONG_SDSPA_SELECTOR));
}

function shouldHandleAnchor(event, anchor, options) {
  if (event.defaultPrevented || event.button !== 0) return false;
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return false;
  if (anchor.hasAttribute('download')) return false;
  if (anchor.target && anchor.target.toLowerCase() !== '_self') return false;
  if (anchor.closest('[contenteditable="true"]')) return false;
  if (anchor.dataset.router === 'false' || anchor.hasAttribute('data-no-router') || anchor.hasAttribute('data-no-spa')) return false;
  const rel = String(anchor.rel || '').toLowerCase().split(/\s+/);
  if (rel.includes('external')) return false;
  let url;
  try { url = new URL(anchor.href, location.href); } catch { return false; }
  if (!/^https?:$/.test(url.protocol)) return false;
  if (!options.allowCrossOrigin && url.origin !== location.origin) return false;
  if (!options.allowHashNavigation && url.pathname === location.pathname && url.search === location.search && url.hash) return false;
  return true;
}

function shouldHandleForm(event, form, options) {
  if (event.defaultPrevented) return false;
  if (form.dataset.router === 'false' || form.hasAttribute('data-no-router') || form.hasAttribute('data-no-spa')) return false;
  if (form.target && form.target.toLowerCase() !== '_self') return false;
  let action;
  try { action = new URL(form.action || location.href, location.href); } catch { return false; }
  return options.allowCrossOrigin || action.origin === location.origin;
}

function findAnchor(event) {
  const path = typeof event.composedPath === 'function' ? event.composedPath() : [];
  for (const item of path) if (item?.matches?.('a[href]')) return item;
  return event.target?.closest?.('a[href]') || null;
}

function extractLinkState(anchor) {
  const raw = anchor.getAttribute('data-router-state');
  if (!raw) return null;
  try { return JSON.parse(raw); } catch { return null; }
}

function createGroup(parent = null, options = {}) {
  const base = parent || { prefix: '', namePrefix: '', middleware: [], where: {}, meta: {} };
  return {
    prefix: joinRoutePath(base.prefix, options.prefix || ''),
    namePrefix: `${base.namePrefix || ''}${options.name || options.namePrefix || ''}`,
    middleware: [...(base.middleware || []), ...toArray(options.middleware)],
    where: { ...(base.where || {}), ...(options.where || {}) },
    meta: { ...(base.meta || {}), ...(options.meta || {}) },
  };
}

function joinRoutePath(prefix, path) {
  const left = String(prefix || '').replace(/^\/+|\/+$/g, '');
  const right = String(path || '/').replace(/^\/+|\/+$/g, '');
  return normalizePath(`/${[left, right].filter(Boolean).join('/')}` || '/');
}

function createRouteContext(router, transaction, signal, meta = transaction.match?.meta || {}) {
  return {
    router,
    transaction,
    signal,
    route: transaction.match?.route || null,
    match: transaction.match,
    meta,
    params: transaction.request?.params || transaction.match?.params || {},
    query: transaction.request?.query || {},
    onCleanup: (cleanup) => transaction.response?.onCleanup(cleanup) || transaction.cleanup.defer(cleanup),
    abort: (reason) => transaction.abort(reason),
    assertCurrent: () => transaction.assertCurrent(),
  };
}

function redirectMethod(method, status) {
  if (status === 303) return 'GET';
  if ((status === 301 || status === 302) && !SAFE_METHODS.has(method)) return 'GET';
  return method;
}

function isMiddlewareLike(value) {
  return typeof value === 'function' || typeof value?.handle === 'function';
}

function middlewareHandler(value) {
  if (typeof value === 'function') return value;
  if (typeof value?.handle === 'function') return value.handle.bind(value);
  throw new TypeError('Invalid router middleware.');
}

function resolveFromContainer(container, token) {
  try { return container?.resolve?.(token) || container?.make?.(token) || null; }
  catch { return null; }
}

function isClass(value) {
  if (typeof value !== 'function') return false;
  return /^class\s/.test(Function.prototype.toString.call(value))
    || Boolean(value.prototype?.handle);
}

function positiveInteger(value, fallback) {
  const number = Number(value);
  return Number.isSafeInteger(number) && number > 0 ? number : fallback;
}

function positiveNumber(value, fallback) {
  const number = Number(value);
  return Number.isFinite(number) && number >= 0 ? number : fallback;
}

function toArray(value) {
  if (value == null) return [];
  return Array.isArray(value) ? value : [value];
}

function looksLikeOutlet(value) {
  return typeof value === 'string'
    || typeof value?.appendChild === 'function'
    || typeof value?.replaceChildren === 'function';
}

function resolveOutlet(value) {
  if (typeof value === 'string' && typeof document !== 'undefined') return document.querySelector(value);
  return value || null;
}

function describeOutlet(outlet) {
  if (!outlet) return null;
  return {
    id: outlet.id || null,
    tag: outlet.tagName?.toLowerCase?.() || null,
    selector: outlet.id ? `#${outlet.id}` : null,
  };
}

function publicOptions(options) {
  const { logger: _logger, onError: _onError, container: _container, ...safe } = options;
  return deepFreeze({ ...safe, radix: { ...safe.radix } });
}

function baseUrl() {
  return typeof location !== 'undefined' ? location.href : 'http://rawnode.local/';
}

function isBrowser() {
  return typeof window !== 'undefined' && typeof document !== 'undefined';
}

function isNodeLike(value) {
  return value != null && typeof value === 'object' && typeof value.nodeType === 'number';
}

function isDocumentFragmentLike(value) {
  return value != null && typeof value === 'object' && value.nodeType === 11;
}

function isAbortLike(error) {
  return error?.name === 'AbortError'
    || error instanceof NavigationAbortedError
    || error?.code === 'ROUTER_NAVIGATION_ABORTED'
    || error?.code === 'ROUTER_NAVIGATION_SUPERSEDED';
}

function summarizeError(error) {
  return {
    at: Date.now(),
    name: error?.name || 'Error',
    code: error?.code || null,
    message: error?.message || String(error),
  };
}

function cssEscape(value) {
  if (globalThis.CSS?.escape) return globalThis.CSS.escape(String(value));
  return String(value).replace(/([ !"#$%&'()*+,./:;<=>?@[\\\]^`{|}~])/g, '\\$1');
}

export default Router;
