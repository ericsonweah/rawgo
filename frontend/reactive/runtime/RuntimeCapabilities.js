
'use strict';

function safeCheck(fn) {
  try { return Boolean(fn()); } catch { return false; }
}

export function detectRuntimeCapabilities() {
  return Object.freeze({
    dom: safeCheck(() => typeof document !== 'undefined'),
    window: safeCheck(() => typeof window !== 'undefined'),
    server: safeCheck(() => typeof process !== 'undefined' && !!process.versions?.node),
    fetch: safeCheck(() => typeof fetch === 'function'),
    streams: safeCheck(() => typeof ReadableStream === 'function'),
    webSocket: safeCheck(() => typeof WebSocket === 'function'),
    worker: safeCheck(() => typeof Worker === 'function'),
    serviceWorker: safeCheck(() => typeof navigator !== 'undefined' && 'serviceWorker' in navigator),
    indexedDB: safeCheck(() => typeof indexedDB !== 'undefined' && indexedDB !== null),
    broadcastChannel: safeCheck(() => typeof BroadcastChannel === 'function'),
    intersectionObserver: safeCheck(() => typeof IntersectionObserver === 'function'),
    resizeObserver: safeCheck(() => typeof ResizeObserver === 'function'),
    mutationObserver: safeCheck(() => typeof MutationObserver === 'function'),
    requestIdleCallback: safeCheck(() => typeof requestIdleCallback === 'function'),
    viewTransitions: safeCheck(() => typeof document !== 'undefined' && typeof document.startViewTransition === 'function'),
    trustedTypes: safeCheck(() => typeof trustedTypes !== 'undefined'),
    adoptedStyleSheets: safeCheck(() => typeof Document !== 'undefined' && 'adoptedStyleSheets' in Document.prototype),
    crypto: safeCheck(() => !!globalThis.crypto),
    structuredClone: safeCheck(() => typeof structuredClone === 'function'),
    asyncDispose: safeCheck(() => typeof Symbol.asyncDispose === 'symbol'),
  });
}
