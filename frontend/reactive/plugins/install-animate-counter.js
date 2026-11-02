
'use strict';

// resources/assets/js/reactive/plugins/install-animate-counter.js
/**
 * Install Animate Counter Plugin
 * ------------------------------
 * Adds animation to numeric counters when their values change.
 */

import $ from "../libs/domx.js";

export function installAnimateCounter() {
  const el = $(".val").el;
  if (!el) return;

  let timeout = null;
  const bump = () => {
    el.classList.add("animate-bump");
    clearTimeout(timeout);
    timeout = setTimeout(() => el.classList.remove("animate-bump"), 250);
  };

  // Listen to any DOM update on .val
  const obs = new MutationObserver(bump);
  obs.observe(el, { childList: true, characterData: true, subtree: true });
}
