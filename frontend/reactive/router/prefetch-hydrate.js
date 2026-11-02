
"use strict";

// resources/assets/js/reactive/router/prefetch-hydrate.js

/**
 * Prefetch Hydrate
 * -----------------------------------------------------------------------------
 * Auto-restore route state after hydration. If prefetch data exists (SWR),
 * this loads it into router cache so page is interactive instantly.
 */

import { restoreRouterState } from "./createRouter.js";
import { createCache } from "../libs/create-cache.js"; // ✅ corrected import

export function prefetchHydrate() {
  try {
    const el = document.getElementById("__RAWNODE_STATE__");
    if (!el || !el.textContent) return;
    const state = JSON.parse(el.textContent);
    if (state.router) {
      restoreRouterState(state.router);
      const cache = createCache({ swr: true });
      if (state.ctx && state.ctx.prefetch) {
        for (const [k, v] of Object.entries(state.ctx.prefetch)) {
          cache.set(k, v, 30000); // preload with 30s TTL
        }
      }
    }
  } catch (err) {
    console.error("[prefetchHydrate] error:", err);
  }
}
