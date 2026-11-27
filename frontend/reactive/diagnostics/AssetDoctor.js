
'use strict';
export class AssetDoctor { constructor(manager) { this.manager = manager; } run() { const cycles = []; for (const descriptor of this.manager.manifest.values()) { try { this.manager.plan([descriptor.id]); } catch (error) { cycles.push({ id: descriptor.id, error: error.message }); } } return { ok: !cycles.length, assets: this.manager.manifest.entries.size, cycles, snapshot: this.manager.snapshot() }; } }
