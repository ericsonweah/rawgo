

'use strict';

// resources/assets/js/reactive/libs/ws/plugins/OfflinePlugin.js
/**
 * OfflinePlugin
 * -------------
 * A WebSocket plugin that buffers outgoing messages when offline
 * and flushes them when back online.
 */

export class OfflinePlugin {
    constructor() {
        this.queue = [];
        this.isReady = false;
    }

    setReady(ready, flushFn) {
        this.isReady = ready;
        if (ready && flushFn) {
            this.flush(flushFn);
        }
    }

    onSend(packet) {
        if (!this.isReady) {
            // Buffer the packet
            this.queue.push(packet);
            return false; // Stop processing (don't send yet)
        }
        return true; // Continue
    }

    flush(sendFn) {
        while (this.queue.length > 0) {
            const packet = this.queue.shift();
            sendFn(packet);
        }
    }
}
