
/* eslint-env browser, node */
"use strict";

// resources/assets/js/reactive/libs/cache-observer.js (vNext)
/**
 * //resources/assets/js/reactive/libs/cache-observer.js
 * @module cache-observer
 * -----------------------------------------------------------------------------
 * @description
 * - Observer API for RawNode-Reactive cache.
 * -----------------------------------------------------------------------------
 */

// ─────────────────────────────────────────────────────────────────────────────
// Imports (all local, zero‑dep)
import { signal, effect, batch, onCleanup } from "./effect-shim.js"; // signals/effects
import { now as _now, timeSlice, setHelpersPolicy, getHelpersPolicy, stableStringify } from "./helpers.js";
// Align with stack-wide scheduler/lanes used by router/directives/bindings.  :contentReference[oaicite:21]{index=21}

const randId = () => Math.random().toString(36).slice(2, 10);

const INSTANCE_ID = randId();

// ─────────────────────────────────────────────────────────────────────────────
// Tiny plugin bus (legacy-compatible).  (kept + used by observer)             // UPDATED
export function createObserverBus() {
    const plugs = new Set();
    function use(p) {
        if (p && typeof p === "object") plugs.add(p);
        return () => plugs.delete(p);
    }
    function call(name, ...args) {
        for (const p of plugs) {
            const fn = p && p[name];
            if (typeof fn === "function") {
                try {
                    if (fn(...args) === false) return false;
                } catch {}
            }
        }
        return true;
    }
    return { use, call };
}

// ─────────────────────────────────────────────────────────────────────────────
// Utilities
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_BC = typeof G.BroadcastChannel === "function";
const HAS_LS = typeof localStorage !== "undefined";
//const randId = () => Math.random().toString(36).slice(2, 10);
const SAME = (a, b) => a === b;
const clamp = (n, lo, hi) => (n < lo ? lo : n > hi ? hi : n);
const isFn = (v) => typeof v === "function";
const isObj = (v) => v != null && typeof v === "object";
const asStr = (v) => (v == null ? "" : String(v));
const monotonicNow = () => _now();

// schedule once according to mode (microtask/raf/idle); mirrors stack policy.
function yieldOnce(mode) {
    if (mode === "raf" && typeof G.requestAnimationFrame === "function") {
        return new Promise((r) => G.requestAnimationFrame(() => r()));
    }
    if (mode === "idle" && typeof G.requestIdleCallback === "function") {
        return new Promise((r) => G.requestIdleCallback(() => r(), { timeout: 50 }));
    }
    return Promise.resolve(); // microtask
}

// Minimal glob → RegExp (supports '*' only; fast path)
function globToRe(glob) {
    const s = String(glob)
        .replace(/[.+^${}()|[\]\\]/g, "\\$&")
        .replace(/\*/g, ".*?");
    return new RegExp("^" + s + "$");
}

// ─────────────────────────────────────────────────────────────────────────────
// Observer
export function createCacheObserver(cache, userOpts = {}) {
    if (!cache || typeof cache.get !== "function" || typeof cache.set !== "function") {
        throw new Error("[cache-observer] cache with get/set required");
    }

    // Policy: keep in sync with helpers policy (shared across DOM/router).      :contentReference[oaicite:23]{index=23}
    const globalPol = getHelpersPolicy && getHelpersPolicy();
    const cfg = Object.assign(
        {
            schedule: (globalPol && globalPol.mode) || "microtask",
            budgetMs: (globalPol && globalPol.sliceMs) || 7,
            emitHits: true,
            persist: false, // { key?:string, throttleMs?:number }
            crossTab: false, // { channel?: string }
            fetcher: null, // (key, prev, meta, signal) => Promise<any>
            plugins: [],
            debug: false,
        },
        userOpts || {}
    );
    const POLICY = { mode: cfg.schedule, budgetMs: clamp(cfg.budgetMs | 0 || 7, 1, 50) };
    setHelpersPolicy && setHelpersPolicy({ mode: POLICY.mode, sliceMs: POLICY.budgetMs }); // cooperative with rest of stack

    // ─── State
    const version = signal(0); // bumps on structural changes (clear/restore)
    const metricsSig = signal({}); // light snapshot for UI overlays
    const listenersCount = signal(0);

    // value signals per exact key
    /** @type {Map<string, ReturnType<typeof signal>>} */
    const keySignals = new Map();

    // pattern/tag observers → output object {key:value}
    /** @type {Set<{ kind:'glob'|'prefix'|'predicate'|'tag', match:Function, sig: any, lane:number }>} */
    const patternObservers = new Set();

    // tag index: tag -> Set(keys)
    const tagIndex = new Map();

    // instrumentation bookeeping
    const seenKeys = new Set(); // for update vs set
    const lastValue = new Map(); // key -> last value (for watch(meta.prev))
    const inFlight = new Map(); // key -> { p:Promise, ac:AbortController }

    // event queue: lanes [high, normal, low]
    const lanes = [[], [], []]; // each item = () => void
    const LOW = 2,
        NORMAL = 1,
        HIGH = 0;
    const coalesceLow = new Map(); // eventKey -> () => void
    let scheduled = false,
        paused = false;

    // bus & plugins (never throw), matches Live/WS style.                        :contentReference[oaicite:24]{index=24} :contentReference[oaicite:25]{index=25}
    const bus = createObserverBus();
    for (const p of cfg.plugins || []) bus.use(p);

    // metrics
    const counters = Object.create(null);
    const last = { event: null, key: null, dt: 0 };
    const HIST_B = [0.1, 0.25, 0.5, 1, 2, 4, 8, 16, 33, 50, 100];
    const hist = Object.create(null);
    function bump(ev, dt) {
        counters[ev] = (counters[ev] | 0) + 1;
        last.event = ev;
        last.dt = dt;
        if (!hist[ev]) hist[ev] = HIST_B.map(() => 0);
        let i = 0;
        while (i < HIST_B.length && dt > HIST_B[i]) i++;
        hist[ev][i] = (hist[ev][i] | 0) + 1;
        metricsSig.set({ counts: { ...counters }, last: { ...last } });
        try {
            bus.call("onMetric", { counts: counters, ev, dt });
        } catch {}
    }

    // helpers
    const laneIdx = (n) => (n === "high" ? 0 : n === "low" ? 2 : 1);
    function enqueue(fn, lane = NORMAL) {
        if (paused === true) return;
        if (lane === LOW) {
            const id = fn.__id; // optional coalesce id
            if (id) {
                coalesceLow.set(id, fn);
            } else {
                lanes[LOW].push(fn);
            }
        } else {
            lanes[lane].push(fn);
        }
        if (scheduled === false) {
            scheduled = true;
            (async () => {
                try {
                    await drain();
                } finally {
                    scheduled = false;
                }
            })();
        }
    }
    async function drain() {
        do {
            const start = monotonicNow();
            let did = 0;

            // merge coalesced low events (last‑write‑wins)
            if (coalesceLow.size) {
                coalesceLow.forEach((fn) => lanes[LOW].push(fn));
                coalesceLow.clear();
            }

            // fair round‑robin: high → normal → low
            for (let L of [HIGH, NORMAL, LOW]) {
                const q = lanes[L];
                while (q.length) {
                    const fn = q.shift();
                    try {
                        fn && fn();
                    } catch (e) {
                        try {
                            bus.call("onError", e);
                        } catch {}
                    }
                    did++;
                    if (monotonicNow() - start >= POLICY.budgetMs) break;
                }
                if (monotonicNow() - start >= POLICY.budgetMs) break;
            }
            if (lanes[HIGH].length || lanes[NORMAL].length || lanes[LOW].length) {
                await yieldOnce(POLICY.mode);
            } else break;
            // simple backpressure: drop duplicate low-lane hit/miss by coalescing (already handled)
        } while (true);
    }

    // ─── Key signal get/create
    function sigForKey(k) {
        let s = keySignals.get(k);
        if (!s) {
            s = signal(cache.get(k));
            keySignals.set(k, s);
        }
        return s;
    }

    // ─── Pattern observer handle
    function mkPatternObserver(match, lane) {
        const out = signal(Object.create(null));
        const rec = { kind: "predicate", match, sig: out, lane };
        patternObservers.add(rec);
        listenersCount.set(listenersCount() + 1);
        // initial fill (cooperative scan)
        (async () => {
            const raw = cache._raw && cache._raw.keys ? Array.from(cache._raw.keys()) : Array.from(seenKeys);
            let i = 0;
            const len = raw.length;
            while (i < len) {
                const start = monotonicNow();
                do {
                    const k = raw[i++];
                    const v = cache.get(k);
                    if (match(k, v)) {
                        const cur = out();
                        const next = Object.assign({}, cur, { [k]: v });
                        out.set(next);
                    }
                } while (i < len && monotonicNow() - start < POLICY.budgetMs);
                if (i < len) await yieldOnce(POLICY.mode);
            }
        })();
        return {
            value: out,
            stop() {
                patternObservers.delete(rec);
                listenersCount.set(Math.max(0, listenersCount() - 1));
            },
        };
    }

    // ─── Emit helpers
    function emit(ev, payload, lane = NORMAL) {
        const t0 = monotonicNow();
        enqueue(() => {
            try {
                bus.call("onEvent", { ev, payload });
            } catch {}
            bump(ev, monotonicNow() - t0);
        }, lane);
    }

    // ─── Instrument cache (non-destructive)
    const orig = {
        get: cache.get && cache.get.bind(cache),
        set: cache.set && cache.set.bind(cache),
        del: cache.del && cache.del.bind(cache),
        has: cache.has && cache.has.bind(cache),
        clear: cache.clear && cache.clear.bind(cache),
        invalidate: cache.invalidate && cache.invalidate.bind(cache),
        info: cache.info && cache.info.bind(cache),
    };

    cache.get = function observedGet(k) {
        const v = orig.get(k);
        if (v != null) {
            if (cfg.emitHits === true) {
                const f = () => emit("hit", { key: k, value: v }, LOW);
                f.__id = "hit:" + k;
                enqueue(f, LOW);
            }
            // fast-path value signal
            const s = keySignals.get(k);
            if (s && s() !== v) s.set(v);
            return v;
        }
        // TTL-aware expire detection when info() exists
        if (orig.info) {
            try {
                const i = orig.info(k);
                if (i && i.ttl > 0 && i.age >= i.ttl) emit("expire", { key: k, age: i.age, ttl: i.ttl }, LOW);
            } catch {}
        }
        enqueue(() => emit("miss", { key: k, ts: Date.now() }, LOW));
        return v;
    };

    cache.set = function observedSet(k, v, ttl = 0, swr = 0) {
        const existed = orig.has ? !!orig.has(k) : seenKeys.has(k);
        const prev = lastValue.get(k);
        const r = orig.set(k, v, ttl, swr);
        seenKeys.add(k);
        lastValue.set(k, v);

        // tags (optional meta on value: { __tags:[] })
        try {
            const tags = v && v.__tags && Array.isArray(v.__tags) ? v.__tags.slice(0) : null;
            if (tags) {
                for (const t of tags) {
                    if (!tagIndex.has(t)) tagIndex.set(t, new Set());
                    tagIndex.get(t).add(k);
                }
            }
        } catch {}

        const ev = existed ? "update" : "set";
        const s = sigForKey(k);
        enqueue(
            () => {
                s.set(v);
                emit(ev, { key: k, value: v, prev }, existed ? NORMAL : HIGH);
            },
            existed ? NORMAL : HIGH
        );

        // pattern observers
        for (const po of patternObservers) {
            const match = po.match;
            const will = !!match(k, v);
            if (will === true) {
                const cur = po.sig();
                if (cur[k] !== v) {
                    const next = Object.assign({}, cur, { [k]: v });
                    const fn = () => po.sig.set(next);
                    if (po.lane === LOW) {
                        fn.__id = "pat:" + k;
                    }
                    enqueue(fn, po.lane);
                }
            }
        }
        return r;
    };

    cache.del = function observedDel(k) {
        const existed = orig.has ? !!orig.has(k) : lastValue.has(k);
        const prev = lastValue.get(k);
        const r = orig.del ? orig.del(k) : cache._raw && cache._raw.delete ? cache._raw.delete(k) : undefined;
        if (existed) {
            lastValue.delete(k);
            seenKeys.delete(k);
            // key signal
            const s = keySignals.get(k);
            if (s) enqueue(() => s.set(undefined), NORMAL);
            // tag index cleanup
            tagIndex.forEach((set) => set.delete(k));
            // pattern observers
            for (const po of patternObservers) {
                const cur = po.sig();
                if (Object.prototype.hasOwnProperty.call(cur, k)) {
                    const next = Object.assign({}, cur);
                    delete next[k];
                    enqueue(() => po.sig.set(next), po.lane);
                }
            }
            emit("evict", { key: k, prev }, HIGH);
        }
        return r;
    };

    cache.invalidate = function observedInvalidate(arg) {
        const isPred = typeof arg === "function";
        const target = isPred ? arg : (key) => (arg == null ? true : typeof arg === "string" ? globToRe(arg).test(key) : arg && typeof arg.tag === "string" ? tagIndex.get(arg.tag) && tagIndex.get(arg.tag).has(key) : false);

        const keys = cache._raw && cache._raw.keys ? Array.from(cache._raw.keys()) : Array.from(seenKeys);

        if (orig.invalidate && orig.invalidate !== cache.invalidate) {
  orig.invalidate(arg);
} else {
  for (let i = 0; i < keys.length; i++) {
    const k = keys[i];
    if (target(k)) orig.del ? orig.del(k) : cache.del(k);
  }
}

        // for (let i = 0; i < keys.length; i++) {
        //     const k = keys[i];
        //     if (target(k)) cache.del(k);
        // }
        emit("invalidate", { matcher: arg }, HIGH);
    };

    cache.clear = function observedClear() {
        if (orig.clear) orig.clear();
        else if (cache._raw && cache._raw.clear) cache._raw.clear();
        keySignals.forEach((s) => s.set(undefined));
        patternObservers.forEach((po) => po.sig.set(Object.create(null)));
        seenKeys.clear();
        lastValue.clear();
        tagIndex.clear();
        version.set(version() + 1);
        emit("clear", {}, HIGH);
    };

    // ─── Persistence (optional)
    const persistCfg = cfg.persist && typeof cfg.persist === "object" ? cfg.persist : cfg.persist ? { key: "rnr-cache", throttleMs: 250 } : null;
    let persistTimer = 0;
    function persistNow() {
        if (!persistCfg || HAS_LS === false) return;
        try {
            const map = cache._raw instanceof Map ? cache._raw : null;
            if (!map) return;
            const dump = {};
            for (const [k, rec] of map.entries()) dump[k] = rec && rec.v !== undefined ? rec.v : rec; // let cache decide shape
            localStorage.setItem(persistCfg.key || "rnr-cache", stableStringify(dump));
            emit("persist", { size: Object.keys(dump).length }, NORMAL);
        } catch (e) {
            emit("error", { where: "persist", error: String((e && e.message) || e) }, HIGH);
        }
    }
    function schedulePersist() {
        if (!persistCfg) return;
        try {
            clearTimeout(persistTimer);
        } catch {}
        persistTimer = setTimeout(persistNow, persistCfg.throttleMs | 0 || 250);
    }

    // ─── Cross-tab (optional): broadcast coarse invalidations/revalidations
    let bc = null;
    if (cfg.crossTab) {
        try {
            if (HAS_BC) bc = new BroadcastChannel((cfg.crossTab && cfg.crossTab.channel) || "rnr-cache");
            if (bc) {
                bc.onmessage = (e) => {
  const msg = e && e.data;
  if (!msg || msg.scope !== "rnr-cache") return;

  // 🔒 Ignore our own broadcast
  if (msg.from === INSTANCE_ID) return;

  if (msg.kind === "invalidate") cache.invalidate(msg.matcher);
  if (msg.kind === "revalidate") revalidate(msg.matcher).catch(() => {});
};

                // bc.onmessage = (e) => {
                //     const msg = e && e.data;
                //     if (!msg || msg.scope !== "rnr-cache") return;
                //     if (msg.kind === "invalidate") cache.invalidate(msg.matcher);
                //     if (msg.kind === "revalidate") revalidate(msg.matcher).catch(() => {});
                // };
                // if (msg.from === INSTANCE_ID) return;
                // // if (msg.kind === "invalidate") cache.invalidate(msg.matcher);
                // // if (msg.kind === "revalidate") revalidate(msg.matcher).catch(() => {});
            } else if (HAS_LS) {
                window.addEventListener("storage", (e) => {
  if (e.key !== "__rnr_cache_msg" || !e.newValue) return;

  try {
    const m = JSON.parse(e.newValue);
    if (!m || m.scope !== "rnr-cache") return;

    // 🔒 Ignore our own broadcast
    if (m.from === INSTANCE_ID) return;

    cache.invalidate(m.matcher);
  } catch {}
});

                // window.addEventListener("storage", (e) => {
                //     if (e.key === "__rnr_cache_msg") {
                //         try {
                //             const m = JSON.parse(String(e.newValue || ""));
                //             if (m && m.scope === "rnr-cache") cache.invalidate(m.matcher);
                //         } catch {}
                //     }
                // });
            }
        } catch {}
    }
    function broadcast(kind, matcher) {
        if (!cfg.crossTab) return;
        //const msg = { scope: "rnr-cache", kind, matcher };
        const msg = {
  scope: "rnr-cache",
  from: INSTANCE_ID,
  kind,
  matcher
};

        if (bc) {
            try {
                bc.postMessage(msg);
            } catch {}
        } else if (HAS_LS) {
            try {
                localStorage.setItem("__rnr_cache_msg", JSON.stringify(msg));
            } catch {}
        }
    }

    // ─── Observe APIs
    function on(eventName, handler, opts) {
        const lane = laneIdx(opts && opts.lane);
        const wrapped = (p) => enqueue(() => handler(p), lane);
        const off = bus.use({
            onEvent({ ev, payload }) {
                if (ev === eventName) wrapped(payload);
            },
        });
        listenersCount.set(listenersCount() + 1);
        return () => {
            try {
                off();
            } catch {}
            listenersCount.set(Math.max(0, listenersCount() - 1));
        };
    }

    function observe(keyOrMatcher, opts) {
        const lane = laneIdx(opts && opts.lane);
        // tag
        if (isObj(keyOrMatcher) && typeof keyOrMatcher.tag === "string") {
            const tag = keyOrMatcher.tag;
            const match = (k, v) => (tagIndex.get(tag) ? tagIndex.get(tag).has(k) : false);
            return mkPatternObserver(match, lane);
        }
        // predicate
        if (typeof keyOrMatcher === "function") {
            const match = (k, v) => !!keyOrMatcher({ key: k, value: v });
            return mkPatternObserver(match, lane);
        }
        // glob/prefix
        const str = String(keyOrMatcher || "");
        if (str.includes("*")) {
            const re = globToRe(str);
            const match = (k) => re.test(k);
            return mkPatternObserver(match, lane);
        }
        if (str.endsWith(":") || str.endsWith("*")) {
            const pre = str.replace(/\*+$/, "");
            const match = (k) => k.startsWith(pre);
            return mkPatternObserver(match, lane);
        }
        // exact key
        const s = sigForKey(str);
        const init = { value: s, stop: () => {} };
        listenersCount.set(listenersCount() + 1);
return {
  ...init,
  stop() {
    listenersCount.set(Math.max(0, listenersCount() - 1));
  }
};

        // listenersCount.set(listenersCount() + 1);
        // onCleanup(() => listenersCount.set(Math.max(0, listenersCount() - 1)));
        // return init;
    }

    function select(selector, deps, opts) {
        const lane = laneIdx(opts && opts.lane);
        const structural = !!(opts && opts.structural);
        const eq = isFn(opts && opts.equals) ? opts.equals : structural ? (a, b) => stableStringify(a) === stableStringify(b) : SAME;

        // gather input signals
        /** @type {Array<[string, ReturnType<typeof signal>]>} */
        const inputs = [];
        const addKey = (k) => {
            const s = sigForKey(k);
            inputs.push([k, s]);
        };
        if (!deps) {
            // heuristic: assume selector will call get() below; we still give it a closure
        } else if (Array.isArray(deps)) {
            deps.forEach((d) => {
                if (isObj(d) && typeof d.tag === "string") {
                    const t = d.tag;
                    const set = tagIndex.get(t) || new Set();
                    set.forEach((k) => addKey(k));
                } else addKey(String(d));
            });
        } else if (typeof deps === "string") addKey(deps);

        const out = signal(undefined);
        const compute = () => {
            const get = (k) => (keySignals.get(k) ? keySignals.get(k)() : cache.get(k));
            const next = selector(get);
            if (!eq(out(), next)) out.set(next);
        };

        // wire effects across inputs; still handle late bindings (dep-less selectors)
        if (inputs.length) {
            inputs.forEach(([, s]) =>
                effect(() => {
                    s();
                    enqueue(compute, lane);
                })
            );
        } else {
            // run once per structural cache change (clear/restore) as fallback
            effect(() => {
                version();
                enqueue(compute, lane);
            });
        }
        // initial compute
        enqueue(compute, lane);
        return out;
    }

    function watch(key, cb, opts) {
        const lane = laneIdx(opts && opts.lane);
        const s = sigForKey(String(key));
        let prev = s();
        const off = s.subscribe((v) => {
            const run = () => {
                try {
                    cb(v, prev, { key });
                } catch (e) {
                    emit("error", { where: "watch", error: String((e && e.message) || e) }, HIGH);
                }
                prev = v;
            };
            if (lane === LOW) {
                run.__id = "watch:" + key;
                enqueue(run, LOW);
            } else enqueue(run, lane);
        });
        listenersCount.set(listenersCount() + 1);
        return () => {
            try {
                off();
            } catch {}
            listenersCount.set(Math.max(0, listenersCount() - 1));
        };
    }

    function misses(cb, opts) {
        return on("miss", cb, opts);
    }

    function metrics() {
        const size = cache._raw && cache._raw.size != null ? cache._raw.size : seenKeys.size;
        return { counts: { ...counters }, hist: { ...hist }, listeners: listenersCount(), size, last: { ...last } };
    }

    async function flush() {
        // drain queues cooperatively
        while (lanes[0].length || lanes[1].length || lanes[2].length || coalesceLow.size) {
            await drain();
            if (lanes[0].length || lanes[1].length || lanes[2].length || coalesceLow.size) await yieldOnce(POLICY.mode);
        }
    }
    function pause() {
        paused = true;
    }
    function resume() {
        paused = false;
        if (lanes[0].length || lanes[1].length || lanes[2].length || coalesceLow.size) {
            scheduled = false;
            enqueue(() => {}, NORMAL);
        }
    }

    function invalidate(keyOrMatcher, opts) {
        cache.invalidate(keyOrMatcher);
        if (opts && opts.broadcast === true) broadcast("invalidate", keyOrMatcher);
    }

    // SWR revalidate (singleflight)
    async function revalidate(keyOrMatcher, opts = {}) {
        if (!isFn(cfg.fetcher)) return;
        const keys = [];
        if (typeof keyOrMatcher === "string") {
            const re = globToRe(keyOrMatcher);
            const all = cache._raw && cache._raw.keys ? Array.from(cache._raw.keys()) : Array.from(seenKeys);
            for (const k of all) if (re.test(k)) keys.push(k);
        } else if (isObj(keyOrMatcher) && typeof keyOrMatcher.tag === "string") {
            const set = tagIndex.get(keyOrMatcher.tag) || new Set();
            set.forEach((k) => keys.push(k));
        } else if (typeof keyOrMatcher === "function") {
            const all = cache._raw && cache._raw.keys ? Array.from(cache._raw.keys()) : Array.from(seenKeys);
            for (const k of all) if (keyOrMatcher(k)) keys.push(k);
        } else keys.push(String(keyOrMatcher));

        const deadline = opts.timeoutMs | 0 || 0;
        const t0 = monotonicNow();
        await timeSlice(
            async function* () {
                for (let i = 0; i < keys.length; i++) {
                    const k = keys[i];
                    if (inFlight.has(k)) {
                        yield;
                        continue;
                    }
                    const ac = typeof AbortController !== "undefined" ? new AbortController() : null;
                    const p = (async () => {
                        try {
                            emit("revalidate", { key: k }, HIGH);
                            const prev = cache.get(k);
                            const v = await cfg.fetcher(k, prev, { age: (orig.info && orig.info(k)) || null }, ac ? ac.signal : undefined);
                            cache.set(k, v);
                            emit("refresh", { key: k, value: v }, NORMAL);
                            if (persistCfg) schedulePersist();
                        } catch (e) {
                            emit("error", { where: "revalidate", key: k, error: String((e && e.message) || e) }, HIGH);
                        } finally {
                            inFlight.delete(k);
                        }
                    })();
                    inFlight.set(k, { p, ac });
                    yield;
                    if (deadline && monotonicNow() - t0 > deadline) break;
                }
            },
            { sliceMs: POLICY.budgetMs, mode: POLICY.mode }
        );

        if (opts && opts.broadcast === true) broadcast("revalidate", keyOrMatcher);
    }

    // ─── Public surface
    return {
        on,
        observe,
        select,
        watch,
        misses,
        metrics,
        flush,
        pause,
        resume,
        invalidate,
        revalidate,
        use: (p) => bus.use(p),
        bus,
    };
}
