
"use strict";

// resources/assets/js/reactive/libs/core.js
/**
 * RawNode-Reactive Core Library
 * -----------------------------
 * Provides core DOM utilities, function component runtime, and non-blocking rendering.
 */ 

// UPDATED: non‑blocking DOM, root‑level event delegation, plugin hooks, direct+ morph patch
import { createLifecycle, batch } from "./reactivity.js"; // keep original import, add batch
import { deferEffects } from "./effect-shim.js"; // cooperative flush (no deps)
import { compileAll } from "./compile-all.js"; // existing directive compiler (optional) :contentReference[oaicite:21]{index=21}

// UPDATED: tiny env shims (no globals leaked)
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_DOC = !!(typeof document !== "undefined" && document);
const rAF = typeof G.requestAnimationFrame === "function" ? G.requestAnimationFrame.bind(G) : (fn) => setTimeout(fn, 0);
const rIC = typeof G.requestIdleCallback === "function" ? G.requestIdleCallback.bind(G) : null;

// Tiny h() that accepts children as strings, Nodes, or arrays
export function h(tag, props, ...children) {
    const el = document.createElement(tag);
    if (props) {
        // events via props.on = { click: fn, input: fn }
        if (props.on && typeof props.on === "object") {
            // UPDATED: route through root-level delegator (fallback to direct)
            for (const type in props.on) {
                const handler = props.on[type];
                if (!HAS_DOC) {
                    el.addEventListener(type, handler);
                    continue;
                }
                const map = getDelegator(props.delegateRoot || document);
                map.on(type, el, handler);
            }
        }

        for (const k in props) {
            if (k === "on") continue;
            if (k === "delegateRoot") continue; // internal
            // UPDATED: class / style maps (ergonomic sugar)
            if (k === "class" && props[k] && typeof props[k] === "object") {
                for (const cn in props[k]) props[k][cn] && el.classList.add(cn);
                continue;
            }
            if (k === "style" && props[k] && typeof props[k] === "object") {
                const st = props[k];
                for (const key in st) el.style.setProperty(key, String(st[key]));
                continue;
            }
            if (k in el) {
                try {
                    el[k] = props[k];
                } catch (_) {
                    el.setAttribute(k, props[k]);
                }
            } else el.setAttribute(k, String(props[k]));
        }
    }
    appendChildren(el, children);
    return el;
}
function appendChildren(el, kids) {
    for (let i = 0; i < kids.length; i++) {
        const c = kids[i];
        if (c == null) continue;
        if (Array.isArray(c)) appendChildren(el, c);
        else if (c.nodeType) el.appendChild(c);
        else el.appendChild(document.createTextNode(String(c)));
    }
}

// UPDATED: DOM plugin bus (local to dom-core; no globals)
const _DOM_PLUGINS = new Set();
function _emit(hook, payload) {
    _DOM_PLUGINS.forEach((p) => {
        try {
            p[hook]?.(payload);
        } catch (_) {}
    });
}
export function useDOM(plugin) {
    if (!plugin || typeof plugin !== "object") return () => {};
    _DOM_PLUGINS.add(plugin);
    return () => _DOM_PLUGINS.delete(plugin);
}

// UPDATED: root-level event delegator
const _delegators = new WeakMap(); // root -> delegator
function getDelegator(root) {
    if (!_delegators.has(root)) _delegators.set(root, createDelegator(root));
    return _delegators.get(root);
}
function createDelegator(root) {
    const handlers = new WeakMap(); // el -> Map<type, fn>
    const active = new Map(); // type -> listener
    const passive = new Set(["wheel", "touchstart", "touchmove", "touchend", "pointerdown", "pointermove", "pointerup"]);
    function ensure(type) {
        if (active.has(type)) return;
        const domType = type === "focus" ? "focusin" : type === "blur" ? "focusout" : type;
        const listener = (e) => {
            let t = e.target;
            while (t && t !== root) {
                const map = handlers.get(t);
                const fn = map && map.get(type);
                if (fn) {
                    try {
                        fn.call(t, e);
                    } catch (err) {
                        _emit("onError", err);
                    }
                    break;
                }
                t = t.parentNode;
            }
        };
        root.addEventListener(domType, listener, passive.has(type) ? { passive: true } : undefined);
        active.set(type, listener);
    }
    return {
        on(type, el, fn) {
            ensure(type);
            let map = handlers.get(el);
            if (!map) {
                map = new Map();
                handlers.set(el, map);
            }
            map.set(type, fn);
            return () => {
                const m = handlers.get(el);
                if (m) m.delete(type);
            };
        },
    };
}

// UPDATED: small helpers to cooperate with Live observer & morph engines
function pauseMO() {
    try {
        G.pauseLiveComponentsObserver?.();
    } catch (_) {}
} // :contentReference[oaicite:22]{index=22}
function resumeMO() {
    try {
        G.resumeLiveComponentsObserver?.();
    } catch (_) {}
} // :contentReference[oaicite:23]{index=23}
function maybeMorph(from, to) {
    const morph = G.rawnodelivedom || G.rawnodelivedomLIS; // prefer full engine, else LIS variant
    if (!morph) return false;
    pauseMO();
    try {
        morph(from, to, { diffClass: true, preserveActiveValue: true });
    } finally {
        // safe attrs/inputs handling
        resumeMO();
    }
    return true;
}

// UPDATED: Function component runtime (non‑blocking, pluggable, auto‑compile)
export function mount(Component, root, props, opts = {}) {
     // ─────────────────────────────────────────────────────────────
    // ADD THIS: allow a selector string for quick demos
    // ─────────────────────────────────────────────────────────────
    if (typeof root === "string" && typeof document !== "undefined") {
        const el = document.querySelector(root);
        if (!el) throw new Error(`[mount] target selector not found: ${root}`);
        root = el;
    }
    if (!root || !(root instanceof Element)) {
        throw new Error("[mount] invalid mount target");
    }
    // ─────────────────────────────────────────────────────────────
    const life = createLifecycle();
    let node = null;
    let unbind = () => {};
    let disposed = false;
    const cfg = {
        autoCompile: opts.autoCompile !== false,
        ctx: opts.ctx || {},
        router: opts.router || null,
        delegate: opts.delegate !== false,
        delegateRoot: opts.delegateRoot || (HAS_DOC ? document : null),
        schedule: Object.assign({ scanMs: 6, mountMs: 8, maxPerSlice: 16 }, opts.schedule || {}),
    };

    function safeRender(p) {
        try {
            _emit("onBeforeMount", { Component, root, props: p });
            const out = Component({ ...p, onMount: life.onMount, onUnmount: life.onUnmount });
            node = out && out.nodeType ? out : document.createTextNode("");
            root.appendChild(node);
            if (cfg.autoCompile) unbind = compileAll(node, cfg.ctx, cfg.router);
            life._runMount();
            _emit("onAfterMount", { node, root, props: p });
        } catch (e) {
            _emit("onError", e);
            life._runError(e);
        }
    }
    safeRender(props || {});

    function patch(next) {
        const from = node;
        const to = next && next.nodeType ? next : document.createTextNode(String(next ?? ""));
        if (from === to) return;
        _emit("onBeforePatch", { from, to });
        let replaced = false;
        try {
            // prefer morph engine if present; else direct replace
            if (!maybeMorph(from, to)) {
                const p = from.parentNode;
                if (p) p.replaceChild(to, from);
            }
            replaced = true;
            node = to;
        } finally {
            /* nothing */
        }
        if (replaced && cfg.autoCompile) {
            try {
                unbind();
            } catch (_) {}
            unbind = compileAll(node, cfg.ctx, cfg.router);
        }
        _emit("onAfterPatch", { node });
    }

    function update(nextProps = props) {
        // Re-render → patch, coalesced with core scheduler
        deferEffects(() => {
            const out = Component({ ...nextProps, onMount: life.onMount, onUnmount: life.onUnmount });
            patch(out);
        });
    }

    return {
        node() {
            return node;
        },
        update,
        unmount() {
            if (disposed) return;
            disposed = true;
            _emit("onBeforeDispose", {
                node,
                root,
                forceRemove: () => {
                    try {
                        if (node && node.parentNode) node.parentNode.removeChild(node);
                    } catch (_) {}
                },
            });
            try {
                unbind();
            } catch (_) {}
            try {
                life._runUnmount();
            } catch (_) {}
            try {
                if (node && node.parentNode) node.parentNode.removeChild(node);
            } catch (_) {}
        },
    };
}

// UPDATED: Non-blocking list mount helper
export async function mountChunked(itemsParent, items, renderItem, opts = {}) {
    const sliceMs = typeof opts.sliceMs === "number" ? opts.sliceMs : 8;
    const maxPer = typeof opts.maxPerSlice === "number" ? opts.maxPerSlice : 16;
    const signal = opts.signal;
    pauseMO();
    try {
        let i = 0;
        while (i < items.length) {
            const start = G.performance && performance.now ? performance.now() : Date.now();
            let done = 0;
            for (; i < items.length && done < maxPer; i++, done++) {
                if (signal && signal.aborted) throw new Error("aborted");
                const n = renderItem(items[i], i);
                if (n) itemsParent.appendChild(n);
                // small cooperative yield if over budget within inner loop
                if ((G.performance && performance.now ? performance.now() : Date.now()) - start >= sliceMs) break;
            }
            if (i < items.length) {
                await new Promise((res) => {
                    if (rIC) rIC(() => res(), { timeout: sliceMs });
                    else rAF(() => res());
                });
            }
        }
    } finally {
        resumeMO();
    }
}

export function mountChunkedSync(itemsParent, items, renderItem) {
    pauseMO();
    try {
        for (let i = 0; i < items.length; i++) {
            const n = renderItem(items[i], i);
            if (n) itemsParent.appendChild(n);
        }
    } finally {
        resumeMO();
    }
}

export function mountChunkedSyncReverse(itemsParent, items, renderItem) {
    pauseMO();
    try {
        for (let i = items.length - 1; i >= 0; i--) {
            const n = renderItem(items[i], i);
            if (n) itemsParent.appendChild(n);
        }
    } finally {
        resumeMO();
    }
}
