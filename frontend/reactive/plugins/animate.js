
'use strict';

// resources/assets/js/reactive/plugins/animate.js
/**
 * Animate Plugin
 * --------------
 * Adds a simple animate method to the Reactive framework for CSS-based animations.
 */

export function installAnimate() {
  const G = typeof globalThis !== 'undefined' ? globalThis : window;

  const extend = (P) => {
    if (P.__animateInstalled === true) return; // idempotent guard
    Object.defineProperty(P, '__animateInstalled', { value: true });

    if (typeof P.animate !== 'function') {
      Object.defineProperty(P, 'animate', {
        value: function animate(options = {}) {
          // enter/leave or update animations; keep it tiny & chainable
          const el = this.el || this[0] || this;
          if (!el) return this;
          const enterCls = options.enter || 'dx-enter';
          const enterActive = options.enterActive || 'dx-enter-active';

          // apply and flush on next frame
          el.classList.add(enterCls);
          queueMicrotask(() => el.classList.add(enterActive));
          const done = () => {
            el.classList.remove(enterCls, enterActive);
            el.removeEventListener('transitionend', done);
            el.removeEventListener('animationend', done);
          };
          el.addEventListener('transitionend', done, { once: true });
          el.addEventListener('animationend', done, { once: true });
          return this; // chaining
        },
        writable: false
      });
    }
  };

  // Use the bridge (works whether DX loaded before or after)
  if (G.__DX__ && (G.__DX__.proto || G.__DX__.wait)) {
    if (G.__DX__.proto) extend(G.__DX__.proto); else G.__DX__.wait.push(extend);
    return;
  }

  // Fallback (best effort); otherwise queue for later
  const P = (G.DX && G.DX.prototype);
  if (P) extend(P); else (G.__DX__ = { proto: null, wait: [extend] });
}
