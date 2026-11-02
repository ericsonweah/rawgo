
"use strict";

/**
 * resources/assets/js/reactive/ssr/hydrate.js
 * -----------------------------------------------------------------------------
 * Client hydration helper — rebinds signals, directives, and events
 * onto SSR-rendered DOM.
 */

import { compileAll } from "../libs/compile-all.js";
import { applyDirectivesTree } from "../libs/directives.js";

/**
 * Hydrate an existing SSR-rendered container.
 * Works for both standard and inline components.
 *
 * @param {Element|string} target
 * @param {object} [ctx]
 */
export function hydrate(target = document, ctx = {}) {
  const root =
    typeof target === "string" ? document.querySelector(target) :
    target instanceof Element ? target :
    document;

  const candidates = root.querySelectorAll("[data-rn-hydrate]");
  const roots = candidates.length ? candidates : [root];

  roots.forEach(el => {
    try {
      compileAll(el, ctx);
      applyDirectivesTree(el, ctx);
    } catch (err) {
      console.error("[hydrate] failed:", err);
    }
  });
}
