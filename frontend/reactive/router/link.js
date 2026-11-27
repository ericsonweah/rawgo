
// NEW
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/router/link.js

/**
 * Router Link Component
 * ---------------------
 * Provides a link element that integrates with the router for SPA navigation.
 *
 * Usage:
 *   import { Link } from './router/link.js';
 *   const myLink = Link({ to:'/path', params:{id:123}, query:{q:'search'}, replace:false, prefetch:'hover', activeClass:'active' }, 'Click Here');
 */

import { preload } from './history.js';
import { mark as __pMark } from '../libs/profile.js'; // UPDATED

export function Link({ to, params, query, replace, prefetch='hover', activeClass='', attrs }, ...children) {
  // Compose href with params/query
  let href = String(to || '/');
  if (params && typeof params === 'object') {
    Object.keys(params).forEach(k => { href = href.replace(':'+k, encodeURIComponent(String(params[k]))); });
  }
  if (query && typeof query === 'object') {
    const sp = new URLSearchParams();
    Object.keys(query).forEach(k => {
      const v = query[k];
      if (Array.isArray(v)) v.forEach(x => sp.append(k, String(x)));
      else if (v != null) sp.set(k, String(v));
    });
    const qs = sp.toString();
    if (qs.length > 0) href += (href.indexOf('?') === -1 ? '?' : '&') + qs;
  }

  const a = document.createElement('a');
  a.setAttribute('href', href);
  if (attrs && typeof attrs === 'object') for (const k in attrs) a.setAttribute(k, attrs[k]);

  if (activeClass) {
    try {
      const same = () => location.pathname + location.search + location.hash;
      const mark = () => {
        if (same() === new URL(href, location.origin).pathname + new URL(href, location.origin).search + new URL(href, location.origin).hash) {
          a.classList.add(activeClass);
        } else a.classList.remove(activeClass);
      };
      mark();
      window.addEventListener('popstate', mark);
      window.addEventListener('hashchange', mark);
    } catch {}
  }

  // Navigation
  a.addEventListener('click', (e) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (a.target && a.target !== '_self') return;
    e.preventDefault();
    // defer actual navigate to global helper (installed by createRouter)
    import('./history.js').then(m => m.navigate(href, { replace: !!replace }));
  });

  // Prefetch policy
  const pol = (prefetch === true ? 'hover' : String(prefetch));
  if (pol !== 'none') {
    //const doPre = () => preload(href).catch(()=>{});
     const doPre = () => { __pMark && __pMark('router:prefetch:intent', { href }); preload(href).catch(()=>{}); };
    const cancel = () => {}; // prefetch returns cancelable via router’s internal cache; we best-effort here
    if (pol === 'immediate') queueMicrotask(doPre);
    else if (pol === 'hover') {
      a.addEventListener('mouseenter', doPre, { passive:true });
      a.addEventListener('focus', doPre, { passive:true });
      a.addEventListener('mouseleave', cancel, { passive:true });
      a.addEventListener('blur', cancel, { passive:true });
    } else if (pol === 'intent') {
      a.addEventListener('mousedown', doPre, { passive:true });
      a.addEventListener('touchstart', doPre, { passive:true });
    } else if (pol === 'visible' && 'IntersectionObserver' in window) {
      const io = new IntersectionObserver((entries) => {
        entries.forEach(e => { if (e.isIntersecting === true) { doPre(); io.unobserve(a); } });
      }, { rootMargin: '128px', threshold: 0 });
      queueMicrotask(() => io.observe(a));
    }
  }

  if (children && children.length) children.forEach(ch => a.append(ch && ch.nodeType != null ? ch : document.createTextNode(String(ch))));
  return a;
}
