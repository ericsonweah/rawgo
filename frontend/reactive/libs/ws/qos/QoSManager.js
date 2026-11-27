
'use strict';

// resources/assets/js/reactive/libs/ws/qos/QoSManager.js
/**
 * QoSManager
 * ----------
 * Manages WebSocket QoS plugins.
 */ 
export class QoSManager {
    constructor() {
        this.plugins = [];
    }

    use(plugin) {
        if (plugin && typeof plugin === "object") {
            this.plugins.push(plugin);
        }
    }

    /** Called BEFORE sending */
    send(packet, ctx = {}) {
        for (const p of this.plugins) {
            if (typeof p.onSend === "function") {
                const res = p.onSend(packet, ctx);
                if (res === false) return false; // veto
            }
        }
        return true;
    }

    /** Called AFTER receiving */
    ack(packet, ctx = {}) {
        for (const p of this.plugins) {
            if (typeof p.onAck === "function") {
                p.onAck(packet, ctx);
            }
        }
    }

    /** Called on timeout / retry events */
    timeout(packet, ctx = {}) {
        for (const p of this.plugins) {
            if (typeof p.onTimeout === "function") {
                p.onTimeout(packet, ctx);
            }
        }
    }
}
