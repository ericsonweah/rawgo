
'use strict';
export class ImageManager { constructor(assetManager) { this.assets = assetManager; } load(asset, owner, options) { return this.assets.acquire({ type: 'image', ...asset }, owner, options); } }
