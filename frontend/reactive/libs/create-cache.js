/* eslint-env es2020, browser, node */
/**
 * //resources/assets/js/reactive/libs/create-cache.js
 * -----------------------------------------------------------------------------
 * RawNode-Reactive cache factory
 *
 * UPDATED: v2 – non‑blocking + SWR + persistence + cross‑tab + plugins +
 * dedupe + resource wrapper + offline‑safe optimistic mutation.
 */

import { signal, computed, batch, untrack } from "./reactivity.js"; // fine‑grained signals

// FIX: This must import from reactive-map.js, NOT persistence-idb.js
import { createReactiveMap, resource as rxResource } from "./reactive-map.js"; 

import { createOfflineQueue } from "./offline-queue.js"; // ALO/backoff, sliced drain, persistence

/** @typedef {'microtask'|'raf'|'idle'} ScheduleMode */
/** @template T @typedef {(() => T) & { set(next: T | ((prev: T) => T)): void }} Signal */

/**
 * @template K
 * @typedef {K extends Array<any> ? K : K extends object ? K : (string|number|boolean|symbol|null|undefined)} Key
 */

/**
 * @typedef {Object} CacheOptions
 * @property {(a:any,b:any)=>boolean} [keyEq]
 * @property {(key:any)=>string} [hash]
 * @property {number} [ttl]                 // ms, default 0
 * @property {number} [swr]                 // ms, serve stale & revalidate
 * @property {boolean} [staleOnFocus]       // default true
 * @property {boolean} [staleOnReconnect]   // default true
 * @property {number} [dedupeInterval]      // ms, default 200
 * @property {{ mode?:ScheduleMode, sliceMs?:number }} [schedule]
 * @property {boolean} [persist]            // default false
 * @property {string}  [persistKey]         // logical namespace for persistence + cross-tab
 * @property {boolean} [broadcast]          // default false (BroadcastChannel/localStorage events)
 * @property {number}  [maxSize]            // LRU capacity; default 1000
 * @property {number}  [maxBytes]           // soft memory budget (estimated)
 * @property {boolean} [evictOnInit]        // prune expired on boot; default true
 * @property {{ queue?: boolean, retry?: { backoff?:'backoff'|'fixed', baseMs?:number, maxMs?:number } }} [offline]
 * @property {Array<CachePlugin>} [plugins]
 * @property {(err:any, ctx:any)=>void} [onError]
 *
 * // Backwards‑compat (keep legacy names):
 * @property {number} [max]                 // legacy -> maxSize
 * @property {boolean} [persistent]         // legacy -> persist
 * @property {string}  [namespace]          // legacy -> persistKey
 * @property {ScheduleMode} [scheduleMode]  // legacy -> schedule.mode
 */

/**
 * @typedef {Object} CachePlugin
 * @property {string} name
 * @property {(ctx:any)=>void} [onInit]
 * @property {(ctx:any)=>void} [onFetchStart]
 * @property {(ctx:any)=>void} [onFetchEnd]
 * @property {(ctx:any)=>void} [onHit]
 * @property {(ctx:any)=>void} [onMiss]
 * @property {(ctx:any)=>void} [onSet]
 * @property {(ctx:any)=>void} [onEvict]
 * @property {(ctx:any)=>void} [onPersistRead]
 * @property {(ctx:any)=>void} [onPersistWrite]
 * @property {(error:any, ctx:any)=>void} [onError]
 */

// ──────────────────────────────────────────────────────────────────────────────
// Small env guards
// ──────────────────────────────────────────────────────────────────────────────
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_BC = typeof G.BroadcastChannel === "function";
const HAS_LS = typeof G.localStorage !== "undefined" && !!G.localStorage;

// ──────────────────────────────────────────────────────────────────────────────
// Helpers (local, zero-dep)
// ──────────────────────────────────────────────────────────────────────────────
function clamp(n, lo, hi) {
    return n < lo ? lo : n > hi ? hi : n;
}
function isFn(v) {
    return typeof v === "function";
}
function nowMs() {
    return G.performance && typeof G.performance.now === "function" ? G.performance.now() : Date.now();
}

/**
 * Cache internals must never inherit the dependency-tracking context of the
 * application effect that called get()/set()/mutate(). The cache exposes
 * select() for intentional reactive reads; every other operation is an
 * imperative snapshot or mutation boundary.
 */
function withoutTracking(callback) {
    return typeof untrack === "function" ? untrack(callback) : callback();
}

function readMetric(metric) {
    return withoutTracking(() => metric());
}

function updateMetric(metric, updater) {
    return withoutTracking(() => {
        const previous = metric();
        const next = typeof updater === "function" ? updater(previous) : updater;
        metric.set(next);
        return next;
    });
}

/** Stable, deterministic, order-aware serialization that tolerates cycles. */
function stableStringify(value) {
    const seen = new WeakMap();
    let id = 1;
    function helper(v) {
        const t = typeof v;
        if (v === null || t === "number" || t === "boolean") return JSON.stringify(v);
        if (t === "string") return `"${v}"`;
        if (t === "bigint") return `"${v.toString()}n"`;
        if (t === "symbol") return `{"$sym":"${String(v.description || "")}"}`;
        if (t === "function") return `{"$fn":"${v.name || "fn"}"}`;
        if (Array.isArray(v)) return `[${v.map(helper).join(",")}]`;
        if (t === "object") {
            if (seen.has(v)) return `{"$ref":${seen.get(v)}}`;
            seen.set(v, id++);
            const keys = Object.keys(v).sort();
            const body = keys.map((k) => `"${k}":${helper(v[k])}`).join(",");
            return `{${body}}`;
        }
        try {
            return JSON.stringify(String(v));
        } catch {
            return `"${String(v)}"`;
        }
    }
    return helper(value);
}
/** Default hash: primitives tagged, arrays/objects via stable stringify. */
function defaultHash(key) {
    const t = typeof key;
    if (key == null) return `${t}:null`;
    if (t === "string") return `s:${key}`;
    if (t === "number") return `n:${key}`;
    if (t === "boolean") return `b:${key ? 1 : 0}`;
    if (t === "bigint") return `g:${key.toString()}`;
    if (t === "symbol") return `y:${String(key.description || "")}`;
    if (Array.isArray(key)) return `a:${stableStringify(key)}`;
    if (t === "object") return `o:${stableStringify(key)}`;
    return `${t}:${String(key)}`;
}
/** Default keyEq: arrays shallow-equal else referential/primitive equality. */
function defaultKeyEq(a, b) {
    if (Array.isArray(a) && Array.isArray(b)) {
        if (a.length !== b.length) return false;
        for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return false;
        return true;
    }
    return a === b;
}
/** Byte estimator (safe; no structured-clone) */
function sizeOf(obj) {
    try {
        if (typeof obj === "string") return obj.length;
        if (obj && typeof obj.byteLength === "number") return obj.byteLength;
        return JSON.stringify(obj).length;
    } catch {
        return 0;
    }
}
/** Glob '*' → fast RegExp */
function globToRe(glob) {
    const s = String(glob)
        .replace(/[.+^${}()|[\]\\]/g, "\\$&")
        .replace(/\*/g, ".*?");
    return new RegExp("^" + s + "$");
}
/** Tiny plugin bus (never throws) */
function createPluginBus(list) {
    const plugs = Array.isArray(list) ? list.slice() : [];
    return {
        use(p) {
            if (p && typeof p === "object") plugs.push(p);
            return () => {
                const i = plugs.indexOf(p);
                if (i >= 0) plugs.splice(i, 1);
            };
        },
        call(name, ...args) {
            for (let i = 0; i < plugs.length; i++) {
                const fn = plugs[i] && plugs[i][name];
                if (typeof fn === "function") {
                    try {
                        const r = fn(...args);
                        if (r === false) return false;
                    } catch {}
                }
            }
            return true;
        },
    };
}

// ──────────────────────────────────────────────────────────────────────────────
// Factory
// ──────────────────────────────────────────────────────────────────────────────

/**
 * Create an advanced cache.
 * @param {CacheOptions} [opts]
 */
export function createCache(opts = {}) {
    // UPDATED: normalize options (preserve legacy names)
    const _opts = Object.assign({}, opts);
    if (_opts.max != null && _opts.maxSize == null) _opts.maxSize = _opts.max; // legacy
    if (_opts.persistent != null && _opts.persist == null) _opts.persist = _opts.persistent; // legacy
    if (_opts.namespace && !_opts.persistKey) _opts.persistKey = _opts.namespace; // legacy
    if (_opts.scheduleMode && (!_opts.schedule || !_opts.schedule.mode)) {
        _opts.schedule = Object.assign({}, _opts.schedule || {}, { mode: _opts.scheduleMode }); // legacy
    }

    const policy = {
        keyEq: _opts.keyEq || defaultKeyEq,
        hash: _opts.hash || defaultHash,
        ttl: _opts.ttl | 0 || 0,
        swr: _opts.swr | 0 || 0,
        staleOnFocus: _opts.staleOnFocus !== false,
        staleOnReconnect: _opts.staleOnReconnect !== false,
        dedupeInterval: _opts.dedupeInterval | 0 || 200,
        schedule: {
            mode: (_opts.schedule && _opts.schedule.mode) || "microtask",
            sliceMs: clamp((_opts.schedule && _opts.schedule.sliceMs) | 0 || 7, 3, 50),
        },
        persist: !!_opts.persist,
        persistKey: _opts.persistKey || "rnr-cache",
        broadcast: !!_opts.broadcast,
        maxSize: _opts.maxSize | 0 || 1000,
        maxBytes: Number.isFinite(_opts.maxBytes) ? _opts.maxBytes | 0 : Infinity,
        evictOnInit: _opts.evictOnInit !== false,
        offline: _opts.offline || { queue: false },
        plugins: Array.isArray(_opts.plugins) ? _opts.plugins.slice() : [],
        onError: isFn(_opts.onError)
            ? _opts.onError
            : (e) => {
                  try {
                      console.error("[cache]", e);
                  } catch {}
              },
    };

    // Effective policy signals (live view for devtools/overlays)
    const policySig = signal({
        ttl: policy.ttl,
        swr: policy.swr,
        dedupeInterval: policy.dedupeInterval,
        schedule: { mode: policy.schedule.mode, sliceMs: policy.schedule.sliceMs },
        maxSize: policy.maxSize,
        maxBytes: policy.maxBytes,
        persist: policy.persist,
        broadcast: policy.broadcast,
    });

    // Plugins
    const bus = createPluginBus(policy.plugins);
    bus.call("onInit", { policy: Object.assign({}, policy) });

    // Underlying ReactiveMap: does TTL/SWR/LRU/persist/x‑tab non‑blocking
    const rx = createReactiveMap([], {
        capacity: policy.maxSize,
        ttl: policy.ttl,
        swr: policy.swr,
        scheduler: { mode: policy.schedule.mode, sliceMs: policy.schedule.sliceMs, priority: "normal" },
        keyEq: policy.keyEq,
        hash: policy.hash,
        persist: policy.persist ? { driver: HAS_BC ? "idb" : "localStorage", key: policy.persistKey, throttleMs: 240 } : false,
        crossTab: policy.broadcast,
        metrics: true,
        onError: (e, ctx) => {
            policy.onError(e, ctx || {});
            bus.call("onError", e, ctx || {});
        },
    }); // See reactive-map features.

    // Stats (reactive)
    const hits = signal(0);
    const misses = signal(0);
    const evictions = signal(0);
    const expirations = signal(0);
    const revalidations = signal(0);
    const sets = signal(0);
    const updates = signal(0);
    const inflight = signal(0);
    const bytes = signal(0);
    const persistReads = signal(0);
    const persistWrites = signal(0);

    // Meta per key (hashed): refreshedAt/expiresAt/staleUntil/size/tags
    /** @type {Map<string,{ ts:number, ttl:number, swr:number, expiresAt:number, staleUntil:number, sizeBytes:number, tags?:string[] }>} */
    const meta = new Map();

    // Dedupe window for prefetch/refresh
    /** @type {Map<string,{ p:Promise<any>, at:number, ac:AbortController | null }>} */
    const dedupe = new Map();

    // Offline queue for optimistic writes (optional)
    const oq =
        policy.offline && policy.offline.queue
            ? createOfflineQueue({
                  namespace: "rnr-cache:" + policy.persistKey,
                  storage: policy.persist ? "indexeddb" : "memory",
                  mode: policy.schedule.mode,
                  sliceMs: policy.schedule.sliceMs,
              })
            : null; // feature present; guarded for SSR.

    // ---- ReactiveMap event taps → stats/meta/bytes
    rx.on("set", ({ key, value }) => {
        updateMetric(sets, (current) => current + 1);
        bus.call("onSet", { key });
        const h = policy.hash(key);
        const previous = meta.get(h);
        const sz = sizeOf(value);
        const ttl = policy.ttl | 0;
        const swr = policy.swr | 0;
        const ts = Date.now();
        meta.set(h, { ts, ttl, swr, expiresAt: ttl > 0 ? ts + ttl : 0, staleUntil: swr > 0 ? ts + ttl + swr : 0, sizeBytes: sz });
        const totalBytes = updateMetric(bytes, (current) => Math.max(0, current - (previous?.sizeBytes || 0) + sz));
        // Soft bytes cap eviction (oldest first)
        if (Number.isFinite(policy.maxBytes) && totalBytes > policy.maxBytes) evictByBytes();
    });
    rx.on("update", ({ key, value }) => {
        updateMetric(updates, (current) => current + 1);
        const h = policy.hash(key);
        const prev = meta.get(h);
        const sz = sizeOf(value);
        const ts = Date.now();
        meta.set(h, { ts, ttl: prev ? prev.ttl : policy.ttl, swr: prev ? prev.swr : policy.swr, expiresAt: prev && prev.ttl ? ts + prev.ttl : 0, staleUntil: prev && prev.swr ? ts + (prev.ttl | 0) + (prev.swr | 0) : 0, sizeBytes: sz });
        const totalBytes = updateMetric(bytes, (current) => Math.max(0, current - (prev?.sizeBytes || 0) + sz));
        if (Number.isFinite(policy.maxBytes) && totalBytes > policy.maxBytes) evictByBytes();
    });
    rx.on("delete", ({ key, prev }) => {
        const h = policy.hash(key);
        const m = meta.get(h);
        if (m) {
            updateMetric(bytes, (current) => Math.max(0, current - (m.sizeBytes | 0)));
            meta.delete(h);
        }
        updateMetric(evictions, (current) => current + 1);
        bus.call("onEvict", { key, prev });
    });
    rx.on("miss", ({ key }) => {
        updateMetric(misses, (current) => current + 1);
        bus.call("onMiss", { key });
    });
    rx.on("revalidate", ({ key }) => {
        updateMetric(revalidations, (current) => current + 1);
    });
    rx.on("expire", ({ key }) => {
        updateMetric(expirations, (current) => current + 1);
    });

    // Persistence hooks (best effort snapshots around rx.persist)
    if (policy.persist) {
        // We don't get explicit notifications from rx; infer via toJSON/fromJSON boundaries.
        try {
            updateMetric(persistWrites, (current) => current);
        } catch {}
    }

    // Evict-on-init (expired first), sliced
    if (policy.evictOnInit) {
        clear("expired");
    }

    // Focus/online triggers (SWR-friendly): invalidate to nudge fetchers
    if (typeof addEventListener === "function") {
        if (policy.staleOnFocus) {
            addEventListener("visibilitychange", () => {
                if (document.visibilityState === "visible") rx.invalidate(() => true);
            });
            addEventListener("focus", () => rx.invalidate(() => true));
        }
        if (policy.staleOnReconnect) {
            addEventListener("online", () => rx.invalidate(() => true));
        }
    }

    // ───────────────────────────────────────────────────────────────────────────
    // Core operations
    // ───────────────────────────────────────────────────────────────────────────

    /** LRU-safe: bump recency and apply TTL/SWR – delegated to rx.get(). */
    function get(key, _opts) {
        return withoutTracking(() => {
            const v = rx.get(key);
            if (v !== undefined) {
                updateMetric(hits, (current) => current + 1);
                bus.call("onHit", { key, value: v });
                return v;
            }
            // If expired and SWR>0, rx.get() already queued revalidate and returned undefined.
            return undefined;
        });
    }



    function has(key, _opts) {
        return withoutTracking(() => rx.get(key) !== undefined);
    }




    

    /** Peek without LRU touch: read per-key signal value. */
    function peek(key) {
        return withoutTracking(() => rx.select(key)());
    }

    /** Upsert with optional meta { tags } – resets timers. */
    function set(key, value, metaOpt = {}) {
        return withoutTracking(() => {
            const ttl = metaOpt && metaOpt.ttl != null ? metaOpt.ttl | 0 : policy.ttl;
            const tags = metaOpt && Array.isArray(metaOpt.tags) ? metaOpt.tags : undefined;
            rx.set(key, value, { ttl, tags });
            return api;
        });
    }

    /** Optimistic mutation with optional remote effect + conflict policy. */
    async function mutate(key, updater, metaOpt = {}) {
        const prev = peek(key);
        const optimistic = isFn(updater) ? updater(prev) : updater;
        set(key, optimistic, metaOpt);

        const remote = metaOpt && isFn(metaOpt.remote) ? metaOpt.remote : null;
        if (!remote) return optimistic;

        const policyKind = (metaOpt && metaOpt.conflict) || "server-wins";
        const applyServer = (serverVal) => {
            if (policyKind === "client-wins") return; // keep optimistic
            if (policyKind === "merge" && isFn(metaOpt.merge)) {
                try {
                    set(key, metaOpt.merge(prev, optimistic, serverVal), metaOpt);
                    return;
                } catch {}
            }
            set(key, serverVal, metaOpt);
        };

        // Dispatch immediately or queue if offline/backpressure
        const run = async () => {
            try {
                const sv = await remote(optimistic, prev);
                applyServer(sv);
                return { ok: true, value: sv };
            } catch (e) {
                if (metaOpt.rollbackOnError !== false) set(key, prev, metaOpt);
                policy.onError(e, { phase: "mutate" });
                bus.call("onError", e, { phase: "mutate", key });
                return { ok: false, error: e };
            }
        };

        if (oq && policy.offline.queue === true) {
            // enqueue as custom job
            await oq.enqueue({
                kind: "custom",
                payload: { type: "cache:mutate", key, optimistic, prev },
                meta: {
                    priority: "normal",
                    dedupeKey: JSON.stringify(["mut", policy.hash(key)]),
                    backoff: { baseMs: clamp((policy.offline.retry && policy.offline.retry.baseMs) | 0 || 500, 100, 5000), factor: 2, jitter: [50, 200] },
                },
            });
            // Execute side‑car now as well; if offline, oq dispatcher will retry later
            return run();
        }
        return run();
    }

    /** Invalidate by key | tag | predicate; returns count. */
    function invalidate(arg) {
        return withoutTracking(() => rx.invalidate(arg));
    }

    /**
     * Prefetch/Revalidate with dedupe window. If `fetcher` not provided, will
     * reuse a previously bound fetcher or throw if none known.
     * @param {any} key
     * @param {(signal?:AbortSignal)=>Promise<any>} [fetcher]
     * @param {{ ttl?:number, reason?:string }} [opts]
     */
    function prefetch(key, fetcher, opts) {
        const h = policy.hash(key);
        const t0 = Date.now();
        const existing = dedupe.get(h);
        if (existing && t0 - existing.at < policy.dedupeInterval) return existing.p;

        const ac = new (typeof AbortController !== "undefined"
            ? AbortController
            : function () {
                  this.abort = function () {};
                  this.signal = {};
              })();
        updateMetric(inflight, (current) => current + 1);
        bus.call("onFetchStart", { key, reason: (opts && opts.reason) || "prefetch" });

        // Wire SWR background via reactive-map too (bind if provided)
        const unbind = fetcher ? rx.bindFetcher(key, (s) => fetcher(s)) : null; // background SWR path

        const run = (fetcher || (() => Promise.reject(new Error("no_fetcher"))))(ac.signal)
            .then((val) => {
                const ttl = opts && opts.ttl != null ? opts.ttl | 0 : policy.ttl;
                rx.set(key, val, { ttl });
                return val;
            })
            .finally(() => {
                updateMetric(inflight, (current) => Math.max(0, current - 1));
                bus.call("onFetchEnd", { key, durationMs: Date.now() - t0 });
                dedupe.delete(h);
                if (unbind)
                    try {
                        unbind();
                    } catch {}
            });
        dedupe.set(h, { p: run, at: t0, ac });
        return run;
    }

    /** Resource handle (SWR) with Suspense-style read() and controls. */
    function makeResource(fetcher, cfg = {}) {
        const key = cfg.key;
        const ttl = cfg.ttl | 0 || policy.ttl;
        const swr = cfg.swr | 0 || policy.swr;

        // Delegate storage to shared rx; add SWR fetch binding
        const data = rx.select(key);
        const error = signal(null);
        const status = signal("idle"); // 'idle'|'loading'|'success'|'error'|'refreshing'
        const refreshedAt = signal(0);
        const expiresAt = signal(0);
        const isStale = computed(() => {
            const ra = refreshedAt();
            if (!ra) return false;
            return ttl > 0 && Date.now() > ra + ttl;
        });

        let p = null;
        let ac = null;

        function setMetaAfterSet() {
            const h = policy.hash(key);
            const m = meta.get(h);
            if (m) {
                refreshedAt.set(m.ts);
                expiresAt.set(m.expiresAt | 0);
            }
        }

        async function run(reason) {
            if (p) return p;
            ac = new (typeof AbortController !== "undefined"
                ? AbortController
                : function () {
                      this.abort = function () {};
                      this.signal = {};
                  })();
            const first = data() === undefined;
            status.set(first ? "loading" : "refreshing");
            bus.call("onFetchStart", { key, reason: reason || (first ? "first" : "refresh") });
            updateMetric(inflight, (current) => current + 1);
            const t0 = Date.now();
            p = fetcher(ac.signal)
                .then((v) => {
                    rx.set(key, v, { ttl });
                    error.set(null);
                    status.set("success");
                    setMetaAfterSet();
                    return v;
                })
                .catch((e) => {
                    error.set(e);
                    status.set("error");
                    policy.onError(e, { phase: "resource" });
                    bus.call("onError", e, { phase: "resource", key });
                    throw e;
                })
                .finally(() => {
                    updateMetric(inflight, (current) => Math.max(0, current - 1));
                    bus.call("onFetchEnd", { key, durationMs: Date.now() - t0 });
                    p = null;
                    ac = null;
                });
            return p;
        }

        // SWR: bind fetcher so rx can revalidate in background when stale
        rx.bindFetcher(key, (s) => fetcher(s)); // revalidate events come from rx

        // Keep meta signals in sync whenever this key is set/updated
        rx.on("set", ({ key: k }) => {
            if (policy.keyEq(k, key)) setMetaAfterSet();
        });
        rx.on("update", ({ key: k }) => {
            if (policy.keyEq(k, key)) setMetaAfterSet();
        });

        function read() {
            const v = data();
            if (v === undefined) {
                // throw a promise for Suspense-style consumption
                const pr = run("read");
                throw pr;
            }
            const st = status();
            if (st === "error") throw error();
            return v;
        }
        function refresh(reason) {
            return run(reason || "manual");
        }
        function cancel() {
            try {
                ac && ac.abort();
            } catch {}
        }
        async function mutateRes(patch, mopts) {
            return mutate(key, patch, mopts);
        }
        function subscribe(cb) {
            if (!isFn(cb)) return () => {};
            let last = { data: data(), error: error(), status: status() };
            const unsub1 = rx.on("set", ({ key: k }) => {
                if (policy.keyEq(k, key)) {
                    const cur = { data: data(), error: error(), status: status() };
                    if (cur.data !== last.data || cur.error !== last.error || cur.status !== last.status) {
                        last = cur;
                        try {
                            cb(cur);
                        } catch {}
                    }
                }
            });
            const unsub2 = rx.on("update", ({ key: k }) => {
                if (policy.keyEq(k, key))
                    try {
                        cb({ data: data(), error: error(), status: status() });
                    } catch {}
            });
            const unsub3 = rx.on("delete", ({ key: k }) => {
                if (policy.keyEq(k, key))
                    try {
                        cb({ data: undefined, status: "idle" });
                    } catch {}
            });
            return () => {
                try {
                    unsub1();
                    unsub2();
                    unsub3();
                } catch {}
            };
        }

        return { data, error, status, refreshedAt, expiresAt, isStale, read, refresh, cancel, mutate: mutateRes, subscribe };
    }

    /** Subscribe to changes by exact key, glob pattern, or predicate. */
    function subscribe(pattern, cb) {
        const match = (k, v) => (typeof pattern === "function" ? !!pattern(k, v) : typeof pattern === "string" ? globToRe(pattern).test(String(k)) : policy.keyEq(k, pattern));

        const offs = [
            rx.on("set", ({ key, value }) => {
                if (match(key, value))
                    try {
                        cb({ type: "set", key, value });
                    } catch {}
            }),
            rx.on("update", ({ key, value }) => {
                if (match(key, value))
                    try {
                        cb({ type: "update", key, value });
                    } catch {}
            }),
            rx.on("delete", ({ key, prev }) => {
                if (match(key, prev))
                    try {
                        cb({ type: "delete", key, prev });
                    } catch {}
            }),
            rx.on("revalidate", ({ key, reason }) => {
                if (match(key, rx.get(key)))
                    try {
                        cb({ type: "revalidate", key, reason });
                    } catch {}
            }),
            rx.on("miss", ({ key }) => {
                if (match(key))
                    try {
                        cb({ type: "miss", key });
                    } catch {}
            }),
        ];
        return () => {
            offs.forEach((off) => {
                try {
                    off();
                } catch {}
            });
        };
    }

    /** Iterable (signal) of keys; alias kept simple. */
    function keys() {
        return rx.keys();
    }
    /** Reactive size signal (pass-through from rx). */
    const size = rx.size();

    /** Clear variants: 'all'|'expired'|'stale'|'memory' (memory=all here). */
    function clear(kind = "all") {
        if (kind === "all" || kind === "memory") {
            rx.clear();
            meta.clear();
            updateMetric(bytes, 0);
            return;
        }
        const t = Date.now();
        const ks = keys()();
        for (let i = 0; i < ks.length; i++) {
            const k = ks[i];
            const h = policy.hash(k);
            const m = meta.get(h);
            if (!m) continue;
            if (kind === "expired" && m.expiresAt && t > m.expiresAt) rx.delete(k);
            if (kind === "stale" && m.expiresAt && m.staleUntil && t > m.expiresAt && t <= m.staleUntil) rx.delete(k);
        }
    }

    /** SSR snapshot → compact JSON. */
    function serialize({ filter } = {}) {
        const snap = rx.toJSON(); // { version, entries:[primKey, value, meta] } :contentReference[oaicite:7]{index=7}
        if (isFn(filter)) {
            const kept = [];
            for (let i = 0; i < snap.entries.length; i++) {
                const e = snap.entries[i];
                if (filter(e[0], e[1], e[2])) kept.push(e);
            }
            return { v: snap.version, entries: kept };
        }
        return { v: snap.version, entries: snap.entries };
    }
    /** Hydrate from snapshot. */
    function hydrate(snap) {
        if (!snap || !Array.isArray(snap.entries)) return;
        rx.fromJSON({ version: snap.v, entries: snap.entries }, { sliced: true }); // sliced restore to avoid jank :contentReference[oaicite:8]{index=8}
    }

    /** Read-only policy+stats */
    const stats = {
        hits,
        misses,
        evictions,
        expirations,
        revalidations,
        inflight,
        bytes,
        persistReads,
        persistWrites,
        sets,
        updates,
    };
    const policyView = {
        value: policySig,
    };

    /** Soft bytes eviction (LRU first): consult rx.keys() order (oldest→newest). */
    function evictByBytes() {
        if (!Number.isFinite(policy.maxBytes)) return;
        const over = readMetric(bytes) - policy.maxBytes;
        if (over <= 0) return;
        let freed = 0;
        const ks = keys()();
        // rx maintains recency; first key is oldest (LRU)  :contentReference[oaicite:9]{index=9}
        for (let i = 0; i < ks.length && freed < over; i++) {
            const k = ks[i];
            const h = policy.hash(k);
            const m = meta.get(h);
            rx.delete(k);
            freed += (m && m.sizeBytes) | 0;
        }
    }

    // Public facade
    const api = {
        // sync-ish ops
        get,
        has,
        peek,
        set,
        mutate,
        invalidate,
        prefetch,
        keys,
        size,
        clear,
        // SWR "resource" (signal handle)
        resource: makeResource,
        // subscribers/plugins
        subscribe,
        // SSR
        serialize,
        hydrate,
        // live views
        policy: policyView,
        stats,
        // legacy aliases (keep BC)
        del: (k) => withoutTracking(() => rx.delete(k)),
        value: get,
        info: () => withoutTracking(() => ({ size: size(), keys: keys()() })),
        select: (k) => rx.select(k), // <--- ADD THIS LINE
    };

    return api;
}

/*──────────────────────────────────────────────────────────────────────────────*\
  Tiny IIFE/UMD attach (kept consistent with repo pattern)
\*──────────────────────────────────────────────────────────────────────────────*/
// (function attachGlobal(g, factory) {
//     if (!g) return;
//     const api = factory();
//     g.RawNodeReactiveCache = g.RawNodeReactiveCache || {};
//     if (!g.RawNodeReactiveCache.createCache) g.RawNodeReactiveCache.createCache = api.createCache;
// })(typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : this, () => ({ createCache }));

export default createCache;


