
"use strict";

// resources/assets/js/reactive/ssr/hydrateState.js

/**
 *  resources/assets/js/reactive/ssr/hydrateState.js
 * -----------------------------------------------------------------------------
 * Rehydrates signal values and router state on client startup.
 */

import { restoreSignals } from "../libs/reactivity.js";
import { restoreRouterState } from "../router/createRouter.js";

export function hydrateState() {
  try {
    const el = document.getElementById("__RAWNODE_STATE__");
    if (!el || !el.textContent) return null;

    const state = JSON.parse(el.textContent);

    // Keep canonical globals aligned with serverSPA’s merge behavior
    const g = typeof globalThis !== "undefined" ? globalThis : window;
    g.__RAWNODE_STATE__ = state;
    if (state && state.ctx) g.__RAW_STATE__ = state.ctx;

    if (state && state.signals) restoreSignals(state.signals);
    if (state && state.router) restoreRouterState(state.router);

    // Back-compat flag
    if (typeof window !== "undefined") window.__RAWNODE_HYDRATED__ = true;

    return state;
  } catch (err) {
    console.error("[hydrateState] error:", err);
    return null;
  }
}
