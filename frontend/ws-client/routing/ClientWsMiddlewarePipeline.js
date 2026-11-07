'use strict';

import {
  ClientWsRouteConfigurationError,
  ClientWsRouteTimeoutError,
} from './errors/ClientWsRouteError.js';

export class ClientWsMiddlewarePipeline {
  constructor(options = {}) {
    this.container = options.container || null;
    this.aliases = new Map(Object.entries(options.aliases || {}));
    this.maximumDepth = Math.max(1, Number(options.maxDepth) || 64);
    this.timeoutMs = Math.max(0, Number(options.timeoutMs) || 0);
    this.controllerFactory = options.controllerFactory || null;
  }

  alias(name, middleware) {
    this.aliases.set(String(name), middleware);
    return this;
  }

  compile(middleware, destination, options = {}) {
    if (typeof destination !== 'function') {
      throw new ClientWsRouteConfigurationError(
        'WebSocket client route destination must be callable.',
      );
    }

    const stack = (middleware || []).map((entry) => this.prepare(entry));

    if (stack.length > this.maximumDepth) {
      throw new ClientWsRouteConfigurationError(
        `WebSocket client middleware depth exceeds ${this.maximumDepth}.`,
        {
          route: options.route?.nameOrSignature,
        },
      );
    }

    const execute = async (context) => {
      let lastIndex = -1;

      const dispatch = async (index) => {
        if (index <= lastIndex) {
          throw new ClientWsRouteConfigurationError(
            'WebSocket client middleware called next() more than once.',
            {
              route: options.route?.nameOrSignature,
            },
          );
        }

        lastIndex = index;

        if (index === stack.length) {
          return await destination(context);
        }

        const current = stack[index];

        return await current(
          context.request,
          context.response,
          () => dispatch(index + 1),
          context,
        );
      };

      return await dispatch(0);
    };

    const timeoutMs = Math.max(
      0,
      Number(options.timeoutMs ?? this.timeoutMs) || 0,
    );

    return timeoutMs > 0
      ? (context) => withTimeout(
          execute(context),
          timeoutMs,
          context.signal,
          options.route,
        )
      : execute;
  }

  prepare(entry) {
    const resolved = this.resolve(entry);

    if (typeof resolved === 'function' && !isClass(resolved)) {
      return async (request, response, next, context) => (
        await resolved(request, response, next, context)
      );
    }

    if (typeof resolved === 'function' && isClass(resolved)) {
      return async (request, response, next, context) => {
        const instance = this.instantiate(resolved, context);

        if (typeof instance?.handle !== 'function') {
          throw new ClientWsRouteConfigurationError(
            `WebSocket client middleware '${resolved.name || 'anonymous'}' must expose handle().`,
          );
        }

        return await instance.handle(request, response, next, context);
      };
    }

    if (resolved && typeof resolved.handle === 'function') {
      return async (request, response, next, context) => (
        await resolved.handle(request, response, next, context)
      );
    }

    throw new ClientWsRouteConfigurationError(
      `Unsupported WebSocket client middleware '${describe(entry)}'.`,
    );
  }

  resolve(entry) {
    if (typeof entry !== 'string') return entry;

    if (this.aliases.has(entry)) return this.aliases.get(entry);

    const container = this.container;

    for (const key of [
      entry,
      `middleware.${entry}`,
      `ws.middleware.${entry}`,
      `client.ws.middleware.${entry}`,
    ]) {
      try {
        const value = container?.tryResolve?.(key) ?? container?.resolve?.(key);
        if (value != null) return value;
      } catch {
        // Try the next binding shape.
      }
    }

    throw new ClientWsRouteConfigurationError(
      `WebSocket client middleware alias '${entry}' is not registered.`,
    );
  }

  instantiate(Type, context) {
    const container = context?.container || this.container;

    try {
      const resolved = container?.tryResolve?.(Type) ?? container?.resolve?.(Type);
      if (resolved != null) return resolved;
    } catch {
      // Fall through to browser-side construction.
    }

    if (typeof this.controllerFactory === 'function') {
      const value = this.controllerFactory(Type, context);
      if (value != null) return value;
    }

    return new Type(context?.app || null);
  }
}

function withTimeout(value, timeoutMs, signal, route) {
  if (signal?.aborted) {
    return Promise.reject(signal.reason || new Error('Aborted'));
  }

  let timer = null;
  let abort = null;

  const racers = [Promise.resolve(value)];

  racers.push(new Promise((_, reject) => {
    timer = setTimeout(() => {
      reject(
        new ClientWsRouteTimeoutError(
          `WebSocket client route timed out after ${timeoutMs}ms.`,
          {
            route: route?.nameOrSignature,
            event: route?.eventValue,
            namespace: route?.namespaceValue,
            details: {
              timeoutMs,
            },
          },
        ),
      );
    }, timeoutMs);

    timer.unref?.();
  }));

  if (signal) {
    racers.push(new Promise((_, reject) => {
      abort = () => reject(signal.reason || new Error('Aborted'));
      signal.addEventListener('abort', abort, { once: true });
    }));
  }

  return Promise.race(racers).finally(() => {
    if (timer) clearTimeout(timer);
    if (signal && abort) signal.removeEventListener('abort', abort);
  });
}

function isClass(value) {
  return (
    typeof value === 'function' &&
    /^class\s/u.test(Function.prototype.toString.call(value))
  );
}

function describe(value) {
  if (typeof value === 'string') return value;
  if (typeof value === 'function') return value.name || 'anonymous';
  return value?.constructor?.name || String(value);
}

export default ClientWsMiddlewarePipeline;
