
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/plugins/transitions.js

/**
 * DOMX plugin: transitions
 * - Small CSS class toggler for enter/leave phases.
 * - Works as explicit helpers (domx.enter/el) and/or auto hooks.
 *
 * Usage:
 *   import { domxTransitions } from './plugins/transitions.js';
 *   domx.use(domxTransitions({ duration:150, auto:false }));
 *   // explicit:
 *   domx.enter(el, { enter:'fade-in', enterActive:'fade-in-active', duration:250 });
 */

export function domxTransitions(user = {}) {
  const cfg = Object.assign({ enter:'r-enter', enterActive:'r-enter-active', leave:'r-leave', leaveActive:'r-leave-active', duration:150, auto:false }, user || {});
  const clamp = (n,min,max) => n<min?min:n>max?max:n;

  function doEnter(el, opts) {
    const c = Object.assign({}, cfg, opts || {});
    if (!el || !el.classList) return;
    el.classList.add(c.enter);
    queueMicrotask(() => el.classList.add(c.enterActive));
    setTimeout(() => { el.classList.remove(c.enter, c.enterActive); }, clamp(c.duration|0, 20, 2000));
  }

  function doLeave(el, opts, onDone) {
    const c = Object.assign({}, cfg, opts || {});
    if (!el || !el.classList) { onDone && onDone(); return; }
    el.classList.add(c.leave);
    queueMicrotask(() => el.classList.add(c.leaveActive));
    setTimeout(() => {
      el.classList.remove(c.leave, c.leaveActive);
      try { onDone && onDone(); } catch {}
    }, clamp(c.duration|0, 20, 2000));
  }

  return {
    name: 'domx-transitions',
    install(domx) {
      // expose helpers (chain-agnostic)
      if (domx) {
        domx.enter = (el, opts) => doEnter(el, opts);
        domx.leave = (el, opts, done) => doLeave(el, opts, done);
      }
      // optional auto hooks
      if (cfg.auto && domx && typeof domx.on === 'function') {
        domx.on('insert:end', ({ el }) => doEnter(el));
        domx.on('remove:start', ({ el, done }) => doLeave(el, null, done));
      }
    }
  };
}

// IIFE attach
(function attachIIFE(g){
  if (!g) return;
  g.DOMXPlugins = g.DOMXPlugins || {};
  g.DOMXPlugins.transitions = domxTransitions;
})(typeof globalThis!=='undefined'?globalThis:window);
