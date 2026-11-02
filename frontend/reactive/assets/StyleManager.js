
'use strict';
export class StyleManager { constructor(assetManager) { this.assets = assetManager; } load(asset, owner, options) { return this.assets.acquire({ type: 'style', ...asset }, owner, options); } release(owner) { return this.assets.release(owner); } }
