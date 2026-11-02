
"use strict";

// resources/assets/js/reactive/ssr/serializeState.js

/**
 * resources/assets/js/reactive/ssr/serializeState.js
 * -----------------------------------------------------------------------------
 * Collects active signals and router state into a JSON blob for inline <script>
 * injection. Enables client hydration with identical reactive values.
 */

import { getActiveSignalsSnapshot } from "../libs/reactivity.js"; // implement small helper if not present
import { getRouterSnapshot } from "../router/createRouter.js";    // export from router for prefetch restore

/**
 * Serialize application state for hydration.
 * @param {object} ctx - context bag (optional additional keys)
 * @returns {string} HTML <script> tag containing serialized state.
 */
function _escapeAttr(v) {
  return String(v)
    .replace(/&/g, "&amp;")
    .replace(/"/g, "&quot;")
    .replace(/</g, "&lt;");
}

export function serializeState(ctx = {}, opts = {}) {
  const signals = Object.hasOwn(opts, 'signals') ? opts.signals : (opts.runtime?.snapshotSignals?.() ?? (getActiveSignalsSnapshot ? getActiveSignalsSnapshot() : {}));
  const router = Object.hasOwn(opts, 'router') ? opts.router : (getRouterSnapshot ? getRouterSnapshot() : {});

  const payload = {
    v: 1,
    signals,
    router,
    ctx,
  };

  // Prevent `</script>` breakouts by escaping `<`
  const json = JSON.stringify(payload).replace(/</g, "\\u003C");

  const id = opts.id || "__RAWNODE_STATE__";
  const nonceAttr = opts.nonce ? ` nonce="${_escapeAttr(opts.nonce)}"` : "";

  return `<script type="application/json" id="${_escapeAttr(id)}"${nonceAttr}>${json}</script>`;
}
