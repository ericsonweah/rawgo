
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/plugins/instrument.js

/**
 * DOMX plugin: instrument
 * - Forwards DOMX phase timings to profiler (marks + spans).
 * - Zero deps; build-free.
 *
 * Usage:
 *   import { domxInstrument } from './plugins/instrument.js';
 *   domx.use(domxInstrument({ tagPrefix:'domx' }));
 */

export function domxInstrument(opts = {}) {
  const P = Object.assign({ tagPrefix: 'domx' }, opts || {});
  let prof = { mark: null, span: null };
  try {
    // Lazy import; guarded for <script> usage
    import('../libs/profile.js').then(m => {
      prof.mark = typeof m.mark === 'function' ? m.mark : null;
      prof.span = typeof m.span === 'function' ? m.span : null;
    }).catch(()=>{});
  } catch {}

  function mark(tag, data) { try { prof.mark && prof.mark(`${P.tagPrefix}:${tag}`, data); } catch {} }
  function span(tag) {
    try { return (prof.span && prof.span(`${P.tagPrefix}:${tag}`)) || { end(){} }; }
    catch { return { end(){} }; }
  }

  const spans = new Map(); // phase -> handle

  function start(name, payload) {
    mark(`${name}:start`, payload);
    const h = span(name);
    spans.set(name, h);
  }
  function end(name, payload) {
    mark(`${name}:end`, payload);
    const h = spans.get(name);
    try { h && h.end && h.end(); } catch {}
    spans.delete(name);
  }

  return {
    name: 'domx-instrument',
    install(domx) {
      if (!domx || typeof domx.on !== 'function') return;
      domx.on('batch:start', (ctx)=> start('batch', ctx));
      domx.on('batch:end',   (ctx)=> end('batch',   ctx));

      for (const ph of ['select','mutate','insert','remove','htmlUnsafe']) {
        domx.on(`${ph}:start`, (ctx)=> start(ph, ctx));
        domx.on(`${ph}:end`,   (ctx)=> end(ph,   ctx));
      }
    }
  };
}

// IIFE attach
(function attachIIFE(g){
  if (!g) return;
  g.DOMXPlugins = g.DOMXPlugins || {};
  g.DOMXPlugins.instrument = domxInstrument;
})(typeof globalThis!=='undefined'?globalThis:window);
