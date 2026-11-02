'use strict';

// resources/assets/js/reactive/core/Route.js

import {
  appendQuery,
  deepFreeze,
  isPlainObject,
  normalizeMethod,
  normalizePath,
  normalizeViewName,
} from './MvcSupport.js';

export class RouteConfigurationError extends Error {
  constructor(message, options = {}) {
    super(message, options.cause ? { cause: options.cause } : undefined);
    this.name = 'RouteConfigurationError';
    this.code = options.code || 'ROUTE_CONFIGURATION_ERROR';
    this.details = options.details || null;
  }
}

/**
 * Immutable route definition plus backwards-compatible static route helpers.
 */
export class Route {
  constructor(options = {}) {
    if (typeof options === 'string') options = { path: options };
    if (!options || typeof options !== 'object') throw new RouteConfigurationError('Route options must be an object.');
    this.method = normalizeMethod(options.method || 'GET');
    this.path = normalizePath(options.path || '/');
    this.handler = options.handler || null;
    this.name = options.name ? String(options.name) : null;
    this.middleware = Object.freeze(toArray(options.middleware).filter(Boolean));
    this.where = deepFreeze(isPlainObject(options.where) ? { ...options.where } : {});
    this.meta = deepFreeze(isPlainObject(options.meta) ? { ...options.meta } : {});
    this.defaults = deepFreeze(isPlainObject(options.defaults) ? { ...options.defaults } : {});
    this.timeoutMs = Math.max(0, Number(options.timeoutMs || options.timeout) || 0);
    this.cache = deepFreeze(isPlainObject(options.cache) ? { ...options.cache } : {});
    this.assets = Object.freeze(toArray(options.assets).filter(Boolean));
    this.createdAt = Date.now();
    Object.freeze(this);
  }

  with(patch = {}) {
    return new Route({
      ...this,
      ...patch,
      middleware: patch.middleware ?? this.middleware,
      where: patch.where ?? this.where,
      meta: patch.meta ?? this.meta,
      defaults: patch.defaults ?? this.defaults,
      cache: patch.cache ?? this.cache,
      assets: patch.assets ?? this.assets,
    });
  }

  url(params = {}, query = {}) {
    let path = this.path;
    path = path.replace(/\{([A-Za-z_$][A-Za-z0-9_$-]*)(\?)?\}/g, (_all, key, optional) => serializeParam(key, params, optional));
    path = path.replace(/:([A-Za-z_$][A-Za-z0-9_$-]*)(?:\([^)]*\))?(\?)?/g, (_all, key, optional) => serializeParam(key, params, optional));
    path = path.replace(/\*([A-Za-z_$][A-Za-z0-9_$-]*)?/g, (_all, key) => {
      const value = params[key || 'wildcard'];
      return value == null ? '' : String(value).split('/').map(encodeURIComponent).join('/');
    });
    return appendQuery(normalizePath(path), query);
  }

  /**
   * Backwards-compatible server view helper.
   *
   * Existing behavior is preserved: req.view is always populated. A browser
   * Router response may opt into immediate rendering by setting
   * `res.__rawnodeClientResponse === true`, or callers may pass { render: true }.
   */
  static view(viewName, defaultData = {}, options = {}) {
    const name = normalizeViewName(viewName, { strict: options.strict !== false });
    const handler = async (req, res) => {
      const resolved = typeof defaultData === 'function'
        ? await defaultData(req, res)
        : defaultData;
      const data = isPlainObject(resolved) ? { ...resolved } : (resolved ?? {});
      req.view = { name, data };
      if ((options.render === true || res?.__rawnodeClientResponse === true) && typeof res?.render === 'function') {
        return await res.render(name, data, options.renderOptions || {});
      }
      return req.view;
    };
    defineHandlerMetadata(handler, { type: 'view', view: name, data: defaultData });
    return handler;
  }

  /** Render a view directly when used by the browser MVC Router. */
  static render(viewName, defaultData = {}, options = {}) {
    return this.view(viewName, defaultData, { ...options, render: true });
  }

  static redirect(target, status = 302, options = {}) {
    const handler = async (req, res) => {
      const to = typeof target === 'function' ? await target(req, res) : target;
      if (typeof res?.redirect === 'function') return res.redirect(String(to), status, options);
      req.redirect = { to: String(to), status };
      return req.redirect;
    };
    defineHandlerMetadata(handler, { type: 'redirect', status });
    return handler;
  }

  static json(value, status = 200, options = {}) {
    const handler = async (req, res) => {
      const payload = typeof value === 'function' ? await value(req, res) : value;
      if (typeof res?.status === 'function') res.status(status);
      if (typeof res?.json === 'function') return res.json(payload, options);
      req.response = { type: 'json', status, payload };
      return req.response;
    };
    defineHandlerMetadata(handler, { type: 'json', status });
    return handler;
  }

  static text(value, status = 200, options = {}) {
    const handler = async (req, res) => {
      const payload = typeof value === 'function' ? await value(req, res) : value;
      if (typeof res?.status === 'function') res.status(status);
      if (typeof res?.text === 'function') return res.text(payload, options);
      req.response = { type: 'text', status, payload: String(payload ?? '') };
      return req.response;
    };
    defineHandlerMetadata(handler, { type: 'text', status });
    return handler;
  }

  static controller(controller, action, options = {}) {
    if (!controller) throw new RouteConfigurationError('Route.controller requires a controller.');
    const name = String(action || '').trim();
    if (!name) throw new RouteConfigurationError('Route.controller requires an action name.');
    const handler = async (...args) => {
      const instance = typeof controller === 'function' && controller.prototype
        ? new controller(options.dependencies || {})
        : controller;
      const method = typeof instance.action === 'function' ? instance.action(name) : instance[name];
      if (typeof method !== 'function') {
        throw new RouteConfigurationError(`Controller action '${name}' does not exist.`, {
          code: 'ROUTE_CONTROLLER_ACTION_MISSING',
          details: { controller: instance?.constructor?.name || 'Controller', action: name },
        });
      }
      return await method.apply(instance, args);
    };
    defineHandlerMetadata(handler, { type: 'controller', action: name });
    return handler;
  }

  static lazy(loader, exportName = 'default', options = {}) {
    if (typeof loader !== 'function') throw new RouteConfigurationError('Route.lazy requires a loader function.');
    let modulePromise = null;
    const handler = async (...args) => {
      if (!modulePromise || options.cache === false) modulePromise = Promise.resolve().then(loader);
      const module = await modulePromise;
      const destination = exportName ? module?.[exportName] : module;
      if (typeof destination !== 'function') {
        throw new RouteConfigurationError(`Lazy route export '${exportName}' is not a function.`, {
          code: 'ROUTE_LAZY_EXPORT_INVALID',
        });
      }
      return await destination(...args);
    };
    defineHandlerMetadata(handler, { type: 'lazy', exportName });
    return handler;
  }

  static compose(...handlers) {
    const stack = handlers.flat(Infinity).filter(Boolean);
    if (!stack.length || stack.some((handler) => typeof handler !== 'function')) {
      throw new RouteConfigurationError('Route.compose requires functions.');
    }
    return async (req, res, next) => {
      let index = -1;
      const dispatch = async (position) => {
        if (position <= index) throw new RouteConfigurationError('Route.compose next() called more than once.', { code: 'ROUTE_NEXT_CALLED_TWICE' });
        index = position;
        const handler = stack[position];
        if (!handler) return next?.();
        let called = false;
        const localNext = async (value) => {
          if (called) throw new RouteConfigurationError('Route.compose next() called more than once.', { code: 'ROUTE_NEXT_CALLED_TWICE' });
          called = true;
          if (value !== undefined) return value;
          return dispatch(position + 1);
        };
        const result = await handler(req, res, localNext);
        if (!called && result === undefined) return dispatch(position + 1);
        return result;
      };
      return dispatch(0);
    };
  }
}

function toArray(value) {
  if (value == null) return [];
  return Array.isArray(value) ? value : [value];
}

function serializeParam(key, params, optional) {
  let value = params?.[key];
  if (value == null || value === '') {
    if (optional) return '';
    throw new RouteConfigurationError(`Missing route parameter '${key}'.`, {
      code: 'ROUTE_PARAM_MISSING',
      details: { key },
    });
  }
  if (value && typeof value === 'object') {
    value = value.toRouteKey?.()
      ?? value.getRouteKey?.()
      ?? value.toParam?.(key)
      ?? value[key]
      ?? value.slug
      ?? value.id;
  }
  if (value == null) throw new RouteConfigurationError(`Unable to serialize route parameter '${key}'.`, { code: 'ROUTE_PARAM_UNSERIALIZABLE' });
  return encodeURIComponent(String(value));
}

function defineHandlerMetadata(handler, metadata) {
  Object.defineProperty(handler, 'route', {
    configurable: false,
    enumerable: false,
    writable: false,
    value: Object.freeze({ ...metadata }),
  });
}

export default Route;
