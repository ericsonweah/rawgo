
'use strict';

import { byteLength, deepFreeze, normalizeUrl, toArray } from '../internal/utils.js';

export const AssetType = Object.freeze({
  MODULE: 'module', SCRIPT: 'script', STYLE: 'style', INLINE_STYLE: 'inline-style', IMAGE: 'image', FONT: 'font', FETCH: 'fetch', JSON: 'json', WORKER: 'worker', MEDIA: 'media', PRECONNECT: 'preconnect', PRELOAD: 'preload', MODULE_PRELOAD: 'module-preload',
});

const TYPES = new Set(Object.values(AssetType));

export class AssetDescriptor {
  constructor(input, defaults = {}) {
    const source = typeof input === 'string' ? { id: input, url: input } : { ...(input || {}) };
    this.id = String(source.id || source.name || source.url || '');
    if (!this.id) throw new TypeError('Asset descriptor requires id or url.');
    this.type = source.type || inferType(source.url || this.id);
    if (!TYPES.has(this.type)) throw new TypeError(`Unsupported asset type: ${this.type}`);
    this.url = source.url == null ? null : String(source.url);
    this.content = source.content == null ? null : String(source.content);
    this.dependencies = Object.freeze(toArray(source.dependencies || source.dependsOn).map(String));
    this.owner = source.owner || defaults.owner || null;
    this.scope = source.scope || defaults.scope || 'page';
    this.priority = source.priority || defaults.priority || 'normal';
    this.critical = source.critical === true;
    this.blocking = source.blocking ?? this.critical;
    this.preload = source.preload ?? this.critical;
    this.activate = source.activate !== false;
    this.unload = source.unload || (this.type === AssetType.MODULE || this.type === AssetType.SCRIPT ? 'never' : 'when-unused');
    this.integrity = source.integrity || null;
    this.nonce = source.nonce || null;
    this.crossorigin = source.crossorigin ?? source.crossOrigin ?? null;
    this.referrerpolicy = source.referrerpolicy ?? source.referrerPolicy ?? null;
    this.media = source.media || null;
    this.as = source.as || inferAs(this.type);
    this.fetchpriority = source.fetchpriority ?? source.fetchPriority ?? null;
    this.cache = source.cache || 'default';
    this.timeoutMs = Number(source.timeoutMs) || Number(defaults.timeoutMs) || 30_000;
    this.retries = Math.max(0, Number(source.retries) || 0);
    this.fallback = source.fallback || null;
    this.attributes = deepFreeze({ ...(source.attributes || {}) });
    this.lifecycle = source.lifecycle || null;
    this.metadata = deepFreeze({ ...(source.metadata || {}) });
    this.estimatedBytes = Number(source.estimatedBytes) || byteLength(this.content) || 1;
    Object.freeze(this);
  }
  resolve(base) { return this.url ? normalizeUrl(this.url, base).href : null; }
  toJSON() { return { ...this, dependencies: [...this.dependencies], attributes: { ...this.attributes }, metadata: { ...this.metadata } }; }
}

export function inferType(url = '') {
  const value = String(url).split(/[?#]/)[0].toLowerCase();
  if (/\.(?:mjs|js)$/.test(value)) return AssetType.MODULE;
  if (/\.css$/.test(value)) return AssetType.STYLE;
  if (/\.(?:png|jpe?g|gif|webp|avif|svg|ico)$/.test(value)) return AssetType.IMAGE;
  if (/\.(?:woff2?|ttf|otf)$/.test(value)) return AssetType.FONT;
  if (/\.json$/.test(value)) return AssetType.JSON;
  if (/\.(?:mp4|webm|mp3|ogg|wav)$/.test(value)) return AssetType.MEDIA;
  return AssetType.FETCH;
}
function inferAs(type) { return ({ [AssetType.STYLE]: 'style', [AssetType.MODULE]: 'script', [AssetType.SCRIPT]: 'script', [AssetType.IMAGE]: 'image', [AssetType.FONT]: 'font', [AssetType.FETCH]: 'fetch', [AssetType.JSON]: 'fetch', [AssetType.MEDIA]: 'video' })[type] || null; }
export function asset(input, defaults) { return input instanceof AssetDescriptor ? input : new AssetDescriptor(input, defaults); }
