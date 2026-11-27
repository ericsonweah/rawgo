'use strict';

import { UniversalViewHydrationError } from '../errors/UniversalViewBrowserError.js';
import { deepFreeze, emit, randomId, timeoutPromise } from '../support/safe.js';

function disposer(value) {
  if (!value) return null;
  if (typeof value === 'function') return value;
  if (typeof value?.[Symbol.asyncDispose] === 'function') return () => value[Symbol.asyncDispose]();
  if (typeof value?.[Symbol.dispose] === 'function') return () => value[Symbol.dispose]();
  for (const method of ['dispose', 'disconnect', 'unsubscribe', 'close', 'abort', 'unmount', 'destroy', 'stop']) {
    if (typeof value?.[method] === 'function') return () => value[method]();
  }
  return null;
}

export class HydrationScope {
  constructor(options = {}) {
    this.id = options.id || randomId('rnuv-scope');
    this.root = options.root || null;
    this.descriptor = options.descriptor || null;
    this.parent = options.parent || null;
    this.context = options.context || Object.create(null);
    this.controller = new AbortController();
    this.signal = this.controller.signal;
    this.disposables = [];
    this.children = new Set();
    this.state = 'created';
    this.paused = false;
    this.errors = [];
    this.metrics = { owned: 0, effects: 0, listeners: 0, observers: 0, timers: 0, disposed: 0 };
    if (this.parent) this.parent.children.add(this);
  }

  own(value, metadata = {}) {
    const dispose = disposer(value);
    if (!dispose) return value;
    this.disposables.push({ dispose, label: metadata.label || null, async: metadata.async === true });
    this.metrics.owned++;
    return value;
  }

  child(options = {}) {
    return new HydrationScope({ ...options, parent: this, descriptor: options.descriptor || this.descriptor, context: options.context || this.context });
  }

  effect(Reactive, fn, options = {}) {
    const effect = Reactive?.effect || Reactive?.default?.effect;
    if (typeof effect !== 'function') {
      if (!this.paused && !this.signal.aborted) fn();
      this.metrics.effects++;
      return this.own(() => {}, { label: options.label || 'effect:fallback' });
    }
    const stop = effect(() => {
      if (this.paused || this.signal.aborted) return;
      return fn();
    }, options.deps, options);
    this.metrics.effects++;
    return this.own(stop, { label: options.label || 'effect' });
  }

  listen(target, type, listener, options = undefined) {
    if (!target?.addEventListener) return () => {};
    target.addEventListener(type, listener, options);
    const off = () => target.removeEventListener(type, listener, options);
    this.metrics.listeners++;
    return this.own(off, { label: `listener:${type}` });
  }

  abortOn(signal, listener = null) {
    if (!signal?.addEventListener) return () => {};
    const handler = () => {
      try { listener?.(signal.reason); } catch {}
      if (!this.signal.aborted) this.controller.abort(signal.reason);
    };
    if (signal.aborted) handler();
    else signal.addEventListener('abort', handler, { once: true });
    return this.own(() => signal.removeEventListener?.('abort', handler), {
      label: 'abort-signal',
    });
  }

  observe(observer, target, options = undefined) {
    if (!observer?.observe || !target) return observer;
    observer.observe(target, options);
    this.metrics.observers++;
    return this.own(observer, { label: 'observer' });
  }

  timer(callback, delay, options = {}) {
    const id = options.interval === true ? setInterval(callback, delay) : setTimeout(callback, delay);
    this.metrics.timers++;
    return this.own(() => options.interval === true ? clearInterval(id) : clearTimeout(id), { label: options.label || 'timer' });
  }

  activate() {
    if (this.state === 'disposed' || this.state === 'disposing') throw new UniversalViewHydrationError('Cannot activate a disposed hydration scope.', { code: 'UNIVERSAL_VIEW_SCOPE_DISPOSED', descriptorId: this.descriptor?.id });
    this.state = 'active';
    this.paused = false;
    emit(this.root, 'rawnode:view:scope:active', { scope: this.snapshot() });
    return this;
  }

  pause() {
    if (this.state === 'disposed') return this;
    this.paused = true;
    this.state = 'paused';
    emit(this.root, 'rawnode:view:scope:paused', { id: this.id, descriptorId: this.descriptor?.id || null });
    return this;
  }

  resume() {
    if (this.state === 'disposed') return this;
    this.paused = false;
    this.state = 'active';
    emit(this.root, 'rawnode:view:scope:resumed', { id: this.id, descriptorId: this.descriptor?.id || null });
    return this;
  }

  updateContext(values = {}) {
    for (const [key, value] of Object.entries(values || {})) this.context[key] = value;
    emit(this.root, 'rawnode:view:scope:context', { id: this.id, keys: Object.keys(values || {}) });
    return this;
  }

  snapshot() {
    return deepFreeze({
      id: this.id,
      descriptorId: this.descriptor?.id || null,
      state: this.state,
      paused: this.paused,
      aborted: this.signal.aborted,
      disposables: this.disposables.length,
      children: this.children.size,
      errors: this.errors.map((error) => ({ code: error?.code || null, message: error?.message || String(error) })),
      metrics: { ...this.metrics },
    });
  }

  async dispose(options = {}) {
    if (this.state === 'disposed') return this.snapshot();
    if (this.state === 'disposing') return this._disposePromise;
    this.state = 'disposing';
    this.controller.abort(options.reason || Object.assign(new Error('Hydration scope disposed.'), { code: 'UNIVERSAL_VIEW_SCOPE_DISPOSED' }));
    this._disposePromise = (async () => {
      for (const child of [...this.children].reverse()) {
        try { await child.dispose(options); }
        catch (error) { this.errors.push(error); }
      }
      this.children.clear();
      for (const entry of this.disposables.splice(0).reverse()) {
        try {
          const result = entry.dispose();
          if (result && typeof result.then === 'function') await timeoutPromise(result, options.timeoutMs || 5_000, { code: 'UNIVERSAL_VIEW_SCOPE_DISPOSE_TIMEOUT' });
          this.metrics.disposed++;
        } catch (error) { this.errors.push(error); }
      }
      this.parent?.children?.delete?.(this);
      this.state = 'disposed';
      emit(this.root, 'rawnode:view:scope:disposed', { scope: this.snapshot() });
      return this.snapshot();
    })();
    return await this._disposePromise;
  }

  async [Symbol.asyncDispose]() { await this.dispose(); }
}

export default HydrationScope;
