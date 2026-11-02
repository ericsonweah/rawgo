'use strict';


/* eslint-env es2020, browser, node */
// resources/assets/js/reactive/libs/reactive-map.js
// Build-free, zero-dependency. ESM by default; tiny IIFE wrapper at bottom.
//
// ReactiveMap: fine-grained, non-blocking, SWR cache with LRU, TTL, per-key signals,
// transactions, tag invalidation, persistence (IDB/localStorage), cross-tab sync, and
// helpers for fetch & channels.
//
// (c) 2025 RawNode contributors. MIT.

/**
 * @template T
 * @typedef {(() => T) & { set(next: T | ((prev: T) => T)): void }} Signal
 */

/**
 * @template K,V
 * @typedef {{
 *   capacity?: number,
 *   ttl?: number,
 *   swr?: number,
 *   scheduler?: { mode?: 'microtask'|'raf'|'idle', sliceMs?: number, priority?: 'high'|'normal'|'low' },
 *   keyEq?: (a:K, b:K) => boolean,
 *   hash?: (k:K) => string,
 *   persist?: boolean | { driver?: 'idb' | 'localStorage', key?: string, throttleMs?: number, version?: number },
 *   crossTab?: boolean,
 *   metrics?: boolean,
 *   onError?: (err:any, ctx?:any) => void,
 *   now?: () => number
 * }} ReactiveMapOptions
 */

/**
 * @template K,V
 * @typedef {{
 *   ttl?: number,
 *   tags?: string[]
 * }} SetOptions
 */

/**
 * @typedef {{
 *   type: 'set'|'update'|'delete'|'expire'|'evict'|'miss'|'revalidate',
 *   key: any,
 *   value?: any,
 *   prev?: any,
 *   reason?: string,
 *   at: number
 * }} ReactiveMapEvent
 */

import { signal, computed, effect, batch, untrack } from "./reactivity.js";
import { timeSlice, getHelpersPolicy, setHelpersPolicy, now as hrNow } from "./helpers.js";

/*───────────────────────────────────────────────────────────────────────────*\
  Small env & guards
\*───────────────────────────────────────────────────────────────────────────*/
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_BC = typeof G.BroadcastChannel === "function";
const HAS_LS = typeof G.localStorage !== "undefined" && !!G.localStorage;
const HAS_IDB = typeof indexedDB !== "undefined" && !!indexedDB;

const _now = (opts) => (opts && typeof opts.now === "function" ? opts.now() : hrNow());

/*───────────────────────────────────────────────────────────────────────────*\
  Helpers
\*───────────────────────────────────────────────────────────────────────────*/
function clamp(n, lo, hi) {
    return n < lo ? lo : n > hi ? hi : n;
}
function isFn(v) {
    return typeof v === "function";
}
function coerceMode(m) {
    return m === "raf" || m === "idle" ? m : "microtask";
}
function hashPrimitive(k) {
    const t = typeof k;
    if (k == null) return t + ":null";
    if (t === "string") return "s:" + k;
    if (t === "number") return "n:" + k;
    if (t === "boolean") return "b:" + (k ? 1 : 0);
    if (t === "bigint") return "g:" + k.toString();
    if (t === "symbol") return "y:" + String(k.description || "");
    return null;
}
const OBJ_IDS = typeof WeakMap === "function" ? new WeakMap() : null;
let OBJ_SEQ = 1;
function defaultHash(k) {
    const prim = hashPrimitive(k);
    if (prim != null) return prim;
    if (OBJ_IDS) {
        if (!OBJ_IDS.has(k)) OBJ_IDS.set(k, "o:" + OBJ_SEQ++);
        return OBJ_IDS.get(k);
    }
    // fallback: best-effort
    return "o:" + String(k);
}
function shallowEqual(a, b) {
    if (a === b) return true;
    if (!a || !b || typeof a !== "object" || typeof b !== "object") return false;
    const ka = Object.keys(a),
        kb = Object.keys(b);
    if (ka.length !== kb.length) return false;
    for (let i = 0; i < ka.length; i++) {
        const k = ka[i];
        if (a[k] !== b[k]) return false;
    }
    return true;
}

/*───────────────────────────────────────────────────────────────────────────*\
  Internal structures
\*───────────────────────────────────────────────────────────────────────────*/
/**
 * @template K,V
 * @param {Iterable<[K,V]> | Array<[K,V]>} [initialEntries=[]]
 * @param {ReactiveMapOptions<K,V>} [options={}]
 */
export function createReactiveMap(initialEntries = [], options = {}) {
    const cfg = Object.assign(
        {
            capacity: 0,
            ttl: 0,
            swr: 0,
            scheduler: { mode: "microtask", sliceMs: 7, priority: "normal" },
            keyEq: (a, b) => a === b,
            hash: defaultHash,
            persist: false,
            crossTab: false,
            metrics: false,
            onError: (e) => {
                try {
                    console.error("[reactive-map]", e);
                } catch {}
            },
            now: () => Date.now(),
        },
        options || {}
    );

    // Keep helpers scheduler in sync with provided policy (shared with DOM/router)
    try {
        setHelpersPolicy({ mode: coerceMode(cfg.scheduler && cfg.scheduler.mode), sliceMs: (cfg.scheduler && cfg.scheduler.sliceMs) | 0 || 7 });
    } catch {}

    /** @type {Map<string,{ k:K, v:V, ts:number, ttl:number, swr:number, tags:Set<string>, stale:boolean }>} */
    const store = new Map();
    /** Expiry index: hash -> expAt (ts+ttl); only when ttl>0 */
    const expiry = new Map(); // string -> number
    /** SWR index: hash -> swrUntil */
    const swrIndex = new Map();
    /** Per-key signals (hash -> Signal<V|undefined>) */
    const keySignals = new Map();
    /** Tag index: tag -> Set<hash> */
    const tagIndex = new Map();
    /** Fetchers & inflight revalidations */
    const fetchers = new Map(); // h -> (signal?:AbortSignal)=>Promise<V>
    const inflight = new Map(); // h -> Promise<any>
    /** Locks for atomic update per key */
    const locks = new Map(); // h -> Promise queue

    // Metrics (optional)
    const metrics = {
        hits: 0,
        misses: 0,
        evicts: 0,
        revalidations: 0,
        expirations: 0,
        set: 0,
        update: 0,
        _lat: [], // rolling sample
    };

    /** Subscription bus */
    const listeners = new Map(); // event -> Set<fn>
    function emit(ev /** @type {ReactiveMapEvent} */) {
        const s = listeners.get(ev.type);
        if (!s || s.size === 0) return;

        // Event subscribers are side-effect observers, not dependencies of the
        // mutation's caller. Running them untracked prevents listener internals
        // (metrics, stores, plugins, devtools) from being attached to an outer
        // user effect that happened to perform the map mutation.
        s.forEach((fn) => {
            try {
                untrack(() => fn(ev));
            } catch {}
        });
    }
    function on(event, handler) {
        if (!listeners.has(event)) listeners.set(event, new Set());
        const set = listeners.get(event);
        set.add(handler);
        return () => set.delete(handler);
    }

    /** Structural signals */
    const sizeSig = signal(0);
    const keysSig = signal(/** @type {readonly any[]} */ ([]));
    const valuesSig = signal(/** @type {readonly any[]} */ ([]));
    const entriesSig = signal(/** @type {readonly any[]} */ ([]));

    /** Invalidation set (hash keys marked to revalidate on next access) */
    const invalid = new Set();

    /** Broadcast channel for cross-tab (optional) */
    const bc =
        cfg.crossTab && (cfg.persist && typeof cfg.persist === "object" ? cfg.persist.key : "rnr-reactive-map")
            ? HAS_BC
                ? new BroadcastChannel("rnr-rxmap:" + String(cfg.persist && typeof cfg.persist === "object" ? cfg.persist.key : "default"))
                : null
            : null;
    const instanceId = Math.random().toString(36).slice(2);

    if (bc) {
        bc.onmessage = (e) => {
            const m = e && e.data;
            if (!m || m._from === instanceId) return;
            if (m.type === "set") {
                _setInternal(m.h, m.k, m.v, { ttl: m.ttl, tags: m.tags }, /*fromRemote*/ true);
            } else if (m.type === "del") {
                _deleteInternal(m.h, /*fromRemote*/ true);
            } else if (m.type === "clear") {
                _clearInternal(/*fromRemote*/ true);
            } else if (m.type === "expire") {
                _expireInternal(m.h, /*fromRemote*/ true);
            }
        };
    }

    // Persistence (optional)
    const persistOn = !!cfg.persist;
    const persistKind = typeof cfg.persist === "object" ? cfg.persist.driver || "localStorage" : "localStorage";
    const persistKey = typeof cfg.persist === "object" && cfg.persist.key ? String(cfg.persist.key) : "rnr-reactive-map";
    const persistThrottle = typeof cfg.persist === "object" && typeof cfg.persist.throttleMs === "number" ? cfg.persist.throttleMs : 240;
    let persistTimer = 0;
    let persisting = false;
    async function persistSave() {
        if (!persistOn) return;
        if (persisting) return;
        persisting = true;
        try {
            const snap = toJSON();
            if (persistKind === "localStorage" && HAS_LS) {
                try {
                    localStorage.setItem(persistKey, JSON.stringify(snap));
                } catch {}
            } else if (persistKind === "idb" && HAS_IDB) {
                // lazy import driver if present in same folder
                try {
                   
                    //const m = await import("./storage.js").catch(() => null);
                    // GOOD (Type the dash manually)
const m = await import("./storage.js").catch(() => null);
                    const driver = m && (m.createIDBDriver || m.default);
                    if (driver) {
                        const db = await driver({ dbName: "rnr-cache", storeName: "reactiveMap" });
                        await db.save(persistKey, snap);
                    }
                } catch {}
            }
        } finally {
            persisting = false;
        }
    }
    function persistSchedule() {
        if (!persistOn) return;
        try {
            if (persistTimer) clearTimeout(persistTimer);
        } catch {}
        persistTimer = setTimeout(() => {
            persistSave();
        }, persistThrottle | 0 || 200);
        persistTimer.unref?.();
    }
    async function persistLoad() {
        if (!persistOn) return;
        try {
            if (persistKind === "localStorage" && HAS_LS) {
                const raw = localStorage.getItem(persistKey);
                if (raw) {
                    const snap = JSON.parse(raw);
                    fromJSON(snap, { sliced: true });
                }
            } else if (persistKind === "idb" && HAS_IDB) {
                
               //const m = await import("./storage.js").catch(() => null);
               // GOOD (Type the dash manually)
const m = await import("./storage.js").catch(() => null);
                const driver = m && (m.createIDBDriver || m.default);
                if (driver) {
                    const db = await driver({ dbName: "rnr-cache", storeName: "reactiveMap" });
                    const snap = await db.load(persistKey);
                    if (snap) fromJSON(snap, { sliced: true });
                }
            }
        } catch (e) {
            cfg.onError && cfg.onError(e, { phase: "persistLoad" });
        }
    }

    /*───────────────────────────────────────────────────────────────────────────*\
    Signals per key (fine-grained)
  \*───────────────────────────────────────────────────────────────────────────*/
    function ensureKeySignal(h, initial) {
        let s = keySignals.get(h);
        if (!s) {
            s = signal(initial);
            keySignals.set(h, s);
        }
        return s;
    }

    function setStructuralSignals() {
        const arr = Array.from(store.values());
        sizeSig.set(arr.length);
        keysSig.set(arr.map((x) => x.k));
        valuesSig.set(arr.map((x) => x.v));
        entriesSig.set(arr.map((x) => [x.k, x.v]));
    }

    /*───────────────────────────────────────────────────────────────────────────*\
    Core mutations (internal helpers)
  \*───────────────────────────────────────────────────────────────────────────*/
    function _setInternal(h, key, value, opts, fromRemote = false) {
        const now = _now(cfg);
        const ttl = opts && opts.ttl != null ? Math.max(0, opts.ttl | 0) : cfg.ttl | 0;
        const swr = cfg.swr | 0;
        const rec = { k: key, v: value, ts: now, ttl, swr, tags: new Set(opts && Array.isArray(opts.tags) ? opts.tags : []), stale: false };
        // Map maintains recency order; delete+set bumps to MRU
        if (store.has(h)) store.delete(h);
        store.set(h, rec);
        if (ttl > 0) {
            expiry.set(h, now + ttl);
            if (swr > 0) swrIndex.set(h, now + ttl + swr);
        } else {
            expiry.delete(h);
            swrIndex.delete(h);
        }
        invalid.delete(h);
        // tags
        if (rec.tags.size) {
            rec.tags.forEach((t) => {
                if (!tagIndex.has(t)) tagIndex.set(t, new Set());
                tagIndex.get(t).add(h);
            });
        }
        ensureKeySignal(h, undefined).set(value);
        if (!fromRemote) {
            persistSchedule();
            if (bc)
                try {
                    bc.postMessage({ _from: instanceId, type: "set", h, k: key, v: value, ttl, tags: Array.from(rec.tags) });
                } catch {}
        }
        metrics.set++;
        emit({ type: "set", key, value, at: now });
    }

    function _deleteInternal(h, fromRemote = false) {
        const rec = store.get(h);
        if (!rec) return false;
        store.delete(h);
        expiry.delete(h);
        swrIndex.delete(h);
        invalid.delete(h);
        // tags
        if (rec.tags && rec.tags.size) {
            rec.tags.forEach((t) => {
                const set = tagIndex.get(t);
                if (set) {
                    set.delete(h);
                    if (set.size === 0) tagIndex.delete(t);
                }
            });
        }
        const s = keySignals.get(h);
        if (s) s.set(undefined);
        if (!fromRemote) {
            persistSchedule();
            if (bc)
                try {
                    bc.postMessage({ _from: instanceId, type: "del", h });
                } catch {}
        }
        emit({ type: "delete", key: rec.k, prev: rec.v, at: _now(cfg) });
        return true;
    }

    function _clearInternal(fromRemote = false) {
        store.clear();
        expiry.clear();
        swrIndex.clear();
        invalid.clear();
        tagIndex.clear();
        keySignals.forEach((s) => s.set(undefined));
        if (!fromRemote) {
            persistSchedule();
            if (bc)
                try {
                    bc.postMessage({ _from: instanceId, type: "clear" });
                } catch {}
        }
        emit({ type: "delete", key: undefined, reason: "clear", at: _now(cfg) });
    }

    function _expireInternal(h, fromRemote = false) {
        const rec = store.get(h);
        if (!rec) return false;
        _deleteInternal(h, fromRemote);
        metrics.expirations++;
        emit({ type: "expire", key: rec.k, prev: rec.v, at: _now(cfg) });
        if (!fromRemote && bc)
            try {
                bc.postMessage({ _from: instanceId, type: "expire", h });
            } catch {}
        return true;
    }

    function evictIfNeeded() {
        if (!cfg.capacity || cfg.capacity <= 0) return;
        while (store.size > cfg.capacity) {
            // Oldest entry is first in insertion order
            const oldestH = store.keys().next().value;
            const rec = store.get(oldestH);
            _deleteInternal(oldestH);
            metrics.evicts++;
            emit({ type: "evict", key: rec && rec.k, prev: rec && rec.v, reason: "lru", at: _now(cfg) });
        }
    }

    // Budgeted sweeper for TTL/SWR (resumable across ticks)
    let sweepScheduled = false;
    async function sweep() {
        if (sweepScheduled) return;
        sweepScheduled = true;
        const batchSizeMs = clamp((cfg.scheduler && cfg.scheduler.sliceMs) | 0 || 7, 3, 50);
        try {
            const keys = Array.from(expiry.keys());
            let i = 0;
            await timeSlice(
                function* stepper() {
                    const now = _now(cfg);
                    while (i < keys.length) {
                        const h = keys[i++];
                        const expAt = expiry.get(h);
                        const swrAt = swrIndex.get(h);
                        if (expAt == null) continue;
                        if (expAt <= now && (!swrAt || swrAt <= now)) {
                            _expireInternal(h);
                        } else if (expAt <= now && swrAt && swrAt > now) {
                            // stale but within SWR window → mark for background revalidate, keep value
                            invalid.add(h);
                            emit({ type: "revalidate", key: store.get(h)?.k, reason: "swr-window", at: now });
                            // do not delete; keep until SWR limit
                        }
                        // budget check happens by timeSlice wrapper
                        yield;
                    }
                },
                { sliceMs: batchSizeMs, mode: coerceMode(cfg.scheduler && cfg.scheduler.mode) }
            );
        } catch (e) {
            cfg.onError && cfg.onError(e, { phase: "sweep" });
        } finally {
            sweepScheduled = false;
        }
    }

    /*───────────────────────────────────────────────────────────────────────────*\
    Public surface
  \*───────────────────────────────────────────────────────────────────────────*/
    function get(key) {
        const h = cfg.hash(key);
        const rec = store.get(h);
        const now = _now(cfg);
        if (!rec) {
            metrics.misses++;
            emit({ type: "miss", key, at: now });
            return undefined;
        }
        // LRU touch
        store.delete(h);
        store.set(h, rec);
        // TTL/SWR checks
        const expAt = expiry.get(h);
        const swrAt = swrIndex.get(h);
        if (expAt != null && expAt <= now) {
            if (swrAt && swrAt > now) {
                // stale-while-revalidate
                scheduleRevalidate(h, "swr-get");
                metrics.hits++;
                return rec.v;
            }
            // hard expired
            _expireInternal(h);
            metrics.misses++;
            emit({ type: "miss", key, at: now });
            return undefined;
        }
        // invalidated by user
        if (invalid.has(h)) scheduleRevalidate(h, "invalid");
        metrics.hits++;
        return rec.v;
    }

    function set(key, value, opts) {
        const h = cfg.hash(key);
        batch(() => {
            const prev = store.get(h)?.v;
            _setInternal(h, key, value, opts);
            evictIfNeeded();
            setStructuralSignals();
            if (prev !== undefined) emit({ type: "update", key, value, prev, at: _now(cfg) });
        });
        return api;
    }

    function update(key, updater) {
        const h = cfg.hash(key);
        const run = async () => {
            const prevRec = store.get(h);
            const prev = prevRec ? prevRec.v : undefined;
            const next = updater(prev);
            _setInternal(h, key, next, { ttl: prevRec ? prevRec.ttl : undefined, tags: prevRec ? Array.from(prevRec.tags) : undefined });
            evictIfNeeded();
            setStructuralSignals();
            emit({ type: prevRec ? "update" : "set", key, value: next, prev, at: _now(cfg) });
        };
        // per-key queue (atomic)
        const pending = locks.get(h) || Promise.resolve();
        const next = pending.then(() => run()).catch(() => {}); // swallow
        locks.set(
            h,
            next.finally(() => {
                if (locks.get(h) === next) locks.delete(h);
            })
        );
        return api;
    }

    function del(key) {
        const h = cfg.hash(key);
        const ok = _deleteInternal(h);
        if (ok) setStructuralSignals();
        return ok;
    }

    function clear() {
        _clearInternal();
        setStructuralSignals();
    }

    function has(key) {
        return store.has(cfg.hash(key));
    }

    function size() {
        return sizeSig;
    }
    function keys() {
        return keysSig;
    }
    function values() {
        return valuesSig;
    }
    function entries() {
        return entriesSig;
    }

    function select(key) {
        const h = cfg.hash(key);
        const rec = store.get(h);
        return ensureKeySignal(h, rec ? rec.v : undefined);
    }

    function selectMany(keysLike) {
        const getKeys = typeof keysLike === "function" ? keysLike : () => keysLike;
        return computed(() => {
            const ks = getKeys() || [];
            const out = new Map();
            for (let i = 0; i < ks.length; i++) {
                const k = ks[i];
                const v = select(k)(); // depend on per-key signal
                if (v !== undefined) out.set(k, v);
            }
            return out;
        });
    }

    function selectByTag(tag) {
        // live signal of keys holding this tag
        const s = signal(/** @type {readonly any[]} */ ([]));
        // seed if present
        const set = tagIndex.get(tag);
        if (set) {
            const arr = Array.from(set.values())
                .map((h) => store.get(h)?.k)
                .filter((x) => x !== undefined);
            s.set(arr);
        }
        // subscribe to set/update/delete to keep membership live
        const off1 = on("set", ({ key }) => {
            const h = cfg.hash(key);
            if (store.get(h)?.tags?.has(tag)) {
                const cur = s();
                if (!cur.includes(key)) s.set(cur.concat([key]));
            }
        });
        const off2 = on("update", ({ key }) => {
            const h = cfg.hash(key);
            const hasTag = store.get(h)?.tags?.has(tag) === true;
            const cur = s();
            const idx = cur.indexOf(key);
            if (hasTag && idx === -1) s.set(cur.concat([key]));
            if (!hasTag && idx >= 0) s.set(cur.slice(0, idx).concat(cur.slice(idx + 1)));
        });
        const off3 = on("delete", ({ key }) => {
            const cur = s();
            const idx = cur.indexOf(key);
            if (idx >= 0) s.set(cur.slice(0, idx).concat(cur.slice(idx + 1)));
        });
        // lightweight disposer on GC: we can’t auto-unsub, but consumers can ignore
        return s;
    }

    function touch(key) {
        const h = cfg.hash(key);
        const rec = store.get(h);
        if (!rec) return;
        store.delete(h);
        store.set(h, rec);
    }

    function expire(key) {
        const h = cfg.hash(key);
        return _expireInternal(h);
    }

    function invalidate(arg) {
        let n = 0;
        const now = _now(cfg);
        if (typeof arg === "function") {
            for (const [h, rec] of store.entries()) {
                try {
                    if (arg(rec.k) === true) {
                        invalid.add(h);
                        expiry.set(h, Math.min(expiry.get(h) || Infinity, now - 1));
                        n++;
                    }
                } catch {}
            }
        } else if (store.has(cfg.hash(arg))) {
            const h = cfg.hash(arg);
            invalid.add(h);
            expiry.set(h, Math.min(expiry.get(h) || Infinity, now - 1));
            n++;
        } else if (typeof arg === "string") {
            const set = tagIndex.get(arg);
            if (set) {
                set.forEach((h) => {
                    invalid.add(h);
                    expiry.set(h, Math.min(expiry.get(h) || Infinity, now - 1));
                    n++;
                });
            }
        }
        if (n) sweep(); // opportunistic
        return n;
    }

    function transaction(fn) {
        // single downstream flush for structural signals
        return batch(() => {
            try {
                fn();
            } finally {
                setStructuralSignals();
            }
        });
    }

    function toJSON() {
        const entries = [];
        for (const [h, rec] of store.entries()) {
            // Only persist primitive keys by default; non-primitive keys serialize to their hash only.
            const prim = hashPrimitive(rec.k) != null ? rec.k : undefined;
            entries.push([prim, rec.v, { h, ts: rec.ts, ttl: rec.ttl, swr: rec.swr, tags: Array.from(rec.tags) }]);
        }
        return { version: 1, entries };
    }

    /**
     * @param {{version:number, entries:any[]}} snap
     * @param {{ sliced?: boolean }} [opts]
     */
    function fromJSON(snap, opts) {
        const sliceMode = opts && opts.sliced === true;
        if (!snap || !Array.isArray(snap.entries)) return;
        const applyOne = ([primKey, value, meta]) => {
            const key = primKey !== undefined ? primKey : meta && meta.h ? meta.h : undefined;
            const h = meta && meta.h ? meta.h : cfg.hash(key);
            _setInternal(h, key, value, { ttl: meta.ttl, tags: meta.tags || [] });
        };
        if (sliceMode) {
            // time-sliced restore to stay interactive
            const work = function* () {
                for (let i = 0; i < snap.entries.length; i++) {
                    applyOne(snap.entries[i]);
                    yield;
                }
            };
            timeSlice(work, { sliceMs: clamp((cfg.scheduler && cfg.scheduler.sliceMs) | 0 || 7, 3, 50), mode: coerceMode(cfg.scheduler && cfg.scheduler.mode) })
                .then(() => setStructuralSignals())
                .catch(() => setStructuralSignals());
        } else {
            for (let i = 0; i < snap.entries.length; i++) applyOne(snap.entries[i]);
            setStructuralSignals();
        }
    }

    function onEvent(event, handler) {
        return on(event, handler);
    }

    /*───────────────────────────────────────────────────────────────────────────*\
    Revalidation / fetch & channel helpers
  \*───────────────────────────────────────────────────────────────────────────*/
    function scheduleRevalidate(h, reason) {
        const f = fetchers.get(h);
        if (!f || inflight.has(h)) return;
        metrics.revalidations++;
        emit({ type: "revalidate", key: store.get(h)?.k, reason, at: _now(cfg) });
        const p = Promise.resolve()
            .then(() => f())
            .then((val) => {
                const rec = store.get(h);
                if (!rec) return; // might have been deleted
                _setInternal(h, rec.k, val, { ttl: rec.ttl, tags: Array.from(rec.tags) });
                setStructuralSignals();
            })
            .catch((e) => {
                cfg.onError && cfg.onError(e, { phase: "revalidate" });
            })
            .finally(() => {
                inflight.delete(h);
            });
        inflight.set(h, p);
    }

    /**
     * Bind a fetcher to a key (SWR-aware). Returns an unbind() function.
     * @param {K} key
     * @param {(signal?:AbortSignal)=>Promise<V>} fetcher
     */
    function bindFetcher(key, fetcher) {
        const h = cfg.hash(key);
        fetchers.set(h, () => fetcher());
        // If currently stale/invalid, queue a revalidate
        if (invalid.has(h)) scheduleRevalidate(h, "bindFetcher");
        return () => fetchers.delete(h);
    }

    /**
     * Bind a channel to upsert/remove items.
     * @param {{ on?:Function, addEventListener?:Function, removeEventListener?:Function }} channel
     * @param {{ keyOf:(msg:any)=>K, upsert:(prev:V|undefined,msg:any)=>V, remove?:(msg:any)=>boolean, event?:string }} spec
     */
    function bindChannel(channel, spec) {
        const ev = spec && spec.event ? String(spec.event) : "message";
        const add = channel && (channel.on || channel.addEventListener);
        const rem = channel && (channel.off || channel.removeEventListener);
        if (!add) return () => {};
        const handler = (msg) => {
            try {
                const k = spec.keyOf(msg);
                if (!k) return;
                if (spec.remove && spec.remove(msg) === true) {
                    del(k);
                    return;
                }
                const prev = get(k);
                const next = spec.upsert(prev, msg);
                set(k, next);
            } catch (e) {
                cfg.onError && cfg.onError(e, { phase: "bindChannel" });
            }
        };
        add.call(channel, ev, handler);
        return () => {
            try {
                rem && rem.call(channel, ev, handler);
            } catch {}
        };
    }

    /*───────────────────────────────────────────────────────────────────────────*\
    Boot
  \*───────────────────────────────────────────────────────────────────────────*/
    // seed entries
    try {
        const it = initialEntries && typeof initialEntries[Symbol.iterator] === "function" ? initialEntries : [];
        for (const [k, v] of it) _setInternal(cfg.hash(k), k, v, {});
        setStructuralSignals();
    } catch {}

    // start sweeper (idle lane)
    const SWEEP_IV = Math.max(3000, (cfg.ttl | 0) > 0 ? Math.min(1000 + (cfg.ttl | 0) / 2, 10000) : 5000);
    let sweepTimer = 0;
    function armSweep() {
        try {
            if (sweepTimer) clearInterval(sweepTimer);
        } catch {}
        sweepTimer = setInterval(sweep, SWEEP_IV);
        sweepTimer.unref?.();
    }
    armSweep();

    // optional restore from persistence
    persistLoad();

    const api = {
        get,
        set,
        update,
        delete: del,
        clear,
        has,
        size,
        keys,
        values,
        entries,
        select,
        selectMany,
        selectByTag,
        touch,
        expire,
        invalidate,
        transaction,
        toJSON,
        fromJSON,
        on: onEvent,

        // extras
        bindFetcher,
        bindChannel,

        // debug/metrics
        info() {
            return {
                size: store.size,
                capacity: cfg.capacity,
                ttl: cfg.ttl,
                swr: cfg.swr,
                metrics: Object.assign({}, metrics),
            };
        },
    };

    return api;
}

/*───────────────────────────────────────────────────────────────────────────*\
  Thin resource() facade (delegates storage to a ReactiveMap)
\*───────────────────────────────────────────────────────────────────────────*/
/**
 * @template T
 * @param {(signal?:AbortSignal)=>Promise<T>} fetcher
 * @param {{ key:any, ttl?:number, swr?:number, map?: ReturnType<typeof createReactiveMap> }} opts
 * @returns {{ data: Signal<T|undefined>, error: Signal<any>, status: Signal<'idle'|'loading'|'ready'|'error'|'refreshing'>, refresh: ()=>void }}
 */
export function resource(fetcher, { key, ttl = 0, swr = 0, map } = {}) {
    const cache = map || createReactiveMap([], { ttl, swr });
    const data = cache.select(key);
    const error = signal(null);
    const status = signal("idle");
    let inflight = null;

    async function run() {
        if (inflight) return inflight;
        status.set(data() === undefined ? "loading" : "refreshing");
        inflight = fetcher()
            .then((v) => {
                cache.set(key, v, { ttl });
                status.set("ready");
                error.set(null);
                return v;
            })
            .catch((e) => {
                error.set(e);
                status.set("error");
            })
            .finally(() => {
                inflight = null;
            });
        return inflight;
    }

    // SWR: if stale and fetcher bound, background refresh; else fetch on first call
    cache.bindFetcher(key, () => fetcher());

    return { data, error, status, refresh: run };
}



export default createReactiveMap;


