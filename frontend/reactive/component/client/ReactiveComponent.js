'use strict';

import {
  batch,
  computed,
  effect,
  reactive,
  readonly,
  signal,
  untrack,
  watch,
  watchEffect,
} from '../../libs/reactivity.js';
import { RuntimeScope } from '../../lifecycle/RuntimeScope.js';
import { EventBus } from '../../internal/EventBus.js';
import {
  composeAbortSignals,
  createId,
  isPlainObject,
  now,
  throwIfAborted,
  withTimeout,
} from '../../internal/utils.js';
import {
  assertActionName,
  normalizeActionDefinitions,
  normalizeComponentKey,
  sanitizeComponentValue,
} from './security.js';
import {
  ReactiveComponentActionError,
  ReactiveComponentError,
  ReactiveComponentLifecycleError,
} from './ReactiveComponentError.js';
import {
  ReactiveComponentRenderer,
  componentHtml,
} from './ReactiveComponentRenderer.js';

const COMPONENT_CLASS = Symbol.for('RawNodeReactive.ReactiveComponentClass');

export class ReactiveComponent {
  static [COMPONENT_CLASS] = true;
  static key = null;
  static actions = [];
  static props = {};
  static aliases = [];
  static metadata = {};

  constructor(props = {}, options = {}) {
    this.id = options.id || createId(`component:${this.constructor.componentKey()}`);
    this.key = this.constructor.componentKey();
    this.registry = options.registry || null;
    this.runtime = options.runtime || this.registry?.runtime || null;
    this.parent = options.parent || null;
    this.container = options.container || this.registry?.container || this.runtime || null;
    this.host = null;
    this.root = null;
    this.refs = new Map();
    this.children = new Set();
    this.events = new EventBus({
      maxListeners: options.maxListeners || 200,
      errorHandler: (error, context) => this._handleError(error, { phase: 'event', ...context }),
    });
    this.renderer = options.renderer || this.registry?.renderer || new ReactiveComponentRenderer(options.rendering);
    this.scope = options.scope || this._createScope(options);
    this.signal = this.scope.signal;
    this._ownsScope = !options.scope;
    this._status = signal('constructed', { name: `${this.id}:status` });
    this._pendingCount = signal(0, { name: `${this.id}:pending-count` });
    this.pending = computed(() => this._pendingCount() > 0, null, { name: `${this.id}:pending` });
    this.error = signal(null, { name: `${this.id}:error` });
    this.errorMessage = computed(() => this.error()?.message || '', null, { name: `${this.id}:error-message` });
    this._rawProps = props || {};
    this._propsState = null;
    this.props = null;
    const stateFactory = this.initialState !== ReactiveComponent.prototype.initialState
      ? this.initialState
      : this.state;
    this._stateFactory = stateFactory.bind(this);
    this._stateInitialized = false;
    this._computed = new Map();
    this._stateAccessors = new Map();
    this._propAccessors = new Map();
    this._actionDefinitions = normalizeActionDefinitions(this.constructor.actions);
    this._activeActions = new Map();
    this._actionControllers = new Map();
    this._actionSequence = 0;
    this._directiveDisposer = null;
    this._renderQueued = false;
    this._renderPromise = null;
    this._mountPromise = null;
    this._disposePromise = null;
    this._generation = 0;
    this._mountedAt = 0;
    this._updatedAt = 0;
    this._metrics = this.registry?.metrics || null;
    this._bindings = Object.create(null);
    this.scope.defer(() => this.events.close(), { type: 'component-event-bus' });
  }

  static componentKey() {
    return normalizeComponentKey(this.key || this.name || 'component');
  }

  static isReactiveComponent(value) {
    return Boolean(value && (value[COMPONENT_CLASS] === true || value.prototype instanceof ReactiveComponent));
  }

  static async mount(target, props = {}, options = {}) {
    const instance = new this(props, options);
    return await instance._mountTo(target, options);
  }

  get status() {
    return this._status();
  }

  get statusSignal() {
    return this._status;
  }

  get isMounted() {
    return this.status === 'mounted' || this.status === 'updating';
  }

  get isDisposed() {
    return this.status === 'disposed';
  }

  state() {
    return Object.create(null);
  }

  /**
   * TypeScript-friendly alias for the initial state factory. JavaScript
   * components may continue overriding state(props) for Live-like ergonomics.
   */
  initialState() {
    return Object.create(null);
  }

  computedState() {
    return Object.create(null);
  }

  effects() {
    return [];
  }

  watchers() {
    return Object.create(null);
  }

  bindings() {
    return Object.create(null);
  }

  render() {
    return null;
  }

  async initialize() {}
  async beforeMount() {}
  async mount() {}
  async mounted() {}
  async beforeUpdate() {}
  async update() {}
  async updated() {}
  async beforeUnmount() {}
  async unmount() {}
  async unmounted() {}
  async disposedHook() {}
  async beforeAction() {}
  async afterAction() {}

  async onError(error) {
    globalThis.console?.error?.(`[RawNode Reactive:${this.key}]`, error);
  }

  async _mountTo(target, options = {}) {
    if (this._mountPromise) return await this._mountPromise;
    if (this.status !== 'constructed') {
      throw new ReactiveComponentLifecycleError(`Component ${this.key} cannot mount from state ${this.status}.`, {
        code: 'REACTIVE_COMPONENT_MOUNT_STATE_INVALID',
        component: this.key,
      });
    }

    this._mountPromise = this._performMount(target, options);
    try {
      return await this._mountPromise;
    } finally {
      this._mountPromise = null;
    }
  }

  async _performMount(target, options) {
    const startedAt = now();
    const generation = ++this._generation;
    this.host = resolveTarget(target);
    this.root = this.host;
    this._status.set('initializing');
    this.host.setAttribute?.('data-rn-component-id', this.id);
    this.host.setAttribute?.('data-rn-component-state', 'initializing');

    try {
      this._initializeProps(await resolveProps(this.constructor.props, this._rawProps));
      await this._initializeState();
      this._initializeComputed();
      const context = this.context({ phase: 'initialize', options });

      await this._runHook('initialize', context);
      this._buildBindings();
      throwIfAborted(this.signal);
      await this._runHook('beforeMount', this.context({ phase: 'beforeMount', options }));
      throwIfAborted(this.signal);

      this._status.set('mounting');
      this.host.setAttribute?.('data-rn-component-state', 'mounting');
      const output = await this.render(this.context({ phase: 'render', options }));
      throwIfAborted(this.signal);
      await this.renderer.mount(this, output, this._bindings);
      throwIfAborted(this.signal);

      this._installDeclaredEffects();
      this._installDeclaredWatchers();
      await this._runHook('mount', this.context({ phase: 'mount', options }));
      throwIfAborted(this.signal);

      this._status.set('mounted');
      this._mountedAt = Date.now();
      this.host.setAttribute?.('data-rn-component-state', 'mounted');
      await this._runHook('mounted', this.context({ phase: 'mounted', options }));
      throwIfAborted(this.signal);

      if (generation !== this._generation) {
        throw new ReactiveComponentLifecycleError(`Component ${this.key} mount was superseded.`, {
          code: 'REACTIVE_COMPONENT_MOUNT_SUPERSEDED',
          component: this.key,
        });
      }

      this._metrics?.increment?.('mounts');
      this._metrics?.observe?.('mountDurationMs', now() - startedAt);
      this.registry?._onMounted?.(this);
      await this.registry?._emitHook?.('mounted', this);
      await this.registry?.mountAll?.(this.host, { parent: this, includeRoot: false });
      return this;
    } catch (error) {
      if (generation !== this._generation || this.isDisposed || this.signal.aborted) {
        if (options.swallowErrors === true) return this;
        throw error;
      }
      this._status.set('error');
      this.host?.setAttribute?.('data-rn-component-state', 'error');
      this._metrics?.increment?.('errors');
      await this._handleError(error, { phase: 'mount' });
      if (options.swallowErrors === true) return this;
      throw error;
    }
  }

  async requestUpdate(options = {}) {
    if (!this.isMounted || this.signal.aborted) return this;
    if (this._renderPromise) return await this._renderPromise;

    const schedule = options.schedule || 'microtask';
    this._renderPromise = new Promise((resolve, reject) => {
      const run = () => this._performUpdate(options).then(resolve, reject);
      if (schedule === 'frame' && typeof requestAnimationFrame === 'function') requestAnimationFrame(run);
      else if (schedule === 'idle' && typeof requestIdleCallback === 'function') requestIdleCallback(run, { timeout: options.timeoutMs || 1000 });
      else queueMicrotaskSafe(run);
    });

    try {
      return await this._renderPromise;
    } finally {
      this._renderPromise = null;
    }
  }

  async _performUpdate(options) {
    if (!this.isMounted || this.signal.aborted || this.isDisposed) return this;
    const startedAt = now();
    const generation = ++this._generation;
    this._status.set('updating');
    this.host?.setAttribute?.('data-rn-component-state', 'updating');

    try {
      await this._runHook('beforeUpdate', this.context({ phase: 'beforeUpdate', options }));
      throwIfAborted(this.signal);
      const output = await this.render(this.context({ phase: 'render:update', options }));
      const result = await this.renderer.update(this, output, this._bindings, options);
      throwIfAborted(this.signal);
      await this._runHook('update', this.context({ phase: 'update', options, result }));
      await this._runHook('updated', this.context({ phase: 'updated', options, result }));
      if (generation !== this._generation) return this;
      this._status.set('mounted');
      this._updatedAt = Date.now();
      this.host?.setAttribute?.('data-rn-component-state', 'mounted');
      this._metrics?.increment?.('updates');
      this._metrics?.observe?.('updateDurationMs', now() - startedAt);
      await this.registry?._emitHook?.('updated', this, result);
      await this.registry?.mountAll?.(this.host, { parent: this, includeRoot: false });
      return this;
    } catch (error) {
      if (generation !== this._generation || this.isDisposed || this.signal.aborted) {
        if (options.swallowErrors === true) return this;
        throw error;
      }
      this._status.set('error');
      this.host?.setAttribute?.('data-rn-component-state', 'error');
      this._metrics?.increment?.('errors');
      await this._handleError(error, { phase: 'update' });
      if (options.swallowErrors === true) return this;
      throw error;
    }
  }

  async setProps(nextProps = {}, options = {}) {
    const resolved = await resolveProps(this.constructor.props, {
      ...untrack(() => snapshotObject(this._propsState)),
      ...(nextProps || {}),
    });
    batch(() => {
      for (const key of Object.keys(this._propsState)) {
        if (!(key in resolved)) delete this._propsState[key];
      }
      for (const [key, value] of Object.entries(resolved)) this._propsState[key] = value;
    });
    this._ensurePropertyBindings(this._propsState, this._propAccessors, 'prop');
    if (options.render === true) await this.requestUpdate(options);
    return this;
  }

  async dispatch(action, params = [], options = {}) {
    if (this.isDisposed || this.signal.aborted) {
      throw new ReactiveComponentActionError(`Component ${this.key} cannot execute actions after disposal.`, {
        code: 'REACTIVE_COMPONENT_ACTION_COMPONENT_DISPOSED',
        status: 409,
        component: this.key,
      });
    }
    const name = assertActionName(action);
    const definition = this._actionDefinitions.get(name);
    if (!definition) {
      throw new ReactiveComponentActionError(`Action is not exposed by ${this.key}: ${name}`, {
        code: 'REACTIVE_COMPONENT_ACTION_NOT_EXPOSED',
        status: 403,
        component: this.key,
        action: name,
      });
    }

    const ownHandler = definition.handler || findActionHandler(this, name);
    if (typeof ownHandler !== 'function') {
      throw new ReactiveComponentActionError(`Unknown component action: ${name}`, {
        code: 'REACTIVE_COMPONENT_ACTION_UNKNOWN',
        status: 404,
        component: this.key,
        action: name,
      });
    }

    const current = this._activeActions.get(name) || 0;
    const maximum = definition.concurrency || Number(options.concurrency) || 0;
    if (maximum > 0 && current >= maximum) {
      throw new ReactiveComponentActionError(`Component action concurrency exceeded: ${name}`, {
        code: 'REACTIVE_COMPONENT_ACTION_CONCURRENCY_EXCEEDED',
        status: 429,
        component: this.key,
        action: name,
        details: { maximum },
      });
    }

    const actionId = `${this.id}:action:${++this._actionSequence}`;
    const localController = new AbortController();
    this._actionControllers.set(actionId, { controller: localController, action: name });
    const combined = composeAbortSignals([this.signal, options.signal, localController.signal]);
    const list = Array.isArray(params) ? params : [params];
    const startedAt = now();
    this._activeActions.set(name, current + 1);
    batch(() => {
      this._pendingCount.set((value) => value + 1);
      this.error.set(null);
    });
    this._metrics?.increment?.('actionCalls');

    const context = this.context({
      phase: 'action',
      action: name,
      actionId,
      signal: combined.signal,
      abort: (reason) => localController.abort(reason),
      options,
    });

    try {
      await this.registry?._emitHook?.('beforeAction', this, context);
      await this.beforeAction(context);
      throwIfAborted(combined.signal);
      const timeoutMs = Number(options.timeoutMs ?? definition.timeoutMs) || 0;
      const invoke = (signal) => ownHandler.apply(this, [
        ...list,
        { ...context, signal },
      ]);
      const result = timeoutMs > 0
        ? await withTimeout(invoke, timeoutMs, {
            signal: combined.signal,
            message: `Component action ${this.key}.${name} timed out after ${timeoutMs}ms.`,
          })
        : await invoke(combined.signal);
      throwIfAborted(combined.signal);
      await this.afterAction(result, context);
      await this.registry?._emitHook?.('afterAction', this, result, context);
      this._metrics?.observe?.('actionDurationMs', now() - startedAt);
      return result;
    } catch (error) {
      const wrapped = error instanceof ReactiveComponentError
        ? error
        : new ReactiveComponentActionError(error?.message || String(error), {
            code: error?.name === 'AbortError' ? 'REACTIVE_COMPONENT_ACTION_ABORTED' : 'REACTIVE_COMPONENT_ACTION_FAILED',
            component: this.key,
            action: name,
            cause: error,
          });
      this.error.set(wrapped);
      this._metrics?.increment?.('actionFailures');
      await this._handleError(wrapped, { phase: 'action', action: name, actionId });
      if (options.swallowErrors === true) return undefined;
      throw wrapped;
    } finally {
      combined.dispose();
      this._actionControllers.delete(actionId);
      const remaining = Math.max(0, (this._activeActions.get(name) || 1) - 1);
      if (remaining) this._activeActions.set(name, remaining);
      else this._activeActions.delete(name);
      this._pendingCount.set((value) => Math.max(0, value - 1));
    }
  }

  isPending(action = null) {
    if (!action) return this.pending();
    return (this._activeActions.get(String(action)) || 0) > 0;
  }

  abortActions(reason = new Error(`Component ${this.key} actions aborted.`), action = null) {
    const expected = action == null ? null : String(action);
    let aborted = 0;
    for (const { controller, action: activeAction } of this._actionControllers.values()) {
      if (expected && activeAction !== expected) continue;
      if (controller.signal.aborted) continue;
      controller.abort(reason);
      aborted += 1;
    }
    return aborted;
  }

  createComputed(getter, options = {}) {
    const value = computed(() => getter.call(this, this.state, this.props), null, options);
    if (options.name) this._computed.set(options.name, value);
    return value;
  }

  createEffect(callback, options = {}) {
    const stop = this.runtime?.effect
      ? this.runtime.effect(() => callback.call(this, this.context({ phase: 'effect' })), { ...options, scope: this.scope })
      : effect(() => callback.call(this, this.context({ phase: 'effect' })), options.deps, options);
    if (!this.runtime?.effect) this.scope.effect(stop);
    return stop;
  }

  createWatch(source, callback, options = {}) {
    const stop = this.runtime?.watch
      ? this.runtime.watch(source, (...args) => callback.call(this, ...args), { ...options, scope: this.scope })
      : watch(source, (...args) => callback.call(this, ...args), options);
    if (!this.runtime?.watch) this.scope.effect(stop);
    return stop;
  }

  createWatchEffect(callback, options = {}) {
    const stop = watchEffect((onCleanup) => callback.call(this, onCleanup, this.context({ phase: 'watchEffect' })), options);
    this.scope.effect(stop);
    return stop;
  }

  transaction(callback) {
    return batch(() => callback.call(this, this.state, this.props));
  }

  withoutTracking(callback) {
    return untrack(() => callback.call(this, this.state, this.props));
  }

  listen(target, type, listener, options = undefined) {
    const bound = listener.bind(this);
    this.scope.event(target, type, bound, options);
    return bound;
  }

  timer(callback, delay, options = {}) {
    return this.scope.timer(() => callback.call(this), delay, options);
  }

  observe(observer, target = null, options = undefined) {
    return this.scope.observer(observer, target, options);
  }

  on(event, listener, options = {}) {
    const off = this.events.on(event, listener.bind(this), options);
    this.scope.defer(off, { type: 'component-event-listener', event: String(event) });
    return off;
  }

  emit(event, detail, options = {}) {
    this.events.emit(event, detail, this);
    const target = options.target || this.host;
    if (target?.dispatchEvent) {
      target.dispatchEvent(createCustomEvent(event, detail, options));
    }
    this.registry?.events?.emit?.(`component:${event}`, detail, this);
    return this;
  }

  provide(key, value) {
    this._provided ||= new Map();
    this._provided.set(String(key), value);
    return value;
  }

  inject(key, fallback = undefined) {
    const name = String(key);
    let current = this.parent;
    while (current) {
      if (current._provided?.has(name)) return current._provided.get(name);
      current = current.parent;
    }
    if (this.container?.resolve) {
      try {
        const value = this.container.resolve(name);
        if (value !== undefined) return value;
      } catch {}
    }
    return this.runtime?.resolve?.(name, fallback) ?? this.registry?.resolveService?.(name, fallback) ?? fallback;
  }

  async mountChild(component, target, props = {}, options = {}) {
    if (!this.registry) {
      throw new ReactiveComponentLifecycleError('A component registry is required to mount child components.', {
        code: 'REACTIVE_COMPONENT_REGISTRY_REQUIRED',
        component: this.key,
      });
    }
    return await this.registry.mount(component, target, props, {
      ...options,
      parent: this,
    });
  }

  ref(name) {
    return this.refs.get(String(name)) || null;
  }

  context(extra = {}) {
    return Object.freeze({
      component: this,
      id: this.id,
      key: this.key,
      host: this.host,
      root: this.root,
      refs: this.refs,
      state: this.state,
      props: this.props,
      status: this.status,
      statusSignal: this._status,
      pending: this.pending,
      error: this.error,
      errorMessage: this.errorMessage,
      runtime: this.runtime,
      registry: this.registry,
      container: this.container,
      scope: this.scope,
      signal: extra.signal || this.signal,
      dispatch: (name, params, options) => this.dispatch(name, params, options),
      emit: (name, detail, options) => this.emit(name, detail, options),
      onCleanup: (callback) => this.scope.defer(callback, { type: 'component-cleanup' }),
      ...extra,
    });
  }

  snapshot(options = {}) {
    return Object.freeze({
      id: this.id,
      key: this.key,
      status: this.status,
      mounted: this.isMounted,
      pending: this.pending(),
      error: this.error()?.toJSON?.() || (this.error() ? { message: this.error().message } : null),
      props: options.includeProps === true ? snapshotObject(this._propsState) : undefined,
      state: options.includeState === true ? snapshotObject(this.state) : undefined,
      refs: [...this.refs.keys()],
      children: [...this.children].map((child) => child.id),
      mountedAt: this._mountedAt || null,
      updatedAt: this._updatedAt || null,
      resources: this.scope.snapshot().resources,
    });
  }

  async dispose(reason = 'component-disposed', options = {}) {
    if (this._disposePromise) return await this._disposePromise;
    if (this.status === 'disposed') return this;
    this._disposePromise = this._performDispose(reason, options);
    try {
      return await this._disposePromise;
    } finally {
      this._disposePromise = null;
    }
  }

  async _performDispose(reason, options) {
    const startedAt = now();
    ++this._generation;
    this.abortActions(new ReactiveComponentLifecycleError(`Component ${this.key} is unmounting.`, {
      code: 'REACTIVE_COMPONENT_UNMOUNTING',
      component: this.key,
      status: 499,
    }));
    if (this.status !== 'constructed') this._status.set('unmounting');
    this.host?.setAttribute?.('data-rn-component-state', 'unmounting');
    const errors = [];
    const run = async (callback) => {
      try { await callback(); } catch (error) { errors.push(error); }
    };

    await run(() => this._runHook('beforeUnmount', this.context({ phase: 'beforeUnmount', reason })));
    await run(() => this._runHook('unmount', this.context({ phase: 'unmount', reason })));
    await run(async () => {
      for (const child of [...this.children]) await child.dispose('parent-disposed');
      this.children.clear();
    });
    await run(() => this.renderer.dispose(this, { clear: options.clear === true }));
    await run(() => this.scope.close(reason));
    await run(() => this._runHook('unmounted', this.context({ phase: 'unmounted', reason })));
    this.refs.clear();
    this._status.set('disposed');
    this.host?.setAttribute?.('data-rn-component-state', 'disposed');
    await run(() => this._runHook('disposedHook', this.context({ phase: 'disposed', reason })));
    this.registry?._onDisposed?.(this);
    await run(() => this.registry?._emitHook?.('disposed', this, reason));
    this._metrics?.increment?.('disposals');
    this._metrics?.increment?.('unmounts');
    this._metrics?.observe?.('disposeDurationMs', now() - startedAt);

    if (errors.length === 1) throw errors[0];
    if (errors.length > 1) throw new AggregateError(errors, `Component ${this.key} failed to dispose cleanly.`);
    return this;
  }

  async _initializeState() {
    const raw = await this._stateFactory(this.props || this._rawProps || {});
    const initial = sanitizeComponentValue(raw || {}, {
      label: `component state:${this.key}`,
      maxBytes: this.registry?.options?.maxStateBytes || 512 * 1024,
      maxDepth: this.registry?.options?.maxStateDepth || 32,
      maxKeys: this.registry?.options?.maxStateKeys || 8192,
    });
    const reactiveState = reactive(initial);
    const guardedState = createGuardedState(reactiveState, this);
    Object.defineProperty(this, 'state', {
      configurable: false,
      enumerable: true,
      writable: false,
      value: guardedState,
    });
    this._stateInitialized = true;
    this._ensurePropertyBindings(this.state, this._stateAccessors, 'state');
  }

  _initializeProps(input) {
    this._propsState = reactive(input || Object.create(null));
    this.props = readonly(this._propsState);
    this._ensurePropertyBindings(this._propsState, this._propAccessors, 'prop');
  }

  _initializeComputed() {
    const definitions = this.computedState?.() || {};
    if (!isPlainObject(definitions)) {
      throw new ReactiveComponentLifecycleError(`computedState() for ${this.key} must return an object.`, {
        code: 'REACTIVE_COMPONENT_COMPUTED_INVALID',
        component: this.key,
      });
    }
    for (const [name, getter] of Object.entries(definitions)) {
      if (typeof getter !== 'function') continue;
      this._computed.set(name, computed(() => getter.call(this, this.state, this.props), null, {
        name: `${this.id}:computed:${name}`,
      }));
    }
  }

  _buildBindings() {
    const bindings = Object.create(null);
    Object.assign(bindings, this.bindings?.() || {});
    bindings.component = this;
    bindings.state = this.state;
    bindings.props = this.props;
    bindings.refs = this.refs;
    bindings.pending = this.pending;
    bindings.error = this.error;
    bindings.errorMessage = this.errorMessage;
    bindings.status = this._status;
    bindings.dispatch = (name, params, options) => this.dispatch(name, params, options);
    bindings.emit = (name, detail, options) => this.emit(name, detail, options);

    for (const [name, accessor] of this._stateAccessors) bindings[name] = accessor;
    for (const [name, accessor] of this._propAccessors) if (!(name in bindings)) bindings[name] = accessor;
    for (const [name, value] of this._computed) bindings[name] = value;
    for (const name of this._actionDefinitions.keys()) {
      bindings[name] = (...args) => {
        const event = args[0]?.type ? args.shift() : null;
        return this.dispatch(name, args, { event, swallowErrors: true });
      };
    }

    this._bindings = bindings;
    return bindings;
  }

  _ensurePropertyBindings(source, target, kind) {
    for (const key of Object.keys(source || {})) {
      if (target.has(key)) continue;
      const accessor = () => source[key];
      accessor.peek = () => untrack(() => source[key]);
      if (kind === 'state') accessor.set = (value) => { source[key] = typeof value === 'function' ? value(source[key]) : value; return source[key]; };
      target.set(key, accessor);
      if (this._bindings && !(key in this._bindings)) this._bindings[key] = accessor;
    }
  }

  _installDeclaredEffects() {
    const definitions = this.effects?.();
    const list = Array.isArray(definitions)
      ? definitions
      : (typeof definitions === 'function' ? [definitions] : Object.values(definitions || {}));
    for (const callback of list) {
      if (typeof callback === 'function') this.createEffect(callback, { name: `${this.id}:declared-effect` });
    }
  }

  _installDeclaredWatchers() {
    const definitions = this.watchers?.() || {};
    if (!isPlainObject(definitions)) return;
    for (const [sourceName, definition] of Object.entries(definitions)) {
      const record = typeof definition === 'function' ? { handler: definition } : definition;
      if (!record || typeof record.handler !== 'function') continue;
      const source = this._bindings[sourceName] || (() => getPath(this.state, sourceName));
      this.createWatch(source, record.handler, record.options || {});
    }
  }

  _refreshRefs() {
    this.refs.clear();
    if (!this.host) return;
    const candidates = [];
    if (this.host.matches?.('[data-ref]')) candidates.push(this.host);
    this.host.querySelectorAll?.('[data-ref]').forEach((element) => candidates.push(element));
    for (const element of candidates) {
      const name = element.getAttribute('data-ref');
      if (name) this.refs.set(name, element);
    }
  }

  _unbindDirectives() {
    const disposer = this._directiveDisposer;
    this._directiveDisposer = null;
    if (typeof disposer === 'function') {
      try { disposer(); } catch (error) { void this._handleError(error, { phase: 'directive-dispose' }); }
    }
  }

  _createScope(options) {
    if (options.parent?.scope?.child) {
      return options.parent.scope.child('component', {
        id: this.id,
        name: this.key,
        runtime: this.runtime,
        timeoutMs: options.timeoutMs || 0,
      });
    }
    if (this.runtime?.scope) {
      return this.runtime.scope('component', {
        id: this.id,
        name: this.key,
        parent: options.parent?.scope,
        timeoutMs: options.timeoutMs || 0,
      });
    }
    return new RuntimeScope({
      id: this.id,
      type: 'component',
      name: this.key,
      parent: options.parent?.scope || null,
      runtime: this.runtime,
      timeoutMs: options.timeoutMs || 0,
      errorHandler: (error, context) => this._handleError(error, { phase: 'scope', ...context }),
    });
  }

  async _runHook(name, context) {
    const hook = this[name];
    if (typeof hook !== 'function') return undefined;
    try {
      return await hook.call(this, context);
    } catch (cause) {
      throw cause instanceof ReactiveComponentError
        ? cause
        : new ReactiveComponentLifecycleError(`Component ${this.key} lifecycle hook ${name} failed: ${cause?.message || cause}`, {
            code: 'REACTIVE_COMPONENT_LIFECYCLE_HOOK_FAILED',
            component: this.key,
            cause,
            details: { hook: name },
          });
    }
  }

  async _handleError(error, context = {}) {
    const value = error instanceof Error ? error : new Error(String(error));
    this.error.set(value);
    try {
      await this.onError(value, this.context({ phase: 'error', ...context }));
    } catch (handlerError) {
      globalThis.console?.error?.(`[RawNode Reactive:${this.key}:error-handler]`, handlerError);
    }
    this.registry?.events?.emit?.('error', value, this, context);
    this.runtime?.handleError?.(value, {
      subsystem: 'component',
      operation: context.phase || 'unknown',
      componentId: this.id,
      details: context,
      handled: true,
    });
  }

  html(value, options = {}) {
    return componentHtml(value, options);
  }

  async [Symbol.asyncDispose]() {
    await this.dispose();
  }
}

export function isReactiveComponentClass(value) {
  return ReactiveComponent.isReactiveComponent(value);
}

async function resolveProps(schema, input) {
  const source = sanitizeComponentValue(input || {}, {
    label: 'component props',
    maxBytes: 256 * 1024,
    maxDepth: 24,
    maxKeys: 4096,
  });
  const definitions = Array.isArray(schema)
    ? Object.fromEntries(schema.map((name) => [name, {}]))
    : (isPlainObject(schema) ? schema : {});
  const output = Object.create(null);

  for (const [name, rawDefinition] of Object.entries(definitions)) {
    const definition = typeof rawDefinition === 'function'
      ? { type: rawDefinition }
      : (isPlainObject(rawDefinition) ? rawDefinition : {});
    let value = source[name];
    if (value === undefined && Object.prototype.hasOwnProperty.call(definition, 'default')) {
      value = typeof definition.default === 'function' ? await definition.default() : definition.default;
    }
    if (value === undefined && definition.required === true) {
      throw new ReactiveComponentLifecycleError(`Required component prop is missing: ${name}`, {
        code: 'REACTIVE_COMPONENT_PROP_REQUIRED',
        details: { prop: name },
      });
    }
    if (typeof definition.coerce === 'function') value = await definition.coerce(value);
    if (value != null && definition.type && !matchesType(value, definition.type)) {
      throw new ReactiveComponentLifecycleError(`Component prop ${name} does not match its declared type.`, {
        code: 'REACTIVE_COMPONENT_PROP_TYPE_INVALID',
        details: { prop: name },
      });
    }
    if (typeof definition.validate === 'function' && !(await definition.validate(value))) {
      throw new ReactiveComponentLifecycleError(`Component prop ${name} failed validation.`, {
        code: 'REACTIVE_COMPONENT_PROP_VALIDATION_FAILED',
        details: { prop: name },
      });
    }
    output[name] = value;
  }

  for (const [name, value] of Object.entries(source)) {
    if (!(name in output)) output[name] = value;
  }
  return output;
}

function matchesType(value, type) {
  const candidates = Array.isArray(type) ? type : [type];
  return candidates.some((candidate) => {
    if (candidate === String) return typeof value === 'string';
    if (candidate === Number) return typeof value === 'number' && Number.isFinite(value);
    if (candidate === Boolean) return typeof value === 'boolean';
    if (candidate === Array) return Array.isArray(value);
    if (candidate === Object) return isPlainObject(value);
    return typeof candidate === 'function' && value instanceof candidate;
  });
}

function findActionHandler(component, name) {
  let prototype = Object.getPrototypeOf(component);
  while (prototype && prototype !== ReactiveComponent.prototype) {
    const descriptor = Object.getOwnPropertyDescriptor(prototype, name);
    if (descriptor && typeof descriptor.value === 'function') return descriptor.value;
    prototype = Object.getPrototypeOf(prototype);
  }
  return null;
}

function resolveTarget(target) {
  if (typeof target === 'string') {
    const element = globalThis.document?.querySelector?.(target);
    if (!element) throw new ReactiveComponentLifecycleError(`Component mount target not found: ${target}`, {
      code: 'REACTIVE_COMPONENT_TARGET_NOT_FOUND',
    });
    return element;
  }
  if (!target || target.nodeType !== 1) {
    throw new ReactiveComponentLifecycleError('ReactiveComponent requires an Element mount target.', {
      code: 'REACTIVE_COMPONENT_TARGET_INVALID',
    });
  }
  return target;
}

function createGuardedState(source, component, cache = new WeakMap()) {
  if (!source || typeof source !== 'object') return source;
  if (cache.has(source)) return cache.get(source);

  const guarded = new Proxy(source, {
    get(target, key, receiver) {
      const value = Reflect.get(target, key, receiver);
      return value && typeof value === 'object'
        ? createGuardedState(value, component, cache)
        : value;
    },

    set(target, key, value, receiver) {
      assertStateMutationAllowed(component, key);
      const safeValue = sanitizeComponentValue(value, {
        label: `component state assignment:${component.key}.${String(key)}`,
        maxBytes: component.registry?.options?.maxStateBytes || 512 * 1024,
        maxDepth: component.registry?.options?.maxStateDepth || 32,
        maxKeys: component.registry?.options?.maxStateKeys || 8192,
      });
      return Reflect.set(target, key, safeValue, receiver);
    },

    defineProperty(target, key, descriptor) {
      assertStateMutationAllowed(component, key);
      if (Object.prototype.hasOwnProperty.call(descriptor, 'value')) {
        descriptor = {
          ...descriptor,
          value: sanitizeComponentValue(descriptor.value, {
            label: `component state definition:${component.key}.${String(key)}`,
            maxBytes: component.registry?.options?.maxStateBytes || 512 * 1024,
            maxDepth: component.registry?.options?.maxStateDepth || 32,
            maxKeys: component.registry?.options?.maxStateKeys || 8192,
          }),
        };
      }
      return Reflect.defineProperty(target, key, descriptor);
    },

    deleteProperty(target, key) {
      assertStateMutationAllowed(component, key);
      return Reflect.deleteProperty(target, key);
    },
  });

  cache.set(source, guarded);
  return guarded;
}

function assertStateMutationAllowed(component, key) {
  if (component.isDisposed) {
    throw new ReactiveComponentLifecycleError(`Component ${component.key} state cannot change after disposal.`, {
      code: 'REACTIVE_COMPONENT_STATE_DISPOSED',
      component: component.key,
      details: { key: String(key) },
    });
  }
  if (key === '__proto__' || key === 'prototype' || key === 'constructor') {
    throw new ReactiveComponentLifecycleError(`Unsafe component state key rejected: ${String(key)}`, {
      code: 'REACTIVE_COMPONENT_STATE_KEY_UNSAFE',
      component: component.key,
      details: { key: String(key) },
    });
  }
}

function snapshotObject(value) {
  if (!value) return Object.create(null);
  return sanitizeComponentValue(untrack(() => ({ ...value })), {
    label: 'component snapshot',
    maxBytes: 512 * 1024,
    maxDepth: 32,
    maxKeys: 8192,
  });
}

function getPath(value, path) {
  let cursor = value;
  for (const segment of String(path || '').split('.').filter(Boolean)) cursor = cursor?.[segment];
  return cursor;
}

function createCustomEvent(name, detail, options) {
  if (typeof CustomEvent === 'function') {
    return new CustomEvent(String(name), {
      detail,
      bubbles: options.bubbles !== false,
      composed: options.composed !== false,
      cancelable: options.cancelable === true,
    });
  }
  const event = new Event(String(name), { bubbles: options.bubbles !== false, cancelable: options.cancelable === true });
  Object.defineProperty(event, 'detail', { value: detail, enumerable: true });
  return event;
}

function queueMicrotaskSafe(callback) {
  if (typeof queueMicrotask === 'function') queueMicrotask(callback);
  else Promise.resolve().then(callback);
}

export default ReactiveComponent;
