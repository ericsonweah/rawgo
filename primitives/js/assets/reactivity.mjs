// rawgo-js: Fine-Grained Reactive State, Computed Values, Effects, Batching & Scopes
// Zero third-party dependencies. Zero import side effects.

export const SIGNAL_BRAND = Symbol.for('rawgo.js.signal');

export class CircularDependencyError extends Error {
  constructor(message = 'Circular dependency detected in computed/effect graph') {
    super(message);
    this.name = 'CircularDependencyError';
  }
}

let currentObserver = null;
let currentScope = null;
let batchDepth = 0;
const pendingEffects = new Set();
const computingStack = new Set();

/**
 * Checks whether a value is a RawGo signal or computed signal.
 * @param {unknown} value
 * @returns {boolean}
 */
export function isSignal(value) {
  return Boolean(value && typeof value === 'object' && value[SIGNAL_BRAND] === true);
}

function flushPendingEffects() {
  if (batchDepth > 0) {
    return;
  }
  let iterations = 0;
  while (pendingEffects.size > 0) {
    iterations += 1;
    if (iterations > 1000) {
      pendingEffects.clear();
      throw new CircularDependencyError('Maximum reactive effect flush depth (1000) exceeded');
    }
    const queue = Array.from(pendingEffects);
    pendingEffects.clear();
    for (const eff of queue) {
      if (!eff.disposed) {
        eff.run();
      }
    }
  }
}

/**
 * Coalesces multiple signal writes so effects run once when the outermost batch completes.
 * @template T
 * @param {() => T} fn
 * @returns {T}
 */
export function batch(fn) {
  batchDepth += 1;
  try {
    return fn();
  } finally {
    batchDepth -= 1;
    if (batchDepth === 0) {
      flushPendingEffects();
    }
  }
}

/**
 * Runs a function without tracking any signal reads inside it.
 * @template T
 * @param {() => T} fn
 * @returns {T}
 */
export function untracked(fn) {
  const prev = currentObserver;
  currentObserver = null;
  try {
    return fn();
  } finally {
    currentObserver = prev;
  }
}

/**
 * Creates a reactive signal with deterministic equality checking and subscriber cleanup.
 * @template T
 * @param {T} initialValue
 * @param {object} [options]
 * @param {(a: T, b: T) => boolean} [options.equals]
 * @param {object} [options.diagnostics]
 */
export function signal(initialValue, options = {}) {
  let currentValue = initialValue;
  const equals = typeof options.equals === 'function' ? options.equals : Object.is;
  const diagnostics = options.diagnostics || null;
  const observers = new Set();
  const manualSubscribers = new Set();

  const node = {
    [SIGNAL_BRAND]: true,
    get value() {
      if (currentObserver && !currentObserver.disposed) {
        observers.add(currentObserver);
        currentObserver.dependencies.add(observers);
      }
      return currentValue;
    },
    set value(nextValue) {
      if (equals(currentValue, nextValue)) {
        return;
      }
      currentValue = nextValue;
      if (diagnostics && typeof diagnostics.increment === 'function') {
        diagnostics.increment('signalUpdates', 1);
      }
      const currentObs = Array.from(observers);
      batch(() => {
        for (const obs of currentObs) {
          if (!obs.disposed) {
            obs.notify();
          }
        }
        for (const sub of Array.from(manualSubscribers)) {
          try {
            sub(currentValue);
          } catch (_) {
            // Isolate subscriber errors.
          }
        }
      });
    },
    peek() {
      return currentValue;
    },
    update(updater) {
      node.value = updater(currentValue);
      return currentValue;
    },
    subscribe(fn) {
      if (typeof fn !== 'function') {
        return () => {};
      }
      manualSubscribers.add(fn);
      return () => {
        manualSubscribers.delete(fn);
      };
    },
  };

  return node;
}

function cleanupObserverDependencies(observer) {
  for (const depSet of observer.dependencies) {
    depSet.delete(observer);
  }
  observer.dependencies.clear();
}

/**
 * Creates a derived reactive value that recomputes lazily and notifies dependents on change.
 * @template T
 * @param {() => T} computeFn
 * @param {object} [options]
 * @param {(a: T, b: T) => boolean} [options.equals]
 */
export function computed(computeFn, options = {}) {
  if (typeof computeFn !== 'function') {
    throw new TypeError('computed() requires a function');
  }
  const equals = typeof options.equals === 'function' ? options.equals : Object.is;
  let cachedValue;
  let dirty = true;
  let hasValue = false;
  let disposed = false;

  const downstreamObservers = new Set();
  const manualSubscribers = new Set();

  const observer = {
    disposed: false,
    dependencies: new Set(),
    notify() {
      if (disposed) {
        return;
      }
      if (!dirty) {
        dirty = true;
        for (const obs of Array.from(downstreamObservers)) {
          if (!obs.disposed) {
            obs.notify();
          }
        }
        if (manualSubscribers.size > 0) {
          pendingEffects.add({
            disposed: false,
            run() {
              const val = node.value;
              for (const sub of Array.from(manualSubscribers)) {
                sub(val);
              }
            },
          });
        }
      }
    },
    run() {
      return recompute();
    },
  };

  function recompute() {
    if (computingStack.has(observer)) {
      throw new CircularDependencyError('Cycle detected while evaluating computed signal');
    }
    cleanupObserverDependencies(observer);
    computingStack.add(observer);
    const prevObserver = currentObserver;
    currentObserver = observer;
    try {
      const nextVal = computeFn();
      if (!hasValue || !equals(cachedValue, nextVal)) {
        cachedValue = nextVal;
        hasValue = true;
      }
      dirty = false;
      return cachedValue;
    } finally {
      currentObserver = prevObserver;
      computingStack.delete(observer);
    }
  }

  const node = {
    [SIGNAL_BRAND]: true,
    get value() {
      if (!disposed && dirty) {
        recompute();
      }
      if (currentObserver && !currentObserver.disposed) {
        downstreamObservers.add(currentObserver);
        currentObserver.dependencies.add(downstreamObservers);
      }
      return cachedValue;
    },
    peek() {
      if (!disposed && dirty) {
        return untracked(() => recompute());
      }
      return cachedValue;
    },
    subscribe(fn) {
      if (typeof fn !== 'function') {
        return () => {};
      }
      manualSubscribers.add(fn);
      return () => {
        manualSubscribers.delete(fn);
      };
    },
    dispose() {
      if (disposed) {
        return;
      }
      disposed = true;
      observer.disposed = true;
      cleanupObserverDependencies(observer);
      downstreamObservers.clear();
      manualSubscribers.clear();
    },
  };

  if (currentScope) {
    currentScope.onCleanup(() => node.dispose());
  }

  return node;
}

/**
 * Registers a reactive side effect that automatically tracks read signals and cleans up on re-run/disposal.
 * @param {(onCleanup: (fn: () => void) => void) => (void | (() => void))} effectFn
 * @param {object} [options]
 * @param {AbortSignal} [options.signal]
 * @param {object} [options.scope]
 * @param {object} [options.diagnostics]
 * @param {(err: unknown) => void} [options.onError]
 * @returns {() => void} Idempotent dispose function
 */
export function effect(effectFn, options = {}) {
  if (typeof effectFn !== 'function') {
    throw new TypeError('effect() requires a function');
  }
  const diagnostics = options.diagnostics || null;
  const onError = typeof options.onError === 'function' ? options.onError : null;
  const cleanups = [];

  function registerCleanup(fn) {
    if (typeof fn === 'function') {
      cleanups.push(fn);
    }
  }

  function runCleanups() {
    while (cleanups.length > 0) {
      const fn = cleanups.pop();
      try {
        fn();
      } catch (_) {
        // Ensure all cleanups execute even if one throws.
      }
    }
  }

  const observer = {
    disposed: false,
    dependencies: new Set(),
    notify() {
      if (observer.disposed) {
        return;
      }
      if (batchDepth > 0) {
        pendingEffects.add(observer);
      } else {
        observer.run();
      }
    },
    run() {
      if (observer.disposed) {
        return;
      }
      if (computingStack.has(observer)) {
        throw new CircularDependencyError('Cycle detected inside reactive effect');
      }
      runCleanups();
      cleanupObserverDependencies(observer);
      computingStack.add(observer);
      const prevObserver = currentObserver;
      currentObserver = observer;
      try {
        const ret = effectFn(registerCleanup);
        if (typeof ret === 'function') {
          registerCleanup(ret);
        }
      } catch (err) {
        if (diagnostics && typeof diagnostics.increment === 'function') {
          diagnostics.increment('errorsTotal', 1);
          diagnostics.record('error', { source: 'effect', message: String(err && err.message ? err.message : err) });
        }
        if (onError) {
          onError(err);
        } else {
          throw err;
        }
      } finally {
        currentObserver = prevObserver;
        computingStack.delete(observer);
      }
    },
  };

  let countedActive = false;
  if (diagnostics && typeof diagnostics.increment === 'function') {
    diagnostics.increment('activeEffects', 1);
    countedActive = true;
  }

  function dispose() {
    if (observer.disposed) {
      return;
    }
    observer.disposed = true;
    pendingEffects.delete(observer);
    runCleanups();
    cleanupObserverDependencies(observer);
    if (countedActive && diagnostics && typeof diagnostics.increment === 'function') {
      diagnostics.increment('activeEffects', -1);
      countedActive = false;
    }
  }

  const targetScope = options.scope || currentScope;
  if (targetScope && typeof targetScope.onCleanup === 'function') {
    targetScope.onCleanup(dispose);
  }

  if (options.signal && typeof options.signal.addEventListener === 'function') {
    if (options.signal.aborted) {
      dispose();
      return dispose;
    }
    const onAbort = () => dispose();
    options.signal.addEventListener('abort', onAbort, { once: true });
    registerCleanup(() => options.signal.removeEventListener('abort', onAbort));
  }

  observer.run();
  return dispose;
}

/**
 * Creates a disposable ownership scope for effects, computed signals, listeners, and timers.
 * @param {object} [parentScope]
 */
export function createScope(parentScope = currentScope) {
  let disposed = false;
  const cleanups = [];

  const scope = {
    get disposed() {
      return disposed;
    },
    onCleanup(fn) {
      if (typeof fn !== 'function') {
        return;
      }
      if (disposed) {
        try {
          fn();
        } catch (_) {}
        return;
      }
      cleanups.push(fn);
    },
    run(fn) {
      if (disposed) {
        throw new Error('Cannot run inside a disposed scope');
      }
      const prev = currentScope;
      currentScope = scope;
      try {
        return fn();
      } finally {
        currentScope = prev;
      }
    },
    dispose() {
      if (disposed) {
        return;
      }
      disposed = true;
      while (cleanups.length > 0) {
        const fn = cleanups.pop();
        try {
          fn();
        } catch (_) {}
      }
    },
  };

  if (parentScope && typeof parentScope.onCleanup === 'function') {
    parentScope.onCleanup(() => scope.dispose());
  }

  return scope;
}
