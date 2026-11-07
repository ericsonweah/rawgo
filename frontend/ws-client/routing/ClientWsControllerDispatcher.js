'use strict';

import ClientWsRequest from './ClientWsRequest.js';
import ClientWsResponse from './ClientWsResponse.js';
import ClientWsMiddlewarePipeline from './ClientWsMiddlewarePipeline.js';
import {
  ClientWsAckRequiredError,
  ClientWsPayloadTooLargeError,
  ClientWsRouteConfigurationError,
  ClientWsRouteTimeoutError,
} from './errors/ClientWsRouteError.js';
import { estimateBytes } from './safe.js';

export class ClientWsControllerDispatcher {
  constructor(options = {}) {
    this.router = options.router || null;
    this.socket = options.socket || this.router?.socket || null;
    this.app = options.app || null;
    this.container = options.container || this.app?.container || null;
    this.production = options.production === true;
    this.defaultTimeoutMs = Math.max(0, Number(options.timeoutMs) || 30_000);
    this.controllerFactory = options.controllerFactory || null;
    this.pipeline = options.pipeline || new ClientWsMiddlewarePipeline({
      container: this.container,
      aliases: options.middlewareAliases,
      maxDepth: options.middlewareMaxDepth || 64,
      timeoutMs: options.middlewareTimeoutMs || 0,
      controllerFactory: this.controllerFactory,
    });
    this.sequence = 0;
  }

  compile(route, globalMiddleware = []) {
    if (route.kind === 'command') return null;

    const action = this.prepareHandler(route.handler, route);
    const middleware = [
      ...(globalMiddleware || []),
      ...(route.middlewares || []),
    ];

    const destination = async (context) => {
      await validateSchema(
        route.schemaDefinition,
        context.request,
        context,
      );

      const result = await action(
        context.request,
        context.response,
        context,
      );

      if (route.kind === 'event' && route.ackPolicy.mode !== 'none') {
        if (
          result !== undefined &&
          !context.response.acknowledged &&
          context.response.acknowledge
        ) {
          context.response.ack(result);
        }

        if (
          route.ackPolicy.mode === 'required' &&
          !context.response.acknowledged
        ) {
          throw new ClientWsAckRequiredError(
            `WebSocket client route '${route.nameOrSignature}' requires an acknowledgement.`,
            {
              route: route.nameOrSignature,
              event: route.eventValue,
              namespace: route.namespaceValue,
            },
          );
        }
      }

      return result;
    };

    const piped = this.pipeline.compile(
      middleware,
      destination,
      {
        route,
        timeoutMs: route.timeoutMs || this.defaultTimeoutMs,
      },
    );

    route.setDispatch(async (native = {}) => {
      const controller = new AbortController();
      const linked = linkAbortSignals([
        native.signal,
        controller.signal,
      ]);
      const request = new ClientWsRequest({
        ...native,
        id: native.id || `${this.socket?.id || 'ws-client'}:${++this.sequence}`,
        socket: native.socket || this.socket,
        namespace: native.namespace || route.namespaceValue,
        route,
        signal: linked.signal,
        app: native.app || this.app,
        container: native.container || this.container,
      });
      const response = new ClientWsResponse({
        socket: request.socket,
        router: this.router,
        route,
        ack: native.ack,
        production: this.production,
      });
      const context = {
        protocol: 'ws',
        runtime: 'browser',
        kind: route.kind,
        route,
        request,
        response,
        socket: request.socket,
        app: request.app,
        container: request.container,
        signal: linked.signal,
        native,
      };

      try {
        return await piped(context);
      } catch (error) {
        response.error(error);
        throw error;
      } finally {
        linked.dispose();
      }
    });

    return route._dispatch;
  }

  async dispatch(route, native = {}) {
    const bytes = estimateBytes(native.payload);

    if (
      route.payloadLimitBytes > 0 &&
      bytes > route.payloadLimitBytes
    ) {
      const error = new ClientWsPayloadTooLargeError(
        'WebSocket client route payload exceeds its configured limit.',
        {
          route: route.nameOrSignature,
          event: native.event || route.eventValue,
          namespace: route.namespaceValue,
          details: {
            bytes,
            maximum: route.payloadLimitBytes,
          },
        },
      );

      const response = new ClientWsResponse({
        socket: native.socket || this.socket,
        router: this.router,
        route,
        ack: native.ack,
        production: this.production,
      });

      response.error(error);
      throw error;
    }

    return await route.dispatch({
      ...native,
      socket: native.socket || this.socket,
    });
  }

  prepareHandler(handler, route) {
    if (typeof handler === 'function' && !isClass(handler)) {
      return async (request, response, context) => (
        await handler(request, response, context)
      );
    }

    let target = handler;
    let action = 'handle';

    if (Array.isArray(handler)) {
      [target, action = 'handle'] = handler;
    } else if (typeof handler === 'string') {
      [target, action = 'handle'] = handler.split('@');
    }

    if (!target) {
      throw new ClientWsRouteConfigurationError(
        `WebSocket client route '${route.nameOrSignature}' requires a handler.`,
        {
          route: route.nameOrSignature,
        },
      );
    }

    return async (request, response, context) => {
      const instance = this.resolveTarget(target, context);
      const method = typeof instance === 'function' && action === 'handle'
        ? instance
        : instance?.[action];

      if (typeof method !== 'function') {
        throw new ClientWsRouteConfigurationError(
          `WebSocket client controller '${describe(target)}' does not expose '${action}()'.`,
          {
            route: route.nameOrSignature,
          },
        );
      }

      let result;

      try {
        if (typeof instance?.before === 'function') {
          await instance.before(request, response, context);
        }

        result = await method.call(instance, request, response, context);

        if (typeof instance?.after === 'function') {
          const after = await instance.after(
            request,
            response,
            result,
            context,
          );

          if (after !== undefined) result = after;
        }

        return result;
      } catch (error) {
        if (typeof instance?.onError === 'function') {
          const recovered = await instance.onError(
            error,
            request,
            response,
            context,
          );

          if (recovered !== undefined) return recovered;
        }

        throw error;
      } finally {
        if (typeof instance?.onFinally === 'function') {
          await instance.onFinally(request, response, context);
        }
      }
    };
  }

  resolveTarget(target, context) {
    if (target && typeof target === 'object') return target;

    const container = context?.container || this.container;

    for (const key of [target, typeof target === 'string' ? target : null]) {
      if (key == null) continue;

      try {
        const value = container?.tryResolve?.(key) ?? container?.resolve?.(key);
        if (value != null) return value;
      } catch {
        // Browser-side fallback below.
      }
    }

    if (typeof this.controllerFactory === 'function') {
      const value = this.controllerFactory(target, context);
      if (value != null) return value;
    }

    if (typeof target === 'function' && isClass(target)) {
      return new target(context?.app || null);
    }

    if (typeof target === 'function') return target;

    throw new ClientWsRouteConfigurationError(
      `WebSocket client controller '${String(target)}' could not be resolved.`,
    );
  }
}

async function validateSchema(schema, request, context) {
  if (!schema) return;

  if (typeof schema === 'function') {
    const result = await schema(request.payload, request, context);

    if (result === false || result?.ok === false) {
      throw Object.assign(
        new Error(result?.message || 'WebSocket client route validation failed.'),
        {
          name: 'ClientWsValidationError',
          code: 'CLIENT_WS_VALIDATION_FAILED',
          expose: true,
          details: result?.errors || null,
        },
      );
    }

    return;
  }

  const validator = context.container?.tryResolve?.('validator') ||
    context.container?.tryResolve?.('validator.manager');

  if (validator?.validate) {
    await validator.validate(
      request.payload,
      schema,
      {
        signal: context.signal,
      },
    );
  }
}

function linkAbortSignals(signals) {
  const controller = new AbortController();
  const listeners = [];

  for (const signal of signals.filter(Boolean)) {
    if (signal.aborted) {
      controller.abort(signal.reason);
      break;
    }

    const listener = () => controller.abort(signal.reason);
    signal.addEventListener('abort', listener, { once: true });
    listeners.push([signal, listener]);
  }

  return {
    signal: controller.signal,
    dispose() {
      for (const [signal, listener] of listeners) {
        signal.removeEventListener('abort', listener);
      }
    },
  };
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
  return value?.constructor?.name || 'object';
}

export default ClientWsControllerDispatcher;
