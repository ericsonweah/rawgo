
'use strict';

import { sleep, throwIfAborted, withTimeout } from '../internal/utils.js';
import { AssetType } from './AssetDescriptor.js';

function applyAttributes(node, descriptor, csp) {
  if (descriptor.integrity) node.integrity = descriptor.integrity;
  if (descriptor.crossorigin != null) node.crossOrigin = descriptor.crossorigin === true ? 'anonymous' : descriptor.crossorigin;
  if (descriptor.referrerpolicy) node.referrerPolicy = descriptor.referrerpolicy;
  if (descriptor.media) node.media = descriptor.media;
  if (descriptor.fetchpriority) node.fetchPriority = descriptor.fetchpriority;
  for (const [key, value] of Object.entries(descriptor.attributes || {})) if (value != null && value !== false) node.setAttribute(key, value === true ? '' : String(value));
  if (descriptor.nonce) node.setAttribute('nonce', descriptor.nonce); else csp?.apply?.(node);
  return node;
}
function waitNode(node, timeoutMs, signal) {
  return withTimeout(new Promise((resolve, reject) => {
    const cleanup = () => { node.removeEventListener('load', onLoad); node.removeEventListener('error', onError); signal?.removeEventListener?.('abort', onAbort); };
    const onLoad = () => { cleanup(); resolve(node); };
    const onError = () => { cleanup(); try { node.remove?.(); } catch {} reject(new Error(`Asset failed to load: ${node.src || node.href}`)); };
    const onAbort = () => { cleanup(); try { node.remove?.(); } catch {} reject(signal.reason || new Error('Asset load aborted.')); };
    node.addEventListener('load', onLoad, { once: true }); node.addEventListener('error', onError, { once: true }); signal?.addEventListener?.('abort', onAbort, { once: true });
  }), timeoutMs, { signal, message: `Asset load timed out after ${timeoutMs}ms` }).catch((error) => {
    try { node.remove?.(); } catch {}
    throw error;
  });
}

export async function loadAsset(descriptor, context = {}) {
  throwIfAborted(context.signal);
  const document = context.document || globalThis.document || null;
  const url = descriptor.url ? context.resolveUrl(descriptor) : null;
  if (!document) return { descriptor, url, state: 'collected', value: null, node: null };
  return withRetries(async () => {
    throwIfAborted(context.signal);
    switch (descriptor.type) {
      case AssetType.MODULE: {
        const module = await context.importPolicy.import({ ...descriptor, url }, { base: document.baseURI });
        return { descriptor, url, state: 'loaded', value: module, node: null };
      }
      case AssetType.SCRIPT: {
        const node = applyAttributes(document.createElement('script'), descriptor, context.csp); node.src = url; node.async = descriptor.attributes?.async !== false;
        const pending = waitNode(node, descriptor.timeoutMs, context.signal); document.head.appendChild(node); await pending; return { descriptor, url, state: 'loaded', node, value: node };
      }
      case AssetType.STYLE: {
        const node = applyAttributes(document.createElement('link'), descriptor, context.csp); node.rel = 'stylesheet'; node.href = url;
        const pending = waitNode(node, descriptor.timeoutMs, context.signal); document.head.appendChild(node); await pending; return { descriptor, url, state: 'loaded', node, value: node };
      }
      case AssetType.INLINE_STYLE: {
        const node = applyAttributes(document.createElement('style'), descriptor, context.csp); node.textContent = descriptor.content || ''; document.head.appendChild(node); return { descriptor, url: null, state: 'loaded', node, value: node };
      }
      case AssetType.IMAGE: {
        if (typeof globalThis.Image !== 'function') throw new Error('Image is not available in this runtime.');
        const image = new globalThis.Image(); if (descriptor.crossorigin) image.crossOrigin = descriptor.crossorigin; image.src = url;
        await withTimeout(image.decode ? image.decode().catch(() => new Promise((resolve, reject) => { image.onload = resolve; image.onerror = reject; })) : new Promise((resolve, reject) => { image.onload = resolve; image.onerror = reject; }), descriptor.timeoutMs, { signal: context.signal });
        return { descriptor, url, state: 'loaded', value: image, node: null };
      }
      case AssetType.FONT: {
        if (globalThis.FontFace && descriptor.metadata?.family) { const face = new FontFace(descriptor.metadata.family, `url(${JSON.stringify(url)})`, descriptor.attributes); await face.load(); document.fonts?.add?.(face); return { descriptor, url, state: 'loaded', value: face, node: null }; }
        return loadLinkHint(descriptor, context, 'preload', 'font');
      }
      case AssetType.PRECONNECT: return loadLinkHint(descriptor, context, 'preconnect', null);
      case AssetType.PRELOAD: return loadLinkHint(descriptor, context, 'preload', descriptor.as);
      case AssetType.MODULE_PRELOAD: return loadLinkHint(descriptor, context, 'modulepreload', 'script');
      case AssetType.WORKER: { if (typeof globalThis.Worker !== 'function') throw new Error('Worker is not available in this runtime.'); const worker = new globalThis.Worker(url, { type: descriptor.attributes?.type || 'module', name: descriptor.attributes?.name }); return { descriptor, url, state: 'loaded', value: worker, node: null }; }
      case AssetType.JSON:
      case AssetType.FETCH:
      case AssetType.MEDIA: {
        const response = await fetch(url, { signal: context.signal, cache: descriptor.cache, credentials: descriptor.attributes?.credentials });
        if (!response.ok) throw new Error(`Asset fetch failed (${response.status}): ${url}`);
        const value = descriptor.type === AssetType.JSON ? await response.json() : response;
        return { descriptor, url, state: 'loaded', value, node: null };
      }
      default: throw new Error(`No asset loader for ${descriptor.type}`);
    }
  }, Number(descriptor.retries) || 0, context.signal);
}

async function loadLinkHint(descriptor, context, rel, as) { const document = context.document || globalThis.document; const node = applyAttributes(document.createElement('link'), descriptor, context.csp); node.rel = rel; node.href = context.resolveUrl(descriptor); if (as) node.as = as; document.head.appendChild(node); return { descriptor, url: node.href, state: 'loaded', node, value: node }; }
async function withRetries(fn, retries, signal) { let last; for (let attempt = 0; attempt <= retries; attempt++) { try { return await fn(); } catch (error) { last = error; if (attempt >= retries) break; await sleep(Math.min(1000, 50 * 2 ** attempt), { signal }); } } throw last; }
