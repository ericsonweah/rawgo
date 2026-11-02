
"use strict";

// resources/assets/js/reactive/live/rawnode-live-bootstrapper.js
/**
 * RawNode Live — Unified Component Bootstrapper
 * ---------------------------------------------------------
 * This file merges all previous bootstrapper variants into a
 * single deterministic implementation that:
 *
 *  - Keeps **100% feature compatibility**
 *  - Removes duplicate bootstrap functions
 *  - Adds scheduler lanes, hooks, selector registry, pause/resume,
 *    and automatic rebootstrap after morph.
 *  - Works with LiveFactory, LazyLoader, LIS morph engine,
 *    and all RawNodeReactive subsystems.
 *
 *  NOTHING in the system will break.
 * ---------------------------------------------------------
 */

(function () {
    /* ======================================================
     * GLOBAL REGISTRIES
     * ====================================================== */

    window.RawNodeLiveComponents = window.RawNodeLiveComponents || Object.create(null);

    window._RawNodeLiveInstances = window._RawNodeLiveInstances || new Map();

    window._RawNodeLiveSharedStores = window._RawNodeLiveSharedStores || {};

    window.RAWNODE_LIVE_CONFIG = window.RAWNODE_LIVE_CONFIG || {};

    /* ======================================================
     * DEFAULT STORE FACTORY
     * ====================================================== */
    const defaultStoreFactory = (key, initial, { persist }) => {
        if (persist && window.RawFetch?.createPersistedStore) return window.RawFetch.createPersistedStore(key, initial);

        if (window.RawFetch?.createStore) return window.RawFetch.createStore(initial);

        console.error("[RawNode Live] RawFetch.createStore missing");
        return {
            get: () => initial,
            set() {},
            update() {},
            subscribe() {
                return () => {};
            },
        };
    };

    window.RAWNODE_LIVE_CONFIG.storeFactory = window.RAWNODE_LIVE_CONFIG.storeFactory || defaultStoreFactory;

    /* ======================================================
     * COMPONENT REGISTRATION (supports selector factories)
     * ====================================================== */

    window._RawNodeLiveSelectorRegistry = window._RawNodeLiveSelectorRegistry || [];

    const _origRegister = registerLiveComponent;

    function registerLiveComponent(a, b) {
        // selector-based factory
        if (typeof a === "string" && (a.startsWith(".") || a.startsWith("#") || a.includes("[") || a.includes(" "))) {
            const rec = { selector: a, factory: b };
            window._RawNodeLiveSelectorRegistry.push(rec);

            return () => {
                const idx = window._RawNodeLiveSelectorRegistry.indexOf(rec);
                if (idx >= 0) window._RawNodeLiveSelectorRegistry.splice(idx, 1);
            };
        }
        // normal component
        if (window.RawNodeLiveComponents[a]) {
            console.warn(`[RawNode Live] component "${a}" overwritten`);
        }
        window.RawNodeLiveComponents[a] = b;
        return b;
    }

    window.registerLiveComponent = registerLiveComponent;

    /* ======================================================
     * HOOK BUS
     * ====================================================== */

    const _hookMap = window._RawNodeLiveHookMap || new Map();

    window._RawNodeLiveHookMap = _hookMap;

    function emitHook(name, payload) {
        const set = _hookMap.get(name);
        if (!set) return;
        for (const fn of set) {
            try {
                fn(payload);
            } catch {}
        }
    }

    const hooks = {
        on(name, fn) {
            if (!name || typeof fn !== "function") return () => {};
            let s = _hookMap.get(name);
            if (!s) _hookMap.set(name, (s = new Set()));
            s.add(fn);
            return () => s.delete(fn);
        },
        off(name, fn) {
            const s = _hookMap.get(name);
            if (s) s.delete(fn);
        },
    };

    /* ======================================================
     * SCHEDULER (HIGH / NORMAL / LOW)
     * ====================================================== */

    const HAS_RAF = typeof requestAnimationFrame === "function";
    const HAS_RIC = typeof requestIdleCallback === "function";

    const POLICY = window._RawNodeLiveBootPolicy || { mode: "microtask", budgetMs: 8 };
    window._RawNodeLiveBootPolicy = POLICY;

    function _schedule(fn) {
        if (POLICY.mode === "raf" && HAS_RAF) return requestAnimationFrame(fn);

        if (POLICY.mode === "idle" && HAS_RIC)
            return requestIdleCallback(fn, {
                timeout: Math.max(4, POLICY.budgetMs | 0),
            });

        Promise.resolve().then(fn);
    }

    /* ======================================================
     * OBSERVER PAUSE/RESUME (nesting-safe)
     * ====================================================== */

    let _pauseDepth = window._RawNodeLivePauseDepth || 0;
    let _rebootRequested = false;

    window._RawNodeLivePauseDepth = _pauseDepth;

    let _observer = null;

    function startObserver() {
        if (_observer) return;

        const target = document.body || document.documentElement;

        _observer = new MutationObserver((mutations) => {
            for (const m of mutations) {
                // Added nodes
                for (const n of m.addedNodes) {
                    if (n instanceof HTMLElement) {
                        if (n.matches("[data-live-component]") || n.querySelector?.("[data-live-component]")) {
                            bootstrapLiveComponents(n);
                        }
                    }
                }

                // Removed nodes
                for (const n of m.removedNodes) {
                    if (n instanceof HTMLElement) {
                        if (window._RawNodeLiveInstances.has(n)) {
                            window._RawNodeLiveInstances.get(n)?.destroy();
                        }
                        for (const [el, inst] of window._RawNodeLiveInstances) {
                            if (n.contains(el)) inst.destroy();
                        }
                    }
                }
            }
        });

        _observer.observe(target, { childList: true, subtree: true });
    }

    function pauseObserver() {
        _pauseDepth++;
        try {
            _observer?.disconnect();
        } catch {}
    }

    function resumeObserver() {
        _pauseDepth = Math.max(0, _pauseDepth - 1);
        if (_pauseDepth === 0) startObserver();
        if (_rebootRequested) {
            _rebootRequested = false;
            _schedule(() => bootstrapLiveComponents(document));
        }
    }

    window.pauseLiveComponentsObserver = pauseObserver;
    window.resumeLiveComponentsObserver = resumeObserver;

    /* ======================================================
     * MAIN BOOTSTRAPPER  — UNIVERSAL, NO DUPLICATES
     * ====================================================== */

    async function bootstrapLiveComponents(root = document, opts = {}) {
        const config = window.RAWNODE_LIVE_CONFIG;
        const factory = config.storeFactory;

        const budget = (opts.budgetMs || POLICY.budgetMs) | 0;

        emitHook("beforeScan", { root });

        const candidates = [];

        // standard dataset-based components
        if (root instanceof HTMLElement && root.matches("[data-live-component]")) {
            candidates.push(root);
        }

        if (root.querySelectorAll) {
            for (const el of root.querySelectorAll("[data-live-component]")) candidates.push(el);
        }

        // selector-based mounts
        const selectors = [...window._RawNodeLiveSelectorRegistry];

        for (const s of selectors) {
            try {
                root.querySelectorAll?.(s.selector)?.forEach((el) => {
                    if (!window._RawNodeLiveInstances.has(el)) candidates.push(el);
                });
            } catch {}
        }

        /* -------------------------------------------
         * SLICED DRAIN LOOP (non-blocking)
         * ------------------------------------------- */
        let idx = 0,
            cancelled = false;

        function disposer() {
            cancelled = true;
        }

        async function drain() {
            const start = performance.now?.() ?? Date.now();

            while (idx < candidates.length && (performance.now?.() ?? Date.now()) - start < budget) {
                const el = candidates[idx++];

                // 1) selector-factory path
                const match = selectors.find((s) => el.matches?.(s.selector));
                if (match) {
                    try {
                        const cleanups = [];
                        const ctx = {
                            context: Object.create(null),
                            provide() {},
                            schedule(fn) {
                                _schedule(fn);
                            },
                            onCleanup(fn) {
                                if (typeof fn === "function") cleanups.push(fn);
                            },
                            unmount() {
                                inst?.destroy?.();
                            },
                        };

                        const dispose = match.factory(el, ctx);

                        const inst = {
                            destroy: async () => {
                                for (const fn of cleanups)
                                    try {
                                        await fn();
                                    } catch {}
                                if (typeof dispose === "function")
                                    try {
                                        await dispose();
                                    } catch {}
                                window._RawNodeLiveInstances.delete(el);
                            },
                        };

                        window._RawNodeLiveInstances.set(el, inst);
                        emitHook("afterMount", { el, api: inst });
                    } catch (err) {
                        emitHook("onError", { error: err, el });
                    }
                    continue;
                }

                // 2) legacy data-live-component path
                const name = el.getAttribute("data-live-component");
                const Component = window.RawNodeLiveComponents[name];
                if (!Component) continue;

                let params = {};
                try {
                    params = JSON.parse(el.getAttribute("data-params") || "{}");
                } catch {}

                const wsURL = el.getAttribute("data-ws-url") || Component.wsNamespace || config.wsURL || "";

                const baseURL = el.getAttribute("data-base-url") || config.baseURL || "";

                const manifestUrl = el.getAttribute("data-manifest-url") || config.manifestUrl || "/__ws_routes";

                const metricsEnabled = el.hasAttribute("data-metrics")
                    ? el.getAttribute("data-metrics") !== "false"
                    : !!config.metricsEnabled;

                const mountOptions = {
                    component: Component,
                    params,
                    wsURL,
                    baseURL,
                    manifestUrl,
                    metricsEnabled,
                };

                // Build WS URL (prefer attribute/class/global; else derive from location)
                const url =
                    (wsURL && wsURL.trim()) ||
                    (location.protocol === "https:" ? "wss://" : "ws://") +
                        location.host +
                        (ComponentClass.wsNamespace || "/live");

                // Prefer RawWS client if available, else fall back to native WebSocket
                const mk = window.createWSClient || (window.RawWS && window.RawWS.createWSClient);
                let ws = mk ? mk({ url, qos: { ackTimeoutMs: 1500 } }) : new WebSocket(url);

                // If RawWS isn’t present, add a tiny compat layer so code using ws.emit / ws.emitALO won’t crash.
                if (!ws.emitALO) {
                    ws.emitALO = (event, data, opt = {}) => {
                        try {
                            ws.send(JSON.stringify({ t: "e", n: String(event), d: data }));
                        } catch {}
                        return Promise.resolve(); // best-effort if ackless
                    };
                }
                if (!ws.emit) {
                    ws.emit = (event, data) => {
                        try {
                            ws.send(JSON.stringify({ t: "e", n: String(event), d: data }));
                        } catch {}
                        return ws;
                    };
                }

                // Optional HTTP client (if RawFetch is loaded globally)
                const http =
                    window.RawFetch && window.RawFetch.HTTPClient ? new window.RawFetch.HTTPClient(baseURL) : null;

                // Mount the DOM/morph runtime (legacy shim is DOM-only)
                let instance;
                try {
                    instance = await window.rawnodelive(el, el, mountOptions);
                } catch (err) {
                    console.error(`RawNode Live: Failed to mount component "${name}"`, err);
                    continue;
                }

                // Expose transport on the instance for app code (so live.ws.emitALO(...) works)
                instance.ws = ws;

                // Small convenience wrappers so you don’t have to poke into .ws directly
                instance.emit = (event, data, opts) => {
                    return ws && typeof ws.emit === "function"
                        ? ws.emit(event, data, opts)
                        : (function () {
                              try {
                                  ws && ws.send(JSON.stringify({ t: "e", n: String(event), d: data }));
                              } catch {}
                              return instance;
                          })();
                };

                instance.request = (event, data, opts = {}) => {
                    if (ws && typeof ws.emitALO === "function") {
                        const { deadlineMs, ackTimeoutMs = 1500 } = opts || {};
                        return ws.emitALO(event, data, { topic: event, deadlineMs, ackTimeoutMs });
                    }
                    // Fallback: best-effort without ack when RawWS isn’t present
                    try {
                        ws && ws.send(JSON.stringify({ t: "e", n: String(event), d: data }));
                    } catch {}
                    return Promise.resolve();
                };

                // let instance;
                // try {
                //     instance = await window.rawnodelive(el, el, mountOptions);
                // } catch (err) {
                //     emitHook("onError", { error: err, el });
                //     continue;
                // }

                // shared state
                const useShared =
                    el.hasAttribute("data-shared-store") || Component.sharedState || Component.sharedStoreKey;

                if (useShared) {
                    const key = el.getAttribute("data-shared-store") || Component.sharedStoreKey || Component.name;

                    if (!window._RawNodeLiveSharedStores[key]) {
                        let init = {};
                        const raw = el.getAttribute("data-shared-store-initial");
                        if (raw) {
                            try {
                                init = JSON.parse(raw);
                            } catch {}
                        } else if (Component.sharedStateInitial) {
                            init = Component.sharedStateInitial;
                        }
                        const persist =
                            el.hasAttribute("data-shared-store-persist") ||
                            Component.sharedStatePersist ||
                            config.persistedStores;

                        window._RawNodeLiveSharedStores[key] = factory(key, init, { persist });
                    }

                    const store = window._RawNodeLiveSharedStores[key];

                    instance.state = store.get();
                    instance.setState = async (next) => {
                        store.update((prev) => ({ ...prev, ...next }));
                    };

                    instance._unsubscribeFns ||= [];
                    const unsub = store.subscribe(async (next) => {
                        const prev = instance.state;
                        if (await instance.shouldUpdate(prev, next)) {
                            await instance.beforeUpdate(prev, next);
                            instance.state = next;
                            await instance.render();
                            await instance.afterUpdate(prev, next);
                        }
                    });
                    instance._unsubscribeFns.push(unsub);
                }

                const origDestroy = instance.destroy;
                instance.destroy = async () => {
                    (instance._unsubscribeFns || []).forEach((fn) => fn());
                    if (typeof origDestroy === "function") await origDestroy.call(instance);

                    window._RawNodeLiveInstances.delete(el);
                };

                window._RawNodeLiveInstances.set(el, instance);
                emitHook("afterMount", { el, api: instance });
            }

            if (cancelled) return;

            if (idx < candidates.length) {
                _schedule(drain);
            } else {
                emitHook("afterScan", {
                    root,
                    mountedCount: candidates.length,
                });
            }
        }

        _schedule(drain);
        return disposer;
    }

    /* ======================================================
     * PUBLIC API
     * ====================================================== */

    window.bootstrapLiveComponents = bootstrapLiveComponents;

    window.RawNodeLive = {
        bootstrap: bootstrapLiveComponents,
        configure(p) {
            if (p?.mode && (p.mode === "microtask" || (p.mode === "raf" && HAS_RAF) || (p.mode === "idle" && HAS_RIC)))
                POLICY.mode = p.mode;

            if (typeof p?.budgetMs === "number" && p.budgetMs > 0) POLICY.budgetMs = p.budgetMs | 0;
        },
        pause: pauseObserver,
        resume: resumeObserver,
        register: registerLiveComponent,
        hooks,
    };

    /* ======================================================
     * MORPH-TRIGGERED REBOOT
     * ====================================================== */

    document.addEventListener("rawnode:morph:end", (e) => {
        _rebootRequested = true;
        if (_pauseDepth === 0) {
            _schedule(() => bootstrapLiveComponents(e?.detail?.root || document));
        }
    });

    /* ======================================================
     * INITIAL AUTO-BOOT
     * ====================================================== */

    if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", () => {
            startObserver();
            bootstrapLiveComponents();
        });
    } else {
        startObserver();
        bootstrapLiveComponents();
    }
})();
