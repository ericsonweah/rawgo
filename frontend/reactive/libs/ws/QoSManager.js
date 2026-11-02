
'use strict';

// resources/assets/js/reactive/libs/ws/qos/QoSManager.js
/**
 * QoSManager - Manages WebSocket QoS plugins.
 */ 
export class QoSManager {
  plugins = [];

  use(p) { this.plugins.push(p); }

  send(packet, ctx) {
    for (const p of this.plugins) {
      if (p.onSend?.(packet, ctx) === false) return false;
    }
    return true;
  }

  ack(packet, ctx) {
    this.plugins.forEach(p => p.onAck?.(packet, ctx));
  }
}
