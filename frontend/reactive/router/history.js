
// NEW
/* eslint-env browser */
"use strict";
// resources/assets/js/reactive/router/history.js

// UPDATED: optional profiler taps (no‑op when profiler doesn’t export these)
import * as __prof from "../libs/profile.js";

/**
 * History driver + globals for navigate/preload delegation.
 */

// Singleton-ish handles for global helpers
let _driver = null;
let _navigate = null;
let _preload = null;

function newKey() {
    return (Math.random().toString(36).slice(2, 8) + Date.now().toString(36)).toLowerCase();
}

export function createHistory({ mode = "history", hashFallback = true, base = "", onChange }) {
    const hasHistory = typeof history !== "undefined" && typeof history.pushState === "function";
    const useHash = mode === "hash" || (!hasHistory && hashFallback === true);

    function read() {
        if (useHash) {
            const h = location.hash || "#/";
            const path = h.startsWith("#") ? h.slice(1) || "/" : "/";
            return { path, state: history.state || {} };
        } else {
            return { path: location.pathname + location.search + location.hash, state: history.state || {} };
        }
    }

    function write(url, { replace = false, state = {} } = {}) {
        // UPDATED: mark programmatic history writes (push vs replace; hash vs history)
        __prof.mark &&
            __prof.mark("router:history:write", {
                replace: !!replace,
                useHash: !!useHash,
                url: String(url || ""),
            });
        const nextState = Object.assign({}, state, { __rnr_key: (state && state.__rnr_key) || newKey() });
        if (useHash) {
            const target = "#" + url.replace(/^#/, "");
            if (replace) location.replace(target);
            else location.hash = target;
            // Hash writes do not set history.state → we keep our own map if needed (omitted for size)
        } else {
            (replace ? history.replaceState : history.pushState).call(history, nextState, "", url);
        }
    }

    function go(n) {
        history.go(n | 0);
    }
    function back() {
        history.back();
    }
    function forward() {
        history.forward();
    }

    // UPDATED: mark event source for diagnostics (hashchange vs popstate)
    const handler = (kind) => () => {
        try {
            __prof.mark && __prof.mark("router:navigate:event", { kind });
        } catch {}
        //onChange && onChange(read(), 'popstate');

        // UPDATED: mark event‑source navigation (pop/hash). Kept 'popstate' arg for API stability.
        __prof.mark && __prof.mark("router:history:pop", { useHash: !!useHash });
        onChange && onChange(read(), "popstate");
    };
    const eventType = useHash ? "hashchange" : "popstate";
    const listener = handler(eventType);
    window.addEventListener(eventType, listener);
    let destroyed = false;
    function destroy() {
        if (destroyed) return;
        destroyed = true;
        window.removeEventListener(eventType, listener);
        if (_driver === driver) _driver = null;
    }

    // Expose for global navigate/preload
    const driver = { read, write, go, back, forward, useHash, destroy };
    _driver = driver;
    return driver;
}

// Global helpers delegated by createRouter
export function _installNav(fns) {
    _navigate = fns.navigate;
    _preload = fns.preload;
    return () => { if (_navigate === fns.navigate) _navigate = null; if (_preload === fns.preload) _preload = null; };
}


// UPDATED: public navigate tap (programmatic) — zero‑overhead mark
export function navigate(path, opts = {}) {
    try {
        __prof.mark && __prof.mark("router:navigate:request", { to: String(path), replace: !!(opts && opts.replace) });
    } catch {}
    __prof.mark && __prof.mark("router:navigate:public", { path: String(path || ""), replace: !!(opts && opts.replace) }); // UPDATED
    if (_navigate) return _navigate(path, opts);
}


// UPDATED: public preload tap — span follows the Promise and ends on settle
export function preload(path, opts = {}) {
    __prof.mark && __prof.mark("router:preload:public", { path: String(path || "") }); // UPDATED
    const p = _preload ? _preload(path, opts) : Promise.resolve({ ok: false });
    if (__prof.span) {
        try {
            const h = __prof.span("router:preload", { to: String(path) });
            // keep timing without changing behavior
            p.finally(() => {
                try {
                    h && h.end && h.end();
                } catch {}
            });
        } catch {}
    }
    return p;
}


export { _installRouteSig } from './signals.js';
