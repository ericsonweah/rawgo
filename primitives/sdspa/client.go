package sdspa

// ClientJS is the self-contained, zero-dependency vanilla ES2022 browser runtime for rawgo-sdspa.
// Served at `<Endpoint>/client.js` with SHA-256 ETag caching and strict CSP compatibility.
const ClientJS = `(() => {
  'use strict';
  if (typeof window === 'undefined' || typeof document === 'undefined') return;
  if (window.__RAWGO_SDSPA_BOOTED__) return;
  window.__RAWGO_SDSPA_BOOTED__ = true;

  const PREFETCH_HOVER_DELAY_MS = 65;
  const DEFAULT_CACHE_TTL_MS = 20000;
  const MAX_CACHE_ENTRIES = 30;
  const MAX_CACHE_BYTES = 2 * 1024 * 1024; // 2 MiB bounded navigation cache
  const MAX_KEEP_ALIVE_VIEWS = 5;
  const ASSET_LOAD_TIMEOUT_MS = 8000;
  const MUTATING_PATH_RE = /(?:^|\/)(?:logout|signout|sign-out|log-out|delete|destroy|unsubscribe)(?:\/|$|\?)/i;

  const bootScript = document.currentScript || document.querySelector('script[data-sdspa-version],script[src*="/client.js"]');
  let bootVersion =
    bootScript?.getAttribute('data-sdspa-version') ||
    document.documentElement.getAttribute('data-sdspa-version') ||
    document.querySelector('meta[name="sdspa-version"]')?.getAttribute('content') ||
    '';
  let currentSessionEpoch = document.querySelector('meta[name="sdspa-epoch"]')?.getAttribute('content') || '';
  let versionDrifted = false;

  let currentNavSeq = 0;
  let activeNavAbort = null;
  let historyIndex = (typeof window.history?.state?.sdspaIndex === 'number') ? window.history.state.sdspaIndex : 0;
  let navigationsCount = 0;
  let isComposingIME = false;

  // Bounded LRU cache for GET responses & in-flight deduplication
  const navCache = new Map(); // key -> { html, finalUrl, title, status, headers, bytes, expiresAt }
  let navCacheBytes = 0;
  const inflightGets = new Map(); // key -> Promise

  // Bounded LRU keep-alive DOM view cache
  const keepAliveCache = new Map(); // key -> HTMLElement

  // Asset & script tracking
  const loadedScripts = new Set();
  const normalizeAssetHref = (raw) => {
    try {
      return new URL(raw, window.location.href).href;
    } catch (_) {
      return String(raw || '');
    }
  };
  document.querySelectorAll('script[src]').forEach((s) => {
    const src = s.getAttribute('src');
    if (src) loadedScripts.add(normalizeAssetHref(src));
  });

  // Page-scoped cleanup lifecycle (aborted & drained before each page swap)
  let pageAbortController = new AbortController();
  let pageCleanupFns = [];
  const lifecycleHooks = {
    beforeNavigate: new Set(),
    beforeSwap: new Set(),
    afterNavigate: new Set(),
    onError: new Set()
  };

  const runPageCleanups = () => {
    try { pageAbortController.abort(); } catch (_) {}
    pageAbortController = new AbortController();
    const fns = pageCleanupFns.splice(0, pageCleanupFns.length);
    for (let i = fns.length - 1; i >= 0; i--) {
      try { fns[i](); } catch (_) {}
    }
  };

  const getCSPNonce = () =>
    document.querySelector('meta[name="csp-nonce"]')?.getAttribute('content') ||
    bootScript?.nonce ||
    bootScript?.getAttribute('nonce') ||
    '';

  // Safe URL validation: strictly permits http: and https: ONLY. Blocks javascript:, data:, vbscript:, file:, blob:.
  const parseSafeHttpUrl = (raw, base) => {
    if (!raw || typeof raw !== 'string') return null;
    const trimmed = raw.trim();
    if (!trimmed || /^[\u0000-\u001F\u007F]/.test(trimmed)) return null;
    if (trimmed.startsWith('//') || trimmed.startsWith('/\\') || trimmed.startsWith('\\')) return null;
    try {
      const u = new URL(trimmed, base || window.location.href);
      if (u.protocol !== 'http:' && u.protocol !== 'https:') return null;
      return u;
    } catch (_) {
      return null;
    }
  };

  const parseSameOriginUrl = (raw) => {
    const u = parseSafeHttpUrl(raw, window.location.href);
    if (!u || u.origin !== window.location.origin) return null;
    return u;
  };

  const safeFullNavigate = (rawUrl, replace = false) => {
    const u = parseSafeHttpUrl(rawUrl, window.location.href);
    if (!u) {
      document.dispatchEvent(new CustomEvent('sdspa:security-blocked', { detail: { url: String(rawUrl || '') } }));
      return false;
    }
    if (replace) {
      window.location.replace(u.href);
    } else {
      window.location.assign(u.href);
    }
    return true;
  };

  const isSpaDocumentEnabled = () =>
    document.documentElement.hasAttribute('data-sdspa') ||
    document.documentElement.hasAttribute('data-raw-spa') ||
    !!document.body?.hasAttribute('data-sdspa') ||
    !!document.body?.hasAttribute('data-raw-spa');

  const getActiveLayout = () =>
    document.documentElement.getAttribute('data-sdspa-layout') ||
    document.documentElement.getAttribute('data-raw-spa-layout') ||
    document.body?.getAttribute('data-sdspa-layout') ||
    document.body?.getAttribute('data-raw-spa-layout') ||
    '';

  const discoverDocumentOutlets = () => {
    const names = [];
    const seen = new Set();
    document.querySelectorAll('[data-sdspa-outlet],[data-raw-spa-outlet]').forEach((el) => {
      const n = (el.getAttribute('data-sdspa-outlet') || el.getAttribute('data-raw-spa-outlet') || 'main').trim() || 'main';
      if (!seen.has(n)) {
        seen.add(n);
        names.push(n);
      }
    });
    return names;
  };

  // Top progress indicator (aria-hidden="true" so interstitial loading never spams screen readers)
  const ensureProgressBar = () => {
    let bar = document.getElementById('sdspa-progress-bar');
    if (!bar && document.body) {
      bar = document.createElement('div');
      bar.id = 'sdspa-progress-bar';
      bar.className = 'sdspa-progress';
      bar.setAttribute('aria-hidden', 'true');
      bar.setAttribute('data-sdspa-permanent', 'sdspa-progress-bar');
      bar.hidden = true;
      document.body.prepend(bar);
    }
    return bar;
  };

  // Single centralized polite & assertive live regions per document (Modern Web Guidance: accessibility)
  const ensureLiveRegion = (politeness) => {
    const id = politeness === 'assertive' ? 'sdspa-announcer-assertive' : 'sdspa-announcer-polite';
    let region = document.getElementById(id);
    if (!region && document.body) {
      region = document.createElement('div');
      region.id = id;
      region.className = 'sdspa-sr-only';
      region.setAttribute('aria-live', politeness);
      region.setAttribute('aria-atomic', 'true');
      region.setAttribute('data-sdspa-permanent', id);
      document.body.appendChild(region);
    }
    return region;
  };

  let announceTimer = null;
  const announceMessage = (text, politeness = 'polite') => {
    if (!text) return;
    const region = ensureLiveRegion(politeness);
    if (!region) return;
    if (announceTimer) clearTimeout(announceTimer);
    region.textContent = '';
    announceTimer = setTimeout(() => {
      region.textContent = text;
    }, 35);
  };

  // Bounded LRU cache management (permission- & layout-scoped)
  const buildCacheKey = (u) =>
    (currentSessionEpoch || 'unknown') + '|' + (getActiveLayout() || 'default') + '|' + u.pathname + u.search;

  const evictCacheEntry = (key) => {
    const existing = navCache.get(key);
    if (existing) {
      navCacheBytes = Math.max(0, navCacheBytes - (existing.bytes || 0));
      navCache.delete(key);
    }
  };

  // Cross-subsystem teardown hook (Live & UniversalView) skipping permanent subtrees
  const teardownReplacedSubtree = (rootEl) => {
    if (!rootEl || isPermanentElement(rootEl)) return;
    const permPlaceholders = [];
    if (typeof rootEl.querySelectorAll === 'function') {
      const perms = Array.from(rootEl.querySelectorAll('[data-sdspa-permanent],[data-rn-permanent],[raw\\:permanent],[wire\\:permanent]'));
      for (const permEl of perms) {
        if (permEl.parentNode && !permEl.parentNode.closest?.('[data-sdspa-permanent],[data-rn-permanent],[raw\\:permanent],[wire\\:permanent]')) {
          const marker = document.createComment('sdspa-perm-guard');
          permEl.parentNode.replaceChild(marker, permEl);
          permPlaceholders.push({ marker, permEl });
        }
      }
    }
    try {
      window.RawGoLive?.unmountSubtree?.(rootEl);
    } catch (_) {}
    try {
      window.RawGoUniversalView?.disposeSubtree?.(rootEl);
    } catch (_) {}
    for (let i = permPlaceholders.length - 1; i >= 0; i--) {
      const { marker, permEl } = permPlaceholders[i];
      if (marker.parentNode) {
        marker.parentNode.replaceChild(permEl, marker);
      }
    }
  };

  const clearNavigationCache = () => {
    navCache.clear();
    navCacheBytes = 0;
    inflightGets.clear();
    for (const [, viewEl] of keepAliveCache.entries()) {
      teardownReplacedSubtree(viewEl);
      try { viewEl?.remove?.(); } catch (_) {}
    }
    keepAliveCache.clear();
  };

  const storeNavigationCache = (key, entry) => {
    evictCacheEntry(key);
    if (entry.bytes > MAX_CACHE_BYTES) return;
    while (navCache.size >= MAX_CACHE_ENTRIES || (navCacheBytes + entry.bytes > MAX_CACHE_BYTES && navCache.size > 0)) {
      const oldestKey = navCache.keys().next().value;
      if (!oldestKey) break;
      evictCacheEntry(oldestKey);
    }
    navCache.set(key, entry);
    navCacheBytes += entry.bytes;
  };

  const getCachedNavigation = (key) => {
    const entry = navCache.get(key);
    if (!entry) return null;
    if (Date.now() > entry.expiresAt) {
      evictCacheEntry(key);
      return null;
    }
    // Refresh LRU order
    navCache.delete(key);
    navCache.set(key, entry);
    return entry;
  };

  const isResponseCacheable = (resp) => {
    if (!resp || resp.status !== 200) return false;
    const spaCache = (resp.headers.get('X-RawGo-SPA-Cache') || '').toLowerCase();
    if (spaCache.includes('no-store')) return false;
    const cc = (resp.headers.get('Cache-Control') || '').toLowerCase();
    if (cc.includes('no-store') || cc.includes('no-cache')) return false;
    return true;
  };

  const parseCacheTTL = (resp) => {
    const cc = resp.headers.get('Cache-Control') || '';
    const m = cc.match(/max-age=(\d+)/i);
    if (m) {
      const sec = parseInt(m[1], 10);
      if (sec <= 0) return 0;
      return Math.min(sec * 1000, 120000);
    }
    return DEFAULT_CACHE_TTL_MS;
  };

  // HTML parsing via DOMParser (with optional Trusted Types policy hook if host page enforces Trusted Types)
  const parseHTMLDocument = (htmlString) => {
    const parser = new DOMParser();
    const policy = window.RawGoSDSPATrustedPolicy;
    const safeInput = (policy && typeof policy.createHTML === 'function')
      ? policy.createHTML(htmlString)
      : htmlString;
    return parser.parseFromString(safeInput, 'text/html');
  };

  // Deterministic keyed DOM morphing for outlets & OOB regions (zero Virtual DOM, preserves focus & permanent state)
  const getNodeKey = (el) => {
    if (!el || el.nodeType !== 1) return '';
    return (
      el.getAttribute('data-sdspa-key') ||
      el.getAttribute('data-live-key') ||
      el.getAttribute('raw:key') ||
      el.getAttribute('id') ||
      ''
    );
  };

  const isPermanentElement = (el) =>
    el?.nodeType === 1 && (
      el.hasAttribute('data-sdspa-permanent') ||
      el.hasAttribute('data-rn-permanent') ||
      el.hasAttribute('raw:permanent') ||
      el.hasAttribute('wire:permanent') ||
      el.hasAttribute('data-sdspa-preserve') ||
      el.hasAttribute('data-live-ignore')
    );

  const syncAttributes = (target, source) => {
    const removeNames = [];
    for (let i = 0; i < target.attributes.length; i++) {
      const name = target.attributes[i].name;
      if (!source.hasAttribute(name)) removeNames.push(name);
    }
    for (const name of removeNames) {
      target.removeAttribute(name);
    }
    for (let i = 0; i < source.attributes.length; i++) {
      const attr = source.attributes[i];
      if (target.getAttribute(attr.name) !== attr.value) {
        target.setAttribute(attr.name, attr.value);
      }
    }
  };

  const syncFormControlState = (target, source, preserveActiveInput) => {
    const tag = target.tagName;
    if (tag !== 'INPUT' && tag !== 'TEXTAREA' && tag !== 'SELECT') return;
    const isFocused = preserveActiveInput && (document.activeElement === target || isComposingIME);
    if (tag === 'INPUT') {
      const t = (target.type || 'text').toLowerCase();
      if (t === 'checkbox' || t === 'radio') {
        if (!isFocused) target.checked = source.checked;
      } else if (t !== 'file') {
        const nextVal = source.getAttribute('value') ?? source.value ?? '';
        if (!isFocused && target.value !== nextVal) {
          target.value = nextVal;
        }
      }
    } else if (tag === 'TEXTAREA') {
      const nextVal = source.textContent ?? '';
      if (!isFocused && target.value !== nextVal) {
        target.value = nextVal;
      }
    } else if (tag === 'SELECT' && !isFocused) {
      const srcOpts = Array.from(source.options || []);
      const dstOpts = Array.from(target.options || []);
      for (let i = 0; i < Math.min(srcOpts.length, dstOpts.length); i++) {
        dstOpts[i].selected = srcOpts[i].selected;
      }
    }
  };

  const morphElement = (target, source, preserveActiveInput = false) => {
    if (!target || !source) return;
    if (isPermanentElement(target)) return;
    if (target.tagName !== source.tagName) {
      target.replaceWith(document.importNode(source, true));
      return;
    }
    syncAttributes(target, source);
    syncFormControlState(target, source, preserveActiveInput);
    if (target.tagName === 'TEXTAREA') return;

    morphChildren(target, source, preserveActiveInput);
  };

  const morphChildren = (targetParent, sourceParent, preserveActiveInput) => {
    const existingByKey = new Map();
    for (let c = targetParent.firstChild; c; c = c.nextSibling) {
      if (c.nodeType === 1) {
        const k = getNodeKey(c);
        if (k) existingByKey.set(k, c);
      }
    }

    let cur = targetParent.firstChild;
    const srcNodes = Array.from(sourceParent.childNodes);

    for (const srcNode of srcNodes) {
      if (srcNode.nodeType === 1) {
        const key = getNodeKey(srcNode);
        if (key && existingByKey.has(key)) {
          const matched = existingByKey.get(key);
          existingByKey.delete(key);
          if (matched !== cur) {
            targetParent.insertBefore(matched, cur);
          } else {
            cur = cur.nextSibling;
          }
          morphElement(matched, srcNode, preserveActiveInput);
          continue;
        }

        while (cur && cur.nodeType === 1 && getNodeKey(cur) && existingByKey.has(getNodeKey(cur))) {
          cur = cur.nextSibling;
        }

        if (cur && cur.nodeType === 1 && cur.tagName === srcNode.tagName && !getNodeKey(cur) && !isPermanentElement(cur)) {
          const nextCur = cur.nextSibling;
          morphElement(cur, srcNode, preserveActiveInput);
          cur = nextCur;
        } else {
          targetParent.insertBefore(document.importNode(srcNode, true), cur);
        }
      } else if (srcNode.nodeType === 3 || srcNode.nodeType === 8) {
        if (cur && cur.nodeType === srcNode.nodeType) {
          if (cur.nodeValue !== srcNode.nodeValue) cur.nodeValue = srcNode.nodeValue;
          cur = cur.nextSibling;
        } else {
          targetParent.insertBefore(document.importNode(srcNode, false), cur);
        }
      }
    }

    while (cur) {
      const next = cur.nextSibling;
      if (!isPermanentElement(cur)) {
        targetParent.removeChild(cur);
      }
      cur = next;
    }
  };

  const applyRegionSwap = (targetEl, sourceElOrNodes, mode, preserveActiveInput = false) => {
    if (!targetEl) return;
    const swapMode = mode || 'morph';
    switch (swapMode) {
      case 'none':
        return;
      case 'delete':
        targetEl.remove();
        return;
      case 'outerHTML':
        if (sourceElOrNodes.nodeType === 1) {
          targetEl.replaceWith(document.importNode(sourceElOrNodes, true));
        } else {
          targetEl.replaceWith(document.importNode(sourceElOrNodes, true));
        }
        return;
      case 'innerHTML': {
        const frag = document.createDocumentFragment();
        const children = sourceElOrNodes.childNodes ? Array.from(sourceElOrNodes.childNodes) : [];
        for (const ch of children) frag.appendChild(document.importNode(ch, true));
        targetEl.replaceChildren(frag);
        return;
      }
      case 'append': {
        const frag = document.createDocumentFragment();
        const children = sourceElOrNodes.childNodes ? Array.from(sourceElOrNodes.childNodes) : [];
        for (const ch of children) frag.appendChild(document.importNode(ch, true));
        targetEl.appendChild(frag);
        return;
      }
      case 'prepend': {
        const frag = document.createDocumentFragment();
        const children = sourceElOrNodes.childNodes ? Array.from(sourceElOrNodes.childNodes) : [];
        for (const ch of children) frag.appendChild(document.importNode(ch, true));
        targetEl.prepend(frag);
        return;
      }
      case 'morph':
      default:
        if (sourceElOrNodes.nodeType === 1 && targetEl.tagName === sourceElOrNodes.tagName && sourceElOrNodes.tagName !== 'TEMPLATE') {
          morphElement(targetEl, sourceElOrNodes, preserveActiveInput);
        } else {
          morphChildren(targetEl, sourceElOrNodes, preserveActiveInput);
        }
    }
  };

  // Asset lifecycle: preload new stylesheets & required external scripts BEFORE completing swap;
  // if any required stylesheet or script fails to load, return false so caller falls back cleanly!
  const ensurePageAssets = async (incomingDoc, signal) => {
    if (!incomingDoc?.head) return { ok: true, pendingScripts: [] };

    const existingStyleHrefs = new Set();
    document.head.querySelectorAll('link[rel="stylesheet"]').forEach((l) => {
      const h = l.getAttribute('href');
      if (h) existingStyleHrefs.add(normalizeAssetHref(h));
    });

    const newStylePromises = [];
    const incomingStyles = Array.from(incomingDoc.head.querySelectorAll('link[rel="stylesheet"][href]'));
    for (const srcLink of incomingStyles) {
      const rawHref = srcLink.getAttribute('href');
      const u = parseSafeHttpUrl(rawHref, window.location.href);
      if (!u) continue;
      if (existingStyleHrefs.has(u.href)) continue;
      existingStyleHrefs.add(u.href);

      const required = srcLink.getAttribute('data-sdspa-optional') !== 'true';
      const linkEl = document.createElement('link');
      linkEl.rel = 'stylesheet';
      linkEl.href = rawHref;
      const integrity = srcLink.getAttribute('integrity');
      if (integrity) linkEl.integrity = integrity;
      const crossOrigin = srcLink.getAttribute('crossorigin');
      if (crossOrigin) linkEl.crossOrigin = crossOrigin;
      const nonce = srcLink.getAttribute('nonce') || getCSPNonce();
      if (nonce) linkEl.nonce = nonce;

      const p = new Promise((resolve) => {
        let settled = false;
        const finish = (ok) => {
          if (settled) return;
          settled = true;
          if (!ok) linkEl.remove();
          resolve({ ok: ok || !required, href: rawHref, kind: 'stylesheet' });
        };
        const timer = setTimeout(() => finish(false), ASSET_LOAD_TIMEOUT_MS);
        linkEl.addEventListener('load', () => { clearTimeout(timer); finish(true); }, { once: true });
        linkEl.addEventListener('error', () => { clearTimeout(timer); finish(false); }, { once: true });
        if (signal) {
          signal.addEventListener('abort', () => { clearTimeout(timer); finish(true); }, { once: true });
        }
      });
      document.head.appendChild(linkEl);
      newStylePromises.push(p);
    }

    if (newStylePromises.length > 0) {
      const results = await Promise.all(newStylePromises);
      const failed = results.find((r) => !r.ok);
      if (failed) {
        return { ok: false, failed };
      }
    }

    // Collect page <script src="..."> descriptors from <head> and incoming outlets
    const scriptCandidates = Array.from(incomingDoc.querySelectorAll('script[src]'));
    const pendingScripts = [];
    for (const sc of scriptCandidates) {
      const rawSrc = sc.getAttribute('src');
      const u = parseSafeHttpUrl(rawSrc, window.location.href);
      if (!u) continue;
      if (u.pathname.endsWith('/client.js')) continue;
      const evalMode = (sc.getAttribute('data-sdspa-eval') || '').toLowerCase();
      if (loadedScripts.has(u.href) && evalMode !== 'always') continue;
      pendingScripts.push({
        rawSrc,
        normHref: u.href,
        type: sc.getAttribute('type') || '',
        integrity: sc.getAttribute('integrity') || '',
        crossOrigin: sc.getAttribute('crossorigin') || '',
        nonce: sc.getAttribute('nonce') || getCSPNonce(),
        required: sc.getAttribute('data-sdspa-optional') !== 'true'
      });
    }

    return { ok: true, pendingScripts };
  };

  const executePageScripts = async (pendingScripts) => {
    for (const desc of pendingScripts) {
      const scriptEl = document.createElement('script');
      scriptEl.src = desc.rawSrc;
      scriptEl.async = false;
      if (desc.type) scriptEl.type = desc.type;
      if (desc.integrity) scriptEl.integrity = desc.integrity;
      if (desc.crossOrigin) scriptEl.crossOrigin = desc.crossOrigin;
      if (desc.nonce) scriptEl.nonce = desc.nonce;

      const ok = await new Promise((resolve) => {
        let settled = false;
        const finish = (success) => {
          if (settled) return;
          settled = true;
          if (!success) scriptEl.remove();
          resolve(success);
        };
        const timer = setTimeout(() => finish(false), ASSET_LOAD_TIMEOUT_MS);
        scriptEl.addEventListener('load', () => { clearTimeout(timer); finish(true); }, { once: true });
        scriptEl.addEventListener('error', () => { clearTimeout(timer); finish(false); }, { once: true });
        document.head.appendChild(scriptEl);
      });

      if (ok) {
        loadedScripts.add(desc.normHref);
      } else if (desc.required) {
        return { ok: false, failed: { href: desc.rawSrc, kind: 'script' } };
      }
    }
    return { ok: true };
  };

  const syncDocumentHeadMetadata = (incomingDoc, headerTitle) => {
    const incomingLang = incomingDoc.documentElement?.getAttribute('lang');
    if (incomingLang) {
      document.documentElement.setAttribute('lang', incomingLang);
    }
    const incomingLayout =
      incomingDoc.documentElement?.getAttribute('data-sdspa-layout') ||
      incomingDoc.documentElement?.getAttribute('data-raw-spa-layout') ||
      incomingDoc.body?.getAttribute('data-sdspa-layout');
    if (incomingLayout) {
      document.documentElement.setAttribute('data-sdspa-layout', incomingLayout);
    }

    const nextTitle = incomingDoc.title || headerTitle || document.title;
    if (nextTitle) {
      document.title = nextTitle;
    }

    if (!incomingDoc.head || !document.head) return;

    // Sync canonical link
    const incCanonical = incomingDoc.head.querySelector('link[rel="canonical"]');
    if (incCanonical) {
      const href = incCanonical.getAttribute('href') || '';
      const safe = parseSafeHttpUrl(href, window.location.href);
      if (safe) {
        let cur = document.head.querySelector('link[rel="canonical"]');
        if (!cur) {
          cur = document.createElement('link');
          cur.rel = 'canonical';
          document.head.appendChild(cur);
        }
        cur.href = href;
      }
    }

    // Sync managed <meta> tags (description, robots, csrf-token, og:*, twitter:*, data-sdspa-head)
    incomingDoc.head.querySelectorAll('meta[name],meta[property]').forEach((incMeta) => {
      const name = incMeta.getAttribute('name');
      const prop = incMeta.getAttribute('property');
      const content = incMeta.getAttribute('content') ?? '';
      const isManaged =
        incMeta.hasAttribute('data-sdspa-head') ||
        (name && /^(description|robots|csrf-token|sdspa-.*|twitter:.*)$/i.test(name)) ||
        (prop && /^og:/i.test(prop));
      if (!isManaged) return;

      let existing = null;
      if (name) {
        for (const m of document.head.querySelectorAll('meta[name]')) {
          if (m.getAttribute('name') === name) { existing = m; break; }
        }
      } else if (prop) {
        for (const m of document.head.querySelectorAll('meta[property]')) {
          if (m.getAttribute('property') === prop) { existing = m; break; }
        }
      }
      if (!existing) {
        existing = document.createElement('meta');
        if (name) existing.setAttribute('name', name);
        if (prop) existing.setAttribute('property', prop);
        document.head.appendChild(existing);
      }
      existing.setAttribute('content', content);
    });
  };

  const syncActiveNavigationLinks = (pathname) => {
    document.querySelectorAll('nav a[href], [data-sdspa-nav] a[href], .raw-nav a[href], [data-sdspa-permanent] a[href], [data-rn-permanent] a[href]').forEach((a) => {
      const u = parseSameOriginUrl(a.getAttribute('href'));
      if (!u) return;
      if (u.pathname === pathname) {
        a.setAttribute('aria-current', 'page');
      } else if (a.getAttribute('aria-current') === 'page') {
        a.removeAttribute('aria-current');
      }
    });
  };

  const findOutletElement = (root, name) => {
    const candidates = root.querySelectorAll('[data-sdspa-outlet],[data-raw-spa-outlet]');
    for (const el of candidates) {
      const n = (el.getAttribute('data-sdspa-outlet') || el.getAttribute('data-raw-spa-outlet') || 'main').trim() || 'main';
      if (n === name) return el;
    }
    return null;
  };

  const applyOOBElements = (container) => {
    if (!container) return;
    const oobNodes = Array.from(container.querySelectorAll('[data-sdspa-oob]'));
    for (const oob of oobNodes) {
      const targetSpec = (oob.getAttribute('data-sdspa-oob') || '').trim();
      const mode = (oob.getAttribute('data-sdspa-swap') || 'morph').trim();
      oob.remove();
      if (!targetSpec) continue;
      let targetEl = null;
      if (targetSpec.startsWith('#') || targetSpec.startsWith('[') || targetSpec.startsWith('.')) {
        try { targetEl = document.querySelector(targetSpec); } catch (_) {}
      } else {
        targetEl = findOutletElement(document, targetSpec) || document.getElementById(targetSpec);
      }
      if (!targetEl) continue;
      const contentSource = oob.tagName === 'TEMPLATE' ? oob.content : oob;
      applyRegionSwap(targetEl, contentSource, mode, true);
    }
  };

  // Manage bounded LRU keep-alive views using content-visibility: hidden + inert (faster-spa-view-transitions)
  const stashKeepAliveViews = (outletEl) => {
    if (!outletEl) return;
    outletEl.querySelectorAll('[data-sdspa-keep-alive]').forEach((viewEl) => {
      const key = viewEl.getAttribute('data-sdspa-keep-alive');
      if (!key) return;
      viewEl.classList.add('sdspa-keep-alive-inactive');
      viewEl.setAttribute('aria-hidden', 'true');
      viewEl.setAttribute('inert', '');
      viewEl.remove();
      keepAliveCache.delete(key);
      while (keepAliveCache.size >= MAX_KEEP_ALIVE_VIEWS) {
        const oldestKey = keepAliveCache.keys().next().value;
        if (!oldestKey) break;
        const evicted = keepAliveCache.get(oldestKey);
        keepAliveCache.delete(oldestKey);
        teardownReplacedSubtree(evicted);
        evicted?.remove?.();
      }
      keepAliveCache.set(key, viewEl);
    });
  };

  const restoreKeepAliveViews = (outletEl) => {
    if (!outletEl || keepAliveCache.size === 0) return;
    outletEl.querySelectorAll('[data-sdspa-keep-alive]').forEach((placeholder) => {
      const key = placeholder.getAttribute('data-sdspa-keep-alive');
      if (key && keepAliveCache.has(key)) {
        const cachedEl = keepAliveCache.get(key);
        keepAliveCache.delete(key);
        keepAliveCache.set(key, cachedEl);
        cachedEl.classList.remove('sdspa-keep-alive-inactive');
        cachedEl.removeAttribute('aria-hidden');
        cachedEl.removeAttribute('inert');
        placeholder.replaceWith(cachedEl);
      }
    });
  };

  const fallbackOnFailure = (targetHref, options) => {
    if (options && options.noFallback) return null;
    try {
      const guardKey = 'sdspa_fb_' + targetHref;
      if (window.sessionStorage?.getItem(guardKey) === '1') {
        window.sessionStorage.removeItem(guardKey);
        return null;
      }
      window.sessionStorage?.setItem(guardKey, '1');
      setTimeout(() => { try { window.sessionStorage?.removeItem(guardKey); } catch (_) {} }, 4000);
    } catch (_) {}
    safeFullNavigate(targetHref, !!(options && options.replace));
    return null;
  };

  const commitNavigationResponse = async (seq, rawHtml, meta, options) => {
    if (seq !== currentNavSeq) return null;

    const incomingDoc = parseHTMLDocument(rawHtml);
    if (!incomingDoc || (!incomingDoc.body && !incomingDoc.documentElement)) {
      return fallbackOnFailure(meta.fallbackHref, options);
    }

    // 1. Preload stylesheets & discover page scripts BEFORE swapping DOM (consistent transitions, zero FOUC)
    const assetPrep = await ensurePageAssets(incomingDoc, options.signal);
    if (seq !== currentNavSeq) return null;
    if (!assetPrep.ok) {
      document.dispatchEvent(new CustomEvent('sdspa:asset-error', { detail: assetPrep.failed }));
      for (const fn of lifecycleHooks.onError) { try { fn(assetPrep.failed); } catch (_) {} }
      return fallbackOnFailure(meta.fallbackHref, options);
    }

    // 2. Capture permanent nodes ([data-sdspa-permanent] / [data-rn-permanent]) so === identity survives
    const permSelector = '[data-sdspa-permanent],[data-rn-permanent],[raw\\:permanent],[wire\\:permanent]';
    const savedPerm = new Map();
    document.querySelectorAll(permSelector).forEach((el) => {
      const k =
        el.getAttribute('data-sdspa-permanent') ||
        el.getAttribute('data-rn-permanent') ||
        el.getAttribute('raw:permanent') ||
        el.getAttribute('wire:permanent') ||
        el.id;
      if (k) savedPerm.set(k, el);
    });

    // Optional shared-element temporary view-transition-name setup (same-document-transitions)
    const tempTransitionNodes = [];
    if (options.sourceElement?.nodeType === 1) {
      const vtName = options.sourceElement.getAttribute('data-sdspa-transition-name');
      if (vtName && vtName !== 'none') {
        options.sourceElement.style.viewTransitionName = vtName;
        tempTransitionNodes.push(options.sourceElement);
      }
    }

    for (const fn of lifecycleHooks.beforeSwap) {
      try { fn({ url: meta.finalUrl, status: meta.status, incomingDoc }); } catch (_) {}
    }
    const beforeSwapEv = new CustomEvent('sdspa:before-swap', {
      detail: { url: meta.finalUrl, status: meta.status, incomingDoc },
      cancelable: true
    });
    document.dispatchEvent(beforeSwapEv);
    if (beforeSwapEv.defaultPrevented) return null;

    const isTargetedOnly = !!(meta.retarget || (options.outlets && options.outlets.length > 0 && options.history === 'none'));
    if (!isTargetedOnly) {
      runPageCleanups();
    }

    const preserveActiveInput = meta.status === 422 || !!options.preserveInputs;
    let primaryUpdatedScope = null;

    const performDomUpdate = () => {
      if (seq !== currentNavSeq) return;
      syncDocumentHeadMetadata(incomingDoc, meta.title);

      // Extract & apply out-of-band updates first so outlets don't include raw <template data-sdspa-oob>
      applyOOBElements(incomingDoc.body || incomingDoc);

      if (meta.retarget) {
        let targetEl = null;
        if (meta.retarget.startsWith('#') || meta.retarget.startsWith('[') || meta.retarget.startsWith('.')) {
          try { targetEl = document.querySelector(meta.retarget); } catch (_) {}
        } else {
          targetEl = findOutletElement(document, meta.retarget) || document.getElementById(meta.retarget);
        }
        if (targetEl) {
          const swapMode = meta.reswap || options.swap || 'morph';
          if (swapMode !== 'append' && swapMode !== 'prepend' && swapMode !== 'none') {
            teardownReplacedSubtree(targetEl);
          }
          const incomingTarget = findOutletElement(incomingDoc, meta.retarget) || incomingDoc.body;
          applyRegionSwap(targetEl, incomingTarget, swapMode, preserveActiveInput);
          primaryUpdatedScope = targetEl;
        }
      } else {
        const incomingOutlets = Array.from(incomingDoc.querySelectorAll('[data-sdspa-outlet],[data-raw-spa-outlet]'));
        let swappedAnyOutlet = false;

        if (incomingOutlets.length > 0) {
          const filterSet = (options.outlets && options.outlets.length > 0) ? new Set(options.outlets) : null;
          for (const incOutlet of incomingOutlets) {
            const name = (incOutlet.getAttribute('data-sdspa-outlet') || incOutlet.getAttribute('data-raw-spa-outlet') || 'main').trim() || 'main';
            if (filterSet && !filterSet.has(name)) continue;
            const curOutlet = findOutletElement(document, name);
            if (!curOutlet) continue;
            stashKeepAliveViews(curOutlet);
            const swapMode = meta.reswap || options.swap || 'morph';
            if (swapMode !== 'append' && swapMode !== 'prepend' && swapMode !== 'none') {
              teardownReplacedSubtree(curOutlet);
            }
            // Strip any <script src> inside incoming outlet that executePageScripts manages
            incOutlet.querySelectorAll('script[src]').forEach((s) => s.remove());
            applyRegionSwap(curOutlet, incOutlet, swapMode, preserveActiveInput);
            restoreKeepAliveViews(curOutlet);
            if (!primaryUpdatedScope || name === 'main') primaryUpdatedScope = curOutlet;
            swappedAnyOutlet = true;
          }
        }

        if (!swappedAnyOutlet && incomingDoc.body && document.body) {
          stashKeepAliveViews(document.body);
          teardownReplacedSubtree(document.body);
          incomingDoc.body.querySelectorAll('script[src]').forEach((s) => s.remove());
          morphElement(document.body, incomingDoc.body, preserveActiveInput);
          restoreKeepAliveViews(document.body);
          primaryUpdatedScope = document.body;
        }
      }

      // Restore permanent DOM nodes if any ancestor swap replaced them
      for (const [key, origNode] of savedPerm.entries()) {
        if (!document.contains(origNode)) {
          for (const cand of document.querySelectorAll(permSelector)) {
            const ck =
              cand.getAttribute('data-sdspa-permanent') ||
              cand.getAttribute('data-rn-permanent') ||
              cand.getAttribute('raw:permanent') ||
              cand.getAttribute('wire:permanent') ||
              cand.id;
            if (ck === key && cand !== origNode) {
              cand.replaceWith(origNode);
              break;
            }
          }
        }
      }
    };

    const prefersReducedMotion =
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    const direction = options.direction || 'forward';
    const allowTransition =
      typeof document.startViewTransition === 'function' &&
      !prefersReducedMotion &&
      options.transition !== false &&
      options.transition !== 'none' &&
      meta.status < 400;

    if (!allowTransition) {
      performDomUpdate();
    } else {
      try {
        let vt = null;
        try {
          vt = document.startViewTransition({
            update: () => performDomUpdate(),
            types: [direction]
          });
        } catch (_) {
          vt = document.startViewTransition(() => performDomUpdate());
        }
        await vt.finished.catch(() => {});
      } catch (_) {
        performDomUpdate();
      }
    }

    // Clean up temporary shared-element view-transition-name properties
    for (const node of tempTransitionNodes) {
      node.style.viewTransitionName = '';
    }
    document.querySelectorAll('[data-sdspa-temp-vt]').forEach((el) => {
      el.style.viewTransitionName = '';
      el.removeAttribute('data-sdspa-temp-vt');
    });

    if (seq !== currentNavSeq) return null;

    // 3. Execute any newly discovered page <script src="..."> and verify initialization succeeded
    if (assetPrep.pendingScripts.length > 0) {
      const execRes = await executePageScripts(assetPrep.pendingScripts);
      if (seq !== currentNavSeq) return null;
      if (!execRes.ok) {
        document.dispatchEvent(new CustomEvent('sdspa:asset-error', { detail: execRes.failed }));
        for (const fn of lifecycleHooks.onError) { try { fn(execRes.failed); } catch (_) {} }
        return fallbackOnFailure(meta.fallbackHref, options);
      }
    }

    // 4. Finalize browser History, aria-current, programmatic focus routing, live-region announcement & scroll
    const historyMode = meta.historyMode || options.history || (options.replace ? 'replace' : 'push');
    const historyUrl = meta.historyUrl || meta.finalUrl;
    const parsedFinal = parseSameOriginUrl(historyUrl) || new URL(window.location.href);

    if (historyMode !== 'none' && meta.status < 400) {
      if (historyMode === 'replace') {
        const st = { sdspa: true, rawSpa: true, sdspaIndex: historyIndex, url: historyUrl, scroll: { x: 0, y: 0 } };
        window.history.replaceState(st, '', historyUrl);
      } else if (window.location.pathname + window.location.search + window.location.hash !== historyUrl) {
        historyIndex += 1;
        const st = { sdspa: true, rawSpa: true, sdspaIndex: historyIndex, url: historyUrl, scroll: { x: 0, y: 0 } };
        window.history.pushState(st, '', historyUrl);
      }
    }

    syncActiveNavigationLinks(parsedFinal.pathname);

    // MANDATORY Accessibility Focus Routing (same-document-transitions & forms guides)
    const focusRoot = primaryUpdatedScope || findOutletElement(document, 'main') || document.body;
    if (meta.status === 422) {
      const errTarget = focusRoot?.querySelector('[data-sdspa-error-summary],[aria-invalid="true"],input:invalid,select:invalid,textarea:invalid');
      if (errTarget && typeof errTarget.focus === 'function') {
        if (!errTarget.matches('input,select,textarea,button,a,[tabindex]')) {
          errTarget.setAttribute('tabindex', '-1');
        }
        errTarget.focus();
      }
      announceMessage(meta.announce || 'Validation failed. Please review the highlighted form fields.', 'assertive');
    } else if (options.focus !== false) {
      const headingTarget = focusRoot?.querySelector('[data-sdspa-autofocus],[data-raw-autofocus],h1');
      if (headingTarget && typeof headingTarget.focus === 'function') {
        if (!headingTarget.hasAttribute('tabindex')) {
          headingTarget.setAttribute('tabindex', '-1');
        }
        headingTarget.focus({ preventScroll: true });
      }
      const spoken = meta.announce || (document.title ? 'Navigated to ' + document.title : '');
      if (spoken) announceMessage(spoken, 'polite');
    }

    // Scroll management
    const scrollMode = meta.scrollMode || options.scroll || (options.preserveScroll ? 'preserve' : 'auto');
    if (options.restoreScroll && typeof options.restoreScroll.y === 'number') {
      window.scrollTo(options.restoreScroll.x || 0, options.restoreScroll.y);
    } else if (scrollMode !== 'preserve' && meta.status < 400) {
      if (parsedFinal.hash) {
        const hashEl = document.getElementById(decodeURIComponent(parsedFinal.hash.slice(1)));
        if (hashEl && typeof hashEl.scrollIntoView === 'function') {
          hashEl.scrollIntoView();
        } else {
          window.scrollTo(0, 0);
        }
      } else {
        window.scrollTo(0, 0);
      }
    }

    // Re-hydrate sibling RawGo Live components if RawGoLive is present on the page (loose coupling via global DOM contract)
    if (typeof window.RawGoLive?.scan === 'function') {
      try { window.RawGoLive.scan(); } catch (_) {}
    }

    navigationsCount += 1;
    document.documentElement.setAttribute('data-sdspa-navigations', String(navigationsCount));
    document.documentElement.setAttribute('data-raw-spa-navigations', String(navigationsCount));
    document.documentElement.setAttribute('data-sdspa-url', historyUrl);
    document.documentElement.setAttribute('data-raw-spa-url', historyUrl);

    const detail = {
      url: historyUrl,
      title: document.title,
      status: meta.status,
      cached: !!meta.fromCache,
      partial: !!meta.partial,
      navigations: navigationsCount
    };
    for (const fn of lifecycleHooks.afterNavigate) {
      try { fn(detail); } catch (_) {}
    }
    document.dispatchEvent(new CustomEvent('sdspa:navigated', { detail }));
    document.dispatchEvent(new CustomEvent('raw:navigated', { detail }));
    document.dispatchEvent(new CustomEvent('raw:page-load', { detail }));

    const beacon = document.querySelector('[data-sdspa-beacon],[data-raw-spa-beacon]');
    const beaconUrl = beacon?.getAttribute('data-sdspa-beacon') || beacon?.getAttribute('data-raw-spa-beacon');
    if (beaconUrl) {
      const safeBeacon = parseSameOriginUrl(beaconUrl);
      if (safeBeacon) void fetch(safeBeacon.href, { credentials: 'same-origin' }).catch(() => {});
    }

    return detail;
  };

  const buildRequestHeaders = (options, isPrefetch) => {
    const hdrs = Object.assign({
      'X-RawGo-SPA': '1',
      'X-RawNode-SPA': '1',
      'Accept': 'text/html, application/xhtml+xml'
    }, options?.headers || {});
    const layout = getActiveLayout();
    if (layout) hdrs['X-RawGo-SPA-Layout'] = layout;
    if (bootVersion) hdrs['X-RawGo-SPA-Version'] = bootVersion;
    const outlets = (options?.outlets && options.outlets.length > 0) ? options.outlets : discoverDocumentOutlets();
    if (outlets.length > 0) hdrs['X-RawGo-SPA-Outlets'] = outlets.join(',');
    if (isPrefetch) hdrs['X-RawGo-Prefetch'] = '1';
    if (options?.isForm) hdrs['X-RawGo-SPA-Form'] = '1';

    const csrfMeta = document.querySelector('meta[name="csrf-token"]')?.getAttribute('content');
    if (csrfMeta && options?.method && options.method !== 'GET' && options.method !== 'HEAD' && !hdrs['X-CSRF-Token']) {
      hdrs['X-CSRF-Token'] = csrfMeta;
    }
    return hdrs;
  };

  const inspectSessionEpoch = (resp) => {
    if (!resp) return;
    if (resp.status === 401 || resp.status === 403) {
      if (resp.status === 401 && resp.headers?.get?.('X-RawGo-SPA-Epoch') == null) {
        currentSessionEpoch = '';
      }
      clearNavigationCache();
    }
    const rawEpoch = resp.headers?.get?.('X-RawGo-SPA-Epoch');
    if (rawEpoch !== null && rawEpoch !== undefined) {
      const epoch = rawEpoch.trim();
      if (epoch !== currentSessionEpoch) {
        currentSessionEpoch = epoch;
        clearNavigationCache();
      }
    }
  };

  // Intent & viewport prefetching (respects Save-Data, 2g, mutating-route exclusions, and Cache-Control: no-store)
  const canPrefetch = (rawUrl, el = null) => {
    if (versionDrifted) return null;
    if (el) {
      const pfAttr = el.getAttribute('data-sdspa-prefetch');
      if (pfAttr === 'off' || pfAttr === 'false' || pfAttr === '0') return null;
      const rel = (el.getAttribute('rel') || '').toLowerCase();
      if (rel.includes('nofollow') || rel.includes('external')) return null;
      if (el.hasAttribute('download')) return null;
    }
    const conn = navigator.connection;
    if (conn && (conn.saveData || conn.effectiveType === 'slow-2g' || conn.effectiveType === '2g')) {
      return null;
    }
    const u = parseSameOriginUrl(rawUrl);
    if (!u) return null;
    if (MUTATING_PATH_RE.test(u.pathname)) return null;
    if (u.pathname === window.location.pathname && u.search === window.location.search) return null;
    return u;
  };

  const prefetch = async (rawUrl, el = null) => {
    const u = canPrefetch(rawUrl, el);
    if (!u) return null;
    const key = buildCacheKey(u);
    const hit = getCachedNavigation(key);
    if (hit) return hit;
    if (inflightGets.has(key)) return inflightGets.get(key);

    const reqEpoch = currentSessionEpoch;
    const p = fetch(u.href, {
      method: 'GET',
      headers: buildRequestHeaders({}, true),
      credentials: 'same-origin'
    }).then(async (resp) => {
      inflightGets.delete(key);
      inspectSessionEpoch(resp);
      if (resp.headers.get('X-RawGo-SPA-Reload')) {
        versionDrifted = true;
        clearNavigationCache();
        return null;
      }
      if (!isResponseCacheable(resp)) return null;
      const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
      if (!ct.includes('text/html') && !ct.includes('application/xhtml+xml')) return null;
      const ttl = parseCacheTTL(resp);
      if (ttl <= 0) return null;
      const html = await resp.text();
      const hdrUrl = resp.headers.get('X-RawGo-SPA-URL');
      const resolved = parseSameOriginUrl(hdrUrl || resp.url || u.href) || u;
      const entry = {
        html,
        finalUrl: resolved.pathname + resolved.search,
        title: resp.headers.get('X-RawGo-SPA-Title') || '',
        status: resp.status,
        partial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
        bytes: html.length * 2,
        expiresAt: Date.now() + ttl
      };
      if (reqEpoch !== currentSessionEpoch) {
        storeNavigationCache(buildCacheKey(resolved), entry);
      } else {
        storeNavigationCache(key, entry);
      }
      return entry;
    }).catch(() => {
      inflightGets.delete(key);
      return null;
    });

    inflightGets.set(key, p);
    return p;
  };

  // Core navigation orchestrator
  const navigate = async (rawUrl, options = {}) => {
    const safeAny = parseSafeHttpUrl(rawUrl, window.location.href);
    if (!safeAny) {
      document.dispatchEvent(new CustomEvent('sdspa:security-blocked', { detail: { url: String(rawUrl || '') } }));
      return null;
    }
    if (safeAny.origin !== window.location.origin || versionDrifted) {
      safeFullNavigate(safeAny.href, !!options.replace);
      return null;
    }

    const method = String(options.method || 'GET').toUpperCase();
    for (const fn of lifecycleHooks.beforeNavigate) {
      try {
        if (fn({ url: safeAny.href, method, options }) === false) return null;
      } catch (_) {}
    }
    const navEv = new CustomEvent('sdspa:navigate', {
      detail: { url: safeAny.href, method, options },
      cancelable: true
    });
    document.dispatchEvent(navEv);
    if (navEv.defaultPrevented) return null;

    if (activeNavAbort) {
      try { activeNavAbort.abort(); } catch (_) {}
    }
    const seq = ++currentNavSeq;
    const controller = new AbortController();
    activeNavAbort = controller;
    options = Object.assign({}, options, { signal: controller.signal });

    // Persist current scroll coordinates into current history entry before leaving
    if (options.history !== 'none') {
      try {
        window.history.replaceState(
          Object.assign({}, window.history.state || {}, {
            sdspa: true,
            rawSpa: true,
            sdspaIndex: historyIndex,
            scroll: { x: window.scrollX, y: window.scrollY }
          }),
          ''
        );
      } catch (_) {}
    }

    const progressBar = ensureProgressBar();
    const progressTimer = setTimeout(() => {
      if (progressBar && seq === currentNavSeq) {
        progressBar.hidden = false;
        progressBar.setAttribute('data-active', 'true');
        progressBar.style.transform = 'scaleX(0.72)';
      }
    }, 75);
    document.documentElement.setAttribute('data-sdspa-loading', 'true');

    try {
      if (method !== 'GET' && method !== 'HEAD') {
        clearNavigationCache();
      }

      const cacheKey = buildCacheKey(safeAny);
      if (method === 'GET' && !options.bypassCache && (!options.outlets || options.outlets.length === 0)) {
        let cached = getCachedNavigation(cacheKey);
        if (!cached && inflightGets.has(cacheKey)) {
          cached = await inflightGets.get(cacheKey);
        }
        if (seq !== currentNavSeq) return null;
        if (cached && cached.html) {
          return await commitNavigationResponse(seq, cached.html, {
            finalUrl: cached.finalUrl + (safeAny.hash || ''),
            fallbackHref: safeAny.href,
            title: cached.title,
            status: cached.status || 200,
            partial: cached.partial,
            fromCache: true
          }, options);
        }
      }

      const headers = buildRequestHeaders(Object.assign({}, options, { method }), false);
      headers['X-RawGo-SPA-Seq'] = String(seq);

      const resp = await fetch(safeAny.href, {
        method,
        headers,
        body: options.body || null,
        credentials: 'same-origin',
        redirect: 'follow',
        signal: controller.signal
      });
      if (seq !== currentNavSeq) return null;

      inspectSessionEpoch(resp);

      const serverVer = resp.headers.get('X-RawGo-SPA-Version') || '';
      if (!bootVersion && serverVer) {
        bootVersion = serverVer;
      }

      const explicitLoc = resp.headers.get('X-RawGo-SPA-Location');
      const forceReload = resp.headers.get('X-RawGo-SPA-Reload');
      if (explicitLoc) {
        const locUrl = parseSafeHttpUrl(explicitLoc, window.location.href);
        if (!locUrl) return null;
        if (forceReload || locUrl.origin !== window.location.origin) {
          safeFullNavigate(locUrl.href, !!options.replace);
          return null;
        }
        return await navigate(locUrl.href, { replace: !!options.replace, bypassCache: true });
      }

      if (forceReload || (bootVersion && serverVer && serverVer !== bootVersion)) {
        versionDrifted = true;
        clearNavigationCache();
        if (method === 'GET') {
          safeFullNavigate(resp.url || safeAny.href, !!options.replace);
        }
        return null;
      }

      // If fetch followed a cross-origin redirect (e.g. external SSO), perform clean browser navigation
      if (resp.redirected && resp.url) {
        const redirUrl = parseSafeHttpUrl(resp.url, window.location.href);
        if (redirUrl && redirUrl.origin !== window.location.origin) {
          safeFullNavigate(redirUrl.href, false);
          return null;
        }
      }

      const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
      if (!ct.includes('text/html') && !ct.includes('application/xhtml+xml')) {
        if (method === 'GET') {
          safeFullNavigate(resp.url || safeAny.href, !!options.replace);
        }
        return null;
      }

      const html = await resp.text();
      if (seq !== currentNavSeq) return null;

      const hdrUrl = resp.headers.get('X-RawGo-SPA-URL');
      const resolved = parseSameOriginUrl(hdrUrl || resp.url || safeAny.href) || safeAny;
      const finalUrl = resolved.pathname + resolved.search + (safeAny.hash || '');
      const title = resp.headers.get('X-RawGo-SPA-Title') || '';
      const partial = resp.headers.get('X-RawGo-SPA-Partial') === '1';

      if (method === 'GET' && isResponseCacheable(resp) && (!options.outlets || options.outlets.length === 0)) {
        const ttl = parseCacheTTL(resp);
        if (ttl > 0) {
          storeNavigationCache(buildCacheKey(resolved), {
            html,
            finalUrl: resolved.pathname + resolved.search,
            title,
            status: resp.status,
            partial,
            bytes: html.length * 2,
            expiresAt: Date.now() + ttl
          });
        }
      }

      let historyMode = '';
      let historyUrl = '';
      const pushHdr = resp.headers.get('X-RawGo-SPA-Push-URL');
      const repHdr = resp.headers.get('X-RawGo-SPA-Replace-URL');
      if (pushHdr && parseSameOriginUrl(pushHdr)) {
        historyMode = 'push';
        historyUrl = pushHdr;
      } else if (repHdr && parseSameOriginUrl(repHdr)) {
        historyMode = 'replace';
        historyUrl = repHdr;
      } else if (resp.status >= 400) {
        historyMode = 'none';
      }

      return await commitNavigationResponse(seq, html, {
        finalUrl,
        fallbackHref: resolved.href,
        title,
        status: resp.status,
        partial,
        retarget: resp.headers.get('X-RawGo-SPA-Retarget') || options.retarget || '',
        reswap: resp.headers.get('X-RawGo-SPA-Reswap') || '',
        historyMode,
        historyUrl,
        scrollMode: resp.headers.get('X-RawGo-SPA-Scroll') || '',
        announce: resp.headers.get('X-RawGo-SPA-Announce') || ''
      }, options);
    } catch (err) {
      if (err && err.name === 'AbortError') return null;
      for (const fn of lifecycleHooks.onError) { try { fn(err); } catch (_) {} }
      document.dispatchEvent(new CustomEvent('sdspa:error', { detail: { url: safeAny.href, method, error: err } }));
      if (method === 'GET') {
        return fallbackOnFailure(safeAny.href, options);
      }
      announceMessage('Request failed due to a network error. Please try again.', 'assertive');
      return null;
    } finally {
      clearTimeout(progressTimer);
      if (activeNavAbort === controller) {
        activeNavAbort = null;
        document.documentElement.removeAttribute('data-sdspa-loading');
        if (progressBar) {
          progressBar.style.transform = 'scaleX(1)';
          setTimeout(() => {
            if (!activeNavAbort) {
              progressBar.removeAttribute('data-active');
              progressBar.hidden = true;
              progressBar.style.transform = 'scaleX(0)';
            }
          }, 160);
        }
      }
    }
  };

  // Progressive form submission with duplicate-submit guard & cancellation
  const activeFormAborts = new WeakMap();

  const submitForm = async (form, submitter = null) => {
    if (!form) return null;

    if (form.getAttribute('data-sdspa-submitting') === 'true') {
      if (!form.hasAttribute('data-sdspa-cancel-previous')) {
        return null; // Duplicate submission blocked!
      }
      const prev = activeFormAborts.get(form);
      if (prev) { try { prev.abort(); } catch (_) {} }
    }

    if (!form.noValidate && typeof form.checkValidity === 'function' && !form.checkValidity()) {
      if (typeof form.reportValidity === 'function') form.reportValidity();
      return null;
    }

    const rawAction =
      submitter?.getAttribute('formaction') ||
      form.getAttribute('action') ||
      window.location.href;
    let method = String(
      submitter?.getAttribute('formmethod') ||
      form.getAttribute('method') ||
      'GET'
    ).toUpperCase();

    const targetUrl = parseSameOriginUrl(rawAction);
    if (!targetUrl) {
      return null;
    }

    const formData = new FormData(form);
    if (submitter && submitter.name) {
      formData.append(submitter.name, submitter.value || '');
    }

    const spoofMethod = String(formData.get('_method') || '').toUpperCase();
    if (method === 'POST' && (spoofMethod === 'PUT' || spoofMethod === 'PATCH' || spoofMethod === 'DELETE')) {
      method = spoofMethod;
    }

    const targetOutletAttr =
      submitter?.getAttribute('data-sdspa-target') ||
      form.getAttribute('data-sdspa-target') ||
      '';
    const swapAttr =
      submitter?.getAttribute('data-sdspa-swap') ||
      form.getAttribute('data-sdspa-swap') ||
      '';
    const scrollAttr =
      form.getAttribute('data-sdspa-scroll') ||
      form.getAttribute('raw:scroll') ||
      form.getAttribute('data-raw-scroll') ||
      '';
    const historyAttr = form.getAttribute('data-sdspa-history') || '';

    form.setAttribute('data-sdspa-submitting', 'true');
    form.setAttribute('aria-busy', 'true');
    const wasSubmitterDisabled = submitter ? !!submitter.disabled : false;
    if (submitter && !wasSubmitterDisabled) {
      submitter.disabled = true;
    }

    try {
      const navOpts = {
        method,
        bypassCache: true,
        isForm: true,
        retarget: targetOutletAttr,
        swap: swapAttr,
        scroll: scrollAttr,
        history: historyAttr || undefined,
        preserveScroll: scrollAttr === 'preserve',
        sourceElement: form
      };

      if (method === 'GET') {
        const params = new URLSearchParams();
        for (const [k, v] of formData.entries()) {
          if (typeof v === 'string') params.append(k, v);
        }
        targetUrl.search = params.toString();
        return await navigate(targetUrl.href, navOpts);
      }

      navOpts.body = formData;
      return await navigate(targetUrl.href, navOpts);
    } finally {
      form.removeAttribute('data-sdspa-submitting');
      form.removeAttribute('aria-busy');
      if (submitter && !wasSubmitterDisabled) {
        submitter.disabled = false;
      }
    }
  };

  // Determine whether an <a> click is eligible for SDSPA interception
  const shouldInterceptAnchor = (anchor, event) => {
    if (!anchor || anchor.tagName !== 'A') return false;
    if (event) {
      if (event.defaultPrevented) return false;
      if (event.button != null && event.button !== 0) return false;
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return false;
    }
    if (anchor.hasAttribute('download')) return false;
    const target = anchor.getAttribute('target');
    if (target && target !== '_self') return false;
    const rel = (anchor.getAttribute('rel') || '').toLowerCase();
    if (rel.includes('external')) return false;
    if (anchor.closest('[data-sdspa-ignore],[data-sdspa="false"],[raw\\:navigate="false"],[data-raw-navigate="false"]')) {
      return false;
    }

    const explicitOptIn =
      anchor.hasAttribute('data-sdspa-link') ||
      anchor.hasAttribute('raw:navigate') ||
      anchor.hasAttribute('raw:navigate.hover') ||
      anchor.hasAttribute('raw:navigate.replace') ||
      anchor.hasAttribute('wire:navigate') ||
      anchor.hasAttribute('data-raw-navigate') ||
      !!anchor.closest('[data-sdspa-links]');

    if (!explicitOptIn && !isSpaDocumentEnabled()) return false;

    const rawHref = anchor.getAttribute('href');
    if (!rawHref || rawHref.startsWith('#')) return false;
    const u = parseSameOriginUrl(rawHref);
    if (!u) return false;
    // Let pure in-page hash jumps execute natively
    if (u.pathname === window.location.pathname && u.search === window.location.search && u.hash) {
      return false;
    }
    return true;
  };

  document.addEventListener('click', (e) => {
    const anchor = e.target?.closest?.('a[href]');
    if (!shouldInterceptAnchor(anchor, e)) return;
    e.preventDefault();

    const historyAttr = anchor.getAttribute('data-sdspa-history') || '';
    const replace =
      historyAttr === 'replace' ||
      anchor.hasAttribute('raw:navigate.replace') ||
      anchor.getAttribute('data-raw-replace') === 'true';
    const scrollAttr =
      anchor.getAttribute('data-sdspa-scroll') ||
      anchor.getAttribute('raw:scroll') ||
      anchor.getAttribute('data-raw-scroll') ||
      '';
    const targetOutlet = anchor.getAttribute('data-sdspa-target') || '';
    const outletsAttr = anchor.getAttribute('data-sdspa-outlets') || '';
    const outlets = outletsAttr ? outletsAttr.split(',').map((s) => s.trim()).filter(Boolean) : undefined;
    const direction = anchor.getAttribute('data-sdspa-transition') || 'forward';

    void navigate(anchor.href, {
      replace,
      history: historyAttr || undefined,
      scroll: scrollAttr || undefined,
      preserveScroll: scrollAttr === 'preserve',
      retarget: targetOutlet,
      outlets,
      direction,
      transition: direction === 'none' ? false : true,
      sourceElement: anchor
    });
  });

  // Hover (65ms dwell) + focus intent prefetching
  let hoverTimer = null;
  let hoveredAnchor = null;
  document.addEventListener('pointerover', (e) => {
    const anchor = e.target?.closest?.('a[href]');
    if (!anchor || anchor === hoveredAnchor) return;
    if (!shouldInterceptAnchor(anchor, null) && !anchor.hasAttribute('data-sdspa-prefetch') && !anchor.hasAttribute('raw:prefetch')) {
      return;
    }
    hoveredAnchor = anchor;
    if (hoverTimer) clearTimeout(hoverTimer);
    hoverTimer = setTimeout(() => {
      if (hoveredAnchor === anchor) void prefetch(anchor.href, anchor);
    }, PREFETCH_HOVER_DELAY_MS);
  }, { passive: true });

  document.addEventListener('pointerout', (e) => {
    const anchor = e.target?.closest?.('a[href]');
    if (anchor && anchor === hoveredAnchor) {
      hoveredAnchor = null;
      if (hoverTimer) { clearTimeout(hoverTimer); hoverTimer = null; }
    }
  }, { passive: true });

  document.addEventListener('focusin', (e) => {
    const anchor = e.target?.closest?.('a[href]');
    if (!anchor) return;
    if (!shouldInterceptAnchor(anchor, null) && !anchor.hasAttribute('data-sdspa-prefetch') && !anchor.hasAttribute('raw:prefetch')) {
      return;
    }
    void prefetch(anchor.href, anchor);
  }, { passive: true });

  // Optional viewport prefetching via IntersectionObserver for [data-sdspa-prefetch="viewport"]
  let viewportObserver = null;
  const observeViewportPrefetchLinks = (root = document) => {
    if (typeof IntersectionObserver !== 'function') return;
    const links = root.querySelectorAll?.('a[data-sdspa-prefetch="viewport"][href]') || [];
    if (links.length === 0) return;
    if (!viewportObserver) {
      viewportObserver = new IntersectionObserver((entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) {
            viewportObserver.unobserve(entry.target);
            void prefetch(entry.target.href, entry.target);
          }
        }
      }, { rootMargin: '120px' });
    }
    links.forEach((a) => viewportObserver.observe(a));
  };

  // Intercept eligible <form> submissions
  document.addEventListener('submit', (e) => {
    if (e.defaultPrevented) return;
    const form = e.target?.closest?.('form');
    if (!form || (form.getAttribute('method') || '').toLowerCase() === 'dialog') return;
    // Skip forms owned by rawgo-live or explicitly opted out
    if (
      form.hasAttribute('live:submit') ||
      form.hasAttribute('raw:submit') ||
      form.hasAttribute('wire:submit') ||
      form.hasAttribute('data-sdspa-ignore') ||
      form.getAttribute('data-sdspa') === 'false' ||
      form.getAttribute('raw:navigate') === 'false' ||
      form.getAttribute('data-raw-navigate') === 'false'
    ) {
      return;
    }
    const target = form.getAttribute('target');
    if (target && target !== '_self') return;

    const explicitForm =
      form.hasAttribute('data-sdspa-form') ||
      form.hasAttribute('raw:navigate') ||
      form.hasAttribute('data-raw-navigate');
    if (!explicitForm && !isSpaDocumentEnabled()) return;

    const rawAction = e.submitter?.getAttribute('formaction') || form.getAttribute('action') || window.location.href;
    if (!parseSameOriginUrl(rawAction)) return;

    e.preventDefault();
    void submitForm(form, e.submitter || null);
  });

  // Accessible :user-invalid <-> aria-invalid synchronization & IME composition tracking (Modern Web Guidance)
  document.addEventListener('compositionstart', () => { isComposingIME = true; }, true);
  document.addEventListener('compositionend', () => { isComposingIME = false; }, true);

  const supportsUserInvalid = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('selector(:user-invalid)');
  const fallbackDirtyInputs = new WeakMap();

  const syncAriaInvalid = (input, eventType) => {
    if (!input?.matches?.('input,textarea,select')) return;
    if (supportsUserInvalid) {
      if (input.matches(':user-invalid')) {
        input.setAttribute('aria-invalid', 'true');
      } else if (eventType === 'input' || eventType === 'blur') {
        if (input.checkValidity()) input.removeAttribute('aria-invalid');
      }
      return;
    }
    // WeakMap fallback when :user-invalid is unsupported
    const st = fallbackDirtyInputs.get(input) || { dirty: false, blurred: false };
    if (eventType === 'input' || eventType === 'change') st.dirty = true;
    if (eventType === 'blur') st.blurred = true;
    fallbackDirtyInputs.set(input, st);
    if (st.dirty && st.blurred) {
      const valid = input.checkValidity();
      input.classList.toggle('sdspa-user-invalid', !valid);
      if (!valid) input.setAttribute('aria-invalid', 'true');
      else input.removeAttribute('aria-invalid');
    }
  };
  document.addEventListener('blur', (e) => syncAriaInvalid(e.target, 'blur'), true);
  document.addEventListener('input', (e) => {
    if (e.target?.getAttribute?.('aria-invalid') === 'true') syncAriaInvalid(e.target, 'input');
  }, true);

  // Browser Back / Forward History popstate integration
  window.addEventListener('popstate', (e) => {
    if (!isSpaDocumentEnabled() && !e.state?.sdspa && !e.state?.rawSpa) return;
    const targetIdx = typeof e.state?.sdspaIndex === 'number' ? e.state.sdspaIndex : 0;
    const direction = targetIdx < historyIndex ? 'backward' : 'forward';
    historyIndex = targetIdx;
    void navigate(window.location.href, {
      history: 'none',
      direction,
      restoreScroll: e.state?.scroll || { x: 0, y: 0 },
      bypassCache: false
    });
  });

  // Bridge for rawgo-live client 'live:navigate' CustomEvent when present
  window.addEventListener('live:navigate', (e) => {
    const url = e.detail?.url;
    if (url && parseSameOriginUrl(url)) {
      e.preventDefault();
      void navigate(url, { replace: !!e.detail?.replace });
    }
  });

  // Optional Server-Sent Events (SSE) out-of-band & invalidation subscriber
  let sseSource = null;
  const disconnectSSE = () => {
    if (sseSource) {
      try { sseSource.close(); } catch (_) {}
      sseSource = null;
      document.documentElement.removeAttribute('data-sdspa-sse-connected');
    }
  };

  const connectSSE = (rawEndpoint) => {
    disconnectSSE();
    if (typeof EventSource !== 'function') return null;
    const u = parseSameOriginUrl(rawEndpoint);
    if (!u) return null;
    const es = new EventSource(u.href, { withCredentials: true });
    sseSource = es;

    es.addEventListener('open', () => {
      document.documentElement.setAttribute('data-sdspa-sse-connected', 'true');
    });

    es.addEventListener('oob', (ev) => {
      try {
        const msg = JSON.parse(ev.data || '{}');
        if (!msg.target || typeof msg.html !== 'string') return;
        let targetEl = null;
        if (msg.target.startsWith('#') || msg.target.startsWith('[') || msg.target.startsWith('.')) {
          targetEl = document.querySelector(msg.target);
        } else {
          targetEl = findOutletElement(document, msg.target) || document.getElementById(msg.target);
        }
        if (!targetEl) return;
        const parsed = parseHTMLDocument('<body>' + msg.html + '</body>');
        if (parsed?.body) {
          applyRegionSwap(targetEl, parsed.body, msg.swap || 'morph', true);
        }
      } catch (_) {}
    });

    es.addEventListener('invalidate', (ev) => {
      try {
        const msg = JSON.parse(ev.data || '{}');
        const prefix = String(msg.url || '');
        if (!prefix) {
          clearNavigationCache();
        } else {
          for (const k of Array.from(navCache.keys())) {
            const sep = k.lastIndexOf('|');
            const kPath = sep >= 0 ? k.slice(sep + 1) : k;
            if (k === prefix || kPath === prefix || kPath.startsWith(prefix)) evictCacheEntry(k);
          }
        }
        if (msg.revalidate && prefix && (window.location.pathname + window.location.search).startsWith(prefix)) {
          void navigate(window.location.href, { history: 'none', scroll: 'preserve', bypassCache: true, focus: false });
        }
      } catch (_) {}
    });

    es.addEventListener('reload', (ev) => {
      try {
        const msg = JSON.parse(ev.data || '{}');
        if (msg.version && bootVersion && msg.version !== bootVersion) {
          versionDrifted = true;
          clearNavigationCache();
        }
      } catch (_) {}
    });

    es.addEventListener('navigate', (ev) => {
      try {
        const msg = JSON.parse(ev.data || '{}');
        if (msg.url && parseSameOriginUrl(msg.url)) {
          void navigate(msg.url);
        }
      } catch (_) {}
    });

    return es;
  };

  // Initialize initial history state & optional declarative SSE attribute
  const bootInit = () => {
    if ('scrollRestoration' in window.history && isSpaDocumentEnabled()) {
      window.history.scrollRestoration = 'manual';
    }
    try {
      if (!window.history.state || !window.history.state.sdspa) {
        window.history.replaceState(
          Object.assign({}, window.history.state || {}, {
            sdspa: true,
            rawSpa: true,
            sdspaIndex: historyIndex,
            url: window.location.pathname + window.location.search + window.location.hash,
            scroll: { x: window.scrollX, y: window.scrollY }
          }),
          ''
        );
      }
    } catch (_) {}

    syncActiveNavigationLinks(window.location.pathname);
    observeViewportPrefetchLinks(document);

    const sseAttr =
      document.documentElement.getAttribute('data-sdspa-sse') ||
      document.body?.getAttribute('data-sdspa-sse');
    if (sseAttr) {
      connectSSE(sseAttr);
    }

    document.documentElement.setAttribute('data-sdspa-ready', 'true');
    if (!document.documentElement.hasAttribute('data-raw-spa-ready')) {
      document.documentElement.setAttribute('data-raw-spa-ready', 'true');
    }
  };

  lifecycleHooks.afterNavigate.add(() => observeViewportPrefetchLinks(document));
  window.addEventListener('pagehide', () => {
    disconnectSSE();
    runPageCleanups();
  });

  const api = {
    navigate,
    prefetch,
    submitForm,
    clearCache: clearNavigationCache,
    connectSSE,
    disconnectSSE,
    onCleanup(fn) {
      if (typeof fn === 'function') pageCleanupFns.push(fn);
      return () => {
        const idx = pageCleanupFns.indexOf(fn);
        if (idx >= 0) pageCleanupFns.splice(idx, 1);
      };
    },
    pageSignal() {
      return pageAbortController.signal;
    },
    on(hookName, fn) {
      const set = lifecycleHooks[hookName];
      if (!set || typeof fn !== 'function') return () => {};
      set.add(fn);
      return () => set.delete(fn);
    },
    stats() {
      return {
        version: bootVersion,
        versionDrifted,
        sessionEpoch: currentSessionEpoch,
        navigations: navigationsCount,
        cacheEntries: navCache.size,
        cacheKeys: Array.from(navCache.keys()),
        cacheBytes: navCacheBytes,
        keepAliveViews: keepAliveCache.size,
        loadedScripts: loadedScripts.size,
        sseConnected: !!sseSource && sseSource.readyState === 1,
        url: window.location.pathname + window.location.search
      };
    }
  };

  window.RawGoSDSPA = api;
  window.RawGo = Object.assign(window.RawGo || {}, {
    SDSPA: api,
    SPA: window.RawGo?.SPA || api
  });

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', bootInit, { once: true });
  } else {
    bootInit();
  }
})();
`

// ClientCSS provides compositor-friendly progress indicators, directional View Transitions,
// keep-alive view state caching (`content-visibility: hidden`), accessible visually-hidden live regions,
// and `:user-invalid` validation cues for rawgo-sdspa.
const ClientCSS = `/* RawGo SDSPA Client Stylesheet (Zero Dependencies, Compositor-Only Motion) */
.sdspa-progress {
  position: fixed;
  inset-block-start: 0;
  inset-inline: 0;
  block-size: 3px;
  background: linear-gradient(90deg, #2563eb, #06b6d4);
  transform-origin: 0 50%;
  transform: scaleX(0);
  transition: transform 0.18s ease-out, opacity 0.18s ease-out;
  z-index: 2147483646;
  pointer-events: none;
}

@media (prefers-reduced-motion: reduce) {
  .sdspa-progress {
    transition: opacity 0.15s linear;
  }
}

/* Visually hidden live-region utility preserving accessibility tree exposure */
.sdspa-sr-only:where(:not(:focus-within, :active)) {
  position: absolute !important;
  clip-path: inset(50%) !important;
  overflow: hidden !important;
  width: 1px !important;
  height: 1px !important;
  margin: -1px !important;
  padding: 0 !important;
  border: 0 !important;
  white-space: nowrap !important;
}

/* Keep-alive cached views: skip layout/paint while retaining render state */
.sdspa-keep-alive-inactive {
  content-visibility: hidden;
  position: absolute;
  inset-inline-start: -99999px;
  pointer-events: none;
}

@supports not (content-visibility: hidden) {
  .sdspa-keep-alive-inactive {
    display: none;
  }
}

/* Directional View Transitions using compositor transform + opacity only */
@keyframes sdspa-slide-out-left {
  to { opacity: 0; transform: translateX(-18px); }
}
@keyframes sdspa-slide-in-right {
  from { opacity: 0; transform: translateX(18px); }
}
@keyframes sdspa-slide-out-right {
  to { opacity: 0; transform: translateX(18px); }
}
@keyframes sdspa-slide-in-left {
  from { opacity: 0; transform: translateX(-18px); }
}

::view-transition-group(root) {
  animation-duration: 0.18s;
  animation-timing-function: cubic-bezier(0.22, 1, 0.36, 1);
}

html:active-view-transition-type(forward)::view-transition-old(root) {
  animation-name: sdspa-slide-out-left;
}
html:active-view-transition-type(forward)::view-transition-new(root) {
  animation-name: sdspa-slide-in-right;
}
html:active-view-transition-type(backward)::view-transition-old(root) {
  animation-name: sdspa-slide-out-right;
}
html:active-view-transition-type(backward)::view-transition-new(root) {
  animation-name: sdspa-slide-in-left;
}

@media (prefers-reduced-motion: reduce) {
  ::view-transition-group(*),
  ::view-transition-old(*),
  ::view-transition-new(*) {
    animation: none !important;
  }
}

/* Accessible form validation cues (:user-invalid + fallback) and focus rings */
:where(input, textarea, select):is(:user-invalid, .sdspa-user-invalid) {
  border-color: #dc2626;
  outline-color: #dc2626;
}

:where(a:any-link, button, input, select, textarea, [tabindex="0"]):focus-visible {
  outline: 2px solid #2563eb;
  outline-offset: 2px;
}

form[data-sdspa-submitting="true"] {
  opacity: 0.85;
}
`
