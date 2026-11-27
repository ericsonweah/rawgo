
// resources/assets/js/reactive/libs/live/live-runtime.js
"use strict";

import { liveBus } from "./LiveBus.js";
import { applyDomPatch } from "./applyDomPatch.js";

/**
 * Live Runtime
 * ------------
 * Executes server-driven DOM instructions.
 * Listens to LiveBus only.
 */

let mounted = false;

export function startLiveRuntime(opts = {}) {
  if (mounted) return;
  mounted = true;

  // DOM patch stream
  liveBus.on("live:patch", patch => {
    applyDomPatch(patch);
  });

  // Lifecycle hooks
  liveBus.on("live:connect", () => {
    opts.onConnect?.();
  });

  liveBus.on("live:disconnect", () => {
    opts.onDisconnect?.();
  });

  liveBus.on("live:hydrate", payload => {
    opts.onHydrate?.(payload);
  });

  liveBus.on("live:error", err => {
    console.error("[RawNode Live]", err);
    opts.onError?.(err);
  });
}

/**
 * Stop runtime (HMR / teardown / testing)
 */
export function stopLiveRuntime() {
  mounted = false;
  liveBus.clear();
}


export function assertLiveTransport(ws) {
    if (!ws || typeof ws.emitALO !== "function") {
        throw new Error(
            "[RawNode Live] Invalid transport: Live requires RawSocket (emitALO missing)"
        );
    }
}
