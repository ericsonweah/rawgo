
/* eslint-env browser */
// resources/assets/js/reactive/live/rawnode-live-lazy-loader.js
/**
 * RawNode Live — Lazy Loader
 * --------------------------
 * Lazy-load Live components and assets with budgeted scheduling and caching.
 */
// Build-free, zero-dependency ESM. Tiny IIFE wrapper is below.

import { getDirectiveSchedulerPolicy } from "../directives/directives.js"; // align mode/budget
import { deferEffects } from "../libs/effect-shim.js"; // effect coalescing
import { deferMorph, getDeferDomPolicy, setDeferDomPolicy } from "./defer-dom.js"; // pause/resume + morph
import { compileAll } from "../directives/compile-all.js"; // optional rebootstrap

/** @typedef {'microtask'|'raf'|'idle'} Schedule */

function now() {
    return typeof performance !== "undefined" && performance.now ? performance.now() : Date.now();
}

function next(mode) {
    if (mode === "raf" && typeof requestAnimationFrame === "function") {
        return new Promise((r) => requestAnimationFrame(() => r()));
    }
    if (mode === "idle" && typeof requestIdleCallback === "function") {
        return new Promise((r) => requestIdleCallback(() => r(), { timeout: 50 }));
    }
    return Promise.resolve(); // microtask via then()
}

/** Small LRU + TTL store with SWR (stale-while-revalidate). */
function createLRU(max = 128) {
    const m = new Map(); // k -> { v, ts, ttl }
    function touch(k) {
        const r = m.get(k);
        if (!r) return;
        m.delete(k);
        m.set(k, r);
    }
    return {
        get(k) {
            const r = m.get(k);
            if (!r) return null;
            // TTL check: if hard expired, evict and miss
            if (r.ttl > 0 && Date.now() - r.ts > r.ttl + (r._swr || 0)) {
                m.delete(k);
                return null;
            }
            touch(k);
            return r;
        },
        set(k, v, ttl = 0, swr = 0) {
            if (m.has(k)) m.delete(k);
            m.set(k, { v, ts: Date.now(), ttl, _swr: swr });
            if (m.size > max) {
                const oldest = m.keys().next().value;
                m.delete(oldest);
            }
        },
        has(k) {
            const r = this.get(k);
            return !!r;
        },
        del(k) {
            m.delete(k);
        },
        /** invalidate by key or predicate(key) */
        invalidate(fn) {
            if (typeof fn === "function") {
                for (const k of Array.from(m.keys())) {
                    if (fn(k)) m.delete(k);
                }
            } else if (fn != null) {
                m.delete(fn);
            } else {
                m.clear();
            }
        },
        info(k) {
            const r = m.get(k);
            return r ? { age: Date.now() - r.ts, ttl: r.ttl } : null;
        },
        _raw: m,
    };
}

/** Input-activity probe: throttle low-lane when user interacted recently. */
function createInputProbe(windowMs = 200) {
    let last = 0;
    const bump = () => {
        last = performance.now ? performance.now() : Date.now();
    };
    const evs = ["pointerdown", "keydown", "touchstart"];
    evs.forEach((n) => addEventListener(n, bump, { passive: true, capture: true }));
    return () => (performance.now ? performance.now() : Date.now()) - last < windowMs;
}

/** Budgeted runner that respects the global directive scheduler policy. */
function createBudgetedRunner(cfg) {
    const policy = getDirectiveSchedulerPolicy && getDirectiveSchedulerPolicy();
    const mode = cfg.schedule || (policy && policy.mode) || "microtask";
    const budgetMs = typeof cfg.budgetMs === "number" ? cfg.budgetMs : (policy && policy.budgetMs) || 7;
    // keep defer-dom in sync with same policy (optional, additive)
    try {
        setDeferDomPolicy({ mode: mode === "microtask" ? "sync" : mode, budgetMs });
    } catch {}

    async function runQueue(queues, opts) {
        const startT = now();
        const hasRecentInput = opts.inputPending && opts.inputPending();
        // fairness: pick high → normal → (low only if no recent input)
        const lanes = hasRecentInput ? [0, 1] : [0, 1, 2];
        let did = 0;
        const endAt = startT + budgetMs;
        for (let li = 0; li < lanes.length; li++) {
            const q = queues[lanes[li]];
            while (q.length) {
                try {
                    q.shift()();
                } catch (e) {
                    opts.onError && opts.onError(e);
                }
                did++;
                if (now() >= endAt) return { did, again: true };
            }
        }
        return { did, again: (queues[0].length || queues[1].length || queues[2].length) > 0 };
    }

    return {
        mode,
        budgetMs,
        async drain(queues, opts = {}) {
            do {
                const r = await runQueue(queues, opts);
                if (!r.again) break;
                await next(mode);
            } while (true);
        },
        async chunk(items, cb, opts = {}) {
            let i = 0;
            while (i < items.length) {
                const sliceStart = now();
                do {
                    await cb(items[i], i++);
                } while (i < items.length && now() - sliceStart < budgetMs);
                if (i < items.length) await next(mode);
            }
        },
    };
}

/** Small plugin bus. */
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
                const h = plugs[i] && plugs[i][name];
                if (typeof h === "function") {
                    try {
                        const r = h(...args);
                        if (r === false) return false;
                    } catch {}
                }
            }
            return true;
        },
    };
}

/** Dedupe table for in-flight requests. */
function createSingleflight() {
    const map = new Map(); // key -> { promise, ac:AbortController }
    return {
        run(key, factory) {
            if (map.has(key)) return map.get(key).promise;
            const ac = new AbortController();
            const p = (async () => {
                try {
                    return await factory(ac.signal);
                } finally {
                    map.delete(key);
                }
            })();
            map.set(key, { promise: p, ac });
            p.catch(() => {
                /* drop */
            });
            return p;
        },
        abort(key, reason = "abort") {
            const rec = map.get(key);
            if (rec) {
                try {
                    rec.ac.abort(reason);
                } catch {}
                map.delete(key);
            }
        },
        has(key) {
            return map.has(key);
        },
    };
}

/** Module/asset resolver wrapper (default: import()). */
async function defaultResolver(id) {
    // Native dynamic import; bundler-free.
    return import(/* @vite-ignore */ id);
}

/** Lazy loader factory */
export function createLazyLoader(userCfg = {}) {
    const defaults = {
        schedule: "idle", // mirror global policy; overridable
        budgetMs: 7,
        cache: { ttl: 60_000, swr: 10_000, max: 128 },
        prefetch: { hover: true, view: true, networkAware: true },
        resolver: defaultResolver,
        onError(e /*,ctx*/) {
            if (console && console.error) console.error("[lazy]", e);
        },
        plugins: [],
    };
    const cfg = Object.assign({}, defaults, userCfg || {});
    const bus = createPluginBus(cfg.plugins);
    const lru = createLRU((cfg.cache && cfg.cache.max) || 128);
    const sf = createSingleflight();
    const inputPending = createInputProbe(200);
    const runner = createBudgetedRunner(cfg);
    const queues = [[], [], []]; // 0 high, 1 normal, 2 low
    let scheduled = false;

    function enqueue(fn, lane = 1) {
        const L = lane < 0 ? 0 : lane > 2 ? 2 : lane | 0;
        queues[L].push(fn);
        if (!scheduled) {
            scheduled = true;
            (async () => {
                try {
                    await runner.drain(queues, { inputPending, onError: cfg.onError });
                } finally {
                    scheduled = false;
                }
            })();
        }
    }

    /** Cache helpers */
    function cacheKey(x) {
        return typeof x === "string" ? x : x && x.key ? String(x.key) : String(x);
    }
    function cacheGet(k) {
        const r = lru.get(k);
        return r ? r.v : null;
    }
    function cachePut(k, v) {
        lru.set(k, v, cfg.cache.ttl | 0, cfg.cache.swr | 0);
    }
    function cacheHas(k) {
        return lru.has(k);
    }
    function cacheInvalidate(kOrFn) {
        lru.invalidate(kOrFn);
    }

    /** Network-aware gate for speculative prefetch. */
    function canPrefetch() {
        if (!cfg.prefetch || cfg.prefetch.networkAware !== true) return true;
        try {
            const c = navigator.connection || navigator.webkitConnection || navigator.mozConnection;
            if (!c) return true;
            if (c.saveData) return false;
            const slow = ["slow-2g", "2g"];
            return !slow.includes(c.effectiveType);
        } catch {
            return true;
        }
    }

    /** Core resolve path (dedup + LRU + SWR) */
    async function resolveOnce(key, factory /* () => Promise<any> */) {
        const k = cacheKey(key);
        const c = lru.get(k);
        if (c) {
            // fresh (TTL not elapsed) → serve cached
            if (c.ttl === 0 || Date.now() - c.ts < c.ttl) return c.v;
            // SWR: serve stale and background revalidate
            if (cfg.cache && cfg.cache.swr > 0 && Date.now() - c.ts < c.ttl + cfg.cache.swr) {
                enqueue(() => {
                    sf.run(k, async () => {
                        const v = await factory(new AbortController().signal);
                        cachePut(k, v);
                        return v;
                    });
                }, 2);
                return c.v;
            }
        }
        // dedupe concurrent
        const value = await sf.run(k, async (signal) => {
            bus.call("onStart", { key: k });
            const v = await factory(signal);
            cachePut(k, v);
            bus.call("onChunkDone", { key: k, status: "resolved" });
            return v;
        });
        return value;
    }

    /** Convenience: install modulepreload <link> */
    function modulePreload(src) {
        try {
            if (!document.querySelector(`link[rel="modulepreload"][href="${src}"]`)) {
                const l = document.createElement("link");
                l.rel = "modulepreload";
                l.href = src;
                document.head.appendChild(l);
            }
        } catch {}
    }

    /** COMPONENT: returns a handle with .resolve(), .prefetch(), .mountInto() */
    function component(load /* () => import('./Comp.js') */, opt = {}) {
        const name = opt.name || null;
        const key = opt.key || name || (load && load.name) || "anon";
        return {
            async resolve() {
                return resolveOnce(key, async () => {
                    bus.call("beforeResolve", { type: "component", key });
                    const mod = (await cfg.resolver) === defaultResolver ? load() : cfg.resolver(opt.id || opt.src || key);
                    bus.call("afterResolve", { type: "component", key, mod });
                    // optional: auto-register Live component by name (if provided)
                    try {
                        if (name && mod && (mod.default || mod[name])) {
                            const klass = mod[name] || mod.default;
                            if (typeof globalThis.registerLiveComponent === "function") {
                                globalThis.registerLiveComponent(name, klass);
                            }
                        }
                    } catch {}
                    return mod;
                });
            },
            prefetch(reason = "manual") {
                if (!canPrefetch()) return;
                enqueue(() => {
                    try {
                        modulePreload(opt.src || opt.id || key);
                    } catch {}
                    this.resolve().catch(() => {});
                }, 2);
                lazy._dev && lazy._dev.hit("prefetch", { key, reason });
            },
            /** For convenience: will resolve and then bootstrap under el if Live component. */
            async mountInto(el, params) {
                const mod = await this.resolve();
                // if using Live components, ask bootstrapper to mount; otherwise try default export render()
                if (typeof globalThis.bootstrapLiveComponents === "function" && el) {
                    await globalThis.bootstrapLiveComponents(el.ownerDocument || document);
                } else if (mod && typeof mod.default === "function") {
                    const html = await mod.default(params || {});
                    await hydrate(el, html);
                }
            },
        };
    }

    /** ROUTE: same shape as component(), semantic sugar */
    function route(load, opt = {}) {
        return component(load, Object.assign({ key: opt.key || opt.id || opt.src || "route" }, opt));
    }

    /** ASSET: prefetch arbitrary url (script/style/image/json). */
    function asset(src, meta = { as: "fetch" }) {
        const key = cacheKey(src);
        const as = String(meta.as || "fetch");
        return {
            prefetch(reason = "manual") {
                if (!canPrefetch()) return;
                enqueue(() => {
                    try {
                        if (as === "script") modulePreload(src);
                        else if (as === "style") {
                            if (!document.querySelector(`link[rel="preload"][href="${src}"]`)) {
                                const l = document.createElement("link");
                                l.rel = "preload";
                                l.as = "style";
                                l.href = src;
                                document.head.appendChild(l);
                            }
                        } else {
                            // generic fetch
                            resolveOnce(key, async (signal) => fetch(src, { signal }).then((r) => (r.ok ? r : null))).catch(() => {});
                        }
                    } catch {}
                }, 2);
                lazy._dev && lazy._dev.hit("prefetch", { key, reason });
            },
            async load() {
                return resolveOnce(key, async (signal) => fetch(src, { signal }));
            },
        };
    }

    /** Programmatic priming */
    async function prefetch(list, ctx = {}) {
        if (!Array.isArray(list) || list.length === 0) return;
        if (!canPrefetch()) return;
        await runner.chunk(list, async (id) => {
            try {
                if (String(id).endsWith(".js") || String(id).endsWith(".mjs")) modulePreload(String(id));
                await resolveOnce(id, async () => cfg.resolver(id));
            } catch (e) {
                cfg.onError(e, { phase: "prefetch", id });
            }
        });
    }

    /** Hydrate helper (DOM insertion guarded by deferEffects + deferMorph) */
    async function hydrate(target, htmlOrNode, morphOpts = {}) {
        if (!target) return;
        return deferEffects(() =>
            deferMorph(target, htmlOrNode, Object.assign({ preserveFocus: true, preserveScroll: true }, morphOpts))
                .then(() => {
                    try {
                        compileAll && compileAll(target);
                    } catch {}
                    bus.call("onHydrate", { target });
                })
                .catch((e) => {
                    cfg.onError(e, { phase: "hydrate" });
                    bus.call("onError", e);
                })
        );
    }

    /** IntersectionObserver bootstrap for Live components and placeholders. */
    function observeLazy(root = document) {
        if (!("IntersectionObserver" in globalThis)) return () => {};
        const io = new IntersectionObserver((entries) => {
            const items = entries.slice();
            enqueue(() => {
                for (let i = 0; i < items.length; i++) {
                    const e = items[i];
                    if (!e.isIntersecting) continue;
                    const el = e.target;
                    el._lazyLoaded = true;
                    io.unobserve(el);
                    // If component script advertised via data-component-src, ensure it is resolved
                    const src = el.getAttribute("data-component-src");
                    if (src) {
                        resolveOnce(src, () => cfg.resolver(src))
                            .then(() => {
                                // ask bootstrapper to mount this subtree only
                                try {
                                    if (typeof globalThis.bootstrapLiveComponents === "function") globalThis.bootstrapLiveComponents(el);
                                } catch {}
                            })
                            .catch((err) => cfg.onError(err, { phase: "io-resolve", el }));
                    } else {
                        // Otherwise let the regular Live bootstrapper pick up the element
                        try {
                            if (typeof globalThis.bootstrapLiveComponents === "function") globalThis.bootstrapLiveComponents(el);
                        } catch {}
                    }
                }
            }, 1);
        }, cfg.lazyOptions || { rootMargin: "0px", threshold: 0 });

        const sel = "[data-lazy-load][data-live-component]";
        const seed = () => {
            root.querySelectorAll(sel).forEach((el) => io.observe(el));
        };
        if (root.readyState === "loading") root.addEventListener("DOMContentLoaded", seed, { once: true });
        else seed();
        return () => {
            try {
                io.disconnect();
            } catch {}
        };
    }

    /** Hover/focus link prefetch (router-friendly). */
    function prefetchLinks(selector = "a[data-prefetch], a[rel~=prefetch]") {
        const debounces = new WeakMap();
        const arm = (a, reason) => {
            if (!canPrefetch()) return;
            const href = a.getAttribute("data-module") || a.getAttribute("data-src") || a.getAttribute("href");
            if (!href) return;
            clearTimeout(debounces.get(a));
            const t = setTimeout(() => {
                prefetch([href], { reason });
            }, 45);
            debounces.set(a, t);
        };
        const onOver = (e) => {
            const a = e.target.closest && e.target.closest(selector);
            if (a) arm(a, "hover-intent");
        };
        const onFocus = (e) => {
            const a = e.target.closest && e.target.closest(selector);
            if (a) arm(a, "focus-intent");
        };
        addEventListener("pointerover", onOver, { passive: true });
        addEventListener("focusin", onFocus, { passive: true });
        return () => {
            removeEventListener("pointerover", onOver);
            removeEventListener("focusin", onFocus);
        };
    }

    // Dev overlay hook (optional)
    const lazy = {
        component,
        route,
        asset,
        hydrate,
        prefetch,
        observeLazy,
        prefetchLinks,
        cache: { get: cacheGet, has: cacheHas, invalidate: cacheInvalidate, info: (k) => lru.info(k) },
        hooks: bus,
        policy() {
            const p = getDirectiveSchedulerPolicy && getDirectiveSchedulerPolicy();
            const d = getDeferDomPolicy && getDeferDomPolicy();
            return { directive: p || null, deferDom: d || null, runner: { mode: runner.mode, budgetMs: runner.budgetMs } };
        },
    };

    // Optional: expose ‘onIdle’ notifications (very light)
    let idleTimer = null;
    function armIdlePing() {
        if (idleTimer) clearTimeout(idleTimer);
        idleTimer = setTimeout(() => {
            try {
                bus.call("onIdle");
            } catch {}
        }, 250);
    }
    ["pointerdown", "keydown", "scroll"].forEach((n) => addEventListener(n, armIdlePing, { passive: true }));
    armIdlePing();

    return lazy;
}

// ───────────────────────────────────────────────────────────────────────────────
// Tiny IIFE/UMD wrapper (global attach): window.RawNodeLazy = { createLazyLoader }
// ───────────────────────────────────────────────────────────────────────────────
(function attachGlobal(g) {
    try {
        if (!g) return;
        const api = { createLazyLoader };
        g.RawNodeLazy = g.RawNodeLazy || api;
    } catch {}
})(typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : self);
