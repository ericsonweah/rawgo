'use strict';
export class LiveRoomInspector {
  constructor({ engine = null } = {}) { this.engine = engine; }
  snapshot() {
    const rooms = this.engine?.rooms?.snapshot?.() || this.engine?.presence?.rooms?.() || [];
    return Array.isArray(rooms) ? rooms.map((room) => ({ name: room?.name || room, members: room?.members?.length ?? null })) : [];
  }
}
export default LiveRoomInspector;
