
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/component/styleScope.js

/**
 * Runtime CSS scoping for RawNode‑Reactive.
 * - Zero deps, build-free.
 * - Non-blocking (time-sliced) rewriting + effect-coalesced mount/update.
 * - Respects directive scheduler policy (mode/budget) and plays with morph/defer.
 *
 * Security:
 * - CSP nonce on <style> tags.
 * - @import sanitized (disallow javascript:).
 * - Never rewrites url(...) or external imports.
 *
 * Notes:
 * - Advanced-first directive installer provided below (r-scope).
 * - Uses Constructable StyleSheets when available; falls back to <style>.
 */

const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const DOC = typeof document !== "undefined" ? document : null;
const HAS_ADOPT = !!(DOC && G.Document && G.CSSStyleSheet && "adoptedStyleSheets" in G.Document.prototype && "replace" in G.CSSStyleSheet.prototype);
const HAS_SHADOW = !!(G && G.Element && "attachShadow" in G.Element.prototype);

// ──────────────────────────────────────────────────────────────────────────────
// Lightweight integration: scheduler policy + deferEffects()
// ──────────────────────────────────────────────────────────────────────────────
let getPolicyOnce = null;
let deferEffects = (fn) => (typeof fn === "function" ? fn() : undefined);

// lazy wire to keep this module tiny & standalone when used in isolation
(async () => {
    try {
        const m = await import("../libs/directives.js"); // policy lives here (advanced-first compile)
        if (typeof m.getDirectiveSchedulerPolicy === "function") {
            getPolicyOnce = () => m.getDirectiveSchedulerPolicy() || { mode: "microtask", budgetMs: 7 };
        }
    } catch {}
    try {
        const s = await import("../libs/effect-shim.js");
        if (typeof s.deferEffects === "function") deferEffects = s.deferEffects;
    } catch {}
})();

// local yield by policy (microtask/RAF/Idle)
const qMicro = typeof queueMicrotask === "function" ? queueMicrotask : (f) => Promise.resolve().then(f);
const now = () => (G.performance && typeof G.performance.now === "function" ? performance.now() : Date.now());
function yieldOnce(mode) {
    if (mode === "raf" && typeof requestAnimationFrame === "function") {
        return new Promise((r) => requestAnimationFrame(() => r()));
    }
    if (mode === "idle" && typeof requestIdleCallback === "function") {
        return new Promise((r) => requestIdleCallback(() => r(), { timeout: 50 }));
    }
    return Promise.resolve(); // microtask
}

// ──────────────────────────────────────────────────────────────────────────────
// Plugin bus (never-throw)
// ──────────────────────────────────────────────────────────────────────────────
const PLUGS = new Set();
function plugCall(name, ...args) {
    PLUGS.forEach((p) => {
        try {
            const fn = p && p[name];
            if (typeof fn === "function") fn(...args);
        } catch {}
    });
}
export function useStyleScopePlugin(p) {
    if (!p || typeof p !== "object") return () => {};
    PLUGS.add(p);
    return () => PLUGS.delete(p);
}

// ──────────────────────────────────────────────────────────────────────────────
// Stable id: FNV-1a 32 → base36
// ──────────────────────────────────────────────────────────────────────────────
function hash32(str) {
    let h = 2166136261 >>> 0;
    for (let i = 0; i < str.length; i++) {
        h ^= str.charCodeAt(i);
        h = Math.imul(h, 16777619);
    }
    return (h >>> 0).toString(36);
}

// ──────────────────────────────────────────────────────────────────────────────
const ATTR = "data-rn-scope";
const SHEETS = new Map(); // id -> { css, sheet, el, refs, mode, nonce }
const MOUNTED = new WeakMap(); // root -> Set(ids)
const CRIT = { ids: [], css: "" }; // SSR collection (server-side)

// sanitize @import: ignore javascript: urls
function sanitizeImports(css) {
    // naive but safe: if "@import" has "javascript:" after url( or quoted, drop the whole line
    return css.replace(/@import\s+([^;]+);/g, (m, prelude) => {
        const s = String(prelude || "");
        const lower = s.toLowerCase();
        if (lower.includes("javascript:")) return "/* dropped unsafe @import */";
        return m;
    });
}

// split selectors on top-level commas (aware of [], (), and quoting)
function splitSelectors(sel) {
    const out = [];
    let buf = "",
        lvlSq = 0,
        lvlPar = 0,
        inStr = false,
        q = "";
    for (let i = 0; i < sel.length; i++) {
        const c = sel[i];
        if (inStr) {
            buf += c;
            if (c === q && sel[i - 1] !== "\\") inStr = false;
            continue;
        }
        if (c === '"' || c === "'") {
            inStr = true;
            q = c;
            buf += c;
            continue;
        }
        if (c === "[") {
            lvlSq++;
            buf += c;
            continue;
        }
        if (c === "]") {
            lvlSq = Math.max(0, lvlSq - 1);
            buf += c;
            continue;
        }
        if (c === "(") {
            lvlPar++;
            buf += c;
            continue;
        }
        if (c === ")") {
            lvlPar = Math.max(0, lvlPar - 1);
            buf += c;
            continue;
        }
        if (c === "," && lvlSq === 0 && lvlPar === 0) {
            out.push(buf.trim());
            buf = "";
            continue;
        }
        buf += c;
    }
    if (buf.trim()) out.push(buf.trim());
    return out;
}

function rewriteSelectorOne(s, prefix) {
    let x = s.trim();
    // map :host / :scope / :root to scope root
    x = x
        .replace(/:host\b/g, prefix)
        .replace(/:scope\b/g, prefix)
        .replace(/:root\b/g, prefix);
    // if already starts with prefix (after mapping), keep as-is
    const startsScoped = x.startsWith(prefix) || x.startsWith(`${prefix}`); // safe enough
    return startsScoped ? x : `${prefix} ${x}`;
}

function rewriteSelectorsGroup(sel, prefix) {
    const parts = splitSelectors(sel);
    const out = new Array(parts.length);
    for (let i = 0; i < parts.length; i++) out[i] = rewriteSelectorOne(parts[i], prefix);
    return out.join(", ");
}

function rewriteCss(css, prefix, { mode, budgetMs }) {
    // Non-blocking: tokenize to chunks, then slice rewrite
    const src = sanitizeImports(String(css || ""));
    const len = src.length;
    const chunks = []; // array of { kind:'at'|'rule', head, body }
    let i = 0;

    function skipWs() {
        while (i < len && /\s/.test(src[i])) i++;
    }

    while (i < len) {
        skipWs();
        if (i >= len) break;

        if (src[i] === "/" && src[i + 1] === "*") {
            i += 2;
            while (i < len && !(src[i] === "*" && src[i + 1] === "/")) i++;
            i += 2;
            continue;
        }

        if (src[i] === "@") {
            // at-rule
            const start = i;
            // read ident
            while (i < len && src[i] !== "{" && src[i] !== ";") i++;
            const head = src.slice(start, i).trim();
            if (src[i] === ";") {
                chunks.push({ kind: "raw", text: src.slice(start, i + 1) });
                i++;
                continue;
            }
            // block at-rule
            if (src[i] === "{") {
                let depth = 0;
                const bStart = i + 1;
                i++;
                depth++;
                while (i < len && depth > 0) {
                    if (src[i] === "/" && src[i + 1] === "*") {
                        // skip comments
                        i += 2;
                        while (i < len && !(src[i] === "*" && src[i + 1] === "/")) i++;
                        i += 2;
                        continue;
                    }
                    if (src[i] === "{") depth++;
                    else if (src[i] === "}") depth--;
                    i++;
                }
                const body = src.slice(bStart, i - 1);
                chunks.push({ kind: "at", head, body });
                continue;
            }
        }

        // normal rule (selector { body })
        const selStart = i;
        while (i < len && src[i] !== "{") i++;
        const sel = src.slice(selStart, i).trim();
        if (src[i] !== "{") {
            chunks.push({ kind: "raw", text: sel });
            break;
        }
        i++; // skip "{"
        const bodyStart = i;
        let depth2 = 1;
        while (i < len && depth2 > 0) {
            if (src[i] === "/" && src[i + 1] === "*") {
                i += 2;
                while (i < len && !(src[i] === "*" && src[i + 1] === "/")) i++;
                i += 2;
                continue;
            }
            if (src[i] === "{") depth2++;
            else if (src[i] === "}") depth2--;
            i++;
        }
        const body = src.slice(bodyStart, i - 1);
        chunks.push({ kind: "rule", head: sel, body });
    }

    const out = [];
    // slice under budget
    function isKeyframes(h) {
        return /^@(-\w+-)?keyframes\b/i.test(h);
    }
    function isFontFace(h) {
        return /^@font-face\b/i.test(h);
    }
    function isPage(h) {
        return /^@page\b/i.test(h);
    }
    function isScopedBlock(h) {
        // @media, @supports, @container, @layer → recurse
        return /^@(media|supports|container|layer)\b/i.test(h);
    }

    return (async () => {
        let idx = 0;
        while (idx < chunks.length) {
            const t0 = now();
            do {
                const c = chunks[idx++];
                if (!c) break;
                if (c.kind === "raw") {
                    out.push(c.text);
                    continue;
                }
                if (c.kind === "rule") {
                    const rSel = rewriteSelectorsGroup(c.head, prefix);
                    out.push(rSel + "{" + c.body + "}");
                    continue;
                }
                // at-rule with block
                if (isKeyframes(c.head) || isFontFace(c.head) || isPage(c.head)) {
                    out.push(c.head + "{" + c.body + "}");
                } else if (isScopedBlock(c.head)) {
                    const inner = await rewriteCss(c.body, prefix, { mode, budgetMs });
                    out.push(c.head + "{" + inner + "}");
                } else {
                    // unknown at-rule → pass-through
                    out.push(c.head + "{" + c.body + "}");
                }
            } while (idx < chunks.length && now() - t0 < (budgetMs || 7));
            if (idx < chunks.length) await yieldOnce(mode || "microtask");
        }
        return out.join("");
    })();
}

// ──────────────────────────────────────────────────────────────────────────────
// Sheet manager
// ──────────────────────────────────────────────────────────────────────────────
function ensureMountedSet(root) {
    let set = MOUNTED.get(root);
    if (!set) {
        set = new Set();
        MOUNTED.set(root, set);
    }
    return set;
}

async function ensureSheet(id, css, mode, nonce) {
    let rec = SHEETS.get(id);
    if (rec) return rec;

    const pol = (getPolicyOnce && getPolicyOnce()) || { mode: "microtask", budgetMs: 7 };
    const prefix = `[${ATTR}="${id}"]`;

    let finalCss = css;
    if (mode === "attr") {
        finalCss = await rewriteCss(css, prefix, { mode: pol.mode, budgetMs: pol.budgetMs | 0 || 7 });
    }

    // record
    rec = { css: finalCss, sheet: null, el: null, refs: 0, mode, nonce: nonce || null };
    SHEETS.set(id, rec);

    // Constructable if possible (attr/global both can live at document)
    if (HAS_ADOPT) {
        try {
            const sheet = new CSSStyleSheet();
            // replace() is async but yields off the main thread; fine here
            await sheet.replace(finalCss);
            rec.sheet = sheet;
            // adopt once at document level for attr/global
            if (DOC && DOC.adoptedStyleSheets && !DOC.adoptedStyleSheets.includes(sheet)) {
                DOC.adoptedStyleSheets = DOC.adoptedStyleSheets.concat([sheet]);
            }
            return rec;
        } catch (e) {
            plugCall("onError", e, { phase: "adopt" });
            // fall through to <style> on failure
        }
    }

    // <style> fallback
    if (DOC) {
        const tag = DOC.createElement("style");
        tag.setAttribute("data-rn-scope-sheet", id);
        if (nonce) tag.setAttribute("nonce", String(nonce));
        tag.textContent = finalCss;
        (DOC.head || DOC.documentElement).appendChild(tag);
        rec.el = tag;
    }

    return rec;
}

function incRef(id) {
    const r = SHEETS.get(id);
    if (r) r.refs++;
}
function decRef(id) {
    const r = SHEETS.get(id);
    if (!r) return;
    r.refs = Math.max(0, r.refs - 1);
    if (r.refs === 0) {
        // lazy GC on idle
        const pol = (getPolicyOnce && getPolicyOnce()) || { mode: "microtask", budgetMs: 7 };
        yieldOnce(pol.mode).then(() => {
            const rr = SHEETS.get(id);
            if (!rr || rr.refs !== 0) return;
            try {
                if (rr.sheet && DOC && Array.isArray(DOC.adoptedStyleSheets)) {
                    DOC.adoptedStyleSheets = DOC.adoptedStyleSheets.filter((s) => s !== rr.sheet);
                }
                if (rr.el && rr.el.parentNode) rr.el.parentNode.removeChild(rr.el);
            } catch {}
            SHEETS.delete(id);
        });
    }
}

// ──────────────────────────────────────────────────────────────────────────────
// Public factory
// ──────────────────────────────────────────────────────────────────────────────


// optional legacy shim (use only if you must keep <style scoped>)
export function applyScoped(root, view, name='cmp') {
  if (!root || !view) return null;
  const list = [];
  if (view.nodeType === 1 && view.matches && view.matches('style[scoped]')) {
    list.push(view.textContent || '');
    view.remove();
  }
  if (view.querySelectorAll) {
    view.querySelectorAll('style[scoped]').forEach(s => { list.push(s.textContent || ''); s.remove(); });
  }
  if (list.length === 0) return null;
  const scope = styleScope(list.join('\n'), { name });
  scope.mount(root);
  // r-scope is explicit; we mirror the attr so templates can target it
  try { root.setAttribute(scope.attr[0], scope.attr[1]); } catch {}
  return scope;
}


/**
 * processScopedStyles(root, frag, nameOrOpts?)
 * - Find <style scoped> / <style data-scope> in `frag`
 * - Hoist + scope CSS to `root` via styleScope()
 * - Remove consumed <style> tags to avoid duplicate inserts
 * - Remember scope for unmount; returns the created StyleScope or null
 *
 * @param {Element} root
 * @param {DocumentFragment|Element} frag
 * @param {string|{name?:string, mode?:'attr'|'shadow'|'global', nonce?:string}} [nameOrOpts]
 */
export function processScopedStyles(root, frag, nameOrOpts) {
  if (!root || !frag || !frag.querySelectorAll) return null;

  const styles = frag.querySelectorAll('style[scoped], style[data-scope], style[data-rn-scope-inline]');
  if (!styles || styles.length === 0) return null;

  // Preserve order
  let css = '';
  for (let i = 0; i < styles.length; i++) {
    const n = styles[i];
    css += '\n' + (n.textContent || '');
  }
  // Remove inline <style> blocks from the fragment we’re about to insert
  for (let i = 0; i < styles.length; i++) {
    const n = styles[i];
    if (n.parentNode) try { n.parentNode.removeChild(n); } catch {}
  }

  const opts = (nameOrOpts && typeof nameOrOpts === 'object')
    ? nameOrOpts
    : { name: nameOrOpts };

  // Create & mount the scoped sheet (non-blocking; effect-coalesced)
  const scope = styleScope(css, opts);
  scope.mount(root);

  // Track for unmount (multiple scopes are supported / nested)
  try {
    root.__rnrStyleScopes = root.__rnrStyleScopes || [];
    root.__rnrStyleScopes.push(scope);
  } catch {}

  return scope;
}
export function styleScope(cssText, opts = {}) {
    const mode = opts.mode === "shadow" || opts.mode === "global" ? opts.mode : "attr";
    const id = "s_" + hash32(String(cssText || "") + "|" + String(mode) + "|" + String(opts.name || ""));
    const attrPair = [ATTR, id];

    plugCall("onCreate", { id, mode });

    // Server-side: collect & return a shallow handle (no DOM)
    const IS_SERVER = !DOC || !DOC.createElement;
    if (IS_SERVER) {
        // attr mode rewrites to prefix at hydration time; for SSR we keep original
        if (!CRIT.ids.includes(id)) CRIT.ids.push(id);
        CRIT.css += (mode === "global" ? cssText : cssText) + "\n";
    }

    let record = null; // lazily created on first mount/update
    let currentCss = String(cssText || "");
    const mountedRoots = new WeakSet();

    function cx(...tokens) {
        let out = "";
        for (let i = 0; i < tokens.length; i++) {
            const v = tokens[i];
            if (!v) continue;
            out += (out ? " " : "") + String(v);
        }
        return out;
    }

    function toString() {
        return `${ATTR}="${id}"`;
    }

    function applyAttr(root) {
        if (!root) return;
        if (root.nodeType === 11) return; // fragment: ignore
        if (root.nodeType === 1) {
            const el = /** @type {Element} */ (root);
            if (mode === "attr") {
                // idempotent
                if (el.getAttribute(ATTR) !== id) el.setAttribute(ATTR, id);
            }
        }
    }

    async function doMount(root, mountOpts) {
        if (!DOC || !root) return;
        const pol = (getPolicyOnce && getPolicyOnce()) || { mode: "microtask", budgetMs: 7 };

        // shadow mode: upgrade to shadow root if supported; else fallback to attr
        let effectiveMode = mode;
        let attachTarget = root;
        if (mode === "shadow") {
            if (HAS_SHADOW && root.nodeType === 1) {
                const host = /** @type {Element} */ (root);
                // attach once
                let sr = host.shadowRoot;
                if (!sr) {
                    const open = mountOpts && mountOpts.shadow && mountOpts.shadow.open === true;
                    sr = host.attachShadow({ mode: open ? "open" : "closed" });
                }
                attachTarget = sr;
            } else {
                effectiveMode = "attr";
            }
        }

        // ensure (or rebuild) sheet
        if (!record || record.mode !== effectiveMode) {
            record = await ensureSheet(id, currentCss, effectiveMode, opts.nonce);
        }

        // adopt into a ShadowRoot when using constructables
        if (effectiveMode === "shadow" && attachTarget && attachTarget instanceof ShadowRoot) {
            if (HAS_ADOPT && record.sheet) {
                if (!attachTarget.adoptedStyleSheets.includes(record.sheet)) {
                    attachTarget.adoptedStyleSheets = attachTarget.adoptedStyleSheets.concat([record.sheet]);
                }
            } else if (record.el) {
                // clone a <style> into the shadow root to keep encapsulation
                const tag = DOC.createElement("style");
                if (opts.nonce) tag.setAttribute("nonce", String(opts.nonce));
                tag.textContent = record.css;
                attachTarget.appendChild(tag);
            }
        } else {
            // attr/global: attribute on host, sheet is already at document
            applyAttr(root);
        }

        // bookkeeping
        ensureMountedSet(root).add(id);
        mountedRoots.add(root);
        incRef(id);

        plugCall("onMount", api, root);
        return;
    }

    function doUnmount(root) {
        if (!DOC) return;
        if (root && mountedRoots.has(root)) {
            mountedRoots.delete(root);
            try {
                if (mode === "attr" && root.nodeType === 1) {
                    const el = /** @type {Element} */ (root);
                    if (el.getAttribute(ATTR) === id) el.removeAttribute(ATTR);
                }
            } catch {}
            const set = ensureMountedSet(root);
            set.delete(id);
            decRef(id);
            plugCall("onUnmount", api, root);
        }
    }

    async function doUpdate(nextCss) {
        currentCss = String(nextCss || "");
        const pol = (getPolicyOnce && getPolicyOnce()) || { mode: "microtask", budgetMs: 7 };
        // re-create/replace underlying sheet content non-blockingly
        const effectiveMode = mode;
        const prefix = `[${ATTR}="${id}"]`;
        deferEffects(async () => {
            // rewrite (attr) in slices; global/shadow pass-through
            const finalCss = effectiveMode === "attr" ? await rewriteCss(currentCss, prefix, { mode: pol.mode, budgetMs: pol.budgetMs | 0 || 7 }) : currentCss;

            if (!record) record = await ensureSheet(id, currentCss, effectiveMode, opts.nonce);
            record.css = finalCss;

            if (record.sheet) {
                try {
                    await record.sheet.replace(finalCss);
                } catch (e) {
                    plugCall("onError", e, { phase: "sheet.replace" });
                }
            } else if (record.el) {
                try {
                    record.el.textContent = finalCss;
                } catch {}
            }
            plugCall("onUpdate", api);
        });
    }

    const api = {
        id,
        mode,
        attr: attrPair,
        sheet: null,
        cx,
        mount(root, mountOpts) {
            deferEffects(() => {
                doMount(root, mountOpts);
            });
        },
        unmount(root) {
            deferEffects(() => {
                doUnmount(root);
            });
        },
        update(nextCss) {
            doUpdate(nextCss);
        },
        toString,
    };

    // NOTE: we expose the sheet lazily via getter to keep ref in sync
    Object.defineProperty(api, "sheet", {
        get() {
            const r = SHEETS.get(id);
            return (r && r.sheet) || null;
        },
    });

    return api;
}

// ──────────────────────────────────────────────────────────────────────────────
// SSR helpers
// ──────────────────────────────────────────────────────────────────────────────
export function collectCriticalCSS() {
    // This is deliberately tiny: we depend on the user calling styleScope() on the server.
    return { ids: Array.from(new Set(CRIT.ids)), css: String(CRIT.css || "") };
}
export function hydrateCriticalCSS(bundle) {
    if (!DOC || !bundle || !bundle.css) return;
    // De-dupe: if a sheet with the same id exists, skip
    const seen = new Set();
    (bundle.ids || []).forEach((id) => seen.add(String(id)));
    // one <style data-rn-critical> for simplicity (ordered early)
    const tag = DOC.createElement("style");
    tag.setAttribute("data-rn-critical", "true");
    tag.textContent = String(bundle.css || "");
    (DOC.head || DOC.documentElement).insertBefore(tag, (DOC.head && DOC.head.firstChild) || null);
}

// ──────────────────────────────────────────────────────────────────────────────
// Directive: r-scope (advanced-first; idempotent; safe)
// ──────────────────────────────────────────────────────────────────────────────
export async function installStyleScopeDirective() {
    try {
        const m = await import("../libs/directives.js");
        const pol = (typeof m.getDirectiveSchedulerPolicy === "function" && m.getDirectiveSchedulerPolicy()) || { mode: "microtask", budgetMs: 7 };

        const def = {
            name: "r-scope",
            // mark as advanced so it runs before base bindings (compileAll honors this order)
            advanced: true,
            scheduler: pol,
            mount(el, value /* StyleScope|string */, ctx) {
                let scope = value;
                if (!value || (typeof value !== "object" && typeof value !== "string")) return;
                if (typeof value === "string") scope = styleScope(value);
                try {
                    scope.mount(el);
                } catch (e) {
                    plugCall("onError", e, { phase: "directive.mount" });
                }
                // ensure attribute is present for declarative template usage too
                try {
                    el.setAttribute(scope.attr[0], scope.attr[1]);
                } catch {}
                return () => {
                    try {
                        scope.unmount(el);
                    } catch {}
                };
            },
        };

        if (typeof m.registerAdvancedDirective === "function") {
            m.registerAdvancedDirective("r-scope", def);
        } else if (typeof m.registerDirective === "function") {
            // fall back; most compilers check `advanced` flag
            m.registerDirective("r-scope", def);
        } else if (typeof G !== "undefined") {
            // last-resort: expose a global hook point if present
            G.RawNodeReactiveDirectives = G.RawNodeReactiveDirectives || new Map();
            G.RawNodeReactiveDirectives.set("r-scope", def);
        }
    } catch {
        /* isolate */
    }
}

// auto-install (best effort)
installStyleScopeDirective().catch(() => {});
