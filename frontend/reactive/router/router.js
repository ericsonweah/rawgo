
// NEW
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/router/router.js

/**
 * /router – public surface
 * Zero-deps, build-free. ESM + tiny IIFE friendly.
 */

export { createRouter } from './createRouter.js';          // NEW
export { navigate, preload } from './history.js';          // NEW
export { Link } from './link.js';                          // NEW
export { useRoute, useParams, useQuery } from './signals.js'; // NEW

// Optional extras (kept tiny)
export { withTransitions } from './with-transitions.js';   // NEW
export * as ssr from './ssr.js';                           // NEW

// Internal helpers
export { _installRouteSig, _installNav } from './history.js';
