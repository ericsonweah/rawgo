
/* eslint-env browser, es2020 */
"use strict";

// resources/assets/js/reactive/libs/utils/index.js
/**
 * DomX: Minimal, chainable, zero-dep DOM ergonomics.
 * Public: $, $$, configureDomxScheduler, extendDomx, __getDomxPrototype, installDXPlugin
 */

// DomX (DX) — minimal, chainable, zero‑dep DOM ergonomics.
// Public: $, $$, configureDomxScheduler, extendDomx, __getDomxPrototype, installDXPlugin

let effect = null;
try {
    // Use your reactivity shim when available (build‑free ESM)
    ({ effect } = await import("../effect-shim.js"));
} catch {
    /* optional; bind* APIs no-op if effect unavailable */
}

import { timeSlice, getHelpersPolicy } from "../helpers.js";

// ─────────────────────────────────────────────────────────────────────────────
// Scheduler policy (shared with rest of stack)
// ─────────────────────────────────────────────────────────────────────────────
let POLICY = { mode: "microtask", sliceMs: 7 };
export function configureDomxScheduler(p = {}) {
    if (p.mode === "microtask" || p.mode === "raf" || p.mode === "idle") POLICY.mode = p.mode;
    if (typeof p.sliceMs === "number" && p.sliceMs > 0) POLICY.sliceMs = p.sliceMs | 0;
}
function yieldOnce(mode = POLICY.mode) {
    if (mode === "raf" && typeof requestAnimationFrame === "function") {
        return new Promise((r) => requestAnimationFrame(() => r()));
    }
    if (mode === "idle" && typeof requestIdleCallback === "function") {
        const t = Math.max(4, Math.min(50, POLICY.sliceMs));
        return new Promise((r) => requestIdleCallback(() => r(), { timeout: t }));
    }
    return Promise.resolve(); // microtask
}

// ─────────────────────────────────────────────────────────────────────────────
// Utils
// ─────────────────────────────────────────────────────────────────────────────
const isObj = (x) => x != null && typeof x === "object";
const asNode = (v, { unsafe = false } = {}) => {
    if (v == null) return document.createTextNode("");
    if (v && v.nodeType != null) return v;
    if (typeof v === "string") {
        if (unsafe === true) {
            const tpl = document.createElement("template");
            tpl.innerHTML = v;
            return tpl.content;
        }
        return document.createTextNode(v);
    }
    if (typeof v === "function") return asNode(v(), { unsafe });
    return document.createTextNode(String(v));
};

// ─────────────────────────────────────────────────────────────────────────────
// DX wrapper (single element handle; always chainable)
// ─────────────────────────────────────────────────────────────────────────────
class DX {
    constructor(el) {
        this.el = el || null;
        this._disposers = [];
        this._updateListeners = new Set();
        this._ev = []; // {type, handler, opts}
    }

    // ---------- Query helpers ----------
    find(sel) {
        const base = this && this.el ? this.el : null;
        const n = base && typeof base.querySelector === "function" ? base.querySelector(sel) : null;
        return new DX(n);
    }
    findAll(sel) {
        const base = this && this.el ? this.el : null;
        const list = base && typeof base.querySelectorAll === "function" ? base.querySelectorAll(sel) : [];
        const out = [];
        for (let i = 0; i < list.length; i++) out.push(new DX(list[i]));
        return out;
    }
    closest(sel) {
        const base = this && this.el ? this.el : null;
        const n = base && typeof base.closest === "function" ? base.closest(sel) : null;
        return new DX(n);
    }
    parent() {
        const base = this && this.el ? this.el : null;
        return new DX(base && base.parentElement ? base.parentElement : null);
    }

    // ---------- Internal plugin bus ----------
    _emitUpdate() {
        this._updateListeners.forEach((fn) => {
            try {
                fn(this);
            } catch {}
        });
    }
    _onUpdate(fn) {
        this._updateListeners.add(fn);
        return () => this._updateListeners.delete(fn);
    }

    // ---------- Events ----------
    on(type, handler, opts) {
        if (!this.el || !this.el.addEventListener) return this;
        this.el.addEventListener(type, handler, opts);
        this._ev.push({ type, handler, opts });
        this._disposers.push(() => {
            try {
                this.el.removeEventListener(type, handler, opts);
            } catch {}
        });
        return this;
    }
    once(type, handler, opts) {
        const wrap = (e) => {
            try {
                handler(e);
            } finally {
                this.off(type, wrap, opts);
            }
        };
        return this.on(type, wrap, opts);
    }
    off(type, handler, opts) {
        if (!this.el || !this.el.removeEventListener) return this;
        try {
            this.el.removeEventListener(type, handler, opts);
        } catch {}
        return this;
    }
    // Delegation (capture for robustness)
    delegate(selector, type, handler, opts) {
        const root = this.el || document;
        const wrap = (e) => {
            let n = e.target;
            while (n && n !== root) {
                if (n.matches && n.matches(selector)) {
                    handler.call(n, e, n);
                    break;
                }
                n = n.parentNode;
            }
        };
        root.addEventListener(type, wrap, Object.assign({ capture: true }, opts));
        this._disposers.push(() => {
            try {
                root.removeEventListener(type, wrap, Object.assign({ capture: true }, opts));
            } catch {}
        });
        return this;
    }
    emit(type, detail, { bubbles = true, composed = true } = {}) {
        if (!this.el || !this.el.dispatchEvent) return this;
        try {
            this.el.dispatchEvent(new CustomEvent(type, { detail, bubbles, composed }));
        } catch {}
        return this;
    }

    // ---------- Content ----------
    text(value) {
        if (this.el) this.el.textContent = value == null ? "" : String(value);
        this._emitUpdate();
        return this;
    }
    html(next, { unsafe = false } = {}) {
        if (!this.el) return this;
        if (next == null) {
            this.el.textContent = ""; // safe default
        } else if (next && next.nodeType != null) {
            this.el.replaceChildren(next);
        } else if (unsafe === true) {
            this.el.innerHTML = String(next);
        } else {
            this.el.textContent = String(next);
        }
        this._emitUpdate();
        return this;
    }
    htmlUnsafe(next) {
        return this.html(next, { unsafe: true });
    }
    append(next, { unsafe = false } = {}) {
        if (!this.el) return this;
        const node = asNode(next, { unsafe });
        try {
            this.el.append(node);
        } catch {
            /* IE11 not targeted */
        }
        this._emitUpdate();
        return this;
    }

    // ---------- Binding ----------
    bindText(getter) {
        if (!this.el || typeof getter !== "function" || typeof effect !== "function") return this;
        const stop = effect(() => {
            const v = getter();
            this.el.textContent = v == null ? "" : String(v);
            this._emitUpdate();
        });
        this._disposers.push(stop);
        return this;
    }
    bindAttr(name, getter) {
        if (!this.el || typeof getter !== "function" || typeof effect !== "function") return this;
        const stop = effect(() => {
            const v = getter();
            if (v == null || v === false) this.el.removeAttribute(name);
            else this.el.setAttribute(name, v === true ? "" : String(v));
            this._emitUpdate();
        });
        this._disposers.push(stop);
        return this;
    }
    bindClass(mapOrGetter) {
        if (!this.el || typeof effect !== "function") return this;
        const get = typeof mapOrGetter === "function" ? mapOrGetter : () => mapOrGetter;
        const stop = effect(() => {
            const v = get() || {};
            if (typeof v === "string") {
                this.el.className = v;
            } else if (Array.isArray(v)) {
                this.el.className = v.filter(Boolean).join(" ");
            } else if (isObj(v)) {
                for (const k in v) this.el.classList.toggle(k, !!v[k]);
            }
            this._emitUpdate();
        });
        this._disposers.push(stop);
        return this;
    }
    bindStyle(mapOrGetter) {
        if (!this.el || typeof effect !== "function") return this;
        const get = typeof mapOrGetter === "function" ? mapOrGetter : () => mapOrGetter;
        const stop = effect(() => {
            const v = get() || {};
            if (isObj(v)) for (const k in v) this.el.style[k] = v[k] == null ? "" : String(v[k]);
            this._emitUpdate();
        });
        this._disposers.push(stop);
        return this;
    }

    // ---------- Attributes / props / styles ----------
    attr(name, value) {
        if (this.el) value == null ? this.el.removeAttribute(name) : this.el.setAttribute(name, String(value));
        return this;
    }
    attrMap(obj) {
        if (!this.el || !isObj(obj)) return this;
        for (const k in obj) this.attr(k, obj[k]);
        return this;
    }
    prop(name, value) {
        if (this.el) {
            try {
                this.el[name] = value;
            } catch {}
        }
        return this;
    }
    data(name, value) {
        if (this.el && this.el.dataset) {
            if (value == null) delete this.el.dataset[name];
            else this.el.dataset[name] = String(value);
        }
        return this;
    }
    style(name, value) {
        if (this.el) this.el.style[name] = value == null ? "" : String(value);
        return this;
    }
    styleMap(obj) {
        if (!this.el || !isObj(obj)) return this;
        for (const k in obj) this.style(k, obj[k]);
        return this;
    }
    addClass(cls) {
        if (this.el) this.el.classList.add(cls);
        return this;
    }
    removeClass(cls) {
        if (this.el) this.el.classList.remove(cls);
        return this;
    }
    toggleClass(cls, on) {
        if (this.el) this.el.classList.toggle(cls, !!on);
        return this;
    }

    // Value helper for inputs/textareas
    value(v) {
        if (!this.el) return undefined;
        if (arguments.length === 0) return this.el.value;
        try {
            this.el.value = v == null ? "" : v;
        } catch {}
        this._emitUpdate();
        return this;
    }

    // ---------- Lifecycle ----------
    dispose() {
        // remove listeners/effects registered through this handle
        const ds = this._disposers.splice(0);
        for (let i = 0; i < ds.length; i++) {
            try {
                ds[i]();
            } catch {}
        }
        // also best-effort remove explicit .on() added listeners
        for (let i = 0; i < this._ev.length; i++) {
            const { type, handler, opts } = this._ev[i];
            try {
                this.el && this.el.removeEventListener && this.el.removeEventListener(type, handler, opts);
            } catch {}
        }
        this._ev.length = 0;
    }
    destroy() {
        return this.dispose();
    }
}

// ─────────────────────────────────────────────────────────────────────────────
// Selectors
// ─────────────────────────────────────────────────────────────────────────────
export function $(selOrEl) {
    if (typeof document === "undefined") return new DX(null);
    if (typeof selOrEl === "string") return new DX(document.querySelector(selOrEl));
    if (selOrEl && selOrEl.nodeType != null) return new DX(selOrEl);
    if (selOrEl === document) return new DX(document);
    return new DX(null);
}
/** Multi-select helper: returns an array of DX handles (ergonomic & zero-cost). */
export function $$(selOrRoot, sel) {
    if (typeof document === "undefined") return [];
    const root = typeof sel === "string" ? (typeof selOrRoot === "string" ? document.querySelector(selOrRoot) : selOrRoot) : document;
    const query = typeof sel === "string" ? sel : selOrRoot;
    if (!root || !root.querySelectorAll) return [];
    const list = root.querySelectorAll(query);
    const out = [];
    for (let i = 0; i < list.length; i++) out.push(new DX(list[i]));
    return out;
}

// ─────────────────────────────────────────────────────────────────────────────
// Plugin system
// ─────────────────────────────────────────────────────────────────────────────
export function extendDomx(installFn) {
    if (typeof installFn === "function") installFn(DX.prototype, { POLICY, yieldOnce });
}
export function __getDomxPrototype() {
    return DX.prototype;
}
export function installDXPlugin(extend) {
    const G = typeof globalThis !== "undefined" ? globalThis : window;
    G.__DX__ = G.__DX__ || { proto: null, wait: [] };
    const P = G.__DX__.proto || (G.DX && G.DX.prototype);
    if (P) extend(P, { POLICY, yieldOnce });
    else G.__DX__.wait.push((proto) => extend(proto, { POLICY, yieldOnce })); // run as soon as DX is ready
}


DX.prototype.model = function model(sig) {
    return this.each((el) => {
        if (!el) return;
        const isChk = el.type === "checkbox";
        const isRadio = el.type === "radio";
        const domToSig = () => {
            if (isChk) sig.set(!!el.checked);
            else if (isRadio) {
                if (el.checked) sig.set(String(el.value));
            } else sig.set(el.value);
        };
        el.addEventListener("input", domToSig, { passive: true });
        el.addEventListener("change", domToSig, { passive: true });
        keepCleanup(el, () => {
            try {
                el.removeEventListener("input", domToSig);
                el.removeEventListener("change", domToSig);
            } catch {}
        });

        const stop = effect(() => {
            const v = sig();
            if (isChk) el.checked = !!v;
            else if (isRadio) el.checked = String(v) === String(el.value);
            else el.value = v == null ? "" : String(v);
        });
        keepCleanup(el, stop);
    });
};



DX.prototype.bindKeyed = function (getter, keyOf, render, update) {
    return this.bindList(getter, { keyOf, render, update });
};

DX.prototype.flash = function (ms = 650) {
    return this.each((el) => {
        el.classList.add("flash");
        queueMicrotask(() => el.classList.add("flash-done"));
        setTimeout(() => el.classList.remove("flash", "flash-done"), ms);
    });
};
// usage after query: $(li).flash();

DX.prototype.onEnter = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "Enter") cb(e);
    });
};
// usage: $('#q').onEnter(addOrFocus);

DX.prototype.onEscape = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "Escape") cb(e);
    });
};

DX.prototype.onTab = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "Tab") cb(e);
    });
};

DX.prototype.onSpace = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === " ") cb(e);
    });
};

DX.prototype.onLeft = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "ArrowLeft") cb(e);
    });
};

DX.prototype.onRight = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "ArrowRight") cb(e);
    });
};

DX.prototype.onUp = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "ArrowUp") cb(e);
    });
};

DX.prototype.onDown = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "ArrowDown") cb(e);
    });
};

DX.prototype.onBackspace = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "Backspace") cb(e);
    });
};

DX.prototype.onDelete = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "Delete") cb(e);
    });
};

DX.prototype.onHome = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "Home") cb(e);
    });
};

DX.prototype.onEnd = function (cb) {
    return this.on("keydown", (e) => {
        if (e.key === "End") cb(e);
    });
};

DX.prototype.onCtrl = function (cb) {
    return this.on("keydown", (e) => {
        if (e.ctrlKey) cb(e);
    });
};

DX.prototype.onShift = function (cb) {
    return this.on("keydown", (e) => {
        if (e.shiftKey) cb(e);
    });
};

DX.prototype.onMeta = function (cb) {
    return this.on("keydown", (e) => {
        if (e.metaKey) cb(e);
    });
};

DX.prototype.onContextMenu = function (cb) {
    return this.on("contextmenu", cb);
};



// ─────────────────────────────────────────────────────────────────────────────
// Single, idempotent plugin bridge (publish prototype + drain queued installers)
// ─────────────────────────────────────────────────────────────────────────────
(function publishDXBridgeOnce() {
    const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
    G.__DX__ = G.__DX__ || { proto: null, wait: [] };
    if (!G.__DX__.proto && typeof DX !== "undefined" && DX && DX.prototype) {
        G.__DX__.proto = DX.prototype;
        // Drain any installers queued before DX was loaded
        const queued = Array.isArray(G.__DX__.wait) ? G.__DX__.wait.splice(0) : [];
        for (let i = 0; i < queued.length; i++) {
            try {
                queued[i](DX.prototype);
            } catch {}
        }
    }
    // Back‑compat alias for any legacy plugin that still checks __DOMX__
    G.__DOMX__ = G.__DOMX__ || G.__DX__;
})();

// Optional export: expose prototype for power users/plugins via global bridge too
if (typeof globalThis !== "undefined") {
    globalThis.__DX__ = globalThis.__DX__ || { proto: DX.prototype, wait: [] };
    if (!globalThis.__DX__.proto) globalThis.__DX__.proto = DX.prototype;
}


//export { DX }; // ✅ make DX publicly visible if needed elsewhere
// export { default as $, DomX, configureDomxScheduler } from './domx.js';
// export * from './plugins/forms.js';
// export * from './plugins/animate.js';
// export * from './plugins/router-link.js';
// export * from './plugins/sanitize.js';
// export * from './plugins/instrument.js';
// export * from './plugins/transitions.js';
