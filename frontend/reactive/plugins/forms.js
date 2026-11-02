
/* eslint-env browser */
/**
 * DomX Forms plugin
 * - Adds:  $(form).watchForm(cb, { debounceMs=0, immediate=true, preventSubmit=false })
 *          $(form).serialize({ coerce=false, trim=false, nullIfEmpty=false })
 * - Safe to call multiple times (idempotent).
 */

'use strict';

// resources/assets/js/reactive/plugins/forms.js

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


 // Resolve a DX/DomX handle (or raw element) to a concrete Element
 function getRootEl(h) {
   if (!h) return null;
   if (h.nodeType != null) return h;                  // raw Element
   if (h.el && h.el.nodeType != null) return h.el;    // old single-element DX
   if (typeof h.get === 'function') return h.get(0);  // DomX collection
   if (Array.isArray(h._) && h._[0]?.nodeType != null) return h._[0]; // DomX internal
   if (h[0] && h[0].nodeType != null) return h[0];    // array-like fallback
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

    if (typeof P.watchForm !== "function") {
        Object.defineProperty(P, "watchForm", {
            value: function watchForm(cb, { debounceMs = 0, coerce = false } = {}) {
                // const el = this.el || this[0] || this;
                // if (!el || !el.addEventListener) return () => {};
                       const root = getRootEl(this);
       const el = resolveForm(root) || root;
       if (!el || !el.addEventListener) return () => {};
                let to = 0;
                const emit = () => {
                    try {
                        cb(serializeForm(el, { coerce }));
                    } catch {}
                };
                const on = () => (debounceMs > 0 ? (clearTimeout(to), (to = setTimeout(emit, debounceMs))) : emit());
                el.addEventListener("input", on, { passive: true });
                el.addEventListener("change", on, { passive: true });
                // fire once initially
                emit();
                return () => {
                    try {
                        el.removeEventListener("input", on);
                        el.removeEventListener("change", on);
                    } catch {}
                };
            },
            writable: false,
        });
    }

    if (typeof P.serialize !== "function") {
        Object.defineProperty(P, "serialize", {
            value: function serialize(opts) {
                // const el = this.el || this[0] || this;
                // return serializeForm(el, opts || {});
                       const root = getRootEl(this);
       const el = resolveForm(root) || root;
       return serializeForm(el, opts || {});
            },
            writable: false,
        });
    }
}
