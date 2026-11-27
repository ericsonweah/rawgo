
'use strict';

// resources/assets/js/reactive/libs/ws/qos/plugins/ALOPlugin.js
// ACK‑LO (ALO) plugin for WebSocket QoS system.
/**
 * ALOPlugin
 * ---------
 * Ensures that outgoing packets have unique IDs and request acknowledgments.
 *
 * Usage:
 *   const aloPlugin = ALOPlugin();
 *   wsClient.usePlugin(aloPlugin);
 */
export function ALOPlugin() {
    return {
        name: "ALO",

        onSend(packet) {
            if (!packet.id) {
                packet.id = crypto.randomUUID
                    ? crypto.randomUUID()
                    : Math.random().toString(36).slice(2);
            }
            packet.ack = true;
        },

        onAck(packet) {
            // ACK handling is usually done by a tracker plugin
        }
    };
}
