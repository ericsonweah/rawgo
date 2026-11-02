
/* eslint-env browser, node */
// resources/assets/js/reactive/component/plugins.js
// UPDATED: Full component plugin runtime with scheduler, capabilities, error isolation,
//          scoped usage, directive/binder bridges, SSR/hydration taps, and diagnostics.

"use strict";

// ───────────────────────────────────────────────────────────────────────────────
// Imports (kept minimal; zero deps; build‑free). We align with existing modules.
// These imports are used to build capability‑scoped ctx objects for plugins.
// ───────────────────────────────────────────────────────────────────────────────
// Reactive primitives (stable surface)
import { signal, computed, effect, memo, batch, onCleanup } from "../libs/reactivity.js"; // UPDATED
// DOM directives registry + scanner + policy
import {
  registerDirective,
  unregisterDirective,
  hasDirective,
  applyDirectivesTree,
  getDirectiveSchedulerPolicy,
} from "../libs/directives.js"; // UPDATED  :contentReference[oaicite:0]{index=0}  :contentReference[oaicite:1]{index=1}  :contentReference[oaicite:2]{index=2}
import { registerBinder } from "../libs/directives-on-bind.js"; // UPDATED  (matcher bridge)  :contentReference[oaicite:3]{index=3}
import { compileAll } from "../libs/compile-all.js"; // UPDATED  (re-scan helper)       :contentReference[oaicite:4]{index=4}
import { navigate as _nav, preload as _preload, createRouter as _createRouter } from "../router/router.js"; // light handles  :contentReference[oaicite:5]{index=5}

/**
 * @typedef {'microtask'|'raf'|'idle'} ScheduleMode
 * @typedef {'high'|'normal'|'low'} Priority
 * @typedef {() => void} Disposer
 *
 * @typedef {Object} ComponentPlugin
 * @property {string} name
 * @property {(ctx:PluginCtx) => void|Disposer=} setup         // once per app
 * @property {(inst:any, ctx:PluginCtx) => void|Disposer=} onCreate
 * @property {(inst:any, ctx:PluginCtx) => void|Disposer=} onMount
 * @property {(inst:any, ctx:PluginCtx) => void=} beforeUpdate
 * @property {(inst:any, ctx:PluginCtx) => void=} afterUpdate
 * @property {(inst:any, ctx:PluginCtx, error:any) => void=} onError
 * @property {(inst:any, ctx:PluginCtx) => void|Disposer=} onUnmount
 * @property {(meta:{name:string,hook:string,inst?:any,at:number}) => void=} onHookScheduled     // optional devtools tap
 * @property {(meta:{name:string,hook:string,inst?:any,at:number}) => void=} onHookStart         // optional devtools tap
 * @property {(meta:{name:string,hook:string,inst?:any,dt:number}) => void=} onHookEnd           // optional devtools tap
 * @property {number=} priority  // higher runs first
 * @property {string[]|undefined} capabilities // e.g. ['dom','router','ws','ssr']
 */

/**
 * @typedef {Object} PluginCtx
 * @property {any|null} app
 * @property {(fn:Function, opts?:{ lane?:ScheduleMode, priority?:Priority, tag?:string }) => void} schedule
 * @property {{ signal:typeof signal, computed:typeof computed, effect:typeof effect, memo:typeof memo, batch:typeof batch, onCleanup:typeof onCleanup }} signals
 * @property {undefined|{ registerDirective(name:string,factory:Function):Disposer, registerBinder(matcher:Function,binder:Function):Disposer, rebind(root:Element, ctx?:object):void, hasDirective(name:string):boolean }} dom
 * @property {undefined|{ navigate:(href:string,opts?:any)=>void, preload:(href:string)=>void, createRouter: typeof _createRouter }} router
 * @property {undefined|object} store
 * @property {undefined|object} cache
 * @property {undefined|object} ws
 * @property {undefined|object} ssr
 * @property {(msg?:any,...rest:any[])=>void} log
 * @property {(err:any,meta?:any)=>void} error
 */

// ───────────────────────────────────────────────────────────────────────────────
// Small env & timing helpers
// ───────────────────────────────────────────────────────────────────────────────
const G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
const HAS_PERF = !!(typeof performance !== "undefined" && performance && typeof performance.now === "function");
const now = () => (HAS_PERF ? performance.now() : Date.now());
const qMicro =
  typeof queueMicrotask === "function"
    ? queueMicrotask
    : (fn) =>
        Promise.resolve()
          .then(fn)
          .catch(() => {});
const rAF = typeof G.requestAnimationFrame === "function" ? G.requestAnimationFrame.bind(G) : (fn) => setTimeout(fn, 0);
const rIC = typeof G.requestIdleCallback === "function" ? G.requestIdleCallback.bind(G) : null;

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Cooperative scheduler (lanes + time slicing; aligns with DOM policy)
// ───────────────────────────────────────────────────────────────────────────────
const Q = { high: [], normal: [], low: [] };
let scheduled = false;
/** @type {{ mode:ScheduleMode, sliceMs:number }} */
let SCHED = (() => {
  const pol = getDirectiveSchedulerPolicy && getDirectiveSchedulerPolicy(); // mirror DOM defaults  :contentReference[oaicite:6]{index=6}
  return { mode: (pol && pol.mode) || "microtask", sliceMs: (pol && (pol.budgetMs | 0)) || 7 };
})();

/** Schedule drain once in chosen lane */
function _tick(fn) {
  if (SCHED.mode === "raf") return rAF(() => fn());
  if (SCHED.mode === "idle" && rIC) return rIC(() => fn(), { timeout: Math.max(4, SCHED.sliceMs | 0) });
  qMicro(fn); // microtask
}

/** Drain within budget from high→normal→low */
function _drain(deadline) {
  scheduled = false;
  const endAt =
    deadline && typeof deadline.timeRemaining === "function"
      ? now() + Math.max(1, deadline.timeRemaining())
      : now() + (SCHED.sliceMs | 0);

  const laneOrder = ["high", "normal", "low"];
  outer: while (now() < endAt) {
    for (let l = 0; l < laneOrder.length; l++) {
      const lane = /** @type {'high'|'normal'|'low'} */ (laneOrder[l]);
      const q = Q[lane];
      if (q.length === 0) continue;
      const task = q.shift();
      try {
        task && task.fn();
      } catch (e) {
        _recordError(e, { hook: "schedule", plugin: task && task.plugin, tag: task && task.tag });
      }
      if (now() >= endAt) break outer;
    }
    // queues may be empty; done
    if (Q.high.length + Q.normal.length + Q.low.length === 0) break;
  }
  if (Q.high.length + Q.normal.length + Q.low.length > 0) _scheduleDrain();
}
function _scheduleDrain() {
  if (scheduled) return;
  scheduled = true;
  if (SCHED.mode === "raf") rAF(_drain);
  else if (SCHED.mode === "idle" && rIC) rIC(_drain, { timeout: Math.max(4, SCHED.sliceMs | 0) });
  else qMicro(_drain);
}

/**
 * Public: configure scheduler
 * @param {{ mode?:ScheduleMode, sliceMs?:number }} opts
 */
export function configurePluginScheduler(opts = {}) {
  if (opts.mode === "microtask" || opts.mode === "raf" || opts.mode === "idle") SCHED.mode = opts.mode;
  if (typeof opts.sliceMs === "number" && opts.sliceMs > 0) SCHED.sliceMs = opts.sliceMs | 0;
}

/** schedule helper exposed via ctx.schedule(...) */
function schedule(fn, opts) {
  const lane =
    opts && opts.lane
      ? opts.lane
      : SCHED.mode; // map schedule lane to current mode for yielding cadence
  const pr = (opts && opts.priority) || "normal";
  const bucket = pr === "high" ? Q.high : pr === "low" ? Q.low : Q.normal;
  bucket.push({ fn, plugin: (opts && opts.tag) || null, tag: (opts && opts.tag) || null });
  _scheduleDrain();
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Plugin registry, scopes, diagnostics
// ───────────────────────────────────────────────────────────────────────────────
/** @type {Map<string, { name:string, plugin:ComponentPlugin, enabled:boolean, priority:number, caps:string[]|null, setupRan:boolean, setupDisposer:Disposer|null }>} */
const REG = new Map();
/** global scope at index 0; each scope is an ordered *list* of PluginMeta (extra to global) */
const SCOPES = [/** @type {Array<ReturnType<typeof _meta>>} */ ([])];

/** per-instance disposer buckets: WeakMap<instance, Map<pluginName, Disposer[]>> */
const INSTANCE_CLEANUPS = new WeakMap();

/** diagnostics (bounded) */
const DIAG = {
  errors: [],
  ring: 128,
  perf: new Map(), // name -> { calls:{[hook]:count}, time:{[hook]:totalMs}, max:{[hook]:max} }
};
function _recordError(err, meta) {
  const e = {
    ts: Date.now(),
    name: (meta && meta.plugin) || "unknown",
    hook: (meta && meta.hook) || "unknown",
    message: (err && err.message) || String(err),
    stack: err && (err.stack || null),
    meta: meta || null,
  };
  DIAG.errors.push(e);
  if (DIAG.errors.length > DIAG.ring) DIAG.errors.shift();
}
function _recordPerf(name, hook, dt) {
  let rec = DIAG.perf.get(name);
  if (!rec) {
    rec = { calls: Object.create(null), time: Object.create(null), max: Object.create(null) };
    DIAG.perf.set(name, rec);
  }
  rec.calls[hook] = (rec.calls[hook] | 0) + 1;
  rec.time[hook] = (rec.time[hook] | 0) + dt;
  rec.max[hook] = Math.max(rec.max[hook] | 0, dt);
}
function _meta(p) {
  return {
    name: String(p.name || `anon:${Math.random().toString(36).slice(2)}`),
    plugin: p,
    enabled: true,
    priority: typeof p.priority === "number" ? p.priority | 0 : 0,
    caps: Array.isArray(p.capabilities) ? p.capabilities.slice() : null,
    setupRan: false,
    setupDisposer: null,
  };
}
function _sortedEnabled(list) {
  const arr = list.filter((m) => m && m.enabled);
  arr.sort((a, b) => (b.priority | 0) - (a.priority | 0) || a.name.localeCompare(b.name));
  return arr;
}
function _allActiveInCurrentScope() {
  // union(global enabled from REG) + current scope extras
  const base = [];
  REG.forEach((m) => {
    if (m.enabled) base.push(m);
  });
  const scopeExtras = SCOPES[SCOPES.length - 1] || [];
  for (let i = 0; i < scopeExtras.length; i++) {
    const m = scopeExtras[i];
    if (m && m.enabled && !REG.has(m.name)) {
      // scoped ephemeral (not registered globally) – allow it
      base.push(m);
    } else if (m && m.enabled) {
      // ensure it's present once
      if (!base.some((x) => x.name === m.name)) base.push(REG.get(m.name));
    }
  }
  return _sortedEnabled(base);
}

/** Build minimal capability‑scoped ctx per plugin */
function _ctxFor(meta) {
  /** base logger/error sinks */
  const log = (...a) => {
    try {
      (G.console && console.log) ? console.log("[plugins]", ...a) : void 0;
    } catch {}
  };
  const error = (err, meta2) => _recordError(err, Object.assign({ plugin: meta.name }, meta2 || {}));

  /** signals are always safe to expose */
  const signalsApi = { signal, computed, effect, memo, batch, onCleanup };

  /** DOM capability (optional) – directive & binder registries + re-scan */
  const domApi =
    meta.caps && meta.caps.indexOf("dom") > -1
      ? {
          registerDirective(name, factory) {
            const un = registerDirective(name, factory); // returns disposer in DOM layer  :contentReference[oaicite:7]{index=7}
            return () => {
              try {
                un && un();
              } catch {}
              try {
                unregisterDirective(name);
              } catch {}
            };
          },
          registerBinder(matcher, binder) {
            if (typeof registerBinder !== "function") return () => {};
            // directives-on-bind API returns disposer (by convention)
            return registerBinder(matcher, binder); // UPDATED  :contentReference[oaicite:8]{index=8}
          },
          rebind(root, ctx = {}) {
            try {
              compileAll(root, ctx); // advanced then base compilers                     :contentReference[oaicite:9]{index=9}
              applyDirectivesTree(root, ctx);
            } catch (e) {
              error(e, { hook: "dom.rebind" });
            }
          },
          hasDirective,
        }
      : undefined;

  /** Router capability (optional) – tiny bridges (navigate/preload/createRouter) */
  const routerApi =
    meta.caps && meta.caps.indexOf("router") > -1
      ? {
          navigate: (href, opts) => {
            try {
              _nav(href, opts);
            } catch {}
          },
          preload: (href) => {
            try {
              _preload(href);
            } catch {}
          },
          createRouter: _createRouter,
        }
      : undefined;

  // Store/cache/ws/ssr left minimal by design (no heavy coupling; plugins may import their own).
  const storeApi = meta.caps && meta.caps.indexOf("store") > -1 ? {} : undefined;
  const cacheApi = meta.caps && meta.caps.indexOf("cache") > -1 ? {} : undefined;
  const wsApi = meta.caps && meta.caps.indexOf("ws") > -1 ? {} : undefined;
  const ssrApi = meta.caps && meta.caps.indexOf("ssr") > -1 ? {} : undefined;

  return Object.freeze({
    app: null, // an app ref can be installed by host via withPlugins(..., fn) in future
    schedule,
    signals: signalsApi,
    dom: domApi,
    router: routerApi,
    store: storeApi,
    cache: cacheApi,
    ws: wsApi,
    ssr: ssrApi,
    log,
    error,
  });
}

function _ensureSetup(meta) {
  if (meta.setupRan) return;
  meta.setupRan = true;
  if (typeof meta.plugin.setup === "function") {
    try {
      const d = meta.plugin.setup(_ctxFor(meta));
      meta.setupDisposer = typeof d === "function" ? d : null;
    } catch (e) {
      _recordError(e, { plugin: meta.name, hook: "setup" });
    }
  }
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Public registration/enable/disable
// ───────────────────────────────────────────────────────────────────────────────
/**
 * Register or overwrite a plugin (idempotent). Enabled by default.
 * @param {ComponentPlugin} plugin
 */
export function register(plugin) {
  if (!plugin || typeof plugin !== "object") throw new Error("[plugins] register(plugin) requires an object");
  const name = String(plugin.name || "");
  if (!name) throw new Error("[plugins] plugin.name is required");
  const was = REG.get(name);
  if (was) {
    // overwrite definition but do not remove existing behavior; keep enabled flag
    was.plugin = plugin; // UPDATED
    was.priority = typeof plugin.priority === "number" ? plugin.priority | 0 : was.priority | 0; // UPDATED
    was.caps = Array.isArray(plugin.capabilities) ? plugin.capabilities.slice() : was.caps; // UPDATED
    return;
  }
  const m = _meta(plugin);
  REG.set(m.name, m);
  _ensureSetup(m);
}

/** Unregister by name; runs setup disposer if present. */
export function unregister(name) {
  const m = REG.get(String(name));
  if (!m) return;
  try {
    m.setupDisposer && m.setupDisposer();
  } catch {}
  REG.delete(String(name));
}

/** Enable a registered plugin (idempotent). */
export function enable(name) {
  const m = REG.get(String(name));
  if (!m) return;
  m.enabled = true;
  _ensureSetup(m);
}

/** Disable a registered plugin (idempotent). */
export function disable(name) {
  const m = REG.get(String(name));
  if (!m) return;
  m.enabled = false;
}

/**
 * use(pluginOrArray)
 * - Adds plugin(s) to the **current scope** (global by default).
 * - If the plugin is not yet registered, it is registered (enabled).
 * - Returns a disposer that removes them from the current scope.
 * @param {ComponentPlugin|ComponentPlugin[]} p
 * @returns {Disposer}
 */
export function use(p) {
  const list = Array.isArray(p) ? p : [p];
  const scope = SCOPES[SCOPES.length - 1];
  const added = [];
  for (let i = 0; i < list.length; i++) {
    const plug = list[i];
    if (!plug || typeof plug !== "object") continue;
    if (plug.name && !REG.has(plug.name)) register(plug);
    const meta = plug.name && REG.has(plug.name) ? REG.get(plug.name) : _meta(plug); // allow ephemeral
    _ensureSetup(meta);
    scope.push(meta);
    added.push(meta);
  }
  return () => {
    const s = SCOPES[SCOPES.length - 1];
    if (!s) return;
    for (let i = 0; i < added.length; i++) {
      const idx = s.indexOf(added[i]);
      if (idx > -1) s.splice(idx, 1);
    }
  };
}

/**
 * withPlugins(plugins, renderFn)
 * - Temporarily pushes a new scope (adds to global set) for subtree work.
 * - Always pops the scope.
 * @param {ComponentPlugin|ComponentPlugin[]} plugins
 * @param {() => any} renderFn
 */
export function withPlugins(plugins, renderFn) {
  const scope = [];
  SCOPES.push(scope);
  let un = null;
  try {
    un = use(plugins);
    return typeof renderFn === "function" ? renderFn() : undefined;
  } finally {
    try {
      un && un();
    } catch {}
    SCOPES.pop();
  }
}

/** Readonly view of installed plugins */
export function getInstalledPlugins() {
  const arr = [];
  REG.forEach((m) => {
    arr.push({ name: m.name, enabled: m.enabled, priority: m.priority, capabilities: m.caps ? m.caps.slice() : [] });
  });
  return Object.freeze(arr);
}

/** Diagnostics (bounded errors + basic perf counters) */
export function getPluginDiagnostics() {
  const plugins = [];
  REG.forEach((m) => {
    const p = DIAG.perf.get(m.name);
    plugins.push({
      name: m.name,
      enabled: m.enabled,
      priority: m.priority,
      calls: (p && p.calls) || {},
      timeMs: (p && p.time) || {},
      maxMs: (p && p.max) || {},
    });
  });
  return {
    scheduler: { mode: SCHED.mode, sliceMs: SCHED.sliceMs },
    plugins,
    errors: DIAG.errors.slice(),
  };
}

// ───────────────────────────────────────────────────────────────────────────────
// UPDATED: Hook dispatcher (sync, veto‑aware, error‑isolated + disposers)
// ───────────────────────────────────────────────────────────────────────────────
const KNOWN_HOOKS = new Set([
  "setup",
  "onCreate",
  "onMount",
  "beforeUpdate",
  "afterUpdate",
  "onError",
  "onUnmount",
  "onSSRRender",
  "onHydrateStart",
  "onHydrateEnd",
  "onHookScheduled",
  "onHookStart",
  "onHookEnd",
]);

function _callOne(meta, name, args, instForCleanups) {
  const fn = meta && meta.plugin && typeof meta.plugin[name] === "function" ? meta.plugin[name] : null;
  if (!fn) return true;
  // Devtools/profiler taps: notify on schedule/start/end
  try {
    typeof meta.plugin.onHookScheduled === "function" &&
      meta.plugin.onHookScheduled({ name: meta.name, hook: name, inst: instForCleanups, at: now() });
  } catch {}
  const t0 = now();
  let ret = undefined;
  try {
    // Always append capability‑scoped ctx as last arg (back‑compat safe).
    ret = fn.apply(meta.plugin, args.concat(_ctxFor(meta)));
  } catch (e) {
    _recordError(e, { plugin: meta.name, hook: name });
    try {
      typeof meta.plugin.onError === "function" && meta.plugin.onError(instForCleanups, _ctxFor(meta), e);
    } catch {}
  } finally {
    const dt = Math.max(0, now() - t0);
    _recordPerf(meta.name, name, dt);
    try {
      typeof meta.plugin.onHookStart === "function" &&
        meta.plugin.onHookStart({ name: meta.name, hook: name, inst: instForCleanups, at: t0 });
    } catch {}
    try {
      typeof meta.plugin.onHookEnd === "function" &&
        meta.plugin.onHookEnd({ name: meta.name, hook: name, inst: instForCleanups, dt });
    } catch {}
  }
  // collect disposers for instance
  if (typeof ret === "function" && instForCleanups) {
    let byPlugin = INSTANCE_CLEANUPS.get(instForCleanups);
    if (!byPlugin) {
      byPlugin = new Map();
      INSTANCE_CLEANUPS.set(instForCleanups, byPlugin);
    }
    const arr = byPlugin.get(meta.name) || [];
    arr.push(ret);
    byPlugin.set(meta.name, arr);
  }
  if (ret === false) return false;
  return true;
}

/**
 * INTERNAL (also used by legacy shim): call a hook across active plugins.
 * Returns false if any plugin vetoed (returned false).
 * All hooks are executed sync and error‑isolated.
 */
function dispatchHook(name, inst, ...rest) {
  const list = _allActiveInCurrentScope();
  let ok = true;
  for (let i = 0; i < list.length; i++) {
    const meta = list[i];
    if (!meta || !meta.enabled) continue;
    ok = _callOne(meta, name, [inst].concat(rest), inst);
    if (ok === false) break; // veto
  }
  // Auto‑run collected disposers on onUnmount (once)
  if (name === "onUnmount" && inst) {
    const byPlugin = INSTANCE_CLEANUPS.get(inst);
    if (byPlugin) {
      byPlugin.forEach((arr) => {
        for (let i = 0; i < arr.length; i++) {
          try {
            arr[i]();
          } catch {}
        }
      });
      INSTANCE_CLEANUPS.delete(inst);
    }
  }
  return ok;
}

// ───────────────────────────────────────────────────────────────────────────────
// Back‑compat shims (do NOT remove existing behavior)
// ───────────────────────────────────────────────────────────────────────────────
/** Legacy global array → replaced by scoped registry but preserved for API compat. */
// UPDATED: keep function but delegate into new `use()`
const _legacyUsed = new Set();

/** @deprecated */
export function useComponentPlugin(p) {
  if (!p || typeof p !== "object") return () => {};
  try {
    if (p.name && !REG.has(p.name)) register(p);
    const un = use(p);
    _legacyUsed.add(p);
    return () => {
      try {
        un && un();
      } catch {}
      _legacyUsed.delete(p);
    };
  } catch {
    return () => {};
  }
}

/** @deprecated — sync, veto‑aware, keeps old signature. */
export function _callPlugins(name, ...args) {
  // If called for unmount, the first arg is likely the component/inst → pass through.
  // We always append ctx as the last argument (safe for existing handlers).
  return dispatchHook(name, ...args);
}

// ───────────────────────────────────────────────────────────────────────────────
// UMD/IIFE attach (non‑enumerable): RawNodeReactive.ComponentPlugins = { … }
// ───────────────────────────────────────────────────────────────────────────────
(function umd(g) {
  if (!g) return;

  const api = {
    register,
    unregister,
    enable,
    disable,
    use,
    configurePluginScheduler,
    withPlugins,
    getInstalledPlugins,
    getPluginDiagnostics,
    // legacy
    useComponentPlugin,
    _callPlugins,
  };

  if (typeof define === "function" && define.amd) {
    define(() => api);
  } else {
    const root = (g.RawNodeReactive = g.RawNodeReactive || {});
    Object.defineProperty(root, "ComponentPlugins", {
      value: api,
      enumerable: false,
      configurable: true,
    });
  }
})(typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : this);

/*───────────────────────────────────────────────────────────────────────────────
  Examples (copy‑paste ready)
───────────────────────────────────────────────────────────────────────────────*/

/**
 * LoggerPlugin — records lifecycle to console.
 * Usage:
 *   register(LoggerPlugin); // global
 *   // or withPlugins([LoggerPlugin], () => mount(...))
 */
export const LoggerPlugin = {
  name: "logger",
  priority: 0,
  setup(ctx) { ctx.log("[logger] setup"); },
  onCreate(inst, ctx) { ctx.log("[logger] onCreate", inst); },
  onMount(inst, ctx) { ctx.log("[logger] onMount", inst); },
  beforeUpdate(inst, ctx) { ctx.log("[logger] beforeUpdate", inst); },
  afterUpdate(inst, ctx) { ctx.log("[logger] afterUpdate", inst); },
  onUnmount(inst, ctx) { ctx.log("[logger] onUnmount", inst); },
};

/**
 * TimeSlicePlugin — yields after N ms; shows how to offload work via ctx.schedule.
 */
export const TimeSlicePlugin = {
  name: "timeslice",
  capabilities: [],
  setup(ctx) { ctx.log("[timeslice] setup"); },
  onMount(inst, ctx) {
    let i = 0;
    const work = () => {
      // do small chunk
      for (let k = 0; k < 1000; k++) i += k;
      if (i < 5e5) ctx.schedule(work, { lane: "raf", priority: "low", tag: "timeslice" });
    };
    ctx.schedule(work, { lane: "raf", priority: "low", tag: "timeslice:init" });
  },
};

/**
 * DirectivePlugin — adds r-hotkey directive and a binder.
 */
export const DirectivePlugin = {
  name: "dom.hotkey",
  capabilities: ["dom"],
  setup(ctx) {
    const unDir = ctx.dom.registerDirective("hotkey", ({ effect }) => ({
      mount(el, value) {
        const key = String(value || "Enter");
        const on = (e) => (e.key === key ? el.click() : 0);
        el.addEventListener("keydown", on);
        return () => el.removeEventListener("keydown", on);
      },
    }));
    const unBind = ctx.dom.registerBinder(
      // matcher: attribute name starts with data-hot-
      (attr) => /^data-hot-/.test(attr.name),
      (node, attr) => {
        // trivial binder example
        node.setAttribute(attr.name, attr.value || "");
      }
    );
    return () => {
      unBind && unBind();
      unDir && unDir();
    };
  },
};

/**
 * PresencePlugin — ws presence signals + offline queue (surface kept minimal).
 */
export const PresencePlugin = {
  name: "presence",
  capabilities: ["ws"],
  onCreate(inst, ctx) {
    // Pseudo‑code; in real apps, import your ws client and wire signals.
    const online = ctx.signals.signal(navigator.onLine);
    const on = () => online.set(true);
    const off = () => online.set(false);
    try {
      addEventListener("online", on);
      addEventListener("offline", off);
    } catch {}
    return () => {
      try {
        removeEventListener("online", on);
        removeEventListener("offline", off);
      } catch {}
    };
  },
};

/**
 * SSRHeadPlugin — collects head tags during SSR (capability 'ssr').
 */
export const SSRHeadPlugin = {
  name: "ssr.head",
  capabilities: ["ssr"],
  setup(ctx) {
    const tags = [];
    // The SSR renderer can call _callPlugins('onSSRRender', app, html)
    this.onSSRRender = (inst, ctx2, html) => {
      // very simple: collect <title>...</title>
      const m = /<title>(.*?)<\/title>/i.exec(String(html || ""));
      if (m) tags.push({ tag: "title", text: m[1] });
    };
    this.get = () => tags.slice();
  },
};



/*───────────────────────────────────────────────────────────────────────────────
  END
───────────────────────────────────────────────────────────────────────────────*/
