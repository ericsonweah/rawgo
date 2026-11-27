
"use strict";


// resources/assets/js/reactive/libs/rawnode-live-factory.js

/**
 * rawnode-live-factory — build-free, zero-dep Live entry.
 * - Non-blocking, effect-coalesced morphs via the Live DOM adapter.
 * - Safe-by-default rendering (strings -> text). Opt-in raw HTML only.
 * - Hooks/plugins for mount/morph/bind/dispose, errors, and perf measurements.
 *
 * Public ESM:
 *   createLiveFactory, withPlugins, setSchedulePolicy, setMorphOptions
 *
 * UMD global at bottom + legacy window.rawnodelive shim (mount/morph only).
 */

import { deferEffects } from "./effect-shim.js"; // coalesced effect flush.        (no deps)
import { createLiveDomAdapter } from "./liveDomAdapter.js"; // non-blocking morph bridge.     (no deps)
import { compileAll } from "./compile-all.js"; // advanced directives first.     (no deps)
import { applyDirectivesTree, setDirectiveSchedulerPolicy, disposeNode } from "./directives.js"; // base directives + scheduler.   (no deps)
import { setBindingScheduler } from "./bindings.js"; // bindings scheduler knobs.      (no deps)

// ───────────────────────────────────────────────────────────────────────────────
// Env guards (no globals leaked)
// ───────────────────────────────────────────────────────────────────────────────
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_DOC = typeof document !== "undefined" && !!document;

// ───────────────────────────────────────────────────────────────────────────────
// Globals (policy + defaults) — mirrored into directives/bindings/adapter
// ───────────────────────────────────────────────────────────────────────────────
let GLOBAL_POLICY = { mode: "microtask", budgetMs: 7 }; // aligns with directives defaults. :contentReference[oaicite:6]{index=6}
let GLOBAL_MORPH = {
    childrenOnly: false,
    staticAttr: "data-rn-nomorph",
    preserveFocus: true,
    preserveActiveValue: true,
    preserveScroll: false,
    diffClass: true,
    diffStyle: false,
};

// Keep all knobs in sync with the DOM layers (directive + bindings schedulers).
export function setSchedulePolicy(p = {}) {
    if (p.mode && (p.mode === "microtask" || p.mode === "raf" || p.mode === "idle")) GLOBAL_POLICY.mode = p.mode;
    if (typeof p.budgetMs === "number" && p.budgetMs > 0) GLOBAL_POLICY.budgetMs = p.budgetMs | 0;
    try {
        setDirectiveSchedulerPolicy({ mode: GLOBAL_POLICY.mode, budgetMs: GLOBAL_POLICY.budgetMs });
    } catch {}
    try {
        setBindingScheduler({ mode: GLOBAL_POLICY.mode, sliceMs: GLOBAL_POLICY.budgetMs });
    } catch {}
}
export function setMorphOptions(opts = {}) {
    GLOBAL_MORPH = Object.assign({}, GLOBAL_MORPH, opts || {});
}

// ───────────────────────────────────────────────────────────────────────────────
// Tiny helpers
// ───────────────────────────────────────────────────────────────────────────────
function toText(str) {
    return document.createTextNode(String(str == null ? "" : str));
}
function toElement(html) {
    const tpl = document.createElement("template");
    tpl.innerHTML = String(html == null ? "" : html);
    return tpl.content; // DocumentFragment
}
function normalizeNext(next, htmlUnsafe) {
    if (next == null) return toText("");
    if (next && next.nodeType != null) return next;
    if (typeof next === "string") return htmlUnsafe === true ? toElement(next) : toText(next); // safe-by-default
    // function component returning Node|string
    if (typeof next === "function") return normalizeNext(next(), htmlUnsafe);
    // Fallback: stringify safely
    return toText(String(next));
}
function now() {
    return G.performance && typeof G.performance.now === "function" ? G.performance.now() : Date.now();
}

// ───────────────────────────────────────────────────────────────────────────────
// Plugin bus (local, tiny, isolated)
// ───────────────────────────────────────────────────────────────────────────────
function createHookBus() {
    /** @type {Map<string, Set<Function>>} */
    const map = new Map();
    function on(h, fn) {
        if (!map.has(h)) map.set(h, new Set());
        const set = map.get(h);
        set.add(fn);
        return () => set.delete(fn);
    }
    function call(h, ...args) {
        const set = map.get(h);
        if (!set || set.size === 0) return undefined;
        let last;
        set.forEach((fn) => {
            try {
                const r = fn(...args);
                if (r === false) last = false;
                else last = last === undefined ? r : last;
            } catch (e) {
                try {
                    map.get("onError")?.forEach((f) => f(e, h, args));
                } catch {}
            }
        });
        return last;
    }
    return { on, call };
}

/**
 * Higher‑order enhancer that attaches plugin objects to a Live instance.
 * Usage: const live = withPlugins(perfPlugin(), devOverlay())(createLiveFactory(...));
 */
export function withPlugins(...pls) {
    return function attachPlugins(live) {
        if (!live || typeof live.on !== "function") return live;
        for (const p of pls || []) {
            if (p && typeof p === "object") {
                Object.keys(p).forEach((k) => {
                    // map plugin.fn onto same‑named hook
                    if (typeof p[k] === "function") live.on(k, p[k]);
                });
            }
        }
        return live;
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Factory
// ───────────────────────────────────────────────────────────────────────────────

/**
 * @typedef {'microtask'|'raf'|'idle'} ScheduleMode
 * @typedef {Object} LiveOptions
 * @property {ScheduleMode} [schedule='microtask']
 * @property {number} [budgetMs=7]
 * @property {Object} [morph]     // default morph options
 *
 * @typedef {Object} MorphOpts
 * @property {boolean} [htmlUnsafe]      // opt-in raw HTML parsing for strings
 * @property {ScheduleMode} [schedule]
 * @property {number} [budgetMs]
 * @property {Partial<typeof GLOBAL_MORPH>} [morph]
 */

/**
 * Create a Live factory bound to the Live DOM adapter and shared schedulers.
 */
export function createLiveFactory(options = {}) {
    // Merge with globals; keep knobs in sync with the DOM layer schedulers.
    const policy = {
        mode: options.schedule || GLOBAL_POLICY.mode,
        budgetMs: options.budgetMs | 0 || GLOBAL_POLICY.budgetMs,
    };
    const baseMorph = Object.assign({}, GLOBAL_MORPH, options.morph || {});
    setSchedulePolicy(policy); // mirror into directives/bindings immediately

    // Adapter (one per factory) — already defers observers & effects during morphs.
    // It re-binds directives for added nodes and disposes on discard. :contentReference[oaicite:7]{index=7}
    const adapter = createLiveDomAdapter({
        schedule: policy.mode,
        morph: baseMorph,
    });

    // Hook surface
    const bus = createHookBus();

    // Morph coalescer
    let morphing = false;
    let queued = null;

    /** @type {WeakMap<Element, {unbind:Function[]}>} */
    const roots = new WeakMap();

    function recordUnbind(root, un) {
        let rec = roots.get(root);
        if (!rec) {
            rec = { unbind: [] };
            roots.set(root, rec);
        }
        if (typeof un === "function") rec.unbind.push(un);
    }

    async function runMorph(root, next, opts = {}) {
        if (!root || root.nodeType !== 1) throw new Error("[liveFactory] morph(root, ...) requires an Element root");
        if (morphing) {
            queued = { root, next, opts };
            return;
        }
        morphing = true;

        const cfg = {
            schedule: opts.schedule || policy.mode,
            ctx: opts.ctx || null,
            // merge morph options (factory base → per-call)
            ...Object.assign({}, baseMorph, opts.morph || {}),
        };

        const veto = bus.call("beforeMorph", root, next, { policy, morph: cfg });
        if (veto === false) {
            morphing = false;
            return;
        }

        const t0 = now();
        try {
            // Safe-by-default string handling; adapter accepts Node | string
            const value = normalizeNext(next, !!opts.htmlUnsafe);
            await adapter.morph(root, value, cfg); // non-blocking + effect-coalesced. :contentReference[oaicite:8]{index=8}
            bus.call("afterMorph", root, { policy, morph: cfg });
            bus.call("onMeasure", "morph", t0, now(), { root });
        } catch (err) {
            bus.call("onError", err, "morph", { root });
        } finally {
            morphing = false;
            const q = queued;
            queued = null;
            if (q) runMorph(q.root, q.next, q.opts);
        }
    }

    return {
        /**
         * Mount a view into `root`.
         * @param {Element|DocumentFragment} root
         * @param {() => Node|string} view
         * @param {object} [ctx]
         * @returns {{ dispose(): void }}
         */
        mount(root, view, ctx = {}) {
            if (!HAS_DOC) throw new Error("[liveFactory] mount requires a DOM");
            if (!root || (root.nodeType !== 1 && root.nodeType !== 11)) throw new Error("[liveFactory] invalid root");

            const veto = bus.call("beforeMount", root, ctx);
            if (veto === false) return { dispose() {} };

            const v = normalizeNext(typeof view === "function" ? view() : view, false); // safe by default
            const t0 = now();
            // Replace children (childrenOnly morph) to avoid clobbering root attributes
            adapter.replace(/** @type {Element} */ (root), v, { schedule: policy.mode, ctx }); // effect-coalesced. :contentReference[oaicite:9]{index=9}
            bus.call("onMeasure", "mount", t0, now(), { root });

            // Directive rebind is handled for added nodes by the adapter; if the user later
            // injects raw DOM, they can call .rebind(subtree). :contentReference[oaicite:10]{index=10}

            bus.call("afterMount", root, ctx);

            // Collect any future explicit unbinders (e.g., from rebind calls)
            roots.set(/** @type {Element} */ (root), { unbind: [] });

            return {
                dispose() {
                    try {
                        bus.call("beforeDispose", root);
                    } catch {}
                    // Let directives clean up; dispose per-node buckets tracked by registry. :contentReference[oaicite:11]{index=11}
                    try {
                        disposeNode(/** @type {Element} */ (root));
                    } catch {}
                    const rec = roots.get(/** @type {Element} */ (root));
                    if (rec && rec.unbind) {
                        for (let i = 0; i < rec.unbind.length; i++) {
                            try {
                                rec.unbind[i]();
                            } catch {}
                        }
                    }
                    try {
                        bus.call("afterDispose", root);
                    } catch {}
                },
            };
        },

        /**
         * Morph `root` to `next` (Node|string). Coalesced + non-blocking.
         */
        morph(root, next, opts) {
            return runMorph(root, next, opts || {});
        },

        /**
         * Re-scan a subtree and (re)apply directives/bindings, e.g., after raw insertion.
         */
        rebind(root) {
            const el = root && root.nodeType ? root : typeof document !== "undefined" ? document.documentElement : null;
            if (!el) return;
            bus.call("beforeBind", el);
            const offAdv = compileAll(el); // advanced directives first. :contentReference[oaicite:12]{index=12}
            const offBase = applyDirectivesTree(el); // registry-driven base layer.   :contentReference[oaicite:13]{index=13}
            recordUnbind(/** @type {Element} */ (el), offAdv);
            recordUnbind(/** @type {Element} */ (el), offBase);
            bus.call("afterBind", el);
        },

        /**
         * Dispose a subtree (unbind; safe if repeated).
         */
        dispose(root) {
            const el = root && root.nodeType ? root : null;
            if (!el) return;
            try {
                bus.call("beforeDispose", el);
            } catch {}
            try {
                disposeNode(el);
            } catch {}
            const rec = roots.get(el);
            if (rec && rec.unbind) {
                for (let i = 0; i < rec.unbind.length; i++) {
                    try {
                        rec.unbind[i]();
                    } catch {}
                }
            }
            try {
                bus.call("afterDispose", el);
            } catch {}
        },

        /**
         * Hydrate: attach directives/effects to the existing DOM (no replacement).
         */
        async hydrate(root, ctx = {}, opts = {}) {
            const t0 = now();
            try {
                await adapter.hydrate(/** @type {Element} */ (root), ctx, { schedule: opts.schedule || policy.mode });
                bus.call("onMeasure", "hydrate", t0, now(), { root });
            } catch (err) {
                bus.call("onError", err, "hydrate", { root });
            }
        },

        /**
         * Hook registration.
         */
        on(hook, fn) {
            return bus.on(hook, fn);
        },

        /**
         * Adjust runtime policy/morph defaults.
         */
        setPolicy(next = {}) {
            if (next.schedule || typeof next.budgetMs === "number") setSchedulePolicy(next);
            if (next.morph) setMorphOptions(next.morph);
        },
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// UMD + legacy shim (mount/morph-only; WS moved to ws/ layer)
// ───────────────────────────────────────────────────────────────────────────────
// ───────────────────────────────────────────────────────────────────────────────
// Global attach (ESM-safe, browser-only)
// ───────────────────────────────────────────────────────────────────────────────
(function attachGlobal(g) {
    try {
        if (!g) return;

        const api = {
            createLiveFactory,
            withPlugins,
            setSchedulePolicy,
            setMorphOptions
        };

        g.RawNodeReactiveLive = g.RawNodeReactiveLive || api;

        // Legacy shim: window.rawnodelive(...)
        if (!g.rawnodelive) {
            g.rawnodelive = function legacy(fromNode, toNodeOrHTML, opts = {}) {
                const live = createLiveFactory({
                    schedule: opts.schedule,
                    budgetMs: opts.budgetMs,
                    morph: opts.morph
                });

                const { dispose } = live.mount(fromNode, () => toNodeOrHTML, opts.ctx || {});

                let ws = null;
                try {
                    if (opts.ws) {
                        ws = opts.ws;
                    } else if (opts.wsURL) {
                        const mk =
                            g.createWSClient ||
                            (g.RawWS && g.RawWS.createWSClient);
                        if (typeof mk === "function") {
                            ws = mk({ url: opts.wsURL, qos: { ackTimeoutMs: 1500 } });
                        }
                    }
                } catch {}

                return {
                    ws,
                    destroy: dispose,
                    el: fromNode,
                    morph: (next, mopts) => live.morph(fromNode, next, mopts),
                    rebind: () => live.rebind(fromNode),
                    emit(event, data, ack) {
                        if (ws && typeof ws.emit === "function") return ws.emit(event, data, ack);
                    },
                    emitALO(event, data, opts) {
                        if (ws && typeof ws.emitALO === "function") return ws.emitALO(event, data, opts);
                        throw new Error("emitALO requires createWSClient() runtime");
                    }
                };
            };
        }
    } catch {}
})(typeof globalThis !== "undefined" ? globalThis : window);
