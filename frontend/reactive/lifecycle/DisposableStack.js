
'use strict';

import { once } from '../internal/utils.js';

function disposerOf(value) {
  if (typeof value === 'function') return value;
  if (!value) return null;
  if (typeof value[Symbol.asyncDispose] === 'function') return () => value[Symbol.asyncDispose]();
  if (typeof value[Symbol.dispose] === 'function') return () => value[Symbol.dispose]();
  for (const name of ['dispose', 'close', 'destroy', 'abort', 'unsubscribe', 'unmount']) {
    if (typeof value[name] === 'function') return () => value[name]();
  }
  return null;
}

export class DisposableStack {
  constructor() { this.disposed = false; this.stack = []; this._disposePromise = null; }

  use(value) {
    if (value == null) return value;
    const disposer = disposerOf(value);
    if (!disposer) throw new TypeError('Resource does not expose a disposal method.');
    this.defer(disposer);
    return value;
  }

  adopt(value, onDispose) {
    if (typeof onDispose !== 'function') throw new TypeError('onDispose must be a function');
    this.defer(() => onDispose(value));
    return value;
  }

  defer(disposer) {
    if (typeof disposer !== 'function') throw new TypeError('disposer must be a function');
    const safe = once(disposer);
    if (this.disposed) throw new ReferenceError('DisposableStack is already disposed.');
    this.stack.push(safe);
    return safe;
  }

  move() {
    if (this.disposed) throw new ReferenceError('DisposableStack is already disposed.');
    const next = new DisposableStack();
    next.stack = this.stack;
    this.stack = [];
    this.disposed = true;
    return next;
  }

  dispose() {
    if (this._disposePromise) return this._disposePromise;
    if (this.disposed) return Promise.resolve();
    this.disposed = true;
    this._disposePromise = Promise.resolve().then(async () => {
      const errors = [];
      for (let index = this.stack.length - 1; index >= 0; index--) {
        try { await this.stack[index](); } catch (error) { errors.push(error); }
      }
      this.stack.length = 0;
      if (errors.length === 1) throw errors[0];
      if (errors.length > 1) throw new AggregateError(errors, 'One or more resources failed to dispose.');
    });
    return this._disposePromise;
  }

  [Symbol.dispose]() { void this.dispose(); }
  async [Symbol.asyncDispose]() { await this.dispose(); }
}

export default DisposableStack;
