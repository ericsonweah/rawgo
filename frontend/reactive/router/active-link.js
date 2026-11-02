
'use strict';

// resources/assets/js/reactive/router/active-link.js
/**
 * Active Link Utilities for Router
 * --------------------------------
 * Provides functions to create navigation links and lists that reflect the active route state.
 */
// /active-link.js
// Exports:
//   useActive(router, to, opts?)          -> signal<boolean>
//   asClass(flag, yes='active', no='')    -> signal<string>
//   makeNavLink(router, defaults?)        -> NavLink(props, ...children)
//   makeNavList(router, defaults?)        -> NavList(listProps)
//   makeNavSections(router, defaults?)    -> NavSections(sectionsProps)   <-- NEW
//
// SectionsProps:
// {
//   sections: Array<{
//     id?: string,
//     label: string | Node,               // section heading
//     items: Array<{
//       to: string | signal<string> | () => string,
//       label: string | Node,
//       exact?: boolean,
//       includeQuery?: boolean,
//       includeHash?: boolean,
//       prefetch?: 'hover'|'visible'|number,
//       attrs?: Record<string,string>,     // extra attrs for <a>
//       liAttrs?: Record<string,string>,   // extra attrs for <li>/<div>
//       show?: boolean | signal<boolean> | () => boolean
//     }>,
//     open?: boolean | signal<boolean> | () => boolean,   // collapsible state (writable if signal has .set)
//     collapsible?: boolean,               // default true
//     headingAttrs?: Record<string,string>,
//     listAttrs?: Record<string,string>,
//     sectionAttrs?: Record<string,string>
//   }>,
//   containerTag?: 'nav'|'div',            // default 'div'
//   containerAttrs?: Record<string,string>,
//   sectionTag?: 'div',                    // default 'div'
//   headingTag?: 'button'|'div'|'a',       // default 'button' (accessible toggle)
//   listTag?: 'ul'|'ol'|'div',             // default 'ul'
//   itemTag?: 'li'|'div',                  // default 'li'
//   // classes (merge with per‑section/item attrs.class)
//   containerClass?: string,
//   sectionClass?: string,                 // e.g. 'nav-section'
//   headingClass?: string,                 // e.g. 'nav-section-heading'
//   listClass?: string,                    // e.g. 'nav flex-column'
//   itemClass?: string,                    // e.g. 'nav-item'
//   linkClass?: string,                    // e.g. 'nav-link'
//   activeItemClass?: string,              // optional
//   activeLinkClass?: string,              // default 'active'
//   collapseClass?: string,                // default 'collapse' (Bootstrap semantics)
//   collapseShowClass?: string,            // default 'show'
//   ariaCurrent?: string|false,            // default 'page'
//   exact?: boolean, includeQuery?: boolean, includeHash?: boolean
// }
//
// Notes:
// - Collapsible sections toggle by adding/removing collapseClass + collapseShowClass on the items list.
// - If you don’t include Bootstrap CSS, it still works; we also set display none/block as a fallback.

import { effect, computed, isSignal } from '../libs/effect-shim.js';
import { signal } from '../libs/reactivity.js';

// ───────── internal utils ─────────
function normalizePath(p) {
  if (!p) return '/';
  return (p.length > 1 && p.endsWith('/')) ? p.slice(0, -1) : p;
}
function pathsMatch(cur, tgt, exact) {
  const A = normalizePath(cur);
  const B = normalizePath(tgt);
  if (exact) return A === B;
  if (B === '/') return A === '/';
  return A === B || A.startsWith(B + '/'); // prefix on segment boundary
}
function computeActive(currentURL, targetURL, { exact, includeQuery, includeHash }) {
  if (!pathsMatch(currentURL.pathname, targetURL.pathname, exact)) return false;
  if (includeQuery && currentURL.search !== targetURL.search) return false;
  if (includeHash  && currentURL.hash   !== targetURL.hash)   return false;
  return true;
}
function pick(obj, omitKeys) {
  const out = {};
  for (const k in obj) if (!omitKeys.has(k)) out[k] = obj[k];
  return out;
}
function joinClass(...parts) {
  return parts.filter(Boolean).join(' ');
}
function toWritableSignal(x, fallback = false) {
  // Prefer a writable signal (has .set). Otherwise create one with initial boolean.
  if (isSignal(x) && typeof x.set === 'function') return x;
  const v = typeof x === 'function' ? !!x() : !!x;
  return signal(v ?? !!fallback);
}

// ───────── useActive(router, to, opts) ─────────
export function useActive(router, to, opts = {}) {
  const routeSig = router.useRoute();
  const exact        = !!opts.exact;
  const includeQuery = !!opts.includeQuery;
  const includeHash  = !!opts.includeHash;

  const toGetter = isSignal(to) ? to : (typeof to === 'function' ? to : () => to);
  const deps = [routeSig];
  if (isSignal(to)) deps.push(to);

  return computed(() => {
    const r = routeSig();
    const href = String(toGetter() ?? '/');
    try {
      const cur = new URL(r?.path || '/', window.location.origin);
      const tgt = new URL(href,          window.location.origin);
      return computeActive(cur, tgt, { exact, includeQuery, includeHash });
    } catch {
      return false;
    }
  }, deps);
}

// boolean/signal -> class string
export function asClass(flagOrSignal, yes = 'active', no = '') {
  const deps = isSignal(flagOrSignal) ? [flagOrSignal] : [];
  return computed(() => (isSignal(flagOrSignal) ? flagOrSignal() : !!flagOrSignal) ? yes : no, deps);
}

// ───────── makeNavLink(router, defaults) ─────────
export function makeNavLink(router, defaults = {}) {
  const routeSig = router.useRoute();

  return function NavLink(props = {}, ...children) {
    const omit = new Set([
      'activeClass', 'inactiveClass', 'exact', 'includeQuery', 'includeHash', 'ariaCurrent'
    ]);
    const linkProps = pick(props, omit);
    const a = router.Link(linkProps, ...children);

    const clsActive   = props.activeClass   ?? defaults.activeClass   ?? 'active';
    const clsInactive = props.inactiveClass ?? defaults.inactiveClass ?? '';
    const exact       = props.exact         ?? defaults.exact         ?? false;
    const includeQuery= props.includeQuery  ?? defaults.includeQuery  ?? false;
    const includeHash = props.includeHash   ?? defaults.includeHash   ?? false;
    const ariaCurrent = props.ariaCurrent   ?? defaults.ariaCurrent   ?? 'page';

    const update = () => {
      const r = routeSig();
      if (!r || !r.path) return;
      const href = a.getAttribute('href') || '';
      try {
        const cur = new URL(r.path, window.location.origin);
        const tgt = new URL(href,   window.location.origin);
        const active = computeActive(cur, tgt, { exact, includeQuery, includeHash });

        a.classList.toggle(clsActive, active);
        if (clsInactive) a.classList.toggle(clsInactive, !active);

        if (ariaCurrent) {
          if (active) a.setAttribute('aria-current', ariaCurrent);
          else a.removeAttribute('aria-current');
        }
      } catch { /* ignore */ }
    };

    let stop = null;
    const runner = () => {
      if (!a.isConnected) { if (stop) { const s = stop; stop = null; s(); } return; }
      update();
    };
    stop = effect(runner, [routeSig]);
    queueMicrotask(update);

    return a;
  };
}

// ───────── makeNavList(router, defaults) ─────────
export function makeNavList(router, defaults = {}) {
  const NavLink = makeNavLink(router, {
    activeClass:      defaults.activeLinkClass ?? 'active',
    exact:            defaults.exact ?? false,
    includeQuery:     defaults.includeQuery ?? false,
    includeHash:      defaults.includeHash ?? false,
    ariaCurrent:      defaults.ariaCurrent ?? 'page',
  });

  function normalizeListProps(listProps = {}) {
    return {
      items:            listProps.items || [],
      listTag:          listProps.listTag || 'ul',
      itemTag:          listProps.itemTag || 'li',
      listAttrs:        listProps.listAttrs || {},
      itemClass:        listProps.itemClass || (defaults.itemClass || ''),
      linkClass:        listProps.linkClass || (defaults.linkClass || ''),
      activeItemClass:  listProps.activeItemClass ?? (defaults.activeItemClass || ''),
      activeLinkClass:  listProps.activeLinkClass ?? (defaults.activeLinkClass || 'active'),
      ariaCurrent:      listProps.ariaCurrent ?? (defaults.ariaCurrent ?? 'page'),
    };
  }

  return function NavList(listProps = {}) {
    const cfg = normalizeListProps(listProps);

    const list = document.createElement(cfg.listTag);
    for (const k in cfg.listAttrs) list.setAttribute(k, cfg.listAttrs[k]);

    for (const it of cfg.items) {
      const li = document.createElement(cfg.itemTag);
      const liCls = joinClass(cfg.itemClass, it?.liAttrs?.class);
      if (liCls) li.className = liCls;
      if (it?.liAttrs) {
        for (const k in it.liAttrs) if (k !== 'class') li.setAttribute(k, it.liAttrs[k]);
      }

      const linkAttrs = Object.assign({}, it.attrs || {});
      linkAttrs.class = joinClass(cfg.linkClass, linkAttrs.class);

      const a = NavLink({
        to: it.to,
        exact: it.exact,
        includeQuery: it.includeQuery,
        includeHash: it.includeHash,
        prefetch: it.prefetch,
        attrs: linkAttrs
      }, it.label);

      li.appendChild(a);
      list.appendChild(li);

      // Reactive active classes for item wrapper as well (optional)
      if (cfg.activeItemClass) {
        const activeSig = useActive(router, it.to, {
          exact: it.exact ?? (defaults.exact ?? false),
          includeQuery: it.includeQuery ?? (defaults.includeQuery ?? false),
          includeHash:  it.includeHash  ?? (defaults.includeHash  ?? false),
        });
        effect(() => { li.classList.toggle(cfg.activeItemClass, activeSig()); }, [activeSig]);
      }

      // Optional reactive visibility (show)
      if (it.show !== undefined) {
        if (isSignal(it.show)) {
          effect(() => { li.style.display = it.show() ? '' : 'none'; }, [it.show]);
        } else if (typeof it.show === 'function') {
          effect(() => { li.style.display = it.show() ? '' : 'none'; }, []); // user getter should read signals internally
        } else if (!it.show) {
          li.style.display = 'none';
        }
      }
    }

    return list;
  };
}

// ───────── makeNavSections(router, defaults) — NEW ─────────
export function makeNavSections(router, defaults = {}) {
  const NavLink = makeNavLink(router, {
    activeClass: defaults.activeLinkClass ?? 'active',
    exact:       defaults.exact ?? false,
    includeQuery: defaults.includeQuery ?? false,
    includeHash:  defaults.includeHash ?? false,
    ariaCurrent:  defaults.ariaCurrent ?? 'page'
  });

  const collapseClass     = defaults.collapseClass     ?? 'collapse';
  const collapseShowClass = defaults.collapseShowClass ?? 'show';

  function normProps(p = {}) {
    return {
      sections: p.sections || [],
      containerTag:   p.containerTag || 'div',
      containerAttrs: p.containerAttrs || {},
      sectionTag:     p.sectionTag || 'div',
      headingTag:     p.headingTag || 'button',
      listTag:        p.listTag || 'ul',
      itemTag:        p.itemTag || 'li',

      containerClass: p.containerClass || (defaults.containerClass || ''),
      sectionClass:   p.sectionClass   || (defaults.sectionClass   || ''),
      headingClass:   p.headingClass   || (defaults.headingClass   || ''),
      listClass:      p.listClass      || (defaults.listClass      || 'nav flex-column'),
      itemClass:      p.itemClass      || (defaults.itemClass      || ''),
      linkClass:      p.linkClass      || (defaults.linkClass      || 'nav-link'),

      activeItemClass: p.activeItemClass ?? (defaults.activeItemClass || ''),
      activeLinkClass: p.activeLinkClass ?? (defaults.activeLinkClass || 'active'),

      exact:        p.exact        ?? (defaults.exact        ?? false),
      includeQuery: p.includeQuery ?? (defaults.includeQuery ?? false),
      includeHash:  p.includeHash  ?? (defaults.includeHash  ?? false),

      ariaCurrent:  p.ariaCurrent  ?? (defaults.ariaCurrent  ?? 'page'),

      // Collapse semantics
      collapseClass,
      collapseShowClass
    };
  }

  let SEC_ID = 0;

  return function NavSections(props = {}) {
    const cfg = normProps(props);
    const root = document.createElement(cfg.containerTag);
    if (cfg.containerClass) root.className = cfg.containerClass;
    for (const k in cfg.containerAttrs) root.setAttribute(k, cfg.containerAttrs[k]);

    for (const s of cfg.sections) {
      // Section wrapper
      const secEl = document.createElement(cfg.sectionTag);
      const secCls = joinClass(cfg.sectionClass, s?.sectionAttrs?.class);
      if (secCls) secEl.className = secCls;
      if (s?.sectionAttrs) {
        for (const k in s.sectionAttrs) if (k !== 'class') secEl.setAttribute(k, s.sectionAttrs[k]);
      }

      // Heading (button by default, accessible)
      const heading = document.createElement(cfg.headingTag);
      const headingCls = joinClass(cfg.headingClass, s?.headingAttrs?.class);
      if (headingCls) heading.className = headingCls;
      if (cfg.headingTag === 'button' && !heading.hasAttribute('type')) heading.setAttribute('type', 'button');
      if (typeof s.label === 'string') heading.textContent = s.label;
      else if (s.label && s.label.nodeType != null) heading.appendChild(s.label);
      if (s?.headingAttrs) {
        for (const k in s.headingAttrs) if (k !== 'class') heading.setAttribute(k, s.headingAttrs[k]);
      }

      // Items list
      const list = document.createElement(cfg.listTag);
      const listId = s.id || `rnr-navsec-${++SEC_ID}`;
      list.id = listId;
      const listCls = joinClass(cfg.listClass, s?.listAttrs?.class);
      if (listCls) list.className = listCls;
      if (s?.listAttrs) {
        for (const k in s.listAttrs) if (k !== 'class') list.setAttribute(k, s.listAttrs[k]);
      }

      // Hook up collapse semantics
      const collapsible = s.collapsible !== false;
      const openSig = collapsible ? toWritableSignal(s.open, true) : null;

      if (collapsible) {
        // Bootstrap-like collapse classes + aria
        list.classList.add(collapseClass);
        heading.setAttribute('aria-controls', listId);
        heading.setAttribute('aria-expanded', String(openSig()));

        // reactive: toggle 'show' + aria-expanded and fallback display
        effect(() => {
          const isOpen = openSig();
          list.classList.toggle(collapseShowClass, isOpen);
          heading.setAttribute('aria-expanded', String(isOpen));
          // Fallback visibility if no collapse CSS present:
          list.style.display = isOpen ? '' : 'none';
        }, [openSig]);

        // Toggle on click if heading is interactive
        heading.addEventListener('click', (ev) => {
          // Only toggle if it's our default button or an <a href="#"> with no router navigation
          ev.preventDefault();
          openSig.set(!openSig());
        }, true);
      }

      // Build items
      for (const it of (s.items || [])) {
        const li = document.createElement(cfg.itemTag);
        const liCls = joinClass(cfg.itemClass, it?.liAttrs?.class);
        if (liCls) li.className = liCls;
        if (it?.liAttrs) {
          for (const k in it.liAttrs) if (k !== 'class') li.setAttribute(k, it.liAttrs[k]);
        }

        const linkAttrs = Object.assign({}, it.attrs || {});
        linkAttrs.class = joinClass(cfg.linkClass, linkAttrs.class);

        const a = NavLink({
          to: it.to,
          exact: it.exact ?? cfg.exact,
          includeQuery: it.includeQuery ?? cfg.includeQuery,
          includeHash:  it.includeHash  ?? cfg.includeHash,
          prefetch: it.prefetch,
          attrs: linkAttrs
        }, it.label);

        li.appendChild(a);
        list.appendChild(li);

        // Optional active class on the wrapper
        if (cfg.activeItemClass) {
          const activeSig = useActive(router, it.to, {
            exact: it.exact ?? cfg.exact,
            includeQuery: it.includeQuery ?? cfg.includeQuery,
            includeHash:  it.includeHash  ?? cfg.includeHash
          });
          effect(() => { li.classList.toggle(cfg.activeItemClass, activeSig()); }, [activeSig]);
        }

        // Optional reactive visibility per item
        if (it.show !== undefined) {
          if (isSignal(it.show)) {
            effect(() => { li.style.display = it.show() ? '' : 'none'; }, [it.show]);
          } else if (typeof it.show === 'function') {
            effect(() => { li.style.display = it.show() ? '' : 'none'; }, []);
          } else if (!it.show) {
            li.style.display = 'none';
          }
        }
      }

      secEl.appendChild(heading);
      secEl.appendChild(list);
      root.appendChild(secEl);
    }

    return root;
  };
}
