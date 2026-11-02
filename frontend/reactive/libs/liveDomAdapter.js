
"use strict";

// resources/assets/js/reactive/libs/liveDomAdapter.js

// UPDATED: forward LIS patch summary via afterMorph(meta.summary)
// UPDATED: forward LIS patch summary via afterMorph(meta.summary)

/**
 * liveDomAdapter.js
 * Feature-rich, non-blocking bridge for RawNode‑Reactive ↔ Live DOM morph.
 * - ESM by default.
 * - Attaches `window.RawNodeReactiveLiveDomAdapter` for global usage.
 */

// ───────────────────────────────────────────────────────────────────────────────
// Imports
// ───────────────────────────────────────────────────────────────────────────────
import { deferDOM } from "./defer-dom.js";
import { morphDefer, morphDeferLIS, morphDeferLISAsync } from "./morph-defer.js";
import { applyDirectivesTree } from "./directives.js";
import { disposeOnBind } from "./directives-on-bind.js";
import { deferEffects } from "./effect-shim.js";

// ───────────────────────────────────────────────────────────────────────────────
// Helpers
// ───────────────────────────────────────────────────────────────────────────────
const _g = typeof globalThis !== "undefined" ? globalThis : window;

/** @type {Config} */
const DEFAULTS = {
    schedule: "microtask",
    pauseObservers: true,
    rebootstrap: true,
    morph: {
        childrenOnly: false,
        staticAttr: "data-rn-nomorph",
        preserveFocus: true,
        preserveActiveValue: true,
        preserveScroll: false,
        diffClass: true,
        diffStyle: false,
        budgetMs: 7,
        engine: "auto",
    },
};

function toDeferMode(s) {
    return s === "raf" ? "raf" : s === "idle" ? "idle" : "sync";
}

// NEW: resolve engine runner with graceful fallback
function pickMorphRunner(engine) {
    const G = typeof globalThis !== "undefined" ? globalThis : window;
    switch (engine) {
        case "dom":
            return morphDefer;
        case "lis":
            return typeof G.rawnodelivedomLIS === "function" ? morphDeferLIS : morphDefer;
        case "lis-async":
            return typeof G.rawnodelivedomLISAsync === "function"
                ? morphDeferLISAsync
                : (typeof G.rawnodelivedomLIS === "function" ? morphDeferLIS : morphDefer);
        default:
            return morphDefer;
    }
}

// NEW: 'auto' chooser prefers async-LIS on raf/idle, then LIS, else DOM
function selectEngine(prefer, schedule) {
    const G = typeof globalThis !== "undefined" ? globalThis : window;
    if (prefer && prefer !== "auto") return prefer;
    const canAsync = typeof G.rawnodelivedomLISAsync === "function";
    const canLIS = typeof G.rawnodelivedomLIS === "function";
    if (canAsync && (schedule === "raf" || schedule === "idle")) return "lis-async";
    if (canLIS) return "lis";
    return "dom";
}

function nextTick() {
    return Promise.resolve();
}
function onIdle() {
    return new Promise((r) => (typeof requestIdleCallback === "function" ? requestIdleCallback(() => r(), { timeout: 100 }) : setTimeout(r, 0)));
}
function onRaf() {
    return new Promise((r) => (typeof requestAnimationFrame === "function" ? requestAnimationFrame(() => r()) : setTimeout(r, 0)));
}

/** slice a big list without long tasks (≈7ms budget) */
async function forEachChunked(items, cb, mode, budget = 7, maxPerSlice = 64) {
    let i = 0;
    const now = () => (typeof performance !== "undefined" && performance.now ? performance.now() : Date.now());
    while (i < items.length) {
        const start = now();
        let did = 0;
        for (; i < items.length; i++, did++) {
            await cb(items[i], i);
            if (did + 1 >= maxPerSlice) break;
            if (now() - start >= budget) {
                i++;
                break;
            }
        }
        if (i < items.length) {
            if (mode === "raf") await onRaf();
            else if (mode === "idle") await onIdle();
            else await nextTick();
        }
    }
}

function isElement(n) {
    return n && n.nodeType === 1;
}

// ───────────────────────────────────────────────────────────────────────────────
// Public factory
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Create the Live DOM adapter.
 */
export function createLiveDomAdapter(config = {}) {
    /** @type {Config} */
    let CFG = deepMerge(DEFAULTS, config || {});

    // Plugin subscribers
    const listeners = new Map();

    function on(name, fn) {
        if (!listeners.has(name)) listeners.set(name, new Set());
        listeners.get(name).add(fn);
    }
    function off(name, fn) {
        const s = listeners.get(name);
        if (s) s.delete(fn);
    }

    function emit(name, ...args) {
        const s = listeners.get(name);
        if (!s || s.size === 0) return undefined;
        let last;
        for (const fn of s) {
            try {
                last = fn(...args);
            } catch (e) {
                if (_g.console) console.error("[liveDomAdapter hook]", name, e);
            }
        }
        return last;
    }

    function configure(next) {
        if (typeof next === "function") {
            next(CFG);
        } else {
            CFG = deepMerge(CFG, next || {});
        }
    }

    function use(plugin) {
        if (typeof plugin !== "function") return () => {};
        plugin({ on, configure });
        return () => {};
    }

    async function hydrate(root, ctx = {}, opts = {}) {
        const mode = opts.schedule || CFG.schedule || "microtask";

        // Hydration binds existing nodes; its work callback is not a morph target.
        return deferDOM(
            root,
            () => opts.signal?.aborted ? () => {} : deferEffects(() => applyDirectivesTree(root, ctx)),
            { mode: toDeferMode(mode), rebootstrap: false, signal: opts.signal }
        );
    }

    async function replace(root, to, opts = {}) {
        const mergedMorph = Object.assign({ childrenOnly: true }, CFG.morph, opts || {});
        const schedule = opts.schedule || CFG.schedule;
        return morph(root, to, Object.assign({}, opts, { childrenOnly: true, morph: mergedMorph, schedule }));
    }

    /**
     * Morph `root` → `to` (Node|string) without blocking the event loop.
     */
    async function morph(root, to, opts = {}) {
        if (!root || root.nodeType !== 1) throw new Error("[liveDomAdapter] root must be an Element");

        const schedule = (opts && opts.schedule) || CFG.schedule || "microtask";
        const ctx = opts && opts.ctx;

        // Instrumentation: per‑morph capture
        let _patchSummary = undefined;

        // NEW: resolve engine ('dom'|'lis'|'lis-async'|'auto')
        const prefer = (opts && opts.morph && opts.morph.engine) || (CFG.morph && CFG.morph.engine) || "auto";
        const engineKind = selectEngine(prefer, schedule);
        const runMorph = pickMorphRunner(engineKind);

        // Plugins may veto before the engine runs:
        const veto = emit("beforeMorph", root, to, api);
        if (veto === false) return;

        // Queue all added nodes; we will bind them AFTER the morph in slices.
        const addedQueue = [];

        // Build engine options with hook bridging
        const engineOpts = buildEngineOptions(CFG, opts, {
            // Tap the engine's commit end to capture summary
            onCommitEnd: (c) => {
                try { _patchSummary = c && c.summary; } catch {}
            },
            onBeforeMatch: (a, b) => emit("beforeMatch", a, b),
            onBeforeMorphEl: (a, b) => emit("beforeMorphEl", a, b),
            onAfterMorphEl: (a, b) => emit("afterMorphEl", a, b),
            onBeforeElUpdated: (a, b) => emit("beforeElUpdated", a, b),
            onElUpdated: (a) => emit("elUpdated", a),
            onBeforeElChildrenUpdated: (a, b) => emit("beforeElChildrenUpdated", a, b),
            onNodeMoved: (a, b) => emit("nodeMoved", a, b),
            onBeforeNodeAdded: (n) => emit("beforeNodeAdded", n),
            onNodeAdded: (n) => {
                // defer binding to a post-morph sliced pass
                addedQueue.push(n);
            },
            onBeforeNodeDiscarded: (n) => emit("beforeNodeDiscarded", n),
            onNodeDiscarded: (n) => {
                try { disposeOnBind(n); } catch {}
                emit("nodeDiscarded", n);
            },
        });

        // Apply budget for async engine
        if (engineKind === "lis-async") {
            engineOpts.schedule = schedule;
            engineOpts.budgetMs = (opts && opts.morph && opts.morph.budgetMs) || (CFG.morph && CFG.morph.budgetMs) || 7;
        }

        const t0 = typeof performance !== "undefined" && performance.now ? performance.now() : Date.now();

        // Execute morph under deferDOM (pause MO); engine runner already coalesces effects.
        const shouldPause = CFG.pauseObservers !== false;
        let _ret;

        if (shouldPause) {
            // _ret = await deferMorph(
            //     root,
            //     () => runMorph(root, to, engineOpts),
            //     { mode: toDeferMode(schedule), rebootstrap: CFG.rebootstrap !== false }
            // );
			_ret = await deferDOM(
  root,
  () => runMorph(root, to, engineOpts),
  { mode: toDeferMode(schedule), rebootstrap: CFG.rebootstrap !== false }
);

        } else {
            _ret = await runMorph(root, to, engineOpts);
        }

        emit("onMeasure", "morph", t0, typeof performance !== "undefined" && performance.now ? performance.now() : Date.now(), { root });

        // Secondary capture path: if engine returned a summary, prefer it
        try {
            if (_ret && typeof _ret === "object" && _ret.summary != null) {
                _patchSummary = _ret.summary;
            }
        } catch {}

        // Post‑morph: bind all added nodes in small slices; coalesce effects for each node.
        const items = addedQueue.filter(isElement);
        if (items.length) {
            await forEachChunked(
                items,
                async (node) => {
                    await deferEffects(() => applyDirectivesTree(node, ctx));
                    emit("nodeAdded", node, ctx);
                },
                schedule,
                /*budget*/ 7,
                /*maxPerSlice*/ 64
            );
        }

        // Forward instrumentation
        //emit("afterMorph", root, api, { summary: _patchSummary });
        emit("afterMorph", root, { summary: _patchSummary });


    }

    // Public API
    const api = { morph, replace, hydrate, configure, use, on };
    return api;
}

// ───────────────────────────────────────────────────────────────────────────────
// Back‑compat wrapper
// ───────────────────────────────────────────────────────────────────────────────
export function liveDomAdapter() {
    const adapter = createLiveDomAdapter();
    return function mountMorph(root, htmlOrNode, opts) {
        adapter.morph(root, htmlOrNode, { morph: opts || {} });
        return {
            update(next) {
                adapter.morph(root, next, { morph: opts || {} });
            },
        };
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Internals
// ───────────────────────────────────────────────────────────────────────────────
function deepMerge(a, b) {
    const out = Array.isArray(a) ? a.slice() : Object.assign({}, a);
    for (const k in b) {
        const v = b[k];
        if (v && typeof v === "object" && !Array.isArray(v)) out[k] = deepMerge(out[k] || {}, v);
        else out[k] = v;
    }
    return out;
}

function buildEngineOptions(CFG, callOpts, hooks) {
    const m = deepMerge(CFG.morph || {}, callOpts.morph || {});
    return {
        childrenOnly: !!m.childrenOnly,
        getNodeKey: typeof m.getNodeKey === "function" ? m.getNodeKey : undefined,
        staticAttr: m.staticAttr != null ? m.staticAttr : "data-rn-nomorph",
        preserveFocus: m.preserveFocus !== false,
        preserveActiveValue: m.preserveActiveValue !== false,
        preserveScroll: !!m.preserveScroll,
        diffClass: m.diffClass !== false,
        diffStyle: !!m.diffStyle,
        ...hooks
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Global Attachment & Default Export (Fixed)
// ───────────────────────────────────────────────────────────────────────────────

// Attach to global scope for non-module environments or global access
if (typeof globalThis !== "undefined") {
    globalThis.RawNodeReactiveLiveDomAdapter = { createLiveDomAdapter, liveDomAdapter };
}

// Standard ESM Default Export
export default { createLiveDomAdapter, liveDomAdapter };
