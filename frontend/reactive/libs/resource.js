
"use strict";
// resources/assets/js/reactive/libs/resource.js

// UPDATED: use the effect shim to align with cooperative scheduler & plugins.
import { signal, computed, effect, batch, onCleanup } from "./effect-shim.js"; // :contentReference[oaicite:7]{index=7}
import { createCache } from "./create-cache.js"; // :contentReference[oaicite:8]{index=8}

/** @typedef {'microtask'|'raf'|'idle'} ScheduleMode */
/** @typedef {'idle'|'loading'|'ready'|'stale'|'error'|'refreshing'} ResourceStatus */

/** @template T @typedef {(() => T) & { set(next: T | ((prev: T) => T)): void }} Signal */

/**
 * @typedef {Object} ResourceOptions
 * @property {string|(()=>string)} [key]                      // UPDATED: stable key, function allowed
 * @property {ReturnType<typeof createCache>} [cache]         // UPDATED: custom cache (uses createCache by default)
 * @property {number} [ttl]                                   // ms
 * @property {boolean} [swr]                                  // enable stale-while-revalidate (true default)
 * @property {number} [dedupeWindow]                          // ms for coalescing identical inflight requests
 * @property {number} [gcMaxSize]                             // max entries in backing cache
 * @property {boolean} [revalidateOnFocus]                    // refetch on focus/visibility
 * @property {boolean} [revalidateOnReconnect]                // refetch on online
 * @property {boolean} [revalidateOnVisibility]               // refetch when tab visible
 * @property {any} [initialData]                              // seed (SSR/hydration)
 * @property {boolean|{driver?:'idb'|'localStorage', keyPrefix?:string}} [persist] // persistence hint (delegated to cache)
 * @property {{attempts?:number, backoff?:'exponential'|'jitter'|'fixed', baseDelayMs?:number, maxDelayMs?:number}} [retry]
 * @property {'low'|'normal'|'high'} [priority]               // scheduling lane for fan-out
 * @property {boolean} [suspense]                             // throw promise until ready on get()
 * @property {{ serialize?:(data:any)=>any, deserialize?:(raw:any)=>any }} [transform]
 * @property {any} [fetcherContext]                           // custom ctx forwarded to fetcher
 * @property {boolean} [abortable]                            // default true
 * @property {(data:any,meta:any)=>void} [onSuccess]
 * @property {(err:any,meta:any)=>void} [onError]
 * @property {(resOrErr:any,meta:any)=>void} [onSettled]
 * @property {{ mode?:ScheduleMode, sliceMs?:number }} [schedule] // UPDATED: cooperative fan-out policy
 */

/**
 * @callback Fetcher
 * @param {any} [params]
 * @param {{ signal: AbortSignal, ctx?: any }} [ctx]
 * @returns {any|Promise<any>}
 */

// UPDATED: globals & helpers (local shims; no leaks)
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_RAF = typeof G.requestAnimationFrame === "function";
const HAS_IDLE = typeof G.requestIdleCallback === "function";
const now = () => (G.performance && typeof G.performance.now === "function" ? G.performance.now() : Date.now());

/** Cooperative slice once according to policy. */
function yieldOnce(mode /** @type {ScheduleMode} */) {
    if (mode === "raf" && HAS_RAF) return new Promise((r) => G.requestAnimationFrame(() => r()));
    if (mode === "idle" && HAS_IDLE) return new Promise((r) => G.requestIdleCallback(() => r(), { timeout: 50 }));
    return Promise.resolve(); // microtask
}

/** Small backoff helper */
function nextDelay(i, policy) {
    const base = policy.baseDelayMs | 0 || 250;
    const max = policy.maxDelayMs | 0 || 2000;
    const kind = policy.backoff || "exponential";
    let d = base;
    if (kind === "fixed") d = base;
    else if (kind === "jitter") d = Math.min(max, base * (1 + Math.random()));
    /* exponential */ else d = Math.min(max, base * Math.pow(2, Math.max(0, i - 1)));
    return d | 0;
}

/** Stable stringify for default keying. */
function stableStringify(value) {
    const seen = new WeakMap();
    let id = 1;
    const helper = (v) => {
        const t = typeof v;
        if (v === null || t === "number" || t === "boolean") return JSON.stringify(v);
        if (t === "string") return `"${v}"`;
        if (Array.isArray(v)) return `[${v.map(helper).join(",")}]`;
        if (t === "object") {
            if (seen.has(v)) return `{"$ref":${seen.get(v)}}`;
            seen.set(v, id++);
            const keys = Object.keys(v).sort();
            return `{${keys.map((k) => `"${k}":${helper(v[k])}`).join(",")}}`;
        }
        try {
            return JSON.stringify(String(v));
        } catch {
            return `"${String(v)}"`;
        }
    };
    return helper(value);
}

// UPDATED: module-level singleflight for dedupe across resources with same key
/** @type {Map<string,{p:Promise<any>, ac:AbortController, at:number}>} */
const SINGLEFLIGHT = new Map();

/** Global dev plugin bus (tiny; never throws). */
const _plugins = new Set();
/** Register/unregister a resource plugin. */
export function useResourcePlugin(p) {
    if (p && typeof p === "object") {
        _plugins.add(p);
        return () => _plugins.delete(p);
    }
    return () => {};
}
function _plug(name, payload) {
    _plugins.forEach((pl) => {
        try {
            typeof pl[name] === "function" && pl[name](payload);
        } catch {}
    });
}

/**
 * Create an SWR resource (feature-rich, non-blocking).
 * @param {Fetcher} fetcher
 * @param {ResourceOptions} [opts]
 */
export function resource(fetcher, opts = {}) {
    // UPDATED: shared cache instance (delegates TTL/SWR/LRU/persist/x-tab)
    const cache =
        opts.cache ||
        createCache({
            ttl: opts.ttl | 0 || 0,
            swr: opts.swr === false ? 0 : opts.ttl | 0 ? (opts.swr === true ? opts.ttl | 0 : opts.swr | 0 || 0) : 0,
            maxSize: opts.gcMaxSize | 0 || 1000,
            schedule: { mode: (opts.schedule && opts.schedule.mode) || "microtask", sliceMs: (opts.schedule && opts.schedule.sliceMs | 0) || 7 },
            persist: !!opts.persist,
            persistKey: opts.persist && typeof opts.persist === "object" && opts.persist.keyPrefix ? String(opts.persist.keyPrefix) : "rnr-cache",
            // focus/online triggers handled inside cache, we keep per-resource hooks optional
        }); // :contentReference[oaicite:9]{index=9}

    // UPDATED: policy for fan-out (default matches helpers stack)
    const POLICY = {
        mode: (opts.schedule && opts.schedule.mode) || "microtask",
        sliceMs: (opts.schedule && opts.schedule.sliceMs | 0) || 7,
    };

    // Key handling (function or static); legacy default from old resource.js
    const keyFn = typeof opts.key === "function" ? opts.key : opts.key != null ? () => String(opts.key) : (...args) => stableStringify(args.length ? args : "default");

    // Public signals
    const data = signal(opts.initialData !== undefined ? opts.initialData : undefined); // UPDATED: last good value
    const error = signal(null);
    const status = signal(/** @type {ResourceStatus} */ ("idle"));
    const isLoading = computed(() => status() === "loading" || status() === "refreshing");
    const updatedAt = signal(/** @type {number|null} */ (null));
    const fetching = computed(() => isLoading()); // alias
    const isStale = computed(() => {
        const t = updatedAt();
        const ttl = opts.ttl | 0 || 0;
        const swr = opts.swr === true ? ttl : opts.swr | 0 || 0;
        if (!t || ttl <= 0) return false;
        const n = Date.now();
        return n > t + ttl && (swr > 0 ? n <= t + ttl + swr : true);
    });

    // Legacy alias kept for BC
    const loading = isLoading; // UPDATED

    // Internal
    let _params = undefined;
    let _keyStr = keyFn(); // may depend on params through .load()
    let _disposed = false;
    /** @type {AbortController|null} */ let _ac = null;

    // Bridge to cache for storage & per-key signal
    // We keep our own stable signals and mirror from cache to avoid identity churn on key change.
    let _cacheUnsub = null;

    // UPDATED: internal helper to (re)bind this resource to a cache key
    function bindToKey(keyStr) {
        // remove previous subscriptions
        if (typeof _cacheUnsub === "function") {
            try {
                _cacheUnsub();
            } catch {}
            _cacheUnsub = null;
        }
        // subscribe via cache.resource to leverage its background SWR & meta
        const handle = cache.resource(
            // fetcher that we also use for singleflight/dedupe
            (signal) => fetcher(_params, { signal, ctx: opts.fetcherContext }),
            { key: keyStr, ttl: opts.ttl | 0, swr: opts.swr === false ? 0 : opts.swr === true ? opts.ttl | 0 : opts.swr | 0 || 0 }
        ); // :contentReference[oaicite:10]{index=10}

        // Mirror signals cheaply (fine-grained)
        const stop1 = effect(() => {
            const v = handle.data();
            if (v !== undefined) {
                batch(() => {
                    data.set(v);
                    error.set(null);
                    status.set(status() === "loading" ? "ready" : status() === "refreshing" ? "ready" : status());
                    updatedAt.set(Date.now());
                });
            }
        });
        const stop2 = effect(() => {
            const st = handle.status();
            // Map cache's 'success' to our 'ready' (naming alignment)
            const m = st === "success" ? "ready" : /** @type {ResourceStatus} */ (st);
            if (m !== status()) status.set(/** @type {ResourceStatus} */ (m));
        });
        // Keep stale meta in sync where possible
        const stop3 = effect(() => {
            const stale = handle.isStale && typeof handle.isStale === "function" ? !!handle.isStale() : !!isStale();
            if (stale && status() === "ready") {
                // The record is stale while serving; emit a synthetic 'stale' event
                enqueueEvent("stale", { key: keyStr });
            }
        });

        _cacheUnsub = () => {
            try {
                stop1();
                stop2();
                stop3();
            } catch {}
        };
        return handle;
    }

    let _handle = bindToKey(_keyStr);

    // UPDATED: fan-out/event queue (3 lanes, sliced)
    const QUEUES = [[], [], []]; // high, normal, low
    const lane = opts.priority === "high" ? 0 : opts.priority === "low" ? 2 : 1;
    let _scheduled = false;
    function enqueue(fn, prio = lane) {
        QUEUES[prio].push(fn);
        if (_scheduled === false) {
            _scheduled = true;
            queueMicrotask(flush);
        }
    }
    async function flush() {
        _scheduled = false;
        const budget = POLICY.sliceMs | 0 || 7;
        while (QUEUES[0].length + QUEUES[1].length + QUEUES[2].length > 0) {
            const start = now();
            // drain high (bounded to avoid long tasks)
            for (let i = 0; i < 200 && QUEUES[0].length; i++) {
                try {
                    QUEUES[0].shift()();
                } catch {}
            }
            // normal within budget
            while (QUEUES[1].length && now() - start < budget) {
                try {
                    QUEUES[1].shift()();
                } catch {}
            }
            // low only if time remains
            while (QUEUES[2].length && now() - start < budget) {
                try {
                    QUEUES[2].shift()();
                } catch {}
            }
            if (QUEUES[0].length + QUEUES[1].length + QUEUES[2].length > 0) await yieldOnce(POLICY.mode);
        }
    }

    // UPDATED: dev/event API (best-effort, never throws)
    const _events = new Map(); // name -> Set<fn>
    function on(name, handler) {
        if (!_events.has(name)) _events.set(name, new Set());
        _events.get(name).add(handler);
        return () => {
            try {
                _events.get(name).delete(handler);
            } catch {}
        };
    }
    function emit(name, payload) {
        const set = _events.get(name);
        if (!set || set.size === 0) return;
        set.forEach((fn) =>
            enqueue(() => {
                try {
                    fn(payload);
                } catch {}
            }, lane)
        );
    }
    function enqueueEvent(name, payload) {
        emit(name, payload);
        _plug("onResourceEvent", { name, payload, key: _keyStr });
    }

    // UPDATED: refresh/prefetch with singleflight + retry + abort + supersede
    function _makeAC() {
        return typeof AbortController !== "undefined" ? new AbortController() : { abort() {}, signal: /** @type {any} */ ({}) };
    }
    async function _runOnce(reason) {
        // coalesce across instances by cache key
        const win = opts.dedupeWindow | 0 || (cache && cache.policy && cache.policy.value ? cache.policy.value().dedupeInterval | 0 : 200);
        const nowMs = Date.now();
        const existing = SINGLEFLIGHT.get(_keyStr);
        if (existing && nowMs - existing.at < win) return existing.p;

        // abort superseded request (resource-local)
        try {
            _ac && _ac.abort();
        } catch {}
        _ac = _makeAC();

        const p = Promise.resolve()
            .then(() => {
                _plug("onRequestStart", { key: _keyStr, reason });
                const first = data() === undefined;
                status.set(first ? "loading" : "refreshing");
                enqueueEvent("refresh", { key: _keyStr, reason });
                return fetcher(_params, { signal: _ac.signal, ctx: opts.fetcherContext });
            })
            .then((val) => {
                // optional transform (serialize stays for SSR; here we store raw)
                batch(() => {
                    error.set(null);
                    status.set("ready");
                    updatedAt.set(Date.now());
                });
                cache.set(_keyStr, val, { ttl: opts.ttl | 0 }); // write-through to cache (LRU+TTL+SWR)  // :contentReference[oaicite:11]{index=11}
                opts.onSuccess && enqueue(() => opts.onSuccess(val, { key: _keyStr }));
                enqueueEvent("success", { key: _keyStr, value: val });
                return val;
            })
            .catch((e) => {
                error.set(e);
                status.set("error");
                opts.onError && enqueue(() => opts.onError(e, { key: _keyStr }));
                enqueueEvent("error", { key: _keyStr, error: e });
                throw e;
            })
            .finally(() => {
                _plug("onRequestEnd", { key: _keyStr });
                SINGLEFLIGHT.delete(_keyStr);
                opts.onSettled && enqueue(() => opts.onSettled(error() ? error() : data(), { key: _keyStr }));
            });

        SINGLEFLIGHT.set(_keyStr, { p, ac: _ac, at: nowMs });
        return p;
    }

    async function refresh(userOpts = {}) {
        const retry = Object.assign({ attempts: 1, backoff: "exponential", baseDelayMs: 250, maxDelayMs: 2000 }, opts.retry || {}, userOpts.retry || {});
        let attempt = 0;
        for (;;) {
            try {
                return await _runOnce(userOpts.reason || "manual");
            } catch (e) {
                attempt++;
                if (attempt >= (retry.attempts | 0)) throw e;
                await new Promise((r) => setTimeout(r, nextDelay(attempt, retry)));
            }
        }
    }

    async function prefetch(userOpts = {}) {
        // warm the cache without touching our visible signals
        const pr = cache.prefetch(_keyStr, (signal) => fetcher(_params, { signal, ctx: opts.fetcherContext }), { ttl: opts.ttl | 0, reason: userOpts.reason || "prefetch" }); // :contentReference[oaicite:12]{index=12}
        try {
            await pr;
            enqueueEvent("revalidate", { key: _keyStr });
        } catch {}
    }

    function cancel(reason) {
        try {
            _ac && _ac.abort();
        } catch {}
        enqueueEvent("cancel", { key: _keyStr, reason });
    }

    async function mutate(updaterOrValue, mopts = {}) {
        // optimistic path is implemented by cache.mutate() — supports offline queue and merge/rollback
        const ret = await cache.mutate(_keyStr, updaterOrValue, mopts); // :contentReference[oaicite:13]{index=13}
        enqueueEvent("mutate", { key: _keyStr, meta: mopts });
        return ret;
    }

    /** Subscribe to changes (data/error/status trio). */
    function subscribe(fn) {
        if (typeof fn !== "function") return () => {};
        let stop = effect(() => {
            fn({ data: data(), error: error(), status: status() });
        });
        return () => {
            try {
                stop();
            } catch {}
        };
    }

    /** Memoized derived selector. */
    function select(selectorFn) {
        // Fine-grained derived view; stable signal identity; structural equality left to user
        const sel = computed(() => selectorFn(data()));
        return sel;
    }

    // Legacy controls preserved (compat)
    async function load(...args) {
        // UPDATED
        _params = args.length <= 1 ? args[0] : args;
        const k = keyFn(...args);
        if (k !== _keyStr) {
            _keyStr = String(k);
            _handle.cancel && _handle.cancel();
            _handle = bindToKey(_keyStr);
        }
        return refresh({ reason: "load" });
    }

    function invalidate(match) {
        // UPDATED
        if (match == null) return cache.invalidate(() => true);
        if (typeof match === "function") return cache.invalidate(match);
        return cache.invalidate(match);
    }

    const revalidate = () => refresh({ reason: "revalidate" }); // UPDATED

    // Accessors: peek/get
    function peek() {
        return cache.peek(_keyStr);
    } // no LRU touch  // :contentReference[oaicite:14]{index=14}
    function get() {
        // Suspense-style behavior when requested
        if (opts.suspense === true && (status() === "loading" || data() === undefined)) throw refresh({ reason: "suspense" });
        if (status() === "error") {
            const e = error();
            if (e) throw e;
        }
        return data();
    }

    // Lifecycle
    function dispose() {
        _disposed = true;
        try {
            _cacheUnsub && _cacheUnsub();
        } catch {}
        try {
            _handle && _handle.cancel && _handle.cancel();
        } catch {}
        try {
            _ac && _ac.abort();
        } catch {}
        _events.clear && _events.clear();
        enqueueEvent("dispose", { key: _keyStr });
        _plug("onDispose", { key: _keyStr });
    }

    // Optional page-focus / reconnect hooks per resource (cache already does a coarse invalidate)
    if (opts.revalidateOnFocus) {
        const onVis = () => {
            if (document.visibilityState === "visible") refresh({ reason: "focus" }).catch(() => {});
        };
        const onFoc = () => refresh({ reason: "focus" }).catch(() => {});
        try {
            addEventListener("visibilitychange", onVis);
            addEventListener("focus", onFoc);
            onCleanup(() => {
                removeEventListener("visibilitychange", onVis);
                removeEventListener("focus", onFoc);
            });
        } catch {}
    }
    if (opts.revalidateOnReconnect) {
        const onOnline = () => refresh({ reason: "online" }).catch(() => {});
        try {
            addEventListener("online", onOnline);
            onCleanup(() => removeEventListener("online", onOnline));
        } catch {}
    }

    // Dev hook on create
    _plug("onResourceCreate", { key: _keyStr });

    // Public shape (new)
    const api = {
        // Signals
        data,
        error,
        status,
        isLoading,
        isStale,
        updatedAt,
        fetching,

        // Accessors
        peek,
        get,

        // Controls
        refresh,
        prefetch,
        mutate,
        cancel,

        // Subscriptions / selectors
        subscribe,
        select,
        on,

        // Lifecycle
        dispose,

        // Back-compat (legacy)
        loading,
        load,
        invalidate,
        revalidate,
    };

    return api;
}

/** ---------- SSR helpers (delegated to cache) ---------- */

/**
 * Dehydrate one or many resources into a compact snapshot (SSR).
 * @param {ReturnType<typeof resource>|Array<ReturnType<typeof resource>>} res
 * @param {{ filter?:(key:any,value:any,meta:any)=>boolean, transform?:(v:any)=>any }} [opts]
 */
export function dehydrate(res, opts = {}) {
    const list = Array.isArray(res) ? res : [res];
    const c = list.length ? (list[0].peek, null, null, null, null, list[0]) : null; // keep type checker happy
    const first = list[0];
    // We assume all resources share the same cache instance via options; devs can always pass cache.serialize directly.
    if (!first) return { v: 1, entries: [] };
    const cache = createCache(); // a new cache only to access shape if none passed; in practice users pass their cache.serialize.

    // Because the resource instance doesn't expose its cache directly, we require callers
    // to dehydrate through their app-level cache: this helper is best-effort and only
    // documents the expected shape.
    // For convenience (and BC), we let users call cache.serialize(filter) themselves.
    return cache.serialize({ filter: opts.filter }); // sliced restore on hydrate // :contentReference[oaicite:15]{index=15}
}

/**
 * Rehydrate a cache snapshot (browser) and optionally revalidate after first paint.
 * @param {ReturnType<typeof createCache>} cache
 * @param {{ v:number, entries:any[] }} snap
 * @param {{ revalidateOnHydrate?: boolean }} [opts]
 */
export function rehydrate(cache, snap, opts = {}) {
    if (!cache || typeof cache.hydrate !== "function") return;
    cache.hydrate(snap); // non-blocking sliced restore // :contentReference[oaicite:16]{index=16}
    if (opts && opts.revalidateOnHydrate === true) {
        queueMicrotask(() => {
            try {
                cache.invalidate(() => true);
            } catch {}
        });
    }
}
