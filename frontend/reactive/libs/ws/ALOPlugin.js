
'use strict';

// resources/assets/js/reactive/libs/ws/ALOPlugin.js
// ACK‑LO (ALO) plugin for WebSocket QoS system.
/**
 * ALOPlugin
 * ---------
 * Ensures that outgoing packets request acknowledgments and tracks retries.
 *
 * Usage:
 *   const aloPlugin = ALOPlugin();
 *   wsClient.usePlugin(aloPlugin);
 */

export function ALOPlugin() {
  return {
    name: "ALO",
    onSend(pkt) {
      pkt.ack = true;
    },
    onTimeout(pkt) {
      pkt.retry = (pkt.retry || 0) + 1;
    }
  };
}
