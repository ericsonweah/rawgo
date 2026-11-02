
/* eslint-env browser */
// resources/assets/js/reactive/component/mount.js
"use strict";

import { createLiveDomAdapter } from "../libs/liveDomAdapter.js";
import { compileAll } from "../libs/compile-all.js";
import { applyDirectivesTree, disposeNode, getDirectiveSchedulerPolicy, setDirectiveSchedulerPolicy } from "../libs/directives.js";
import { compileOnBind } from "../libs/directives-on-bind.js";
import { setBindingScheduler } from "../libs/bindings.js";
import { deferEffects } from "../libs/effect-shim.js";
import { processScopedStyles } from "./styleScope.js";
import { _callPlugins as _legacyPluginCall } from "./plugins.js";

let setDeferDomPolicy = null;
try {
    ({ setDeferDomPolicy } = await import("../libs/defer-dom.js"));
} catch {}

let MOUNT_SCHED = { mode: "microtask", sliceMs: 7 };

export function setMountScheduler(p = {}) {
    if (p.mode === "microtask" || p.mode === "raf" || p.mode === "idle") MOUNT_SCHED.mode = p.mode;
    if (typeof p.sliceMs === "number" && p.sliceMs > 0) MOUNT_SCHED.sliceMs = p.sliceMs | 0;

    try { setDirectiveSchedulerPolicy({ mode: MOUNT_SCHED.mode, budgetMs: MOUNT_SCHED.sliceMs }); } catch {}
    try { setBindingScheduler({ mode: MOUNT_SCHED.mode, sliceMs: MOUNT_SCHED.sliceMs }); } catch {}
    try { if (typeof setDeferDomPolicy === "function") setDeferDomPolicy({ mode: MOUNT_SCHED.mode === "microtask" ? "sync" : MOUNT_SCHED.mode, budgetMs: MOUNT_SCHED.sliceMs }); } catch {}
}

function _yieldOnce() {
    if (MOUNT_SCHED.mode === "raf" && typeof requestAnimationFrame === "function") return new Promise((r) => requestAnimationFrame(() => r()));
    if (MOUNT_SCHED.mode === "idle" && typeof requestIdleCallback === "function") return new Promise((r) => requestIdleCallback(() => r(), { timeout: Math.max(4, Math.min(50, MOUNT_SCHED.sliceMs)) }));
    return Promise.resolve();
}

async function _runPhases(phases) {
    for (let i = 0; i < phases.length; i++) {
        const fn = phases[i];
        if (typeof fn !== "function") continue;
        await fn();
        if (i < phases.length - 1) await _yieldOnce();
    }
}

function createBus(list) {
    const plugs = Array.isArray(list) ? list.slice() : [];
    const map = new Map();
    function use(p) {
        if (p && typeof p === "object") {
            plugs.push(p);
            Object.keys(p).forEach((k) => { if (typeof p[k] === "function") on(k, p[k]); });
        }
        return () => {
            const i = plugs.indexOf(p);
            if (i >= 0) plugs.splice(i, 1);
            Object.keys(p || {}).forEach((k) => off(k, p[k]));
        };
    }
    function on(name, fn) {
        if (!map.has(name)) map.set(name, new Set());
        map.get(name).add(fn);
        return () => off(name, fn);
    }
    function off(name, fn) {
        const s = map.get(name);
        if (s) s.delete(fn);
    }
    function emit(name, ...args) {
        for (let i = 0; i < plugs.length; i++) {
            const h = plugs[i] && plugs[i][name];
            if (typeof h === "function") {
                try { if (h(...args) === false) return false; } catch {}
            }
        }
        const s = map.get(name);
        if (!s || s.size === 0) return true;
        for (const fn of s) {
            try { if (fn(...args) === false) return false; } catch {}
        }
        return true;
    }
    return { use, on, off, emit };
}

const INST = new WeakMap();

function _qs(elOrSel) {
    if (typeof elOrSel === "string") return document.querySelector(elOrSel);
    return elOrSel && elOrSel.nodeType === 1 ? elOrSel : null;
}

function _normalizeSlots(slots) {
    const out = Object.create(null);
    if (!slots) return out;
    Object.keys(slots).forEach((k) => {
        const v = slots[k];
        out[k] = typeof v === "function" ? v : () => v;
    });
    return out;
}
function _toNode(v) {
    if (v == null) return document.createTextNode("");
    if (v && v.nodeType != null) return v;
    if (typeof v === "string") {
        const tpl = document.createElement("template");
        tpl.innerHTML = v;
        return tpl.content;
    }
    if (typeof v === "function") return _toNode(v());
    return document.createTextNode(String(v));
}

function _mkCtx(meta, root, props, slots) {
    const policy = getDirectiveSchedulerPolicy && getDirectiveSchedulerPolicy();
    if (!policy) {
        setMountScheduler({
            mode: (policy && policy.mode) || MOUNT_SCHED.mode,
            sliceMs: (policy && policy.budgetMs) || MOUNT_SCHED.sliceMs,
        });
    } else {
        setMountScheduler({ mode: policy.mode, sliceMs: policy.budgetMs | 0 || MOUNT_SCHED.sliceMs });
    }

    const ev = new Map();
    const life = { m: [], u: [], e: [] };
    const bag = Object.create(null);
    const ctx = {
        name: meta.name,
        id: `c_${Math.random().toString(36).slice(2, 8)}`,
        root,
        props: props || {},
        slots: _normalizeSlots(slots),
        provide(k, v) { bag[k] = v; },
        use(k, fb) { return Object.prototype.hasOwnProperty.call(bag, k) ? bag[k] : fb; },
        onMount(fn) { if (typeof fn === "function") life.m.push(fn); },
        onUnmount(fn) { if (typeof fn === "function") life.u.push(fn); },
        onError(fn) { if (typeof fn === "function") life.e.push(fn); },
        emit(event, payload) {
            const set = ev.get(event);
            if (!set) return;
            set.forEach((fn) => { try { fn(payload); } catch {} });
        },
        on(event, fn) {
            if (!ev.has(event)) ev.set(event, new Set());
            ev.get(event).add(fn);
            return () => ev.get(event).delete(fn);
        },
        schedule: MOUNT_SCHED.mode,
        priority: (meta.options && meta.options.priority) || "normal",
        _fireMount() { life.m.forEach((fn) => { try { fn(); } catch {} }); },
        _fireUnmount() { life.u.forEach((fn) => { try { fn(); } catch {} }); },
        _fireError(err) { life.e.forEach((fn) => { try { fn(err); } catch {} }); },
    };
    return ctx;
}

export function mount(Factory, elOrSelector, options = {}) {
    const root = _qs(elOrSelector);
    if (!root) throw new Error("[component.mount] invalid mount target");
    if (!Factory || !Factory.__rnr || typeof Factory.__setup !== "function") {
        throw new TypeError("[component.mount] expected a ComponentFactory created by component()");
    }
    if (INST.has(root)) {
        try { unmount(INST.get(root).handle); } catch {}
    }

    if (options.scheduler) setMountScheduler(options.scheduler);

    const meta = Factory.__rnr;
    const ctx = _mkCtx(meta, root, options.props || {}, options.slots || {});
    if (_legacyPluginCall("onCreate", meta, ctx) === false) {
        return { root, dispose: async () => {}, context: ctx, rerender: async () => {}, setProps: async () => {}, plugin: () => () => {}, on: () => () => {} };
    }

    if (options.context && typeof options.context === "object") {
        Object.keys(options.context).forEach((k) => ctx.provide(k, options.context[k]));
    }

    const bus = createBus(options.plugins || []);
    const adapter = createLiveDomAdapter({
        schedule: MOUNT_SCHED.mode,
        morph: { childrenOnly: false, preserveFocus: true, preserveActiveValue: true, preserveScroll: false },
    });

    let alive = true;
    let inRender = false;
    let lastNode = null; 
    const rebindOnMorph = options.rebindOnMorph !== false;
    const htmlUnsafe = options.htmlUnsafe === true;

    const hasScoped = meta.options && meta.options.scopedStyles === true;
    if (hasScoped) root.__rnrScope = { name: meta.name };

    function projectSlots(frag, slotsObj) {
        if (!frag || !frag.querySelectorAll) return;
        const nodes = frag.querySelectorAll("slot");
        nodes.forEach((s) => {
            const name = s.getAttribute("name") || "default";
            const produce = slotsObj[name] || slotsObj.default;
            const repl = typeof produce === "function" ? produce() : null;
            const node = _toNode(repl);
            s.replaceWith(node || document.createTextNode(""));
        });
    }

    // 🔥 FIX: Pass 'dataContext' correctly to directives
    async function runDirectivePass(targetRoot, dataContext) {
        if (bus.emit("onDirectivePass", { root: targetRoot, phase: "start" }) === false) return;
        await _runPhases([
            async () => {
                try {
                    // 🔥 Pass the actual data context here!
                    compileAll(targetRoot, dataContext); 
                } catch (e) {
                    console.error("Advanced directives failed:", e);
                }
            },
            async () => {
                try {
                     // 🔥 And here!
                    applyDirectivesTree(targetRoot, dataContext);
                } catch (e) {
                    console.error("Core directives failed:", e);
                }
            },
            async () => {
                try {
                    compileOnBind(targetRoot, dataContext); 
                } catch (e) {
                    console.error("Bind/On directives failed:", e);
                }
            },
        ]);
        bus.emit("onDirectivePass", { root: targetRoot, phase: "end" });
    }

    async function renderOnce() {
        if (!alive || inRender) return;
        inRender = true;
        try {
            let view = Factory.__setup(ctx.props, ctx); 
            if (view && typeof view.then === "function") {
                if (meta.options && meta.options.suspense && ctx.slots && typeof ctx.slots.fallback === "function") {
                    await adapter.replace(root, _toNode(ctx.slots.fallback()), { schedule: MOUNT_SCHED.mode, ctx });
                }
                try {
                    view = await view;
                } catch (e) {
                    ctx._fireError(e);
                    bus.emit("onError", e, { phase: "setup" });
                    view = document.createTextNode("");
                }
            }

            let node = _toNode(view);
            projectSlots(node, ctx.slots);

            if (hasScoped && node && node.querySelectorAll) {
                processScopedStyles(root, node, meta.name);
            }

            await deferEffects(async () => {
                if (options.hydrate === true) {
                    if (bus.emit("onBeforeHydrate", { root, ctx }) === false) return;
                    await adapter.hydrate(root, ctx, {
                        schedule: MOUNT_SCHED.mode,
                        on: { afterHydrate() { try { bus.emit("onHydrated", { root, ctx }); } catch {} } },
                    });
                } else {
                    await adapter.replace(root, node, {
                        schedule: MOUNT_SCHED.mode,
                        ctx,
                        htmlUnsafe,
                        on: rebindOnMorph ? {
                            beforeMorph() { try { bus.emit("onMorphStart", { root, ctx }); } catch {} },
                            afterMorph(_mCtx) { try { bus.emit("onMorphEnd", { root, ctx, summary: _mCtx && _mCtx.summary }); } catch {} },
                        } : undefined,
                    });
                }
            });

            lastNode = node;

            // 🔥 FIX: Pass 'ctx' to runDirectivePass so compileAll can see props/methods
            await deferEffects(() => runDirectivePass(root, ctx));

            _legacyPluginCall("onMount", meta, ctx);
            ctx._fireMount();
            if (typeof options.onMounted === "function") {
                try { options.onMounted(ctx); } catch {}
            }

            await _yieldOnce();
        } finally {
            inRender = false;
        }
    }

    renderOnce();

    const handle = {
        root,
        context: ctx,
        async dispose() { return unmount(handle); },
        async rerender() { if (!alive) return; return renderOnce(); },
        async setProps(patch) { if (!alive) return; ctx.props = Object.assign({}, ctx.props, patch || {}); return renderOnce(); },
        plugin(p) { return bus.use(p); },
        on(name, fn) { return bus.on(name, fn); },
    };

    INST.set(root, {
        meta,
        ctx,
        adapter,
        bus,
        handle,
        dispose: async () => {
            try { await deferEffects(() => disposeNode(root)); } catch {}
            try { if (hasScoped && root && root.__rnrScope) { delete root.__rnrScope; } } catch {}
        },
    });

    return handle;
}

export async function unmount(target) {
    const root = target && target.root && target.root.nodeType === 1 ? target.root : target && target.nodeType === 1 ? target : null;
    if (!root) return;
    const rec = INST.get(root);
    if (!rec) return;

    const { ctx, meta, bus } = rec;
    try { ctx._fireUnmount(); } catch {}
    try { _legacyPluginCall("onUnmount", meta, ctx); } catch {}
    try { bus.emit("onBeforeUnmount", { root, ctx }); } catch {}

    try { await rec.dispose(); } catch {}

    try { bus.emit("onUnmounted", { root, ctx }); } catch {}
    INST.delete(root);
}
