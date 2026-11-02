
'use strict';

// resources/assets/js/reactive/libs/utils/active-class.js
import { computed, isSignal } from '../effect-shim.js';
export function asClass(flagSig, yes = 'active', no = '') {
  const deps = isSignal(flagSig) ? [flagSig] : [];
  return computed(() => (isSignal(flagSig) ? flagSig() : !!flagSig) ? yes : no, deps);
}
