
'use strict';

// resources/assets/js/reactive/plugins/router-link.js
/**
 * Install Router Link Plugin
 * --------------------------
 * Adds a routerLink method to DOMX elements for SPA navigation.
 */

export function installRouterLink() {
  const G = typeof globalThis !== 'undefined' ? globalThis : window;

  const extend = (P) => {
    if (P.__routerLinkInstalled === true) return;
    Object.defineProperty(P, '__routerLinkInstalled', { value: true });

    if (typeof P.routerLink !== 'function') {
      Object.defineProperty(P, 'routerLink', {
        value: function routerLink({ prefetch = 'hover', replace = false } = {}) {
          const el = this.el || this[0] || this;
          if (!el) return this;

          // Turn <a> into router-aware link (delegates to router.navigate)
          const href = el.getAttribute('href') || '#';
          const onClick = (e) => {
            if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
            if (el.target && el.target !== '_self') return;
            e.preventDefault();
            // dynamic import keeps this file independent of router
            import('../router/history.js').then((m) => m.navigate(href, { replace }));
          };
          el.addEventListener('click', onClick);
          // Simple prefetch intent
          if (prefetch && prefetch !== 'none') {
            const doPre = () => import('../router/history.js').then((m) => m.preload(href)).catch(()=>{});
            if (prefetch === 'immediate') queueMicrotask(doPre);
            else if (prefetch === 'hover') {
              el.addEventListener('mouseenter', doPre, { passive: true });
              el.addEventListener('focus', doPre, { passive: true });
            } else if (prefetch === 'intent') {
              el.addEventListener('mousedown', doPre, { passive: true });
              el.addEventListener('touchstart', doPre, { passive: true });
            }
          }
          return this;
        },
        writable: false
      });
    }
  };

  if (G.__DX__ && (G.__DX__.proto || G.__DX__.wait)) {
    if (G.__DX__.proto) extend(G.__DX__.proto); else G.__DX__.wait.push(extend);
    return;
  }
  const P = (G.DX && G.DX.prototype);
  if (P) extend(P); else (G.__DX__ = { proto: null, wait: [extend] });
}
