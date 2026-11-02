'use strict';

// resources/assets/js/reactive/core/Controller.js

import { store as defaultStore } from './Store.js';
import {
  AsyncCleanupStack,
  composeAbortSignals,
  createId,
  isPlainObject,
  nowMs,
  safeObject,
  throwIfAborted,
} from './MvcSupport.js';

export class ControllerError extends Error {
  constructor(status = 500, message = 'ControllerError', payload = null, options = {}) {
    super(message, options.cause ? { cause: options.cause } : undefined);
    this.name = options.name || 'ControllerError';
    this.code = options.code || 'CONTROLLER_ERROR';
    this.status = Number.isFinite(Number(status)) ? Number(status) : 500;
    this.payload = payload;
    this.details = options.details || null;
    this.headers = options.headers || null;
    this.expose = options.expose ?? this.status < 500;
    this.recoverable = options.recoverable ?? this.status < 500;
  }
}

export class ControllerTimeoutError extends ControllerError {
  constructor(action, timeoutMs, options = {}) {
    super(504, `Controller action '${action}' timed out after ${timeoutMs}ms.`, null, {
      ...options,
      name: 'ControllerTimeoutError',
      code: 'CONTROLLER_ACTION_TIMEOUT',
      recoverable: true,
      details: { ...(options.details || {}), action, timeoutMs },
    });
  }
}

function toArray(value) {
  if (value == null) return [];
  return Array.isArray(value) ? value : [value];
}

function matchesAction(actionName, only, except) {
  const onlyList = toArray(only).filter(Boolean).map(String);
  const exceptList = toArray(except).filter(Boolean).map(String);
  if (onlyList.length && !onlyList.includes(actionName)) return false;
  if (exceptList.length && exceptList.includes(actionName)) return false;
  return true;
}

function isDevelopment() {
  const global = globalThis;
  return global.__RN_DEV__ === true
    || global.__DEV__ === true
    || global.__RAWNODE_ENV__ === 'development';
}

function escapeHtml(value) {
  return String(value ?? '').replace(/[&<>"']/g, (character) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  })[character]);
}

function createExecutionProxy(controller, execution) {
  return new Proxy(controller, {
    get(target, property, receiver) {
      if (property === '_active' || property === '$execution') return execution;
      if (property === 'signal') return execution.signal;
      if (property === 'abortController') return execution.abortController;
      return Reflect.get(target, property, receiver);
    },
    set(target, property, value, receiver) {
      if (property === '_active' || property === '$execution') return true;
      return Reflect.set(target, property, value, target);
    },
    defineProperty(target, property, descriptor) {
      if (property === '_active' || property === '$execution') return true;
      return Reflect.defineProperty(target, property, descriptor);
    },
  });
}

function createResponseFacade(response, shared) {
  if (!response || typeof response !== 'object') return response;
  const facade = Object.create(response);
  for (const key of Reflect.ownKeys(response)) {
    if (key === 'render') continue;
    const value = response[key];
    if (typeof value === 'function') {
      try { Object.defineProperty(facade, key, { configurable: true, value: value.bind(response) }); } catch {}
    }
  }
  if (typeof response.render === 'function') {
    Object.defineProperty(facade, 'render', {
      configurable: true,
      value(viewName, data = {}, options = {}) {
        return response.render(viewName, { ...shared, ...(data || {}) }, options);
      },
    });
  }
  return facade;
}

/**
 * Production-grade browser MVC controller.
 *
 * Compatibility guarantees:
 * - Public subclass methods are still auto-bound as route actions.
 * - Express-style `(req, res, next)` and context-style `(ctx)` actions remain valid.
 * - `this.middleware`, `this.beforeEach`, `this.afterEach`, `this.share`,
 *   `this.onCleanup`, `this.signal`, `this.abort`, and route-mapping sugar remain.
 */
export default class Controller {
  constructor(dependencies = {}) {
    if (dependencies && typeof dependencies === 'object') Object.assign(this, dependencies);

    this.store ||= defaultStore;
    this.$store ||= typeof this.store?.getAsSignals === 'function' ? this.store.getAsSignals() : this.store;
    this.logger ||= globalThis.console;
    this.devErrors = typeof this.devErrors === 'boolean' ? this.devErrors : isDevelopment();
    this.devErrorView ||= null;
    this.actionTimeoutMs = Math.max(0, Number(this.actionTimeoutMs) || 0);
    this.middlewareTimeoutMs = Math.max(0, Number(this.middlewareTimeoutMs) || 0);
    this.errorPolicy ||= 'propagate'; // propagate | isolate
    this.cleanupErrorPolicy ||= 'isolate'; // propagate | isolate
    this.maxConcurrentActions = Math.max(1, Number(this.maxConcurrentActions) || 1024);

    this._shared = Object.create(null);
    this._middleware = [];
    this._before = [];
    this._after = [];
    this._rawActions = new Map();
    this._wrappedActions = new Map();
    this._executions = new Map();
    this._latestExecution = null;
    this._closed = false;

    this._reserved = new Set(Object.getOwnPropertyNames(Controller.prototype));
    for (const name of ['boot', 'onFinally', 'extendCtx', 'routes', 'authorize', 'validate', 'onActionStart', 'onActionEnd']) {
      this._reserved.add(name);
    }

    this._autoWrapActions();

    try {
      const bootResult = typeof this.boot === 'function' ? this.boot() : undefined;
      this.ready = Promise.resolve(bootResult).then(() => this);
    } catch (error) {
      this.ready = Promise.reject(error);
    }
  }

  controller(Router, prefixOrOptions, options) {
    const router = Router || this.router || this.Router || globalThis.Router;
    if (!router || typeof router.controller !== 'function') throw new ControllerError(500, '[Controller.controller] Router.controller(...) is not available', null, { code: 'CONTROLLER_ROUTER_MISSING' });
    return typeof prefixOrOptions === 'string'
      ? router.controller(prefixOrOptions, this, options || {})
      : router.controller(this, prefixOrOptions || {});
  }

  resource(Router, uri, options = {}) {
    const router = Router || this.router || this.Router || globalThis.Router;
    if (!router || typeof router.resource !== 'function') throw new ControllerError(500, '[Controller.resource] Router.resource(...) is not available', null, { code: 'CONTROLLER_ROUTER_MISSING' });
    return router.resource(uri, this, options);
  }

  resources(Router, definitions, sharedOptions = {}) {
    const router = Router || this.router || this.Router || globalThis.Router;
    if (!router || typeof router.resources !== 'function') throw new ControllerError(500, '[Controller.resources] Router.resources(...) is not available', null, { code: 'CONTROLLER_ROUTER_MISSING' });
    return router.resources(definitions, sharedOptions);
  }

  use(handler, options = {}) {
    if (typeof handler !== 'function') throw new TypeError('[Controller.use] handler must be a function');
    this._middleware.push({ fn: handler, only: options.only, except: options.except, timeoutMs: options.timeoutMs });
    return this;
  }

  middleware(handler, options = {}) { return this.use(handler, options); }

  beforeEach(handler, options = {}) {
    if (typeof handler !== 'function') throw new TypeError('[Controller.beforeEach] handler must be a function');
    this._before.push({ fn: handler, only: options.only, except: options.except, timeoutMs: options.timeoutMs });
    return this;
  }

  afterEach(handler, options = {}) {
    if (typeof handler !== 'function') throw new TypeError('[Controller.afterEach] handler must be a function');
    this._after.push({ fn: handler, only: options.only, except: options.except, timeoutMs: options.timeoutMs });
    return this;
  }

  share(key, value) {
    if (isPlainObject(key)) {
      for (const [name, item] of Object.entries(key)) {
        if (!['__proto__', 'prototype', 'constructor'].includes(name)) this._shared[name] = item;
      }
      return this;
    }
    if (typeof key !== 'string' || !key) throw new TypeError('[Controller.share] use share(object) or share(key, value)');
    this._shared[key] = value;
    return this;
  }

  shared() { return { ...this._shared }; }

  render(response, viewName, data = {}, options = {}) {
    if (typeof response?.render !== 'function') throw new ControllerError(500, '[Controller.render] response.render() is unavailable', null, { code: 'CONTROLLER_RESPONSE_RENDER_MISSING' });
    return response.render(viewName, { ...this._shared, ...(data || {}) }, options);
  }

  redirect(response, target, status = 302) {
    if (typeof response?.redirect !== 'function') throw new ControllerError(500, '[Controller.redirect] response.redirect() is unavailable', null, { code: 'CONTROLLER_RESPONSE_REDIRECT_MISSING' });
    return response.redirect(target, status);
  }

  json(response, data, status = undefined) {
    if (status != null && typeof response?.status === 'function') response.status(status);
    if (typeof response?.json !== 'function') throw new ControllerError(500, '[Controller.json] response.json() is unavailable', null, { code: 'CONTROLLER_RESPONSE_JSON_MISSING' });
    return response.json(data);
  }

  flashErrors(errors = {}) { this.store?.setErrors?.(errors); return errors; }
  flashOld(input = {}) { this.store?.setOldInput?.(input); return input; }
  clearFlash() { return this.store?.clearFlash?.(); }

  toast(message, type = 'info', ttlMs = undefined, options = {}) {
    if (typeof this.store?.addNotification !== 'function') return null;
    return this.store.addNotification(message, type, ttlMs, options);
  }

  onCleanup(cleanup, metadata = {}) {
    if (typeof cleanup !== 'function') return cleanup;
    const active = this._active || this._latestExecution;
    if (!active?.cleanups) {
      if (metadata.required) throw new ControllerError(500, 'onCleanup() was called outside an active controller action.', null, { code: 'CONTROLLER_CLEANUP_OUTSIDE_ACTION' });
      return cleanup;
    }
    active.cleanups.defer(cleanup);
    return cleanup;
  }

  get signal() { return this._active?.signal || this._latestExecution?.signal; }
  get abortController() { return this._active?.abortController || this._latestExecution?.abortController; }

  abort(status = 500, message = 'Aborted', payload = null, options = {}) {
    return new ControllerError(status, message, payload, {
      ...options,
      code: options.code || 'CONTROLLER_ABORTED',
    });
  }

  ctx(request = null, response = null, next = null, extra = {}) {
    const active = this._active || this._latestExecution || null;
    const req = request || active?.req || null;
    const res = response || active?.res || null;
    const action = extra.action ?? active?.action ?? null;
    const abortController = extra.abortController ?? active?.abortController ?? null;
    const signal = extra.signal ?? active?.signal ?? abortController?.signal;
    const controller = this;

    const context = {
      id: active?.id || createId('controller-context'),
      controller,
      action,
      startedAt: extra.startedAt ?? active?.startedAt ?? nowMs(),
      req,
      res,
      next: next || active?.next || null,
      params: req?.params || Object.create(null),
      bindings: req?.bindings || Object.create(null),
      query: req?.query || Object.create(null),
      locals: req?.locals || res?.locals || Object.create(null),
      route: req?.route || null,
      meta: req?.meta || req?.route?.meta || Object.create(null),
      store: controller.store,
      $store: controller.$store,
      abortController,
      signal,
      execution: active,
      render(viewName, data = {}, options = {}) { return controller.render(res, viewName, data, options); },
      redirect(target, status = 302) { return controller.redirect(res, target, status); },
      json(data, status = undefined) { return controller.json(res, data, status); },
      route(name, params, query) {
        const router = controller.router || controller.Router || globalThis.Router;
        const method = typeof router?.route === 'function' ? router.route : router?.url;
        return typeof method === 'function' ? method.call(router, name, params, query) : '';
      },
      redirectRoute(name, params, query, status = 302) {
        return controller.redirect(res, context.route(name, params, query), status);
      },
      flashErrors(errors = {}) { return controller.flashErrors(errors); },
      flashOld(input = {}) { return controller.flashOld(input); },
      clearFlash() { return controller.clearFlash(); },
      toast(message, type = 'info', ttlMs, options = {}) { return controller.toast(message, type, ttlMs, options); },
      onCleanup(cleanup, metadata = {}) { return controller.onCleanup(cleanup, metadata); },
      cleanup(cleanup, metadata = {}) { return controller.onCleanup(cleanup, metadata); },
      abort(status = 500, message = 'Aborted', payload = null, options = {}) { throw controller.abort(status, message, payload, options); },
      async fetch(input, init = {}) {
        if (typeof fetch !== 'function') throw new ControllerError(500, 'fetch() is unavailable.', null, { code: 'CONTROLLER_FETCH_UNAVAILABLE' });
        return fetch(input, { ...init, signal: init.signal || signal });
      },
      async resolveParam(name, raw, options = {}) {
        if (typeof controller.store?.resolveParam !== 'function') return raw;
        return controller.store.resolveParam(name, raw, { req, res, signal, ...options });
      },
      resolve(key, fallback = null) {
        try { return controller.app?.resolve?.(key) ?? controller.container?.resolve?.(key) ?? fallback; }
        catch { return fallback; }
      },
      emit(event, payload, options = {}) { return controller.emit?.(event, payload, { context, ...options }); },
    };

    if (typeof controller.extendCtx === 'function') controller.extendCtx(context);
    return context;
  }

  action(actionName) {
    const name = String(actionName || '').trim();
    if (!name) throw new TypeError('[Controller.action] actionName is required');
    if (this._wrappedActions.has(name)) return this._wrappedActions.get(name);

    const handler = async (request, response, next) => {
      if (this._closed) throw new ControllerError(503, `${this.constructor.name} is closed.`, null, { code: 'CONTROLLER_CLOSED' });
      if (this._executions.size >= this.maxConcurrentActions) throw new ControllerError(429, 'Controller concurrency limit exceeded.', null, { code: 'CONTROLLER_CONCURRENCY_EXCEEDED', recoverable: true });
      await this.ready;

      const startedAt = nowMs();
      const cleanups = new AsyncCleanupStack({ name: `${this.constructor.name}.${name}` });
      const localAbort = new AbortController();
      const linked = composeAbortSignals([request?.signal, request?.navigation?.signal, request?.route?.signal, localAbort.signal]);
      const timeoutMs = Math.max(0, Number(request?.meta?.timeoutMs ?? this.actionTimeoutMs) || 0);
      let timeout = null;
      let timeoutPromise = null;
      if (timeoutMs > 0) {
        timeoutPromise = new Promise((_, reject) => {
          timeout = setTimeout(() => {
            const error = new ControllerTimeoutError(name, timeoutMs);
            localAbort.abort(error);
            reject(error);
          }, timeoutMs);
        });
        cleanups.defer(() => clearTimeout(timeout));
      }
      cleanups.defer(() => linked.dispose());
      cleanups.defer(() => {
        if (!localAbort.signal.aborted) localAbort.abort(new ControllerError(499, 'Controller action disposed.', null, { code: 'CONTROLLER_DISPOSED', recoverable: true }));
      });

      const execution = {
        id: createId('controller-action'),
        action: name,
        req: request,
        originalRes: response,
        res: null,
        next,
        startedAt,
        abortController: localAbort,
        signal: linked.signal || localAbort.signal,
        cleanups,
        state: 'starting',
        result: undefined,
        error: null,
      };
      const scopedController = createExecutionProxy(this, execution);
      const scopedResponse = createResponseFacade(response, this._shared);
      execution.res = scopedResponse;
      const safeNext = (value) => {
        if (value instanceof Error) throw value;
        return value;
      };
      execution.next = safeNext;
      const context = scopedController.ctx(request, scopedResponse, safeNext, { action: name, startedAt, abortController: localAbort, signal: execution.signal });
      execution.ctx = context;
      this._executions.set(execution.id, execution);
      this._latestExecution = execution;
      this._metric('controller_actions_started_total', 1, { controller: this.constructor.name, action: name });

      try {
        throwIfAborted(execution.signal);
        execution.state = 'starting-hook';
        const started = normalizeControlResult(await scopedController.onActionStart?.(context));
        if (started.type !== 'continue') return await scopedController._shortCircuit(started, context, cleanups);

        execution.state = 'authorizing';
        const authorization = await scopedController.authorize?.(context);
        const authorizationResult = normalizeControlResult(authorization);
        if (authorizationResult.type !== 'continue') return await this._shortCircuit(authorizationResult, context, cleanups);

        execution.state = 'before';
        const before = await scopedController._runList(scopedController._before, name, context);
        if (before.type !== 'continue') return await scopedController._shortCircuit(before, context, cleanups);

        execution.state = 'middleware';
        const middleware = await scopedController._runList(scopedController._middleware, name, context);
        if (middleware.type !== 'continue') return await scopedController._shortCircuit(middleware, context, cleanups);

        execution.state = 'running';
        throwIfAborted(execution.signal);
        const raw = scopedController._rawActions.get(name);
        if (typeof raw !== 'function') throw new ControllerError(500, `Missing action '${name}' on ${this.constructor.name}.`, null, { code: 'CONTROLLER_ACTION_MISSING' });
        const actionWork = Promise.resolve().then(() => raw.length >= 2
          ? raw.call(scopedController, request, scopedResponse, safeNext)
          : raw.call(scopedController, context));
        const result = timeoutPromise
          ? await Promise.race([actionWork, timeoutPromise])
          : await actionWork;
        execution.result = result;

        const control = normalizeControlResult(result);
        if (control.type !== 'continue' && control.type !== 'cleanup') return await scopedController._shortCircuit(control, context, cleanups);
        if (control.type === 'cleanup') cleanups.defer(control.cleanup);

        execution.state = 'after';
        const after = await scopedController._runList(scopedController._after, name, context);
        if (after.type !== 'continue') return await scopedController._shortCircuit(after, context, cleanups);

        execution.state = 'completed';
        await scopedController.onActionEnd?.({ ...context, result });
        this._metric('controller_actions_completed_total', 1, { controller: this.constructor.name, action: name });
        return scopedController._cleanupHandle(cleanups, execution);
      } catch (error) {
        execution.state = execution.signal?.aborted ? 'aborted' : 'failed';
        execution.error = error;
        this._metric('controller_actions_failed_total', 1, { controller: this.constructor.name, action: name, code: error?.code || error?.name || 'Error' });
        const handled = await scopedController.onError(error, context);
        if (typeof handled === 'function') cleanups.defer(handled);
        if (handled === true || typeof handled === 'function') return scopedController._cleanupHandle(cleanups, execution);
        await cleanups.dispose(error, { throwErrors: false, onError: (cleanupError) => this._log('warn', '[Controller.cleanup] error', cleanupError) });
        throw error;
      } finally {
        if (timeout) clearTimeout(timeout);
        this._executions.delete(execution.id);
        if (this._latestExecution === execution) this._latestExecution = [...this._executions.values()].at(-1) || null;
        const elapsedMs = nowMs() - startedAt;
        this._observe('controller_action_duration_ms', elapsedMs, { controller: this.constructor.name, action: name, state: execution.state });
        try { await scopedController.onFinally?.({ ...context, elapsedMs, state: execution.state, error: execution.error, result: execution.result }); }
        catch (finallyError) {
          this._log('warn', `[${this.constructor.name}.${name}] onFinally failed`, finallyError);
          if (this.errorPolicy === 'propagate' && !execution.error) throw finallyError;
        }
      }
    };

    Object.defineProperties(handler, {
      controller: { value: this },
      actionName: { value: name },
      raw: { value: this._rawActions.get(name) },
    });
    this._wrappedActions.set(name, handler);
    return handler;
  }

  async authorize() { return true; }
  async validate(data) { return data; }

  async onError(error, context) {
    this._log('error', `[${this.constructor?.name || 'Controller'}:${context?.action || '?'}]`, error);
    const response = context?.res;
    if (!response) return false;

    if (this.devErrors && typeof response.render === 'function') {
      try {
        if (typeof this.devErrorView === 'function') {
          const result = await this.devErrorView(error, context);
          if (result?.view) { await response.render(result.view, result.data || {}); return true; }
          if (typeof result === 'string') { await response.render(result); return true; }
        } else if (typeof this.devErrorView === 'string') {
          await response.render(this.devErrorView, { error, status: error?.status || 500, message: error?.message || String(error), action: context?.action });
          return true;
        }
        const status = error?.status || 500;
        const stack = error?.stack || '';
        const html = `<section data-rn-controller-error style="padding:16px;max-width:980px;margin:20px auto;border:1px solid #dc2626;border-radius:10px;font-family:ui-monospace,monospace"><strong style="color:#b91c1c">Controller Error (${escapeHtml(context?.action || '?')})</strong><p>${escapeHtml(status)} ${escapeHtml(error?.name || 'Error')}</p><p>${escapeHtml(error?.message || String(error))}</p>${stack ? `<pre style="white-space:pre-wrap;overflow:auto">${escapeHtml(stack)}</pre>` : ''}</section>`;
        await response.render(html);
        return true;
      } catch (renderError) {
        this._log('warn', '[Controller.onError] development error rendering failed', renderError);
      }
    }

    if (typeof response.status === 'function') response.status(error?.status || 500);
    if (typeof response.json === 'function') {
      response.json({
        ok: false,
        error: {
          name: error?.name || 'Error',
          code: error?.code || 'CONTROLLER_ERROR',
          message: error?.expose === false ? 'Internal Server Error' : (error?.message || String(error)),
          status: error?.status || 500,
          payload: error?.expose === false ? null : (error?.payload || null),
        },
      });
      return true;
    }
    return false;
  }

  async close(reason = 'controller closed') {
    if (this._closed) return;
    this._closed = true;
    const errors = [];
    for (const execution of this._executions.values()) {
      try { execution.abortController.abort(new ControllerError(499, reason, null, { code: 'CONTROLLER_CLOSED', recoverable: true })); }
      catch {}
      try { await execution.cleanups.dispose(reason); } catch (error) { errors.push(error); }
    }
    this._executions.clear();
    this._latestExecution = null;
    if (typeof this.teardown === 'function') {
      try { await this.teardown(reason); } catch (error) { errors.push(error); }
    }
    if (errors.length === 1) throw errors[0];
    if (errors.length > 1) throw new AggregateError(errors, `${this.constructor.name} failed to close cleanly.`);
  }

  snapshot() {
    return {
      controller: this.constructor.name,
      closed: this._closed,
      actions: [...this._rawActions.keys()],
      middleware: this._middleware.length,
      beforeHooks: this._before.length,
      afterHooks: this._after.length,
      activeExecutions: [...this._executions.values()].map((execution) => ({
        id: execution.id,
        action: execution.action,
        state: execution.state,
        ageMs: nowMs() - execution.startedAt,
        aborted: execution.signal?.aborted || false,
      })),
    };
  }

  _autoWrapActions() {
    const definitions = new Map();
    let prototype = Object.getPrototypeOf(this);
    while (prototype && prototype !== Controller.prototype) {
      for (const name of Object.getOwnPropertyNames(prototype)) {
        if (!name || name === 'constructor' || name.startsWith('_') || this._reserved.has(name) || definitions.has(name)) continue;
        const descriptor = Object.getOwnPropertyDescriptor(prototype, name);
        if (typeof descriptor?.value === 'function') definitions.set(name, descriptor.value);
      }
      prototype = Object.getPrototypeOf(prototype);
    }

    for (const [name, raw] of definitions) {
      this._rawActions.set(name, raw);
      Object.defineProperty(this, name, {
        configurable: true,
        writable: true,
        value: this.action(name),
      });
    }
  }

  async _runList(list, actionName, context) {
    for (const entry of list) {
      if (!entry || typeof entry.fn !== 'function' || !matchesAction(actionName, entry.only, entry.except)) continue;
      throwIfAborted(context.signal);
      const output = await this._callHookOrMiddleware(entry.fn, context, entry.timeoutMs);
      const control = normalizeControlResult(output);
      if (control.type === 'cleanup') { this.onCleanup(control.cleanup); continue; }
      if (control.type !== 'continue') return control;
    }
    return { type: 'continue' };
  }

  async _callHookOrMiddleware(handler, context, timeoutOverride = undefined) {
    const timeoutMs = Math.max(0, Number(timeoutOverride ?? this.middlewareTimeoutMs) || 0);
    const invoke = async () => {
      if (handler.length < 3) return await handler.call(this, context);
      return await new Promise((resolve, reject) => {
        let settled = false;
        const settle = (fn, value) => {
          if (settled) return;
          settled = true;
          fn(value);
        };
        const next = (value) => value instanceof Error ? settle(reject, value) : settle(resolve, value);
        try {
          const result = handler.call(this, context.req, context.res, next);
          if (result && typeof result.then === 'function') result.then((value) => { if (value !== undefined) settle(resolve, value); }).catch((error) => settle(reject, error));
          else if (result !== undefined) settle(resolve, result);
        } catch (error) { settle(reject, error); }
      });
    };

    if (!(timeoutMs > 0)) return await invoke();
    let timer;
    try {
      return await Promise.race([
        invoke(),
        new Promise((_, reject) => {
          timer = setTimeout(() => reject(new ControllerTimeoutError(context.action || 'middleware', timeoutMs, { code: 'CONTROLLER_MIDDLEWARE_TIMEOUT' })), timeoutMs);
          timer.unref?.();
        }),
      ]);
    } finally { if (timer) clearTimeout(timer); }
  }

  async _shortCircuit(result, context, cleanups) {
    if (result.type === 'redirect') await context.res?.redirect?.(result.to, result.status || 302);
    if (result.type === 'error') throw result.error;
    return this._cleanupHandle(cleanups, context.execution);
  }

  _cleanupHandle(cleanups, execution) {
    const handle = async (reason = 'route disposed') => {
      if (execution && execution.state !== 'disposed') execution.state = 'disposed';
      await cleanups.dispose(reason, {
        throwErrors: this.cleanupErrorPolicy === 'propagate',
        onError: (error) => this._log('warn', '[Controller.cleanup] error', error),
      });
    };
    Object.defineProperties(handle, {
      executionId: { value: execution?.id || null },
      controller: { value: this },
    });
    return handle;
  }

  _metric(name, value, labels) { try { this.metrics?.increment?.(name, value, labels); } catch {} }
  _observe(name, value, labels) { try { this.metrics?.observe?.(name, value, labels); } catch {} }
  _log(level, message, error) {
    const logger = this.logger || globalThis.console;
    try { (logger?.[level] || logger?.log)?.call(logger, message, error); } catch {}
  }
}

function normalizeControlResult(value) {
  if (value === undefined || value === null || value === true) return { type: 'continue', value };
  if (value === false) return { type: 'cancel' };
  if (typeof value === 'string' || value instanceof URL) return { type: 'redirect', to: String(value) };
  if (typeof value === 'function') return { type: 'cleanup', cleanup: value };
  if (value instanceof Error) return { type: 'error', error: value };
  if (isPlainObject(value) && value.type && ['continue', 'cancel', 'redirect', 'cleanup', 'error'].includes(value.type)) return value;
  return { type: 'continue', value };
}

export { Controller };
