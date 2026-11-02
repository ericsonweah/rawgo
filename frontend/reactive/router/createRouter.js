
"use strict";

// resources/assets/js/reactive/router/createRouter.js

/* eslint-env browser */

import { buildRecords, matchOne, chainFrom, sameChain, normalizeBase } from "./matcher.js";
import { createHistory, _installNav } from "./history.js";
import { createGuards } from "./guards.js";
import { createPrefetch } from "./prefetch.js";
import { _installRouteSig } from "./signals.js";

import { signal } from "../libs/reactivity.js";
import { h, mount } from "../libs/core.js";

import { span as __pSpan, mark as __pMark } from "../libs/profile.js";
import * as __prof from "../libs/profile.js";

// 🔥 FIX 1: Define Global State Variables for SSR/Hydration
let _CURRENT_ROUTE = null;
let _CURRENT_PARAMS = {};
let _CURRENT_QUERY = {};

// -------------------- small utils (kept + extended) --------------------
function parseQuery(qs) {
    const out = {};
    const sp = new URLSearchParams(qs || "");
    sp.forEach((v, k) => {
        if (k === "__proto__" || k === "constructor" || k === "prototype") return;
        if (Object.prototype.hasOwnProperty.call(out, k)) {
            const prev = out[k];
            out[k] = Array.isArray(prev) ? prev.concat([v]) : [prev, v];
        } else out[k] = v;
    });
    return out;
}
function chainKey(chain) {
    return chain.map((r) => r.fullPath).join(">");
}

// Cooperative scheduling
function scheduleSlice(mode, budgetMs, fn) {
    if (mode === "raf" && typeof requestAnimationFrame === "function") return requestAnimationFrame(() => fn());
    if (mode === "idle" && typeof requestIdleCallback === "function")
        return requestIdleCallback(() => fn(), { timeout: Math.max(4, Math.min(50, budgetMs)) });
    Promise.resolve().then(fn);
}

export function createRouter(userRoutes, opts = {}) {
    const base = normalizeBase(opts.base || "");
    const schedule = opts.schedule || "microtask";
    const budgetMs = (typeof opts.budgetMs === "number" ? opts.budgetMs : 7) | 0;

    const records = buildRecords(userRoutes || [], null);

    // Initialize signal. If hydration state exists, we could use it here,
    // but usually 'start()' handles the initial resolve.
    const routeSig = signal({
        path: "",
        params: {},
        query: {},
        chain: [],
        data: [],
        redirectedFrom: null,
        state: null,
    });

    const offRouteSignal = _installRouteSig(routeSig);

    // Mounting
    let currentMount = null;
    let currentAbort = null;
    let lastUrlKey = null;

    // ---------------------------------------------------------------------------
    // Server-driven SPA mode (RawPress View integration)
    //
    // If enabled AND no client route matches, fetch the URL in "__raw_spa_mode"
    // and morph the outlet with returned markup.
    // ---------------------------------------------------------------------------
    const serverSpa = opts.serverSpa || null;
    const serverSpaEnabled = !!(serverSpa && serverSpa.enabled !== false);

    const serverSpaHeader = (serverSpa && serverSpa.header) || "X-RawPress-SPA";
    const serverSpaQueryParam = (serverSpa && serverSpa.queryParam) || "__raw_spa_mode";
    const serverSpaStateId = (serverSpa && serverSpa.stateId) || "__RAWNODE_STATE__";

    const serverSpaFetchOnStart = !!(serverSpa && serverSpa.fetchOnStart);
    const serverSpaCaptureLinks = serverSpa ? serverSpa.captureLinks !== false : true;
    const serverSpaFallbackHardReload = serverSpa ? serverSpa.fallbackHardReload !== false : true;

    let _offServerSpaDrive = null;
    let _serverSpaAdapter = null;

    function _resolveServerSpaOutlet() {
        const pick = serverSpa && serverSpa.outlet != null ? serverSpa.outlet : opts.outlet || null;

        if (pick && pick.nodeType === 1) return pick;

        if (typeof document !== "undefined" && typeof pick === "string") {
            const el = document.querySelector(pick);
            if (el) return el;
        }

        if (typeof document !== "undefined") {
            const el = document.getElementById(opts.outletId || "__app__");
            if (el) return el;
        }

        return null;
    }

    async function _getServerSpaAdapter() {
        // Use the variable that is actually declared in this file:
        // let _serverSpaAdapter = null;
        if (_serverSpaAdapter) return _serverSpaAdapter;

        try {
            // serverSpa morph depends on the Live DOM engine being attached to window.
            // Importing the router alone does NOT load it (Engine.js does), so ensure it here.
            const G = typeof globalThis !== "undefined" ? globalThis : window;

            // If the morph engine isn't present yet, load it.
            // libs/dom.js attaches window.rawnodelivedom for backward compatibility.
            if (!G.rawnodelivedom && !G.rawnodelivedomLIS && !G.rawnodelivedomLISAsync) {
                await import("../libs/dom.js");
            }

            const mod = await import("../libs/liveDomAdapter.js");
            if (mod && typeof mod.createLiveDomAdapter === "function") {
                _serverSpaAdapter = mod.createLiveDomAdapter();
                return _serverSpaAdapter;
            }

            // Optional fallback: liveDomAdapter also exposes a global for non-module usage.
            // (window.RawNodeReactiveLiveDomAdapter = { createLiveDomAdapter })
            const GL = G && G.RawNodeReactiveLiveDomAdapter;
            if (GL && typeof GL.createLiveDomAdapter === "function") {
                _serverSpaAdapter = GL.createLiveDomAdapter();
                return _serverSpaAdapter;
            }
        } catch (err) {
            try {
                console.warn("[RawNode Router] serverSpa: failed to load dom/liveDomAdapter", err);
            } catch {}
        }

        return null;
    }

    function _mergeSpaState(state) {
        try {
            const g = typeof globalThis !== "undefined" ? globalThis : window;
            if (!state || typeof state !== "object") return;

            // Preferred payload: { ctx, signals, router }
            if (state.ctx && typeof state.ctx === "object") {
                g.__RAW_STATE__ = Object.assign(g.__RAW_STATE__ || {}, state.ctx);
            }

            // Keep the whole payload too (future-proof: signals/router)
            g.__RAWNODE_STATE__ = Object.assign(g.__RAWNODE_STATE__ || {}, state);
        } catch {}
    }

    function _stripAllScripts(frag) {
        try {
            if (!frag || typeof frag.querySelectorAll !== "function") return;
            frag.querySelectorAll("script").forEach((s) => {
                try {
                    s.remove();
                } catch {}
            });
        } catch {}
    }

	function _applySpaHeadFromTemplate(tpl) {
  try {
    const t = tpl && tpl.content ? tpl.content.querySelector("#__RAWPRESS_SPA_HEAD__") : null;
    if (!t || t.tagName !== "TEMPLATE") return;

    // Remove previously injected per-page head nodes
    document.head
      .querySelectorAll("[data-rawpress-spa-head]")
      .forEach((n) => {
        try { n.remove(); } catch {}
      });

    // OPTIONAL: update document title if provided
    const titleEl = t.content.querySelector("title");
    if (titleEl && titleEl.textContent != null) {
      document.title = titleEl.textContent;
      try { titleEl.remove(); } catch {}
    }

    // Move stylesheet nodes into <head>
    const nodes = Array.from(t.content.querySelectorAll("link, style"));
    for (const n of nodes) {
      n.setAttribute("data-rawpress-spa-head", "1");
      document.head.appendChild(n);
    }

    // Remove the template so it doesn't end up inside #app
    t.remove();
  } catch {}
}


    function _installServerSpaDrive() {
        const root =
            serverSpa && serverSpa.driveRoot
                ? typeof serverSpa.driveRoot === "string"
                    ? document.querySelector(serverSpa.driveRoot)
                    : serverSpa.driveRoot
                : document;

        if (!root || !root.addEventListener) return null;

        const onClick = (e) => {
            if (!serverSpaEnabled) return;
            if (e.defaultPrevented) return;
            if (e.button != null && e.button !== 0) return;
            if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;

            const a = e.target && e.target.closest ? e.target.closest("a[href]") : null;
            if (!a) return;

            if (a.hasAttribute("download")) return;

            const t = a.getAttribute("target");
            if (t && t !== "_self") return;

            if (a.hasAttribute("data-no-spa") || a.hasAttribute("data-no-reactive")) return;

            let u = null;
            try {
                u = new URL(a.href, location.href);
            } catch {
                return;
            }
            if (u.origin !== location.origin) return;

            // Avoid intercepting WP admin/auth pages
            if (u.pathname.startsWith("/wp-admin") || u.pathname.startsWith("/wp-login")) return;

            // Hash-only navigation: let the browser handle scrolling
            if (u.pathname === location.pathname && u.search === location.search && u.hash && u.hash !== location.hash)
                return;

            e.preventDefault();
            internalNavigate(u.pathname + u.search + u.hash);
        };

        root.addEventListener("click", onClick, true);
        return () => {
            try {
                root.removeEventListener("click", onClick, true);
            } catch {}
        };
    }

    async function _applyServerSpa(url, pathname, toQuery, from, navKind, historyState, __hNav) {
        const nextState = {
            path: pathname,
            params: {},
            query: toQuery,
            chain: [],
            data: [],
            redirectedFrom: null,
            state: historyState,
        };

        // Initial load: do not refetch what the server already rendered unless explicitly enabled.
        if (navKind === "start" && !serverSpaFetchOnStart) {
            routeSig.set(nextState);

            _CURRENT_ROUTE = nextState;
            _CURRENT_PARAMS = {};
            _CURRENT_QUERY = toQuery;

            emit("navigate:end", { to: routeSig(), from });
            __hNav && __hNav.end();
            restoreScroll(opts.scrollRestoration || "auto", routeSig(), from, navKind);
            return;
        }

        // ---------- GLOBAL GUARDS ----------
        const g1 = await guards.runGuard(guards.beforeEach, nextState, from);
        if (g1.ok === false) {
            if (g1.redirect) {
                internalNavigate(g1.redirect, { replace: !!g1.replace });
                return;
            }
            if (navKind === "popstate" && from && from.path) history.pushState(history.state || {}, "", from.path);
            return;
        }

        const g2 = await guards.runGuard(guards.beforeResolve, nextState, from);
        if (g2.ok === false) {
            if (g2.redirect) {
                internalNavigate(g2.redirect, { replace: !!g2.replace });
                return;
            }
            if (navKind === "popstate" && from && from.path) history.pushState(history.state || {}, "", from.path);
            return;
        }

        emit("navigate:will-leave", { from });
        emit("navigate:will-enter", { to: nextState });

        // Abort any in-flight navigation work
        if (currentAbort && typeof currentAbort.abort === "function") {
            try {
                currentAbort.abort();
            } catch {}
        }
        const ctrl = typeof AbortController !== "undefined" ? new AbortController() : null;
        currentAbort = ctrl;

        // Fetch partial (keep URL clean; add query param only to the request)
        const req = new URL(url.href);
        try {
            req.searchParams.set(serverSpaQueryParam, "1");
        } catch {}

        let res = null;
        try {
            res = await fetch(req.toString(), {
                method: "GET",
                credentials: "same-origin",
                headers: {
                    [serverSpaHeader]: "1",
                    "X-Requested-With": "XMLHttpRequest",
                    Accept: "text/html",
                },
                signal: ctrl ? ctrl.signal : undefined,
            });
        } catch {
            if (serverSpaFallbackHardReload) location.href = url.href;
            return;
        }

        if (!res || !res.ok) {
            if (serverSpaFallbackHardReload) location.href = url.href;
            return;
        }

        const html = await res.text();
        const tpl = document.createElement("template");
        tpl.innerHTML = html;

		_applySpaHeadFromTemplate(tpl);


        // Pull JSON state (non-executing <script type="application/json">)
        const stateEl = tpl.content.querySelector(`#${serverSpaStateId}`);
        if (stateEl && stateEl.textContent) {
            try {
                _mergeSpaState(JSON.parse(stateEl.textContent));
            } catch {}
        }

        // SPA partials should be markup-only; strip scripts (state already captured).
        _stripAllScripts(tpl.content);

        // If we had a mounted client route, unmount it before morphing server content
        if (currentMount && typeof currentMount.unmount === "function") {
            try {
                currentMount.unmount();
            } catch {}
            currentMount = null;
        }

        const outletEl = _resolveServerSpaOutlet();
        if (!outletEl) {
            if (serverSpaFallbackHardReload) location.href = url.href;
            return;
        }



        const adapter = await _getServerSpaAdapter();
        const ctx = typeof globalThis !== "undefined" ? globalThis.__RAW_STATE__ || {} : window.__RAW_STATE__ || {};

        // Wrap into same-tag container so childrenOnly morph is stable.
        const wrap = document.createElement(outletEl.tagName);

        // If the server returned a full HTML document (not a SPA partial),
        // try to extract the matching outlet from the fetched markup.
        let sourceRoot = null;

        // 1) Explicit extraction selector (optional)
        if (serverSpa && typeof serverSpa.extract === "string") {
            sourceRoot = tpl.content.querySelector(serverSpa.extract);
        }

        // 2) Reuse configured outlet selector if it's a string (common case: '#app')
        if (!sourceRoot && serverSpa && typeof serverSpa.outlet === "string") {
            sourceRoot = tpl.content.querySelector(serverSpa.outlet);
        }

        // 3) Fallback: match by outlet id
        if (!sourceRoot && outletEl && outletEl.id) {
            const safeId = typeof CSS !== "undefined" && CSS.escape ? CSS.escape(outletEl.id) : outletEl.id;
            sourceRoot = tpl.content.querySelector(`#${safeId}`);
        }

        if (sourceRoot && sourceRoot.nodeType === 1) {
            // Move children (not the container itself) into wrap.
            while (sourceRoot.firstChild) wrap.appendChild(sourceRoot.firstChild);
        } else {
            // SPA partial: move all fragment nodes into wrap.
            wrap.appendChild(tpl.content);
        }

        if (adapter && typeof adapter.morph === "function") {
            try {
                await adapter.morph(outletEl, wrap, { schedule, ctx, morph: { childrenOnly: true } });
            } catch (err) {
                // Degrade gracefully if morph engine isn't available.
                try {
                    console.warn("[RawNode Router] serverSpa: morph failed, falling back to replaceChildren()", err);
                } catch {}
                outletEl.replaceChildren(...Array.from(wrap.childNodes));
            }
        } else {
            outletEl.replaceChildren(...Array.from(wrap.childNodes));
        }

        // Commit route state (empty chain; server-driven)
        routeSig.set(nextState);

        _CURRENT_ROUTE = nextState;
        _CURRENT_PARAMS = {};
        _CURRENT_QUERY = toQuery;

        emit("navigate:commit", { to: nextState, from });
                // Optional hook: after the serverSPA DOM morph has committed, allow the app
        // to re-hydrate SSR bindings (Rawnode View) and mount/unmount page controllers.
        if (serverSpa && typeof serverSpa.afterApply === "function") {
            try {
                const g = typeof globalThis !== "undefined" ? globalThis : window;
                await serverSpa.afterApply({
                    outlet: outletEl,
                    ctx: g.__RAW_STATE__ || {},
                    state: g.__RAWNODE_STATE__ || null,
                    to: nextState,
                    from,
                    url,
                    pathname,
                    query: toQuery,
                    navKind,
                });
            } catch (err) {
                try {
                    console.error("[RawNode Router] serverSpa.afterApply error:", err);
                } catch { }
            }
        }

        try {
            guards.afterEach && guards.afterEach(nextState, from, { serverSpa: true });
        } catch {}
        emit("navigate:end", { to: nextState, from });

        __hNav && __hNav.end();
        restoreScroll(opts.scrollRestoration || "auto", nextState, from, navKind);
    }

    // Guards
    const guards = createGuards();

    // Prefetch / SWR cache
    const prefetch = createPrefetch({
        resolve: (pathname) => {
            const path = base && pathname.startsWith(base) ? pathname.slice(base.length) || "/" : pathname || "/";
            for (let i = 0; i < records.length; i++) {
                const m = matchOne(path, records[i]);
                if (m) return m;
            }
            return null;
        },
        parseQuery,
        runLoaders,
        schedule,
    });

    // Plugins / hook bus
    const listeners = new Map();
    function on(name, fn) {
        if (!listeners.has(name)) listeners.set(name, new Set());
        listeners.get(name).add(fn);
        return api;
    }
    function off(name, fn) {
        const s = listeners.get(name);
        if (s) s.delete(fn);
        return api;
    }
    function emit(name, payload) {
        const s = listeners.get(name);
        if (!s || s.size === 0) return;
        s.forEach((fn) => {
            try {
                fn(payload);
            } catch {}
        });
    }

    // Scroll & focus manager
    const scrollStore = new Map();
    function saveScroll(key) {
        try {
            const se = document.scrollingElement || document.documentElement;
            scrollStore.set(key, { x: se.scrollLeft, y: se.scrollTop });
        } catch {}
    }
    function restoreScroll(policy, to, from, kind) {
        if (typeof policy === "function") {
            try {
                policy(to, from, { kind });
            } catch {}
            return;
        }
        if (policy === "manual") return;
        try {
            const se = document.scrollingElement || document.documentElement;
            if (kind === "popstate" && from && from.state && from.state.__rnr_key) {
                const rec = scrollStore.get(from.state.__rnr_key);
                if (rec) {
                    se.scrollTo(rec.x, rec.y);
                    return;
                }
            }
            const hash = to.path.split("#")[1] || "";
            if (hash) {
                const el =
                    document.getElementById(decodeURIComponent(hash)) ||
                    document.querySelector(`[name="${decodeURIComponent(hash)}"]`);
                if (el && typeof el.scrollIntoView === "function") {
                    el.scrollIntoView();
                    return;
                }
            }
            se.scrollTo(0, 0);
        } catch {}
    }

    function resolve(pathname) {
        const path = base && pathname.startsWith(base) ? pathname.slice(base.length) || "/" : pathname || "/";
        for (let i = 0; i < records.length; i++) {
            const m = matchOne(path, records[i]);
            if (m) return m;
        }
        return null;
    }

    async function runLoaders(chain, params, query, reuseKey, externalCtrl) {
        const reused = prefetch.reuseIfFresh(reuseKey, chain);
        if (reused) return { data: reused.data, reused: true };

        // if (currentAbort && typeof currentAbort.abort === 'function') { try { currentAbort.abort(); } catch {} }
        // const ctrl = externalCtrl || (typeof AbortController !== 'undefined' ? new AbortController() : null);
        // if (!externalCtrl) currentAbort = ctrl;

        // Only abort in-flight work when THIS call is a real navigation.
        // Prefetches pass externalCtrl and must not cancel active navigations.
        if (!externalCtrl && currentAbort && typeof currentAbort.abort === "function") {
            try {
                currentAbort.abort();
            } catch {}
        }

        const ctrl = externalCtrl || (typeof AbortController !== "undefined" ? new AbortController() : null);
        if (!externalCtrl) currentAbort = ctrl;

        const data = [];
        for (let i = 0; i < chain.length; i++) {
            const rec = chain[i];
            if (typeof rec.load === "function") {
                await new Promise((res) => scheduleSlice(schedule, budgetMs, res));
                const res = await rec.load({ params, query, signal: ctrl ? ctrl.signal : undefined });
                data.push(res);
            } else data.push(null);
        }
        return { data, reused: false };
    }

    async function renderChain(chain, params, query, data) {
        let child = null;
        for (let i = chain.length - 1; i >= 0; i--) {
            const rec = chain[i];
            const Comp = rec.component || (rec.layout ? rec.layout : null);
            if (!Comp) continue;
            const prev = child;
            try {
                let node = Comp({ params, query, data: data[i], children: prev });
                if (node && typeof node.then === "function") {
                    node = await node;
                }
                child = node && node.nodeType != null ? node : document.createTextNode("");
            } catch (err) {
                const Err = rec.error;
                if (Err) {
                    let node = Err({ params, query, cause: err, children: null });
                    if (node && typeof node.then === "function") node = await node;
                    child = node && node.nodeType != null ? node : document.createTextNode("");
                } else {
                    throw err;
                }
            }
        }
        return child || document.createTextNode("");
    }

     async function apply(locationLike, navKind, navState, navOpts = null)  {
        const __hNav = __prof.span && __prof.span("router:navigate", { kind: navKind });
        const url = new URL(
            typeof locationLike === "string" ? locationLike : locationLike.href,
            window.location.origin
        );
        const pathname = url.pathname + (url.hash || "");
        const hit = resolve(pathname);

        const from = routeSig();
        const toQuery = parseQuery(url.search);
        const historyState = navState || (history && history.state) || {};

        if (from && from.state && from.state.__rnr_key) saveScroll(from.state.__rnr_key);


                // Allow callers (like res.render) to force serverSpa even when a client route exists.
        if (serverSpaEnabled && navOpts && navOpts.forceServerSpa === true) {
            await _applyServerSpa(url, pathname, toQuery, from, navKind, historyState, __hNav);
            return;
        }




        if (hit == null) {
            if (serverSpaEnabled) {
                await _applyServerSpa(url, pathname, toQuery, from, navKind, historyState, __hNav);
                return;
            }

            if (currentMount && typeof currentMount.unmount === "function") {
                currentMount.unmount();
                currentMount = null;
            }

            const nextState = {
                path: pathname,
                params: {},
                query: toQuery,
                chain: [],
                data: [],
                redirectedFrom: null,
                state: historyState,
            };
            routeSig.set(nextState);

            // 🔥 FIX 2: Update Globals on 404/Empty State
            _CURRENT_ROUTE = nextState;
            _CURRENT_PARAMS = {};
            _CURRENT_QUERY = toQuery;

            emit("navigate:end", { to: routeSig() });
            __hNav && __hNav.end();
            restoreScroll(opts.scrollRestoration || "auto", routeSig(), from, navKind);
            return;
        }

        const toChain = chainFrom(hit.record);
        const toParams = hit.params || {};
        const to = {
            path: pathname,
            params: toParams,
            query: toQuery,
            chain: toChain,
            data: [],
            redirectedFrom: null,
            state: historyState,
        };

        // ---------- GUARDS ----------
        const g1 = await guards.runGuard(guards.beforeEach, to, from);
        if (g1.ok === false) {
            if (g1.redirect) {
                internalNavigate(g1.redirect, { replace: !!g1.replace });
                return;
            }
            if (navKind === "popstate" && from && from.path) history.pushState(history.state || {}, "", from.path);
            return;
        }

        if (from && from.chain && from.chain.length) {
            for (let i = from.chain.length - 1; i >= 0; i--) {
                const rec = from.chain[i];
                const stillThere = toChain.find((r) => r.fullPath === rec.fullPath) != null;
                if (stillThere === false && typeof rec.beforeLeave === "function") {
                    const g = await guards.runGuard(rec.beforeLeave, to, from);
                    if (g.ok === false) {
                        if (g.redirect) {
                            internalNavigate(g.redirect, { replace: !!g.replace });
                            return;
                        }
                        if (navKind === "popstate" && from && from.path)
                            history.pushState(history.state || {}, "", from.path);
                        return;
                    }
                }
            }
        }

        for (let i = 0; i < toChain.length; i++) {
            const rec = toChain[i];
            const wasThere = from && from.chain && from.chain.find((r) => r.fullPath === rec.fullPath) != null;
            if (wasThere === false && typeof rec.beforeEnter === "function") {
                const g = await guards.runGuard(rec.beforeEnter, to, from);
                if (g.ok === false) {
                    if (g.redirect) {
                        internalNavigate(g.redirect, { replace: !!g.replace });
                        return;
                    }
                    if (navKind === "popstate" && from && from.path)
                        history.pushState(history.state || {}, "", from.path);
                    return;
                }
            }
        }

        const g2 = await guards.runGuard(guards.beforeResolve, to, from);
        if (g2.ok === false) {
            if (g2.redirect) {
                internalNavigate(g2.redirect, { replace: !!g2.replace });
                return;
            }
            if (navKind === "popstate" && from && from.path) history.pushState(history.state || {}, "", from.path);
            return;
        }

        emit("navigate:will-leave", { from });
        emit("navigate:will-enter", { to });

        // ---------- LOADERS ----------
        const key = url.pathname + url.search;
        lastUrlKey = key;
        const res = await runLoaders(toChain, toParams, toQuery, key);
        const data = res.data;
        const next = { ...to, data };

        // ---------- MOUNT ----------
        const outlet = opts.outlet || document.getElementById(opts.outletId || "__app__");
        if (outlet) {
            if (currentMount && typeof currentMount.unmount === "function") {
                currentMount.unmount();
                currentMount = null;
            }

            const vnode = await renderChain(toChain, toParams, toQuery, data);

            function RouteView() {
                return vnode;
            }
            currentMount = mount(RouteView, outlet, {});
        }

        // 🔥 FIX 2: Update Globals on Successful Navigation
        // This allows getRouterSnapshot() to work for SSR/Hydration
        routeSig.set(next);
        _CURRENT_ROUTE = next;
        _CURRENT_PARAMS = next.params;
        _CURRENT_QUERY = next.query;

        emit("navigate:commit", { to: next, from });

                // Optional hook: after the serverSPA DOM morph has committed, allow the app
        // to re-hydrate SSR bindings (Rawnode View) and mount/unmount page controllers.
        if (serverSpa && typeof serverSpa.afterApply === "function") {
            try {
                const g = typeof globalThis !== "undefined" ? globalThis : window;
                await serverSpa.afterApply({
  outlet,                 // ✅ this exists in apply()
  ctx: g.__RAW_STATE__ || {},
  state: g.__RAWNODE_STATE__ || null,
  to: next,               // ✅ this exists in apply()
  from,
  url,
  pathname,
  query: toQuery,
  navKind,
});

            } catch (err) {
                try {
                    console.error("[RawNode Router] serverSpa.afterApply error:", err);
                } catch { }
            }
        }


        try {
            guards.afterEach && guards.afterEach(next, from, { reused: res.reused === true });
        } catch {}

        emit("navigate:end", { to: next, from });

        __hNav && __hNav.end();
        restoreScroll(opts.scrollRestoration || "auto", next, from, navKind);
    }

        function internalNavigate(path, navOpts = {}) {
        const state = Object.assign({}, navOpts.state || {}, {
            __rnr_key: (history.state && history.state.__rnr_key) || null,
        });
        hist.write(path, { replace: !!navOpts.replace, state });
        return apply(location.href, "navigate", state, navOpts);
    }

    const hist = createHistory({
        mode: opts.mode || "history",
        hashFallback: opts.hashFallback !== false,
        base,
        onChange: ({ path, state }, kind) => {
            apply(location.href, "popstate", state);
        },
    });

       function start() {
        const p = apply(location.href, "start", history.state || {}, null);

        // Enable SPA link capture for server-driven navigation (optional)
        if (serverSpaEnabled && serverSpaCaptureLinks && !_offServerSpaDrive) {
            const off = _installServerSpaDrive();
            _offServerSpaDrive = typeof off === "function" ? off : null;
        }

        return p;
    }


    async function preload(path, opt) {
        return prefetch.prefetch(path, opt);
    }

    const offNavigation = _installNav({ navigate: internalNavigate, preload });

    function addGuards(x) {
        guards.set(x);
        return api;
    }
    function useGuard(x) {
        return addGuards(x);
    }
    function use(plugin) {
        if (plugin && typeof plugin === "function") plugin(api);
        return api;
    }

    
    function destroy() {
        hist.destroy();
        offRouteSignal();
        offNavigation();
        try {
            _offServerSpaDrive && _offServerSpaDrive();
        } catch {}
        _offServerSpaDrive = null;

        if (currentAbort && typeof currentAbort.abort === "function") {
            try {
                currentAbort.abort();
            } catch {}
        }

        if (currentMount && typeof currentMount.unmount === "function") {
            try {
                currentMount.unmount();
            } catch {}
            currentMount = null;
        }
    }

       const api = {
        start,
        destroy,
        navigate: internalNavigate,
        prefetch: preload,
        addGuards,
        useGuard,
        on,
        off,
        onError: (fn) => guards.set({ onError: fn }),
        use,
        route: routeSig,

        // Expose serverSpa capability for MVC auto-mode decisions
        serverSpaEnabled,
        serverSpa: serverSpa ? {
            queryParam: serverSpaQueryParam,
            header: serverSpaHeader,
            stateId: serverSpaStateId,
        } : null,
    };


    return api;
}

// 🔥 FIX 3: Ensure Exports use the safe variables
export function getRouterSnapshot() {
    return {
        current: _CURRENT_ROUTE,
        params: _CURRENT_PARAMS,
        query: _CURRENT_QUERY,
    };
}

export function restoreRouterState(snap) {
    if (!snap) return;
    _CURRENT_ROUTE = snap.current;
    _CURRENT_PARAMS = snap.params;
    _CURRENT_QUERY = snap.query;
}
