'use strict';

import { EventBus } from '../../internal/EventBus.js';
import { createId, now } from '../../internal/utils.js';
import { ReactiveComponentMetrics } from './ReactiveComponentMetrics.js';
import { ReactiveComponentRenderer } from './ReactiveComponentRenderer.js';
import { defineReactiveComponent } from './defineComponent.js';
import {
  normalizeComponentKey,
  parseComponentProps,
  redactComponentState,
} from './security.js';
import {
  ReactiveComponentError,
  ReactiveComponentLifecycleError,
} from './ReactiveComponentError.js';

const SINGLETON = Symbol.for('RawNodeReactive.ReactiveComponentRegistry');

export class ReactiveComponentRegistry {
  constructor(options = {}) {
    this.options = {
      duplicate: options.duplicate || 'error',
      maxDefinitions: Math.max(1, Number(options.maxDefinitions) || 4096),
      maxInstances: Math.max(1, Number(options.maxInstances) || 100_000),
      maxPropsBytes: Math.max(128, Number(options.maxPropsBytes) || 64 * 1024),
      maxStateBytes: Math.max(1024, Number(options.maxStateBytes) || 512 * 1024),
      maxStateDepth: Math.max(1, Number(options.maxStateDepth) || 32),
      maxStateKeys: Math.max(1, Number(options.maxStateKeys) || 8192),
      mutationBatchSize: Math.max(1, Number(options.mutationBatchSize) || 256),
      mutationBudgetMs: Math.max(1, Number(options.mutationBudgetMs) || 5),
      maxMutationQueue: Math.max(64, Number(options.maxMutationQueue) || 20_000),
      includeStateInDiagnostics: options.includeStateInDiagnostics === true,
      development: options.development === true,
    };
    this.runtime = options.runtime || null;
    this.container = options.container || null;
    this.renderer = options.renderer || new ReactiveComponentRenderer(options.rendering);
    this.metricService = options.metrics || new ReactiveComponentMetrics(options.metricsOptions);
    this.metrics = createMetricsFacade(this.metricService);
    this.events = new EventBus({ maxListeners: options.maxListeners || 500 });
    this.definitions = new Map();
    this.aliases = new Map();
    this.lazyDefinitions = new Map();
    this.instancesById = new Map();
    this.instancesByElement = new WeakMap();
    this.mounting = new WeakMap();
    this.plugins = new Set();
    this.services = new Map();
    this.booted = false;
    this.frozen = false;
    this.root = null;
    this.observer = null;
    this._listeners = [];
    this._mutationAdded = new Set();
    this._mutationRemoved = new Set();
    this._mutationScheduled = false;
    this._bootPromise = null;
    this._stopPromise = null;
  }

  configure(options = {}) {
    if (this.frozen) throw new Error('Reactive component registry is frozen.');
    if (this.booted || this.instancesById.size > 0) {
      throw new ReactiveComponentLifecycleError('Reactive component registry configuration is immutable after boot or first mount.', {
        code: 'REACTIVE_COMPONENT_REGISTRY_ALREADY_ACTIVE',
      });
    }
    Object.assign(this.options, options || {});
    if (options.runtime) this.runtime = options.runtime;
    if (options.container) this.container = options.container;
    if (options.renderer) this.renderer = options.renderer;
    else if (options.rendering) this.renderer = new ReactiveComponentRenderer(options.rendering);
    if (options.metrics) {
      this.metricService = options.metrics;
      this.metrics = createMetricsFacade(this.metricService);
    } else if (options.metricsOptions) {
      this.metricService = new ReactiveComponentMetrics(options.metricsOptions);
      this.metrics = createMetricsFacade(this.metricService);
    }
    return this;
  }

  provide(name, value) {
    this.services.set(String(name), value);
    return this;
  }

  resolveService(name, fallback = undefined) {
    return this.services.has(String(name)) ? this.services.get(String(name)) : fallback;
  }

  use(plugin, options = {}) {
    if (!plugin || this.plugins.has(plugin)) return this;
    this.plugins.add(plugin);
    try {
      if (typeof plugin === 'function') plugin(this, options);
      else plugin.install?.(this, options);
    } catch (error) {
      this.events.emit('error', error, { phase: 'plugin:install', plugin });
      if (options.isolate !== true) throw error;
    }
    return this;
  }

  register(name, definition = undefined, options = {}) {
    if (definition === undefined && name) {
      definition = name;
      name = definition.key || definition.name;
    }
    if (this.frozen && options.replace !== true) throw new Error('Reactive component registry is frozen.');
    const Component = defineReactiveComponent(definition);
    const key = normalizeComponentKey(name || Component.key || Component.name);
    const duplicate = options.duplicate || this.options.duplicate;

    if (this.definitions.has(key)) {
      if (duplicate === 'ignore') return this.definitions.get(key);
      if (duplicate !== 'replace' && options.replace !== true) {
        throw new ReactiveComponentError(`Reactive component is already registered: ${key}`, {
          code: 'REACTIVE_COMPONENT_DUPLICATE_REGISTRATION',
          component: key,
        });
      }
    } else if (this.definitions.size >= this.options.maxDefinitions) {
      throw new ReactiveComponentError(`Reactive component definition limit exceeded (${this.options.maxDefinitions}).`, {
        code: 'REACTIVE_COMPONENT_DEFINITION_LIMIT',
      });
    }

    this.definitions.set(key, Component);
    this.metrics.increment('registered');
    this._registerAliases(key, [
      ...(Component.aliases || []),
      ...(options.aliases || []),
    ]);
    this.events.emit('registered', key, Component);
    void this._emitHook('registered', key, Component);

    if (this.booted && typeof document !== 'undefined') {
      queueMicrotaskSafe(() => this.mountAll(document, { name: key }).catch((error) => this.events.emit('error', error)));
    }
    return Component;
  }

  async unregister(name, options = {}) {
    if (this.frozen && options.force !== true) {
      throw new ReactiveComponentError('Reactive component registry is frozen.', {
        code: 'REACTIVE_COMPONENT_REGISTRY_FROZEN',
      });
    }

    const key = this._canonical(name);
    const existed = this.definitions.delete(key) || this.lazyDefinitions.delete(key);
    if (!existed) return false;

    for (const [alias, target] of [...this.aliases]) {
      if (alias === key || target === key) this.aliases.delete(alias);
    }

    if (options.dispose !== false) {
      for (const instance of [...this.instancesById.values()]) {
        if (instance.key !== key) continue;
        await instance.dispose(options.reason || 'component-unregistered', { clear: options.clear === true });
      }
    }

    this.events.emit('unregistered', key);
    await this._emitHook('unregistered', key);
    return true;
  }

  metadata(name) {
    const key = this._canonical(name);
    const definition = this.definitions.get(key) || null;
    const lazy = this.lazyDefinitions.has(key);
    if (!definition && !lazy) return null;
    return Object.freeze({
      key,
      lazy,
      loaded: Boolean(definition),
      className: definition?.name || null,
      aliases: [...this.aliases.entries()]
        .filter(([, target]) => target === key)
        .map(([alias]) => alias)
        .sort(),
      actions: definition
        ? [...(Array.isArray(definition.actions) ? definition.actions : Object.keys(definition.actions || {}))]
        : [],
      props: definition ? Object.keys(definition.props || {}) : [],
      metadata: definition?.metadata || {},
    });
  }

  lazy(name, loader, options = {}) {
    if (typeof loader !== 'function') throw new TypeError('Reactive component lazy loader must be a function.');
    const key = normalizeComponentKey(name);
    if (this.lazyDefinitions.has(key) && options.replace !== true) {
      throw new ReactiveComponentError(`Reactive component lazy loader is already registered: ${key}`, {
        code: 'REACTIVE_COMPONENT_DUPLICATE_LAZY_LOADER',
        component: key,
      });
    }
    this.lazyDefinitions.set(key, { loader, promise: null, options });
    return this;
  }

  alias(alias, target) {
    const aliasKey = normalizeComponentKey(alias);
    const targetKey = normalizeComponentKey(target);
    if (aliasKey === targetKey) return this;
    if (this.aliases.has(aliasKey) && this.aliases.get(aliasKey) !== targetKey) {
      throw new ReactiveComponentError(`Reactive component alias already exists: ${aliasKey}`, {
        code: 'REACTIVE_COMPONENT_DUPLICATE_ALIAS',
        component: aliasKey,
      });
    }
    this.aliases.set(aliasKey, targetKey);
    return this;
  }

  has(name) {
    const key = this._canonical(name);
    return this.definitions.has(key) || this.lazyDefinitions.has(key);
  }

  async resolve(name) {
    const key = this._canonical(name);
    if (this.definitions.has(key)) return this.definitions.get(key);
    const lazy = this.lazyDefinitions.get(key);
    if (!lazy) {
      throw new ReactiveComponentError(`Reactive component is not registered: ${key}`, {
        code: 'REACTIVE_COMPONENT_NOT_REGISTERED',
        status: 404,
        component: key,
      });
    }
    if (!lazy.promise) {
      lazy.promise = Promise.resolve()
        .then(() => lazy.loader({ registry: this, key }))
        .then((module) => {
          const Component = module?.default || module?.[classNameFromKey(key)] || module;
          return this.register(key, Component, { ...lazy.options, replace: true });
        })
        .catch((error) => {
          lazy.promise = null;
          throw error;
        });
    }
    return await lazy.promise;
  }

  get(name) {
    const key = this._canonical(name);
    return this.definitions.get(key) || null;
  }

  list() {
    return [...this.definitions.keys()].sort();
  }

  freeze() {
    this.frozen = true;
    return this;
  }

  unfreeze() {
    this.frozen = false;
    return this;
  }

  async mount(component, target, props = {}, options = {}) {
    const element = resolveElement(target);
    const existing = this.instancesByElement.get(element);
    if (existing && !existing.isDisposed) {
      this.metrics.increment('duplicateMountsPrevented');
      if (options.replace === true) await existing.dispose('component-replaced');
      else return existing;
    }
    const pending = this.mounting.get(element);
    if (pending) {
      this.metrics.increment('duplicateMountsPrevented');
      return await pending;
    }
    if (this.instancesById.size >= this.options.maxInstances) {
      throw new ReactiveComponentError(`Reactive component instance limit exceeded (${this.options.maxInstances}).`, {
        code: 'REACTIVE_COMPONENT_INSTANCE_LIMIT',
      });
    }

    const promise = this._mountResolved(component, element, props, options);
    this.mounting.set(element, promise);
    try {
      return await promise;
    } finally {
      this.mounting.delete(element);
    }
  }

  async _mountResolved(component, element, props, options) {
    const Component = typeof component === 'string' ? await this.resolve(component) : defineReactiveComponent(component);
    const parent = options.parent || this._findParentInstance(element);
    const instance = new Component(props, {
      ...options,
      parent,
      registry: this,
      runtime: options.runtime || this.runtime,
      container: options.container || this.container,
      renderer: options.renderer || this.renderer,
    });
    this.instancesByElement.set(element, instance);
    this.instancesById.set(instance.id, instance);
    this.metrics.gaugeActive(this.instancesById.size);
    element.setAttribute?.('data-rn-component-id', instance.id);
    if (parent) {
      parent.children.add(instance);
      parent.scope.defer(async () => {
        parent.children.delete(instance);
        if (!instance.isDisposed) await instance.dispose('parent-disposed', { clear: false });
      }, { type: 'child-component', child: instance.id });
    }

    try {
      await this._emitHook('beforeMount', instance, element);
      await instance._mountTo(element, options);
      return instance;
    } catch (error) {
      this.instancesByElement.delete(element);
      this.instancesById.delete(instance.id);
      this.metrics.gaugeActive(this.instancesById.size);
      try { await instance.dispose('mount-failed', { clear: false }); } catch {}
      throw error;
    }
  }

  async mountElement(element, options = {}) {
    const name = element?.getAttribute?.('data-rn-component')
      || element?.getAttribute?.('data-rn-client-component');
    if (!name) return null;
    const propsText = element.getAttribute('data-rn-props') ?? element.getAttribute('data-props') ?? '{}';
    const props = parseComponentProps(propsText, {
      maxBytes: this.options.maxPropsBytes,
      maxDepth: 24,
      maxKeys: 4096,
      label: `component props:${name}`,
    });
    return await this.mount(name, element, props, options);
  }

  async mountAll(root = globalThis.document, options = {}) {
    if (!root) return [];
    const selector = options.name
      ? `[data-rn-component="${escapeAttribute(normalizeComponentKey(options.name))}"],[data-rn-client-component="${escapeAttribute(normalizeComponentKey(options.name))}"]`
      : '[data-rn-component],[data-rn-client-component]';
    const candidates = [];
    if (options.includeRoot !== false && root.nodeType === 1 && root.matches?.(selector)) candidates.push(root);
    root.querySelectorAll?.(selector).forEach((element) => candidates.push(element));
    const unique = [...new Set(candidates)].filter((element) => element?.isConnected !== false);
    const output = [];
    const startedAt = now();
    let index = 0;

    while (index < unique.length) {
      const sliceStartedAt = now();
      let count = 0;
      while (
        index < unique.length
        && count < this.options.mutationBatchSize
        && now() - sliceStartedAt < this.options.mutationBudgetMs
      ) {
        const element = unique[index++];
        count += 1;
        if (this.instancesByElement.has(element) || this.mounting.has(element)) continue;
        try {
          const instance = await this.mountElement(element, options);
          if (instance) output.push(instance);
        } catch (error) {
          element.setAttribute?.('data-rn-component-state', 'error');
          this.events.emit('error', error, { phase: 'auto-mount', element });
        }
      }
      if (index < unique.length) await yieldControl(options.schedule);
    }

    this.metrics.observe('bulkMountDurationMs', now() - startedAt);
    return output;
  }

  async reconcile(root = globalThis.document, options = {}) {
    await this.disposeDisconnected({ reason: options.reason || 'reconcile' });
    return await this.mountAll(root, options);
  }

  async disposeElement(element, options = {}) {
    const instance = this.instancesByElement.get(element);
    if (!instance) return false;
    await instance.dispose(options.reason || 'element-removed', { clear: options.clear === true });
    return true;
  }

  async disposeTree(root, options = {}) {
    if (!root) return 0;
    const candidates = [];
    if (root.nodeType === 1 && root.hasAttribute?.('data-rn-component-id')) candidates.push(root);
    root.querySelectorAll?.('[data-rn-component-id]').forEach((element) => candidates.push(element));
    let count = 0;
    for (const element of [...new Set(candidates)].reverse()) {
      const instance = this.instancesByElement.get(element);
      if (!instance || instance === options.exclude) continue;
      if (options.onlyDisconnected === true && element.isConnected) continue;
      await instance.dispose(options.reason || 'component-tree-disposed', { clear: false });
      count += 1;
    }
    return count;
  }

  async disposeDisconnected(options = {}) {
    let count = 0;
    for (const instance of [...this.instancesById.values()]) {
      if (instance.host?.isConnected !== false) continue;
      await instance.dispose(options.reason || 'component-disconnected', { clear: false });
      count += 1;
    }
    return count;
  }

  instance(target) {
    if (typeof target === 'string') return this.instancesById.get(target) || null;
    return this.instancesByElement.get(target) || null;
  }

  instances(options = {}) {
    const includeState = options.includeState === true && this.options.includeStateInDiagnostics;
    return [...this.instancesById.values()].map((instance) => instance.snapshot({
      includeState,
      includeProps: options.includeProps === true && this.options.development,
    }));
  }

  inspect(nameOrId, options = {}) {
    const direct = this.instancesById.get(String(nameOrId));
    if (direct) return direct.snapshot({
      includeState: options.includeState === true && this.options.includeStateInDiagnostics,
      includeProps: options.includeProps === true && this.options.development,
    });
    const key = normalizeComponentKey(nameOrId);
    const definition = this.definitions.get(this._canonical(key));
    const instances = [...this.instancesById.values()].filter((instance) => instance.key === key);
    return Object.freeze({
      key,
      registered: Boolean(definition),
      className: definition?.name || null,
      actions: definition ? [...(definition.actions instanceof Array ? definition.actions : Object.keys(definition.actions || {}))] : [],
      metadata: definition?.metadata || {},
      instances: instances.map((instance) => ({
        ...instance.snapshot(),
        state: options.includeState === true && this.options.includeStateInDiagnostics
          ? redactComponentState(instance.state, { includeSensitive: options.includeSensitive === true && this.options.development })
          : undefined,
      })),
    });
  }

  snapshot() {
    return Object.freeze({
      booted: this.booted,
      frozen: this.frozen,
      registered: this.definitions.size,
      aliases: this.aliases.size,
      lazy: this.lazyDefinitions.size,
      activeInstances: this.instancesById.size,
      observer: Boolean(this.observer),
      queuedMutations: this._mutationAdded.size + this._mutationRemoved.size,
      names: this.list(),
      metrics: this.metrics.snapshot(),
    });
  }

  doctor() {
    const disconnected = [];
    const duplicateIds = new Set();
    const seen = new Set();
    for (const instance of this.instancesById.values()) {
      if (seen.has(instance.id)) duplicateIds.add(instance.id);
      seen.add(instance.id);
      if (instance.host?.isConnected === false) disconnected.push(instance.id);
    }
    if (disconnected.length) this.metrics.increment('leakWarnings', disconnected.length);
    return Object.freeze({
      ok: disconnected.length === 0 && duplicateIds.size === 0,
      disconnected,
      duplicateIds: [...duplicateIds],
      snapshot: this.snapshot(),
    });
  }

  async boot(options = {}) {
    if (this.booted) {
      await this.reconcile(options.root || this.root || globalThis.document, { reason: 'boot-repeat' });
      return this;
    }
    if (this._bootPromise) return await this._bootPromise;
    this._bootPromise = this._performBoot(options);
    try { return await this._bootPromise; }
    finally { this._bootPromise = null; }
  }

  async _performBoot(options) {
    this.root = options.root || globalThis.document;
    if (!this.root) return this;
    this.booted = true;
    this._installGlobalListeners();
    this._installObserver(options.observe !== false);
    await this.mountAll(this.root);
    if (options.freeze === true) this.freeze();
    this.events.emit('booted', this);
    await this._emitHook('booted', this);
    return this;
  }

  async stop(options = {}) {
    if (this._stopPromise) return await this._stopPromise;
    this._stopPromise = this._performStop(options);
    try { return await this._stopPromise; }
    finally { this._stopPromise = null; }
  }

  async _performStop(options) {
    this.observer?.disconnect?.();
    this.observer = null;
    for (const [target, event, listener, listenerOptions] of this._listeners.splice(0)) {
      target?.removeEventListener?.(event, listener, listenerOptions);
    }
    this._mutationAdded.clear();
    this._mutationRemoved.clear();
    this._mutationScheduled = false;
    if (options.dispose !== false) {
      for (const instance of [...this.instancesById.values()]) {
        try { await instance.dispose(options.reason || 'registry-stopped', { clear: false }); }
        catch (error) { this.events.emit('error', error, { phase: 'registry-stop' }); }
      }
    }
    this.booted = false;
    this.root = null;
    this.events.emit('stopped', this);
    await this._emitHook('stopped', this);
    return this;
  }

  async close(options = {}) {
    await this.stop(options);
    this.events.close();
    this.definitions.clear();
    this.aliases.clear();
    this.lazyDefinitions.clear();
    this.services.clear();
    this.plugins.clear();
  }

  _installGlobalListeners() {
    if (typeof document === 'undefined') return;
    const listen = (target, event, listener, options) => {
      target.addEventListener(event, listener, options);
      this._listeners.push([target, event, listener, options]);
    };
    const reconcileEvent = (event) => {
      const root = event?.detail?.component
        || event?.detail?.container
        || event?.detail?.target
        || document;
      void this.reconcile(root, { reason: event.type }).catch((error) => this.events.emit('error', error, { phase: event.type }));
    };
    listen(document, 'raw:updated', reconcileEvent);
    listen(document, 'raw:page', reconcileEvent);
    listen(document, 'rawnode:sdspa:success', reconcileEvent);
    listen(globalThis.window || document, 'popstate', reconcileEvent);
    listen(globalThis.window || document, 'pagehide', () => {
      void this.stop({ dispose: true, reason: 'pagehide' });
    }, { once: true });
  }

  _installObserver(enabled) {
    if (!enabled || this.observer || typeof MutationObserver !== 'function' || !globalThis.document?.body) return;
    this.observer = new MutationObserver((records) => {
      for (const record of records) {
        for (const node of record.addedNodes || []) this._queueMutation(node, this._mutationAdded);
        for (const node of record.removedNodes || []) this._queueMutation(node, this._mutationRemoved);
      }
      this._scheduleMutationFlush();
    });
    this.observer.observe(document.body, { childList: true, subtree: true });
  }

  _queueMutation(node, queue) {
    if (!node || node.nodeType !== 1) return;
    if (queue.size >= this.options.maxMutationQueue) {
      this.metrics.increment('errors');
      return;
    }
    queue.add(node);
  }

  _scheduleMutationFlush() {
    if (this._mutationScheduled) return;
    this._mutationScheduled = true;
    queueMicrotaskSafe(() => this._flushMutations().catch((error) => this.events.emit('error', error, { phase: 'mutation-flush' })));
  }

  async _flushMutations() {
    this._mutationScheduled = false;
    const removed = [...this._mutationRemoved];
    const added = [...this._mutationAdded];
    this._mutationRemoved.clear();
    this._mutationAdded.clear();
    for (const node of removed) {
      if (node.isConnected) continue;
      await this.disposeTree(node, { reason: 'dom-removed', onlyDisconnected: true });
    }
    for (const node of added) {
      if (node.isConnected === false) continue;
      await this.mountAll(node);
    }
  }

  _findParentInstance(element) {
    let cursor = element?.parentNode || null;
    while (cursor) {
      if (cursor.nodeType === 1) {
        const parent = this.instancesByElement.get(cursor);
        if (parent && !parent.isDisposed) return parent;
      }
      cursor = cursor.parentNode || null;
    }
    return null;
  }

  _onMounted(instance) {
    this.instancesByElement.set(instance.host, instance);
    this.instancesById.set(instance.id, instance);
    this.metrics.gaugeActive(this.instancesById.size);
    this.events.emit('mounted', instance);
  }

  _onDisposed(instance) {
    if (instance.host) this.instancesByElement.delete(instance.host);
    instance.parent?.children?.delete?.(instance);
    this.instancesById.delete(instance.id);
    this.metrics.gaugeActive(this.instancesById.size);
    this.events.emit('disposed', instance);
  }

  _registerAliases(target, aliases) {
    for (const alias of aliases) this.alias(alias, target);
  }

  _canonical(name) {
    let key = normalizeComponentKey(name);
    const visited = new Set();
    while (this.aliases.has(key)) {
      if (visited.has(key)) throw new Error(`Reactive component alias cycle detected: ${key}`);
      visited.add(key);
      key = this.aliases.get(key);
    }
    return key;
  }

  async _emitHook(name, ...args) {
    for (const plugin of [...this.plugins]) {
      const hook = typeof plugin === 'object' ? plugin[name] : null;
      if (typeof hook !== 'function') continue;
      try { await hook(...args, this); }
      catch (error) { this.events.emit('error', error, { phase: `plugin:${name}`, plugin }); }
    }
  }

  async [Symbol.asyncDispose]() {
    await this.close();
  }
}

export function getReactiveComponentRegistry(options = {}) {
  const globalObject = typeof globalThis !== 'undefined' ? globalThis : {};
  if (!globalObject[SINGLETON]) globalObject[SINGLETON] = new ReactiveComponentRegistry(options);
  else if (Object.keys(options).length) globalObject[SINGLETON].configure(options);
  return globalObject[SINGLETON];
}

export const reactiveComponents = getReactiveComponentRegistry();

function resolveElement(target) {
  if (typeof target === 'string') {
    const element = globalThis.document?.querySelector?.(target);
    if (!element) throw new ReactiveComponentLifecycleError(`Component target not found: ${target}`, {
      code: 'REACTIVE_COMPONENT_TARGET_NOT_FOUND',
    });
    return element;
  }
  if (!target || target.nodeType !== 1) {
    throw new ReactiveComponentLifecycleError('Reactive component target must be an Element.', {
      code: 'REACTIVE_COMPONENT_TARGET_INVALID',
    });
  }
  return target;
}

function escapeAttribute(value) {
  return String(value).replace(/["\\]/g, '\\$&');
}

function classNameFromKey(key) {
  return String(key).split(/[./_-]+/).map((part) => part.charAt(0).toUpperCase() + part.slice(1)).join('');
}

function queueMicrotaskSafe(callback) {
  if (typeof queueMicrotask === 'function') queueMicrotask(callback);
  else Promise.resolve().then(callback);
}

function yieldControl(mode) {
  if (mode === 'frame' && typeof requestAnimationFrame === 'function') {
    return new Promise((resolve) => requestAnimationFrame(resolve));
  }
  if (mode === 'idle' && typeof requestIdleCallback === 'function') {
    return new Promise((resolve) => requestIdleCallback(resolve, { timeout: 100 }));
  }
  return new Promise((resolve) => setTimeout(resolve, 0));
}

function createMetricsFacade(service) {
  const facade = () => service.snapshot();
  facade.increment = service.increment.bind(service);
  facade.gaugeActive = service.gaugeActive.bind(service);
  facade.observe = service.observe.bind(service);
  facade.snapshot = service.snapshot.bind(service);
  facade.reset = service.reset.bind(service);
  Object.defineProperty(facade, 'service', { value: service, enumerable: false });
  return Object.freeze(facade);
}

export default ReactiveComponentRegistry;
