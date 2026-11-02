'use strict';

import { ReactiveComponent, isReactiveComponentClass } from './ReactiveComponent.js';
import { normalizeComponentKey } from './security.js';

const LIFECYCLE_HOOKS = Object.freeze([
  'initialize',
  'beforeMount',
  'mount',
  'mounted',
  'beforeUpdate',
  'update',
  'updated',
  'beforeUnmount',
  'unmount',
  'unmounted',
  'beforeAction',
  'afterAction',
  'onError',
]);

export function defineReactiveComponent(input) {
  if (isReactiveComponentClass(input)) return input;

  if (typeof input === 'function') {
    return class FunctionalReactiveComponent extends ReactiveComponent {
      static key = normalizeComponentKey(input.key || input.name || 'functional-component');
      render(context) {
        return input.call(this, context);
      }
    };
  }

  if (!input || typeof input !== 'object') {
    throw new TypeError('defineComponent() expects a ReactiveComponent class, function, or definition object.');
  }

  const definition = { ...input };
  const key = normalizeComponentKey(definition.key || definition.name || 'component');

  class DefinedReactiveComponent extends ReactiveComponent {
    static key = key;
    static props = definition.props || {};
    static actions = definition.actions || Object.keys(definition.methods || {});
    static aliases = definition.aliases || [];
    static metadata = definition.metadata || {};

    state(props) {
      if (typeof definition.state === 'function') return definition.state.call(this, props);
      return definition.state || definition.initialState || {};
    }

    computedState() {
      return typeof definition.computed === 'function'
        ? definition.computed.call(this)
        : (definition.computed || {});
    }

    effects() {
      return typeof definition.effects === 'function'
        ? definition.effects.call(this)
        : (definition.effects || []);
    }

    watchers() {
      return typeof definition.watch === 'function'
        ? definition.watch.call(this)
        : (definition.watch || definition.watchers || {});
    }

    bindings() {
      return typeof definition.bindings === 'function'
        ? definition.bindings.call(this)
        : (definition.bindings || {});
    }

    render(context) {
      const renderer = definition.render || definition.template;
      return typeof renderer === 'function' ? renderer.call(this, context) : renderer;
    }

    async initialize(context) {
      if (typeof definition.setup !== 'function') return;
      const result = await definition.setup.call(this, context);
      if (!result || typeof result !== 'object') return;
      if (result.state && typeof result.state === 'object') Object.assign(this.state, result.state);
      if (result.bindings && typeof result.bindings === 'object') Object.assign(this._bindings, result.bindings);
      if (result.provide && typeof result.provide === 'object') {
        for (const [name, value] of Object.entries(result.provide)) this.provide(name, value);
      }
      if (typeof result.cleanup === 'function') this.scope.defer(result.cleanup, { type: 'component-setup-cleanup' });
    }
  }

  for (const [name, method] of Object.entries(definition.methods || {})) {
    if (typeof method === 'function') {
      Object.defineProperty(DefinedReactiveComponent.prototype, name, {
        configurable: true,
        writable: true,
        value: method,
      });
    }
  }

  for (const hook of LIFECYCLE_HOOKS) {
    if (typeof definition[hook] !== 'function') continue;
    const baseInitialize = hook === 'initialize'
      ? DefinedReactiveComponent.prototype.initialize
      : null;
    Object.defineProperty(DefinedReactiveComponent.prototype, hook, {
      configurable: true,
      writable: true,
      async value(...args) {
        if (baseInitialize) await baseInitialize.apply(this, args);
        return await definition[hook].apply(this, args);
      },
    });
  }

  try {
    Object.defineProperty(DefinedReactiveComponent, 'name', {
      configurable: true,
      value: definition.name || classNameFromKey(key),
    });
  } catch {}

  return DefinedReactiveComponent;
}

export const defineComponent = defineReactiveComponent;
export const defineClientComponent = defineReactiveComponent;

function classNameFromKey(key) {
  return String(key)
    .split(/[./_-]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join('') || 'ReactiveComponent';
}

export default defineReactiveComponent;
