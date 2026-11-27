

'use strict';

// resources/assets/js/reactive/isomorphic/server/createBladeSsrRenderer.js
/**
 * Server-side isomorphic renderer:
 * - SSR Blade via Rawnode View IR compiler (hydrate markers on)
 * - Inject __RAWNODE_STATE__ with ctx (including ctx.__rn.module)
 * - Provide helper to serve view hydrate modules (RawView.clientModule)
 *
 * NOTE: Adjust the import path to RawView to match your monorepo layout.
 */
import { serializeState } from "../../ssr/serializeState.js";

import * as fs from "node:fs/promises";
import * as path from "node:path";



function _escapeAttr(v) {
  return String(v)
    .replace(/&/g, "&amp;")
    .replace(/"/g, "&quot;")
    .replace(/</g, "&lt;");
}

function _injectBeforeBodyClose(html, injection) {
  const close = html.lastIndexOf("</body>");
  if (close !== -1) {
    return html.slice(0, close) + injection + html.slice(close);
  }
  return html + injection;
}


function _injectBeforeHeadClose(html, injection) {
  const close = html.lastIndexOf("</head>");
  if (close !== -1) {
    return html.slice(0, close) + injection + html.slice(close);
  }
  // Fallback: if template has no <head>, inject before </body> (best-effort)
  return _injectBeforeBodyClose(html, injection);
}


// --- Modulepreload dependency graph expansion (optional) ---
// Bounded cache, partitioned by public root and scan constraints.
const __MODULEPRELOAD_GRAPH_CACHE = new Map();

function _stripQueryHash(href) {
  const s = String(href || "");
  const q = s.indexOf("?");
  const h = s.indexOf("#");
  let end = s.length;
  if (q !== -1) end = Math.min(end, q);
  if (h !== -1) end = Math.min(end, h);
  return s.slice(0, end);
}

function _isProbablyLocalModuleHref(href) {
  if (typeof href !== "string" || !href) return false;
  if (href.startsWith("http://") || href.startsWith("https://") || href.startsWith("//")) return false;
  if (!href.startsWith("/")) return false;
  // Only attempt to scan common JS module extensions
  return /\.(mjs|js|jsx|ts|tsx)(\?|#|$)/.test(href);
}

function _resolveImportToHref(spec, baseHref) {
  if (!spec || typeof spec !== "string") return null;

  // Skip schemes / externals / bare imports
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(spec)) return null; // e.g. node:, data:, https:
  if (spec.startsWith("//")) return null;

  if (spec.startsWith("/")) return spec;

  // relative
  if (spec.startsWith(".")) {
    try {
      const base = "http://local" + _stripQueryHash(baseHref);
      const u = new URL(spec, base);
      return u.pathname + u.search;
    } catch {
      return null;
    }
  }

  // bare import like "react" (bundler-resolved) => can't scan without manifest
  return null;
}

function _extractImportSpecifiers(code) {
  const out = new Set();
  const s = String(code || "");

  // import ... from "x"  |  export ... from "x"  |  export * from "x"
  const re1 = /(?:^|[^.\w$])(?:import|export)\s+(?:[\s\S]*?\sfrom\s*)?["']([^"']+)["']/g;
  // import("x")
  const re2 = /(?:^|[^.\w$])import\s*\(\s*["']([^"']+)["']\s*\)/g;

  let m;
  while ((m = re1.exec(s))) out.add(m[1]);
  while ((m = re2.exec(s))) out.add(m[1]);

  return Array.from(out);
}

function _hrefToPublicFile(href, publicRootAbs) {
  const clean = _stripQueryHash(href);
  if (!clean.startsWith("/")) return null;

  // Ensure '/x' becomes relative; prevents path.resolve treating it as absolute FS path
  const full = path.resolve(publicRootAbs, "." + clean);

  // Prevent traversal: must stay within publicRootAbs
  if (full !== publicRootAbs && !full.startsWith(publicRootAbs + path.sep)) return null;
  return full;
}

async function _scanImportDepsFromDisk(href, opts) {
  const {
    publicRootAbs,
    maxBytes = 250_000,
    cacheTtlMs = 60_000,
  } = opts || {};

  if (!publicRootAbs) return [];
  if (!_isProbablyLocalModuleHref(href)) return [];

  const now = Date.now();
  const cacheKey = JSON.stringify([path.resolve(publicRootAbs), href, maxBytes]);
  const cached = __MODULEPRELOAD_GRAPH_CACHE.get(cacheKey);
  if (__MODULEPRELOAD_GRAPH_CACHE.size >= 1000) __MODULEPRELOAD_GRAPH_CACHE.delete(__MODULEPRELOAD_GRAPH_CACHE.keys().next().value);
  if (cached && (now - cached.at) < cacheTtlMs) return cached.deps;

  const fp = _hrefToPublicFile(href, publicRootAbs);
  if (!fp) return [];

  try {
    const realRoot = await fs.realpath(publicRootAbs);
    const realFile = await fs.realpath(fp);
    if (realFile !== realRoot && !realFile.startsWith(realRoot + path.sep)) return [];
    const st = await fs.stat(realFile);
    if (st.size > maxBytes) {
      __MODULEPRELOAD_GRAPH_CACHE.set(cacheKey, { deps: [], at: now });
      return [];
    }
    const code = await fs.readFile(realFile, "utf8");
    const specs = _extractImportSpecifiers(code);

    const deps = [];
    for (const spec of specs) {
      const resolved = _resolveImportToHref(spec, href);
      if (resolved) deps.push(resolved);
    }

    __MODULEPRELOAD_GRAPH_CACHE.set(cacheKey, { deps, at: now });
    return deps;
  } catch {
    // unreadable / missing => just skip
    __MODULEPRELOAD_GRAPH_CACHE.set(cacheKey, { deps: [], at: now });
    return [];
  }
}

// Mutates preloadSet in-place by adding transitive deps (BFS)
async function _expandModulepreloadGraph(preloadSet, opts) {
  const {
    publicRoot,
    manifest = null,
    depth = 2,
    maxModules = 200,
    maxBytes = 250_000,
  } = opts || {};

  const publicRootAbs = publicRoot ? path.resolve(String(publicRoot)) : null;

  const seen = new Set(preloadSet);
  const q = Array.from(preloadSet).map((href) => ({ href, d: 0 }));

  while (q.length) {
    const { href, d } = q.shift();
    if (d >= depth) continue;
    if (seen.size >= maxModules) return;

    let deps = null;

    if (manifest && typeof manifest === "object") {
      deps = manifest[href] || manifest[_stripQueryHash(href)] || null;
    }

    if (!deps) {
      deps = await _scanImportDepsFromDisk(href, { publicRootAbs, maxBytes });
    }

    if (!Array.isArray(deps)) continue;

    for (const dep of deps) {
      if (!dep) continue;
      if (seen.has(dep)) continue;
      seen.add(dep);
      preloadSet.add(dep);
      if (seen.size >= maxModules) return;
      q.push({ href: dep, d: d + 1 });
    }
  }
}

// --- Event capture + replay bootstrap, scoped to islands ---
function _buildIslandCaptureBootstrap({ nonce } = {}) {
  const n = nonce ? ` nonce="${_escapeAttr(nonce)}"` : "";
  return `<script${n}>(function(){try{
var W=window;
var cap=W.__RNR=W.__RNR||{};
if(cap.__islandsCaptureInstalled)return;
cap.__islandsCaptureInstalled=true;

var Q=cap.queue=cap.queue||[];
var DONE=cap.done=cap.done||{};
var REPLAYING=false;

function findRoot(el){
  while(el&&el!==document){
    if(el.nodeType===1&&el.hasAttribute&&(el.hasAttribute("data-rnr-island")||el.hasAttribute("data-rnr-hydrate")))return el;
    el=el.parentElement;
  }
  return null;
}
function islandIdOf(root){
  try{return root&&root.getAttribute?root.getAttribute("data-rnr-island"):null;}catch(e){return null;}
}
function pathOf(el,root){
  var p=[];
  while(el&&el!==root){
    var parent=el.parentElement;
    if(!parent)break;
    var kids=parent.children;
    var idx=-1;
    for(var i=0;i<kids.length;i++){if(kids[i]===el){idx=i;break;}}
    if(idx<0)break;
    p.push(idx);
    el=parent;
  }
  return p;
}
function resolve(root,p){
  var el=root;
  for(var i=p.length-1;i>=0;i--){
    if(!el||!el.children)return null;
    var idx=p[i];
    if(idx<0||idx>=el.children.length)return null;
    el=el.children[idx];
  }
  return el;
}
function serialize(ev){
  var t=ev.target;
  if(!t||t.nodeType!==1)return null;
  var root=findRoot(t);
  if(!root)return null;

  var island=islandIdOf(root);
  var rootSel=null;
  try{rootSel=root.getAttribute("data-rnr-hydrate")||null;}catch(e){rootSel=null;}

  // Only record if this is an island-ish region
  if(!island&&!rootSel)return null;
  if(island&&DONE[island])return null;

  return {type:ev.type,island:island,root:rootSel,path:pathOf(t,root),ts:Date.now()};
}
function capture(ev){
  if(REPLAYING)return;
  var pkt=serialize(ev);
  if(!pkt)return;
  Q.push(pkt);
  if(Q.length>200)Q.shift();
}

document.addEventListener("pointerdown",capture,true);
document.addEventListener("click",capture,true);
document.addEventListener("submit",capture,true);

function replayInto(root,match){
  if(!root)return 0;
  REPLAYING=true;
  var remaining=[];
  var count=0;
  for(var i=0;i<Q.length;i++){
    var pkt=Q[i];
    if(!pkt||!match(pkt)){remaining.push(pkt);continue;}
    var target=resolve(root,pkt.path||[]);
    if(target){
      try{
        var ev;
        if(pkt.type==="click"||pkt.type==="pointerdown")ev=new MouseEvent(pkt.type,{bubbles:true,cancelable:true});
        else ev=new Event(pkt.type,{bubbles:true,cancelable:true});
        target.dispatchEvent(ev);
        count++;
      }catch(e){}
    }
  }
  Q.length=0;
  for(var j=0;j<remaining.length;j++)Q.push(remaining[j]);
  REPLAYING=false;
  return count;
}

function escAttr(v){
  try{
    if(W.CSS&&CSS.escape)return CSS.escape(String(v));
  }catch(e){}
  return String(v).replace(/\\\\/g,"\\\\\\\\").replace(/"/g,'\\\\"');
}

cap.replayForIsland=function(islandId){
  try{
    islandId=String(islandId||"");
    if(!islandId)return 0;
    var root=document.querySelector('[data-rnr-island="'+escAttr(islandId)+'"]');
    if(!root)return 0;
    DONE[islandId]=true;
    return replayInto(root,function(pkt){return pkt&&pkt.island===islandId;});
  }catch(e){return 0;}
};

cap.replayForRoot=function(selector){
  try{
    selector=String(selector||"");
    if(!selector)return 0;
    var root=document.querySelector(selector);
    if(!root)return 0;
    var id=islandIdOf(root);
    if(id)return cap.replayForIsland(id);
    var rootSel=null;
    try{rootSel=root.getAttribute("data-rnr-hydrate")||selector;}catch(e){rootSel=selector;}
    return replayInto(root,function(pkt){return pkt&&pkt.root===rootSel;});
  }catch(e){return 0;}
};

}catch(e){}})();</script>`;
}





function _sanitizeViewName(name) {
  let s = String(name || "").trim();
  // allow nested views like "pages/home" or "pages.home"
  if (!s) throw new Error("View name is required");

  // windows slashes -> forward slashes
  s = s.replace(/\\/g, "/");

  // dot-notation -> nested dirs
  s = s.replace(/\./g, "/");

  // collapse repeated slashes + trim edges
  s = s.replace(/\/+/g, "/").replace(/^\/+|\/+$/g, "");

  // resolve "." and ".." safely (no traversal)
  const parts = [];
  for (const seg of s.split("/")) {
    if (!seg || seg === ".") continue;
    if (seg === "..") {
      parts.pop();
      continue;
    }
    parts.push(seg);
  }
  s = parts.join("/");

  // allow only conservative chars
  if (!/^[A-Za-z0-9_\/-]+$/.test(s)) {
    throw new Error("Invalid viewName");
  }

  return s;
}


export function createBladeSsrRenderer({
  RawView: RawViewClass = null,
  viewRoot = "resources/views",
  moduleBaseUrl = "/__rnv__/views",
  bootModuleUrl = "/__rnr__/boot.js",
  compiler = "ir-dom",
  hydrate = true,
  cache,

  // --- NEW (optional) ---
  // Only used when preloadGraph=true and we can read the bundled modules from disk.
  publicRoot = process.cwd() + "/public",
  preloadGraph = false,
  preloadGraphDepth = 2,
  preloadGraphMaxModules = 200,
  preloadGraphMaxBytes = 250_000,
  // Optional: { "/build/islands/A.mjs": ["/build/islands/chunk1.mjs", ...], ... }
  preloadManifest = null,
} = {}) {

  const ViewConstructor = RawViewClass || globalThis.RawView || globalThis.RawnodeView?.RawView;
  if (typeof ViewConstructor !== "function") {
    throw new Error("[createBladeSsrRenderer] RawView constructor is required. Pass { RawView } from the RawNode View module.");
  }
  const view = new ViewConstructor({ root: viewRoot, cache, compiler, hydrate });

  async function getViewModule(viewName) {
    const safe = _sanitizeViewName(viewName);
    // RawView owns compilation caching and dependency invalidation. A second
    // name-only cache here would permanently hide changed templates.
    return await view.clientModule(safe);
  }

  async function renderPage({
    viewName,
    props = {},
    client = null, // optional client controller module path
    nonce = null,
    status = 200,
    signals = {},
    routerState = {},
  } = {}) {
    const safeView = _sanitizeViewName(viewName);

        const ctx = {
      ...props,
      __rn: {
        view: safeView,
        module: `${moduleBaseUrl}/${safeView}.rnv.js`,
        client,
        islands: [],
        preloads: [],
      },
    };


  


        // Defaults so @island() can record metadata during render
    if (!ctx.__rn) ctx.__rn = {};
    if (!Array.isArray(ctx.__rn.islands)) ctx.__rn.islands = [];
    if (!Array.isArray(ctx.__rn.preloads)) ctx.__rn.preloads = [];


   

        let html = await view.render(safeView, ctx, { compiler, hydrate });


    const rn = (ctx && ctx.__rn) ? ctx.__rn : {};
    const preloadSet = new Set();

    if (rn && rn.module) preloadSet.add(String(rn.module));
    if (bootModuleUrl) preloadSet.add(String(bootModuleUrl));

    // Explicit collected preloads (e.g. @island pushed into rn.preloads)
    if (rn && Array.isArray(rn.preloads)) {
      for (const p of rn.preloads) {
        if (p == null) continue;
        const href = (p && typeof p === "object") ? (p.href || p.src || p.module || p.url) : p;
        if (href) preloadSet.add(String(href));
      }
    }

    // Island modules + any explicit preloads on islands
    if (rn && Array.isArray(rn.islands)) {
      for (const isl of rn.islands) {
        if (!isl || typeof isl !== "object") continue;
        if (isl.module) preloadSet.add(String(isl.module));
        const extra = isl.preload || isl.preloads || isl.modulepreload || null;
        if (Array.isArray(extra)) {
          for (const p of extra) {
            if (p == null) continue;
            const href = (p && typeof p === "object") ? (p.href || p.src || p.module || p.url) : p;
            if (href) preloadSet.add(String(href));
          }
        }
      }
    }

    // Optional: expand to transitive dependencies (when you control bundling)
    if (preloadGraph) {
      try {
        await _expandModulepreloadGraph(preloadSet, {
          publicRoot,
          manifest: preloadManifest,
          depth: preloadGraphDepth,
          maxModules: preloadGraphMaxModules,
          maxBytes: preloadGraphMaxBytes,
        });
      } catch (e) {
        console.warn("[createBladeSsrRenderer] preload graph expand failed:", e);
      }
    }

    // Inject <link rel="modulepreload"> into <head>
    if (preloadSet.size) {
      const links = Array.from(preloadSet)
        .filter(Boolean)
        .sort()
        .map((href) => `<link rel="modulepreload" href="${_escapeAttr(href)}">`)
        .join("");
      html = _injectBeforeHeadClose(html, links);
    }

    // 1) Capture early events inside islands only (click/pointerdown/submit), then replay post-hydrate
    const captureTag = (rn && Array.isArray(rn.islands) && rn.islands.length)
      ? _buildIslandCaptureBootstrap({ nonce })
      : "";

    // 2) State + boot
    const stateTag = serializeState(ctx, { id: "__RAWNODE_STATE__", nonce, signals, router: routerState });
    const bootTag = bootModuleUrl
      ? `<script type="module"${nonce ? ` nonce="${_escapeAttr(nonce)}"` : ""} src="${_escapeAttr(bootModuleUrl)}"></script>`
      : "";

    const injected = _injectBeforeBodyClose(html, captureTag + stateTag + bootTag);

    return {
      status,
      headers: { "content-type": "text/html; charset=utf-8" },
      body: injected,
    };

  }

  return {
    view,
    renderPage,
    getViewModule,
  };
}
