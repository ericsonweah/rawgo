
'use strict';
export class PreloadManager { constructor(assetManager) { this.assets = assetManager; } preload(assets, options = {}) { const tx = this.assets.begin(options); tx.plan(assets); return tx.preload().then(() => tx); } }
