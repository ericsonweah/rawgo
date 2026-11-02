
// NEW
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/router/signals.js

/**
 * Router Signals
 * --------------
 * Provides reactive signals for the current route, parameters, and query.
 */

import { signal, effect } from '../libs/reactivity.js'; // your existing tiny signals

// Internal singleton (installed by createRouter)
let _routeSig = null;

export function _installRouteSig(sig) { _routeSig = sig; return () => { if (_routeSig === sig) _routeSig = null; }; }

export function useRoute() { return _routeSig; }
export function useParams() {
  const s = signal({});
  const source = _routeSig;
  s.stop = effect(() => s.set(source?.()?.params || {}), null, { sync: true });
  return s;
}
export function useQuery() {
  const s = signal({});
  const source = _routeSig;
  s.stop = effect(() => s.set(source?.()?.query || {}), null, { sync: true });
  return s;
}
