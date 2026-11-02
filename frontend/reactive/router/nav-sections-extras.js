
'use strict';

// resources/assets/js/reactive/router/nav-sections-extras.js
/**
 * Navigation Sections Extras
 * --------------------------
 * Enhancements for navigation sections.
 */
// Add-ons for makeNavSections: filterable wrapper and a persistence helper.
// Includes: debounced search, match highlighting, per-section "No results",
// global "No results" banner, per-section heading match-count badges,
// and NEW: visible/total counts with a baseline captured at first render.
//
// Depends on: ./reactivity.js (signal), ./effect-shim.js (effect, isSignal),
// and ./active-link.js (makeNavSections).

import { signal } from '../libs/reactivity.js';
import { effect, isSignal } from '../libs/effect-shim.js';
import { makeNavSections } from './active-link.js';




// NEW: track lists and a per-list "force refresh" signal (for manual invalidation)
const TRACKED_LISTS = new Set();          // Set<HTMLElement> (the <ul>/<ol> etc. that holds items)
const FORCE_MAP = new WeakMap();          // WeakMap<HTMLElement, signal<number>>



// ───────────────────────── Utils ─────────────────────────
function slugify(s) {
  return String(s || '')
    .toLowerCase()
    .replace(/<\/?[^>]+(>|$)/g, '')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '') || 'section';
}
function lsGet(key, def) {
  try { const v = localStorage.getItem(key); return v == null ? def : v === '1'; } catch { return def; }
}
function lsSet(key, val) {
  try { localStorage.setItem(key, val ? '1' : '0'); } catch {}
}

// Debounce a signal into a new signal that lags by `ms`.
function debouncedSignal(src, ms) {
  if (!ms || ms <= 0) return src;
  const out = signal(src());
  let t = null;
  effect(() => {
    const v = src();
    if (t) clearTimeout(t);
    t = setTimeout(() => out.set(v), ms);
  }, [src]);
  return out;
}

// Text highlighting helpers
function unmarkIn(el) {
  const marks = el.querySelectorAll('mark[data-rnr-mark]');
  for (const m of marks) {
    const text = document.createTextNode(m.textContent || '');
    const p = m.parentNode;
    if (p) p.replaceChild(text, m);
    if (p) {
      if (text.previousSibling && text.previousSibling.nodeType === 3) {
        text.previousSibling.nodeValue += text.nodeValue;
        p.removeChild(text);
      }
      if (text.nextSibling && text.nextSibling.nodeType === 3) {
        text.nodeValue += text.nextSibling.nodeValue;
        p.removeChild(text.nextSibling);
      }
    }
  }
}
function highlightIn(el, q, cls) {
  if (!q) return;
  const needle = q.toLowerCase();
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, {
    acceptNode(n) {
      const p = n.parentNode; if (!p) return NodeFilter.FILTER_REJECT;
      const tag = p.nodeName;
      if (tag === 'SCRIPT' || tag === 'STYLE' || tag === 'MARK') return NodeFilter.FILTER_REJECT;
      const s = n.nodeValue; if (!s || !s.trim()) return NodeFilter.FILTER_REJECT;
      return NodeFilter.FILTER_ACCEPT;
    }
  });
  const buf = [];
  while (walker.nextNode()) buf.push(walker.currentNode);

  for (const t of buf) {
    let s = t.nodeValue;
    let idx = s.toLowerCase().indexOf(needle);
    if (idx === -1) continue;
    let cur = t;
    while (idx !== -1) {
      const before = cur.nodeValue.slice(0, idx);
      const match  = cur.nodeValue.slice(idx, idx + q.length);
      const after  = cur.nodeValue.slice(idx + q.length);

      const frag = document.createDocumentFragment();
      if (before) frag.appendChild(document.createTextNode(before));

      const mark = document.createElement('mark');
      mark.dataset.rnrMark = '1';
      if (cls) mark.className = cls;
      mark.textContent = match;
      frag.appendChild(mark);

      if (after) frag.appendChild(document.createTextNode(after));

      const parent = cur.parentNode;
      if (!parent) break;
      parent.replaceChild(frag, cur);

      const tail = mark.nextSibling;
      if (!(tail && tail.nodeType === 3)) break;
      cur = tail;
      s = cur.nodeValue;
      idx = s.toLowerCase().indexOf(needle);
    }
  }
}

function createNoResultsNode(listEl, text) {
  const tag = (/^(UL|OL)$/i).test(listEl.tagName) ? 'LI' : 'DIV';
  const el = document.createElement(tag);
  el.dataset.rnrNoResults = '1';
  el.className = 'rnr-nav-no-results';
  el.textContent = text || 'No results';
  if (tag === 'LI') {
    el.style.listStyle = 'none';
    el.style.opacity = '0.7';
  } else {
    el.style.opacity = '0.7';
  }
  return el;
}
function createGlobalEmptyNode(text, className, tag = 'div') {
  const el = document.createElement(tag || 'div');
  el.dataset.rnrGlobalEmpty = '1';
  el.className = className || 'rnr-nav-global-empty';
  el.textContent = text || 'No results';
  el.style.display = 'none';
  return el;
}
function ensureCountBadge(heading, cls) {
  let b = heading.querySelector('[data-rnr-count]');
  if (!b) {
    b = document.createElement('span');
    b.dataset.rnrCount = '1';
    b.setAttribute('aria-live', 'polite');
    b.setAttribute('aria-atomic', 'true');
    if (cls) b.className = cls;
    if (heading.lastChild && heading.lastChild.nodeType === 3) {
      heading.appendChild(document.createTextNode(' '));
    }
    heading.appendChild(b);
  } else if (cls) {
    b.className = cls;
  }
  return b;
}

// ── NEW: baseline totals per section (captured once) ──
const BASELINE_TOTAL = new WeakMap();
/**
 * Compute the baseline total for a list (once).
 * - mode 'all'     → count all items except the per-section placeholder
 * - mode 'visible' → count only items whose display != 'none' at capture time
 */
function getBaselineTotal(list, mode = 'all') {
  if (BASELINE_TOTAL.has(list)) return BASELINE_TOTAL.get(list);
  let total = 0;
  for (const li of Array.from(list.children)) {
    if (li.hasAttribute('data-rnr-no-results')) continue;
    if (mode === 'visible') {
      if (li.style.display !== 'none') total++;
    } else {
      total++;
    }
  }
  BASELINE_TOTAL.set(list, total);
  return total;
}

// ───────────────────────── Persistence ─────────────────────────
/**
 * Persist per-section "open" states by replacing each section's `open` with a writable signal
 * initialised from localStorage, then writing back on change.
 */
export function withPersistedOpen(sections = [], opts = {}) {
  const keyBase = opts.storageKey || 'rnr.navsec';
  const out = [];
  let i = 0;

  for (const s of sections) {
    const labelStr = typeof s.label === 'string' ? s.label : (s.id || `Section ${++i}`);
    const id = s.id || (opts.idFromLabel ? opts.idFromLabel(labelStr) : slugify(labelStr));
    const provided = s.open;
    const initial = lsGet(`${keyBase}:${id}`,
      typeof provided === 'function' ? !!provided() : (isSignal(provided) ? !!provided() : !!provided)
    );
    const openSig = isSignal(provided) && typeof provided.set === 'function'
      ? provided
      : signal(initial);

    effect(() => { lsSet(`${keyBase}:${id}`, !!openSig()); }, [openSig]);
    out.push({ ...s, id, open: openSig });
  }
  return out;
}

// ───────────────────────── Filterable Sections ─────────────────────────
/**
 * makeNavSectionsWithFilter(router, defaultsForSections?)
 *
 * Props when calling the component:
 *   - sections: same shape as makeNavSections
 *   - persistOpenKey?: string
 *   - filter?: {
 *       sig?: signal<string>,
 *       placeholder?: string,
 *       className?: string,
 *       autoFocus?: boolean,
 *       expandOnMatch?: boolean,
 *       debounceMs?: number,
 *       noResultsText?: string,
 *       highlight?: boolean,
 *       highlightClass?: string,
 *       globalEmpty?: { enabled?: boolean, text?: string, className?: string, tag?: string },
 *       headingCount?: {
 *         enabled?: boolean,                 // default false
 *         className?: string,                // e.g. 'badge bg-secondary ms-2'
 *         showWhenEmpty?: boolean,           // default false
 *         // NEW:
 *         totalMode?: 'all'|'visible',       // default 'all'
 *         formatter?: (visible:number, total:number)=>string // default: `${visible}/${total}`
 *       }
 *     }
 *   - ...plus any makeNavSections props (containerTag, sectionTag, listTag, classes, etc.)
 */
export function makeNavSectionsWithFilter(router, defaultsForSections = {}) {
  const Sections = makeNavSections(router, defaultsForSections);

  return function NavSectionsWithFilter(props = {}) {
    const filterCfg = Object.assign({
      placeholder: 'Filter…',
      className: 'form-control form-control-sm',
      autoFocus: false,
      expandOnMatch: true,
      debounceMs: 0,
      noResultsText: 'No results',
      highlight: false,
      highlightClass: '',
      globalEmpty: { enabled: false, text: 'No results', className: 'text-muted', tag: 'div' },
      headingCount: {
        enabled: false,
        className: '',
        showWhenEmpty: false,
        totalMode: 'all',
        formatter: (v, t) => `${v}/${t}`
      }
    }, props.filter || {});

    // Build sections, optionally injecting persisted open signals
    const sections = props.persistOpenKey
      ? withPersistedOpen(props.sections || [], { storageKey: props.persistOpenKey })
      : (props.sections || []);

    // Build the sections DOM using your existing makeNavSections
    const listRoot = Sections({ ...props, sections });

    // NEW: signal to force re-run of the filter pass (besides query changes)
const force = signal(0);

// Register each section's list so we can reset its baseline later; bind to force signal
for (const secEl of Array.from(listRoot.children)) {
  const list = secEl?.lastElementChild;
  if (!list) continue;
  TRACKED_LISTS.add(list);
  FORCE_MAP.set(list, force);
}


    // Wrapper + input
    const wrap = document.createElement(props.containerShellTag || 'div');
    if (props.shellClass) wrap.className = props.shellClass;

    const input = document.createElement('input');
    input.type = 'search';
    input.placeholder = filterCfg.placeholder || 'Filter…';
    if (filterCfg.className) input.className = filterCfg.className;
    if (filterCfg.autoFocus) input.autofocus = true;

    // Reactive query
    const query = (props.filter && props.filter.sig && isSignal(props.filter.sig))
      ? props.filter.sig
      : signal('');

    // Debounced view of the query
    const debouncedQuery = debouncedSignal(query, filterCfg.debounceMs);

    input.addEventListener('input', (e) => query.set(e.target.value));

    // Keep input value in sync if query signal is replaced externally
    effect(() => { if (input.value !== (query() || '')) input.value = query() || ''; }, [query]);

    // Optional global "No results" banner
    let globalEmptyEl = null;
    if (filterCfg.globalEmpty && filterCfg.globalEmpty.enabled) {
      const { text, className, tag } = filterCfg.globalEmpty;
      globalEmptyEl = createGlobalEmptyNode(text, className, tag);
      wrap.appendChild(globalEmptyEl);
    }

    // Filtering logic (debounced)
    effect(() => {
      const q = (debouncedQuery() || '').trim();
      const qLower = q.toLowerCase();
      const hasQ = qLower.length > 0;

      let anyOverallVisible = false;

      // Each direct child of listRoot is a section wrapper (as built by makeNavSections)
      for (const secEl of Array.from(listRoot.children)) {
        const heading = secEl.firstElementChild;
        const list = secEl.lastElementChild;
        if (!list) continue;

        // Ensure a per-section "no results" placeholder exists
        let empty = list.querySelector('[data-rnr-no-results]');
        if (!empty) {
          empty = createNoResultsNode(list, filterCfg.noResultsText);
          empty.style.display = 'none';
          list.appendChild(empty);
        }

        // If highlight is on, clear previous marks for this section first
        if (filterCfg.highlight) unmarkIn(list);

        let visibleCount = 0;

        for (const li of Array.from(list.children)) {
          if (li === empty) continue; // skip placeholder
          const a = li.querySelector('a');
          const text = (a?.textContent || li.textContent || '');
          const match = !hasQ || text.toLowerCase().includes(qLower);

          if (match) {
            if (li.dataset.rnrFiltered === '1') {
              li.style.display = li.dataset.rnrPrevDisplay || '';
              delete li.dataset.rnrPrevDisplay;
              li.dataset.rnrFiltered = '0';
            }
            if (filterCfg.highlight && hasQ) {
              if (a) highlightIn(a, q, filterCfg.highlightClass);
              else   highlightIn(li, q, filterCfg.highlightClass);
            }
          } else {
            if (li.dataset.rnrFiltered !== '1') {
              li.dataset.rnrPrevDisplay = li.style.display || '';
              li.style.display = 'none';
              li.dataset.rnrFiltered = '1';
            }
          }

          if (li.style.display !== 'none') visibleCount++;
        }

        // Per-section "no results"
        empty.style.display = hasQ && visibleCount === 0 ? '' : 'none';

        // Hide entire section when nothing matches and we have a query
        secEl.style.display = hasQ ? (visibleCount === 0 ? 'none' : '') : '';

        // Auto-expand collapsed sections when filtering
        if (filterCfg.expandOnMatch) {
          const isCollapse = list.classList.contains('collapse');
          if (isCollapse) {
            if (hasQ && visibleCount > 0) {
              list.classList.add('show');
              if (heading && heading.hasAttribute('aria-expanded')) heading.setAttribute('aria-expanded', 'true');
            } else {
              list.classList.remove('show');
            }
          }
        }

        // NEW: compute baseline once, then render visible/total on the heading badge
        if (filterCfg.headingCount && filterCfg.headingCount.enabled && heading) {
          const cls = filterCfg.headingCount.className || '';
          const showWhenEmpty = !!filterCfg.headingCount.showWhenEmpty;
          const totalMode = filterCfg.headingCount.totalMode === 'visible' ? 'visible' : 'all';
          const total = getBaselineTotal(list, totalMode);

          // Back-compat: if a custom formatter is provided that only expects one arg,
          // call it with (visible); otherwise (visible, total)
          const fmt = typeof filterCfg.headingCount.formatter === 'function'
            ? filterCfg.headingCount.formatter
            : (v, t) => `${v}/${t}`;

          const badge = ensureCountBadge(heading, cls);
          const shouldShow = hasQ || showWhenEmpty;
          badge.style.display = shouldShow ? '' : 'none';
          if (shouldShow) {
            badge.textContent = (fmt.length >= 2) ? fmt(visibleCount, total) : fmt(visibleCount);
          }
        }

        if (visibleCount > 0) anyOverallVisible = true;
      }

      // Global banner visibility
      if (globalEmptyEl) {
        globalEmptyEl.style.display = (hasQ && !anyOverallVisible) ? '' : 'none';
      }

      // If query cleared and highlight was on, ensure all marks are removed
      if (!hasQ && filterCfg.highlight) {
        unmarkIn(listRoot);
      }
    }, [debouncedQuery, force]);

    wrap.appendChild(input);
    wrap.appendChild(listRoot);
    return wrap;
  };
}

// Reset the captured "total" baselines for all tracked lists under `root` (or globally).
// Then nudge their local filter pass to re-run by bumping a small force signal.
export function resetNavSectionBaselines(root) {
  for (const list of TRACKED_LISTS) {
    if (root && root !== list && !root.contains(list)) continue;
    // Drop cached total so next pass recomputes it (e.g., after role/menu changes)
    BASELINE_TOTAL.delete(list);
    // Force a refresh of the filter pass tied to this list
    const f = FORCE_MAP.get(list);
    if (f) f.set((f() | 0) + 1);
  }
}
