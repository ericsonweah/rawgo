
/* eslint-env es2020 */
// resources/assets/js/reactive/component/ssr.js

// Shared helpers (SSR-safe)
import { escapeHtml } from "../libs/helpers.js"; // escaping primitives.  (safe for Node)
// import { scopeCssForSSR } from "./styleScope.js"; // stable scoping IDs (same as current)
import { styleScope } from './styleScope.js';

// ─────────────────────────────────────────────────────────────────────────────
// Types (JSDoc) — small and local to keep TS optional
// ─────────────────────────────────────────────────────────────────────────────
/**
 * @typedef {Object} SSRIslands
 * @property {string} selector
 * @property {string} module
 * @property {any} [props]
 */

/**
 * @typedef {Object} SSROptions
 * @property {string} [url='/']
 * @property {Record<string,string>} [headers]
 * @property {string} [lang]
 * @property {'ltr'|'rtl'} [dir]
 * @property {Array<string|Record<string,string>>} [meta]
 * @property {Array<Record<string,string>>} [links]
 * @property {Array<{href:string, as:string, type?:string, crossorigin?:''|'anonymous'|'use-credentials'}>} [preloads]
 * @property {string} [nonce]
 * @property {boolean} [inlineCriticalCss=false]
 * @property {Record<string,any>} [data]
 * @property {Array<SSRIslands>} [islands]
 * @property {(data:any)=>string} [serialize]
 */

// ─────────────────────────────────────────────────────────────────────────────
// Public API — server side
// ─────────────────────────────────────────────────────────────────────────────


// ADDED STARTS 
// --- SSR helper: extract scoped <style> and rewrite with the stable scope id ---
function extractScopedCss(v, scopeName) {
  let html = v == null ? '' : String(v);

  // Support <style scoped> and <style data-scope>
  const re = /<style\s+(?:scoped|data-scope)[^>]*>([\s\S]*?)<\/style>/gi;
  const blocks = html.match(re);
  if (!blocks || blocks.length === 0) return { html, css: '' };

  // Concatenate styles in document order, then remove them from the html
  let cssText = '';
  for (const s of blocks) {
    const body = (s.match(/<style[^>]*>([\s\S]*?)<\/style>/i) || [, ''])[1];
    cssText += (body || '') + '\n';
  }
  html = html.replace(re, '');

  // Ask runtime to derive the SAME id the client will use; server-safe.
  // styleScope() returns a handle whose .attr is ['data-rn-scope', id]
  const scope = styleScope(cssText, { name: scopeName || '' });
  const id = scope && scope.attr ? scope.attr[1] : null;
  const prefix = id ? `[data-rn-scope="${id}"]` : '';

  // Rewrite selectors so styles apply immediately but don’t leak globally.
  const scopedCss = id ? rewriteCssForSSR(cssText, prefix) : cssText;
  return { html, css: scopedCss };
}

/**
 * Server‑side CSS rewriter (sync, tiny).
 * Mirrors the runtime’s attr‑mode prefixing: `[data-rn-scope="<id>"]`
 * and maps :host/:scope/:root to the scope root. DOM‑free.
 */
function rewriteCssForSSR(css, prefix) {
  const src = String(css || '');
  let i = 0, out = '';
  const len = src.length;

  const mapSel = (sel) => sel
    .split(',')
    .map(s => s.trim())
    .filter(Boolean)
    .map(s => s
      .replace(/:host\b/g,  prefix)
      .replace(/:scope\b/g, prefix)
      .replace(/:root\b/g,  prefix)
    )
    .map(s => s.startsWith(prefix) ? s : (prefix ? `${prefix} ${s}` : s))
    .join(', ');

  function readBlock() {
    let depth = 1, body = '';
    for (; i < len && depth > 0; i++) {
      const c = src[i], n = src[i + 1];
      if (c === '/' && n === '*') { i += 2; while (i < len && !(src[i] === '*' && src[i+1] === '/')) i++; i += 2; continue; }
      if (c === '{') depth++;
      else if (c === '}') depth--;
      if (depth > 0) body += c;
    }
    return body;
  }

  while (i < len) {
    const c = src[i], n = src[i + 1];
    // skip comments + whitespace
    if (c === '/' && n === '*') { i += 2; while (i < len && !(src[i] === '*' && src[i+1] === '/')) i++; i += 2; continue; }
    if (/\s/.test(c)) { out += c; i++; continue; }

    if (c === '@') {
      // at‑rule with optional block
      const start = i;
      while (i < len && src[i] !== '{' && src[i] !== ';') i++;
      const head = src.slice(start, i);
      if (src[i] === ';') { out += head + ';'; i++; continue; }
      if (src[i] === '{') {
        i++; // skip "{"
        const body = readBlock();
        // rewrite nested one level deep
        const rewritten = body.replace(/([^{}]+)\{([^{}]*)\}/g, (_, sel, b) => `${mapSel(sel)}{${b}}`);
        out += head + '{' + rewritten + '}';
        continue;
      }
    }

    // normal rule
    const selStart = i;
    while (i < len && src[i] !== '{') i++;
    const sel = src.slice(selStart, i).trim();
    if (src[i] !== '{') { out += sel; break; }
    i++; // skip "{"
    const body = readBlock();
    out += mapSel(sel) + '{' + body + '}';
  }

  // Harden against accidental </script> if ever inlined
  return out.replace(/<\/(script)/gi, '<\\/$1');
}


// ADDED ENDS

/**
 * Synchronous HTML render (fast path). If the view is a legacy component factory,
 * we preserve the original behavior and CSS scoping.
 * @param {any} view
 * @param {SSROptions} [options]
 * @returns {{ html:string, head?:string, css?:string, data?:Record<string,any> }}
 */
export function renderToString(view, options = {}) {
    // Legacy factory compatibility (keeps existing behavior)
    const legacy = isLegacyFactory(view);
    if (legacy) {
        return { html: legacyRender(view, options) };
    }

    const ctx = normalizeOptions(options);
    const rendered = toHtml(view, ctx); // string only (safe-by-default)
    const { html, css } = extractScopedCss(rendered, view && view.name ? String(view.name) : "rnr");

    // Document vs fragment: we do not enforce a <html> wrapper; caller decides.
    // However we return head/css/data to enable split injection if desired.
    const head = buildHead(ctx, css);
    const payload = serializeData(ctx);
    const boot = buildCaptureBootstrap(ctx); // CSP-safe capture stub

    const doc =
        head || ctx.lang || ctx.dir
            ? ["<!doctype html>", `<html${ctx.lang ? ` lang="${attr(ctx.lang)}"` : ""}${ctx.dir ? ` dir="${attr(ctx.dir)}"` : ""}>`, "<head>", head, "</head>", "<body>", html, payload, boot, "</body></html>"].join("")
            : // Fragment mode (return the HTML as-is and let caller place head/payload)
              html;

    return {
        html: doc,
        head: head || undefined,
        css: css || undefined,
        data: ctx.data || undefined,
    };
}

/**
 * Progressive streaming renderer (Node core Readable + WHATWG ReadableStream).
 * Head and critical CSS flush first; respects backpressure naturally via async iterator.
 * @param {any} view
 * @param {SSROptions} [options]
 * @returns {Promise<{ node: any, web: ReadableStream, abortController: AbortController }>}
 */
export async function renderToStream(view, options = {}) {
    const ctx = normalizeOptions(options);
    const abortController = new AbortController();

    // Build all static head bits eagerly (small and deterministic).
    const headStr = buildHead(ctx, /*css*/ "");
    const payloadStr = serializeData(ctx);
    const bootStr = buildCaptureBootstrap(ctx);

    // We may need Node's stream only on Node; import lazily to keep the module browserable.
    const Readable = await importNodeReadable();

    // Async generator that yields chunks cooperatively.
    async function* chunks() {
        yield "<!doctype html>";
        yield `<html${ctx.lang ? ` lang="${attr(ctx.lang)}"` : ""}${ctx.dir ? ` dir="${attr(ctx.dir)}"` : ""}>`;
        yield "<head>";
        if (headStr) yield headStr;

        // If inlineCriticalCss is requested, extract now and inline before body.
        let bodyHtml = "";
        if (isLegacyFactory(view)) {
            bodyHtml = legacyRender(view, ctx);
        } else {
            const rendered = toHtml(view, ctx);
            const { html, css } = extractScopedCss(rendered, view && view.name ? String(view.name) : "rnr");
            bodyHtml = html;
            if (ctx.inlineCriticalCss && css) {
                yield `<style data-rnr-critical>${css}</style>`;
            } else {
                // caller may want css separately; we skip inlining here
            }
        }

        yield "</head><body>";

        // Yield body in slices to avoid long tasks (backpressure-aware for Node; cooperative for web)
        const sliceSize = 16 * 1024; // 16KB slices
        for (let i = 0; i < bodyHtml.length; i += sliceSize) {
            if (abortController.signal.aborted) return;
            yield bodyHtml.slice(i, i + sliceSize);
            // Yield to the loop between big chunks
            // (microtask — aligns with our default policy; idle/raf can be added if needed)
            /* eslint-disable no-await-in-loop */
            await Promise.resolve();
            /* eslint-enable no-await-in-loop */
        }

        // Emit bootstrap + data at the end of body so paints are not delayed.
        yield payloadStr;
        yield bootStr;
        yield "</body></html>";
    }

    // Node core stream (if available)
    const node = Readable ? Readable.from(chunks(), { encoding: "utf8" }) : null;

    // WHATWG ReadableStream (edge runtimes, workers)
    const web = new ReadableStream({
        start(controller) {
            const enc = new TextEncoder();
            (async () => {
                try {
                    for await (const c of chunks()) {
                        if (abortController.signal.aborted) break;
                        controller.enqueue(enc.encode(c));
                    }
                    controller.close();
                } catch (e) {
                    try {
                        controller.error(e);
                    } catch {}
                }
            })();
        },
        cancel() {
            try {
                abortController.abort();
            } catch {}
        },
    });

    return { node, web, abortController };
}

/**
 * SSR helper: wrap server-rendered HTML into a Web Component island, with embedded
 * initial props/state for client-side hydration.
 *
 * This pairs with `readSSRPayload()` in the web component runtime, enabling:
 *   - server: <rn-foo>...html...</rn-foo>
 *   - client: upgrade + bind directives in-place (no rerender)
 *
 * @param {string} tag Custom element tag (must include a dash), e.g. "rn-counter"
 * @param {string} [innerHTML] Already-rendered HTML for inside the component
 * @param {{
 *   props?: any,
 *   state?: any,
 *   attrs?: Record<string, any>,
 *   id?: string,
 *   hydrate?: boolean,
 *   shadow?: boolean | { mode?: 'open'|'closed', rootAttr?: string },
 * }} [options]
 */
export function renderWebComponentToString(tag, innerHTML = "", options = {}) {
    const t = String(tag || "").trim();
    if (!t || t.indexOf("-") === -1) throw new Error(`[ssr] Web component tag must contain a dash: ${t}`);

    const hydrate = options.hydrate !== false;
    const attrs = Object.assign({}, options.attrs || null);
    if (options.id) attrs.id = String(options.id);
    if (hydrate && attrs["data-rnr-ssr"] === undefined) attrs["data-rnr-ssr"] = "";

    const attrsStr = Object.keys(attrs || {}).reduce((s, k) => {
        const v = attrs[k];
        if (v === false || v == null) return s;
        if (v === true || v === "") return s + ` ${k}`;
        return s + ` ${k}="${attr(v)}"`;
    }, "");

    const payload = { props: options.props || {}, state: options.state || null };
    const json = safeSerializeJSON(payload);
    const payloadScript = hydrate ? `<script type="application/json" data-rnr-props>${json}</script>` : "";

    const shadowOpt = options.shadow;
    const useShadow = !!shadowOpt;
    if (useShadow) {
        const mode = typeof shadowOpt === "object" && shadowOpt.mode ? String(shadowOpt.mode) : "open";
        const rootAttr =
            typeof shadowOpt === "object" && typeof shadowOpt.rootAttr === "string" && /^[a-zA-Z][\w:-]*$/.test(shadowOpt.rootAttr)
                ? shadowOpt.rootAttr
                : "data-rnr-root";
        const rootAttrStr = rootAttr === "data-rnr-root" ? "data-rnr-root" : rootAttr;
        return `<${t}${attrsStr}><template shadowrootmode="${attr(mode)}"><div ${rootAttrStr}>${innerHTML}</div></template>${payloadScript}</${t}>`;
    }

    return `<${t}${attrsStr}>${innerHTML}${payloadScript}</${t}>`;
}

// ─────────────────────────────────────────────────────────────────────────────
// Public API — client side (browser ESM)
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Minimal, attach‑in‑place hydration.
 * - Respects our cooperative schedulers.
 * - Hydrates islands lazily (dynamic import) and replays buffered events in order.
 * - Never re-renders the full page; binds directives and events in place.
 * @param {Element|Document} root
 * @param {{
 *   islands?: Array<SSRIslands>,
 *   schedule?: 'microtask'|'raf'|'idle',
 *   webComponents?: boolean | {
 *     selector?: string,
 *     includeRoot?: boolean,
 *     batchSize?: number,
 *     waitForDefine?: boolean,
 *     timeoutMs?: number,
 *   },
 *   hydrateWebComponents?: boolean | {
 *     selector?: string,
 *     includeRoot?: boolean,
 *     batchSize?: number,
 *     waitForDefine?: boolean,
 *     timeoutMs?: number,
 *   },
 * }} [options]
 */
export function hydrate(root, options = {}) {
    // Launch asynchronously; don't block caller (void return).
    (async () => {
        const G = typeof globalThis !== "undefined" ? globalThis : window;
        const doc = /** @type {Document} */ (root && root.ownerDocument ? root.ownerDocument : typeof document !== "undefined" ? document : null);
        if (!doc) return;

        // Load cooperative tools lazily to keep this file small & browser-friendly.
        let deferEffects = (fn) => fn();
        try {
            const eff = await import("../libs/effect-shim.js");
            if (typeof eff.deferEffects === "function") deferEffects = eff.deferEffects; // coalesces effect waves
        } catch {}

        let deferDOM = null;
        try {
            const d = await import("../live/defer-dom.js");
            deferDOM = typeof d.deferDOM === "function" ? d.deferDOM : null;
        } catch {}

        // Compiler / (re)binder for directives/bindings (attach-in-place)
        let compileAll = null;
        try {
            const m = await import("../directives/compile-all.js");
            compileAll = m && (m.compileAll || m.default);
        } catch {}

        const dataEl = doc.getElementById("rnr-data");
        let payload = null;
        try {
            payload = dataEl ? JSON.parse(dataEl.textContent || "{}") : {};
        } catch {
            payload = {};
        }

        const islands = Array.isArray(options.islands) ? options.islands : payload && Array.isArray(payload.islands) ? payload.islands : [];

        // Hydrate the whole root first (fast) to attach static directives.
        const doHydrateRoot = async () => {
            if (!compileAll) return;
            if (deferDOM) {
                await deferDOM(doc, () => compileAll(root, { mode: options.schedule || "microtask" }), { rebootstrap: true });
            } else {
                compileAll(root, { mode: options.schedule || "microtask" });
            }
        };

        // Island loader + event replay
        const replay = G.__RNR && typeof G.__RNR.replayForRoot === "function" ? (sel) => G.__RNR.replayForRoot(sel) : () => {};

        const loadOneIsland = async (it) => {
            const target = doc.querySelector(it.selector);
            if (!target) return;
            // Mark for hydration (so capture stub knows which subtree to replay)
            if (!target.hasAttribute("data-rnr-hydrate")) target.setAttribute("data-rnr-hydrate", it.selector);

            // Lazy import the island module; call the most common hydrators if present.
            let mod = null;
                       try {
                mod = await import(/* @vite-ignore */ it.module);
            } catch {}
            return deferEffects(async () => {

                if (mod) {
                    if (typeof mod.hydrate === "function") {
                        await mod.hydrate(target, it.props || {});
                    } else if (typeof mod.mount === "function") {
                        await mod.mount(target, it.props || {});
                    } else if (typeof mod.default === "function") {
                        await mod.default(target, it.props || {});
                    } else {
                        // Fallback: just (re)bind directives under the island root
                        if (compileAll) compileAll(target, { mode: options.schedule || "microtask" });
                    }
                } else if (compileAll) {
                    compileAll(target, { mode: options.schedule || "microtask" });
                }
                replay(it.selector);
            });
        };

        // Hydration order: root first (fast), then islands (can be concurrent)
          // Hydration order: root first (fast), then islands (can be concurrent)
        await doHydrateRoot();
        await Promise.all(islands.map(loadOneIsland));

        // Deterministic upgrade pass for SSR Web Components (<rn-*>).
        // Enabled by default; disable with: hydrate(root, { webComponents: false })
        // const wcCfg = (options && options.webComponents === undefined) ? options.hydrateWebComponents : options.webComponents;

        // if (wcCfg !== false) {
        //     try {
        //         const wc = await import("../component/webComponent.js");
        //         const hydrateWc = wc && wc.hydrateWebComponents;

        //         if (typeof hydrateWc === "function") {
        //             const opt = wcCfg && typeof wcCfg === "object" ? wcCfg : {};
        //             const ret = hydrateWc(root, opt);
        //             if (ret && typeof ret.then === "function") await ret;
        //         }
        //     } catch {}
        // }
                // Deterministic upgrade pass for SSR Web Components (<rn-*>).
        // Enabled by default; disable with: hydrate(root, { webComponents: false })
        await maybeHydrateWebComponents(root, options);
    })();
}


// ─────────────────────────────────────────────────────────────────────────────
// Helpers (shared)
// ─────────────────────────────────────────────────────────────────────────────


async function maybeHydrateWebComponents(root, options) {
    // Enabled by default; disable with: hydrate(root, { webComponents: false })
    try {
        // Back-compat: allow `{ hydrateWebComponents: ... }` as the old option name.
        const o = options && typeof options === "object" ? options : {};
        const wcCfg = o.webComponents === undefined ? o.hydrateWebComponents : o.webComponents;

        if (wcCfg === false) return;

        const wc = await import("../component/webComponent.js");
        const hydrateWc = wc && wc.hydrateWebComponents;
        if (typeof hydrateWc !== "function") return;

        const opt = wcCfg && typeof wcCfg === "object" ? wcCfg : {};
        const ret = hydrateWc(root, opt);
        if (ret && typeof ret.then === "function") await ret;
    } catch {}
}

function isLegacyFactory(Factory) {
    return Factory && Factory.__rnr && typeof Factory.__setup === "function";
}

// Original minimal SSR path kept intact for legacy factories.
// NOTE: This preserves behavior (including scoped-CSS handling).
function legacyRender(Factory, { url = "/", props = {}, slots = {}, ctx = {} } = {}) {
    const meta = Factory.__rnr;
    const ssrSlots = normalizeSlots(slots);
    const sctx = {
        name: meta.name,
        id: "ssr",
        props,
        slots: ssrSlots,
        provide() {},
        use() {
            return undefined;
        },
        onMount() {},
        onUnmount() {},
        onError() {},
        emit() {},
        on() {
            return () => {};
        },
        schedule: (meta.options && meta.options.schedule) || "microtask",
        url,
    };
    let out = Factory.__setup(props, sctx);
    if (out && typeof out.then === "function") {
        out = ssrSlots.fallback ? ssrSlots.fallback() : "";
    }
    const { html, css } = extractScopedCss(out, meta.name);
    return css ? `<style data-rnr-scope="${escapeHtml(meta.name)}">${css}</style>${html}` : html;
}

function normalizeOptions(opt) {
    const o = Object.assign(
        {
            url: "/",
            headers: {},
            lang: "",
            dir: "",
            meta: [],
            links: [],
            preloads: [],
            nonce: "",
            inlineCriticalCss: false,
            data: {},
            islands: [],
        },
        opt || {}
    );
    return o;
}

function toHtml(view, ctx) {
    if (view == null) return "";
    if (typeof view === "string") return view;
    if (typeof view === "function") {
        const v = safeCall(() => view(ctx));
        return v == null ? "" : String(v);
    }
    return String(view);
}

function extractScopedCssss(v, scopeName) {
    let html = v == null ? "" : String(v);
    // pull out <style scoped>…</style> into CSS text, then scope it
    const m = html.match(/<style\s+scoped[^>]*>([\s\S]*?)<\/style>/gi);
    let cssText = "";
    if (m && m.length) {
        for (const s of m) {
            const body = (s.match(/<style[^>]*>([\s\S]*?)<\/style>/i) || [, ""])[1];
            cssText += body;
        }
        html = html.replace(/<style\s+scoped[^>]*>[\s\S]*?<\/style>/gi, "");
        const scoped = scopeCssForSSR(cssText, scopeName);
        return { html, css: scoped.cssText || "" };
    }
    return { html, css: "" };
}

function buildHead(ctx, cssInline) {
    const parts = [];
    parts.push('<meta charset="utf-8">');
    parts.push('<meta name="viewport" content="width=device-width, initial-scale=1">');

    if (Array.isArray(ctx.meta)) {
        for (const m of ctx.meta) {
            if (typeof m === "string") parts.push(m);
            else if (m && typeof m === "object") {
                const attrs = Object.keys(m)
                    .map((k) => `${k}="${attr(m[k])}"`)
                    .join(" ");
                parts.push(`<meta ${attrs}>`);
            }
        }
    }
    if (Array.isArray(ctx.links)) {
        for (const l of ctx.links) {
            const attrs = Object.keys(l || {})
                .map((k) => `${k}="${attr(l[k])}"`)
                .join(" ");
            parts.push(`<link ${attrs}>`);
        }
    }
    if (Array.isArray(ctx.preloads)) {
        for (const p of ctx.preloads) {
            const attrs = Object.keys(p || {})
                .map((k) => `${k}="${attr(p[k])}"`)
                .join(" ");
            parts.push(`<link rel="preload" ${attrs}>`);
            if (p.as === "script" && p.href) {
                // also emit modulepreload for ESM islands
                parts.push(`<link rel="modulepreload" href="${attr(p.href)}">`);
            }
        }
    }
    // if (ctx.inlineCriticalCss && cssInline) {
    //     parts.push(`<style data-rnr-critical>${cssInline}</style>`);
    // }
     if (ctx.inlineCriticalCss && cssInline) {
   parts.push(`<style data-rn-critical>${cssInline}</style>`);
 }
    return parts.join("");
}

function serializeData(ctx) {
    const data = Object.assign({}, ctx.data || {}, ctx.islands && ctx.islands.length ? { islands: ctx.islands } : {});
    const json = typeof ctx.serialize === "function" ? String(ctx.serialize(data)) : safeSerializeJSON(data);
    return `<script type="application/json" id="rnr-data"${ctx.nonce ? ` nonce="${attr(ctx.nonce)}"` : ""}>${json}</script>`;
}

/**
 * CSP-safe inline capture stub to buffer user events until islands hydrate.
 * The heavy hydrator lives in ESM (this module's hydrate()).
 */
function buildCaptureBootstrap(ctx) {
    // Tiny, no network, nonce'd.
    const code = `(function(){try{
    var W=typeof globalThis!=='undefined'?globalThis:window;
    var D=document;
    var Q=[];                       // queued serialized events
     var REPLAYING=false;            // guard against capturing synthetic events during replay
    var EV=['click','input','change','submit','keydown','keyup','pointerdown','pointerup'];
    function selFor(el){
      if(!el||!el.getAttribute) return '';
      var id=el.getAttribute('id'); if(id) return '#'+id;
      var nm=el.getAttribute('name'); if(nm) return el.tagName.toLowerCase()+'[name="'+nm.replace(/"/g,'\\"')+'"]';
      var cls=el.className&&typeof el.className==='string'?('.'+el.className.trim().split(/\\s+/).join('.')):'';
      return el.tagName?el.tagName.toLowerCase()+cls:'';
    }
    function serialize(e){
      var t=e.target;
      var r={t:e.type,p:[],v:null};
      for(var n=t;n&&n!==D;n=n.parentNode){
        var s=selFor(n); if(s) r.p.push(s);
        if(n.hasAttribute && n.hasAttribute('data-rnr-hydrate')) break; // bound inside island root
      }
      try{ if(t && ('value' in t)) r.v=t.value; }catch(_){}
      return r;
    }
    function pathFind(root, p){
      if(!root||!p||!p.length) return null;
      var cur=root; var i=p.length-1; // walk from inner -> outward target under root
      for(;i>=0;i--){
        var list=(cur.matches && cur.matches(p[i]))?[cur]:Array.prototype.slice.call(cur.querySelectorAll(p[i]));
        if(!list||list.length===0) return null;
        cur=list[0];
      }
      return cur;
    }
    EV.forEach(function(n){
      D.addEventListener(n,function(e){
        if(!e||!e.target) return;
        if(REPLAYING===true) return; // ← prevent recursion
        // only buffer events that happen inside an island subtree
        var node=e.target;
        while(node && node!==D){
          if(node.hasAttribute && node.hasAttribute('data-rnr-hydrate')) { Q.push(serialize(e)); break; }
          node=node.parentNode;
        }
      },{capture:true,passive:true});
    });
    W.__RNR=W.__RNR||{};
    W.__RNR.replayForRoot=function(sel){
      try{
              if(REPLAYING===true) return;
        REPLAYING=true;
        var root=D.querySelector(sel);
        if(!root) return;
        var left=[];
        for(var i=0;i<Q.length;i++){
          var rec=Q[i];
          var el=pathFind(root,rec.p);
          if(!el) { left.push(rec); continue; }
          if(rec.t==='click' && el.click) el.click();
          else if((rec.t==='input'||rec.t==='change') && ('value' in el)){
            try{ el.value=rec.v; }catch(_){}
            try{ el.dispatchEvent(new Event(rec.t,{bubbles:true})); }catch(_){}
          } else {
            try{ el.dispatchEvent(new Event(rec.t,{bubbles:true})); }catch(_){}
          }
        }
        Q=left; // keep any unreplayed (e.g., still not mounted)
      }catch(_){}
       finally{ REPLAYING=false; }
    };
  }catch(_){}})();`;

    return `<script${ctx.nonce ? ` nonce="${attr(ctx.nonce)}"` : ""}>${code}</script>`;
}

// Attr escaping (quotes + specials)
function attr(v) {
    const s = String(v == null ? "" : v);
    return s.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

function safeSerializeJSON(obj) {
    const json = JSON.stringify(obj == null ? {} : obj);
    // Prevent </script> and other breakers
    return json
        .replace(/</g, "\\u003c")
        .replace(/-->/g, "--\\u003e")
        .replace(/\u2028/g, "\\u2028")
        .replace(/\u2029/g, "\\u2029");
}

function safeCall(fn) {
    try {
        return fn();
    } catch {
        return "";
    }
}

function normalizeSlots(slots) {
    const out = Object.create(null);
    if (!slots) return out;
    Object.keys(slots).forEach((k) => {
        const v = slots[k];
        out[k] = typeof v === "function" ? () => String(v()) : () => String(v);
    });
    return out;
}

// Lazy Node import so browser can still import this module for `hydrate()`.
async function importNodeReadable() {
    try {
        const m = await import("node:stream");
        return (m && (m.Readable || (m.default && m.default.Readable))) || null;
    } catch {
        return null;
    }
}

// ─────────────────────────────────────────────────────────────────────────────
// Tiny IIFE attach for browsers that just want hydrate() as a global.
// This does NOT add any new global singletons on Node.
// ─────────────────────────────────────────────────────────────────────────────
(function attachGlobal() {
    try {
        const g = typeof window !== "undefined" ? window : typeof globalThis !== "undefined" ? globalThis : null;
        if (!g) return;
        g.RawNodeReactiveSSR = g.RawNodeReactiveSSR || {};
        if (typeof g.RawNodeReactiveSSR.hydrate !== "function") g.RawNodeReactiveSSR.hydrate = hydrate;
    } catch {}
})();
