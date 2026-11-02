
'use strict';

// resources/assets/js/reactive/isomorphic/client/boot.js

import { router } from '../../providers/RouteServiceProvider.js';

const G = typeof globalThis !== 'undefined' ? globalThis : window;
const STATE_KEY = Symbol.for('RawNodeReactive.IsomorphicBootState');

function state() {
  if (!G[STATE_KEY]) {
    G[STATE_KEY] = {
      promise: null,
      handle: null,
      closed: false,
    };
  }

  return G[STATE_KEY];
}

/**
 * Boot RawNode Reactive once for the current application shell.
 *
 * In a client SPA this returns the Reactive router. In a RawNode SDSPA shell it
 * returns the passive hydration bridge created by RouteServiceProvider.
 */
export async function boot() {
  const current = state();
  if (current.handle) return current.handle;
  if (current.promise) return await current.promise;

  current.closed = false;
  current.promise = Promise.resolve(router.resolve())
    .then((handle) => {
      current.handle = handle || null;
      return current.handle;
    })
    .finally(() => {
      current.promise = null;
    });

  return await current.promise;
}

/** Close the active router or passive SDSPA hydration bridge exactly once. */
export async function close(reason = 'application shutdown') {
  const current = state();
  if (current.closed) return;
  current.closed = true;

  if (current.promise) {
    try {
      await current.promise;
    } catch {}
  }

  const handle = current.handle;
  current.handle = null;

  if (typeof handle?.destroy === 'function') {
    await handle.destroy(reason);
    return;
  }

  if (typeof handle?.close === 'function') {
    await handle.close(reason);
  }
}

// Auto-boot when included as a module script.
if (typeof window !== 'undefined') {
  boot().catch((error) => {
    console.error('[RawnodeReactive Isomorphic Boot] error:', error);
  });

  window.addEventListener(
    'pagehide',
    () => {
      void close('pagehide');
    },
    { once: true },
  );
}
