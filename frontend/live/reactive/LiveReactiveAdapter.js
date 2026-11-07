'use strict';

import { cloneBounded, getPath, setPath } from '../shared/safe.js';

const DIRECTIVE_PROBE_SELECTOR = '[r-text], [r-show], [r-if], [r-model], [r-for], [r-html], [r-class], [data-rn-reactive]';

export class LiveReactiveAdapter {
  constructor(options = {}) {
    this.capabilities = options.capabilities || null;
    this.engine = options.engine || null;
    this.graph = options.graph || null;
    this.forms = options.forms || null;
    this.streams = options.streams || null;
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.records = new Map();
    this.inflight = new Map();
    this.module = options.module || null;
    this._lifecycleModule = null;
    this._mvcModule = null;
    this._dataModule = null;
    this._directivesModule = null;
    this.closed = false;
  }

  async runtime() {
    if (this.module) return this.module;
    this.module = this.capabilities
      ? await this.capabilities.load('reactivity')
      : await import('#reactive/reactivity').catch(() => import('#reactivity'));
    return this.module;
  }

  async _loadLifecycle() {
    if (this._lifecycleModule) return this._lifecycleModule;
    this._lifecycleModule = this.capabilities?.has?.('reactive-lifecycle')
      ? await this.capabilities.load('reactive-lifecycle')
      : await import('#reactive/lifecycle');
    return this._lifecycleModule;
  }

  async _loadMvc() {
    if (this._mvcModule) return this._mvcModule;
    this._mvcModule = this.capabilities?.has?.('reactive-mvc')
      ? await this.capabilities.load('reactive-mvc')
      : await import('#reactive/mvc');
    return this._mvcModule;
  }

  async _loadData() {
    if (this._dataModule) return this._dataModule;
    this._dataModule = this.capabilities?.has?.('reactive-data')
      ? await this.capabilities.load('reactive-data')
      : await import('#reactive/data');
    return this._dataModule;
  }

  async _loadDirectives() {
    if (this._directivesModule) return this._directivesModule;
    this._directivesModule = this.capabilities?.has?.('directives')
      ? await this.capabilities.load('directives').catch(() => null)
      : await import('#reactive/directives').catch(() => import('#directives').catch(() => null));
    return this._directivesModule;
  }

  _resolveRecord(componentOrId) {
    if (!componentOrId) return null;
    if (typeof componentOrId === 'string') return this.graph?.get?.(componentOrId) || null;
    if (typeof componentOrId === 'object' && typeof componentOrId.id === 'string' && componentOrId.root) {
      return componentOrId;
    }
    return this.graph?.resolve?.(componentOrId) || null;
  }

  async attach(componentOrId, options = {}) {
    const record = this._resolveRecord(componentOrId);
    const domRoot = options.root || record?.root || (componentOrId?.nodeType === 1 ? componentOrId : null);
    const componentId = record?.id
      || options.id
      || (typeof componentOrId === 'string' ? componentOrId : null)
      || domRoot?.getAttribute?.('data-rn-cid')
      || 'global';
    if (this.records.has(componentId)) return this.records.get(componentId);
    if (this.inflight.has(componentId)) return await this.inflight.get(componentId);

    const promise = this._attachInternal(componentId, record, domRoot, options).finally(() => {
      this.inflight.delete(componentId);
    });
    this.inflight.set(componentId, promise);
    return await promise;
  }

  async _attachInternal(componentId, record, domRoot, options = {}) {
    const [reactive, lifecycleMod, mvcMod, dataMod] = await Promise.all([
      this.runtime(),
      this._loadLifecycle().catch(() => null),
      this._loadMvc().catch(() => null),
      this._loadData().catch(() => null),
    ]);
    if (this.records.has(componentId)) return this.records.get(componentId);

    if (domRoot && this.forms?.hydrateFromElement) {
      this.forms.hydrateFromElement(domRoot, componentId);
    }

    const maxBytes = options.maxBytes || 512 * 1024;
    const RuntimeScopeClass = lifecycleMod?.RuntimeScope || null;
    const runtimeScope = RuntimeScopeClass
      ? new RuntimeScopeClass({ type: 'live-browser-component', name: `live:${componentId}` })
      : null;
    const fxScope = typeof reactive.effectScope === 'function' ? reactive.effectScope(true) : null;
    const runInScope = (fn) => (fxScope ? fxScope.run(fn) : fn());

    const localSeed = options.local ?? readLocalSeed(domRoot) ?? Object.create(null);
    const serverSeed = options.server ?? readServerSeed(domRoot) ?? Object.create(null);
    const propsSeed = options.props ?? readPropsSeed(domRoot) ?? Object.create(null);

    const localSignal = runInScope(() => reactive.signal(cloneBounded(localSeed, { maxBytes }), { global: false }));
    const serverSignal = runInScope(() => reactive.signal(cloneBounded(serverSeed, { maxBytes }), { global: false }));
    const propsSignal = runInScope(() => reactive.signal(cloneBounded(propsSeed, { maxBytes }), { maxBytes, global: false }));
    const optimisticSignal = runInScope(() => reactive.signal(Object.create(null), { global: false }));
    const validationErrorsSignal = runInScope(() => reactive.signal(Object.create(null), { global: false }));
    const pendingSignal = runInScope(() => reactive.signal(false, { global: false }));
    const errorSignal = runInScope(() => reactive.signal(null, { global: false }));
    const connectedSignal = runInScope(() => reactive.signal(Boolean(this.engine?.isConnected?.()), { global: false }));

    const disposers = new Set();
    const stores = new Set();
    const models = new Set();
    const fieldSignals = new Map();
    const customBindings = Object.create(null);
    const adapter = this;
    let contextProxy = null;
    let formsProxy = null;
    let streamsProxy = null;
    let disposed = false;

    const getFieldSignal = (key) => {
      const k = String(key);
      if (fieldSignals.has(k)) return fieldSignals.get(k);
      const base = runInScope(() => reactive.signal(
        getPath(localSignal(), k, getPath(serverSignal(), k, getPath(propsSignal(), k, ''))),
        { global: false },
      ));
      const stopLocal = runInScope(() => reactive.watch(
        () => getPath(localSignal(), k, undefined),
        (val) => {
          if (val !== undefined && base() !== val) base.set(val);
        },
        { flush: 'sync', global: false },
      ));
      const stopServer = runInScope(() => reactive.watch(
        () => getPath(serverSignal(), k, undefined),
        (val) => {
          if (getPath(localSignal(), k, undefined) === undefined && val !== undefined && base() !== val) {
            base.set(val);
          }
        },
        { flush: 'sync', global: false },
      ));
      disposers.add(stopLocal);
      disposers.add(stopServer);

      const bridged = function fieldAccessor() {
        return base();
      };
      bridged.set = (nextValue) => {
        const resolved = typeof nextValue === 'function' ? nextValue(base()) : nextValue;
        base.set(resolved);
        state.set(k, resolved);
      };
      Object.defineProperty(bridged, 'value', {
        get: () => base(),
        set: (v) => bridged.set(v),
        enumerable: true,
      });
      bridged.__v_isRef = true;
      bridged.__rn_isRef = true;
      fieldSignals.set(k, bridged);
      return bridged;
    };

    const getFormsProxy = () => {
      if (formsProxy) return formsProxy;
      formsProxy = new Proxy(Object.create(null), {
        get(_t, prop) {
          if (typeof prop === 'symbol') return undefined;
          const api = adapter.forms?.getApi?.(String(prop), componentId)
            || adapter.forms?.register?.(String(prop), { componentId });
          return api ? api.snapshot() : Object.create(null);
        },
      });
      return formsProxy;
    };

    const getStreamsProxy = () => {
      if (streamsProxy) return streamsProxy;
      streamsProxy = new Proxy(Object.create(null), {
        get(_t, prop) {
          if (typeof prop === 'symbol') return undefined;
          const st = adapter.streams?.streamState?.(String(prop), { componentId });
          return st ? st.snapshot() : { text: '', items: [], chunks: [], latest: null, active: false, done: false, error: null, sequence: 0 };
        },
      });
      return streamsProxy;
    };

    const state = Object.freeze({
      componentId,
      scope: runtimeScope,
      server: serverSignal,
      props: propsSignal,
      local: localSignal,
      optimistic: optimisticSignal,
      validationErrors: validationErrorsSignal,
      pending: pendingSignal,
      error: errorSignal,
      connected: connectedSignal,
      get(path, fallback) {
        const localVal = getPath(localSignal(), path, undefined);
        if (localVal !== undefined) return localVal;
        const optVal = getPath(optimisticSignal(), path, undefined);
        if (optVal !== undefined) return optVal;
        const srvVal = getPath(serverSignal(), path, undefined);
        if (srvVal !== undefined) return srvVal;
        return getPath(propsSignal(), path, fallback);
      },
      set(path, value) {
        const next = cloneBounded(localSignal() || Object.create(null), { maxBytes });
        const safeVal = cloneBounded(value, { maxBytes });
        setPath(next, path, safeVal);
        writeSignal(localSignal, next);
        return safeVal;
      },
      replace(value) {
        const next = cloneBounded(value || Object.create(null), { maxBytes });
        writeSignal(localSignal, next);
        return next;
      },
      projectServer(value) {
        const next = cloneBounded(value || Object.create(null), { maxBytes });
        writeSignal(serverSignal, next);
        return next;
      },
      projectProps(value) {
        const next = cloneBounded(value || Object.create(null), { maxBytes });
        writeSignal(propsSignal, next);
        return next;
      },
      projectValidationErrors(value) {
        const next = cloneBounded(value || Object.create(null), { maxBytes });
        writeSignal(validationErrorsSignal, next);
        return next;
      },
      setOptimistic(value) {
        const next = cloneBounded(value || Object.create(null), { maxBytes });
        writeSignal(optimisticSignal, next);
        return next;
      },
      computed(fn) {
        return runInScope(() => reactive.computed(() => fn(state), null, { global: false }));
      },
      watch(source, cb, watchOptions = {}) {
        const stop = runInScope(() => reactive.watch(source, cb, { ...watchOptions, global: false }));
        if (typeof stop === 'function') {
          disposers.add(stop);
          runtimeScope?.effect?.(stop);
        }
        return () => { disposers.delete(stop); stop?.(); };
      },
      effect(fn, effectOptions = {}) {
        const stop = runInScope(() => reactive.effect(() => fn(state), null, { ...effectOptions, global: false }));
        if (typeof stop === 'function') {
          disposers.add(stop);
          runtimeScope?.effect?.(stop);
        }
        return () => { disposers.delete(stop); stop?.(); };
      },
      batch(fn) {
        return reactive.batch(fn);
      },
      untrack(fn) {
        return reactive.untrack?.(fn) ?? fn();
      },
      useForm(name, formOptions = {}) {
        if (!adapter.forms) throw new Error('LiveFormController is unavailable.');
        return adapter.forms.register(name, { ...formOptions, componentId });
      },
      useStream(name) {
        if (!adapter.streams) throw new Error('LiveStreamController is unavailable.');
        return adapter.streams.streamState(name, { componentId });
      },
      useModel(ModelClassOrAttrs, attrs = {}, modelOptions = {}) {
        const ModelBase = mvcMod?.Model;
        if (!ModelBase) throw new Error('Reactive Model is unavailable.');
        const instance = typeof ModelClassOrAttrs === 'function'
          ? new ModelClassOrAttrs(attrs, { isolated: true, identity: false, ...modelOptions })
          : new ModelBase(ModelClassOrAttrs || {}, { isolated: true, identity: false, ...attrs });
        models.add(instance);
        runtimeScope?.defer?.(() => {
          models.delete(instance);
          instance.dispose?.();
        }, { type: 'live-browser-model' });
        return instance;
      },
      useStore(initial = {}, storeOptions = {}) {
        if (!mvcMod?.createStore) throw new Error('Reactive createStore is unavailable.');
        const instance = mvcMod.createStore({
          ...storeOptions,
          app: { persist: false, broadcast: false, ...(storeOptions.app || {}) },
          models: { persist: false, broadcast: false, ...(storeOptions.models || {}) },
          vault: storeOptions.vault ?? false,
          defaults: { ...(storeOptions.defaults || {}), ...(initial || {}) },
        });
        stores.add(instance);
        runtimeScope?.defer?.(async () => {
          stores.delete(instance);
          await instance.close?.('live-component-detached');
        }, { type: 'live-browser-store' });
        return instance;
      },
      async mutateOptimistic(spec = {}) {
        const OptimisticMutation = dataMod?.OptimisticMutation;
        const executeFn = typeof spec.execute === 'function'
          ? spec.execute
          : () => {
              const targetRoot = adapter.graph?.get?.(componentId)?.root || componentId;
              return Promise.resolve(adapter.engine?.call?.(targetRoot, spec.action, spec.params || [], spec.options || {}));
            };
        writeSignal(pendingSignal, true);
        writeSignal(errorSignal, null);
        try {
          if (OptimisticMutation) {
            const mutation = new OptimisticMutation({
              apply: async () => ({
                previous: await spec.apply?.(state),
              }),
              commit: async () => {
                const res = await executeFn();
                await spec.commit?.(res, mutation.previous, state);
                return res;
              },
              rollback: async (prev, err) => {
                writeSignal(errorSignal, err);
                return await spec.rollback?.(prev, err, state);
              },
            });
            return await mutation.run();
          }
          const prev = spec.apply?.(state);
          try {
            const res = await executeFn();
            await spec.commit?.(res, prev, state);
            return res;
          } catch (err) {
            writeSignal(errorSignal, err);
            await spec.rollback?.(prev, err, state);
            throw err;
          }
        } finally {
          writeSignal(pendingSignal, false);
        }
      },
      registerBindings(bindings = {}) {
        if (bindings && typeof bindings === 'object') {
          for (const [k, v] of Object.entries(bindings)) {
            if (k === '__proto__' || k === 'prototype' || k === 'constructor') continue;
            customBindings[k] = v;
          }
        }
        return state;
      },
      context() {
        if (contextProxy) return contextProxy;
        const baseTarget = {
          $server: () => serverSignal(),
          $props: () => propsSignal(),
          $local: () => localSignal(),
          $optimistic: () => optimisticSignal(),
          $errors: () => validationErrorsSignal(),
          $forms: getFormsProxy(),
          $streams: getStreamsProxy(),
          $form: (name) => adapter.forms?.getApi?.(String(name), componentId) || adapter.forms?.register?.(String(name), { componentId }),
          $stream: (name) => adapter.streams?.streamState?.(String(name), { componentId }),
          $pending: () => pendingSignal(),
          $error: () => errorSignal(),
          $connected: () => connectedSignal(),
          $set: (path, val) => state.set(path, val),
          $call: (action, ...params) => {
            const targetRoot = adapter.graph?.get?.(componentId)?.root || componentId;
            return adapter.engine?.call?.(targetRoot, action, params);
          },
        };
        contextProxy = new Proxy(baseTarget, {
          has(target, prop) {
            if (typeof prop === 'symbol') return prop in target;
            if (prop in target || prop in customBindings) return true;
            const k = String(prop);
            return (
              getPath(localSignal(), k, undefined) !== undefined
              || getPath(serverSignal(), k, undefined) !== undefined
              || getPath(propsSignal(), k, undefined) !== undefined
              || fieldSignals.has(k)
            );
          },
          get(target, prop, receiver) {
            if (typeof prop === 'symbol') return Reflect.get(target, prop, receiver);
            if (Object.prototype.hasOwnProperty.call(target, prop)) return target[prop];
            if (Object.prototype.hasOwnProperty.call(customBindings, prop)) return customBindings[prop];
            return getFieldSignal(String(prop));
          },
        });
        return contextProxy;
      },
      dispose() {
        if (disposed) return;
        disposed = true;
        for (const dispose of Array.from(disposers)) {
          try { dispose?.(); } catch {}
        }
        disposers.clear();
        fieldSignals.clear();
        for (const m of Array.from(models)) {
          try { m.dispose?.(); } catch {}
        }
        models.clear();
        for (const s of Array.from(stores)) {
          try { void s.close?.('live-component-detached'); } catch {}
        }
        stores.clear();
        try { fxScope?.stop?.(); } catch {}
        try { localSignal.dispose?.(); } catch {}
        try { serverSignal.dispose?.(); } catch {}
        try { propsSignal.dispose?.(); } catch {}
        try { optimisticSignal.dispose?.(); } catch {}
        try { validationErrorsSignal.dispose?.(); } catch {}
        try { pendingSignal.dispose?.(); } catch {}
        try { errorSignal.dispose?.(); } catch {}
        try { connectedSignal.dispose?.(); } catch {}
        try { void runtimeScope?.close?.('live-component-detached'); } catch {}
      },
    });

    this.records.set(componentId, state);
    record?.scope?.use?.(() => this.detach(componentId));
    await this.lifecycle?.emit?.('reactive:attached', { componentId });
    this.diagnostics?.inc?.('reactive_components_total');
    return state;
  }

  get(componentOrId) {
    const record = this._resolveRecord(componentOrId);
    const id = typeof componentOrId === 'string'
      ? componentOrId
      : (record?.id || componentOrId?.getAttribute?.('data-rn-cid') || null);
    return id ? this.records.get(id) || null : null;
  }

  contextFor(componentOrId) {
    const state = this.get(componentOrId);
    return state ? state.context() : Object.create(null);
  }

  hasReactiveMarkup(root) {
    if (!root || root.nodeType !== 1) return false;
    if (
      root.hasAttribute?.('data-rn-live-local')
      || root.hasAttribute?.('data-rn-reactive')
      || root.hasAttribute?.('data-rn-forms')
    ) {
      return true;
    }
    try {
      if (root.matches?.(DIRECTIVE_PROBE_SELECTOR)) return true;
      const directiveNodes = root.querySelectorAll ? Array.from(root.querySelectorAll(DIRECTIVE_PROBE_SELECTOR)) : [];
      for (const node of directiveNodes) {
        if (node.closest?.('[raw-ignore]')) continue;
        const ownerLive = node.closest?.('[raw-live]');
        if (!ownerLive || ownerLive === root) return true;
      }
      const walkerNodes = [root, ...(root.querySelectorAll ? Array.from(root.querySelectorAll('*')) : [])];
      for (const el of walkerNodes) {
        if (el !== root) {
          if (el.closest?.('[raw-ignore]')) continue;
          const ownerLive = el.closest?.('[raw-live]');
          if (ownerLive && ownerLive !== root) continue;
        }
        const attrs = el.attributes;
        if (!attrs) continue;
        for (let i = 0; i < attrs.length; i++) {
          const name = attrs[i].name;
          if (name.startsWith('r-bind:') || name.startsWith('r-on:')) return true;
        }
      }
    } catch {}
    return false;
  }

  async bindDom(componentOrId, root = null) {
    const record = this._resolveRecord(componentOrId);
    const domRoot = root || record?.root || (componentOrId?.nodeType === 1 ? componentOrId : null);
    if (!domRoot || domRoot.nodeType !== 1) return null;
    const state = await this.attach(record || componentOrId, { root: domRoot });
    const directives = await this._loadDirectives();
    if (directives?.applyDirectivesTree) {
      directives.applyDirectivesTree(domRoot, state.context(), { source: 'rawnode-live' });
    }
    return state;
  }

  async localState(componentOrId) {
    const state = this.get(componentOrId) || await this.attach(componentOrId);
    return state.local();
  }

  async setLocalState(componentOrId, path, value) {
    const state = this.get(componentOrId) || await this.attach(componentOrId);
    const out = state.set(path, value);
    this.module?.flushSync?.();
    await Promise.resolve();
    return out;
  }

  project(componentOrId, serverState, propsState = null, validationErrors = null) {
    const state = this.get(componentOrId);
    if (!state) return null;
    if (propsState && typeof propsState === 'object') state.projectProps(propsState);
    if (validationErrors !== null) state.projectValidationErrors(validationErrors || {});
    return state.projectServer?.(serverState) ?? null;
  }

  setConnectionState(connected) {
    const flag = Boolean(connected);
    for (const state of this.records.values()) {
      writeSignal(state.connected, flag);
    }
  }

  detach(componentOrId) {
    const record = this._resolveRecord(componentOrId);
    const id = typeof componentOrId === 'string'
      ? componentOrId
      : (record?.id || componentOrId?.getAttribute?.('data-rn-cid') || null);
    const state = id ? this.records.get(id) : null;
    if (!state) return false;
    const domRoot = record?.root || (componentOrId?.nodeType === 1 ? componentOrId : null);
    if (domRoot && this._directivesModule?.disposeTree) {
      try { this._directivesModule.disposeTree(domRoot, { source: 'rawnode-live' }); } catch {}
    }
    state.dispose();
    this.records.delete(id);
    void this.lifecycle?.emit?.('reactive:detached', { componentId: id });
    return true;
  }

  snapshot() {
    return Array.from(this.records, ([componentId, state]) => ({
      componentId,
      local: cloneBounded(state.local(), { maxBytes: 512 * 1024 }),
      server: cloneBounded(state.server(), { maxBytes: 512 * 1024 }),
      props: cloneBounded(state.props(), { maxBytes: 512 * 1024 }),
      optimistic: cloneBounded(state.optimistic(), { maxBytes: 512 * 1024 }),
      validationErrors: cloneBounded(state.validationErrors(), { maxBytes: 256 * 1024 }),
      pending: Boolean(state.pending()),
      connected: Boolean(state.connected()),
      scope: state.scope?.snapshot?.() || null,
    }));
  }

  close() {
    this.closed = true;
    this.inflight.clear();
    for (const id of Array.from(this.records.keys())) this.detach(id);
  }
}

function writeSignal(sig, value) {
  if (!sig) return;
  if (typeof sig.set === 'function') sig.set(value);
  else if (typeof sig === 'function') sig(value);
}

function readLocalSeed(root) {
  let value = root?.getAttribute?.('data-rn-live-local') || null;
  if (!value && root?.querySelector) {
    const candidate = root.querySelector('[data-rn-live-local]');
    if (candidate && candidate.closest?.('[raw-live]') === root) {
      value = candidate.getAttribute('data-rn-live-local');
    }
  }
  if (!value) return null;
  try { return JSON.parse(value); } catch { return null; }
}

function readServerSeed(root) {
  if (!root?.getAttribute) return null;
  const rawSnap = root.getAttribute('raw-snapshot');
  if (rawSnap) {
    try {
      const parsed = JSON.parse(rawSnap);
      if (parsed?.data && typeof parsed.data === 'object') return parsed.data;
    } catch {}
  }
  const rawData = root.getAttribute('raw-data');
  if (rawData) {
    try {
      const parsed = JSON.parse(rawData);
      if (parsed && typeof parsed === 'object') return parsed;
    } catch {}
  }
  return null;
}

function readPropsSeed(root) {
  if (!root?.getAttribute) return null;
  const rawSnap = root.getAttribute('raw-snapshot');
  if (rawSnap) {
    try {
      const parsed = JSON.parse(rawSnap);
      if (parsed?.props && typeof parsed.props === 'object') return parsed.props;
    } catch {}
  }
  return null;
}

export default LiveReactiveAdapter;
