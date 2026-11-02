
'use strict';

// resources/assets/js/reactive/router/use-active.js
/**
 * useActive
 * ----------
 * Reactive signal that indicates if the current route matches a target path.
 *
 * This is useful for highlighting active navigation links.
 *  
 * Usage:
 * */ 
// useActive(router, to, { exact?, includeQuery?, includeHash? }) -> signal<boolean>
// - router: the instance returned by createRouter(...)
// - to: string | signal<string> | () => string
// - options:
//     exact:         default false (prefix match when false)
//     includeQuery:  default false (ignore ?query by default)
//     includeHash:   default false (ignore #hash by default)

import { computed, isSignal } from '../libs/effect-shim.js';

function normalizePath(p) {
  if (!p) return '/';
  // remove trailing slash except for root
  return (p.length > 1 && p.endsWith('/')) ? p.slice(0, -1) : p;
}

function pathsMatch(cur, tgt, exact) {
  const A = normalizePath(cur);
  const B = normalizePath(tgt);
  if (exact) return A === B;
  if (B === '/') return A === '/';
  return A === B || A.startsWith(B + '/'); // prefix on segment boundary
}

export function useActive(router, to, opts = {}) {
  const routeSig = router.useRoute();
  const exact        = !!opts.exact;
  const includeQuery = !!opts.includeQuery;
  const includeHash  = !!opts.includeHash;

  // Turn `to` into a getter
  const toGetter = isSignal(to)
    ? to                                  // signal<string>
    : (typeof to === 'function' ? to : () => to); // () => string | string

  // Build deps for the computed
  const deps = [routeSig];
  if (isSignal(to)) deps.push(to);

  return computed(() => {
    const r = routeSig();
    const href = String(toGetter() ?? '/');

    try {
      const cur = new URL(r?.path || '/', window.location.origin);
      const tgt = new URL(href,          window.location.origin);

      // Compare pathname (exact or prefix)
      if (!pathsMatch(cur.pathname, tgt.pathname, exact)) return false;

      // Optionally require query/hash equality
      if (includeQuery && cur.search !== tgt.search) return false;
      if (includeHash  && cur.hash   !== tgt.hash)   return false;

      return true;
    } catch {
      return false;
    }
  }, deps);
}
