
'use strict';

import { abortError, createId, isPlainObject, throwIfAborted } from '../internal/utils.js';
import { effect } from '../libs/reactivity.js';
import { RuntimeScope } from '../lifecycle/RuntimeScope.js';
import { defineComponent } from './ComponentBuilder.js';
import { ErrorBoundary } from './ErrorBoundary.js';
import { SuspenseBoundary } from './SuspenseBoundary.js';

const ACTIVE_TARGET_OWNER = new WeakMap();

export class ComponentInstance {
  constructor(definition, options = {}) {
    this.definition = defineComponent(definition);
    this.runtime = options.runtime || null;
    this.id = options.id || createId(`component:${this.definition.name}`);
    this.parent = options.parent || null;
    this.scope = options.scope || this._createScope();
    this.target = null;
    this.renderTarget = null;
    this.shadowRoot = null;
    this.root = null;
    this.props = {};
    this.state = null;
    this.exposed = {};
    this.cleanup = null;
    this.assetOwner = this.id;
    this.status = 'created';
    this._slots = {};
    this._provided = new Map(Object.entries(this.definition.provide));
    this._children = new Set();
    this.parent?._children?.add(this);
    this._generation = 0;
    this._closePromise = null;
    this._releasePromise = null;
    this._assetTransaction = null;
    this.errorBoundary = new ErrorBoundary(this.definition.errorBoundary);
    const suspense = this.definition.suspense;
    this.suspense = new SuspenseBoundary(suspense && typeof suspense === 'object' ? suspense : { fallback: suspense });
  }

  _createScope() {
    return this.runtime?.scope?.('component', { id: this.id, parent: this.parent?.scope })
      || this.parent?.scope?.child?.('component', { id: this.id })
      || new RuntimeScope({ id: this.id, type: 'component', runtime: this.runtime });
  }

  _assertCurrent(generation) {
    if (generation !== this._generation || !['mounting', 'mounted'].includes(this.status)) {
      throw abortError('Component operation was superseded or closed.');
    }
    throwIfAborted(this.scope?.signal);
  }

  async mount(target, props = {}, slots = {}) {
    if (this.status !== 'created') throw new Error(`Component cannot mount from ${this.status}.`);
    this.status = 'mounting';
    this._slots = slots;
    const generation = ++this._generation;
    try {
      this.target = typeof target === 'string' ? globalThis.document?.querySelector(target) : target;
      if (!this.target) throw new Error(`Component target not found: ${target}`);
      const shadowConfig = this.definition.shadow;
      if (shadowConfig && typeof this.target.attachShadow === 'function') {
        const mode = typeof shadowConfig === 'object' && shadowConfig.mode ? shadowConfig.mode : 'open';
        this.shadowRoot = this.target.shadowRoot || this.shadowRoot || this.target.attachShadow({ mode });
        this.renderTarget = this.shadowRoot;
      } else {
        this.renderTarget = this.target;
      }
      ACTIVE_TARGET_OWNER.set(this.renderTarget, this);
      const validated = await validateProps(this.definition.props, props);
      this._assertCurrent(generation);
      this.props = validated;
      if (this.definition.assets.length && this.runtime?.assets) {
        const tx = this.runtime.assets.begin({ owner: this.assetOwner, signal: this.scope.signal, context: { component: this } });
        this._assetTransaction = tx;
        tx.plan(this.definition.assets);
        await tx.preload();
        this._assertCurrent(generation);
        await tx.acquire();
        this._assertCurrent(generation);
        await tx.commit({ releasePrevious: false });
        this._assetTransaction = null;
        this._assertCurrent(generation);
      }
      const context = this._context();
      await this.definition.lifecycle.beforeMount?.(context);
      this._assertCurrent(generation);
      if (this.definition.loader) {
        let fallbackTask = null;
        const loaded = await this.suspense.run(() => this.definition.loader(context), {
          onPending: (fallback) => {
            if (fallback == null) return;
            this._assertCurrent(generation);
            fallbackTask = renderInto(this.renderTarget, fallback, context, () => this._assertCurrent(generation));
            // Observe immediately; await it below before publishing final output.
            // A late async mount is cleaned by renderInto's generation check.
            fallbackTask.catch(() => {});
          },
        });
        if (fallbackTask) await fallbackTask;
        this._assertCurrent(generation);
        this.state = loaded;
      }
      const setup = await this.definition.setup?.(context);
      if (generation !== this._generation && typeof setup?.cleanup === 'function') await setup.cleanup();
      this._assertCurrent(generation);
      if (setup && isPlainObject(setup)) {
        this.state = setup.state ?? setup;
        Object.assign(this.exposed, setup.expose || {});
        if (typeof setup.cleanup === 'function') this.cleanup = setup.cleanup;
      }
      for (const name of this.definition.expose) if (this.state && name in Object(this.state)) this.exposed[name] = this.state[name];
      const renderer = this.definition.render || this.definition.template;
      if (renderer) {
        const value = typeof renderer === 'function' ? await renderer(context) : renderer;
        this._assertCurrent(generation);
        this.root = await renderInto(this.renderTarget, value, context, () => this._assertCurrent(generation));
        this._assertCurrent(generation);
      }
      this.status = 'mounted';
      await this.definition.lifecycle.mounted?.(context);
      this._assertCurrent(generation);
      return this;
    } catch (error) {
      if (generation !== this._generation || this.status === 'closed' || this.status === 'unmounting') throw error;
      this.status = 'error';
      try { await this._releaseResources(false); }
      catch (cleanupError) { error = new AggregateError([error, cleanupError], 'Component mount and cleanup failed.', { cause: error }); }
      return this.errorBoundary.capture(error, {
        component: this,
        retry: () => {
          if (this.status !== 'error') throw new Error(`Component cannot retry from ${this.status}.`);
          this.scope = this._createScope();
          this._releasePromise = null;
          this._closePromise = null;
          this.state = null;
          this.exposed = {};
          this._provided = new Map(Object.entries(this.definition.provide));
          this.status = 'created';
          return this.mount(target, props, slots);
        },
      });
    }
  }

  _context(slots = this._slots) {
    const instance = this;
    const scope = this.scope;
    return {
      id: this.id, name: this.definition.name, instance: this, runtime: this.runtime,
      scope, signal: scope?.signal,
      get props() { return instance.props; },
      get state() { return instance.state; },
      slots,
      emit: (name, detail) => this.emit(name, detail),
      expose: (values) => Object.assign(this.exposed, values),
      provide: (key, value) => this._provided.set(key, value),
      inject: (key, fallback) => this._inject(key, fallback),
      effect: (fn, options = {}) => {
        if (scope.state !== 'active') throw new Error('Component scope is closed.');
        if (this.runtime?.effect) return this.runtime.effect(fn, { ...options, scope });
        return scope.effect(effect(fn, options.deps, options));
      },
      onCleanup: (fn) => scope.defer(fn, { type: 'component-cleanup' }),
    };
  }

  _inject(key, fallback) {
    let current = this.parent;
    while (current) {
      if (current._provided?.has(key)) return current._provided.get(key);
      current = current.parent;
    }
    return typeof this.runtime?.resolve === 'function' ? this.runtime.resolve(key, fallback) : fallback;
  }

  emit(name, detail) {
    if (this.definition.emits.length && !this.definition.emits.includes(name)) throw new Error(`Component ${this.definition.name} cannot emit undeclared event ${name}`);
    const EventConstructor = this.target?.ownerDocument?.defaultView?.CustomEvent || globalThis.CustomEvent;
    if (typeof EventConstructor !== 'function') throw new Error('Component events require a DOM CustomEvent implementation.');
    this.target?.dispatchEvent?.(new EventConstructor(name, { detail, bubbles: true, composed: true }));
  }

  async update(props = this.props) {
    if (this.status !== 'mounted') return this;
    const generation = ++this._generation;
    const context = this._context();
    await this.definition.lifecycle.beforeUpdate?.(context);
    this._assertCurrent(generation);
    const validated = await validateProps(this.definition.props, props);
    this._assertCurrent(generation);
    this.props = validated;
    const renderer = this.definition.render || this.definition.template;
    if (renderer) {
      const value = typeof renderer === 'function' ? await renderer(context) : renderer;
      this._assertCurrent(generation);
      this.root = await renderInto(this.renderTarget || this.target, value, context, () => this._assertCurrent(generation));
      this._assertCurrent(generation);
    }
    await this.definition.lifecycle.updated?.(context);
    this._assertCurrent(generation);
    return this;
  }

  _releaseResources(lifecycle = true) {
    if (this._releasePromise) return this._releasePromise;
    this._releasePromise = Promise.resolve().then(async () => {
      const errors = [];
      const context = this._context();
      const attempt = async (fn) => { try { await fn(); } catch (error) { errors.push(error); } };
      if (lifecycle) await attempt(() => this.definition.lifecycle.beforeUnmount?.(context));
      for (const child of [...this._children]) await attempt(() => child.close());
      const cleanup = this.cleanup;
      this.cleanup = null;
      await attempt(() => cleanup?.());
      const targetNode = this.renderTarget || this.target;
      if (targetNode && (!ACTIVE_TARGET_OWNER.has(targetNode) || ACTIVE_TARGET_OWNER.get(targetNode) === this)) {
        ACTIVE_TARGET_OWNER.delete(targetNode);
        await attempt(() => targetNode.replaceChildren?.());
      }
      this.root = null;
      const tx = this._assetTransaction;
      this._assetTransaction = null;
      if (tx) await attempt(() => tx.rollback());
      await attempt(() => this.runtime?.assets?.release?.(this.assetOwner));
      await attempt(() => this.scope?.close?.());
      if (lifecycle) await attempt(() => this.definition.lifecycle.unmounted?.(context));
      if (errors.length === 1) throw errors[0];
      if (errors.length > 1) throw new AggregateError(errors, `Component ${this.definition.name} failed to close cleanly.`);
    });
    return this._releasePromise;
  }

  close() {
    if (this._closePromise) return this._closePromise;
    this._generation++;
    this.status = 'unmounting';
    this.scope?.abortScope?.abort(abortError('Component closed.'));
    this._closePromise = this._releaseResources().finally(() => {
      this.status = 'closed';
      this.parent?._children?.delete(this);
    });
    return this._closePromise;
  }

  unmount() {
    return this.close();
  }

  reopen() {
    if (this.status !== 'closed') throw new Error(`Component cannot reopen from ${this.status}.`);
    this.scope = this._createScope();
    this._releasePromise = null;
    this._closePromise = null;
    this.state = null;
    this.exposed = {};
    this._provided = new Map(Object.entries(this.definition.provide));
    this.status = 'created';
    return this;
  }
}

async function validateProps(schema, input) {
  const output = Object.create(null); const source = input || {};
  for (const [name, definition] of Object.entries(schema || {})) {
    let value = source[name];
    if (value === undefined && 'default' in definition) value = typeof definition.default === 'function' ? await definition.default() : definition.default;
    if (value === undefined && definition.required) throw new TypeError(`Required component prop is missing: ${name}`);
    if (definition.coerce) value = await definition.coerce(value);
    if (value != null && definition.type && !matchesType(value, definition.type)) throw new TypeError(`Component prop ${name} does not match its declared type.`);
    if (definition.validate && !(await definition.validate(value))) throw new TypeError(`Component prop ${name} failed validation.`);
    output[name] = value;
  }
  for (const [name, value] of Object.entries(source)) if (!Object.hasOwn(output, name)) output[name] = value;
  return Object.freeze(output);
}
function matchesType(value, type) { const types = Array.isArray(type) ? type : [type]; return types.some((candidate) => candidate === String ? typeof value === 'string' : candidate === Number ? typeof value === 'number' : candidate === Boolean ? typeof value === 'boolean' : candidate === Array ? Array.isArray(value) : candidate === Object ? isPlainObject(value) : value instanceof candidate); }
async function renderInto(target, value, context, assertCurrent = () => {}) {
  assertCurrent();
  if (value == null) { target.replaceChildren(); return null; }
  if (typeof value === 'string') { target.textContent = value; return target.firstChild; }
  if (value?.nodeType != null) { target.replaceChildren(value); return value; }
  if (typeof value?.mount === 'function') {
    const mounted = await value.mount(target, context.props, context.slots, { runtime: context.runtime });
    const cleanup = () => {
      if (typeof mounted?.unmount === 'function') return mounted.unmount();
      if (typeof mounted?.close === 'function') return mounted.close();
      return mounted?.dispose?.();
    };
    try { assertCurrent(); }
    catch (error) { await cleanup(); throw error; }
    context.onCleanup(cleanup);
    return mounted?.el || mounted?.root || target.firstChild;
  }
  target.textContent = String(value);
  return target.firstChild;
}
