

// resources/assets/js/reactive/isomorphic/hydrateBladeView.js
/**
 * Rawnode Reactive ↔ Rawnode View isomorphic bridge.
 *
 * Expects server to include ctx.__rn = {
 *   view:   "home",
 *   module: "/__rnv__/views/home.rnv.js",
 *   client: "/build/controllers/HomeController.client.js" // optional
 * }
 *
 * The view module may export createBindings(ctx), bindings, or the legacy
 * hydrate(root, ctx, Reactive). Compiled binding modules use an injected View
 * runtime; its returned cleanup can be captured by a host-owned wrapper.
 */

import { compileAll } from "../directives/compile-all.js";
import { applyDirectivesTree } from "../directives/directives.js";
import {
  IsomorphicBladeEngine,
  hydrateIsomorphicView,
  validateBladeTemplate,
  normalizeViewHtml,
  BladeDiagnosticError,
  RAWGO_VIEW_CONTRACT_VERSION,
  PortableMoney,
  revivePortableState,
  encodePortableValue,
  renderMarkdownHtml,
  StatePrecedenceCoordinator,
  STATE_TIERS,
} from "./IsomorphicBladeEngine.js";

export {
  IsomorphicBladeEngine,
  hydrateIsomorphicView,
  validateBladeTemplate,
  normalizeViewHtml,
  BladeDiagnosticError,
  RAWGO_VIEW_CONTRACT_VERSION,
  PortableMoney,
  revivePortableState,
  encodePortableValue,
  renderMarkdownHtml,
  StatePrecedenceCoordinator,
  STATE_TIERS,
};

const __RN_JS_MODULE_MIME = /^(?:text|application)\/(?:javascript|ecmascript|x-javascript)(?:\s*;|$)/i;

const hydrationOwners = new WeakMap();
function hydrationOwner(root) {
  let owner = hydrationOwners.get(root);
  if (!owner) hydrationOwners.set(root, owner = { generation: 0, handle: null, closing: null, islandCleanups: new Set() });
  return owner;
}
async function releaseHandle(handle) {
  if (typeof handle === 'function') await handle();
  else if (typeof handle?.dispose === 'function') await handle.dispose();
  else if (typeof handle?.close === 'function') await handle.close();
}
function releaseOwner(owner) {
  if (owner.closing) return owner.closing;
  const handle = owner.handle;
  owner.handle = null;
  const islandCleanups = [...(owner.islandCleanups || [])];
  owner.islandCleanups?.clear?.();
  if (!handle && !islandCleanups.length) return Promise.resolve();
  const pending = (async () => {
    for (const cleanup of islandCleanups) { try { await releaseHandle(cleanup); } catch {} }
    if (handle) await releaseHandle(handle);
  })();
  owner.closing = pending;
  return pending.finally(() => { if (owner.closing === pending) owner.closing = null; });
}

/** Dispose a compiled/legacy module scope retained by hydrateBladeView. */
export async function disposeBladeView(root) {
  const owner = hydrationOwners.get(root);
  if (!owner) return;
  owner.generation++;
  await releaseOwner(owner);
}

function __rnJoinModuleUrl(base, viewName) {
  const root = String(base || "").trim().replace(/\/+$/, "");
  const view = String(viewName || "").trim().replace(/^\/+/, "");
  return root && view ? `${root}/${view}.rnv.js` : null;
}

async function __rnCanImportHydrationModule(url) {
  const value = String(url || "");
  if (!value) return false;
  if (/^(?:data|blob):/i.test(value)) return true;
  if (typeof fetch !== "function") return true;

  try {
    const response = await fetch(value, {
      method: "HEAD",
      credentials: "same-origin",
      cache: "no-store",
      redirect: "error",
      headers: {
        Accept: "text/javascript, application/javascript;q=0.9, */*;q=0.1",
      },
    });

    if (!response.ok) return false;
    const contentType = response.headers.get("content-type") || "";
    return __RN_JS_MODULE_MIME.test(contentType);
  } catch {
    return false;
  }
}

async function __rnHydrateDirectiveTree(root, ctx) {
  let hydrated = false;

  try {
    if (typeof compileAll === "function") {
      compileAll(root, ctx);
      hydrated = true;
    }
  } catch (error) {
    console.warn("[hydrateBladeView] compileAll fallback failed:", error);
  }

  try {
    if (typeof applyDirectivesTree === "function") {
      applyDirectivesTree(root, ctx);
      hydrated = true;
    }
  } catch (error) {
    console.warn("[hydrateBladeView] directive-tree fallback failed:", error);
  }

  return hydrated;
}

export function getPageMeta(ctx) {
  if (!ctx || typeof ctx !== "object") return null;
  const rn = ctx.__rn || ctx.__rawnode || ctx.__raw || null;
  if (!rn || typeof rn !== "object") return null;
  return rn;
}

export async function ensureViewRuntimeLoaded({ viewRuntime, runtimeUrl, loadModule = (url) => import(url) } = {}) {
  if (viewRuntime) return true;
  const g = typeof globalThis !== "undefined" ? globalThis : window;
  if (g.RawnodeViewRuntime) return true;

  // Don’t attempt to load DOM runtime on the server.
  if (typeof document === "undefined") return false;

  runtimeUrl ||= g.__RAWNODE_VIEW_RUNTIME_URL__ || g.RawnodeViewRuntimeUrl || null;
  if (!runtimeUrl) return false;
  await loadModule(runtimeUrl);
  return !!g.RawnodeViewRuntime;
}

export async function hydrateBladeView({
  root,
  ctx,
  Reactive,
  artifact = null,
  template = null,
  expectedRevision = null,
  formRoot = null,
  bindFormNames = false,
  moduleUrl,
  moduleBase = null,
  viewRuntime = null,
  runtimeUrl = null,
  loadModule = null,
  strict: strictOption,
  hydrationOptions = {},
  onHydrated = null,
} = {}) {
  if (!root) throw new Error("[hydrateBladeView] root is required");
  const owner = hydrationOwner(root);
  const generation = ++owner.generation;
  await releaseOwner(owner);
  if (owner.generation !== generation) return false;
  const retain = async (handle) => {
    if (owner.generation !== generation) { await releaseHandle(handle); return false; }
    owner.handle = handle || null;
    try { if (onHydrated) await onHydrated(handle); }
    catch (error) { if (owner.handle === handle) await disposeBladeView(root); throw error; }
    return owner.generation === generation;
  };

  const g = typeof globalThis !== "undefined" ? globalThis : window;
  const liveCtx = ctx || g.__RAW_STATE__ || {};
  const rn = getPageMeta(liveCtx) || {};
  const configuredBase =
    moduleBase ||
    (typeof g.__RAWNODE_VIEW_MODULE_BASE__ === "string" && g.__RAWNODE_VIEW_MODULE_BASE__.trim()) ||
    (typeof g.__RAWNODE_VIEW_BASE__ === "string" && g.__RAWNODE_VIEW_BASE__.trim()) ||
    null;

  if (artifact || template) {
    const isoHandle = hydrateIsomorphicView({
      root,
      artifact,
      template,
      state: liveCtx,
      expectedRevision,
      formRoot,
      bindFormNames,
      ...hydrationOptions,
    });
    await retain(isoHandle);
    return isoHandle;
  }

  // A compiled hydration module is optional. SDSPA can hydrate directives and
  // page controllers directly from the server-rendered DOM when no module URL
  // was explicitly emitted by RawView.
  const url =
    moduleUrl ||
    rn.module ||
    (rn.view && configuredBase ? __rnJoinModuleUrl(configuredBase, rn.view) : null);

  if (!url) return await __rnHydrateDirectiveTree(root, liveCtx);

  const strict = strictOption ?? (g.__RAWNODE_VIEW_HYDRATION_STRICT__ === true);
  const moduleAvailable = loadModule ? true : await __rnCanImportHydrationModule(url);
  if (owner.generation !== generation) return false;

  if (!moduleAvailable) {
    const message = `[hydrateBladeView] Skipped unavailable or non-JavaScript view module: ${url}`;
    if (strict) throw new Error(message);
    console.warn(message);
    return await __rnHydrateDirectiveTree(root, liveCtx);
  }

  try {
    const ok = await ensureViewRuntimeLoaded({ viewRuntime, runtimeUrl, ...(loadModule ? { loadModule } : {}) });
    if (owner.generation !== generation) return false;
    if (!ok) {
      const message = "[hydrateBladeView] Rawnode View client runtime not available";
      if (strict) throw new Error(message);
      console.warn(message);
      return await __rnHydrateDirectiveTree(root, liveCtx);
    }

    const reactiveFacade = Reactive || g.RawnodeReactive;
    if (!reactiveFacade) {
      const message =
        "[hydrateBladeView] Reactive facade missing. Pass { Reactive } or set globalThis.RawnodeReactive.";
      if (strict) throw new Error(message);
      console.warn(message);
      return await __rnHydrateDirectiveTree(root, liveCtx);
    }

    const mod = await (loadModule ? loadModule(url) : import(url));
    if (owner.generation !== generation) return false;
    const runtime = viewRuntime || g.RawnodeViewRuntime;
    if ((typeof mod?.createBindings === 'function' || mod?.bindings) && typeof runtime?.hydrate === 'function') {
      return await retain(await runtime.hydrate(root, typeof mod.createBindings === 'function' ? mod : mod.bindings, liveCtx, reactiveFacade, hydrationOptions));
    }
    const hydrateFn =
      (mod && typeof mod.hydrate === "function" && mod.hydrate) ||
      (mod && mod.default && typeof mod.default.hydrate === "function" && mod.default.hydrate) ||
      null;

    if (!hydrateFn) {
      const message = `[hydrateBladeView] View module did not export createBindings, bindings or hydrate(): ${url}`;
      if (strict) throw new Error(message);
      console.warn(message);
      return await __rnHydrateDirectiveTree(root, liveCtx);
    }

    return await retain(await hydrateFn(root, liveCtx, reactiveFacade));
  } catch (error) {
    if (strict) throw error;
    if (owner.generation !== generation) return false;
    console.warn(`[hydrateBladeView] Module hydration failed; using directive fallback: ${url}`, error);
    return await __rnHydrateDirectiveTree(root, liveCtx);
  }
}

/**
 * Hydrate only island regions described by ctx.__rn.islands (or an explicit list).
 *
 * Expected island record shape (from @island):
 *   { selector: "#rnr-...", module?: "/build/islands/X.mjs", props?: {}, hydrate?: "visible"|"idle"|"immediate" }
 */

export async function hydrateIslands(root, opts = {}) {
  // Client-only
  if (typeof document === "undefined") return false;
  if (!root) return false;

  const g = typeof globalThis !== "undefined" ? globalThis : window;
  const ctx = opts.ctx || g.__RAW_STATE__ || {};
  const rn = (ctx && ctx.__rn) ? ctx.__rn : {};
  const islands = Array.isArray(opts.islands)
    ? opts.islands
    : (rn && Array.isArray(rn.islands) ? rn.islands : []);

  if (!islands.length) {
    if (opts.hydrateRoot) {
      try {
        if (typeof compileAll === "function") compileAll(root, ctx);
        if (typeof applyDirectivesTree === "function") applyDirectivesTree(root, ctx);
      } catch {}
    }
    return false;
  }

  const importCache = new Map();
  const importOnce = async (url) => {
    if (!url) return null;
    const u = String(url);
    if (importCache.has(u)) return importCache.get(u);
    const p = import(u).catch((e) => {
      importCache.delete(u);
      throw e;
    });
    importCache.set(u, p);
    return p;
  };

  const findIslandEl = (spec) => {
    if (!spec || typeof spec !== "object") return null;

    const sel = spec.selector || spec.mount || spec.el || null;
    if (sel && typeof sel === "string") {
      if (sel[0] === "#" && root && root.id === sel.slice(1)) return root;
      return root.querySelector(sel);
    }

    if (spec.id != null) {
      const key = String(spec.id).replace(/"/g, '\\"');
      return root.querySelector(`[data-rnr-island="${key}"], [data-rn-island="${key}"]`);
    }

    return null;
  };

  const owner = hydrationOwner(root);
  const ownerGeneration = owner.generation;

  const schedule = (mode, el, fn) => {
    const m = String(mode || "").toLowerCase();
    if (m === "idle") {
      if (typeof requestIdleCallback === "function") {
        const id = requestIdleCallback(() => fn());
        owner.islandCleanups.add(() => cancelIdleCallback(id));
        return id;
      }
      const id = setTimeout(() => fn(), 1);
      owner.islandCleanups.add(() => clearTimeout(id));
      return id;
    }
    if (m === "visible") {
      if (typeof IntersectionObserver !== "function") return fn();
      const io = new IntersectionObserver((entries) => {
        for (const e of entries) {
          if (e.isIntersecting) {
            io.disconnect();
            fn();
            break;
          }
        }
      });
      io.observe(el);
      owner.islandCleanups.add(() => io.disconnect());
      return io;
    }
    return fn(); // immediate/default
  };

  const jobs = [];

  for (const spec of islands) {
    const el = findIslandEl(spec);
    if (!el) continue;

    const mode =
      (spec && (spec.hydrateOn || spec.hydrate || spec.when || spec.strategy)) ||
      el.getAttribute("data-rnr-hydrate-on") ||
      "immediate";

    const moduleUrl = spec && (spec.module || spec.src || spec.import || spec.url) || null;
    const props = (spec && (spec.props || spec.data)) || {};

    const run = async () => {
      if (owner.generation !== ownerGeneration || el.__rnrHydrated) return;
      el.__rnrHydrated = true;

      // 1) Import & hydrate module (optional)
      if (moduleUrl) {
        try {
          const mod = await importOnce(moduleUrl);
          if (owner.generation !== ownerGeneration) return;

          const hydrateFn =
            (mod && typeof mod.hydrate === "function" && mod.hydrate) ||
            (mod && typeof mod.mount === "function" && mod.mount) ||
            (mod && typeof mod.default === "function" && mod.default) ||
            (mod && mod.default && typeof mod.default.hydrate === "function" && mod.default.hydrate) ||
            (mod && mod.default && typeof mod.default.mount === "function" && mod.default.mount) ||
            null;

          if (hydrateFn) {
            const cleanup = await hydrateFn(el, props, ctx);
            if (owner.generation !== ownerGeneration) { await releaseHandle(cleanup); return; }
            if (cleanup) owner.islandCleanups.add(cleanup);
          }
        } catch (e) {
          console.warn("[hydrateIslands] island module hydrate failed:", moduleUrl, e);
        }
      }

      // 2) Bind directives only within island subtree
      // try {
      //   if (typeof compileAll === "function") compileAll(el, ctx);
      //   if (typeof applyDirectivesTree === "function") applyDirectivesTree(el, ctx);
      // } catch (e) {
      //   console.warn("[hydrateIslands] directive bind failed:", e);
      // }

      // try { el.setAttribute("data-rnr-hydrated", "1"); } catch {}
            // 2) Bind directives only within island subtree
      try {
        if (typeof compileAll === "function") compileAll(el, ctx);
        if (typeof applyDirectivesTree === "function") applyDirectivesTree(el, ctx);
      } catch (e) {
        console.warn("[hydrateIslands] directive bind failed:", e);
      }

      // 3) Replay any queued events captured inside this island (if capture bootstrap is installed)
      try {
        const g = (typeof globalThis !== "undefined") ? globalThis : window;
        const RNR = g && g.__RNR;
        if (RNR) {
          // Prefer island-id scoped replay when available
          if (spec && spec.id != null && typeof RNR.replayForIsland === "function") {
            RNR.replayForIsland(String(spec.id));
          } else if (spec && spec.selector && typeof RNR.replayForRoot === "function") {
            RNR.replayForRoot(String(spec.selector));
          }
        }
      } catch (_) {}

      try { el.setAttribute("data-rnr-hydrated", "1"); } catch {}

    };

    jobs.push(new Promise((resolve) => {
      schedule(mode, el, () => Promise.resolve(run()).finally(resolve));
    }));
  }

  await Promise.all(jobs);

  // Optional: caller can force full-root directive binding
  if (opts.hydrateRoot) {
    try {
      if (typeof compileAll === "function") compileAll(root, ctx);
      if (typeof applyDirectivesTree === "function") applyDirectivesTree(root, ctx);
    } catch (e) {
      console.warn("[hydrateIslands] hydrateRoot failed:", e);
    }
  }

  return true;
}






function _scheduleIslandHydration(policy, el, run) {
  const p = String(policy || "immediate").toLowerCase();

  // visible -> IntersectionObserver
  if (p === "visible" && typeof IntersectionObserver !== "undefined") {
    return new Promise((resolve, reject) => {
      try {
        const io = new IntersectionObserver((entries) => {
          for (const ent of entries) {
            if (ent && ent.isIntersecting) {
              io.disconnect();
              Promise.resolve(run()).then(resolve, reject);
              break;
            }
          }
        }, { rootMargin: "100px" });

        io.observe(el);
      } catch (e) {
        Promise.resolve(run()).then(resolve, reject);
      }
    });
  }

  // idle -> requestIdleCallback
  if (p === "idle") {
    return new Promise((resolve, reject) => {
      const ric = (typeof requestIdleCallback === "function") ? requestIdleCallback : null;
      if (ric) {
        ric(() => Promise.resolve(run()).then(resolve, reject), { timeout: 2000 });
      } else {
        setTimeout(() => Promise.resolve(run()).then(resolve, reject), 1);
      }
    });
  }

  // immediate (default)
  return Promise.resolve().then(run);
}


export async function runPageClientController({
  root,
  ctx,
  router,
  Reactive,
} = {}) {
  const g = typeof globalThis !== "undefined" ? globalThis : window;
  const liveCtx = ctx || g.__RAW_STATE__ || {};
  const rn = getPageMeta(liveCtx) || {};

  const url = rn.client || rn.clientController || null;
  if (!url) return null;

  const reactiveFacade = Reactive || g.RawnodeReactive;

  const mod = await import(url);

  const mountFn =
    (mod && typeof mod.mount === "function" && mod.mount) ||
    (mod && typeof mod.default === "function" && mod.default) ||
    (mod && mod.default && typeof mod.default.mount === "function" && mod.default.mount) ||
    null;

  if (!mountFn) {
    console.warn(`[runPageClientController] No mount() export found in: ${url}`);
    return null;
  }

  const result = await mountFn({ root, ctx: liveCtx, router, Reactive: reactiveFacade });

  // If mount returns a cleanup function, use it.
  if (typeof result === "function") return result;

  const unmountFn =
    (mod && typeof mod.unmount === "function" && mod.unmount) ||
    (mod && mod.default && typeof mod.default.unmount === "function" && mod.default.unmount) ||
    null;

  if (unmountFn) {
    return async () => {
      await unmountFn({ root, ctx: liveCtx, router, Reactive: reactiveFacade });
    };
  }

  return null;
}
