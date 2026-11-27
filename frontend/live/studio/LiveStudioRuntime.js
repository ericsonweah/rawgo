'use strict';

import { LiveComponentInspector } from './LiveComponentInspector.js';
import { LiveTreeInspector } from './LiveTreeInspector.js';
import { LiveStateInspector } from './LiveStateInspector.js';
import { LiveRoomInspector } from './LiveRoomInspector.js';
import { LiveDeliveryInspector } from './LiveDeliveryInspector.js';

export class LiveStudioRuntime {
  constructor({ engine = globalThis.RawNode?.Live || globalThis.RawNodeLive || globalThis.rawnodeLive || null, root = globalThis.document || null } = {}) {
    this.engine = engine; this.root = root;
    this.components = new LiveComponentInspector({ root, engine });
    this.tree = new LiveTreeInspector({ root });
    this.state = new LiveStateInspector({ engine });
    this.rooms = new LiveRoomInspector({ engine });
    this.delivery = new LiveDeliveryInspector({ engine });
  }
  snapshot() {
    return {
      components: this.components.list(), tree: this.tree.snapshot(), state: this.state.snapshot(),
      rooms: this.rooms.snapshot(), delivery: this.delivery.snapshot(), timestamp: Date.now(),
    };
  }
}

export function createLiveStudioRuntime(options = {}) { return new LiveStudioRuntime(options); }
export default LiveStudioRuntime;
