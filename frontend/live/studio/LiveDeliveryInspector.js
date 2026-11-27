'use strict';
export class LiveDeliveryInspector {
  constructor({ engine = null } = {}) { this.engine = engine; }
  snapshot() {
    return {
      pending: this.engine?.operations?.pending?.() || [],
      offline: this.engine?.Browser?.offline?.snapshot?.() || this.engine?.offline?.snapshot?.() || null,
      transport: this.engine?.ws?.status?.() || this.engine?.transport?.status?.() || this.engine?.client?.status?.() || null,
      batches: this.engine?.Browser?.batches?.snapshot?.() || this.engine?.batch?.snapshot?.() || null,
    };
  }
}
export default LiveDeliveryInspector;
