
'use strict';

// resources/assets/js/reactive/libs/ws/RawSocketCore.js
/**
 * RawSocketCore
 * -------------
 * A minimal WebSocket core for event-based communication with ACK support.
 */
export class RawSocketCore {
  constructor(sendFn) {
    this.send = sendFn;
    this.listeners = new Map();
    this.acks = new Map();
    this.seq = 0;
  }

  on(event, fn) {
    (this.listeners.get(event) ?? this.listeners.set(event, new Set()).get(event)).add(fn);
  }

  emit(event, data, wantsAck = false) {
    const id = wantsAck ? ++this.seq : null;
    this.send({ t: "e", n: event, d: data, id });
    if (!wantsAck) return;

    return new Promise((resolve, reject) => {
      this.acks.set(id, resolve);
      setTimeout(() => {
        if (this.acks.delete(id)) reject(new Error("ACK timeout"));
      }, 1500);
    });
  }

  receive(packet) {
    if (packet.t === "a" && this.acks.has(packet.id)) {
      this.acks.get(packet.id)(packet.d);
      this.acks.delete(packet.id);
      return;
    }
    this.listeners.get(packet.n)?.forEach(fn => fn(packet.d));
  }
}
