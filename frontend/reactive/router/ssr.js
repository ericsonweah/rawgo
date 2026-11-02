
// NEW
"use strict";

// resources/assets/js/reactive/router/ssr.js

/**
 * Minimal SSR helpers (Node ESM).
 * These are intentionally tiny; they do not pull DOM or History.
 */

import { buildRecords, matchOne, chainFrom } from './matcher.js';

export function serializeInitialMatch(url, routes, { base='' }={}) {
  const u = new URL(url, 'http://localhost');
  const records = buildRecords(routes, null);
  const hit = (() => {
    const path = u.pathname + (u.hash || '');
    for (let i=0;i<records.length;i++) {
      const m = matchOne(path, records[i]);
      if (m) return m;
    }
    return null;
  })();
  if (!hit) return { url: u.toString(), match: null };
  const chain = chainFrom(hit.record);
  return { url: u.toString(), match: { path: u.pathname + (u.hash || ''), params: hit.params, search: u.search, chain: chain.map(r => r.fullPath) } };
}

export function hydrate(router, serialized) {
  // Router create/start should be called before
  if (!serialized || !serialized.match) return;
  // Safe attach: if current location differs, we don’t force replace (app decides)
  // Consumers can compare and decide to navigate immediately to serialized.url.
  return;
}
