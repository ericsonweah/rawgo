
// NEW
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/router/guards.js

/**
 * Create Router Guards
 * --------------------
 * Provides a structure to define and run navigation guards for routing.
 *
 * Usage:
 *   import { createGuards } from './router/guards.js';
 *   const guards = createGuards();
 *   guards.set({
 *     beforeEach: async (to, from) => { ... },
 *     onError: (err, context) => { ... }
 *   });
 */

export function createGuards() {
  const g = {
    beforeEach: null,
    beforeResolve: null,
    afterEach: null,
    onError: null
  };
  function set(x={}) {
    if (typeof x.beforeEach === 'function') g.beforeEach = x.beforeEach;
    if (typeof x.beforeResolve === 'function') g.beforeResolve = x.beforeResolve;
    if (typeof x.afterEach === 'function') g.afterEach = x.afterEach;
    if (typeof x.onError === 'function') g.onError = x.onError;
    return api;
  }
  async function runGuard(fn, to, from) {
    if (typeof fn !== 'function') return { ok:true };
    try {
      const res = await fn(to, from);
      if (res === false) return { ok:false, cancel:true };
      if (typeof res === 'string') return { ok:false, redirect:res };
      if (res && typeof res === 'object' && typeof res.redirect === 'string') return { ok:false, redirect:res.redirect, replace:!!res.replace };
      return { ok:true };
    } catch (err) {
      try { g.onError && g.onError(err, { to, from }); } catch (_) {}
      return { ok:false, error:err };
    }
  }
  const api = { ...g, set, runGuard };
  return api;
}
