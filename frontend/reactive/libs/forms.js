
/* eslint-env browser */
/**
 * DomX Forms plugin
 * - Adds:  $(form).watchForm(cb, { debounceMs=0, immediate=true, preventSubmit=false })
 *          $(form).serialize({ coerce=false, trim=false, nullIfEmpty=false })
 * - Safe to call multiple times (idempotent).
 */

"use strict";

// resources/assets/js/reactive/libs/forms.js
// at top of forms plugin file:
import { effect } from "./effect-shim.js";
import { timeSlice } from "./helpers.js";

const G = typeof globalThis !== "undefined" ? globalThis : window;

function getProto() {
    // Prefer explicit proto published by DomX core
    const g = typeof globalThis !== "undefined" ? globalThis : window;
    const p = g && g.__DOMX__ && g.__DOMX__.proto;
    return p || null;
}

// Small helpers ---------------------------------------------------------------
function toArray(x) {
    return Array.isArray(x) ? x : x == null ? [] : [x];
}

function coerceValue(v) {
    // number?
    if (/^-?\d+(?:\.\d+)?$/.test(v)) {
        const n = Number(v);
        if (Number.isFinite(n)) return n;
    }
    // boolean words
    const low = v.toLowerCase();
    if (low === "true") return true;
    if (low === "false") return false;
    return v;
}

function collect(obj, name, val) {
    if (Object.prototype.hasOwnProperty.call(obj, name)) {
        const prev = obj[name];
        obj[name] = Array.isArray(prev) ? prev.concat([val]) : [prev, val];
    } else {
        obj[name] = val;
    }
}

function resolveForm(rootEl) {
    if (!rootEl) return null;
    if (rootEl instanceof HTMLFormElement) return rootEl;
    if (typeof rootEl.closest === "function") return rootEl.closest("form");
    return null;
}

// --- add near top (internal helper) ---
function getRootEl(ctx) {
    if (!ctx) return null;

    // DomX collection (preferred): .el points to the first node (after the patch above)
    if (ctx.el && ctx.el.nodeType != null) return ctx.el;

    // Fallbacks to support older shapes:
    if (ctx._ && ctx._[0] && ctx._[0].nodeType != null) return ctx._[0];
    if (typeof ctx.get === "function") {
        try {
            const n = ctx.get(0);
            if (n && n.nodeType != null) return n;
        } catch {}
    }

    // Already a DOM node?
    if (ctx.nodeType != null) return ctx;

    // Selector string (best effort)
    if (typeof ctx === "string" && typeof document !== "undefined") {
        try {
            return document.querySelector(ctx);
        } catch {}
    }

    return null;
}

// The plugin ------------------------------------------------------------------

// ESM module
// Public installer (idempotent + load-order tolerant)
export function installForms() {
    // If DX is already live, patch immediately; else queue our extender
    if (G.__DX__ && (G.__DX__.proto || G.__DX__.wait)) {
        if (G.__DX__.proto) extend(G.__DX__.proto);
        else if (Array.isArray(G.__DX__.wait)) G.__DX__.wait.push(extend);
        return;
    }
    // Fallbacks for dev/local demos (best effort)
    const P = (G.DX && G.DX.prototype) || (G.__DOMX__ && G.__DOMX__.proto) || null;
    if (P) {
        extend(P);
    } else {
        // DX not loaded yet — create the bridge and queue our extender
        G.__DX__ = { proto: null, wait: [extend] };
    }
}

// Tiny helper (same module)

// Tiny helper used by watchForm/serialize
function serializeForm(form, { coerce = false } = {}) {
    if (!form || !form.elements) return {};
    const out = {};
    for (const el of form.elements) {
        if (!el.name || el.disabled) continue;
        const name = el.name;
        const type = (el.type || "").toLowerCase();
        const isBox = type === "checkbox" || type === "radio";

        let v;
        if (isBox) {
            if (type === "checkbox") {
                if (!out[name]) out[name] = [];
                if (el.checked) out[name].push(el.value === "on" ? true : el.value);
                continue;
            }
            if (type === "radio") {
                if (!el.checked) continue;
                v = el.value;
            }
        } else if (el.tagName === "SELECT" && el.multiple) {
            v = Array.from(el.selectedOptions).map((o) => o.value);
        } else {
            v = el.value;
        }

        out[name] = v;
    }
    if (coerce) {
        for (const k in out) {
            const v = out[k];
            const coerceOne = (x) => (x === "true" ? true : x === "false" ? false : x === "" ? "" : /^[+-]?\d+(\.\d+)?$/.test(x) ? Number(x) : x);
            out[k] = Array.isArray(v) ? v.map(coerceOne) : typeof v === "string" ? coerceOne(v) : v;
        }
    }
    return out;
}

// The extender that mutates DX.prototype exactly once
function extend(P) {
    if (!P || P.__formsInstalled === true) return;
    Object.defineProperty(P, "__formsInstalled", { value: true });

    // inside extend(P):
    if (typeof P.model !== "function") {
        Object.defineProperty(P, "model", {
            value: function model(sig, { trim = false } = {}) {
                const el = getRootEl(this);
                if (!el) return () => {};
                const tag = (el.tagName || "").toLowerCase();
                const type = (el.type || "").toLowerCase();

                const read = () => {
                    if (tag === "input" && type === "checkbox") return !!el.checked;
                    if (tag === "input" && type === "radio") return el.checked ? el.value : sig();
                    if (tag === "select" && el.multiple) return Array.from(el.selectedOptions).map((o) => o.value);
                    const v = el.value == null ? "" : String(el.value);
                    return trim ? v.trim() : v;
                };
                const write = (v) => {
                    if (tag === "input" && type === "checkbox") el.checked = !!v;
                    else if (tag === "input" && type === "radio") el.checked = String(v) === String(el.value);
                    else if (tag === "select" && el.multiple) {
                        const set = new Set(Array.isArray(v) ? v.map(String) : [String(v)]);
                        for (const o of el.options) o.selected = set.has(o.value);
                    } else {
                        el.value = v == null ? "" : String(v);
                    }
                };

                // DOM → signal
                const on = () => {
                    try {
                        sig.set(read());
                    } catch {}
                };
                el.addEventListener("input", on, { passive: true });
                el.addEventListener("change", on, { passive: true });

                // signal → DOM
                const stop = effect(() => write(sig()));

                // disposer
                return () => {
                    try {
                        el.removeEventListener("input", on);
                        el.removeEventListener("change", on);
                        stop();
                    } catch {}
                };
            },
            writable: false,
        });
    }

    if (typeof P.watchForm !== "function") {
        Object.defineProperty(P, "watchForm", {
            configurable: true,
            value: function watchForm(cb, { debounceMs = 0, coerce = false } = {}) {
                const root = getRootEl(this);
                if (!root || !root.addEventListener) return () => {};

                // If bound on a descendant, climb to the owning <form>; otherwise keep root
                const el = root.closest ? root.closest("form") || root : root;

                let to = 0;
                const emit = () => {
                    try {
                        cb(serializeForm(el, { coerce }));
                    } catch {}
                };
                const on = () => (debounceMs > 0 ? (clearTimeout(to), (to = setTimeout(emit, debounceMs))) : emit());

                el.addEventListener("input", on, { passive: true });
                el.addEventListener("change", on, { passive: true });

                // fire once initially so the UI has values immediately
                emit();

                // disposer
                return () => {
                    try {
                        el.removeEventListener("input", on);
                        el.removeEventListener("change", on);
                        if (to) clearTimeout(to);
                    } catch {}
                };
            },
        });
    }

    if (typeof P.serialize !== "function") {
        Object.defineProperty(P, "serialize", {
            configurable: true,
            value: function serialize(opts = {}) {
                const root = getRootEl(this);
                if (!root) return {};
                const el = root.closest ? root.closest("form") || root : root;
                return serializeForm(el, opts);
            },
        });
    }
}
