
'use strict';
export class FakeAssetLoader { constructor() { this.loaded = []; this.failed = new Set(); } fail(id) { this.failed.add(id); return this; } async load(descriptor) { if (this.failed.has(descriptor.id)) throw new Error(`Simulated asset failure: ${descriptor.id}`); this.loaded.push(descriptor.id); return { descriptor, state: 'loaded', value: descriptor.id, node: null }; } }
