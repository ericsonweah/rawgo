
'use strict';
export class FontManager { constructor(assetManager) { this.assets = assetManager; } load(asset, owner, options) { return this.assets.acquire({ type: 'font', ...asset }, owner, options); } }
