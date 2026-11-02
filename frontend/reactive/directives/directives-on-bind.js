
'use strict';

// resources/assets/js/reactive/directives/directives-on-bind.js
// Feature-rich binder for r-on (events) and r-bind (props/attrs/text/class/style/dataset).
// Public contract: ron(el, evt, src), rbind(el, key, source), disposeOnBind(el).
// Back-compat: export compileOnBind(root, ctx) to support legacy import sites.

import { effect as rxEffect, isSignal } from '../libs/effect-shim.js';

/*──────────────────────────────────────────────────────────────────────────────
  Non‑blocking micro-queue  (default: microtask; optional 'raf' | 'idle')
──────────────────────────────────────────────────────────────────────────────*/
const G = typeof globalThis !== 'undefined' ? globalThis : (typeof window !== 'undefined' ? window : {});
const qMicro = typeof queueMicrotask === 'function'
  ? queueMicrotask
  : (fn) => Promise.resolve().then(fn).catch(() => {});
const rAF = typeof G.requestAnimationFrame === 'function'
  ? G.requestAnimationFrame.bind(G)
  : (fn) => setTimeout(fn, 0);
const rIC = typeof G.requestIdleCallback === 'function'
  ? G.requestIdleCallback.bind(G)
  : null;

let NB_MODE = 'microtask';
const QUEUE = [];
function flushQueue(deadline) {
  let budget = 7; // ms
  if (deadline && typeof deadline.timeRemaining === 'function') {
    budget = Math.max(1, deadline.timeRemaining());
  }
  const now = (G.performance && performance.now) ? () => performance.now() : () => Date.now();
  const start = now();
  while (QUEUE.length) {
    const fn = QUEUE.shift();
    try { fn(); } catch {}
    if (now() - start > budget) break;
  }
  if (QUEUE.length) scheduleTick();
}
function scheduleTick() {
  if (NB_MODE === 'raf') rAF(() => qMicro(flushQueue));
  else if (NB_MODE === 'idle' && rIC) rIC(flushQueue, { timeout: 16 });
  else qMicro(flushQueue);
}
function scheduleBind(fn) {
  QUEUE.push(fn);
  if (QUEUE.length === 1) scheduleTick();
}
export function setNonBlockingMode(mode) {
  NB_MODE = (mode === 'raf' || (mode === 'idle' && rIC)) ? mode : 'microtask';
}

/*──────────────────────────────────────────────────────────────────────────────
  Per‑node disposal registry
──────────────────────────────────────────────────────────────────────────────*/
const DISPOSERS = new WeakMap();
/** @param {Element} el @param {Function} fn */
function pushDispose(el, fn) {
  if (!fn) return;
  let a = DISPOSERS.get(el);
  if (!a) { a = []; DISPOSERS.set(el, a); }
  a.push(fn);
}
export function disposeOnBind(el) {
  const a = DISPOSERS.get(el);
  if (a) {
    for (let i = 0; i < a.length; i++) { try { a[i](); } catch {} }
    DISPOSERS.delete(el);
  }
}

/*──────────────────────────────────────────────────────────────────────────────
  Events (r-on): delegation + modifiers + reactive enable/disable
──────────────────────────────────────────────────────────────────────────────*/
const EVENT_REG = new WeakMap(); // el -> Map<type, { wrapped, timers:[] }>
const PER_TYPE  = new Map();     // key = `${cap}|${type}` -> { root, listener, targets:Set<Element> }
let DEFAULT_ROOT = (typeof document !== 'undefined' ? document : null);
const DEFAULT_PASSIVE = new Set(['touchstart','touchmove','wheel','pointermove']);

/** Optional: set a custom delegation root (document by default). */
export function setEventDelegationRoot(root) {
  DEFAULT_ROOT = root || (typeof document !== 'undefined' ? document : null);
  return DEFAULT_ROOT;
}

/** Plugin: event modifier registry. Each wrap = (handler, options, el) => newHandler */
const MODS = new Map();
export function registerEventModifier(name, wrap) {
  if (name && typeof wrap === 'function') MODS.set(name, wrap);
}

// Built‑ins
MODS.set('stop',    (h)      => (e) => { e.stopPropagation(); return h(e); });
MODS.set('prevent', (h)      => (e) => { e.preventDefault();  return h(e); });
MODS.set('self',    (h,_,el) => (e) => { if (e.target === el) return h(e); });
MODS.set('outside', (h,_,el) => (e) => {
  const t = e && typeof e.composedPath === 'function' ? e.composedPath()[0] : e.target;
  if (el && t && !el.contains(t)) return h(e);
});
MODS.set('key',     (h,o)    => (e) => { if (!o.key   || e.key  === o.key)  return h(e); });
MODS.set('code',    (h,o)    => (e) => { if (!o.code  || e.code === o.code) return h(e); });
MODS.set('button',  (h,o)    => (e) => { if (o.button == null || e.button === o.button) return h(e); });
['meta','alt','shift','ctrl'].forEach(k =>
  MODS.set(k, (h,o) => (e) => { if (o[k] == null || !!e[k + 'Key'] === !!o[k]) return h(e); })
);

function withThrottle(h, ms) {
  let t = 0;
  return (e) => { const n = Date.now(); if (n - t >= ms) { t = n; return h(e); } };
}
function withDebounce(h, ms, bag) {
  let id = null;
  bag.timers.push(() => { if (id) clearTimeout(id); id = null; });
  return (e) => { if (id) clearTimeout(id); id = setTimeout(() => h(e), ms); };
}

function wrapHandler(el, base, opt, bag) {
  let h = (e) => base.call(el, e);
  if (opt.throttleMs > 0) h = withThrottle(h, opt.throttleMs);
  if (opt.debounceMs > 0) h = withDebounce(h, opt.debounceMs, bag);

  // explicit filters
  const applied = new Set();
  if (opt.key)       { h = MODS.get('key')(h, opt, el);    applied.add('key'); }
  if (opt.code)      { h = MODS.get('code')(h, opt, el);   applied.add('code'); }
  if (opt.button!=null) { h = MODS.get('button')(h, opt, el); applied.add('button'); }

  ['meta','alt','shift','ctrl','self','outside','stop','prevent'].forEach(m => {
    if (opt[m]) { h = MODS.get(m)(h, opt, el); applied.add(m); }
  });

  // apply plugin modifiers signalled by options (skip ones already applied)
  MODS.forEach((wrap, name) => {
    if (applied.has(name)) return;
    if (opt && Object.prototype.hasOwnProperty.call(opt, name) && opt[name]) {
      h = wrap(h, opt, el);
    }
  });

  return h;
}

function ensureDelegated(type, capture, root) {
  const r = root || DEFAULT_ROOT || (typeof document !== 'undefined' ? document : null);
  const key = (capture ? '1':'0') + '|' + type;
  let rec = PER_TYPE.get(key);
  if (rec && rec.root === r) return rec;

  const targets = new Set();
  const listener = (e) => {
    const path = e && typeof e.composedPath === 'function'
      ? e.composedPath()
      : (function collect(n, arr){ while (n) { arr.push(n); n = n.parentNode; } return arr; })(e.target, []);
    for (let i = 0; i < path.length; i++) {
      const el = path[i];
      if (!el || !(el.nodeType === 1)) continue;
      if (!targets.has(el)) continue;
      const m = EVENT_REG.get(el); if (!m) continue;
      const entry = m.get(e.type); if (!entry) continue;
      if (entry.wrapped) entry.wrapped(e);
      if (e.cancelBubble) break;
    }
  };

  (r || document).addEventListener(type, listener, { capture, passive: DEFAULT_PASSIVE.has(type) });
  rec = { root: r, listener, targets };
  PER_TYPE.set(key, rec);
  return rec;
}

/**
 * r-on – ergonomic binding with delegation, modifiers, debounce/throttle,
 * reactive handler & reactive enable/disable.
 *
 * @param {Element} el
 * @param {string} type
 * @param {Function|any|{handler:any, when?:any, once?:boolean, throttleMs?:number, debounceMs?:number,
 *         passive?:boolean, capture?:boolean, stop?:boolean, prevent?:boolean, self?:boolean, outside?:boolean,
 *         key?:string, code?:string, button?:0|1|2, meta?:boolean, alt?:boolean, shift?:boolean, ctrl?:boolean,
 *         delegate?:boolean, delegateRoot?:Element|Document}} handlerOrSpec
 */
export function ron(el, type, handlerOrSpec) {
  const spec = (typeof handlerOrSpec === 'function' || (isSignal && isSignal(handlerOrSpec)))
    ? { handler: handlerOrSpec }
    : (handlerOrSpec || {});
  const bag = { timers: [] };
  const regForEl = EVENT_REG.get(el) || new Map();
  EVENT_REG.set(el, regForEl);

  function detach() {
    const prev = regForEl.get(type);
    if (!prev) return;
    (prev.timers || []).forEach(t => { try { t(); } catch {} });
    regForEl.delete(type);
  }

  function attach(curHandler, enabled) {
    detach();
    if (!enabled || typeof curHandler !== 'function') return;

    const opt = {
      once: !!spec.once,
      capture: !!spec.capture,
      passive: spec.passive == null ? DEFAULT_PASSIVE.has(type) : !!spec.passive,
      stop: !!spec.stop,
      prevent: !!spec.prevent,
      self: !!spec.self,
      outside: !!spec.outside,
      key: spec.key,
      code: spec.code,
      button: spec.button,
      meta: !!spec.meta,
      alt: !!spec.alt,
      shift: !!spec.shift,
      ctrl: !!spec.ctrl,
      throttleMs: +spec.throttleMs || 0,
      debounceMs: +spec.debounceMs || 0
    };

    const wrapped = wrapHandler(el, curHandler, opt, bag);
    const delegate = spec.delegate !== false; // default true

    if (opt.outside) {
      // outside: listen on root (no capture), independent of delegation
      const root = spec.delegateRoot || DEFAULT_ROOT || (typeof document !== 'undefined' ? document : null);
      const l = (e) => wrapped(e);
      (root || document).addEventListener(type, l, { passive: opt.passive, capture: false, once: opt.once });
      regForEl.set(type, { wrapped: l, timers: bag.timers });
      pushDispose(el, () => (root || document).removeEventListener(type, l, { capture: false }));
    } else if (delegate) {
      const rec = ensureDelegated(type, !!opt.capture, spec.delegateRoot);
      // Support .once for delegated listeners by removing this target after first call
      const onceWrap = opt.once ? (e) => { try { wrapped(e); } finally { rec.targets.delete(el); } } : wrapped;
      rec.targets.add(el);
      regForEl.set(type, { wrapped: onceWrap, timers: bag.timers });
      pushDispose(el, () => rec.targets.delete(el));
    } else {
      el.addEventListener(type, wrapped, { passive: opt.passive, capture: opt.capture, once: opt.once });
      regForEl.set(type, { wrapped, timers: bag.timers });
      pushDispose(el, () => el.removeEventListener(type, wrapped, { capture: opt.capture }));
    }
  }

  rxEffect(() => {
    const handler = spec.handler
      ? ((isSignal && isSignal(spec.handler)) ? spec.handler() : spec.handler)
      : null;
    const enabled = spec.when == null
      ? true
      : ((isSignal && isSignal(spec.when)) ? !!spec.when() : !!spec.when);

    scheduleBind(() => attach(handler, enabled));
  }, [spec.handler, spec.when]);

  pushDispose(el, detach);
}

/*──────────────────────────────────────────────────────────────────────────────
  Bindings (r-bind): registry + class/style/dataset/aria + prop/attr/text
──────────────────────────────────────────────────────────────────────────────*/
const BINDERS = [];
/**
 * Register a binder for keys. matcher: string | RegExp | (key)=>boolean
 * binder(el, key, getValue, ctx) → disposer()
 */
export function registerBinder(matcher, binderFn) {
  BINDERS.push({ m: matcher, fn: binderFn });
}
function matches(m, key) {
  return (typeof m === 'string') ? (m === key)
       : (m instanceof RegExp)   ? m.test(key)
       : (typeof m === 'function') ? !!m(key)
       : false;
}
function findBinder(key) {
  for (let i = BINDERS.length - 1; i >= 0; i--) {
    if (matches(BINDERS[i].m, key)) return BINDERS[i].fn;
  }
  return null;
}

// class ← string | array | Set | {name:boolean}
registerBinder('class', (el, _k, get) => {
  let prev = new Set();
  function toSet(v) {
    if (v == null || v === '') return new Set();
    if (typeof v === 'string') return new Set(v.trim().split(/\s+/));
    if (Array.isArray(v) || (typeof Set !== 'undefined' && v instanceof Set)) return new Set(v);
    if (typeof v === 'object') {
      const s = new Set();
      for (const k in v) if (v[k]) s.add(k);
      return s;
    }
    return new Set([String(v)]);
  }
  const d = rxEffect(() => {
    const next = toSet(typeof get === 'function' ? get() : get);
    scheduleBind(() => {
      prev.forEach(c => { if (!next.has(c)) el.classList.remove(c); });
      next.forEach(c => { if (!prev.has(c)) el.classList.add(c); });
      prev = next;
    });
  }, [get]);
  return () => d();
});

// style ← cssText string | {prop:value}
registerBinder('style', (el, _k, get) => {
  let prev = Object.create(null);
  const d = rxEffect(() => {
    const v = (typeof get === 'function') ? get() : get;
    scheduleBind(() => {
      if (v == null) {
        for (const k in prev) el.style.removeProperty(k);
        prev = Object.create(null);
        return;
      }
      if (typeof v === 'string') {
        el.style.cssText = v;
        prev = Object.create(null);
        return;
      }
      const next = v || {};
      for (const k in next) {
        const nv = next[k];
        if (prev[k] !== nv) {
          if (nv == null || nv === '') el.style.removeProperty(k);
          else el.style.setProperty(k, String(nv));
        }
      }
      for (const k in prev) if (!(k in next)) el.style.removeProperty(k);
      prev = { ...next };
    });
  }, [get]);
  return () => d();
});

// dataset.foo
registerBinder((k) => /^dataset\./.test(k), (el, key, get) => {
  const dk = key.slice(8);
  const d = rxEffect(() => {
    const v = (typeof get === 'function') ? get() : get;
    scheduleBind(() => {
      if (v == null) delete el.dataset[dk];
      else el.dataset[dk] = String(v);
    });
  }, [get]);
  return () => d();
});

// aria-*
registerBinder((k) => /^aria-/.test(k), (el, key, get) => {
  const d = rxEffect(() => {
    const v = (typeof get === 'function') ? get() : get;
    scheduleBind(() => {
      if (v == null) el.removeAttribute(key);
      else el.setAttribute(key, String(v));
    });
  }, [get]);
  return () => d();
});

function bindValueLike(el, key, get) {
  const d = rxEffect(() => {
    const v = (typeof get === 'function') ? get() : get;
    scheduleBind(() => {
      if (key === 'checked' || key === 'disabled') {
        const flag = !!v;
        el[key] = flag;
        if (flag) el.setAttribute(key, '');
        else el.removeAttribute(key);
        return;
      }
      if (key === 'value') {
        const active = typeof document !== 'undefined' && document.activeElement === el;
        const next = v == null ? '' : String(v);
        if (el.value !== next) {
          let sel = null;
          if (active && el.selectionStart != null) {
            try { sel = { s: el.selectionStart, e: el.selectionEnd, d: el.selectionDirection }; } catch {}
          }
          el.value = next;
          if (sel) {
            try { el.setSelectionRange(sel.s, sel.e, sel.d || 'none'); } catch {}
          }
        }
        return;
      }
      el[key] = v;
    });
  }, [get]);
  return () => d();
}

/**
 * r-bind – fine-grained binding.
 * key: 'textContent'|'value'|'checked'|'disabled'|'class'|'style'|
 *      'dataset.foo'|'aria-*'|'attr:name'|'prop:name'|anyPropOrAttr
 */
export function rbind(el, key, source) {
  const get = (typeof source === 'function') ? source : () => source;

  // custom binder?
  const b = findBinder(key);
  if (b) { pushDispose(el, b(el, key, get, {})); return; }

  // text shorthands
  if (!key || key === 'text' || key === 'textContent') {
    const d = rxEffect(() => {
      const v = get();
      scheduleBind(() => { el.textContent = v == null ? '' : String(v); });
    }, [get]);
    pushDispose(el, () => d());
    return;
  }

  // value-like
  if (key === 'value' || key === 'checked' || key === 'disabled') {
    pushDispose(el, bindValueLike(el, key, get));
    return;
  }

  // explicit attribute
  if (key.startsWith('attr:')) {
    const name = key.slice(5);
    const d = rxEffect(() => {
      const v = get();
      scheduleBind(() => {
        if (v == null) el.removeAttribute(name);
        else el.setAttribute(name, String(v));
      });
    }, [get]);
    pushDispose(el, () => d());
    return;
  }

  // explicit property
  if (key.startsWith('prop:')) {
    pushDispose(el, bindValueLike(el, key.slice(5), get));
    return;
  }

  // default: prefer property if it exists, else attribute
  const name = key;
  const d = rxEffect(() => {
    const v = get();
    scheduleBind(() => {
      if (name in el) {
        el[name] = v;
      } else if (v == null) {
        el.removeAttribute(name);
      } else {
        el.setAttribute(name, String(v));
      }
    });
  }, [get]);
  pushDispose(el, () => d());
}

/*──────────────────────────────────────────────────────────────────────────────
  Legacy back‑compat scanner: compileOnBind(root, ctx)
  (Some older modules may import this; keep it minimal & safe.)
──────────────────────────────────────────────────────────────────────────────*/
/**
 * Scan a subtree and wire only r-on / r-bind (back‑compat).
 * Modern code should use compileAll(), which scans *all* directives. :contentReference[oaicite:1]{index=1}
 */
export function compileOnBind(root, ctx) {
  if (!root || !(root.nodeType === 1 || root.nodeType === 11)) return () => {};

  const els = [];
  if (root.nodeType === 1) els.push(root);
  if (root.querySelectorAll) els.push(...root.querySelectorAll('*'));

  const disposers = [];

  for (const el of els) {
    if (el._rnr_onbind_bound) continue;
    let boundSomething = false;

    // r-on / r-on:*
    for (const attr of Array.from(el.attributes)) {
      const name = attr.name;
      const val  = attr.value;

      if (name === 'r-on') {
        const ref = ctx ? ctx[val] : null;
        if (ref && typeof ref === 'object') {
          for (const evt in ref) ron(el, evt, ref[evt]);
        } else if (typeof ref === 'function') {
          ron(el, 'click', ref);
        }
        el.removeAttribute(name);
        boundSomething = true;
      } else if (name.startsWith('r-on:')) {
        const evt = name.slice(5);
        const ref = ctx ? ctx[val] : null;
        ron(el, evt, ref);
        el.removeAttribute(name);
        boundSomething = true;
      }
    }

    // r-bind / r-bind:*
    for (const attr of Array.from(el.attributes)) {
      const name = attr.name;
      const val  = attr.value;

      if (name === 'r-bind') {
        const src = ctx ? ctx[val] : null;
        rbind(el, 'textContent', src);
        el.removeAttribute(name);
        boundSomething = true;
      } else if (name.startsWith('r-bind:')) {
        const key = name.slice(7);
        const src = ctx ? ctx[val] : null;
        rbind(el, key, src);
        el.removeAttribute(name);
        boundSomething = true;
      }
    }

    if (boundSomething) {
      el._rnr_onbind_bound = true;
      disposers.push(() => disposeOnBind(el));
    }
  }

  return function unbind() {
    for (const fn of disposers) {
      try { fn(); } catch {}
    }
  };
}
