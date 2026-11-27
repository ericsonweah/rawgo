
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { createLiveEnvelope } from '../live/LiveProtocol.js';
export class FakeLiveConnection extends EventBus { constructor() { super(); this.sent = []; this.state = 'idle'; } async connect() { this.state = 'open'; this.emit('open', this); return this; } send(type, payload, options = {}) { const packet = typeof type === 'object' ? type : createLiveEnvelope(type, payload, options); this.sent.push(packet); return options.ack ? Promise.resolve({ type: 'ack', ackId: packet.id, payload: { ok: true } }) : packet; } receive(type, payload, options = {}) { const packet = createLiveEnvelope(type, payload, options); this.emit(type, payload, packet); this.emit('packet', packet); return packet; } async close() { this.state = 'closed'; super.close(); } }
