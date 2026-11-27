
/* eslint-env es2020, browser, node */
/**
 * //resources/assets/js/reactive/libs/cache.js
 * -----------------------------------------------------------------------------
 * Public entry for RawNode‑Reactive cache. Build‑free, zero‑dep, ESM first.
 *
 * - Thin hot-path wrappers over createCache()
 * - Default cache singleton + namespace facades
 * - SWR/LRU/TTL/persist/x‑tab/optimistic already implemented underneath
 * - Cooperative scheduling for heavy/bulk ops
 */

'use strict';
// resources/assets/js/reactive/libs/cache.js

import { createIDBDriver } from "./storage.js";
import { createCache as _createCache } from "./create-cache.js";
import { resource as _resource, dehydrate as _dehydrateResource, rehydrate as _rehydrateResource, useResourcePlugin } from "./resource.js";
import { createReactiveMap } from "./reactive-map.js";
import { createOfflineQueue } from "./offline-queue.js";
import { createObserverBus, createCacheObserver } from "./cache-observer.js";
// FIX: Using standard hyphen here



/** @typedef {'microtask'|'raf'|'idle'} ScheduleMode */

/**
 * @typedef {Object} CachePolicy
 * @property {number} [ttl]                  // ms; 0=no cache
 * @property {number|boolean} [swr]          // ms or true → ttl/2
 * @property {number} [dedupeMs]             // in-flight coalescing window
 * @property {{count:number, baseMs:number, jitter:boolean}} [retry]
 * @property {number} [maxSize]              // entries; 0=unbounded
 * @property {number} [maxBytes]             // soft memory budget (approx)
 * @property {boolean|{ throttleMs?: number }} [persist]
 * @property {boolean} [crossTab]            // broadcast invalidations/writes
 * @property {boolean} [optimistic]
 * @property {{ user?:ScheduleMode, bg?:'raf'|'idle', sliceMs?:number }} [lanes]
 * @property {boolean} [staleOnFocus]
 * @property {boolean} [staleOnReconnect]
 */

/** @typedef {{ publish:(m:any)=>void, subscribe:(fn:(m:any)=>void)=>()=>void }} CrossTabAdapter */
/** @typedef {{ save:(key:string,snap:any)=>Promise<void>|void, load:(key:string)=>Promise<any>|any }} PersistenceAdapter */

// ─────────────────────────────────────────────────────────────────────────────
// Module state (no globals leaked)
// ─────────────────────────────────────────────────────────────────────────────
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const qMicro =
    typeof queueMicrotask === "function"
        ? queueMicrotask
        : (fn) =>
              Promise.resolve()
                  .then(fn)
                  .catch(() => {});

let _defaultCache = /** @type {ReturnType<typeof _createCache> | null} */ (null);
let _observer = /** @type {ReturnType<typeof createCacheObserver> | null} */ (null);

// Effective global policy (merged with per-namespace + per-call)
let _POLICY = /** @type {CachePolicy} */ ({
    ttl: 0,
    swr: 0,
    dedupeMs: 200,
    retry: { count: 0, baseMs: 250, jitter: true },
    maxSize: 1000,
    maxBytes: Infinity,
    persist: false,
    crossTab: false,
    optimistic: true,
    lanes: { user: "microtask", bg: "idle", sliceMs: 7 },
    staleOnFocus: true,
    staleOnReconnect: true,
});

const _NS_POLICIES = Object.create(null); // ns → CachePolicy (partial)

let _SCHED = { mode: /** @type {ScheduleMode} */ ("microtask"), sliceMs: 7, maxOpsPerTick: 1024 };

// Plugins (default cache scope)
const _PLUGINS = new Set(); // user plugins (index-level)
const _BUS = new Map(); // event name -> Set<fn>

// Adapters (optional)
let _PERSIST_ADAPTER = /** @type {PersistenceAdapter|null} */ (null);
let _CROSSTAB_ADAPTER = /** @type {CrossTabAdapter|null} */ (null);
let _xTabUnsub = null;

// Helpers
const now = () => (G.performance && typeof G.performance.now === "function" ? G.performance.now() : Date.now());

function yieldOnce(mode = _SCHED.mode) {
    if (mode === "raf" && typeof G.requestAnimationFrame === "function") return new Promise((r) => G.requestAnimationFrame(() => r()));
    if (mode === "idle" && typeof G.requestIdleCallback === "function") return new Promise((r) => G.requestIdleCallback(() => r(), { timeout: Math.max(4, Math.min(50, _SCHED.sliceMs)) }));
    return Promise.resolve(); // microtask
}

function toArray(x) {
    return Array.isArray(x) ? x : x == null ? [] : [x];
}
function isFn(v) {
    return typeof v === "function";
}

// minimal stable stringify (no cycles)
function stable(v) {
    if (v == null || typeof v !== "object") return String(v);
    if (Array.isArray(v)) return "[" + v.map(stable).join(",") + "]";
    const ks = Object.keys(v).sort();
    const body = ks.map((k) => JSON.stringify(k) + ":" + stable(v[k])).join(",");
    return "{" + body + "}";
}

// Namespaced key normalization: always string for robustness
function nsKey(ns, key) {
    const ks = typeof key === "string" || typeof key === "number" || typeof key === "boolean" ? String(key) : stable(key);
    return ns ? `${ns}::${ks}` : ks;
}

function resolvePolicy(ns, override) {
    const base = _POLICY;
    const nsPol = ns ? _NS_POLICIES[ns] || {} : {};
    const merged = Object.assign({}, base, nsPol, override || {});
    if (merged.swr === true) merged.swr = (merged.ttl | 0) > 0 ? (merged.ttl | 0) >> 1 : 0;
    if (!merged.lanes) merged.lanes = { user: "microtask", bg: "idle", sliceMs: 7 };
    return merged;
}

function toCreateCacheOpts(pol) {
    return {
        ttl: pol.ttl | 0,
        swr: pol.swr | 0 || 0,
        dedupeInterval: pol.dedupeMs | 0 || 200,
        schedule: { mode: pol.lanes.user || "microtask", sliceMs: pol.lanes.sliceMs | 0 || 7 },
        persist: !!pol.persist,
        persistKey: "rnr-cache:default",
        broadcast: !!pol.crossTab,
        maxSize: pol.maxSize | 0 || 1000,
        maxBytes: Number.isFinite(pol.maxBytes) ? pol.maxBytes | 0 : Infinity,
        evictOnInit: true,
        offline: { queue: !!pol.optimistic },
        plugins: Array.from(_PLUGINS).map(pluginToInternal),
    };
}

// Map the external plugin to createCache’s internal hook names (best-effort).
function pluginToInternal(p) {
    return {
        onInit(ctx) {
            p.onInit && p.onInit(ctx);
        },
        onHit(ctx) {
            p.onRead && p.onRead(ctx);
        },
        onMiss(ctx) {
            p.onRead && p.onRead(Object.assign({ miss: true }, ctx));
        },
        onSet(ctx) {
            p.onWrite && p.onWrite(ctx);
        },
        onUpdate(ctx) {
            p.onWrite && p.onWrite(ctx);
        },
        onEvict(ctx) {
            p.onInvalidate && p.onInvalidate(ctx);
        },
        onError(e, ctx) {
            p.onError && p.onError(e, ctx);
        },
    };
}

function rebuildDefaultCache() {
    const prev = _defaultCache;
    const snap = prev && typeof prev.serialize === "function" ? prev.serialize() : null;
    // dispose old cross-tab subscription
    if (_xTabUnsub) {
        try {
            _xTabUnsub();
        } catch {}
        _xTabUnsub = null;
    }

    _defaultCache = _createCache(toCreateCacheOpts(resolvePolicy(null)));
    // hydrate cooperatively (sliced) if we had a snapshot
    if (snap) {
        try {
            _defaultCache.hydrate(snap);
            // plugin hook
            _PLUGINS.forEach((p) => p.onHydrate && p.onHydrate({ size: Array.isArray(snap.entries) ? snap.entries.length : 0 }));
        } catch {}
    }
    // observer for selector subscriptions
    try {
        _observer = createCacheObserver(_defaultCache, {
            schedule: _SCHED.mode,
            budgetMs: _SCHED.sliceMs,
            crossTab: _POLICY.crossTab ? { channel: "rnr-cache" } : false,
        });
    } catch {
        _observer = null;
    }

    // cross-tab adapter (optional additive layer)
    if (_CROSSTAB_ADAPTER && typeof _CROSSTAB_ADAPTER.subscribe === "function") {
        const id = Math.random().toString(36).slice(2, 10);
        _xTabUnsub = _CROSSTAB_ADAPTER.subscribe((msg) => {
            if (!msg || msg._from === id) return;
            try {
                if (msg.kind === "invalidate") _defaultCache.invalidate(msg.matcher);
                if (msg.kind === "revalidate") _defaultCache.invalidate(msg.matcher); // nudge
            } catch {}
            _PLUGINS.forEach((p) => p.onSync && p.onSync(Object.assign({ from: "adapter" }, msg)));
        });
    }
}

// ---- default cache lazy getter ------------------------------------------------
function ensureDefault() {
    if (_defaultCache) return _defaultCache;
    rebuildDefaultCache();
    return _defaultCache;
}

// ---- event bus (default cache scope) -----------------------------------------
function on(name, fn) {
    if (!_BUS.has(name)) _BUS.set(name, new Set());
    _BUS.get(name).add(fn);
    return () => off(name, fn);
}
function off(name, fn) {
    const s = _BUS.get(name);
    if (s) s.delete(fn);
}
function emit(name, payload) {
    const s = _BUS.get(name);
    if (!s) return;
    s.forEach((fn) => {
        try {
            fn(payload);
        } catch {}
    });
}

// ─────────────────────────────────────────────────────────────────────────────
// Public factories
// ─────────────────────────────────────────────────────────────────────────────

/** Create a new independent cache instance (advanced use). */
export function createCache(opts = {}) {
    return _createCache(opts);
}

/** Create a resource; alias `resource`. */
export const createResource = _resource;
export const resource = _resource; // alias

// ─────────────────────────────────────────────────────────────────────────────
// Default cache singleton + helpers
// ─────────────────────────────────────────────────────────────────────────────

/** Return the lazily-created default cache instance. */
export function getDefaultCache() {
    return ensureDefault();
}

/**
 * Configure the default cache. Safe to call multiple times.
 * Merges options into policy and (re)applies cooperatively.
 */
export function configureDefaultCache(opts = {}) {
    // Map common knobs straight into policy
    const p = Object.assign({}, _POLICY);
    if (typeof opts.ttl === "number") p.ttl = opts.ttl | 0;
    if (typeof opts.swr === "number" || opts.swr === true || opts.swr === false) p.swr = opts.swr === false ? 0 : opts.swr === true ? (p.ttl | 0) >> 1 : opts.swr | 0;
    if (typeof opts.dedupeInterval === "number") p.dedupeMs = opts.dedupeInterval | 0;
    if (opts.schedule && (opts.schedule.mode || opts.schedule.sliceMs != null)) {
        p.lanes = Object.assign({}, p.lanes, { user: opts.schedule.mode || p.lanes.user, sliceMs: opts.schedule.sliceMs | 0 || p.lanes.sliceMs });
    }
    if (opts.persist != null) p.persist = !!opts.persist;
    if (opts.broadcast != null) p.crossTab = !!opts.broadcast;
    if (opts.maxSize != null) p.maxSize = opts.maxSize | 0;
    if (opts.maxBytes != null) p.maxBytes = Number.isFinite(opts.maxBytes) ? opts.maxBytes | 0 : Infinity;
    if (opts.offline && typeof opts.offline === "object") p.optimistic = !!opts.offline.queue;
    if (opts.staleOnFocus != null) p.staleOnFocus = !!opts.staleOnFocus;
    if (opts.staleOnReconnect != null) p.staleOnReconnect = !!opts.staleOnReconnect;

    _POLICY = p;
    if (_defaultCache) rebuildDefaultCache();
}

/** Set/merge global or per-namespace policy. */
export function setPolicy(policy = {}, ns = null) {
    if (ns) _NS_POLICIES[ns] = Object.assign({}, _NS_POLICIES[ns] || {}, policy);
    else _POLICY = Object.assign({}, _POLICY, policy);
    if (_defaultCache) rebuildDefaultCache();
}

/** Get effective policy (global or for a namespace). */
export function getPolicy(ns = null) {
    return Object.assign({}, resolvePolicy(ns));
}

/** Configure cooperative scheduler used by this facade for bulk ops. */
export function configureScheduler({ mode, sliceMs, maxOpsPerTick } = {}) {
    if (mode === "raf" || mode === "idle" || mode === "microtask") _SCHED.mode = mode;
    if (typeof sliceMs === "number" && sliceMs > 0) _SCHED.sliceMs = sliceMs | 0;
    if (typeof maxOpsPerTick === "number" && maxOpsPerTick > 0) _SCHED.maxOpsPerTick = maxOpsPerTick | 0;
    if (_defaultCache) rebuildDefaultCache(); // keep observer lanes in sync
}

// ─────────────────────────────────────────────────────────────────────────────
// Default cache ops (thin hot paths + plugins + bus)
// ─────────────────────────────────────────────────────────────────────────────

export async function prefetch(key, fetcher, opts = {}) {
    const c = ensureDefault();
    const pol = resolvePolicy(null);
    _PLUGINS.forEach((p) => p.onFetchStart && p.onFetchStart({ key }));
    emit("fetch:start", { key });
    const pr = c.prefetch(key, fetcher, { ttl: opts.ttl | 0 || pol.ttl | 0, reason: opts.reason || "prefetch" });
    try {
        const v = await pr;
        _PLUGINS.forEach((p) => p.onFetchEnd && p.onFetchEnd({ key, ok: true }));
        emit("fetch:end", { key, ok: true });
        return v;
    } catch (e) {
        _PLUGINS.forEach((p) => p.onFetchEnd && p.onFetchEnd({ key, ok: false, error: e }));
        _PLUGINS.forEach((p) => p.onError && p.onError(e, { where: "prefetch", key }));
        emit("fetch:end", { key, ok: false, error: e });
        throw e;
    }
}

export function get(key) {
    const c = ensureDefault();
    const v = c.get(key); // O(1) via ReactiveMap.get
    _PLUGINS.forEach((p) => p.onRead && p.onRead({ key, hit: v !== undefined }));
    return v;
}

export function set(key, value, meta) {
    const c = ensureDefault();
    c.set(key, value, meta);
    _PLUGINS.forEach((p) => p.onWrite && p.onWrite({ key }));
    emit("write", { key });
}

export async function mutate(key, updaterOrValue, meta = {}) {
    const c = ensureDefault();
    const ret = await c.mutate(key, updaterOrValue, meta);
    _PLUGINS.forEach((p) => p.onWrite && p.onWrite({ key, kind: "mutate" }));
    emit("mutate", { key });
    return ret;
}

/** Invalidate by key, tag, or predicate; returns count (best-effort). */
export function invalidate(arg) {
    const c = ensureDefault();
    const n = c.invalidate(arg);
    // broadcast via optional adapter
    if (_CROSSTAB_ADAPTER) {
        try {
            _CROSSTAB_ADAPTER.publish({ kind: "invalidate", matcher: arg });
        } catch {}
    }
    _PLUGINS.forEach((p) => p.onInvalidate && p.onInvalidate({ matcher: arg, count: n }));
    emit("invalidate", { matcher: arg, count: n });
    return n;
}

/** Bulk invalidate; sliced + cooperative. */
export async function invalidateMany(input) {
    const c = ensureDefault();
    let total = 0;
    const spec = Array.isArray(input) ? { keys: input } : input || {};
    const keys = toArray(spec.keys);
    const tags = toArray(spec.tags);
    const pred = spec.predicate;

    let ops = 0;
    for (let i = 0; i < keys.length; i++) {
        total += c.invalidate(keys[i]);
        if (++ops >= _SCHED.maxOpsPerTick) {
            ops = 0;
            await yieldOnce();
        }
    }
    for (let i = 0; i < tags.length; i++) {
        total += c.invalidate(String(tags[i]));
        if (++ops >= _SCHED.maxOpsPerTick) {
            ops = 0;
            await yieldOnce();
        }
    }
    if (isFn(pred)) total += c.invalidate(pred);

    if (_CROSSTAB_ADAPTER && (keys.length || tags.length || pred)) {
        try {
            _CROSSTAB_ADAPTER.publish({ kind: "invalidate", matcher: spec });
        } catch {}
    }
    _PLUGINS.forEach((p) => p.onInvalidate && p.onInvalidate({ matcher: spec, count: total }));
    emit("invalidate", { matcher: spec, count: total });
    return total;
}

/**
 * Subscribe to cache changes.
 * - key/glob/prefix {tag} or predicate → cb({key,value})
 * - selectorFn(get) → derivedValue; cb(derivedValue)
 */
export function subscribe(target, cb, opts = {}) {
    const c = ensureDefault();
    // selector
    if (isFn(target) && isFn(cb)) {
        if (_observer) {
            const sel = _observer.select(target, opts && opts.deps, { lane: (opts && opts.lane) || "normal", structural: !!(opts && opts.structural) });
            let stop = sel.subscribe((v) => {
                try {
                    cb(v);
                } catch {}
            });
            return () => {
                try {
                    stop();
                } catch {}
            };
        }
    }
    // patterns (glob/prefix/tag/predicate) or exact key
    if (typeof c.subscribe === "function") {
        return c.subscribe(target, cb, opts);
    }
    // fallback: no-op unsubscriber
    return () => {};
}

// ─────────────────────────────────────────────────────────────────────────────
// SSR & persistence (default cache)
// ─────────────────────────────────────────────────────────────────────────────

/** Minimal serializable snapshot of the default cache (coarse). */
export function snapshot(opts = {}) {
    const c = ensureDefault();
    const snap = c.serialize(opts);
    if (_PERSIST_ADAPTER && opts && opts.persistKey) {
        // best-effort adapter save
        try {
            const r = _PERSIST_ADAPTER.save(String(opts.persistKey), snap);
            if (r && typeof r.then === "function") r.then(() => {}).catch(() => {});
        } catch {}
        _PLUGINS.forEach((p) => p.onPersist && p.onPersist({ size: Array.isArray(snap.entries) ? snap.entries.length : 0 }));
    }
    return snap;
}

/** Alias of snapshot() for SSR ergonomics. */
export const dehydrate = snapshot;

/** Hydrate a snapshot (cooperative, sliced). */
export async function hydrate(payload, opts = {}) {
    const c = ensureDefault();
    if (!payload && _PERSIST_ADAPTER && opts && opts.persistKey) {
        try {
            payload = await Promise.resolve(_PERSIST_ADAPTER.load(String(opts.persistKey)));
        } catch {}
    }
    if (payload) c.hydrate(payload); // underlying restore is sliced
    _PLUGINS.forEach((p) => p.onHydrate && p.onHydrate({ size: payload && Array.isArray(payload.entries) ? payload.entries.length : 0 }));
    emit("hydrate", { size: payload && Array.isArray(payload.entries) ? payload.entries.length : 0 });
}

// ─────────────────────────────────────────────────────────────────────────────
// Tags / namespaces
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Add tags to existing keys. NOTE: implemented via set() which resets TTL
 * to policy TTL (we cannot mutate tags without touching TTL via current store).
 */
export async function tag(keys, tags) {
    const c = ensureDefault();
    const list = toArray(keys);
    const tlist = toArray(tags).map(String);
    let i = 0;
    while (i < list.length) {
        const start = now();
        do {
            const k = list[i++];
            const v = c.peek ? c.peek(k) : c.get(k);
            if (v !== undefined) c.set(k, v, { tags: tlist });
        } while (i < list.length && now() - start < _SCHED.sliceMs);
        if (i < list.length) await yieldOnce();
    }
}

/** Remove tags by writing back without them (best-effort; TTL reset caveat). */
export async function untag(keys /* ignored tags param for now */, _tags) {
    const c = ensureDefault();
    const list = toArray(keys);
    let i = 0;
    while (i < list.length) {
        const start = now();
        do {
            const k = list[i++];
            const v = c.peek ? c.peek(k) : c.get(k);
            if (v !== undefined) c.set(k, v, { tags: [] });
        } while (i < list.length && now() - start < _SCHED.sliceMs);
        if (i < list.length) await yieldOnce();
    }
}

/** Invalidate by tag (leverages underlying tag index). */
export function invalidateTag(tagName) {
    return invalidate(String(tagName));
}

/** Create a namespaced facade (string prefix). */
export function withNamespace(ns) {
    const api = {
        prefetch: (key, fetcher, opts) => prefetch(nsKey(ns, key), fetcher, opts),
        get: (key) => get(nsKey(ns, key)),
        set: (key, value, meta) => set(nsKey(ns, key), value, meta),
        mutate: (key, u, meta) => mutate(nsKey(ns, key), u, meta),
        invalidate: (x) => (typeof x === "function" ? invalidate((k) => String(k).startsWith(ns + "::") && x(k)) : invalidate(typeof x === "string" ? `${ns}::${x}` : x)),
        subscribe: (t, cb, opts) => (typeof t === "function" ? subscribe((get) => t((k) => get(nsKey(ns, k))), cb, opts) : subscribe(typeof t === "string" ? `${ns}::${t}` : t, cb, opts)),
        tag: (keys, tags) =>
            tag(
                toArray(keys).map((k) => nsKey(ns, k)),
                tags
            ),
        untag: (keys, tags) =>
            untag(
                toArray(keys).map((k) => nsKey(ns, k)),
                tags
            ),
        invalidateTag: (tagName) => invalidateTag(String(tagName)), // tags are global names
        setPolicy: (p) => setPolicy(p, ns),
        getPolicy: () => getPolicy(ns),
    };
    return api;
}

// ─────────────────────────────────────────────────────────────────────────────
// Plugins & adapters (default cache scope)
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Register a cache plugin for the default cache.
 * Hooks: onInit,onRead,onWrite,onFetchStart,onFetchEnd,onInvalidate,onPersist,onHydrate,onSync,onError
 * Returns a disposer that removes the plugin (rebuilds default cache to bind).
 */
export function useCachePlugin(plugin) {
    if (!plugin || typeof plugin !== "object") return () => {};
    _PLUGINS.add(plugin);
    if (_defaultCache) rebuildDefaultCache();
    return () => {
        _PLUGINS.delete(plugin);
        if (_defaultCache) rebuildDefaultCache();
    };
}

/** Event bus helpers (default cache scope). */
export { on, off, emit };

/** Register a persistence adapter (optional, additive). */
export function registerPersistenceAdapter(adapter) {
    _PERSIST_ADAPTER = adapter || null;
}

/** Register a cross-tab adapter (optional, additive). */
export function registerCrossTabAdapter(adapter) {
    _CROSSTAB_ADAPTER = adapter || null;
    if (_defaultCache) rebuildDefaultCache(); // (re)wire subscription
}

// ─────────────────────────────────────────────────────────────────────────────
// Back‑compat re‑exports (unchanged contracts; additive only)
// ─────────────────────────────────────────────────────────────────────────────

export {
    idbPersistence,
    configureIDBScheduler,
    estimateIDBUsage,
    compactIDB,
    sweepExpired,
    listIDBKeys,
    exportIDBSnapshot,
    importIDBSnapshot,
    onIDBBroadcast,
    createIDBDriver // legacy
// FIX: Using standard hyphen here
} from "./storage.js";

// FIX: Kept 'rehydrate' helper, removed duplicates of 'resource' and 'dehydrate'
export { rehydrate, useResourcePlugin } from "./resource.js";

export { createObserverBus, createReactiveMap, createOfflineQueue, createCacheObserver };
