
'use strict';
export class ScriptManager { constructor(assetManager) { this.assets = assetManager; } load(asset, owner, options) { return this.assets.acquire({ type: asset.type || 'module', ...asset }, owner, options); } release(owner) { return this.assets.release(owner); } }
