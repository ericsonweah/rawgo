
'use strict';

export class AssetCollector {
  constructor(assetManager) { this.assetManager = assetManager; this.ids = new Set(); }
  add(assets) { for (const descriptor of this.assetManager.plan(assets)) { this.ids.add(descriptor.id); this.assetManager.ssrCollected.set(descriptor.id, descriptor); } return this; }
  descriptors() { return [...this.ids].map((id) => this.assetManager.manifest.get(id)).filter(Boolean); }
  renderHead() { return this.descriptors().map((asset) => { const url = asset.resolve(this.assetManager.base); if (asset.type === 'style') return `<link rel="stylesheet" href="${escapeAttribute(url)}"${attrs(asset)}>`; if (asset.type === 'module') return `<link rel="modulepreload" href="${escapeAttribute(url)}"${attrs(asset)}>`; if (asset.type === 'preload' || asset.type === 'module-preload') return `<link rel="${asset.type === 'module-preload' ? 'modulepreload' : 'preload'}" href="${escapeAttribute(url)}"${asset.as ? ` as="${escapeAttribute(asset.as)}"` : ''}${attrs(asset)}>`; if (asset.type === 'preconnect') return `<link rel="preconnect" href="${escapeAttribute(url)}"${attrs(asset)}>`; return ''; }).filter(Boolean).join('\n'); }
  renderScripts() { return this.descriptors().filter((asset) => asset.type === 'module' || asset.type === 'script').map((asset) => `<script${asset.type === 'module' ? ' type="module"' : ''} src="${escapeAttribute(asset.resolve(this.assetManager.base))}"${attrs(asset)}></script>`).join('\n'); }
}
function attrs(asset) { return `${asset.integrity ? ` integrity="${escapeAttribute(asset.integrity)}"` : ''}${asset.crossorigin ? ` crossorigin="${escapeAttribute(asset.crossorigin === true ? 'anonymous' : asset.crossorigin)}"` : ''}${asset.nonce ? ` nonce="${escapeAttribute(asset.nonce)}"` : ''}`; }

function escapeAttribute(value) { return String(value ?? '').replace(/[&\"<>']/g, char => ({'&':'&amp;','\"':'&quot;','<':'&lt;','>':'&gt;',"'":'&#39;'}[char])); }
