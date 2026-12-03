// RawGo Public Interactivity Runtime (`data-wp-interactive` — WordPress 6.5+ Interactivity API parity)
// Zero external dependencies, strict CSP (`script-src 'self'; style-src 'self'`), zero inline styles.
(() => {
  'use strict';

  const stores = new Map();

  const configs = new Map();

  // V40 reactivity: one Proxy per object; any write schedules a single microtask re-render of all directives.
  const proxies = new WeakMap();
  let renderQueued = false;
  function scheduleRender() {
    if (renderQueued || typeof queueMicrotask !== 'function') return;
    renderQueued = true;
    queueMicrotask(() => {
      renderQueued = false;
      renderDirectives(typeof document !== 'undefined' ? document : null);
    });
  }
  function reactive(obj) {
    if (obj === null || typeof obj !== 'object') return obj;
    const existing = proxies.get(obj);
    if (existing) return existing;
    const proxy = new Proxy(obj, {
      get(target, key, receiver) {
        return reactive(Reflect.get(target, key, receiver));
      },
      set(target, key, value, receiver) {
        const ok = Reflect.set(target, key, value, receiver);
        scheduleRender();
        return ok;
      },
      deleteProperty(target, key) {
        const ok = Reflect.deleteProperty(target, key);
        scheduleRender();
        return ok;
      },
    });
    proxies.set(obj, proxy);
    return proxy;
  }

  function registerStore(namespace, def) {
    const existing = stores.get(namespace) || { state: {}, actions: {}, callbacks: {} };
    if (def?.state) {
      for (const [k, desc] of Object.entries(Object.getOwnPropertyDescriptors(def.state))) {
        Object.defineProperty(existing.state, k, desc);
      }
    }
    if (def?.actions) Object.assign(existing.actions, def.actions);
    if (def?.callbacks) Object.assign(existing.callbacks, def.callbacks);
    stores.set(namespace, existing);
    scheduleRender();
    return existing;
  }

  // Contexts: each `data-wp-context` host owns a reactive object whose prototype is its ancestor's context,
  // so reads inherit and writes stay local (WordPress context-inheritance semantics).
  const contexts = new WeakMap();
  function contextFor(host) {
    if (!host) return reactive({});
    const cached = contexts.get(host);
    if (cached) return cached;
    let own = {};
    try {
      const raw = host.getAttribute('data-wp-context') || '{}';
      const json = raw.includes('::') && raw.indexOf('::') < raw.indexOf('{') ? raw.slice(raw.indexOf('::') + 2) : raw;
      own = JSON.parse(json) || {};
    } catch {
      own = {};
    }
    const parentHost = host.parentElement?.closest?.('[data-wp-context]');
    const parentCtx = parentHost ? contextFor(parentHost) : null;
    const base = Object.assign(Object.create(parentCtx), own);
    const ctx = reactive(base);
    contexts.set(host, ctx);
    return ctx;
  }

  function readContext(el) {
    let node = el;
    while (node && node.nodeType === 1) {
      if (contexts.has(node) && !node.hasAttribute('data-wp-context')) return contexts.get(node);
      if (node.hasAttribute('data-wp-context')) return contextFor(node);
      node = node.parentElement;
    }
    return reactive({});
  }

  // 1. `core/image` — Native `<dialog closedby="any">` Lightbox
  registerStore('core/image', {
    actions: {
      openLightbox({ element, context }) {
        const dlg = document.getElementById('wp-lightbox-dialog');
        if (!(dlg instanceof HTMLDialogElement)) return;
        const img = document.getElementById('wp-lightbox-img');
        const cap = document.getElementById('wp-lightbox-caption');
        if (img instanceof HTMLImageElement && context.src) {
          img.src = context.src;
          img.alt = context.alt || '';
        }
        if (cap) {
          cap.textContent = context.caption || context.alt || 'Image preview';
        }
        if (typeof HTMLButtonElement !== 'undefined' && !('commandForElement' in HTMLButtonElement.prototype)) {
          if (!dlg.open) dlg.showModal();
        }
        void element;
      },
    },
  });

  // 2. `core/tabs` — Selection-follows-focus Tabs with `focusgroupstart` & `hidden="until-found"`
  function activateTab(tabBtn, moveFocus = false) {
    const root = tabBtn?.closest?.('.wp-block-tabs');
    if (!root) return;
    const tabs = Array.from(root.querySelectorAll('[role="tab"]'));
    const panels = Array.from(root.querySelectorAll('[role="tabpanel"]'));
    for (const t of tabs) {
      const selected = t === tabBtn;
      t.setAttribute('aria-selected', String(selected));
      t.toggleAttribute('focusgroupstart', selected);
      t.tabIndex = selected ? 0 : -1;
    }
    for (const p of panels) {
      const active = p.getAttribute('aria-labelledby') === tabBtn.id;
      if (active) {
        p.hidden = false;
        p.tabIndex = 0;
      } else {
        p.setAttribute('hidden', 'until-found');
        p.removeAttribute('tabindex');
      }
    }
    tabBtn.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
    if (moveFocus) tabBtn.focus();
  }

  registerStore('core/tabs', {
    actions: {
      selectTab({ element }) {
        activateTab(element, false);
      },
    },
  });

  // 3. `core/accordion` — Expand/Collapse All sync
  function toggleAccordionAll(btn) {
    const acc = btn?.closest?.('.wp-block-accordion');
    if (!acc) return;
    const expand = btn.getAttribute('aria-expanded') !== 'true';
    for (const d of acc.querySelectorAll(':scope > details')) {
      d.open = expand;
    }
    btn.setAttribute('aria-expanded', String(expand));
  }

  registerStore('core/accordion', {
    actions: {
      toggleAll({ element }) {
        if (typeof HTMLButtonElement !== 'undefined' && 'commandForElement' in HTMLButtonElement.prototype) return;
        toggleAccordionAll(element);
      },
    },
  });

  // 4. `core/query` — Instant Query Loop Category Filtering
  registerStore('core/query', {
    actions: {
      filterTerm({ element }) {
        const section = element?.closest?.('.wp-block-query');
        if (!section) return;
        const term = element.getAttribute('data-wp-filter-term') || 'all';
        for (const chip of section.querySelectorAll('[data-wp-filter-term]')) {
          const on = chip === element;
          chip.classList.toggle('is-active', on);
          chip.setAttribute('aria-pressed', String(on));
        }
        for (const card of section.querySelectorAll('.wp-block-post-card[data-wp-terms]')) {
          const terms = (card.getAttribute('data-wp-terms') || '').split(/\s+/).filter(Boolean);
          card.hidden = term !== 'all' && !terms.includes(term);
        }
      },
    },
  });

  // 5. `core/navigation` — Accessible Submenu Disclosure
  registerStore('core/navigation', {
    actions: {
      toggleSubmenu({ element }) {
        const subId = element?.getAttribute?.('aria-controls');
        const sub = subId ? document.getElementById(subId) : null;
        if (!sub) return;
        const willExpand = element.getAttribute('aria-expanded') !== 'true';
        element.setAttribute('aria-expanded', String(willExpand));
        sub.hidden = !willExpand;
      },
    },
  });

  // V40: Directive evaluation (`state.*`, `context.*`, `!negation`, `ns::state.*`) and rendering.
  function namespaceOf(el) {
    const host = el?.closest?.('[data-wp-interactive]');
    const raw = host?.getAttribute('data-wp-interactive') || '';
    if (raw.trim().startsWith('{')) {
      try {
        return JSON.parse(raw).namespace || '';
      } catch {
        return '';
      }
    }
    return raw.trim();
  }

  function evaluate(el, expr) {
    let e = String(expr || '').trim();
    let negate = false;
    while (e.startsWith('!')) {
      negate = !negate;
      e = e.slice(1).trim();
    }
    let ns = namespaceOf(el);
    const sep = e.indexOf('::');
    if (sep >= 0) {
      ns = e.slice(0, sep);
      e = e.slice(sep + 2);
    }
    const [root, ...path] = e.split('.');
    let cur;
    if (root === 'state') cur = reactive(stores.get(ns)?.state);
    else if (root === 'context') cur = readContext(el);
    else return undefined;
    for (const key of path) {
      if (cur === null || cur === undefined) break;
      cur = cur[key];
    }
    if (typeof cur === 'function') cur = cur({ element: el, context: readContext(el), state: reactive(stores.get(ns)?.state) });
    return negate ? !cur : cur;
  }

  const unsafeURL = /^\s*(javascript|data|vbscript):/i;
  function applyBind(el, attr, value) {
    if (!attr || attr === 'style' || attr.startsWith('on')) return;
    if (value === null || value === undefined || (value === false && !attr.startsWith('aria-') && !attr.startsWith('data-'))) {
      el.removeAttribute(attr);
      return;
    }
    if (typeof value === 'boolean') {
      el.setAttribute(attr, attr.startsWith('aria-') || attr.startsWith('data-') ? String(value) : '');
      return;
    }
    if (typeof value === 'object') return;
    const str = String(value);
    if (['href', 'src', 'action', 'formaction', 'poster'].includes(attr) && unsafeURL.test(str)) {
      el.removeAttribute(attr);
      return;
    }
    el.setAttribute(attr, str);
  }

  function renderEach(tpl) {
    const ns = namespaceOf(tpl);
    let itemName = 'item';
    for (const { name } of tpl.attributes) {
      if (name.startsWith('data-wp-each--')) {
        itemName = name.slice(14).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
      }
    }
    const eachAttr = Array.from(tpl.attributes).find(({ name }) => name === 'data-wp-each' || name.startsWith('data-wp-each--'));
    if (!eachAttr) return;
    const items = evaluate(tpl, eachAttr.value);
    let next = tpl.nextElementSibling;
    while (next && next.hasAttribute('data-wp-each-child')) {
      const victim = next;
      next = next.nextElementSibling;
      victim.remove();
    }
    if (!items || typeof items[Symbol.iterator] !== 'function') return;
    const parentCtx = readContext(tpl);
    const frag = document.createDocumentFragment();
    for (const item of items) {
      const clone = tpl.content.cloneNode(true);
      const ctx = reactive(Object.assign(Object.create(parentCtx), { [itemName]: item }));
      for (const child of clone.children) {
        child.setAttribute('data-wp-each-child', '');
        contexts.set(child, ctx);
      }
      frag.append(clone);
    }
    tpl.after(frag);
    void ns;
  }

  function renderElement(el) {
    for (const { name, value } of Array.from(el.attributes)) {
      if (name.startsWith('data-wp-bind--')) applyBind(el, name.slice(14), evaluate(el, value));
      else if (name.startsWith('data-wp-class--')) el.classList.toggle(name.slice(15), Boolean(evaluate(el, value)));
      else if (name === 'data-wp-text') {
        const v = evaluate(el, value);
        if (v === null || v === undefined || typeof v !== 'object') el.textContent = v ?? '';
      } else if (name === 'data-wp-watch') runCallback(el, value);
    }
  }

  function runCallback(el, expr) {
    const ns = namespaceOf(el);
    const key = String(expr || '').replace(/^callbacks\./, '');
    const fn = stores.get(ns)?.callbacks?.[key];
    if (typeof fn === 'function') fn({ element: el, context: readContext(el), state: reactive(stores.get(ns)?.state) });
  }

  function renderDirectives(root) {
    if (!root?.querySelectorAll) return;
    for (const tpl of root.querySelectorAll('[data-wp-interactive] template')) renderEach(tpl);
    for (const region of root.querySelectorAll('[data-wp-interactive]')) {
      for (const el of [region, ...region.querySelectorAll('*')]) {
        if (el.attributes.length) renderElement(el);
      }
    }
  }

  if (typeof document === 'undefined') return;

  // V40: hydrate server state/config (`wp_interactivity_state` / `wp_interactivity_config`) from the JSON data block.
  const hydration = document.getElementById('wp-script-module-data-@wordpress/interactivity');
  if (hydration) {
    try {
      const data = JSON.parse(hydration.textContent || '{}');
      for (const [ns, state] of Object.entries(data.state || {})) registerStore(ns, { state });
      for (const [ns, cfg] of Object.entries(data.config || {})) configs.set(ns, Object.freeze(cfg));
    } catch {
      // Malformed payload: keep server-rendered markup as-is.
    }
  }
  for (const el of document.querySelectorAll('[data-wp-init]')) runCallback(el, el.getAttribute('data-wp-init'));
  scheduleRender();

  // V40: generic `data-wp-on--{event}` delegation (click keeps its dedicated listener below).
  for (const type of ['input', 'change', 'submit', 'keydown', 'keyup', 'focusin', 'focusout']) {
    document.addEventListener(type, (ev) => {
      const target = ev.target?.closest?.(`[data-wp-on--${type}]`);
      if (!target) return;
      const ns = namespaceOf(target);
      const storeObj = stores.get(ns);
      const expr = target.getAttribute(`data-wp-on--${type}`) || '';
      const fn = storeObj?.actions?.[expr.replace(/^actions\./, '')];
      if (typeof fn === 'function') fn({ event: ev, element: target, context: readContext(target), state: reactive(storeObj.state) });
    });
  }

  // Declarative `data-wp-on--click` event delegation
  document.addEventListener('click', (ev) => {
    const target = ev.target?.closest?.('[data-wp-on--click]');
    if (!target) return;
    const expr = target.getAttribute('data-wp-on--click') || '';
    const host = target.closest('[data-wp-interactive]');
    const ns = host?.getAttribute('data-wp-interactive') || 'core/navigation';
    const storeObj = stores.get(ns);
    const actionName = expr.startsWith('actions.') ? expr.slice(8) : expr;
    const fn = storeObj?.actions?.[actionName];
    if (typeof fn === 'function') {
      fn({ event: ev, element: target, context: readContext(target), state: reactive(storeObj.state) });
    }
  });

  // Invoker command listener for custom `--toggle-all` on accordions
  document.addEventListener('command', (ev) => {
    if (ev.command !== '--toggle-all') return;
    const acc = ev.target;
    const btn = ev.source;
    const expand = btn?.getAttribute?.('aria-expanded') !== 'true';
    for (const d of acc?.querySelectorAll?.(':scope > details') || []) {
      d.open = expand;
    }
    btn?.setAttribute?.('aria-expanded', String(expand));
  }, { capture: true });

  // Sync accordion Expand/Collapse All button state + exclusive `<details name>` fallback
  const lacksDetailsName = typeof HTMLDetailsElement !== 'undefined' && !Object.hasOwn(HTMLDetailsElement.prototype, 'name');
  document.addEventListener('toggle', (ev) => {
    const details = ev.target;
    if (!(details instanceof HTMLDetailsElement)) return;
    if (lacksDetailsName && details.open && details.hasAttribute('name')) {
      const grp = details.getAttribute('name');
      for (const other of document.querySelectorAll('details[name]')) {
        if (other !== details && other.getAttribute('name') === grp) {
          other.open = false;
        }
      }
    }
    const acc = details.parentElement;
    if (acc?.classList?.contains('wp-block-accordion')) {
      const toggleBtn = acc.querySelector(':scope > .wp-accordion-toggle-all');
      if (toggleBtn) {
        const allItems = Array.from(acc.querySelectorAll(':scope > details'));
        toggleBtn.setAttribute('aria-expanded', String(allItems.length > 0 && allItems.every((d) => d.open)));
      }
    }
  }, { capture: true });

  // Tabs: selection-follows-focus keyboard fallback when `focusgroup` is unsupported + `beforematch` find-in-page sync
  if (typeof HTMLElement !== 'undefined' && !Object.hasOwn(HTMLElement.prototype, 'focusGroup')) {
    document.addEventListener('keydown', (ev) => {
      const tab = ev.target?.closest?.('[role="tab"]');
      if (!tab) return;
      const list = tab.closest('[role="tablist"]');
      if (!list) return;
      const tabs = Array.from(list.querySelectorAll('[role="tab"]'));
      const idx = tabs.indexOf(tab);
      if (idx < 0) return;
      let nextIdx = -1;
      if (ev.key === 'ArrowRight') nextIdx = (idx + 1) % tabs.length;
      else if (ev.key === 'ArrowLeft') nextIdx = (idx - 1 + tabs.length) % tabs.length;
      else if (ev.key === 'Home') nextIdx = 0;
      else if (ev.key === 'End') nextIdx = tabs.length - 1;
      if (nextIdx >= 0) {
        ev.preventDefault();
        activateTab(tabs[nextIdx], true);
      }
    });
  }

  document.addEventListener('beforematch', (ev) => {
    const panel = ev.target?.closest?.('[role="tabpanel"]');
    if (!panel) return;
    const tabId = panel.getAttribute('aria-labelledby');
    const tab = tabId ? document.getElementById(tabId) : null;
    if (tab) activateTab(tab, false);
  });

  // Dialog `closedby="any"` coordinate light-dismiss fallback + `returnValue` reset
  if (typeof HTMLDialogElement !== 'undefined') {
    for (const dlg of document.querySelectorAll('dialog')) {
      dlg.addEventListener('close', () => {
        dlg.returnValue = '';
      });
    }
    if (!('closedBy' in HTMLDialogElement.prototype)) {
      const isOutside = (e, dialog) => {
        const r = dialog.getBoundingClientRect();
        return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
      };
      for (const dialog of document.querySelectorAll('dialog[closedby="any"]')) {
        let pressedOutside = false;
        dialog.addEventListener('pointerdown', (e) => {
          pressedOutside = isOutside(e, dialog);
        });
        dialog.addEventListener('pointerup', (e) => {
          if (pressedOutside && isOutside(e, dialog)) dialog.close();
        });
      }
    }
  }

  // Responsive `wp_navigation` inline vs popover measurement (`modern-web-guidance` `navbar`)
  for (const header of document.querySelectorAll('.wp-block-template-header')) {
    const inner = header.querySelector('.wp-block-header-inner');
    const menu = header.querySelector('.wp-block-navigation__container');
    if (!inner || !menu) continue;
    let lastCollapsedWidth = 0;
    const syncNavLayout = () => {
      const wasCollapsed = !header.classList.contains('is-wide');
      const curWidth = inner.clientWidth;
      if (wasCollapsed && lastCollapsedWidth > 0 && curWidth <= lastCollapsedWidth) {
        lastCollapsedWidth = curWidth;
        return;
      }
      const wasOpen = menu.matches?.(':popover-open') || false;
      header.classList.add('is-measuring', 'is-wide');
      menu.removeAttribute('popover');
      const fitsInline = inner.scrollWidth <= inner.clientWidth;
      if (!fitsInline) {
        header.classList.remove('is-wide');
        lastCollapsedWidth = curWidth;
        menu.setAttribute('popover', 'auto');
        if (wasOpen && typeof menu.showPopover === 'function') {
          try {
            menu.showPopover();
          } catch {
            // ignore if detached
          }
        }
      } else {
        lastCollapsedWidth = 0;
      }
      for (const sub of menu.querySelectorAll('.wp-nav-submenu')) {
        sub.hidden = true;
      }
      for (const trig of menu.querySelectorAll('.wp-nav-submenu-toggle')) {
        trig.setAttribute('aria-expanded', 'false');
      }
      requestAnimationFrame(() => header.classList.remove('is-measuring'));
    };
    syncNavLayout();
    if (typeof ResizeObserver !== 'undefined') {
      const ro = new ResizeObserver(() => syncNavLayout());
      ro.observe(header);
      ro.observe(menu);
    }
  }

  if (typeof window !== 'undefined') {
    window.RawGoWPInteractivity = Object.freeze({
      store: registerStore,
      getStore: (ns) => stores.get(ns),
      getContext: (el) => readContext(el),
      getConfig: (ns) => configs.get(ns) || Object.freeze({}),
      render: () => renderDirectives(document),
    });
  }
})();
