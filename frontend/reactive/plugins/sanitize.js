

'use strict';

// resources/assets/js/reactive/plugins/sanitize.js
/**
 * Sanitize Plugin
 * ---------------
 * Adds a method to safely inject sanitized HTML into DOMX elements.
 */


// Tiny allow-list sanitizer aimed at innerHTML usage (opt-in)
function safeHtml(input, { allowTags = ['b','i','em','strong','a','code','pre','span','div','p','ul','ol','li'], allowAttrs = { 'a':['href','target','rel'] } } = {}) {
  const tpl = document.createElement('template');
  tpl.innerHTML = String(input == null ? '' : input);

  const okTag = new Set(allowTags.map(t => t.toLowerCase()));
  const okAttr = Object.create(null);
  Object.keys(allowAttrs || {}).forEach(t => okAttr[t.toLowerCase()] = new Set(allowAttrs[t].map(a => a.toLowerCase())));

  const walk = (root) => {
    const iter = document.createNodeIterator(root, NodeFilter.SHOW_ELEMENT, null);
    const purge = [];
    for (let n = iter.nextNode(); n; n = iter.nextNode()) {
      const tag = n.nodeName.toLowerCase();
      if (!okTag.has(tag)) { purge.push(n); continue; }
      // prune attributes not in allowlist
      const allowed = okAttr[tag] || new Set();
      // copy to avoid live mutation pitfalls
      Array.from(n.attributes).forEach(attr => {
        const name = attr.name.toLowerCase();
        if (!allowed.has(name)) n.removeAttribute(attr.name);
        // very small URL scheme guard for href/src if present
        if ((name === 'href' || name === 'src') && n.hasAttribute(name)) {
          const v = n.getAttribute(name) || '';
          if (!/^(?:https?|mailto|tel|ws|wss):|^\//i.test(v)) n.setAttribute(name, 'about:blank');
        }
      });
    }
    purge.forEach(node => node.replaceWith(document.createTextNode(node.textContent || '')));
  };

  walk(tpl.content);
  return tpl.content;
}

export function installSanitize() {
  const G = typeof globalThis !== 'undefined' ? globalThis : window;

  const extend = (P) => {
    if (P.__sanitizeInstalled === true) return;
    Object.defineProperty(P, '__sanitizeInstalled', { value: true });

    if (typeof P.htmlUnsafe !== 'function') {
      Object.defineProperty(P, 'htmlUnsafe', {
        value: function htmlUnsafe(str, opts) {
          const el = this.el || this[0] || this;
          if (!el) return this;
          // Sanitize and inject
          const frag = safeHtml(str, opts);
          el.textContent = ''; // clear
          el.appendChild(frag.cloneNode(true));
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
