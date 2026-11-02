
"use strict";

// resources/assets/js/reactive/libs/reactivity.js
/**
 * RawNode-Reactive
 * ----------------
 *  * The "Fine-Grained" Engine.
 *  * Now supports Lifecycle Hooks (onCleanup, onMount).
 */
// Zero-dep, fine-grained reactivity with a cooperative, priority-aware scheduler.
// Build-free: ESM exports below; IIFE/UMD wrapper follows at end.
// Updated regions are marked "UPDATED".


const _GLOBAL_SIGNAL_REGISTRY = new Map();
// ───────────────────────────────────────────────────────────────────────────────
// Small env shims
// ───────────────────────────────────────────────────────────────────────────────
const _g = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : typeof global !== "undefined" ? global : {};
const _raf = typeof _g.requestAnimationFrame === "function" ? _g.requestAnimationFrame.bind(_g) : (fn) => setTimeout(fn, 0);
const _ric = typeof _g.requestIdleCallback === "function" ? _g.requestIdleCallback.bind(_g) : null;
const _now = typeof _g.performance !== "undefined" && _g.performance && typeof _g.performance.now === "function" ? () => _g.performance.now() : () => Date.now();

const qMicro =
    typeof queueMicrotask === "function"
        ? queueMicrotask
        : (fn) =>
              Promise.resolve()
                  .then(fn)
                  .catch(() => {});


// ───────────────────────────────────────────────────────────────────────────────
// Dev flag (zero-build friendly)
// - Override explicitly with: globalThis.__RAWNODE_DEV__ = true|false
// - Node: respects process.env.NODE_ENV
// - Browser: treats localhost as dev by default
// ───────────────────────────────────────────────────────────────────────────────
const __DEV__ = (() => {
    // explicit global opt-in/out
    try {
        if (typeof _g !== "undefined" && _g && typeof _g.__RAWNODE_DEV__ !== "undefined") {
            return !!_g.__RAWNODE_DEV__;
        }
    } catch {}

    // Node (or bundlers that polyfill process.env)
    try {
        if (typeof process !== "undefined" && process && process.env && typeof process.env.NODE_ENV === "string") {
            return process.env.NODE_ENV !== "production";
        }
    } catch {}

    // Browser heuristic: localhost is dev; everything else defaults to false
    try {
        if (typeof location !== "undefined" && location && typeof location.hostname === "string") {
            const h = location.hostname;
            if (h === "localhost" || h === "127.0.0.1" || h === "[::1]") return true;
        }
    } catch {}

    return false;
})();

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Plugin bus
// ───────────────────────────────────────────────────────────────────────────────
const _plugins = new Set();
function _call(hook, payload, ...extra) {
    _plugins.forEach((p) => {
        try {
            if (typeof p[hook] === "function") p[hook](payload, ...extra);
        } catch (e) {
            // plugin errors must never break the runtime
            // allow plugin to report via its own onError if any
            try {
                if (typeof p.onError === "function") p.onError(e, { hook, payload });
            } catch {}
        }
    });
}
export function install(plugin) {
    if (!plugin) return () => {};

    // Accept plain object plugins directly (no factory wrapper)
    if (typeof plugin === "object") {
        _plugins.add(plugin);
        return () => {
            _plugins.delete(plugin);
        };
    }

    if (typeof plugin !== "function") return () => {};

    const api = Object.freeze({
        onSignalCreate: null,
        onSignalSet: null,
        onEffectSchedule: null,
        onEffectRun: null,
        onEffectDispose: null,
        onComputeStart: null,
        onComputeEnd: null,
        onError: null,
        onIdle: null,
    });

    let added = null;
    try {
        const ret = plugin(api) || null;
        added = ret && typeof ret === "object" ? ret : api;
        _plugins.add(added);
    } catch (e) {
        /* swallow */
    }

    return () => {
        if (added) _plugins.delete(added);
    };
}


// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Priorities & scheduler
// ───────────────────────────────────────────────────────────────────────────────
const P_HIGH = 0,
    P_NORMAL = 1,
    P_LOW = 2;

/** Tunables (kept small for tiny footprint; adapt at runtime if needed). */
const SCHED = {
    sliceBudgetMs: 7, // target time per slice (normal/low)
    maxRunsPerSlice: 250, // back-pressure guard
    agingMs: 40, // bump priority if task waited too long
};

let _laneQueues = [new Set(), new Set(), new Set()]; // high/normal/low
let _flushScheduled = false;
let _flushing = false;
let _lastIdleAt = 0;
let _pendingIdleNotify = false;

// nextTick() queue (Vue-like): resolve after the scheduler reaches idle
const _nextTickQ = [];
function _drainNextTicks() {
    if (_nextTickQ.length === 0) return;
    const q = _nextTickQ.splice(0, _nextTickQ.length);
    for (let i = 0; i < q.length; i++) {
        try {
            q[i]();
        } catch (e) {
            handleError(e, { phase: "nextTick" });
        }
    }
}


function scheduleTask(task, prio) {
    const lane = prio === "high" ? P_HIGH : prio === "low" ? P_LOW : P_NORMAL;
    const q = _laneQueues[lane];
    if (q.has(task) === false) {
        for (let i = 0; i < _laneQueues.length; i++) {
            if (i !== lane && _laneQueues[i].has(task)) {
                if (i < lane) return;
                _laneQueues[i].delete(task);
            }
        }
        task._queuedAt = _now();
        task._lane = lane;
        q.add(task);
        _call("onEffectSchedule", { task, lane });
    }
    if (_flushScheduled === false) {
        _flushScheduled = true;
        qMicro(flushLoop);
    }
}

function runOne(task) {
    // task is an EffectNode runner
    try {
        task();
    } catch (e) {
        handleError(e, { phase: "run", task, onError: task && task._onError });
    }
}

function unscheduleTask(task) {
    for (let lane = 0; lane < _laneQueues.length; lane++) {
        try { _laneQueues[lane].delete(task); } catch {}
    }
}

function moreWork() {
    return _laneQueues[0].size + _laneQueues[1].size + _laneQueues[2].size;
}

function takeFromLane(lane) {
    // Sets preserve insertion order; take first
    const q = _laneQueues[lane];
    const it = q.values().next();
    if (it.done) return null;
    const t = it.value;
    q.delete(t);
    return t;
}

export function flushSync() {
    flushLoop(true);
}

function flushLoop(sync = false) {
    if (_flushing === true) return; // re-entrancy guard
    _flushing = true;
    _flushScheduled = false;

    const taskRuns = new Map();
    const maxTaskRuns = SCHED.maxTaskRunsPerFlush || 100;
    function executeTask(t) {
        if (!t) return;
        const count = (taskRuns.get(t) || 0) + 1;
        taskRuns.set(t, count);
        if (count > maxTaskRuns) {
            const err = new Error("Maximum recursive effect updates exceeded");
            err.code = "REACTIVE_EFFECT_CYCLE";
            handleError(err, { phase: "run", task: t, onError: t._onError });
            return;
        }
        runOne(t);
    }

    try {
        let runs = 0;
        while (moreWork() > 0) {
            const start = _now();

            // 1) Always drain HIGH without budget (but bounded by maxRunsPerSlice to avoid starvation).
            let drainedHigh = 0;
            while (_laneQueues[P_HIGH].size > 0 && drainedHigh < SCHED.maxRunsPerSlice) {
                const t = takeFromLane(P_HIGH);
                if (t) executeTask(t);
                drainedHigh++;
                runs++;
            }
            if (moreWork() === 0) break;

            // 2) NORMAL with time budget
            let deadline = start + SCHED.sliceBudgetMs;
            while (_laneQueues[P_NORMAL].size > 0 && runs < SCHED.maxRunsPerSlice && (sync || _now() < deadline)) {
                const t = takeFromLane(P_NORMAL) || null;
                if (!t) break;
                // aging: promote if waited too long
                if (_now() - (t._queuedAt || 0) > SCHED.agingMs) {
                    // run now (already in hand)
                }
                executeTask(t);
                runs++;
            }
            if (moreWork() === 0) break;

            // 3) LOW only when time remains; else yield
            deadline = start + SCHED.sliceBudgetMs;
            while (_laneQueues[P_LOW].size > 0 && runs < SCHED.maxRunsPerSlice && (sync || _now() < deadline)) {
                const t = takeFromLane(P_LOW) || null;
                if (!t) break;
                executeTask(t);
                runs++;
            }

            // Yield to frame/idle
            if (moreWork() > 0) {
                if (sync && runs < SCHED.maxRunsPerSlice) continue;
                const isHidden = typeof document !== "undefined" && document && document.visibilityState === "hidden";
                if (isHidden) {
                    setTimeout(() => {
                        qMicro(flushLoop);
                    }, 0);
                } else if (_ric) {
                    _ric(
                        () => {
                            qMicro(flushLoop);
                        },
                        { timeout: 16 }
                    );
                } else {
                    _raf(() => {
                        qMicro(flushLoop);
                    });
                }
                return; // exit this slice
            }
        }
    } finally {
        _flushing = false;
        // When empty, inform plugins once per idle period
        if (moreWork() === 0) {
            const now = _now();
            if (_pendingIdleNotify === false || now - _lastIdleAt > 8) {
                _lastIdleAt = now;
                _pendingIdleNotify = true;
               qMicro(() => {
    _pendingIdleNotify = false;
    _call("onIdle", { at: Date.now() });
    _drainNextTicks();
});

            }
        }
    }
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Graph nodes & tracking
// ───────────────────────────────────────────────────────────────────────────────
let CURRENT = null; // current consumer (EffectNode | ComputedNode)
const STACK = []; // consumer stack
let TRACKING = true; // for untrack/peek
let BATCH = 0; // batch depth
let TRANSITIONS = 0; // transition depth (low lane routing)



// Nodes touched during a batch (effects + computed dependents)
const _BATCH_QUEUE = new Set();

// Vue-like Effect Scopes: group disposers for a whole component/route subtree.
let CURRENT_SCOPE = null;
const SCOPE_STACK = [];

export function effectScope(detached = false) {
    const parent = detached === true ? null : CURRENT_SCOPE;

    const scope = {
        active: true,
        _disposables: [],
        _cleanups: [],
        run(fn) {
            if (scope.active !== true) return;
            const prev = CURRENT_SCOPE;
            CURRENT_SCOPE = scope;
            SCOPE_STACK.push(scope);
            try {
                return typeof fn === "function" ? fn() : undefined;
            } finally {
                SCOPE_STACK.pop();
                CURRENT_SCOPE = prev;
            }
        },
        stop() {
            if (scope.active !== true) return;
            scope.active = false;

            // Stop effects/computeds/watchers (reverse order like Vue)
            for (let i = scope._disposables.length - 1; i >= 0; i--) {
                try {
                    scope._disposables[i]();
                } catch {}
            }
            scope._disposables.length = 0;

            // Then scope-level cleanups
            for (let i = scope._cleanups.length - 1; i >= 0; i--) {
                try {
                    scope._cleanups[i]();
                } catch {}
            }
            scope._cleanups.length = 0;
        },
        _record(dispose) {
            if (scope.active !== true) return;
            if (typeof dispose === "function") scope._disposables.push(dispose);
        },
    };

    // Parent owns child unless detached
    if (parent && parent.active === true) parent._record(() => scope.stop());

    return scope;
}

export function onScopeDispose(fn) {
    if (!CURRENT_SCOPE || CURRENT_SCOPE.active !== true) return;
    if (typeof fn !== "function") return;
    CURRENT_SCOPE._cleanups.push(fn);
}


// Dev graph (weak to keep memory safe)
const ALL_SIGNALS = new WeakSet();
const ALL_COMPUTEDS = new WeakSet();
const ALL_EFFECTS = new WeakSet();

function pushConsumer(node) {
    STACK.push(node);
    CURRENT = node;
}
function popConsumer() {
    STACK.pop();
    CURRENT = STACK.length ? STACK[STACK.length - 1] : null;
}

function defaultEquals(a, b) {
    return a === b;
}

// Shared error funnel
function handleError(err, info) {
    try {
        _call("onError", err, info || {});
    } catch {}
    if (info && typeof info.onError === "function") {
        try {
            info.onError(err);
            return;
        } catch {}
    }
    // last resort: console
    try {
        console.error("[rawnode-reactive] error", err);
    } catch {}
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: signal()
// ───────────────────────────────────────────────────────────────────────────────
export function signal(initial, opts) {
    const eq = opts && typeof opts.equals === "function" ? opts.equals : defaultEquals;
    const node = {
        kind: "signal",
        name: (opts && opts.name) || undefined,
        value: initial,
        subs: new Set(), // Set<EffectNode|ComputedNode>
        equals: eq,
    };
    ALL_SIGNALS.add(node);

    if (opts && opts.registry !== false && opts.name && typeof opts.name === "string") {
        _GLOBAL_SIGNAL_REGISTRY.set(opts.name, read);
    }

    function read() {
        if (TRACKING === true && CURRENT !== null) {
            // link current consumer to this signal
            node.subs.add(CURRENT);
            //CURRENT._deps.add(node.subs);
            (CURRENT._deps ? CURRENT._deps : CURRENT._sources).add(node.subs);
        }
        return node.value;
    }
    read.set = function set(next) {
        const n = typeof next === "function" ? next(node.value) : next;
        if (node.equals(n, node.value) === true) return;
        node.value = n;
        _call("onSignalSet", { node, next: n });

        invalidateSubscribers(node.subs);
    };


    // Vue-like ergonomics (without breaking the existing callable signal() contract)
    try {
        Object.defineProperty(read, "_node", { value: node });
        Object.defineProperty(read, "__v_isRef", { value: true });
        Object.defineProperty(read, "__rn_isRef", { value: true });
        Object.defineProperty(read, "value", {
            get() {
                return read();
            },
            set(v) {
                read.set(v);
            },
        });
    } catch {}

    // Force-notify (useful for mutable objects + "triggerRef" flows)
    read.trigger = function trigger() {
        _call("onSignalSet", { node, next: node.value, forced: true });

        invalidateSubscribers(node.subs);
    };


    _call("onSignalCreate", { node });
    return read;
}

// Invalidate the complete derived graph before running any synchronous effect.
// Snapshot subscriber sets because an effect can unsubscribe/re-subscribe while
// running; iterating a live Set would revisit that effect indefinitely.
function invalidateSubscribers(subscribers) {
    const visited = new Set();
    const effects = new Set();
    const pending = [...subscribers];
    while (pending.length) {
        const node = pending.pop();
        if (!node || visited.has(node) || node._active === false || node._stopped === true) continue;
        visited.add(node);
        if (node._isComputed === true) {
            const hadValue = node._hasValue === true;
            const prevValue = node._value;
            node._dirty = true;
            if (hadValue && typeof node._equals === "function" && node._subs.size > 0 && typeof node._evaluate === "function") {
                try {
                    node._evaluate();
                    if (node._equals(prevValue, node._value)) continue;
                } catch {}
            }
            pending.push(...node._subs);
        } else if (node._running !== true || node._allowSelfSchedule === true) {
            node._needsSchedule = true;
            effects.add(node);
        }
    }
    for (const node of effects) scheduleNodeIfNeeded(node);
}

function scheduleNodeIfNeeded(node) {
    if (!node || node._active === false || node._stopped === true) return;
    if (node._isComputed === true) {
        node._dirty = true;
        invalidateSubscribers(node._subs);
    } else {
        if (BATCH > 0) { _BATCH_QUEUE.add(node); return; }
        if (node._scheduled !== true && node._needsSchedule === true) {
            node._needsSchedule = false;
            if (node._sync === true) node._runner();
            else {
                node._scheduled = true;
                const pr = node._priority || "normal";
                scheduleTask(node._runner, pr);
            }
        }
    }
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: effect()
// ───────────────────────────────────────────────────────────────────────────────
export function effect(fn, deps, opts) {
    if (!Array.isArray(deps) && deps && typeof deps === "object" && opts === undefined) {
        opts = deps;
        deps = opts.deps;
    }
    const node = {
        kind: "effect",
        name: (opts && opts.name) || undefined,
        _deps: new Set(), // Set<Set<Consumer>>
        _cleanup: null,
        _scheduled: false,
        _needsSchedule: false,
        _priority: (opts && opts.priority) || (TRANSITIONS > 0 ? "low" : "normal"),
        _sync: !!(opts && opts.sync === true),
        _immediate: !!(opts && opts.immediate === true),
        _allowSelfSchedule: !!(opts && opts.allowSelfSchedule === true),
        _runner: run,
        _active: true,
        _running: false,
        _disposed: false,
    };
    run._onError = opts && opts.onError;
    ALL_EFFECTS.add(node);

    function cleanup() {
        const c = node._cleanup;
        if (c) {
            node._cleanup = null;
            try {
                c();
            } catch {}
        }
    }
    function unsubscribe() {
        node._deps.forEach((depSet) => {
            try {
                depSet.delete(node);
            } catch {}
        });
        node._deps.clear();
    }

    function run() {
        node._scheduled = false;
        if (node._active !== true || node._running === true) return;
        node._running = true;
        cleanup();
        unsubscribe();
        pushConsumer(node);
        try {
        // UPDATED: profiler tap – tells plugins an effect is about to run
        _call("onEffectRun", { node });
            if (Array.isArray(deps)) {
                for (const dependency of deps) if (typeof dependency === "function") dependency();
            }
            const ret = typeof fn === "function" ? fn() : undefined;
            if (typeof ret === "function") onCleanup(ret);
        } catch (e) {
            handleError(e, { phase: "effect", onError: opts && opts.onError });
        } finally {
            popConsumer();
            node._running = false;
            if (node._active !== true) { cleanup(); unsubscribe(); }
        }
    }

    if (Array.isArray(deps) && deps.length > 0) {
        // static deps: subscribe once
        deps.forEach((d) => {
            if (typeof d === "function" && d.set == null) {
                // computed-like getter: read once to register
                pushConsumer(node);
                try {
                    d();
                } finally {
                    popConsumer();
                }
            } else if (typeof d === "function" && d.set) {
                // signal: reading registers
                pushConsumer(node);
                try {
                    d();
                } finally {
                    popConsumer();
                }
            }
        });
    }

    if (node._sync === true || node._immediate === true) {
        // immediate run (synchronous)
        run();
    } else {
        node._scheduled = true;
        scheduleTask(node._runner, node._priority);
    }

   const dispose = function dispose() {
        if (node._disposed === true) return;
        node._disposed = true;
        node._active = false;
        node._needsSchedule = false;
        node._scheduled = false;
        unscheduleTask(node._runner);
        try {
            cleanup();
            unsubscribe();
            ALL_EFFECTS.delete(node);
            _call("onEffectDispose", { node });
        } catch {}
    };

    // Expose internals (non-enumerable) for devtools/scopes without changing the runtime contract.
    try {
        Object.defineProperty(dispose, "_node", { value: node });
    } catch {}

    // Auto-register to the current effect scope (Vue-like)
    if (CURRENT_SCOPE && CURRENT_SCOPE.active === true) {
        CURRENT_SCOPE._record(dispose);
    }

    return dispose;

}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: computed()
// ───────────────────────────────────────────────────────────────────────────────
export function computed(getter, deps, opts) {
    // Vue-style signature support:
    //   computed(() => ...)
    //   computed({ get(){...}, set(v){...} })
    if (!Array.isArray(deps) && deps && typeof deps === "object" && opts === undefined) {
        opts = deps;
        deps = opts.deps;
    }
    const hasObjectSig = getter && typeof getter === "object";
    const getFn = hasObjectSig ? getter.get : getter;
    const setFn = hasObjectSig ? getter.set : undefined;

    const node = {
        kind: "computed",
        name: (opts && opts.name) || undefined,
        _isComputed: true,
        _dirty: true,
        _evaluating: false,
        _hasValue: false,
        _equals: opts && typeof opts.equals === "function" ? opts.equals : null,
        _value: undefined,
        _sources: new Set(), // Set<Set<Consumer>>
        _subs: new Set(), // dependents (effects or computeds)
        _keepAlive: !!(opts && opts.keepAlive === true),
        _stopped: false,
    };
    ALL_COMPUTEDS.add(node);

    // Alias to match the consumer contract used by signal/computed read() paths:
    // Effects have `_deps`; computeds track sources in `_sources`.
    // The core assumes CURRENT._deps exists; this alias makes it uniform.
    node._deps = node._sources;

    function unsubscribeSources() {
        node._sources.forEach((s) => {
            try {
                s.delete(node);
            } catch {}
        });
        node._sources.clear();
    }

    function stop() {
        if (node._stopped === true) return;
        node._stopped = true;
        unsubscribeSources();
        try {
            node._subs.clear();
        } catch {}
    }

    function evaluate() {
        if (node._stopped === true) return;
        if (node._evaluating === true) {
            const err = new Error("Cyclic computed dependency detected");
            err.code = "REACTIVE_COMPUTED_CYCLE";
            handleError(err, { phase: "compute", onError: opts && opts.onError });
            throw err;
        }
        if (node._dirty !== true) return;
        node._evaluating = true;
        unsubscribeSources();
        // Untracked readers suppress their own subscription, not the computed's
        // source graph. Every evaluation must collect its internal dependencies.
        const previousTracking = TRACKING;
        TRACKING = true;
        pushConsumer(node);
        _call("onComputeStart", { node });
        try {
            if (Array.isArray(deps)) {
                for (const dependency of deps) if (typeof dependency === "function") dependency();
            }
            const nextVal = typeof getFn === "function" ? getFn() : undefined;
            if (node._hasValue && typeof node._equals === "function") {
                try {
                    if (!node._equals(node._value, nextVal)) node._value = nextVal;
                } catch {
                    node._value = nextVal;
                }
            } else {
                node._value = nextVal;
            }
            node._hasValue = true;
            node._dirty = false;
        } catch (e) {
            if (!e || e.code !== "REACTIVE_COMPUTED_CYCLE") {
                handleError(e, { phase: "compute", onError: opts && opts.onError });
            } else {
                throw e;
            }
        } finally {
            node._evaluating = false;
            _call("onComputeEnd", { node });
            popConsumer();
            TRACKING = previousTracking;
        }
    }

    node._evaluate = evaluate;
    function read() {
        if (node._stopped !== true && TRACKING === true && CURRENT !== null) {
            node._subs.add(CURRENT);
            (CURRENT._deps ? CURRENT._deps : CURRENT._sources).add(node._subs);
        }
        if (node._dirty === true || node._evaluating === true) evaluate();
        return node._value;
    }

    // register static deps if provided (helpful for stable graphs)
    if (Array.isArray(deps) && deps.length > 0) {
        pushConsumer(node);
        try {
            deps.forEach((d) => {
                if (typeof d === "function") d();
            });
        } finally {
            popConsumer();
        }
    }

    // When a source signal/computed changes, they schedule this computed as a task.
    // We mark dirty and fanout to subscribers. If unused and not keepAlive, detach from sources to avoid leaks.
    node._runner = function markDirtyAndFanout() {
        if (node._stopped === true) return;
        node._scheduled = false;
        node._dirty = true;
        invalidateSubscribers(node._subs);
    };

    // Writable computed support (Vue-like)
    if (typeof setFn === "function") {
        read.set = function set(v) {
            try {
                setFn(v);
            } catch (e) {
                handleError(e, { phase: "compute:set", onError: opts && opts.onError });
            }
        };
    }

    // Mark so template proxies can safely auto-unwrap computeds without calling arbitrary functions.
    read._isComputed = true;

    // Vue-like ergonomics (computed is a Ref)
    try {
        Object.defineProperty(read, "_node", { value: node });
        Object.defineProperty(read, "__v_isRef", { value: true });
        Object.defineProperty(read, "__rn_isRef", { value: true });
        Object.defineProperty(read, "value", {
            get() {
                return read();
            },
            set: typeof setFn === "function" ? (v) => read.set(v) : undefined,
        });
    } catch {}

    // Manual disposal + scope integration
    read.stop = stop;
    if (CURRENT_SCOPE && CURRENT_SCOPE.active === true) {
        CURRENT_SCOPE._record(stop);
    }

    return read;
}


// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: memo()
// ───────────────────────────────────────────────────────────────────────────────
export function memo(fn, deps) {
    const val = computed(fn, deps);
    return function read() {
        return val();
    };
}


// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: reactive() (Deep Proxy)
// ───────────────────────────────────────────────────────────────────────────────
// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: reactive() (Vue-grade Proxy: cached + iteration aware + readonly/shallow)
// ───────────────────────────────────────────────────────────────────────────────
// Target -> { prim: Map<Key, Signal>, obj: WeakMap<object|function, Signal> }
const PROXY_SIGS = new WeakMap();

const ITERATE_KEY = Symbol("rn.iterate");
// Triggers key-specific readers on Map/Set clear without needing to fanout every key dep.
const CLEAR_KEY = Symbol("rn.clear");

// Vue parity: Map keys() iteration is tracked separately from values()/entries()/forEach() iteration.
const MAP_KEY_ITERATE_KEY = Symbol("rn.mapKeyIterate");



const RAW = Symbol("rn.raw");
const SKIP = Symbol("rn.skip");

const REACTIVE_CACHE = new WeakMap();
const SHALLOW_REACTIVE_CACHE = new WeakMap();
const READONLY_CACHE = new WeakMap();
const SHALLOW_READONLY_CACHE = new WeakMap();

function _getDepStore(target) {
    let store = PROXY_SIGS.get(target);
    if (!store) {
        store = { prim: new Map(), obj: new WeakMap() };
        PROXY_SIGS.set(target, store);
    }
    return store;
}

function getKeySignal(target, key) {
    const store = _getDepStore(target);
    const isObjKey = (typeof key === "object" && key !== null) || typeof key === "function";
    const map = isObjKey ? store.obj : store.prim;

    let s = map.get(key);
    if (!s) {
        s = signal(0); // Version counter
        map.set(key, s);
    }
    return s;
}

function _isObject(v) {
    return typeof v === "object" && v !== null;
}

function _isPlainOrArray(v) {
    const t = Object.prototype.toString.call(v);
    return t === "[object Object]" || t === "[object Array]";
}

// Vue parity helper: refs nested inside arrays/collections are NOT auto-unwrapped.
// (Vue only unwraps refs when nested inside reactive *objects*, and skips array numeric indices.)
function _isIntegerKey(key) {
    if (typeof key === "number") return Number.isInteger(key) && key >= 0;
    if (typeof key !== "string") return false;
    const n = Number(key);
    return Number.isInteger(n) && String(n) === key && n >= 0;
}

// Internal (stricter than isRef()):
// - For functions: trust isRef() (signals/refs/computeds are callable in this engine).
// - For objects: only unwrap if it's a real ref (flagged), not any `{ value: ... }` object.
function _isUnwrappableRef(v) {
    if (!v) return false;
    if (typeof v === "function") return isRef(v);
    if (typeof v === "object") return v.__v_isRef === true || v.__rn_isRef === true;
    return false;
}

function _unrefUnwrappable(v) {
    return typeof v === "function" ? v() : v.value;
}


function _track(target, key) {
    if (TRACKING && CURRENT) getKeySignal(target, key)();
}

function _trigger(target, key, type, alsoIterate, oldLength) {
    batch(() => {
    // per-key
    getKeySignal(target, key).set((v) => v + 1);

    // iteration key for add/delete/clear and certain array ops
    if (alsoIterate === true || type === "add" || type === "delete" || type === "clear") {
        getKeySignal(target, ITERATE_KEY).set((v) => v + 1);
    }
    if (Array.isArray(target) && key === "length") {
        getKeySignal(target, ITERATE_KEY).set((v) => v + 1);
        // Truncation removes indexed properties without invoking deleteProperty.
        const store = PROXY_SIGS.get(target);
        if (store) for (const [index, version] of store.prim) {
            if (_isIntegerKey(index) && Number(index) >= target.length) version.set((v) => v + 1);
        }
    } else if (Array.isArray(target) && _isIntegerKey(key) && Number(key) >= oldLength) {
        // A direct index assignment grows length without invoking its setter.
        getKeySignal(target, "length").set((v) => v + 1);
    }
    });
}


export function markRaw(obj) {
    if (!_isObject(obj)) return obj;
    try {
        Object.defineProperty(obj, SKIP, { value: true });
    } catch {}
    return obj;
}

export function toRaw(v) {
    if (!v) return v;
    const prev = TRACKING;
    TRACKING = false;
    try {
        return v[RAW] || v;
    } finally {
        TRACKING = prev;
    }
}

export function isReactive(v) {
    const prev = TRACKING;
    TRACKING = false;
    try {
        return !!(v && v.__isReactive === true);
    } finally {
        TRACKING = prev;
    }
}
export function isReadonly(v) {
    const prev = TRACKING;
    TRACKING = false;
    try {
        return !!(v && v.__isReadonly === true);
    } finally {
        TRACKING = prev;
    }
}
export function isProxy(v) {
    return isReactive(v) || isReadonly(v);
}

// Vue-like helper
export function isShallow(v) {
    const prev = TRACKING;
    TRACKING = false;
    try {
        // shallow refs
        if (v && (v.__rn_isShallowRef === true || v.__v_isShallow === true)) return true;
        // shallow proxies
        return !!(v && v.__isShallow === true);
    } finally {
        TRACKING = prev;
    }
}

export function isShallowRef(v) {
    return isRef(v) && (v.__rn_isShallowRef === true || v.__v_isShallow === true);
}



// ───────────────────────────────────────────────────────────────────────────────
// Collection (Map/Set) instrumentation (Vue-like semantics, brand-safe)
// ───────────────────────────────────────────────────────────────────────────────

function _isMap(v) {
    return v instanceof Map;
}
function _isSet(v) {
    return v instanceof Set;
}

function _collectionIndex(ro, shallow) {
    return (ro ? 2 : 0) + (shallow ? 1 : 0);
}

function _wrapCollectionValue(v, ro, shallow) {
    if (shallow === true || !_isObject(v)) return v;
    return _createReactive(v, ro, false);
}


// ───────────────────────────────────────────────────────────────────────────────
// Dev-only invariant: warn about Set identity surprises with refs/signals.
// Problem: Sets are identity-based.
//   set.add(ref(1)); set.has(1) === false  (common “why??” for Vue/React folks)
//
// We warn only when:
//  - an operation fails (.has/.delete returns false)
//  - but the Set contains a ref/signal that unwraps to the queried value
//  - (or the inverse: queried a ref, but Set stores the unwrapped value)
// And we warn ONCE per Set instance to avoid noise.
// ───────────────────────────────────────────────────────────────────────────────
const _DEV_WARNED_SET_REF_IDENTITY =
    typeof WeakSet !== "undefined" ? new WeakSet() : new Set();

function _devWarnSetRefIdentity(rawSet, query, op) {
    if (__DEV__ !== true) return;
    if (!rawSet || !_isSet(rawSet)) return;
    if (_DEV_WARNED_SET_REF_IDENTITY.has(rawSet)) return;

    // Avoid accidentally participating in dependency tracking while warning.
    const prevTracking = TRACKING;
    TRACKING = false;

    try {
        const qIsRef = isRef(query);

        // Case A: user calls .has(unref(ref)) but Set stores the ref
        if (qIsRef !== true) {
            let match = false;

            // Only scan when it *might* be the ref/unref identity pitfall.
            // (still cheap enough for dev-only, and only on failed ops)
            for (const v of rawSet) {
                if (!isRef(v)) continue;

                let uv;
                try {
                    uv = unref(v);
                } catch {
                    continue;
                }

                if (Object.is(uv, query)) {
                    match = true;
                    break;
                }
            }

            if (!match) return;

            _DEV_WARNED_SET_REF_IDENTITY.add(rawSet);
            try {
                console.warn(
                    `[rawnode-reactive] Set.${op}() identity mismatch: this Set contains a ref/signal, but you passed its unwrapped value. ` +
                        `Sets use identity, so use Set.${op}(theRef) or store unref(theRef) instead.`
                );
            } catch {}
            return;
        }

        // Case B: user calls .has(ref) but Set stores unwrapped value
        let uq;
        try {
            uq = unref(query);
        } catch {
            return;
        }

        const uqRaw = toRaw(uq);
        const hasUnwrapped = rawSet.has(uqRaw) || (uqRaw !== uq && rawSet.has(uq));
        if (!hasUnwrapped) return;

        _DEV_WARNED_SET_REF_IDENTITY.add(rawSet);
        try {
            console.warn(
                `[rawnode-reactive] Set.${op}() identity mismatch: you passed a ref/signal, but the Set stores its unwrapped value. ` +
                    `Store the ref itself, or query with unref(ref).`
            );
        } catch {}
    } finally {
        TRACKING = prevTracking;
    }
}

function _wrapMapIterator(raw, method, ro, shallow) {
    const it = raw[method]();
    const wrap = (v) => _wrapCollectionValue(v, ro, shallow);
    const isEntries = method === "entries" || method === Symbol.iterator;

    return {
        next() {
            const r = it.next();
            if (r.done) return r;
            const v = r.value;
            if (isEntries) return { value: [wrap(v[0]), wrap(v[1])], done: false };
            return { value: wrap(v), done: false };
        },
        [Symbol.iterator]() {
            return this;
        },
    };
}

function _wrapSetIterator(raw, method, ro, shallow) {
    const it = raw[method]();
    const wrap = (v) => _wrapCollectionValue(v, ro, shallow);
    const isEntries = method === "entries";

    return {
        next() {
            const r = it.next();
            if (r.done) return r;
            const v = r.value;
            if (isEntries) return { value: [wrap(v[0]), wrap(v[1])], done: false };
            return { value: wrap(v), done: false };
        },
        [Symbol.iterator]() {
            return this;
        },
    };
}

function _createMapInstrumentations(ro, shallow) {
    const wrap = (v) => _wrapCollectionValue(v, ro, shallow);

    return {
        get(key) {
            const raw = toRaw(this);
            const rawKey = toRaw(key);

            _track(raw, rawKey);
            if (rawKey !== key) _track(raw, key);
            _track(raw, CLEAR_KEY);

            let res;
            if (raw.has(rawKey)) res = raw.get(rawKey);
            else if (rawKey !== key) res = raw.get(key);
            else res = raw.get(rawKey);

            return wrap(res);
        },

        has(key) {
            const raw = toRaw(this);
            const rawKey = toRaw(key);

            _track(raw, rawKey);
            if (rawKey !== key) _track(raw, key);
            _track(raw, CLEAR_KEY);

            return raw.has(rawKey) || (rawKey !== key && raw.has(key));
        },

        set(key, value) {
            if (ro === true) return this;

            const raw = toRaw(this);
            const rawKey = toRaw(key);
            const rawVal = toRaw(value);

            const hadRaw = raw.has(rawKey);
            const hadProxy = rawKey !== key && raw.has(key);

            const oldVal = hadRaw ? raw.get(rawKey) : hadProxy ? raw.get(key) : undefined;

            // If an old entry exists under the proxy-key, migrate it to the raw-key to avoid duplicates.
            if (hadProxy && !hadRaw) {
                try {
                    raw.delete(key);
                } catch {}
                raw.set(rawKey, rawVal);

                 _trigger(raw, rawKey, "set", true);
                _trigger(raw, key, "set", true);
                // Vue parity: key identity changed, so keys() iteration must update too.
                _trigger(raw, MAP_KEY_ITERATE_KEY, "set");
                return this;

            }

            raw.set(rawKey, rawVal);

                   if (!hadRaw && !hadProxy) {
                _trigger(raw, rawKey, "add");
                if (rawKey !== key) _trigger(raw, key, "add");
                // Vue parity: Map keys() observers should run when keys change.
                _trigger(raw, MAP_KEY_ITERATE_KEY, "set");
            } else if (Object.is(oldVal, rawVal) === false) {

                // Updating an existing key should also invalidate iteration observers.
                _trigger(raw, rawKey, "set", true);
                if (rawKey !== key) _trigger(raw, key, "set", true);
            }

            return this;
        },

        delete(key) {
            if (ro === true) return false;

            const raw = toRaw(this);
            const rawKey = toRaw(key);

            const hadRaw = raw.has(rawKey);
            const hadProxy = rawKey !== key && raw.has(key);
            const res = hadRaw ? raw.delete(rawKey) : hadProxy ? raw.delete(key) : false;

                       if (res) {
                _trigger(raw, rawKey, "delete");
                if (rawKey !== key) _trigger(raw, key, "delete");
                // Vue parity: keys() iteration must update when a key is removed.
                _trigger(raw, MAP_KEY_ITERATE_KEY, "set");
            }
            return res;

        },

               clear() {
            if (ro === true) return;
            const raw = toRaw(this);
            if (raw.size === 0) return;
            raw.clear();
            // Key-specific readers track CLEAR_KEY
            _trigger(raw, CLEAR_KEY, "clear");
            // Vue parity: keys() iteration must update when cleared.
            _trigger(raw, MAP_KEY_ITERATE_KEY, "set");
        },


        forEach(cb, thisArg) {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            const proxy = this;

            raw.forEach((v, k) => {
                cb.call(thisArg, wrap(v), wrap(k), proxy);
            });
        },

               keys() {
            const raw = toRaw(this);
            // Vue parity: keys() should NOT retrigger on value-only updates.
            _track(raw, MAP_KEY_ITERATE_KEY);
            return _wrapMapIterator(raw, "keys", ro, shallow);
        },


        values() {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            return _wrapMapIterator(raw, "values", ro, shallow);
        },

        entries() {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            return _wrapMapIterator(raw, "entries", ro, shallow);
        },

        [Symbol.iterator]() {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            return _wrapMapIterator(raw, Symbol.iterator, ro, shallow);
        },
    };
}

function _createSetInstrumentations(ro, shallow) {
    const wrap = (v) => _wrapCollectionValue(v, ro, shallow);

    return {
               has(value) {
            const raw = toRaw(this);
            const rawVal = toRaw(value);

            _track(raw, rawVal);
            if (rawVal !== value) _track(raw, value);
            _track(raw, CLEAR_KEY);

            const res = raw.has(rawVal) || (rawVal !== value && raw.has(value));
            if (res === false) _devWarnSetRefIdentity(raw, value, "has");
            return res;
        },

        add(value) {
            if (ro === true) return this;

            const raw = toRaw(this);
            const rawVal = toRaw(value);

            const hadRaw = raw.has(rawVal);
            const hadProxy = rawVal !== value && raw.has(value);

            if (hadProxy && !hadRaw) {
                try {
                    raw.delete(value);
                } catch {}
                raw.add(rawVal);

                _trigger(raw, rawVal, "add");
                _trigger(raw, value, "add");
                return this;
            }

            raw.add(rawVal);

            if (!hadRaw && !hadProxy) {
                _trigger(raw, rawVal, "add");
                if (rawVal !== value) _trigger(raw, value, "add");
            }

            return this;
        },

              delete(value) {
            if (ro === true) return false;

            const raw = toRaw(this);
            const rawVal = toRaw(value);

            const hadRaw = raw.has(rawVal);
            const hadProxy = rawVal !== value && raw.has(value);
            const res = hadRaw ? raw.delete(rawVal) : hadProxy ? raw.delete(value) : false;

            if (res) {
                _trigger(raw, rawVal, "delete");
                if (rawVal !== value) _trigger(raw, value, "delete");
            } else {
                _devWarnSetRefIdentity(raw, value, "delete");
            }

            return res;
        },

        clear() {
            if (ro === true) return;
            const raw = toRaw(this);
            if (raw.size === 0) return;
            raw.clear();
            _trigger(raw, CLEAR_KEY, "clear");
        },

        forEach(cb, thisArg) {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            const proxy = this;

            raw.forEach((v) => {
                const vv = wrap(v);
                // Set.forEach(value, value, set)
                cb.call(thisArg, vv, vv, proxy);
            });
        },

        keys() {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            // Set.keys() === Set.values()
            return _wrapSetIterator(raw, "values", ro, shallow);
        },

        values() {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            return _wrapSetIterator(raw, "values", ro, shallow);
        },

        entries() {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            return _wrapSetIterator(raw, "entries", ro, shallow);
        },

        [Symbol.iterator]() {
            const raw = toRaw(this);
            _track(raw, ITERATE_KEY);
            return _wrapSetIterator(raw, Symbol.iterator, ro, shallow);
        },
    };
}

const _MAP_INSTR = [
    _createMapInstrumentations(false, false),
    _createMapInstrumentations(false, true),
    _createMapInstrumentations(true, false),
    _createMapInstrumentations(true, true),
];

const _SET_INSTR = [
    _createSetInstrumentations(false, false),
    _createSetInstrumentations(false, true),
    _createSetInstrumentations(true, false),
    _createSetInstrumentations(true, true),
];

function _createCollectionProxy(target, ro, shallow) {
    const idx = _collectionIndex(ro, shallow);
    const instr = _isMap(target) ? _MAP_INSTR[idx] : _SET_INSTR[idx];

    return new Proxy(target, {
        get(t, key, receiver) {
            if (key === RAW) return t;

            if (key === "__isReactive") return ro !== true;
            if (key === "__isReadonly") return ro === true;
            if (key === "__isProxy") return true;

            if (key === "__raw") return t;
            if (key === "__isShallow") return shallow === true;

            // Map/Set size is a getter that must track iteration
            if (key === "size") {
                _track(t, ITERATE_KEY);
                return Reflect.get(t, key, t);
            }

            if (key in instr) return instr[key];

            return Reflect.get(t, key, receiver);
        },
    });
}


function _createReactive(target, ro, shallow) {
    if (!_isObject(target)) return target;
    if (target[SKIP] === true) return target;

    // A readonly view of a mutable proxy must enforce readonly on the raw target.
    // Applying reactive() to a readonly view must retain its readonly contract.
    if (isProxy(target)) {
        if (ro === true && !isReadonly(target)) target = toRaw(target);
        else return target;
    }

    // Skip Map/Set/Date/etc (Proxy breaks built-in brand checks)
        const cache = ro
        ? shallow
            ? SHALLOW_READONLY_CACHE
            : READONLY_CACHE
        : shallow
            ? SHALLOW_REACTIVE_CACHE
            : REACTIVE_CACHE;

    const existing = cache.get(target);
    if (existing) return existing;

    // Collections: Map / Set are instrumented (brand-safe; methods bind to raw via toRaw(this))
    if (_isMap(target) || _isSet(target)) {
        const proxy = _createCollectionProxy(target, ro, shallow);
        cache.set(target, proxy);
        return proxy;
    }

    // Skip other exotic objects (Date/RegExp/etc) to avoid brand/slot issues
    if (_isPlainOrArray(target) !== true) return target;

    let setting = 0;
    const proxy = new Proxy(target, {

                get(t, key, receiver) {
            if (
                key === RAW ||
                key === "__isReactive" ||
                key === "__isReadonly" ||
                key === "__isProxy" ||
                key === "__raw" ||
                key === "__isShallow"
            ) {
                const desc = Reflect.getOwnPropertyDescriptor(t, key);
                if (desc && desc.configurable === false && desc.writable === false) {
                    return Reflect.get(t, key, receiver);
                }
                if (key === RAW || key === "__raw") return t;
                if (key === "__isReactive") return ro !== true;
                if (key === "__isReadonly") return ro === true;
                if (key === "__isProxy") return true;
                if (key === "__isShallow") return shallow === true;
            }

            // Track property reads (readonly still tracks)
            _track(t, key);

            const val = Reflect.get(t, key, receiver);

            // Vue parity: shallow proxies do not unwrap refs.
            if (shallow === true) return val;

            const desc = Reflect.getOwnPropertyDescriptor(t, key);
            if (desc && desc.configurable === false && desc.writable === false) return val;

            // Vue parity: unwrap refs when nested inside reactive objects,
            // but do NOT unwrap refs inside arrays at numeric indices.
            if (_isUnwrappableRef(val)) {
                if (Array.isArray(t) && _isIntegerKey(key)) return val;
                const unwrapped = _unrefUnwrappable(val);
                return ro === true && _isObject(unwrapped) ? _createReactive(unwrapped, true, false) : unwrapped;
            }

            if (_isObject(val)) return _createReactive(val, ro, false);
            return val;
        },

        set(t, key, value, receiver) {
            if (ro === true) return true;

            const hadKey = Object.prototype.hasOwnProperty.call(t, key);
            const oldVal = Reflect.get(t, key, receiver);
            const oldLength = Array.isArray(t) ? t.length : undefined;

            // Vue parity: write-through assignment for refs on reactive *objects*:
            // state.foo = 123 sets fooRef.value = 123 (doesn't replace the ref),
            // but arrays at numeric indices keep refs as-is.
            if (
                shallow !== true &&
                _isUnwrappableRef(oldVal) &&
                !_isUnwrappableRef(value) &&
                !(Array.isArray(t) && _isIntegerKey(key))
            ) {
                if (typeof oldVal === "function" && typeof oldVal.set === "function") oldVal.set(value);
                else oldVal.value = value;
                return true;
            }

            let res;
            setting++;
            try { res = Reflect.set(t, key, value, receiver); }
            finally { setting--; }

            if (res && (!hadKey || Object.is(oldVal, value) === false)) {
                _trigger(t, key, hadKey ? "set" : "add", false, oldLength);
            }
            return res;
        },


        deleteProperty(t, key) {
            if (ro === true) return true;

            const hadKey = Object.prototype.hasOwnProperty.call(t, key);
            const res = Reflect.deleteProperty(t, key);
            if (hadKey && res) _trigger(t, key, "delete");
            return res;
        },

        has(t, key) {
            _track(t, key);
            return Reflect.has(t, key);
        },

        ownKeys(t) {
            _track(t, ITERATE_KEY);
            return Reflect.ownKeys(t);
        },

        defineProperty(t, key, desc) {
            if (ro === true) return true;

            const hadKey = Object.prototype.hasOwnProperty.call(t, key);
            const oldLength = Array.isArray(t) ? t.length : undefined;
            const res = Reflect.defineProperty(t, key, desc);
            if (res && setting === 0) _trigger(t, key, hadKey ? "set" : "add", true, oldLength);
            return res;
        },
    });

    cache.set(target, proxy);
    return proxy;
}

export function reactive(target) {
    return _createReactive(target, false, false);
}

export function shallowReactive(target) {
    return _createReactive(target, false, true);
}

export function readonly(target) {
    return _createReactive(target, true, false);
}

export function shallowReadonly(target) {
    return _createReactive(target, true, true);
}

// Vue-like helper: unwrap refs on get, write-through to .value on set
export function proxyRefs(obj) {
    if (!_isObject(obj)) return obj;
    return new Proxy(obj, {
        get(t, key, r) {
            const v = Reflect.get(t, key, r);
            return isRef(v) ? unref(v) : v;
        },
        set(t, key, value, r) {
            const old = Reflect.get(t, key, r);
            if (isRef(old) && !isRef(value)) {
                if (typeof old === "function" && typeof old.set === "function") old.set(value);
                else old.value = value;
                return true;
            }
            return Reflect.set(t, key, value, r);
        },
    });
}

// Convenience: Vue-ish "setup state" ergonomics in one call
export function reactiveRefs(target) {
    return proxyRefs(reactive(target));
}
export function shallowReactiveRefs(target) {
    return proxyRefs(shallowReactive(target));
}


// ───────────────────────────────────────────────────────────────────────────────
// NEW: Optional "proxyRefs-style" unwrapping for Map/Set values
// NOTE: Vue intentionally does NOT unwrap refs inside collections by default.
// Our core collection proxies preserve that behavior.
// These wrappers are an explicit opt-in for "learning-curve win" ergonomics.
// ───────────────────────────────────────────────────────────────────────────────

const _MAP_REFS_PROXY_CACHE = new WeakMap();
const _SET_REFS_PROXY_CACHE = new WeakMap();

function _unwrapCollectionMaybe(v, shallow) {
    return shallow ? v : _isUnwrappableRef(v) ? _unrefUnwrappable(v) : v;
}

function _wrapProxyRefsValueIterator(it, shallow) {
    return {
        [Symbol.iterator]() {
            return this;
        },
        next() {
            const r = it.next();
            if (r.done) return r;
            return { value: _unwrapCollectionMaybe(r.value, shallow), done: false };
        },
    };
}

function _wrapProxyRefsEntryIterator(it, shallow) {
    return {
        [Symbol.iterator]() {
            return this;
        },
        next() {
            const r = it.next();
            if (r.done) return r;
            const v = r.value;
            // Map entries: [k, v] | Set entries: [v, v]
            if (Array.isArray(v)) {
                return { value: [v[0], _unwrapCollectionMaybe(v[1], shallow)], done: false };
            }
            return { value: v, done: false };
        },
    };
}

/**
 * proxyMapRefs(map, opts?)
 * - Unwraps ref values on .get(), iteration, .forEach()
 * - Optional write-through on .set() when existing value is a ref (default true)
 *
 * opts:
 *  - shallow: boolean (default false)
 *  - writeThrough: boolean (default true)
 */
export function proxyMapRefs(map, opts) {
    const raw = toRaw(map);
    if (!(raw instanceof Map)) return map;

    const cached = _MAP_REFS_PROXY_CACHE.get(map);
    if (cached) return cached;

    const shallow = !!(opts && opts.shallow === true);
    const writeThrough = opts ? opts.writeThrough !== false : true;

    const fnCache = new Map();

    const proxy = new Proxy(map, {
        get(t, key, receiver) {
            // Let toRaw(proxyMapRefs(...)) unwrap to the underlying raw Map.
            if (key === RAW) return toRaw(t);
            if (key === "__rn_isProxyMapRefs") return true;

            const hit = fnCache.get(key);
            if (hit) return hit;

            let out;

            if (key === "get") {
                out = function (k) {
                    const v = t.get(k);
                    return _unwrapCollectionMaybe(v, shallow);
                };
            } else if (key === "set") {
                out = function (k, v) {
                    if (writeThrough) {
                        const old = t.get(k);
                        if (_isUnwrappableRef(old) && !_isUnwrappableRef(v)) {
                            if (typeof old === "function" && typeof old.set === "function") old.set(v);
                            else old.value = v;
                            return receiver; // keep chaining on wrapper
                        }
                    }
                    t.set(k, v);
                    return receiver; // keep chaining on wrapper
                };
            } else if (key === "forEach") {
                out = function (cb, thisArg) {
                    if (typeof cb !== "function") return t.forEach(cb, thisArg);
                    return t.forEach((v, k) => cb.call(thisArg, _unwrapCollectionMaybe(v, shallow), k, receiver));
                };
            } else if (key === "values") {
                out = function () {
                    return _wrapProxyRefsValueIterator(t.values(), shallow);
                };
            } else if (key === "entries") {
                out = function () {
                    return _wrapProxyRefsEntryIterator(t.entries(), shallow);
                };
            } else if (key === Symbol.iterator) {
                out = function () {
                    return _wrapProxyRefsEntryIterator(t[Symbol.iterator](), shallow);
                };
            } else {
                // Critical: bind functions to the underlying Map/proxy to preserve brand checks.
                const val = Reflect.get(t, key, t);
                if (typeof val === "function") {
                    out = val.bind(t);
                } else {
                    return val; // do NOT cache dynamic getters like size
                }
            }

            fnCache.set(key, out);
            return out;
        },
    });

    _MAP_REFS_PROXY_CACHE.set(map, proxy);
    return proxy;
}

/**
 * proxySetRefs(set, opts?)
 * - Unwraps ref values on iteration + forEach.
 * - NOTE: This does not (and should not) “fix” identity semantics for has()/delete()
 *   if your Set stores refs — it remains an identity collection.
 *
 * opts:
 *  - shallow: boolean (default false)
 */
export function proxySetRefs(set, opts) {
    const raw = toRaw(set);
    if (!(raw instanceof Set)) return set;

    const cached = _SET_REFS_PROXY_CACHE.get(set);
    if (cached) return cached;

    const shallow = !!(opts && opts.shallow === true);
    const fnCache = new Map();

    const proxy = new Proxy(set, {
        get(t, key, receiver) {
            if (key === RAW) return toRaw(t);
            if (key === "__rn_isProxySetRefs") return true;

            const hit = fnCache.get(key);
            if (hit) return hit;

            let out;

            if (key === "forEach") {
                out = function (cb, thisArg) {
                    if (typeof cb !== "function") return t.forEach(cb, thisArg);
                    return t.forEach((v) => {
                        const u = _unwrapCollectionMaybe(v, shallow);
                        return cb.call(thisArg, u, u, receiver);
                    });
                };
            } else if (key === "values" || key === "keys") {
                out = function () {
                    return _wrapProxyRefsValueIterator(t.values(), shallow);
                };
            } else if (key === "entries") {
                out = function () {
                    const it = t.entries();
                    return {
                        [Symbol.iterator]() {
                            return this;
                        },
                        next() {
                            const r = it.next();
                            if (r.done) return r;
                            const v = r.value;
                            const u = _unwrapCollectionMaybe(v[0], shallow);
                            return { value: [u, u], done: false };
                        },
                    };
                };
            } else if (key === Symbol.iterator) {
                out = function () {
                    return _wrapProxyRefsValueIterator(t[Symbol.iterator](), shallow);
                };
            } else {
                const val = Reflect.get(t, key, t);
                if (typeof val === "function") {
                    out = val.bind(t);
                } else {
                    return val;
                }
            }

            fnCache.set(key, out);
            return out;
        },
    });

    _SET_REFS_PROXY_CACHE.set(set, proxy);
    return proxy;
}

/**
 * proxyCollectionRefs(target, opts?)
 * Convenience: route Map => proxyMapRefs, Set => proxySetRefs, else passthrough.
 */
export function proxyCollectionRefs(target, opts) {
    const raw = toRaw(target);
    if (raw instanceof Map) return proxyMapRefs(target, opts);
    if (raw instanceof Set) return proxySetRefs(target, opts);
    return target;
}

// Convenience constructors (opt-in unwrapping, keeps core semantics untouched)
export function reactiveMapRefs(iterable, opts) {
    return proxyMapRefs(reactive(new Map(iterable)), opts);
}
export function reactiveSetRefs(iterable, opts) {
    return proxySetRefs(reactive(new Set(iterable)), opts);
}







// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: batching & helpers
// ───────────────────────────────────────────────────────────────────────────────
export function batch(fn) {
    BATCH++;
    try {
        return fn();
    } finally {
        BATCH--;
        if (BATCH === 0) {
            const pending = [..._BATCH_QUEUE];
            _BATCH_QUEUE.clear();
            for (const node of pending) scheduleNodeIfNeeded(node);
        }

    }
}

export function onCleanup(fn) {
    if (CURRENT === null || typeof fn !== "function") return;
    const node = CURRENT;
    const prev = node._cleanup;
    node._cleanup = prev
        ? () => {
              try {
                  prev();
              } finally {
                  try {
                      fn();
                  } catch {}
              }
          }
        : fn;
}

export function untrack(fn) {
    const prev = TRACKING;
    TRACKING = false;
    try {
        return fn();
    } finally {
        TRACKING = prev;
    }
}
export function peek(sig) {
    const prev = TRACKING;
    TRACKING = false;
    try {
        return typeof sig === "function" ? sig() : undefined;
    } finally {
        TRACKING = prev;
    }
}

export function startTransition(fn) {
    TRANSITIONS++;
    try {
        return fn();
    } finally {
        TRANSITIONS--;
        // ensure pending low-lane work progresses
        qMicro(flushLoop);
    }
}


export function nextTick(fn) {
    return new Promise((resolve) => {
        const task = () => {
            if (typeof fn === "function") {
                try {
                    fn();
                } catch (e) {
                    handleError(e, { phase: "nextTick" });
                }
            }
            resolve();
        };

        // If nothing is queued, resolve on next microtask (like Vue)
        if (moreWork() === 0 && _flushing !== true) {
            qMicro(task);
            return;
        }

        _nextTickQ.push(task);
        // ensure the scheduler progresses
        qMicro(flushLoop);
    });
}


// ───────────────────────────────────────────────────────────────────────────────
// Back-compat: createScheduler() (light wrapper around internal scheduler)
// ───────────────────────────────────────────────────────────────────────────────
export function createScheduler() {
    return {
        schedule(fn) {
            // Legacy API: always normal priority
            const t = () => {
                try {
                    fn();
                } catch {}
            };
            scheduleTask(t, "normal");
        },
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Lifecycle helpers (kept as before for function components)
// ───────────────────────────────────────────────────────────────────────────────
export function createLifecycle() {
    const onMountCbs = [];
    const onUnmountCbs = [];
    const onErrorCbs = [];
    return {
        onMount(fn) {
            onMountCbs.push(fn);
        },
        onUnmount(fn) {
            onUnmountCbs.push(fn);
        },
        onError(fn) {
            onErrorCbs.push(fn);
        },
        _runMount() {
            for (let i = 0; i < onMountCbs.length; i++) {
                try {
                    onMountCbs[i]();
                } catch {}
            }
        },
        _runUnmount() {
            for (let i = 0; i < onUnmountCbs.length; i++) {
                try {
                    onUnmountCbs[i]();
                } catch {}
            }
        },
        _runError(err) {
            for (let i = 0; i < onErrorCbs.length; i++) {
                try {
                    onErrorCbs[i](err);
                } catch {}
            }
        },
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Context API (kept, plus `useContext` alias)
// ───────────────────────────────────────────────────────────────────────────────
export function createContext(defaultValue) {
    return { _default: defaultValue, _stack: [] };
}
export function provide(ctx, value) {
    if (!ctx || !ctx._stack) return;
    ctx._stack.push(value);
}
export function useContext(ctx) {
    if (!ctx || !ctx._stack) return undefined;
    return ctx._stack.length ? ctx._stack[ctx._stack.length - 1] : ctx._default;
}
// Legacy alias
export const use = useContext;

// ───────────────────────────────────────────────────────────────────────────────
// Dev helpers
// ───────────────────────────────────────────────────────────────────────────────
export function markDirty(nodeLike) {
    const node = nodeLike?._node || nodeLike;
    if (!node) return;
    if (node.kind === "signal") invalidateSubscribers(node.subs);
    else if (node._isComputed === true) {
        node._dirty = true;
        invalidateSubscribers(node._subs);
    } else if (node.kind === "effect") {
        node._needsSchedule = true;
        scheduleNodeIfNeeded(node);
    }
}
export function inspect(nodeLike) {
    // Best-effort anonymous inspection for devtools
    const info = {};
    try {
        if (typeof nodeLike === "function") {
            // Heuristics: signals have .set; computeds don't
            info.type = nodeLike.set ? "signal" : "computed";
        } else if (nodeLike && nodeLike.kind === "effect") {
            info.type = "effect";
        }
    } catch {}
    return info;
}
export function graphSnapshot() {
    // Note: weak containers prevent strong retention; snapshot is structural only.
    return {
        // cheap counters; detailed graphs would require tracked registries
        approx: "Signals/Computeds/Effects are weak-tracked; use plugins for deep inspection.",
    };
}


export function getActiveSignalsSnapshot() {
  const snap = {};
  for (const [key, sig] of _GLOBAL_SIGNAL_REGISTRY.entries()) {
    try { snap[key] = sig(); } catch {}
  }
  return snap;
}


export function restoreSignals(snapshot) {
  if (!snapshot || typeof snapshot !== "object") return;
  for (const [k, v] of Object.entries(snapshot)) {
    const sig = _GLOBAL_SIGNAL_REGISTRY.get(k);
    if (sig && typeof sig.set === "function") sig.set(v);
  }
}


// ───────────────────────────────────────────────────────────────────────────────
// NEW: Vue-like + React-like Compatibility Layer (additive; does not remove anything)
// ───────────────────────────────────────────────────────────────────────────────

// Aliases (Solid-ish familiarity)
export const createSignal = signal;
export const createEffect = effect;
export const createMemo = memo;

// Type guards
export function isSignal(v) {
    return typeof v === "function" && typeof v.set === "function";
}

export function isRef(v) {
    if (!v) return false;
    if (typeof v === "function") return v.__v_isRef === true || v.__rn_isRef === true || v._isComputed === true || isSignal(v);
    if (typeof v === "object") return v.__v_isRef === true || v.__rn_isRef === true || Object.prototype.hasOwnProperty.call(v, "value");
    return false;
}

export function unref(v) {
    if (typeof v === "function") return isRef(v) ? v() : v;
    if (v && typeof v === "object" && isRef(v)) return v.value;
    return v;
}

// Alias (Vue 3 has toValue in newer docs; this is the same idea)
export const toValue = unref;

// Vue-like refs (in this engine, refs are still callable functions to preserve existing ergonomics)
function _decorateCallableRef(read, extra) {
    try {
        Object.defineProperty(read, "__v_isRef", { value: true });
        Object.defineProperty(read, "__rn_isRef", { value: true });
        if (extra && typeof extra === "object") {
            for (const k of Object.keys(extra)) {
                try {
                    Object.defineProperty(read, k, { value: extra[k] });
                } catch {}
            }
        }
        Object.defineProperty(read, "value", {
            get() {
                return read();
            },
            set(v) {
                if (typeof read.set === "function") read.set(v);
            },
        });
    } catch {}
    return read;
}

function _refOpts(opts) {
    // Vue-ish identity semantics for refs by default
    if (opts && typeof opts.equals === "function") return opts;
    return Object.assign({ equals: Object.is }, opts);
}

// Vue-like refs (still callable functions to preserve existing ergonomics)
export function ref(value, opts) {
    const v = value && typeof value === "object" ? reactive(value) : value;

    const r = signal(v, _refOpts(opts));
    const baseSet = r.set;

    // Vue behavior: assigning objects to ref.value should make them reactive (deep)
    r.set = function set(next) {
        const cur = peek(r);
        const n = typeof next === "function" ? next(cur) : next;
        const wrapped = n && typeof n === "object" ? reactive(n) : n;
        baseSet(wrapped);
    };

    return _decorateCallableRef(r);
}

export function shallowRef(value, opts) {
    const r = signal(value, _refOpts(opts));
    return _decorateCallableRef(r, { __rn_isShallowRef: true, __v_isShallow: true });
}


// Vue-compatible: customRef(track, trigger) => { get, set }
export function customRef(factory) {
    if (typeof factory !== "function") return ref(undefined);

    const dep = signal(0);
    const track = () => dep();
    const trigger = () => dep.set((v) => v + 1);

    let _value;
    let get = () => _value;
    let set = (v) => {
        _value = v;
        trigger();
    };

    try {
        const res = factory(track, trigger);
        if (res && typeof res === "object") {
            if (typeof res.get === "function") get = res.get;
            if (typeof res.set === "function") set = res.set;
        }
    } catch (e) {
        handleError(e, { phase: "customRef" });
    }

    function read() {
        track();
        return get();
    }

    read.set = function setNext(next) {
        const cur = untrack(() => get());
        const n = typeof next === "function" ? next(cur) : next;
        try {
            set(n);
        } catch (e) {
            handleError(e, { phase: "customRef:set" });
        }
    };

    // ensure triggerRef(custom) works
    read.trigger = trigger;

    return _decorateCallableRef(read, { __rn_isCustomRef: true });
}

export function triggerRef(r) {
    if (!r) return;
    // callable refs/signals (primary shape in this engine)
    if (typeof r === "function" && typeof r.trigger === "function") return r.trigger();
    // allow object-shaped custom refs that expose trigger()
    if (typeof r === "object" && typeof r.trigger === "function") return r.trigger();
}


// Vue-like toRef / toRefs
export function toRef(obj, key, defaultValue) {
    return computed(
        {
            get() {
                const v = obj ? obj[key] : undefined;
                return v === undefined ? defaultValue : v;
            },
            set(v) {
                if (obj) obj[key] = v;
            },
        },
        null,
        { keepAlive: true }
    );
}

export function toRefs(obj) {
    if (!obj || typeof obj !== "object") return obj;
    const out = Array.isArray(obj) ? new Array(obj.length) : {};
    const keys = Object.keys(obj);
    for (let i = 0; i < keys.length; i++) {
        const k = keys[i];
        out[k] = toRef(obj, k);
    }
    return out;
}

// Deep traversal for watch(..., { deep:true })
function _traverse(v, seen) {
    if (!v || typeof v !== "object") return v;
    if (!seen) seen = new Set();
    if (seen.has(v)) return v;
    seen.add(v);

    if (Array.isArray(v)) {
        for (let i = 0; i < v.length; i++) _traverse(v[i], seen);
        return v;
    }

    // Collections (Map/Set)
    if (v instanceof Map) {
        v.forEach((val, key) => {
            _traverse(key, seen);
            _traverse(val, seen);
        });
        return v;
    }
    if (v instanceof Set) {
        v.forEach((val) => _traverse(val, seen));
        return v;
    }

    const keys = Object.keys(v);
    for (let i = 0; i < keys.length; i++) {
        _traverse(v[keys[i]], seen);
    }
    return v;
}


function _readSource(s) {
    if (typeof s === "function") return s();
    return unref(s);
}

// Vue-like watchEffect
export function watchEffect(fn, opts) {
    opts = opts || {};
    const flush = opts.flush || "pre";
    const priority = flush === "pre" ? "high" : flush === "post" ? "low" : "normal";
    const sync = flush === "sync" || opts.sync === true;

    return effect(
        () => {
            // Vue passes onCleanup; we mirror that (internally uses onCleanup())
            const ret = fn((cb) => onCleanup(cb));
            if (typeof ret === "function") onCleanup(ret);
        },
        null,
        { priority, sync, onError: opts.onError }
    );
}

// Vue-like watch
export function watch(source, cb, opts) {
    opts = opts || {};
    const flush = opts.flush || "pre";
    const priority = flush === "pre" ? "high" : flush === "post" ? "low" : "normal";
    const sync = flush === "sync" || opts.sync === true;

    const multipleSources = Array.isArray(source) && !isReactive(source);
    const deepDefault =
        source && typeof source === "object" && !multipleSources && !isRef(source);
    const deep = opts.deep != null ? !!opts.deep : deepDefault;

    const equals = typeof opts.equals === "function" ? opts.equals : Object.is;

    const INIT = Symbol("rn.watch.init");
    let oldValue = INIT;

    let cleanup = null;
    const onInvalidate = (fn) => {
        cleanup = typeof fn === "function" ? fn : null;
    };

    let jobToken = 0;
    let stopped = false;
    let stopEffect = () => {};
    function cleanupWatch() {
        const previous = cleanup;
        cleanup = null;
        if (previous) {
            try { previous(); }
            catch (error) { handleError(error, { phase: "watch:cleanup", onError: opts.onError }); }
        }
    }
    function stop() {
        if (stopped) return;
        stopped = true;
        jobToken++;
        stopEffect();
        cleanupWatch();
    }

    function getValue() {
        if (multipleSources) {
            const arr = new Array(source.length);
            for (let i = 0; i < source.length; i++) arr[i] = _readSource(source[i]);
            return arr;
        }
        if (typeof source === "function") return source();
        if (isRef(source)) return unref(source);
        return source;
    }

    function runCb(newVal, prevVal) {
        const token = ++jobToken;

        const job = () => {
            if (stopped || token !== jobToken) return;
            cleanupWatch();

            try {
                untrack(() => cb(newVal, prevVal === INIT ? undefined : prevVal, onInvalidate));
            } catch (e) {
                handleError(e, { phase: "watch", onError: opts.onError });
            }

            if (opts.once === true) stop();
        };

        if (flush === "post") nextTick(job);
        else job();
    }

    stopEffect = effect(
        () => {
            if (stopped) return;
            const v = getValue();
            if (deep) _traverse(v);

            if (oldValue === INIT) {
                oldValue = v;
                if (opts.immediate === true) runCb(v, INIT);
                return;
            }

            // For arrays, do element-level compare (closer to Vue behavior)
            let changed = deep;
            if (!deep && Array.isArray(v) && Array.isArray(oldValue)) {
                if (v.length !== oldValue.length) changed = true;
                else {
                    for (let i = 0; i < v.length; i++) {
                        if (!equals(v[i], oldValue[i])) {
                            changed = true;
                            break;
                        }
                    }
                }
            } else {
                changed = deep || !equals(v, oldValue);
            }

            if (!changed) return;

            const prev = oldValue;
            oldValue = v;
            runCb(v, prev);
        },
        null,
        { priority, sync: true, onError: opts.onError }
    );

    // Establish the initial value/dependencies during registration so a write
    // immediately after watch() is observable; subsequent runs honor flush.
    stopEffect._node._sync = sync;
    // Immediate synchronous once-watchers can stop before effect() returns.
    if (stopped) stopEffect();
    if (CURRENT_SCOPE && CURRENT_SCOPE.active === true) CURRENT_SCOPE._record(stop);
    return stop;
}

// Convenience wrappers
export function watchPostEffect(fn, opts) {
    return watchEffect(fn, Object.assign({}, opts, { flush: "post" }));
}
export function watchSyncEffect(fn, opts) {
    return watchEffect(fn, Object.assign({}, opts, { flush: "sync" }));
}

// ───────────────────────────────────────────────────────────────────────────────
// React-like hooks (not React; just familiar shapes)
// ───────────────────────────────────────────────────────────────────────────────

export function useState(initial, opts) {
    const init = typeof initial === "function" ? initial() : initial;
    const s = signal(init, opts);
    const setState = (v) => s.set(v);
    return [s, setState];
}

export function useReducer(reducer, initialArg, init, opts) {
    const initial = typeof init === "function" ? init(initialArg) : initialArg;
    const s = signal(initial, opts);
    const dispatch = (action) => s.set((prev) => reducer(prev, action));
    return [s, dispatch];
}

// React's useRef is NOT reactive; it's a stable box.
export function useRef(initialValue) {
    return { current: initialValue };
}

export function useMemo(factory, deps, opts) {
    return computed(
        () => {
            if (Array.isArray(deps)) {
                for (let i = 0; i < deps.length; i++) _readSource(deps[i]);
            }
            return factory();
        },
        null,
        opts
    );
}

export function useCallback(fn, deps, opts) {
    return useMemo(() => fn, deps, opts);
}

// React-like effect with dependency-array semantics:
// - useEffect(fn) => fine-grained effect (tracks reads), scheduled low priority (post-ish)
// - useEffect(fn, deps) => runs when deps change; callback body does NOT create dependencies.
export function useEffect(fn, deps, opts) {
    if (Array.isArray(deps)) {
        return watch(
            () => deps.map((d) => _readSource(d)),
            (_nv, _ov, onInvalidate) => {
                const ret = untrack(() => fn());
                if (typeof ret === "function") onInvalidate(ret);
            },
            Object.assign({ immediate: true, flush: "post" }, opts)
        );
    }

    // no deps array: treat as fine-grained effect (useful in a non-rerendering system)
    return effect(fn, null, Object.assign({ priority: "low" }, opts));
}

export function useLayoutEffect(fn, deps, opts) {
    if (Array.isArray(deps)) {
        return watch(
            () => deps.map((d) => _readSource(d)),
            (_nv, _ov, onInvalidate) => {
                const ret = untrack(() => fn());
                if (typeof ret === "function") onInvalidate(ret);
            },
            Object.assign({ immediate: true, flush: "sync" }, opts)
        );
    }

    return effect(fn, null, Object.assign({ sync: true, priority: "high" }, opts));
}

// React-ish transition: we expose a pending signal + startTransition wrapper.
export function useTransition() {
    const pending = signal(false);
    const start = (fn) => {
        pending.set(true);
        startTransition(() => {
            try {
                fn();
            } finally {
                // settle when the scheduler becomes idle
                nextTick(() => pending.set(false));
            }
        });
    };
    return [pending, start];
}

export function useTransitionState() {
    const state = signal("idle");
    const start = (fn) => {
        state.set("pending");
        startTransition(() => {
            fn();
            state.set("idle");
        });
    };
    return [state, start];
}
