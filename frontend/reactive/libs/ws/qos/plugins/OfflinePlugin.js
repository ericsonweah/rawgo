
'use strict';

// resources/assets/js/reactive/libs/ws/qos/plugins/OfflinePlugin.js
/**
 * OfflinePlugin
 * -------------
 * A WebSocket QoS plugin that buffers outgoing packets when offline
 * and flushes them when back online.
 */ 
export class OfflinePlugin {
    constructor() {
        this.queue = [];
        this.ready = false;
        this.flushFn = null;
    }

    setReady(isReady, flushFn) {
        this.ready = isReady;
        this.flushFn = flushFn || this.flushFn;

        if (this.ready && this.flushFn) {
            while (this.queue.length) {
                const pkt = this.queue.shift();
                this.flushFn(pkt);
            }
        }
    }

    onSend(packet) {
        if (!this.ready) {
            this.queue.push(packet);
            return false; // stop send
        }
        return true;
    }
}
