
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { composeAbortSignals, createId, once, throwIfAborted } from '../internal/utils.js';
import { DisposableStack } from './DisposableStack.js';
import { AbortScope } from './AbortScope.js';

function disposeImmediately(resource) {
  try {
    if (typeof resource === 'function') return resource();
    if (typeof resource?.[Symbol.dispose] === 'function') return resource[Symbol.dispose]();
    if (typeof resource?.[Symbol.asyncDispose] === 'function') return Promise.resolve(resource[Symbol.asyncDispose]()).catch(() => {});
    if (typeof resource?.dispose === 'function') return Promise.resolve(resource.dispose()).catch(() => {});
    if (typeof resource?.stop === 'function') return Promise.resolve(resource.stop()).catch(() => {});
    if (typeof resource?.close === 'function') return Promise.resolve(resource.close()).catch(() => {});
    if (typeof resource?.destroy === 'function') return Promise.resolve(resource.destroy()).catch(() => {});
    if (typeof resource?.disconnect === 'function') return Promise.resolve(resource.disconnect()).catch(() => {});
    if (typeof resource?.unsubscribe === 'function') return Promise.resolve(resource.unsubscribe()).catch(() => {});
  } catch {}
}

export class RuntimeScope extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 200, errorHandler: options.errorHandler });
    this.id = options.id || createId(options.type || 'scope');
    this.type = options.type || 'scope';
    this.name = options.name || this.id;
    this.parent = options.parent || null;
    this.runtime = options.runtime || this.parent?.runtime || null;
    this.createdAt = Date.now();
    this.state = 'active';
    this._closePromise = null;
    this.children = new Set();
    this.resources = new Map();
    this.disposables = new DisposableStack();
    this.abortScope = new AbortScope({ parentSignal: options.signal || this.parent?.signal, timeoutMs: options.timeoutMs || 0 });
    this.signal = this.abortScope.signal;
    if (this.parent) this.parent.children.add(this);
    this.disposables.defer(() => this.abortScope.close());
    this.disposables.defer(() => this.parent?.children.delete(this));
  }

  child(type, options = {}) {
    if (this.state !== 'active') throw new Error(`Cannot create child scope from ${this.state} scope.`);
    return new RuntimeScope({ ...options, type, parent: this, runtime: this.runtime });
  }

  own(resource, metadata = {}) {
    if (this.state !== 'active') {
      disposeImmediately(resource);
      throw new Error(`Cannot own resources in a ${this.state} scope.`);
    }
    if (resource == null) return resource;
    const key = metadata.id || createId(metadata.type || 'resource');
    this.resources.set(key, { type: metadata.type || resource?.constructor?.name || typeof resource, createdAt: Date.now(), metadata });
    const dispose = this.disposables.use(resource);
    this.disposables.defer(() => this.resources.delete(key));
    return dispose;
  }

  defer(fn, metadata = {}) {
    if (this.state !== 'active') throw new Error(`Cannot register cleanup in a ${this.state} scope.`);
    if (typeof fn !== 'function') throw new TypeError('Scope cleanup must be a function.');
    const key = metadata.id || createId(metadata.type || 'cleanup');
    const wrapped = once(async () => { try { return await fn(); } finally { this.resources.delete(key); } });
    this.resources.set(key, { type: metadata.type || 'cleanup', createdAt: Date.now(), metadata });
    this.disposables.defer(wrapped);
    return wrapped;
  }

  event(target, type, listener, options = undefined) {
    if (this.state !== 'active') throw new Error(`Cannot add listeners to a ${this.state} scope.`);
    target?.addEventListener?.(type, listener, options);
    this.defer(() => target?.removeEventListener?.(type, listener, options), { type: 'event-listener', event: type });
    return listener;
  }

  timer(fn, delay, options = {}) {
    if (this.state !== 'active') throw new Error(`Cannot start timers in a ${this.state} scope.`);
    const repeat = options.repeat === true;
    const timer = repeat ? setInterval(fn, delay) : setTimeout(fn, delay);
    if (options.unref) timer.unref?.();
    this.defer(() => repeat ? clearInterval(timer) : clearTimeout(timer), { type: repeat ? 'interval' : 'timeout' });
    return timer;
  }

  animationFrame(fn) {
    if (this.state !== 'active') throw new Error(`Cannot request a frame in a ${this.state} scope.`);
    const id = typeof requestAnimationFrame === 'function' ? requestAnimationFrame(fn) : setTimeout(() => fn(Date.now()), 0);
    this.defer(() => typeof cancelAnimationFrame === 'function' ? cancelAnimationFrame(id) : clearTimeout(id), { type: 'animation-frame' });
    return id;
  }

  observer(observer, target = null, options = undefined) {
    if (this.state !== 'active') {
      try { observer?.disconnect?.(); } catch {}
      throw new Error(`Cannot add observers to a ${this.state} scope.`);
    }
    if (target && typeof observer.observe === 'function') observer.observe(target, options);
    this.defer(() => observer.disconnect?.(), { type: 'observer' });
    return observer;
  }

  effect(stop) {
    if (this.state !== 'active') {
      disposeImmediately(stop);
      throw new Error(`Cannot register cleanup in a ${this.state} scope.`);
    }
    this.defer(typeof stop === 'function' ? stop : () => disposeImmediately(stop), { type: 'effect' });
    return stop;
  }

  async fetch(input, init = {}) {
    throwIfAborted(this.signal);
    if (this.state !== 'active') throw new Error(`Cannot fetch from a ${this.state} scope.`);
    const controller = new AbortController();
    const composed = composeAbortSignals([this.signal, init.signal, controller.signal]);
    this.defer(() => { controller.abort(); composed.dispose(); }, { type: 'fetch' });
    return fetch(input, { ...init, signal: composed.signal });
  }

  snapshot() {
    const counts = {};
    for (const resource of this.resources.values()) counts[resource.type] = (counts[resource.type] || 0) + 1;
    return { id: this.id, type: this.type, name: this.name, state: this.state, ageMs: Date.now() - this.createdAt, children: this.children.size, resources: counts };
  }

  close(reason = undefined) {
    if (this._closePromise) return this._closePromise;
    this.state = 'closing';
    // Abort listeners can synchronously call close again. Publish the shared
    // cleanup outcome before dispatching cancellation to avoid a second pass.
    this._closePromise = Promise.resolve().then(async () => {
      const errors = [];
      for (const child of [...this.children]) {
        try { await child.close(reason); } catch (error) { errors.push(error); }
      }
      try { await this.disposables.dispose(); } catch (error) { errors.push(error); }
      this.state = 'closed';
      this.emit('closed', this);
      super.close();
      if (errors.length === 1) throw errors[0];
      if (errors.length > 1) throw new AggregateError(errors, `Scope ${this.id} failed to close cleanly.`);
    });
    this.abortScope.abort(reason);
    return this._closePromise;
  }

  async [Symbol.asyncDispose]() { await this.close(); }
}

export default RuntimeScope;
