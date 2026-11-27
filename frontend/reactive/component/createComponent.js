
// resources/assets/js/reactive/component/createComponent.js

/* eslint-env browser, node */
/* ──────────────────────────────────────────────────────────────────────────────
 * rawnode-reactive – createComponent()
 * Build-free, zero-dep, fine-grained, non-blocking component factory.
 *
 * Compatibility:
 *  - Keeps legacy `component(name, setupOrRender, options?)` shim.
 *  - Does not remove behavior; everything here is additive & opt-in.
 *
 * Security/accessibility defaults:
 *  - Escapes by default (string templates only become DOM when user constructs
 *    nodes themselves; advanced HTML opt-ins live in directives).
 *
 * SSR/Hydration:
 *  - Safe hydration path that *attaches* effects & listeners without clobbering
 *    existing DOM (via the Live DOM adapter + compileAll bridge).
 * ───────────────────────────────────────────────────────────────────────────── */

"use strict";

// ───────────────────────────────────────────────────────────────────────────────
// Imports (kept minimal; zero deps; build-free)
// ───────────────────────────────────────────────────────────────────────────────
import { signal, computed, effect, memo, batch, onCleanup, deferEffects } from "../libs/effect-shim.js"; // cooperative scheduler + integration hooks. :contentReference[oaicite:3]{index=3}

import { createLiveDomAdapter } from "../libs/liveDomAdapter.js"; // hydration + morph bridge (non-blocking). :contentReference[oaicite:4]{index=4}
import { compileAll } from "../libs/compile-all.js"; // advanced-first, then registry. :contentReference[oaicite:5]{index=5}
import { getDirectiveSchedulerPolicy } from "../libs/directives.js"; // default scheduler policy. :contentReference[oaicite:6]{index=6}
import { _callPlugins } from "./plugins.js"; // scoped plugin bus; veto-aware. :contentReference[oaicite:7]{index=7}
import { styleScope as makeStyleScope } from "./styleScope.js"; // non-blocking scoped CSS. :contentReference[oaicite:8]{index=8}

const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : typeof global !== "undefined" ? global : {};
const HAS_DOC = typeof document !== "undefined" && !!document;

// ───────────────────────────────────────────────────────────────────────────────
// Types (JSDoc)
// ───────────────────────────────────────────────────────────────────────────────
/**
 * @typedef {'microtask'|'raf'|'idle'} ScheduleMode
 * @typedef {{ mode?:ScheduleMode, sliceMs?:number }} SchedulerOpts
 * @typedef {Object} ComponentDefinition
 * @property {string} name
 * @property {function(ComponentContext): (Node|DocumentFragment|HTMLElement|string|Promise<Node|DocumentFragment|HTMLElement|string>)} template
 * @property {(ctx:ComponentContext)=>({ state?:any, methods?:any, provide?:Record<string,any> }|void)=} setup
 * @property {string[]|Record<string,{default?:any,validate?:(v:any)=>boolean>=} } [props]
 * @property {string[]} [slots]
 * @property {string|(()=>string)} [style]                         // scoped (attr) by default
 * @property {boolean|Record<string,any>} [directives]             // pass-through to compile layer
 * @property {{ mode?:ScheduleMode, sliceMs?:number }} [scheduler] // per-component scheduler hint
 * @property {Array<any>} [plugins]                                // optional plugin instances (scoped)
 */

/**
 * @typedef {Object} ComponentContext
 * @property {string} name
 * @property {string} uid
 * @property {Element|null} el
 * @property {(():boolean)&{set(next:boolean):void}} isMounted
 * @property {Readonly<Record<string,any>>} props
 * @property {Record<string, () => Node[]>} slots
 * @property {(key:string, value:any)=>void} provide
 * @property {(key:string, fallback?:any)=>any} inject
 * @property {typeof signal} signal
 * @property {typeof computed} computed
 * @property {typeof effect} effect
 * @property {typeof memo} memo
 * @property {typeof batch} batch
 * @property {typeof onCleanup} onCleanup
 * @property {(fn:(err:any)=>void)=>void} onError
 * @property {(fn:()=>void)=>void} onMount
 * @property {(fn:()=>void)=>void} onUnmount
 * @property {(fn:()=>void)=>void} onBeforeUpdate
 * @property {(fn:()=>void)=>void} onUpdate
 * @property {{ setPolicy:(opts:SchedulerOpts)=>void, nextTick:(fn:Function)=>void, postMeasure:(fn:Function)=>void }} schedule
 */

// ───────────────────────────────────────────────────────────────────────────────
// Small utilities (no allocations on hot paths)
// ───────────────────────────────────────────────────────────────────────────────
const qMicro =
    typeof queueMicrotask === "function"
        ? queueMicrotask
        : (fn) =>
              Promise.resolve()
                  .then(fn)
                  .catch(() => {});

let _uidCounter = 0;
function newUid() {
    _uidCounter++;
    return "c_" + _uidCounter.toString(36);
}

// NOTE:
// Keep this module import-safe on Node/SSR:
// - Avoid top-level awaits / mount-time placeholders.
// - Live DOM adapter work happens inside mount() paths guarded by HAS_DOC.

/** Micro scheduler for ctx.schedule (policy inherits from directives). */
function buildScheduler(policy) {
    let mode = (policy && policy.mode) || "microtask";
    let sliceMs = (policy && policy.budgetMs | 0) || 7; // keep in sync with directives' default. :contentReference[oaicite:9]{index=9}

    function nextTick(fn) {
        if (typeof fn !== "function") return;
        if (mode === "raf" && typeof G.requestAnimationFrame === "function") {
            G.requestAnimationFrame(() => fn());
        } else if (mode === "idle" && typeof G.requestIdleCallback === "function") {
            G.requestIdleCallback(() => fn(), { timeout: Math.max(4, sliceMs) });
        } else {
            qMicro(fn);
        }
    }

    // Run after layout/paint; uses double-rAF when available.
    function postMeasure(fn) {
        if (typeof fn !== "function") return;
        if (typeof G.requestAnimationFrame === "function") {
            G.requestAnimationFrame(() => G.requestAnimationFrame(() => fn()));
        } else {
            setTimeout(() => setTimeout(() => fn(), 0), 0);
        }
    }

    function setPolicy(next = {}) {
        if (next && next.mode) mode = String(next.mode);
        if (next && typeof next.sliceMs === "number") sliceMs = next.sliceMs | 0;
    }

    return { setPolicy, nextTick, postMeasure };
}

/** Normalize slots: { name: () => Node[] } */
function normalizeSlots(slots) {
    const out = Object.create(null);
    if (!slots) return out;
    for (const k in slots) {
        const v = slots[k];
        out[k] = typeof v === "function" ? v : () => (Array.isArray(v) ? v : [v]);
    }
    return out;
}

/** Defensive function runner; sends errors to onError + plugins. */
function safe(fn, onError, label) {
    if (typeof fn !== "function") return;
    try {
        return fn();
    } catch (e) {
        try {
            onError && onError(e);
        } catch {}
        try {
            _callPlugins("onError", null, e);
        } catch {} // scoped plugins may ignore. :contentReference[oaicite:10]{index=10}
    }
    return undefined;
}

/** Resolve props with defaults + validators. No allocations on fast path. */
function resolveProps(def, incoming) {
    const src = incoming || {};
    const out = {};
    if (Array.isArray(def)) {
        for (let i = 0; i < def.length; i++) {
            const k = def[i];
            out[k] = Object.prototype.hasOwnProperty.call(src, k) ? src[k] : undefined;
        }
        return out;
    }
    const spec = def || {};
    for (const k in spec) {
        const rule = spec[k] || {};
        const has = Object.prototype.hasOwnProperty.call(src, k);
        const v = has ? src[k] : rule.default;
        if (typeof rule.validate === "function" && has) {
            try {
                if (rule.validate(v) !== true) {
                    // dev hint; non-fatal
                    try {
                        console.warn(`[createComponent] invalid prop "${k}" in "${(spec && spec.name) || ""}"`);
                    } catch {}
                }
            } catch {}
        }
        out[k] = v;
    }
    // include any extra keys (loose mode)
    for (const k in src) {
        if (!Object.prototype.hasOwnProperty.call(out, k)) out[k] = src[k];
    }
    return out;
}

/** Minimal slot filler: replaces <slot name="..."> with provided nodes (once). */
function fillSlots(root, slotsMap) {
    if (!root || !slotsMap) return;
    const slots = [];
    if (root.nodeType === 1 && /** @type {Element} */ (root).matches && /** @type {Element} */ (root).matches("slot")) {
        slots.push(/** @type {Element} */ (root));
    }
    if (root.querySelectorAll) {
        const all = /** @type {Element} */ (root).querySelectorAll("slot");
        for (let i = 0; i < all.length; i++) slots.push(all[i]);
    }
    for (let i = 0; i < slots.length; i++) {
        const s = slots[i];
        const name = s.getAttribute("name") || "default";
        const getNodes = slotsMap[name];
        if (typeof getNodes === "function") {
            const nodes = getNodes() || [];
            for (let j = 0; j < nodes.length; j++) {
                try {
                    s.parentNode && s.parentNode.insertBefore(nodes[j], s);
                } catch {}
            }
            try {
                s.parentNode && s.parentNode.removeChild(s);
            } catch {}
        }
    }
}

// ───────────────────────────────────────────────────────────────────────────────
// Public API
// ───────────────────────────────────────────────────────────────────────────────

/**
 * Create a RawNode Reactive component. Lightweight, build-free, non-blocking.
 * @param {ComponentDefinition} definition
 */
export function createComponent(definition) {
    if (!definition || typeof definition !== "object") throw new TypeError("[createComponent] definition object is required");
    if (typeof definition.template !== "function") throw new TypeError(`[createComponent] "${definition.name || "Component"}" requires a template(ctx)`);
    const NAME = String(definition.name || "Component");

    // Let plugins veto or decorate creation (factory-level tap).
    try {
        _callPlugins("onBeforeCreate", definition);
    } catch {} // optional hook; ignored by default. :contentReference[oaicite:11]{index=11}

    // Pre-compute scheduler policy (inherits from directives by default).
    const basePolicy = getDirectiveSchedulerPolicy() || { mode: "microtask", budgetMs: 7 }; // matches directives layer. :contentReference[oaicite:12]{index=12}
    const schedule = buildScheduler(Object.assign({}, basePolicy, definition.scheduler || {}));

    // Style scope handle (created lazily on first mount to keep factory cheap).
    let scopeFactory = null;

    /**
     * Component instance handle (returned by mount()).
     * We keep the surface small + stable and avoid capturing per-call closures in hot paths.
     */
    function makeInstance(target, rawProps, userChildren, runtime = {}) {
        if (HAS_DOC === false) throw new Error("[createComponent] mount() requires a DOM");

        /** @type {Element|DocumentFragment|null} */
        let root = null;
        /** @type {Element|null} */
        let el = null;

        const uid = newUid();
        let disposed = false;
        let hydrateCleanup = null;
        const hydrationController = new AbortController();
        const mounted = signal(false);
        const propsSig = signal(resolveProps(definition.props, rawProps));
        const slots = normalizeSlots(userChildren);
        const provideBag = Object.create((runtime.parentCtx && runtime.parentCtx.__bag) || null);

        const life = { onMount: [], onUnmount: [], onBeforeUpdate: [], onUpdate: [], onError: [] };

        // SSR/Hydration: allow the wrapper (web components / routers) to pass
        // an initial state bag that can be merged into ctx.state.
        // This is intentionally shallow (objects remain user-owned).
        const ssr = runtime && typeof runtime === "object" && runtime.ssr && typeof runtime.ssr === "object" ? runtime.ssr : null;
        const initialState = ssr && ssr.state && typeof ssr.state === "object" ? ssr.state : runtime && runtime.initialState && typeof runtime.initialState === "object" ? runtime.initialState : null;

        // --- ctx (stable shape; getters avoid reallocation) -----------------------
        /** @type {ComponentContext} */
        const ctx = {
            name: NAME,
            uid,
            el: null,
            isMounted: mounted,
            // ---- NEW: keep these always defined so templates never see `undefined`
            state: initialState && typeof initialState === "object" ? initialState : Object.create(null),
            methods: Object.create(null),
            get props() {
                return propsSig();
            },
            slots,

            provide(key, value) {
                provideBag[key] = value;
            },
            inject(key, fallback) {
                return Object.prototype.hasOwnProperty.call(provideBag, key)
                    ? provideBag[key]
                    : (provideBag[key] = provideBag[key] !== undefined ? provideBag[key] : runtime.parentCtx && runtime.parentCtx.inject ? runtime.parentCtx.inject(key, fallback) : fallback);
            },

            signal,
            computed,
            effect,
            memo,
            batch,
            onCleanup,
            onError(fn) {
                if (typeof fn === "function") life.onError.push(fn);
            },
            onMount(fn) {
                if (typeof fn === "function") life.onMount.push(fn);
            },
            onUnmount(fn) {
                if (typeof fn === "function") life.onUnmount.push(fn);
            },
            onBeforeUpdate(fn) {
                if (typeof fn === "function") life.onBeforeUpdate.push(fn);
            },
            onUpdate(fn) {
                if (typeof fn === "function") life.onUpdate.push(fn);
            },

            schedule,
        };
        // internal bag (for child propagation / SSR hydration)
        Object.defineProperty(ctx, "__bag", { value: provideBag });

        // instance record
        const inst = {
            uid,
            name: NAME,
            get el() {
                return el;
            },
            get ctx() {
                return ctx;
            },

            update(nextProps) {
                const prev = propsSig();
                const next = resolveProps(definition.props, nextProps || {});
                // Call beforeUpdate hooks *synchronously* (veto via plugins allowed).
                runPlugins("onBeforeUpdate", inst, ctx);
                safeList(life.onBeforeUpdate);
                propsSig.set(next);
                // Userland can read ctx.props in effects/handlers (fine-grained via signals core).
                safeList(life.onUpdate);
                runPlugins("onUpdated", inst, ctx); // extra tap for parity with router/store.
            },

            unmount() {
                // idempotent
                if (disposed) return;
                disposed = true;
                hydrationController.abort();
                runPlugins("onBeforeUnmount", inst, ctx);
                // style scope detach (coalesced)
                try {
                    if (scopeFactory && el) scopeFactory.unmount(el);
                } catch {}
                // Release bindings returned by asynchronous hydration as well.
                try { hydrateCleanup?.(); } catch {}
                hydrateCleanup = null;
                // unbind directives + event handlers
                try {
                    unbindAll && unbindAll();
                } catch {}
                // tell the adapter to dispose any per-node disposer buckets if needed
                // (compileAll already does this; adapter path is for morph/hydrate flows).
                // no-op guard.

                safeList(life.onUnmount);
                mounted.set(false);
                runPlugins("onUnmounted", inst, ctx);
            },
        };

        // Register instance with plugins.
        runPlugins("onCreate", inst, ctx);

        // --- NEW: run setup() BEFORE template(), so html`` can read ctx.state/methods
        if (typeof definition.setup === "function") {
            try {
                const bag = definition.setup(ctx) || {};
                if (bag && bag.provide && typeof bag.provide === "object") {
                    for (const k in bag.provide) ctx.provide(k, bag.provide[k]);
                }
                if (bag && bag.methods && typeof bag.methods === "object") {
                    // expose as ctx.methods and also flatten onto ctx for r-on:click=dec
                    ctx.methods = bag.methods;
                    for (const k in bag.methods) if (!(k in ctx)) ctx[k] = bag.methods[k];
                }
                if (bag && bag.state && typeof bag.state === "object") {
                    // Merge into existing state (keeps SSR-provided initial state)
                    // while still allowing setup() to extend/override.
                    if (ctx.state && typeof ctx.state === "object") Object.assign(ctx.state, bag.state);
                    else ctx.state = bag.state;
                }
                if (typeof bag.onCleanup === "function") {
                    onCleanup(bag.onCleanup);
                }
            } catch (e) {
                bubbleError(e);
            }
        }

        // 1) Materialize template (now safe: ctx.state/ctx.methods populated)
        let templateOut = definition.template(ctx);
        // NOTE: Users may return a Promise for lazy templates; attach non-blocking.
        // We avoid blocking the event loop by deferring heavy DOM insert + compile. :contentReference[oaicite:13]{index=13}
        const doAttach = (nodeOrStr) => {
            if (disposed) return;
            if (nodeOrStr == null) {
                root = document.createDocumentFragment();
            } else if (typeof nodeOrStr === "string") {
                // Safe-by-default: treat strings as text (no HTML parsing).
                root = document.createTextNode(String(nodeOrStr));
            } else {
                root = /** @type {Node} */ (nodeOrStr);
            }

            // Resolve root element for scoping + binding
            el = root && root.nodeType === 1 ? /** @type {Element} */ (root) : root && root.nodeType === 11 ? /** @type {DocumentFragment} */ (root) : target && target.nodeType === 1 ? /** @type {Element} */ (target) : null;
            ctx.el = el && el.nodeType === 1 ? /** @type {Element} */ (el) : target && target.nodeType === 1 ? /** @type {Element} */ (target) : null;

            // 2) Insert/morph/hydrate
            const policy = getDirectiveSchedulerPolicy() || { mode: "microtask", budgetMs: 7 }; // aligns with directives scheduler. :contentReference[oaicite:14]{index=14}
            const adapter = createLiveDomAdapter(); // provides hydrate + morph + rebind. :contentReference[oaicite:15]{index=15}

            // Style scope: lazily create and mount (idempotent per-instance).
            if (definition.style && el && el.nodeType === 1) {
                const css = typeof definition.style === "function" ? String(definition.style()) : String(definition.style);
                scopeFactory = makeStyleScope(css, { mode: "attr", name: NAME });
                // scope mount is effect-coalesced and non-blocking internally. :contentReference[oaicite:16]{index=16}
                try {
                    scopeFactory.mount(/** @type {Element} */ (ctx.el));
                } catch {}
            }

            // Fill <slot> nodes before binding directives (so r-* can see final subtree).
            try {
                fillSlots(root, slots);
            } catch {}

            // Choose attach mode
            const HYDRATE = runtime && runtime.hydrate === true;
            const CHILDREN_ONLY = runtime && runtime.childrenOnly === true;

            // Perform DOM attach in a coalesced wave; directive binding occurs after.
            deferEffects(async () => {
                try {
                    if (disposed) return;
                    if (HYDRATE === true && target && target.nodeType === 1) {
                        // attach listeners/effects to the existing DOM only. :contentReference[oaicite:17]{index=17}
                        const cleanup = await adapter.hydrate(/** @type {Element} */ (target), ctx, { schedule: policy.mode, signal: hydrationController.signal });
                        if (disposed) { cleanup?.(); return; }
                        hydrateCleanup = cleanup;
                        runPlugins("onAfterHydrate", inst, ctx);
                    } else {
                        // Mount: replace/append into target without long tasks.
                        if (target && (target.nodeType === 1 || target.nodeType === 11)) {
                            if (CHILDREN_ONLY === true && target.nodeType === 1 && root && root.nodeType) {
                                // children-only replace to preserve attrs on target.
                                await adapter.morph(/** @type {Element} */ (target), /** @type {Node} */ (root), { morph: { childrenOnly: true }, schedule: policy.mode });
                            } else {
                                // Default: replace children of target with root subtree.
                                if (root && root.nodeType === 11) {
                                    // fragment: append its children
                                    target.textContent = "";
                                    target.appendChild(root);
                                } else if (root && root.nodeType) {
                                    target.textContent = "";
                                    target.appendChild(root);
                                }
                            }
                        }
                        if (disposed) return;
                        runPlugins("onAfterMountDom", inst, ctx);
                    }

                    if (disposed) return;
                    // After mount/hydrate, (re)bind directives across the root in small slices. :contentReference[oaicite:18]{index=18}
                    if (ctx.el) {
                        unbindAll = compileAll(/** @type {Element} */ (ctx.el), ctx);
                    } else if (target && target.nodeType === 1) {
                        unbindAll = compileAll(/** @type {Element} */ (target), ctx);
                    }

                    if (disposed) { unbindAll?.(); unbindAll = null; return; }
                    // mark mounted + fire lifecycles
                    mounted.set(true);
                    if (disposed) return;
                    safeList(life.onMount, true);
                    if (disposed) return;
                    runPlugins("onMounted", inst, ctx);
                } catch (e) {
                    if (!disposed) bubbleError(e);
                }
            });
        };

        let unbindAll = null;

        function bubbleError(err) {
            // local handlers
            for (let i = 0; i < life.onError.length; i++) {
                try {
                    life.onError[i](err);
                } catch {}
            }
            try {
                _callPlugins("onError", inst, ctx, err);
            } catch {} // plugin-level error tap. :contentReference[oaicite:19]{index=19}
            try {
                console.error(`[${NAME}]`, err);
            } catch {}
        }

        function runPlugins(name, a, b) {
            try {
                _callPlugins(name, a, b);
            } catch {}
        }
        function safeList(list, stopOnDispose = false) {
            for (let i = 0; i < list.length; i++) {
                if (stopOnDispose && disposed) break;
                try {
                    list[i]();
                } catch (e) {
                    bubbleError(e);
                }
            }
        }

        // Resolve & attach (string/Node/Fragment or Promise thereof)
        if (templateOut && typeof templateOut.then === "function") {
            templateOut.then(doAttach).catch(bubbleError);
        } else {
            doAttach(templateOut);
        }

        return inst;
    } // makeInstance()

    // The factory surface (stable, minimal)
    return {
        /**
         * Mount into a DOM node or DocumentFragment.
         * @param {Element|DocumentFragment} target
         * @param {Record<string,any>=} props
         * @param {Record<string,()=>Node[]>=} children
         * @param {{ parentCtx?:ComponentContext, hydrate?:boolean, childrenOnly?:boolean }=} runtime
         * @returns {{ update:(next?:Record<string,any>)=>void, unmount:()=>void, readonly el:Element|null, readonly ctx:ComponentContext }}
         */
        mount(target, props, children, runtime) {
            return makeInstance(target, props, children, runtime || {});
        },
        // sugar so this factory is callable and returns the initial view (legacy-compatible)
        __call__(props = {}, children = {}) {
            return definition.template(makeFakeCtx(NAME, props, children, schedule));
        },

        // Expose for tooling/dev
        get name() {
            return NAME;
        },
    };
}

/**
 * Create a RawNode Reactive component. Lightweight, build-free, non-blocking.
 * @param {ComponentDefinition} definition
 */
export function createApp(definition) {
    if (!definition || typeof definition !== "object") throw new TypeError("[createComponent] definition object is required");
    if (typeof definition.template !== "function") throw new TypeError(`[createComponent] "${definition.name || "Component"}" requires a template(ctx)`);
    const NAME = String(definition.name || "Component");

    // Let plugins veto or decorate creation (factory-level tap).
    try {
        _callPlugins("onBeforeCreate", definition);
    } catch {} // optional hook; ignored by default. :contentReference[oaicite:11]{index=11}

    // Pre-compute scheduler policy (inherits from directives by default).
    const basePolicy = getDirectiveSchedulerPolicy() || { mode: "microtask", budgetMs: 7 }; // matches directives layer. :contentReference[oaicite:12]{index=12}
    const schedule = buildScheduler(Object.assign({}, basePolicy, definition.scheduler || {}));

    // Style scope handle (created lazily on first mount to keep factory cheap).
    let scopeFactory = null;

    /**
     * Component instance handle (returned by mount()).
     * We keep the surface small + stable and avoid capturing per-call closures in hot paths.
     */
    function makeInstance(target, rawProps, userChildren, runtime = {}) {
        if (HAS_DOC === false) throw new Error("[createComponent] mount() requires a DOM");

        /** @type {Element|DocumentFragment|null} */
        let root = null;
        /** @type {Element|null} */
        let el = null;

        const uid = newUid();
        let disposed = false;
        let hydrateCleanup = null;
        const hydrationController = new AbortController();
        const mounted = signal(false);
        const propsSig = signal(resolveProps(definition.props, rawProps));
        const slots = normalizeSlots(userChildren);
        const provideBag = Object.create((runtime.parentCtx && runtime.parentCtx.__bag) || null);

        const life = { onMount: [], onUnmount: [], onBeforeUpdate: [], onUpdate: [], onError: [] };

        // SSR/Hydration: allow the wrapper (web components / routers) to pass
        // an initial state bag that can be merged into ctx.state.
        // This is intentionally shallow (objects remain user-owned).
        const ssr = runtime && typeof runtime === "object" && runtime.ssr && typeof runtime.ssr === "object" ? runtime.ssr : null;
        const initialState = ssr && ssr.state && typeof ssr.state === "object" ? ssr.state : runtime && runtime.initialState && typeof runtime.initialState === "object" ? runtime.initialState : null;

        // --- ctx (stable shape; getters avoid reallocation) -----------------------
        /** @type {ComponentContext} */
        const ctx = {
            name: NAME,
            uid,
            el: null,
            isMounted: mounted,
            // ---- NEW: keep these always defined so templates never see `undefined`
            state: initialState && typeof initialState === "object" ? initialState : Object.create(null),
            methods: Object.create(null),
            get props() {
                return propsSig();
            },
            slots,

            provide(key, value) {
                provideBag[key] = value;
            },
            inject(key, fallback) {
                return Object.prototype.hasOwnProperty.call(provideBag, key)
                    ? provideBag[key]
                    : (provideBag[key] = provideBag[key] !== undefined ? provideBag[key] : runtime.parentCtx && runtime.parentCtx.inject ? runtime.parentCtx.inject(key, fallback) : fallback);
            },

            signal,
            computed,
            effect,
            memo,
            batch,
            onCleanup,
            onError(fn) {
                if (typeof fn === "function") life.onError.push(fn);
            },
            onMount(fn) {
                if (typeof fn === "function") life.onMount.push(fn);
            },
            onUnmount(fn) {
                if (typeof fn === "function") life.onUnmount.push(fn);
            },
            onBeforeUpdate(fn) {
                if (typeof fn === "function") life.onBeforeUpdate.push(fn);
            },
            onUpdate(fn) {
                if (typeof fn === "function") life.onUpdate.push(fn);
            },

            schedule,
        };
        // internal bag (for child propagation / SSR hydration)
        Object.defineProperty(ctx, "__bag", { value: provideBag });

        // instance record
        const inst = {
            uid,
            name: NAME,
            get el() {
                return el;
            },
            get ctx() {
                return ctx;
            },

            update(nextProps) {
                const prev = propsSig();
                const next = resolveProps(definition.props, nextProps || {});
                // Call beforeUpdate hooks *synchronously* (veto via plugins allowed).
                runPlugins("onBeforeUpdate", inst, ctx);
                safeList(life.onBeforeUpdate);
                propsSig.set(next);
                // Userland can read ctx.props in effects/handlers (fine-grained via signals core).
                safeList(life.onUpdate);
                runPlugins("onUpdated", inst, ctx); // extra tap for parity with router/store.
            },

            unmount() {
                // idempotent
                if (disposed) return;
                disposed = true;
                hydrationController.abort();
                runPlugins("onBeforeUnmount", inst, ctx);
                // style scope detach (coalesced)
                try {
                    if (scopeFactory && el) scopeFactory.unmount(el);
                } catch {}
                // Release bindings returned by asynchronous hydration as well.
                try { hydrateCleanup?.(); } catch {}
                hydrateCleanup = null;
                // unbind directives + event handlers
                try {
                    unbindAll && unbindAll();
                } catch {}
                // tell the adapter to dispose any per-node disposer buckets if needed
                // (compileAll already does this; adapter path is for morph/hydrate flows).
                // no-op guard.

                safeList(life.onUnmount);
                mounted.set(false);
                runPlugins("onUnmounted", inst, ctx);
            },
        };

        // Register instance with plugins.
        runPlugins("onCreate", inst, ctx);

        // --- NEW: run setup() BEFORE template(), so html`` can read ctx.state/methods
        if (typeof definition.setup === "function") {
            try {
                const bag = definition.setup(ctx) || {};
                if (bag && bag.provide && typeof bag.provide === "object") {
                    for (const k in bag.provide) ctx.provide(k, bag.provide[k]);
                }
                if (bag && bag.methods && typeof bag.methods === "object") {
                    // expose as ctx.methods and also flatten onto ctx for r-on:click=dec
                    ctx.methods = bag.methods;
                    for (const k in bag.methods) if (!(k in ctx)) ctx[k] = bag.methods[k];
                }
                if (bag && bag.state && typeof bag.state === "object") {
                    // Merge into existing state (keeps SSR-provided initial state)
                    // while still allowing setup() to extend/override.
                    if (ctx.state && typeof ctx.state === "object") Object.assign(ctx.state, bag.state);
                    else ctx.state = bag.state;
                }
                if (typeof bag.onCleanup === "function") {
                    onCleanup(bag.onCleanup);
                }
            } catch (e) {
                bubbleError(e);
            }
        }

        // 1) Materialize template (now safe: ctx.state/ctx.methods populated)
        let templateOut = definition.template(ctx);
        // NOTE: Users may return a Promise for lazy templates; attach non-blocking.
        // We avoid blocking the event loop by deferring heavy DOM insert + compile. :contentReference[oaicite:13]{index=13}
        const doAttach = (nodeOrStr) => {
            if (disposed) return;
            if (nodeOrStr == null) {
                root = document.createDocumentFragment();
            } else if (typeof nodeOrStr === "string") {
                // Safe-by-default: treat strings as text (no HTML parsing).
                root = document.createTextNode(String(nodeOrStr));
            } else {
                root = /** @type {Node} */ (nodeOrStr);
            }

            // Resolve root element for scoping + binding
            el = root && root.nodeType === 1 ? /** @type {Element} */ (root) : root && root.nodeType === 11 ? /** @type {DocumentFragment} */ (root) : target && target.nodeType === 1 ? /** @type {Element} */ (target) : null;
            ctx.el = el && el.nodeType === 1 ? /** @type {Element} */ (el) : target && target.nodeType === 1 ? /** @type {Element} */ (target) : null;

            // 2) Insert/morph/hydrate
            const policy = getDirectiveSchedulerPolicy() || { mode: "microtask", budgetMs: 7 }; // aligns with directives scheduler. :contentReference[oaicite:14]{index=14}
            const adapter = createLiveDomAdapter(); // provides hydrate + morph + rebind. :contentReference[oaicite:15]{index=15}

            // Style scope: lazily create and mount (idempotent per-instance).
            if (definition.style && el && el.nodeType === 1) {
                const css = typeof definition.style === "function" ? String(definition.style()) : String(definition.style);
                scopeFactory = makeStyleScope(css, { mode: "attr", name: NAME });
                // scope mount is effect-coalesced and non-blocking internally. :contentReference[oaicite:16]{index=16}
                try {
                    scopeFactory.mount(/** @type {Element} */ (ctx.el));
                } catch {}
            }

            // Fill <slot> nodes before binding directives (so r-* can see final subtree).
            try {
                fillSlots(root, slots);
            } catch {}

            // Choose attach mode
            const HYDRATE = runtime && runtime.hydrate === true;
            const CHILDREN_ONLY = runtime && runtime.childrenOnly === true;

            // Perform DOM attach in a coalesced wave; directive binding occurs after.
            deferEffects(async () => {
                try {
                    if (disposed) return;
                    if (HYDRATE === true && target && target.nodeType === 1) {
                        // attach listeners/effects to the existing DOM only. :contentReference[oaicite:17]{index=17}
                        const cleanup = await adapter.hydrate(/** @type {Element} */ (target), ctx, { schedule: policy.mode, signal: hydrationController.signal });
                        if (disposed) { cleanup?.(); return; }
                        hydrateCleanup = cleanup;
                        runPlugins("onAfterHydrate", inst, ctx);
                    } else {
                        // Mount: replace/append into target without long tasks.
                        if (target && (target.nodeType === 1 || target.nodeType === 11)) {
                            if (CHILDREN_ONLY === true && target.nodeType === 1 && root && root.nodeType) {
                                // children-only replace to preserve attrs on target.
                                await adapter.morph(/** @type {Element} */ (target), /** @type {Node} */ (root), { morph: { childrenOnly: true }, schedule: policy.mode });
                            } else {
                                // Default: replace children of target with root subtree.
                                if (root && root.nodeType === 11) {
                                    // fragment: append its children
                                    target.textContent = "";
                                    target.appendChild(root);
                                } else if (root && root.nodeType) {
                                    target.textContent = "";
                                    target.appendChild(root);
                                }
                            }
                        }
                        if (disposed) return;
                        runPlugins("onAfterMountDom", inst, ctx);
                    }

                    if (disposed) return;
                    // After mount/hydrate, (re)bind directives across the root in small slices. :contentReference[oaicite:18]{index=18}
                    if (ctx.el) {
                        unbindAll = compileAll(/** @type {Element} */ (ctx.el), ctx);
                    } else if (target && target.nodeType === 1) {
                        unbindAll = compileAll(/** @type {Element} */ (target), ctx);
                    }

                    if (disposed) { unbindAll?.(); unbindAll = null; return; }
                    // mark mounted + fire lifecycles
                    mounted.set(true);
                    if (disposed) return;
                    safeList(life.onMount, true);
                    if (disposed) return;
                    runPlugins("onMounted", inst, ctx);
                } catch (e) {
                    if (!disposed) bubbleError(e);
                }
            });
        };

        let unbindAll = null;

        function bubbleError(err) {
            // local handlers
            for (let i = 0; i < life.onError.length; i++) {
                try {
                    life.onError[i](err);
                } catch {}
            }
            try {
                _callPlugins("onError", inst, ctx, err);
            } catch {} // plugin-level error tap. :contentReference[oaicite:19]{index=19}
            try {
                console.error(`[${NAME}]`, err);
            } catch {}
        }

        function runPlugins(name, a, b) {
            try {
                _callPlugins(name, a, b);
            } catch {}
        }
        function safeList(list, stopOnDispose = false) {
            for (let i = 0; i < list.length; i++) {
                if (stopOnDispose && disposed) break;
                try {
                    list[i]();
                } catch (e) {
                    bubbleError(e);
                }
            }
        }

        // Resolve & attach (string/Node/Fragment or Promise thereof)
        if (templateOut && typeof templateOut.then === "function") {
            templateOut.then(doAttach).catch(bubbleError);
        } else {
            doAttach(templateOut);
        }

        return inst;
    } // makeInstance()

    // The factory surface (stable, minimal)
    return {
        /**
         * Mount into a DOM node or DocumentFragment.
         * @param {Element|DocumentFragment} target
         * @param {Record<string,any>=} props
         * @param {Record<string,()=>Node[]>=} children
         * @param {{ parentCtx?:ComponentContext, hydrate?:boolean, childrenOnly?:boolean }=} runtime
         * @returns {{ update:(next?:Record<string,any>)=>void, unmount:()=>void, readonly el:Element|null, readonly ctx:ComponentContext }}
         */
        mount(target, props, children, runtime) {
            return makeInstance(target, props, children, runtime || {});
        },
        // sugar so this factory is callable and returns the initial view (legacy-compatible)
        __call__(props = {}, children = {}) {
            return definition.template(makeFakeCtx(NAME, props, children, schedule));
        },

        // Expose for tooling/dev
        get name() {
            return NAME;
        },
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Legacy shim: component(name, setupOrRender, options?) → ComponentFactory
// Keeps existing code working unchanged. The returned object has .mount() etc.
// ───────────────────────────────────────────────────────────────────────────────
/**
 *
 */

/**
 * Define a component.
 * @param {string} name
 * @param {(props:any, ctx:{slots?:Record<string,any>}) => Node|DocumentFragment|string|{view:Node|DocumentFragment|string}} setupOrRender
 * @param {{ scopedStyles?:boolean, schedule?:'microtask'|'raf'|'idle' }} [options]
 * @returns {Function} ComponentFactory
 */

export function component(name, setupOrRender, options = {}) {
    if (typeof setupOrRender !== "function") throw new TypeError("[component] setupOrRender must be a function");
    const def = {
        name: String(name || "Component"),
        template(ctx) {
            // Keep legacy call-shape: (props, ctx) → Node|string|Fragment|Promise<...>
            return setupOrRender(ctx.props, ctx);
        },
        // pass through opt-ins additively
        props: options.props || undefined,
        style: options.style || undefined,
        directives: options.directives || undefined,
        scheduler: options.scheduler || undefined,
        setup: options.setup || undefined,
        plugins: options.plugins || undefined,
    };
    const api = createComponent(def);
    // Legacy callable behavior: factory(props, slots) → initial view
    function legacyCallable(userProps = {}, userSlots = {}) {
        return def.template(makeFakeCtx(def.name, userProps, userSlots, buildScheduler(getDirectiveSchedulerPolicy() || {})));
    }
    legacyCallable.mount = api.mount;
    legacyCallable.__rnr = { name: def.name, options };
    legacyCallable.__setup = setupOrRender;
    return legacyCallable;
}

// ───────────────────────────────────────────────────────────────────────────────
// Helpers (non-exported)
// ───────────────────────────────────────────────────────────────────────────────
function makeFakeCtx(name, props, slots, schedule) {
    // For callable factory preview; not used for mounted instances.
    const isMounted = signal(false);
    return {
        name,
        uid: "preview",
        el: null,
        isMounted,
        get props() {
            return props || {};
        },
        slots: normalizeSlots(slots),
        provide() {},
        inject() {},
        signal,
        computed,
        effect,
        memo,
        batch,
        onCleanup,
        onError() {},
        onMount() {},
        onUnmount() {},
        onBeforeUpdate() {},
        onUpdate() {},
        schedule,
    };
}
