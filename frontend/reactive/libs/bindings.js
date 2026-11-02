
"use strict";

// resources/assets/js/reactive/libs/bindings.js

/**
 * /bindings.js
 * Unified, non‑blocking bindings for RawNode Reactive — build‑free, zero‑deps.
 *
 * Exports (ESM):
 *   - bind(el, key, source, opts?)              // unified binder (overloaded: legacy 1‑arg → Text node)
 *   - classMap(el, mapOrGetter, opts?)
 *   - styleMap(el, mapOrGetter, opts?)
 *   - text(el, src, opts?)
 *   - attr(el, name, src, opts?)
 *   - prop(el, name, src, opts?)
 *   - dataset(el, mapOrGetter, opts?)
 *   - aria(el, mapOrGetter, opts?)
 *   - registerBinder(matcher, binderFn)         // per‑bindings.js registry (returns disposer)
 *   - setBindingScheduler({ mode, sliceMs, defaultPriority })
 *   - useBindingsPlugin(plugin)                 // { onBindCreate,onBindUpdate,onBindError,onIdle }
 *   - postMeasure(fn)                           // run after next rAF tick
 *
 * Integration notes:
 *   • Scheduling co‑operates with the directives layer (microtask/RAF/idle policy) and
 *     mirrors the non‑blocking micro‑queue used by r-on/r-bind. :contentReference[oaicite:0]{index=0} :contentReference[oaicite:1]{index=1}
 *   • Effects use the upgraded effect shim and defer/flush strategy used elsewhere
 *     (batch() + deferEffects())—keeps waves coalesced during morphs/SSR hydration. :contentReference[oaicite:2]{index=2}
 *   • Caret/focus preservation and “value‑like” semantics match the live DOM/morph paths. :contentReference[oaicite:3]{index=3}
 *
 * Perf notes:
 *   - Flush is time‑sliced (default ~7ms) and lane‑aware (high→normal→low). Heavy class/style churn
 *     is chunked; we never schedule long tasks > ~10ms by design.
 */

import { effect as rxEffect, batch, deferEffects, untrack } from "./effect-shim.js"; // scheduler + plugins + batch/defer. :contentReference[oaicite:4]{index=4}
import { getDirectiveSchedulerPolicy } from "./directives.js"; // share policy knobs (mode/budget). :contentReference[oaicite:5]{index=5}

/*──────────────────────────────────────────────────────────────────────────────
  Small environment shims (no globals leaked)
──────────────────────────────────────────────────────────────────────────────*/
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_RIC = typeof G.requestIdleCallback === "function";
const HAS_RAF = typeof G.requestAnimationFrame === "function";
const qMicro =
    typeof queueMicrotask === "function"
        ? queueMicrotask
        : (fn) =>
              Promise.resolve()
                  .then(fn)
                  .catch(() => {});
const rAF = HAS_RAF ? G.requestAnimationFrame.bind(G) : (fn) => setTimeout(fn, 0);
const rIC = HAS_RIC ? G.requestIdleCallback.bind(G) : null;
const now = G.performance && typeof performance.now === "function" ? () => performance.now() : () => Date.now();

/*──────────────────────────────────────────────────────────────────────────────
  UPDATED: Plugin hooks (bindings‑local) — never throw
──────────────────────────────────────────────────────────────────────────────*/
const PLUGINS = new Set();
/**
 * @param {{onBindCreate?,onBindUpdate?,onBindError?,onIdle?}} plugin
 * @returns {() => void} disposer
 */
export function useBindingsPlugin(plugin) {
    if (!plugin || typeof plugin !== "object") return () => {};
    PLUGINS.add(plugin);
    return () => PLUGINS.delete(plugin);
}
function _plugCall(h, payload) {
    PLUGINS.forEach((p) => {
        try {
            typeof p[h] === "function" && p[h](payload);
        } catch {
            /* swallow */
        }
    });
}

/*──────────────────────────────────────────────────────────────────────────────
  UPDATED: Cooperative scheduler for bindings (lanes + time slicing)
  - Honors directives policy ('microtask' | 'raf' | 'idle') and budget
  - Lanes: high (0) → normal (1) → low (2)
──────────────────────────────────────────────────────────────────────────────*/
const L_HIGH = 0,
    L_NORMAL = 1,
    L_LOW = 2;
const Q = [[], [], []]; // FIFO per lane
let scheduled = false;

let SCHED = (function initSchedDefaults() {
    const pol = getDirectiveSchedulerPolicy(); // mirror directive policy. :contentReference[oaicite:6]{index=6}
    return {
        mode: (pol && pol.mode) || "microtask",
        sliceMs: (pol && pol.budgetMs) | 0 || 7,
        defaultPriority: "normal",
    };
})();

/** Allow callers/devtools to steer scheduling mode and budget. */
export function setBindingScheduler(p = {}) {
    SCHED.mode = p.mode === "raf" || (p.mode === "idle" && HAS_RIC) ? p.mode : p.mode === "microtask" ? "microtask" : SCHED.mode;
    if (typeof p.sliceMs === "number" && p.sliceMs > 0) SCHED.sliceMs = p.sliceMs | 0;
    if (p.defaultPriority === "high" || p.defaultPriority === "normal" || p.defaultPriority === "low") {
        SCHED.defaultPriority = p.defaultPriority;
    }
}

/** Schedule one unit of DOM work with a lane hint. */
function schedule(fn, lane /* 0|1|2 */) {
    const L = lane == null ? laneFromStr(SCHED.defaultPriority) : lane;
    Q[L].push(fn);
    if (scheduled === false) {
        scheduled = true;
        tick();
    }
}
function tick() {
    if (SCHED.mode === "raf") rAF(runSlice);
    else if (SCHED.mode === "idle" && rIC) rIC(runSlice, { timeout: Math.max(8, SCHED.sliceMs) });
    else qMicro(runSlice);
}
function drainLane(L, endAt) {
    const q = Q[L];
    while (q.length) {
        const fn = q.shift();
        try {
            fn();
        } catch {}
        if (now() >= endAt) break;
    }
}
function runSlice(deadline) {
    const budget = typeof deadline === "object" && typeof deadline.timeRemaining === "function" ? Math.max(1, deadline.timeRemaining()) : SCHED.sliceMs;
    const endAt = now() + budget;

    // DOM writes should be grouped; defer effect flush until after this wave
    deferEffects(() => {
        drainLane(L_HIGH, endAt);
        if (now() < endAt) drainLane(L_NORMAL, endAt);
        if (now() < endAt) drainLane(L_LOW, endAt);
    });

    if (Q[L_HIGH].length || Q[L_NORMAL].length || Q[L_LOW].length) {
        tick(); // more work pending — schedule next slice
    } else {
        scheduled = false;
        _plugCall("onIdle", { ts: Date.now() }); // advisory; tools overlay can listen
    }
}
function laneFromStr(p) {
    return p === "high" ? L_HIGH : p === "low" ? L_LOW : L_NORMAL;
}
export function postMeasure(fn) {
    rAF(() => {
        try {
            fn();
        } catch {}
    });
}

/*──────────────────────────────────────────────────────────────────────────────
  Utilities
──────────────────────────────────────────────────────────────────────────────*/
const KEBAB_RX = /[A-Z]/g;
const toKebab = (s) => String(s || "").replace(KEBAB_RX, (m) => "-" + m.toLowerCase());
function toGetter(src) {
    return typeof src === "function" ? src : () => src;
}
function same(a, b) {
    return a === b || (a == null && b == null);
}
function asString(v) {
    return v == null ? "" : String(v);
}
function isElement(n) {
    return !!(n && n.nodeType === 1);
}
function isTextishInput(el) {
    if (!el || el.nodeName !== "INPUT") return el && el.nodeName === "TEXTAREA";
    const t = String(el.type || "").toLowerCase();
    return t !== "checkbox" && t !== "radio" && t !== "file";
}
/** Carefully set input/textarea value; preserve caret when user is typing. */
function setInputValueSafely(el, next) {
    const active = typeof document !== "undefined" && document.activeElement === el;
    const str = asString(next);
    if (el.value !== str) {
        let sel = null;
        if (active === true && el.selectionStart != null) {
            try {
                sel = { s: el.selectionStart, e: el.selectionEnd, d: el.selectionDirection };
            } catch {}
        }
        el.value = str; // keep text node reflection if any aligned (mirrors live‑DOM handlers). :contentReference[oaicite:7]{index=7}
        if (sel) {
            try {
                el.setSelectionRange(sel.s, sel.e, sel.d || "none");
            } catch {}
        }
    }
}
function nsForAttr(name) {
    // minimal SVG/XLink support — add as needed
    if (name && name.indexOf(":") !== -1) {
        const [ns, local] = name.split(":");
        if (ns === "xlink") return ["http://www.w3.org/1999/xlink", local];
        if (ns === "xml") return ["http://www.w3.org/XML/1998/namespace", local];
    }
    return [null, name];
}

/*──────────────────────────────────────────────────────────────────────────────
  Local binder registry (bindings.js only) — last registered wins
  matcher: string | RegExp | (key) => boolean
  binderFn(el, key, get, opts) → disposer()
──────────────────────────────────────────────────────────────────────────────*/
const LOCAL_BINDERS = [];
export function registerBinder(matcher, binderFn) {
    const rec = { m: matcher, fn: binderFn };
    LOCAL_BINDERS.push(rec);
    return () => {
        const i = LOCAL_BINDERS.indexOf(rec);
        if (i >= 0) LOCAL_BINDERS.splice(i, 1);
    };
}
function findLocalBinder(key) {
    for (let i = LOCAL_BINDERS.length - 1; i >= 0; i--) {
        const m = LOCAL_BINDERS[i].m;
        const ok = typeof m === "string" ? m === key : m instanceof RegExp ? m.test(key) : typeof m === "function" ? !!m(key) : false;
        if (ok) return LOCAL_BINDERS[i].fn;
    }
    return null;
}

/*──────────────────────────────────────────────────────────────────────────────
  Core apply helper (shared by built‑ins)
──────────────────────────────────────────────────────────────────────────────*/
/**
 * @param {Element} el
 * @param {string} logicalKey
 * @param {() => any} get
 * @param {{priority?:'high'|'normal'|'low'}} [opts]
 * @param {(el:any,next:any,prev:any)=>void} apply
 * @returns {() => void}
 */
function mountReactive(el, logicalKey, get, opts, apply) {
    _plugCall("onBindCreate", { el, key: logicalKey });
    let prev = undefined;
    const lane = laneFromStr((opts && opts.priority) || SCHED.defaultPriority);

    const stop = rxEffect(() => {
        const t0 = now();
        const next = get();
        schedule(() => {
            try {
                if (!isElement(el)) return;
                apply(el, next, prev);
                const dt = now() - t0;
                _plugCall("onBindUpdate", { el, key: logicalKey, next, prev, durationMs: dt });
                prev = next;
            } catch (err) {
                _plugCall("onBindError", err || new Error("bind apply error"), { el, key: logicalKey });
            }
        }, lane);
    });

    return () => {
        try {
            stop();
        } catch {}
    };
}

/*──────────────────────────────────────────────────────────────────────────────
  UPDATED: Unified API — bind(el, key, source, opts?)
  (Overloaded: legacy bind(sig) → Text node)
──────────────────────────────────────────────────────────────────────────────*/
/**
 * Overload A (legacy): bind(sig) → Text node that tracks a signal/getter.
 * Overload B: bind(el, key, source, opts?) → disposer.
 */
export function bind(a, b, c, d) {
    // Legacy one‑arg form: bind(() => ...) → Text node
    if (arguments.length === 1 && typeof a === "function") {
        const n = document.createTextNode("");
        rxEffect(() => {
            n.nodeValue = asString(a());
        });
        return n;
    }
    // New form: bind(el,key,source,opts?)
    const el = a,
        key = String(b || "textContent");
    const get = toGetter(c);
    const opts = d || {};

    const local = findLocalBinder(key);
    if (local) return local(el, key, get, opts);

    // Routing shorthands
    if (key === "text" || key === "textContent") return text(el, get, opts);
    if (key === "class" || key === "className") return classMap(el, get, opts);
    if (key === "style") return styleMap(el, get, opts);

    if (key.startsWith("attr:")) return attr(el, key.slice(5), get, opts);
    if (key.startsWith("prop:")) return prop(el, key.slice(5), get, opts);

    if (key.startsWith("dataset."))
        return mountReactive(el, key, get, opts, (el2, v) => {
            const k = key.slice(8);
            if (v == null) delete el2.dataset[k];
            else el2.dataset[k] = String(v);
        });

    if (key.startsWith("aria.") || key.startsWith("aria-")) {
        const name = key.startsWith("aria.") ? "aria-" + toKebab(key.slice(5)) : key;
        return attr(el, name, get, opts);
    }

    // Default: prefer property if it exists, else attribute (escaped)
    return mountReactive(el, key, get, opts, (el2, v) => {
        if (key in el2) {
            try {
                el2[key] = v;
            } catch {
                if (v == null || v === false) el2.removeAttribute(key);
                else el2.setAttribute(key, String(v === true ? "" : v));
            }
        } else {
            if (v == null || v === false) el2.removeAttribute(key);
            else el2.setAttribute(key, String(v === true ? "" : v));
        }
    });
}

/*──────────────────────────────────────────────────────────────────────────────
  Shorthands & built‑ins
──────────────────────────────────────────────────────────────────────────────*/
/** Text binding */
export function text(el, src, opts) {
    const get = toGetter(src);
    return mountReactive(el, "textContent", get, Object.assign({ priority: "high" }, opts), (node, v) => {
        node.textContent = v == null ? "" : String(v);
    });
}

/** Property binding (value/checked/disabled/select[multiple]) with caret safety. */
export function prop(el, name, src, opts) {
    const key = "prop:" + name;
    const get = toGetter(src);
    return mountReactive(el, key, get, opts, (node, v) => {
        if (name === "checked" || name === "disabled") {
            const flag = !!v;
            node[name] = flag;
            if (flag === true) node.setAttribute(name, "");
            else node.removeAttribute(name);
            return;
        }
        if (name === "value") {
            if (isTextishInput(node)) setInputValueSafely(node, v);
            else node.value = asString(v);
            return;
        }
        // <select multiple> ← array of values
        if (name === "value" && node instanceof HTMLSelectElement && node.multiple === true && Array.isArray(v)) {
            const set = new Set(v.map((x) => String(x)));
            for (let i = 0; i < node.options.length; i++) node.options[i].selected = set.has(String(node.options[i].value));
            return;
        }
        node[name] = v;
    });
}

/** Attribute binding — boolean/nullish remove semantics; SVG/XLink safe. */
export function attr(el, name, src, opts) {
    const key = "attr:" + name;
    const get = toGetter(src);
    return mountReactive(el, key, get, opts, (node, v) => {
        const [ns, local] = nsForAttr(name);
        if (v == null || v === false) {
            if (ns) node.removeAttributeNS(ns, local);
            else node.removeAttribute(local);
        } else {
            const val = v === true && !name.startsWith("aria-") ? "" : String(v); // ARIA wants "true"/"false"
            if (ns) node.setAttributeNS(ns, local, val);
            else node.setAttribute(local, val);
        }
    });
}

/** Class map — diffed & chunked (array | Set | string | {name:boolean}). */
export function classMap(el, mapOrGetter, opts) {
    const get = toGetter(mapOrGetter);
    let prev = new Set();
    function toSet(v) {
        if (v == null || v === "") return new Set();
        if (typeof v === "string") return new Set(v.trim().split(/\s+/));
        if (Array.isArray(v) || (typeof Set !== "undefined" && v instanceof Set)) return new Set(v);
        if (typeof v === "object") {
            const s = new Set();
            for (const k in v) if (v[k]) s.add(k);
            return s;
        }
        return new Set([String(v)]);
    }
    return mountReactive(el, "class", get, Object.assign({ priority: "low" }, opts), (node, nextLike) => {
        const next = toSet(nextLike);
        // Chunk removals then adds (avoid long loops)
        const slice = Math.max(32, SCHED.sliceMs * 4);
        const rem = [];
        prev.forEach((c) => {
            if (!next.has(c)) rem.push(c);
        });
        const add = [];
        next.forEach((c) => {
            if (!prev.has(c)) add.push(c);
        });

        let i = 0;
        function stepRem() {
            const end = Math.min(i + slice, rem.length);
            for (; i < end; i++) node.classList.remove(rem[i]);
            if (i < rem.length) return schedule(stepRem, L_LOW);
            i = 0;
            stepAdd();
        }
        function stepAdd() {
            const end = Math.min(i + slice, add.length);
            for (; i < end; i++) node.classList.add(add[i]);
            if (i < add.length) return schedule(stepAdd, L_LOW);
            prev = next;
        }
        schedule(stepRem, L_LOW);
    });
}

/** Style map — diffed per property; values null/undefined remove property. */
export function styleMap(el, mapOrGetter, opts) {
    const get = toGetter(mapOrGetter);
    let prev = Object.create(null);
    return mountReactive(el, "style", get, Object.assign({ priority: "low" }, opts), (node, v) => {
        if (v == null) {
            for (const k in prev) node.style.removeProperty(k);
            prev = Object.create(null);
            return;
        }
        if (typeof v === "string") {
            node.style.cssText = v;
            prev = Object.create(null);
            return;
        }
        const next = v || {};
        for (const k in next) {
            const nv = next[k];
            if (prev[k] !== nv) {
                if (nv == null || nv === "") node.style.removeProperty(k);
                else node.style.setProperty(k, String(nv));
            }
        }
        for (const k in prev) {
            if (!(k in next)) node.style.removeProperty(k);
        }
        prev = { ...next };
    });
}

/** Dataset mapping — diff keys; nullish removes. */
export function dataset(el, mapOrGetter, opts) {
    const get = toGetter(mapOrGetter);
    let prev = Object.create(null);
    return mountReactive(el, "dataset", get, opts, (node, next) => {
        const v = next || {};
        for (const k in v) {
            const nv = v[k];
            if (prev[k] !== nv) {
                if (nv == null) delete node.dataset[k];
                else node.dataset[k] = String(nv);
            }
        }
        for (const k in prev) if (!(k in v)) delete node.dataset[k];
        prev = { ...v };
    });
}

/** ARIA helpers — boolean normalization; nullish removes. */
export function aria(el, mapOrGetter, opts) {
    const get = toGetter(mapOrGetter);
    let prev = Object.create(null);
    return mountReactive(el, "aria", get, opts, (node, next) => {
        const v = next || {};
        for (const k in v) {
            const name = "aria-" + toKebab(k);
            let nv = v[k];
            if (typeof nv === "boolean") nv = nv ? "true" : "false";
            if (prev[k] !== nv) {
                if (nv == null) node.removeAttribute(name);
                else node.setAttribute(name, String(nv));
            }
        }
        for (const k in prev) if (!(k in v)) node.removeAttribute("aria-" + toKebab(k));
        prev = { ...v };
    });
}

/*──────────────────────────────────────────────────────────────────────────────
  Built‑in binder overrides (register into local registry)
  - Upgrade 'prop:value' to handle <select multiple> arrays etc.
──────────────────────────────────────────────────────────────────────────────*/
registerBinder(/^prop:(value|checked|disabled)$/, (el, key, get, opts) => {
    const name = key.split(":")[1];
    return prop(el, name, get, opts);
});
registerBinder("text", (el, _k, get, opts) => text(el, get, opts));
registerBinder("textContent", (el, _k, get, opts) => text(el, get, opts));
registerBinder("class", (el, _k, get, opts) => classMap(el, get, opts));
registerBinder("style", (el, _k, get, opts) => styleMap(el, get, opts));

/*──────────────────────────────────────────────────────────────────────────────
  IIFE/UMD exposure for <script> usage (no build chain)
──────────────────────────────────────────────────────────────────────────────*/
(function (root) {
    if (!root) return;
    const ns = "rawnodeReactiveBindings";
    if (root[ns]) return; // idempotent
    try {
        root[ns] = {
            bind,
            classMap,
            styleMap,
            text,
            attr,
            prop,
            dataset,
            aria,
            registerBinder,
            setBindingScheduler,
            useBindingsPlugin,
            postMeasure,
        };
    } catch {}
})(typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : this);

/*──────────────────────────────────────────────────────────────────────────────
  References:
  - r-on/r-bind micro‑queue & non‑blocking design (mirrored policy). :contentReference[oaicite:8]{index=8}
  - Directive scheduler policy (mode+budget). :contentReference[oaicite:9]{index=9}
  - Effect shim batch/defer & plugin taps (cooperative flush). :contentReference[oaicite:10]{index=10}
  - Caret/value preservation semantics align with live DOM morphers. :contentReference[oaicite:11]{index=11}
──────────────────────────────────────────────────────────────────────────────*/
