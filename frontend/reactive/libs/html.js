
"use strict";

// /resources/assets/js/reactive/libs/html.js
// UPDATED: feature-rich, cached, fine-grained template engine with directive interop.

// ───────────────────────────────────────────────────────────────────────────────
// Imports
// ───────────────────────────────────────────────────────────────────────────────
import { effect } from "./reactivity.js"; // fine-grained updates (no VDOM)
import { deferEffects } from "./effect-shim.js"; // non-blocking flush batching
import { compile as compileRegistry, parseAttrDescriptor, applyDirectiveAttr, getDirectiveSchedulerPolicy } from "./directives.js"; // registry helpers + scheduler policy  // UPDATED  :contentReference[oaicite:10]{index=10}
import { compileAll } from "./compile-all.js"; // advanced directives first            // UPDATED  :contentReference[oaicite:11]{index=11}
import { compileOnBind } from "./directives-on-bind.js"; // r-on / r-bind legacy & non-blocking

// ───────────────────────────────────────────────────────────────────────────────
// Escaping & raw injection (keep back-compat)
// ───────────────────────────────────────────────────────────────────────────────
function escapeText(v) {
    const s = String(v == null ? "" : v);
    return s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}
export function htmlUnsafe(str) {
    return { __html: String(str == null ? "" : str) };
}

// --- SAFE SELECTORS FOR DIRECTIVE ATTRS (add near top of html.js) ---
function cssIdent(name) {
  // Prefer the platform escaper
  if (typeof CSS !== 'undefined' && typeof CSS.escape === 'function') return CSS.escape(String(name));
  // Minimal fallback: escape colon and other selector specials
  return String(name).replace(/([ !"#$%&'()*+,./:;<=>?@[\\\]^`{|}~])/g, '\\$1');
}
function attrSelector(name, value) {
  const n = cssIdent(name);
  const v = String(value).replace(/"/g, '\\"'); // safe value
  return `[${n}="${v}"]`;
}
function findByAttr(root, name, value) {
  // Try CSS first (fast), then a safe manual walk (always works)
  try {
    return root.querySelector(attrSelector(name, value));
  } catch {
    const doc = root.ownerDocument || document;
    const tw = doc.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
    let el;
    while ((el = tw.nextNode())) {
      if (el.getAttribute && el.getAttribute(name) === value) return el;
    }
    return null;
  }
}
function findAllByName(root, name) {
  // For queries like [r-on:click], not matching a specific token
  const sel = `[${cssIdent(name)}]`;
  try {
    return root.querySelectorAll(sel);
  } catch {
    const out = [];
    const doc = root.ownerDocument || document;
    const tw = doc.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
    let el;
    while ((el = tw.nextNode())) {
      if (el.hasAttribute && el.hasAttribute(name)) out.push(el);
    }
    return out;
  }
}

// Add near the top (helpers section)
function cssEsc(name) {
  try { if (globalThis.CSS && typeof globalThis.CSS.escape === 'function') {
    return globalThis.CSS.escape(String(name));
  } } catch {}
  // Minimal fallback: escape everything that's problematic in CSS attr selectors
  return String(name).replace(/[^a-zA-Z0-9_-]/g, '\\$&');
}



// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Template cache with deterministic hole markers
// ───────────────────────────────────────────────────────────────────────────────
const TPL_CACHE = new WeakMap(); // WeakMap<TemplateStringsArray, { markup, attrHoles: Array }>
const MARK_S = (i) => `<!--rnr:s ${i}-->`;
const MARK_E = (i) => `<!--rnr:e ${i}-->`;
const ATTR_SENT = (i) => `__RNR_ATTR_${i}__`;

// Heuristic: detect if interpolation point is at an r-* attribute value boundary.
// Matches suffix like … r-foo[:arg][.mods]?= "  OR  ='
const RX_ATTR_SUFFIX = /(r-[a-zA-Z0-9_-]+(?::[a-zA-Z0-9_-]+)?(?:\.[^=\s'"]+)*)\s*=\s*(?:["'])?$/;

/** Build (or fetch from cache) the static markup skeleton + attr holes. */
function getTemplatePlan(strings) {
    // UPDATED
    let rec = TPL_CACHE.get(strings);
    if (rec) return rec;

    let markup = "";
    const attrHoles = []; // { name, sentinel, index }
    for (let i = 0; i < strings.length; i++) {
        const head = strings[i];
        markup += head;
        if (i < strings.length - 1) {
            // attribute hole? (only for r-* attributes)
            const m = head.match(RX_ATTR_SUFFIX);
            if (m) {
                const name = m[1];
                const sentinel = ATTR_SENT(attrHoles.length);
                // Insert a harmless sentinel token into the attribute. Caller will mount directive programmatically.
                markup += sentinel;
                attrHoles.push({ name, sentinel, index: i }); // i == value index for this hole
            } else {
                // non-attribute hole → pair of anchors (handles text or node blocks)
                markup += MARK_S(i) + MARK_E(i);
            }
        }
    }
    rec = { markup: markup.trim(), attrHoles };
    TPL_CACHE.set(strings, rec);
    // zero-cost plugin tap
    try {
        globalThis.RawNodeReactiveBus?.emit?.("onTemplateCreate", { strings, plan: rec });
    } catch {}
    return rec;
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Bind dynamic holes with cooperative scheduling
// ───────────────────────────────────────────────────────────────────────────────
function scheduleChunk(fn) {
    const pol = (getDirectiveSchedulerPolicy && getDirectiveSchedulerPolicy()) || { mode: "microtask", budgetMs: 7 };
    if (pol.mode === "raf" && typeof requestAnimationFrame === "function") {
        requestAnimationFrame(() => fn());
    } else if (pol.mode === "idle" && typeof requestIdleCallback === "function") {
        requestIdleCallback(() => fn(), { timeout: 100 });
    } else {
        Promise.resolve().then(fn);
    }
}

/** Locate comment anchors for a given hole index within a root fragment. */
function findAnchors(root, i) {
    const res = { start: null, end: null };
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_COMMENT, null);
    let n;
    while ((n = walker.nextNode())) {
        if (n.nodeValue === `rnr:s ${i}`) res.start = n;
        else if (n.nodeValue === `rnr:e ${i}`) {
            res.end = n;
            break;
        }
    }
    return res.start && res.end ? res : null;
}

function insertBetween(start, end, nodeOrNodes) {
    const parent = start.parentNode;
    if (!parent) return;
    // Remove existing content between anchors
    let cur = start.nextSibling;
    while (cur && cur !== end) {
        const next = cur.nextSibling;
        parent.removeChild(cur);
        cur = next;
    }
    // Insert new content before end
    if (nodeOrNodes == null) return;
    if (nodeOrNodes.nodeType === 11 /* DocumentFragment */) {
        parent.insertBefore(nodeOrNodes, end);
    } else if (nodeOrNodes.nodeType != null) {
        parent.insertBefore(nodeOrNodes, end);
    } else {
        parent.insertBefore(document.createTextNode(String(nodeOrNodes)), end);
    }
}

function asNodeLike(v) {
    if (v == null) return document.createTextNode("");
    if (v && v.nodeType != null) return v;
    return document.createTextNode(escapeText(v));
}

/** Wire one dynamic hole (text/node, or function/signal returning either). */
function bindHole(root, i, value, ctx) {
    // UPDATED
    const anchors = findAnchors(root, i);
    if (!anchors) return () => {};

    // Constant Node
    if (value && value.nodeType != null) {
        insertBetween(anchors.start, anchors.end, value);
        try {
            globalThis.RawNodeReactiveBus?.emit?.("onMountNode", value);
        } catch {}
        return () => {};
    }

    // Raw HTML opt-in
    if (value && typeof value === "object" && value.__html != null) {
        const el = document.createElement("div");
        el.innerHTML = String(value.__html);
        const frag = document.createDocumentFragment();
        while (el.firstChild) frag.appendChild(el.firstChild);
        insertBetween(anchors.start, anchors.end, frag);
        return () => {};
    }

    // Function or signal → live binding
    if (typeof value === "function") {
        let lastIsNode = false;
        const stop = effect(() => {
            let out = value();
            // If user returns html()`node`, it is already compiled; otherwise we only escape strings.
            if (out && out.nodeType != null) {
                if (!lastIsNode) lastIsNode = true;
                insertBetween(anchors.start, anchors.end, out);
                // compile newly inserted subtree (non-blocking)
                deferEffects(() => {
                    try {
                        compileAll(out, ctx || {});
                    } catch {}
                    try {
                        compileOnBind(out, ctx || {});
                    } catch {}
                });
            } else if (out && typeof out === "object" && out.__html != null) {
                const el = document.createElement("div");
                el.innerHTML = String(out.__html);
                const frag = document.createDocumentFragment();
                while (el.firstChild) frag.appendChild(el.firstChild);
                insertBetween(anchors.start, anchors.end, frag);
                lastIsNode = true;
            } else {
                lastIsNode = false;
                insertBetween(anchors.start, anchors.end, document.createTextNode(escapeText(out)));
            }
        });
        return () => {
            try {
                stop();
            } catch {}
        };
    }

    // Primitive → constant text
    insertBetween(anchors.start, anchors.end, asNodeLike(value));
    return () => {};
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Build + stamp + bind + compile
// ───────────────────────────────────────────────────────────────────────────────
function build(strings, values, ctx, router) {
    const { markup, attrHoles } = getTemplatePlan(strings);

    const tpl = document.createElement("template");
    tpl.innerHTML = markup;
    const frag = tpl.content;

    const disposers = [];

    // 1) Programmatic directive mounting for r-* attribute holes (e.g., r-on:click=${...})
if (attrHoles.length > 0) {
    // IMPORTANT: run synchronously so sentinels are cleared before compileOnBind()
    for (let j = 0; j < attrHoles.length; j++) {
        const rec = attrHoles[j];

        // Safe lookup even for names containing ':' (e.g., r-on:click)
        const el = findByAttr(frag, rec.name, rec.sentinel);
        if (!el) continue;

        // Stash the actual value under a temp key on a shallow ctx overlay
        const key = `__rnr_val_${j}__`;
        const localCtx = Object.create(ctx || null);
        localCtx[key] = values[rec.index];

        // Build descriptor from attribute *name*; expr points to our temp key
        const desc = parseAttrDescriptor(rec.name, key);

        try { globalThis.RawNodeReactiveBus?.emit?.("onBindStart", { el, desc, value: localCtx[key] }); } catch {}
        try { applyDirectiveAttr(el, desc, localCtx, { router }); }
        //  try { applyDirectiveAttr(el, desc, ctx || {}, { router, value: values[rec.index] }); }
        catch (e) { console.error(`[${rec.name}] mount error`, e); }
        try { globalThis.RawNodeReactiveBus?.emit?.("onBindEnd", { el, desc }); } catch {}

        // Remove the attribute so downstream compilers don’t reprocess it
        try { el.removeAttribute(rec.name); } catch {}
    }
}


    // 2) Bind non-attribute holes: text & node blocks
    const liveHoles = [];
    for (let i = 0; i < values.length; i++) {
        // If this index belongs to an attribute hole we already handled, skip
        const isAttrIdx = attrHoles.some((h) => h.index === i);
        if (isAttrIdx) continue;
        liveHoles.push({ i, value: values[i] });
    }

    if (liveHoles.length > 0) {
        const BATCH = 64; // bind in small groups
        let k = 0;
        function step() {
            const until = Math.min(k + BATCH, liveHoles.length);
            for (; k < until; k++) {
                const h = liveHoles[k];
                const off = bindHole(frag, h.i, h.value, ctx);
                disposers.push(off);
            }
            if (k < liveHoles.length) scheduleChunk(step);
        }
        step();
    }

    // 3) Hand off to directives compilers in a single deferred flush
    deferEffects(() => {
        // advanced directives first, then registry compiler, then on/bind legacy
        try {
            compileAll(frag, ctx || {}, router || null);
        } catch {}
        try {
            compileRegistry(frag, ctx || {}, router || null);
        } catch {}
        try {
            compileOnBind(frag, ctx || {});
        } catch (e) {
            console.error("[r-on/r-bind]", e);
        }
    });

    // Return a single node if only one; else the fragment
    const node = frag.childNodes.length === 1 ? frag.firstChild : frag;

    // Track all disposers on the root for eventual unmount
    node.__rnr_dispose = function () {
        for (let i = 0; i < disposers.length; i++) {
            try {
                disposers[i]();
            } catch {}
        }
    };

    return node;
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Public tag — overloaded: html`...` OR html(ctx)`...`
// ───────────────────────────────────────────────────────────────────────────────
export function html(ctxOrStrings, ...restValues) {
    if (Array.isArray(ctxOrStrings) && ctxOrStrings.raw) {
        return build(ctxOrStrings, restValues, null, null);
    }
    const ctx = ctxOrStrings;
    return function (strings, ...values) {
        return build(strings, values, ctx || {}, (ctx && ctx.router) || null);
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: h() — minimal element factory with reactive children & bind shortcuts
// ───────────────────────────────────────────────────────────────────────────────
export function h(tag, props = {}, ...children) {
    const el = document.createElement(tag);

    // Map props → attributes or r-bind/on analogs
    for (const k in props) {
        const v = props[k];
        if (k === "on" && v && typeof v === "object") {
            // translate to r-on:* via attributes, compileOnBind will wire
            for (const evt in v) el.setAttribute(`r-on:${evt}`, `__h_on_${evt}`); // placeholder
            // stash handlers into a tiny ctx for compileOnBind
            el.__h_ctx = el.__h_ctx || {};
            for (const evt in v) el.__h_ctx[`__h_on_${evt}`] = v[evt];
        } else if (k.startsWith("on:")) {
            const evt = k.slice(3);
            el.setAttribute(`r-on:${evt}`, `__h_on_${evt}`);
            el.__h_ctx = el.__h_ctx || {};
            el.__h_ctx[`__h_on_${evt}`] = v;
        } else if (k === "bind" || k.startsWith("bind:")) {
            const key = k === "bind" ? "textContent" : k.slice(5);
            el.setAttribute(`r-bind:${key}`, `__h_bind_${key}`);
            el.__h_ctx = el.__h_ctx || {};
            el.__h_ctx[`__h_bind_${key}`] = v;
        } else if (v === true) {
            el.setAttribute(k, "");
        } else if (v != null && v !== false) {
            el.setAttribute(k, String(v));
        }
    }

    // Children (reactive where functions/signals)
    for (const ch of children) {
        if (ch == null) continue;
        if (ch && ch.nodeType != null) {
            el.appendChild(ch);
            continue;
        }
        if (typeof ch === "function") {
            // live text binding
            const t = document.createTextNode("");
            el.appendChild(t);
            const stop = effect(() => {
                t.textContent = escapeText(ch());
            });
            (el.__h_disposers = el.__h_disposers || []).push(() => {
                try {
                    stop();
                } catch {}
            });
        } else {
            el.appendChild(document.createTextNode(escapeText(ch)));
        }
    }

    // Compile binders/events on this node only (fast)
    deferEffects(() => {
        try {
            compileOnBind(el, el.__h_ctx || {});
        } catch {}
        try {
            compileAll(el, el.__h_ctx || {});
        } catch {}
        try {
            compileRegistry(el, el.__h_ctx || {});
        } catch {}
    });

    return el;
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: renderInto / hydrate
// ───────────────────────────────────────────────────────────────────────────────
export function renderInto(target, view, opts = {}) {
    if (!target) throw new Error("renderInto: target is required");
    const disposeList = [];
    const node = view;

    if (opts.append !== true) {
        // clear existing
        while (target.firstChild) target.removeChild(target.firstChild);
    }
    target.appendChild(node);

    if (node && typeof node.__rnr_dispose === "function") disposeList.push(node.__rnr_dispose);

    return {
        dispose() {
            for (let i = 0; i < disposeList.length; i++) {
                try {
                    disposeList[i]();
                } catch {}
            }
        },
    };
}

/** Hydrate: bind in place (SSR) or mount + bind if view provided. */
export function hydrate(target, view, opts = {}) {
    if (!target) throw new Error("hydrate: target is required");
    const { ctx = {}, router = null, append = false } = opts;
    let mounted = null;
    if (view) {
        mounted = renderInto(target, view, { append });
    }
    // Attach directives/binders in place without re‑creating DOM
    deferEffects(() => {
        try {
            compileAll(target, ctx, router);
        } catch {}
        try {
            compileRegistry(target, ctx, router);
        } catch {}
        try {
            compileOnBind(target, ctx);
        } catch {}
    });
    return {
        dispose() {
            try {
                mounted && mounted.dispose();
            } catch {}
        },
    };
}

// ───────────────────────────────────────────────────────────────────────────────
// Tiny UMD/global (no deps)
// ───────────────────────────────────────────────────────────────────────────────
// ───────────────────────────────────────────────────────────────────────────────
// Optional global exposure (browser-safe, ESM-compatible)
// ───────────────────────────────────────────────────────────────────────────────
const G =
  typeof globalThis !== "undefined" ? globalThis :
  typeof window !== "undefined" ? window :
  typeof global !== "undefined" ? global :
  null;

if (G) {
  G.RawNodeReactiveHTML = G.RawNodeReactiveHTML || {
    html,
    h,
    renderInto,
    hydrate,
    htmlUnsafe
  };
}
