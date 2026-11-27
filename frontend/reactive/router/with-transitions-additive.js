

"use strict";

// resources/assets/js/reactive/router/with-transitions-additive.js

/**
 * Attach Page Transitions Additively
 * -----------------------------------
 * This module attaches page transition events to a router instance without
 * overriding existing navigation methods. It listens to navigation events and
 * dispatches custom events for enter and leave transitions.
 */

const qMicro = typeof queueMicrotask === "function"
  ? queueMicrotask
  : (fn) => Promise.resolve().then(fn).catch(() => {});

function fire(outlet, type, detail) {
  if (!outlet) return;
  try { outlet.dispatchEvent(new CustomEvent(type, { bubbles: true, detail })); } catch {}
}

export function attachPageTransitions(router, outlet) {
  if (!router) return () => {};

  const ro = outlet
    || router.outlet
    || (typeof document !== "undefined" && document.querySelector("[data-router-outlet]"))
    || null;

  let navToken = 0;
  const start = (info) => { navToken++; fire(ro, "rnr:leave", { token: navToken, info }); };
  const end   = (info) => {
    const t = navToken;
    qMicro(() => { if (t === navToken) fire(ro, "rnr:enter", { token: t, info }); });
  };

  let offA = null, offB = null;
  if (router.on && typeof router.on === "function") {
    try { offA = router.on("beforeNavigate", start); offB = router.on("afterNavigate",  end); } catch {}
  }
  if ((!offA || !offB) && typeof router.beforeEach === "function" && typeof router.afterEach === "function") {
    try { offA = router.beforeEach((to, from) => start({ to, from }));
          offB = router.afterEach((to, from) => end({ to, from })); } catch {}
  }

  if (!offA || !offB) {
    const original = typeof router.navigate === "function" ? router.navigate : null;
    if (!original) return () => {};
    const decorated = function navigateDecorated(...args) {
      try { start({ args }); } catch {}
      const ret = original.apply(router, args);
      Promise.resolve(ret).then(() => end({ args, ok: true }), (err) => end({ args, ok: false, err }));
      return ret;
    };
    router.navigate = decorated;
    return () => { try { router.navigate = original; } catch {} };
  }

  return () => {
    try { offA && offA(); } catch {}
    try { offB && offB(); } catch {}
  };
}
