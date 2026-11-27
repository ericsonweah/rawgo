
// NEW
/* eslint-env browser */
"use strict";
// resources/assets/js/reactive/router/prefetch.js

/**
 * Router Prefetch Module
 * ----------------------
 * Provides prefetching capabilities for route data to enhance navigation speed.
 */

import { chainFrom, sameChain } from './matcher.js';
// UPDATED: optional profiler taps (no-op if profiler not exporting span)
///import * as __prof from '../libs/profile.js';

const DEFAULT_TTL = 30_000;

export function createPrefetch({ resolve, parseQuery, runLoaders, schedule='microtask' }) {
  const cache = new Map(); // key -> { status, expiry, data, ctrl, chain }
  function poorNetwork() {
    try {
      const n = navigator.connection;
      if (!n) return false;
      if (n.saveData === true) return true;
      const et = String(n.effectiveType||'').toLowerCase();
      return et === '2g' || et === 'slow-2g';
    } catch { return false; }
  }
  async function prefetch(path, opt={}) {
    const url = new URL(path, location.origin);
    const key = url.pathname + url.search;
    const ttl = typeof opt.ttl === 'number' ? opt.ttl : DEFAULT_TTL;

    if (poorNetwork() && opt.force !== true) return { ok:true, skipped:true };

    const prev = cache.get(key);
    if (prev && prev.status === 'ready' && prev.expiry > Date.now()) return { ok:true, reused:true };
    if (prev && prev.status === 'running') return { ok:true, inflight:true };

    const hit = resolve(url.pathname + (url.hash || ''));
    if (!hit) return { ok:false, reason:'no-match' };
    const chain = chainFrom(hit.record);
    const params = hit.params || {};
    const query = parseQuery(url.search);

    const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null;
    const entry = { status:'running', ctrl, expiry: Date.now()+ttl, data:null, chain };
    cache.set(key, entry);

        const __h = __prof.span && __prof.span('router:prefetch'); // UPDATED
    try {
      const data = await runLoaders(chain, params, query, key, ctrl);
      entry.status = 'ready';
      entry.data = data.data;
      return { ok:true, reused:false };
    } catch (e) {
      cache.delete(key);
      return { ok:false, error:e };
    }finally { __h && __h.end(); } // UPDATED
  }
  function abortPrefetch(path) {
    try {
      const url = new URL(path, location.origin);
      const key = url.pathname + url.search;
      const e = cache.get(key);
      if (e && e.ctrl && e.status === 'running') { try { e.ctrl.abort(); } catch {} }
    } catch {}
  }
  function reuseIfFresh(urlKey, chain) {
    const e = urlKey ? cache.get(urlKey) : null;
    if (e && e.status === 'ready' && e.expiry > Date.now() && sameChain(chain, e.chain)) {
      return { data: e.data, reused: true };
    }
    return null;
  }
  return { prefetch, abortPrefetch, cache, reuseIfFresh };
}
