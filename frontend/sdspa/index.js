'use strict';

const DEFAULT_CACHE_TTL_MS = 20000;
const MAX_CACHE_ENTRIES = 30;
const MAX_CACHE_BYTES = 2 * 1024 * 1024;
const MAX_KEEP_ALIVE_VIEWS = 5;
const PREFETCH_HOVER_DELAY_MS = 65;
const MUTATING_PATH_RE = /(?:^|\/)(?:logout|signout|sign-out|log-out|delete|destroy|unsubscribe)(?:\/|$|\?)/i;
const PERMANENT_SELECTOR = '[data-sdspa-permanent],[data-rn-permanent],[raw\\:permanent],[wire\\:permanent]';

const VOID_HTML_TAGS = new Set([
  'area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input',
  'link', 'meta', 'param', 'source', 'track', 'wbr',
]);

function createCustomEvent(win, type, init = {}) {
  const Ctor = win?.CustomEvent || globalThis.CustomEvent;
  if (typeof Ctor === 'function') {
    return new Ctor(type, init);
  }
  const ev = {
    type,
    detail: init.detail ?? null,
    bubbles: Boolean(init.bubbles),
    cancelable: Boolean(init.cancelable),
    defaultPrevented: false,
    preventDefault() {
      if (this.cancelable) this.defaultPrevented = true;
    },
  };
  return ev;
}

function decodeBasicEntities(str) {
  if (!str || !str.includes('&')) return str;
  return str
    .replace(/&amp;/g, '&')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'");
}

function parseAttributesIntoElement(el, attrSource) {
  if (!attrSource || !el?.setAttribute) return;
  const attrRe = /([^\s=/>"']+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
  let match;
  while ((match = attrRe.exec(attrSource)) !== null) {
    const name = match[1];
    if (!name || name === '/') continue;
    const rawVal = match[2] ?? match[3] ?? match[4] ?? '';
    el.setAttribute(name, decodeBasicEntities(rawVal));
  }
}

/**
 * Lightweight zero-dependency HTML parser fallback used only when native DOMParser
 * is unavailable (e.g. headless Node ESM verification environments).
 */
function parseFallbackHTMLDocument(hostDoc, htmlString) {
  const src = String(htmlString || '');
  const createEl = (tag) => hostDoc.createElement(String(tag || 'div').toLowerCase());
  const createText = (txt) => (
    typeof hostDoc.createTextNode === 'function'
      ? hostDoc.createTextNode(txt)
      : { nodeType: 3, nodeValue: txt, textContent: txt, parentNode: null }
  );

  const htmlEl = createEl('html');
  const headEl = createEl('head');
  const bodyEl = createEl('body');
  htmlEl.appendChild(headEl);
  htmlEl.appendChild(bodyEl);

  const htmlOpen = src.match(/<html\b([^>]*)>/i);
  if (htmlOpen) parseAttributesIntoElement(htmlEl, htmlOpen[1]);
  const bodyOpen = src.match(/<body\b([^>]*)>/i);
  if (bodyOpen) parseAttributesIntoElement(bodyEl, bodyOpen[1]);

  let parsedTitle = '';
  const titleMatch = src.match(/<title\b[^>]*>([\s\S]*?)<\/title>/i);
  if (titleMatch) {
    parsedTitle = decodeBasicEntities(titleMatch[1].trim());
  }

  // Extract inner head and body markup (supports both full documents and partial fragments)
  const headMatch = src.match(/<head\b[^>]*>([\s\S]*?)<\/head>/i);
  const bodyMatch = src.match(/<body\b[^>]*>([\s\S]*?)<\/body>/i);

  const parseInto = (parent, markup) => {
    const stack = [parent];
    const tokenRe = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9:-]+)\s*>|<([a-zA-Z0-9:-]+)((?:\s+[^\s=/>"']+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>`]+))?)*)\s*(\/?)>/g;
    let lastIndex = 0;
    let m;
    while ((m = tokenRe.exec(markup)) !== null) {
      if (m.index > lastIndex) {
        const text = decodeBasicEntities(markup.slice(lastIndex, m.index));
        if (text) stack[stack.length - 1].appendChild(createText(text));
      }
      lastIndex = tokenRe.lastIndex;

      if (m[0].startsWith('<!--')) continue;

      const closingTag = m[1];
      if (closingTag) {
        const lowerClose = closingTag.toLowerCase();
        for (let i = stack.length - 1; i > 0; i--) {
          if (stack[i].tagName?.toLowerCase() === lowerClose) {
            stack.length = i;
            break;
          }
        }
        continue;
      }

      const openTag = m[2];
      const attrChunk = m[3] || '';
      const selfClosing = m[4] === '/' || VOID_HTML_TAGS.has(openTag.toLowerCase());
      const el = createEl(openTag);
      parseAttributesIntoElement(el, attrChunk);

      if (openTag.toLowerCase() === 'title' && !parsedTitle) {
        const closeIdx = markup.indexOf('</title>', tokenRe.lastIndex);
        if (closeIdx >= 0) {
          parsedTitle = decodeBasicEntities(markup.slice(tokenRe.lastIndex, closeIdx).trim());
          tokenRe.lastIndex = closeIdx + '</title>'.length;
          lastIndex = tokenRe.lastIndex;
          continue;
        }
      }

      if (openTag.toLowerCase() === 'meta' || openTag.toLowerCase() === 'link') {
        const targetParent = stack.length === 1 && parent === bodyEl && !headMatch ? headEl : stack[stack.length - 1];
        targetParent.appendChild(el);
        continue;
      }

      stack[stack.length - 1].appendChild(el);
      if (!selfClosing) {
        stack.push(el);
      }
    }
    if (lastIndex < markup.length) {
      const tail = decodeBasicEntities(markup.slice(lastIndex));
      if (tail) stack[stack.length - 1].appendChild(createText(tail));
    }
  };

  if (headMatch) parseInto(headEl, headMatch[1]);
  if (bodyMatch) {
    parseInto(bodyEl, bodyMatch[1]);
  } else {
    const stripped = src
      .replace(/<!doctype[^>]*>/ig, '')
      .replace(/<head\b[^>]*>[\s\S]*?<\/head>/ig, '')
      .replace(/<\/?(?:html|body)\b[^>]*>/ig, '');
    parseInto(bodyEl, stripped);
  }

  return {
    documentElement: htmlEl,
    head: headEl,
    body: bodyEl,
    title: parsedTitle,
    querySelector: (sel) => htmlEl.querySelector?.(sel) || bodyEl.querySelector?.(sel) || headEl.querySelector?.(sel) || null,
    querySelectorAll: (sel) => {
      if (typeof htmlEl.querySelectorAll === 'function') return htmlEl.querySelectorAll(sel);
      const a = headEl.querySelectorAll ? Array.from(headEl.querySelectorAll(sel)) : [];
      const b = bodyEl.querySelectorAll ? Array.from(bodyEl.querySelectorAll(sel)) : [];
      return [...a, ...b];
    },
  };
}

export class SdspaRuntime {
  constructor(options = {}) {
    this.__runtime = true;
    this.options = options;
    this.window = options.window || (typeof window !== 'undefined' ? window : null);
    this.document = options.document || this.window?.document || (typeof document !== 'undefined' ? document : null);
    this.location = options.location || this.window?.location || globalThis.location || null;
    this.history = options.history || this.window?.history || globalThis.history || null;
    this.fetchImpl = options.fetch
      || (typeof this.window?.fetch === 'function' ? this.window.fetch.bind(this.window) : null)
      || (typeof globalThis.fetch === 'function' ? globalThis.fetch.bind(globalThis) : null);

    this.config = options.config
      || this.window?.__RAWGO_SDSPA_CONFIG__
      || this.window?.__RAWNODE_SDSPA_CONFIG__
      || globalThis.__RAWGO_SDSPA_CONFIG__
      || globalThis.__RAWNODE_SDSPA_CONFIG__
      || Object.create(null);

    this.started = false;
    this.delegated = null;
    this.currentUrl = options.initialUrl
      || (this.location ? `${this.location.pathname || '/'}${this.location.search || ''}${this.location.hash || ''}` : '/');

    this.bootVersion = String(
      options.version
      ?? this.config?.version
      ?? this.document?.documentElement?.getAttribute?.('data-sdspa-version')
      ?? this.document?.querySelector?.('meta[name="sdspa-version"]')?.getAttribute?.('content')
      ?? ''
    ).trim();

    this.sessionEpoch = String(
      options.epoch
      ?? this.config?.epoch
      ?? this.document?.querySelector?.('meta[name="sdspa-epoch"]')?.getAttribute?.('content')
      ?? ''
    ).trim();

    this.versionDrifted = false;
    this.navSeq = 0;
    this.activeNavAbort = null;
    this.navigationsCount = 0;
    this.historyIndex = typeof this.history?.state?.sdspaIndex === 'number' ? this.history.state.sdspaIndex : 0;

    this.maxCacheEntries = Number(options.maxCacheEntries || this.config?.maxCacheEntries || MAX_CACHE_ENTRIES);
    this.maxCacheBytes = Number(options.maxCacheBytes || this.config?.maxCacheBytes || MAX_CACHE_BYTES);
    this.defaultCacheTtlMs = Number(options.defaultCacheTtlMs || this.config?.defaultCacheTtlMs || DEFAULT_CACHE_TTL_MS);
    this.maxKeepAliveViews = Number(options.maxKeepAliveViews || MAX_KEEP_ALIVE_VIEWS);

    this.navCache = new Map();
    this.navCacheBytes = 0;
    this.inflightGets = new Map();
    this.keepAliveCache = new Map();

    this.pageAbortController = new AbortController();
    this.pageCleanupFns = [];
    this._listenerAbort = null;
    this._delegateUnsubs = [];
    this.lifecycleHooks = {
      beforeNavigate: new Set(),
      beforeSwap: new Set(),
      afterNavigate: new Set(),
      onError: new Set(),
    };
  }

  async boot() {
    if (this.started) return this;
    this.started = true;

    globalThis.RawGo = globalThis.RawGo || {};
    globalThis.RawGo.sdspa = this;
    globalThis.RawNode = globalThis.RawNode || {};
    globalThis.RawNode.sdspa = this;
    if (this.window && this.window !== globalThis) {
      this.window.RawGo = this.window.RawGo || {};
      this.window.RawGo.sdspa = this;
      this.window.RawNode = this.window.RawNode || {};
      this.window.RawNode.sdspa = this;
    }

    // Automatic delegation to window.RawGoSDSPA when /_sdspa/client.js is already mounted
    const existing = this.window?.RawGoSDSPA;
    if (existing && existing !== this && typeof existing.navigate === 'function') {
      this.delegated = existing;
      if (typeof existing.on === 'function') {
        this._delegateUnsubs.push(
          existing.on('beforeNavigate', (detail) => {
            this._emit('sdspa:page:leaving', {
              from: this.currentUrl,
              to: detail?.url || '',
              options: detail?.options || {},
            });
          }),
          existing.on('afterNavigate', (detail) => {
            if (detail?.url) this.currentUrl = detail.url;
            this.navigationsCount += 1;
            this._emit('sdspa:dom:committed', {
              url: this.currentUrl,
              root: this.document,
              detail,
            });
          }),
        );
      }
      this._emit('sdspa:navigation:ready', {
        url: this.currentUrl,
        runtime: this,
        delegated: true,
      });
      return this;
    }

    if (this.window && !this.window.RawGoSDSPA) {
      this.window.RawGoSDSPA = this;
    }

    if (this._hasInteractiveDOM()) {
      this._bindBrowserListeners();
      this._initHistoryState();
      this.document?.documentElement?.setAttribute?.('data-sdspa-ready', 'true');
    }

    this._emit('sdspa:navigation:ready', {
      url: this.currentUrl,
      runtime: this,
      delegated: false,
    });
    return this;
  }

  _hasInteractiveDOM() {
    return Boolean(
      this.document
      && typeof this.document.querySelector === 'function'
      && typeof this.document.addEventListener === 'function'
    );
  }

  _isHeadlessMockOnly() {
    return Boolean(
      !this.options.fetch
      && !this.window
      && !this.location
      && typeof this.document?.querySelector !== 'function'
    );
  }

  _emit(type, detail, cancelable = false) {
    if (!this.document?.dispatchEvent) return true;
    const ev = createCustomEvent(this.window, type, { detail, cancelable });
    this.document.dispatchEvent(ev);
    return !ev.defaultPrevented;
  }

  _baseHref() {
    if (this.location?.href) return this.location.href;
    const origin = this.location?.origin || 'http://localhost';
    const path = this.currentUrl.startsWith('/') ? this.currentUrl : `/${this.currentUrl}`;
    return `${origin}${path}`;
  }

  _origin() {
    if (this.location?.origin && this.location.origin !== 'null') return this.location.origin;
    try {
      return new URL(this._baseHref()).origin;
    } catch {
      return 'http://localhost';
    }
  }

  _parseSafeHttpUrl(raw, base) {
    if (!raw || typeof raw !== 'string') return null;
    const trimmed = raw.trim();
    if (!trimmed || /^[\u0000-\u001F\u007F]/.test(trimmed)) return null;
    if (trimmed.startsWith('//') || trimmed.startsWith('/\\') || trimmed.startsWith('\\')) return null;
    try {
      const u = new URL(trimmed, base || this._baseHref());
      if (u.protocol !== 'http:' && u.protocol !== 'https:') return null;
      return u;
    } catch {
      return null;
    }
  }

  _parseSameOriginUrl(raw) {
    const u = this._parseSafeHttpUrl(raw, this._baseHref());
    if (!u || u.origin !== this._origin()) return null;
    return u;
  }

  _hardNavigate(rawUrl, replace = false) {
    const u = this._parseSafeHttpUrl(rawUrl, this._baseHref());
    if (!u) {
      this._emit('sdspa:security-blocked', { url: String(rawUrl || '') });
      return false;
    }
    if (replace && typeof this.location?.replace === 'function') {
      this.location.replace(u.href);
      return true;
    }
    if (typeof this.location?.assign === 'function') {
      this.location.assign(u.href);
      return true;
    }
    if (this.location) {
      this.location.href = u.href;
      return true;
    }
    return false;
  }

  getActiveLayout() {
    return (
      this.document?.documentElement?.getAttribute?.('data-sdspa-layout')
      || this.document?.documentElement?.getAttribute?.('data-raw-spa-layout')
      || this.document?.body?.getAttribute?.('data-sdspa-layout')
      || this.document?.body?.getAttribute?.('data-raw-spa-layout')
      || this.config?.layout
      || this.config?.defaultLayout
      || ''
    );
  }

  discoverOutlets() {
    const seen = new Set();
    const names = [];
    if (typeof this.document?.querySelectorAll === 'function') {
      const els = this.document.querySelectorAll('[data-sdspa-outlet],[data-raw-spa-outlet]');
      for (const el of Array.from(els || [])) {
        const name = (el.getAttribute('data-sdspa-outlet') || el.getAttribute('data-raw-spa-outlet') || 'main').trim() || 'main';
        if (!seen.has(name)) {
          seen.add(name);
          names.push(name);
        }
      }
    }
    if (names.length === 0 && Array.isArray(this.config?.outlets)) {
      for (const n of this.config.outlets) {
        const clean = String(n || '').trim();
        if (clean && !seen.has(clean)) {
          seen.add(clean);
          names.push(clean);
        }
      }
    }
    return names;
  }

  buildCacheKey(urlObj) {
    const u = urlObj instanceof URL ? urlObj : this._parseSameOriginUrl(String(urlObj || ''));
    if (!u) return '';
    return `${this.sessionEpoch || 'unknown'}|${this.getActiveLayout() || 'default'}|${u.pathname}${u.search}`;
  }

  _evictCacheEntry(key) {
    const existing = this.navCache.get(key);
    if (existing) {
      this.navCacheBytes = Math.max(0, this.navCacheBytes - (existing.bytes || 0));
      this.navCache.delete(key);
    }
  }

  _storeNavigationCache(key, entry) {
    if (!key || !entry) return;
    this._evictCacheEntry(key);
    if (entry.bytes > this.maxCacheBytes) return;
    while (
      this.navCache.size >= this.maxCacheEntries
      || (this.navCacheBytes + entry.bytes > this.maxCacheBytes && this.navCache.size > 0)
    ) {
      const oldestKey = this.navCache.keys().next().value;
      if (!oldestKey) break;
      this._evictCacheEntry(oldestKey);
    }
    this.navCache.set(key, entry);
    this.navCacheBytes += entry.bytes;
  }

  _getCachedNavigation(key) {
    const entry = this.navCache.get(key);
    if (!entry) return null;
    if (Date.now() > entry.expiresAt) {
      this._evictCacheEntry(key);
      return null;
    }
    this.navCache.delete(key);
    this.navCache.set(key, entry);
    return entry;
  }

  _isResponseCacheable(resp) {
    if (!resp || resp.status !== 200) return false;
    const spaCache = String(resp.headers?.get?.('X-RawGo-SPA-Cache') || '').toLowerCase();
    if (spaCache.includes('no-store')) return false;
    const cc = String(resp.headers?.get?.('Cache-Control') || '').toLowerCase();
    if (cc.includes('no-store') || cc.includes('no-cache')) return false;
    return true;
  }

  _parseCacheTTL(resp) {
    const cc = String(resp.headers?.get?.('Cache-Control') || '');
    const m = cc.match(/max-age=(\d+)/i);
    if (m) {
      const sec = parseInt(m[1], 10);
      if (sec <= 0) return 0;
      return Math.min(sec * 1000, 120000);
    }
    return this.defaultCacheTtlMs;
  }

  _isPermanentElement(el) {
    return Boolean(
      el?.nodeType === 1 && (
        el.hasAttribute?.('data-sdspa-permanent')
        || el.hasAttribute?.('data-rn-permanent')
        || el.hasAttribute?.('raw:permanent')
        || el.hasAttribute?.('wire:permanent')
        || el.hasAttribute?.('data-sdspa-preserve')
        || el.hasAttribute?.('data-live-ignore')
      )
    );
  }

  _teardownReplacedSubtree(rootEl) {
    if (!rootEl || this._isPermanentElement(rootEl)) return;
    const permPlaceholders = [];
    if (typeof rootEl.querySelectorAll === 'function' && typeof this.document?.createComment === 'function') {
      const perms = Array.from(rootEl.querySelectorAll(PERMANENT_SELECTOR));
      for (const permEl of perms) {
        if (permEl.parentNode && !permEl.parentNode.closest?.(PERMANENT_SELECTOR)) {
          const marker = this.document.createComment('sdspa-perm-guard');
          permEl.parentNode.replaceChild(marker, permEl);
          permPlaceholders.push({ marker, permEl });
        }
      }
    } else if (typeof rootEl.querySelectorAll === 'function') {
      const perms = Array.from(rootEl.querySelectorAll(PERMANENT_SELECTOR));
      for (const permEl of perms) {
        if (permEl.parentNode && typeof permEl.parentNode.replaceChild === 'function' && typeof this.document?.createElement === 'function') {
          const marker = this.document.createElement('template');
          marker.setAttribute('data-sdspa-perm-placeholder', '1');
          permEl.parentNode.replaceChild(marker, permEl);
          permPlaceholders.push({ marker, permEl });
        }
      }
    }

    const liveApi = this.window?.RawGoLive || globalThis.RawGoLive;
    const uviewApi = this.window?.RawGoUniversalView || globalThis.RawGoUniversalView;
    try { liveApi?.unmountSubtree?.(rootEl); } catch {}
    try { uviewApi?.disposeSubtree?.(rootEl); } catch {}

    for (let i = permPlaceholders.length - 1; i >= 0; i--) {
      const { marker, permEl } = permPlaceholders[i];
      if (marker.parentNode) {
        marker.parentNode.replaceChild(permEl, marker);
      }
    }
  }

  clearCache() {
    if (this.delegated) {
      this.delegated.clearCache?.();
      return;
    }
    this.navCache.clear();
    this.navCacheBytes = 0;
    this.inflightGets.clear();
    for (const [, viewEl] of this.keepAliveCache.entries()) {
      this._teardownReplacedSubtree(viewEl);
      try { viewEl?.remove?.(); } catch {}
    }
    this.keepAliveCache.clear();
  }

  onCleanup(fn) {
    if (this.delegated && typeof this.delegated.onCleanup === 'function') {
      return this.delegated.onCleanup(fn);
    }
    if (typeof fn === 'function') {
      this.pageCleanupFns.push(fn);
    }
    return () => {
      const idx = this.pageCleanupFns.indexOf(fn);
      if (idx >= 0) this.pageCleanupFns.splice(idx, 1);
    };
  }

  pageSignal() {
    if (this.delegated && typeof this.delegated.pageSignal === 'function') {
      return this.delegated.pageSignal();
    }
    return this.pageAbortController.signal;
  }

  on(hookName, fn) {
    if (this.delegated && typeof this.delegated.on === 'function') {
      return this.delegated.on(hookName, fn);
    }
    const set = this.lifecycleHooks[hookName];
    if (!set || typeof fn !== 'function') return () => {};
    set.add(fn);
    return () => set.delete(fn);
  }

  _runPageCleanups() {
    try { this.pageAbortController.abort(); } catch {}
    this.pageAbortController = new AbortController();
    const fns = this.pageCleanupFns.splice(0, this.pageCleanupFns.length);
    for (let i = fns.length - 1; i >= 0; i--) {
      try { fns[i](); } catch {}
    }
  }

  _inspectSessionEpoch(resp) {
    if (!resp) return;
    if (resp.status === 401 || resp.status === 403) {
      if (resp.status === 401 && resp.headers?.get?.('X-RawGo-SPA-Epoch') == null) {
        this.sessionEpoch = '';
      }
      this.clearCache();
    }
    const rawEpoch = resp.headers?.get?.('X-RawGo-SPA-Epoch');
    if (rawEpoch !== null && rawEpoch !== undefined) {
      const nextEpoch = String(rawEpoch).trim();
      if (nextEpoch !== this.sessionEpoch) {
        this.sessionEpoch = nextEpoch;
        this.clearCache();
      }
    }
  }

  _buildRequestHeaders(options = {}, isPrefetch = false, seq = 0) {
    const hdrs = Object.assign({
      'X-RawGo-SPA': '1',
      'Accept': 'text/html, application/xhtml+xml',
    }, options.headers || {});

    const layout = this.getActiveLayout();
    if (layout) hdrs['X-RawGo-SPA-Layout'] = layout;
    if (this.bootVersion) hdrs['X-RawGo-SPA-Version'] = this.bootVersion;

    const requestedOutlets = Array.isArray(options.outlets) && options.outlets.length > 0
      ? options.outlets
      : (options.outlet ? [String(options.outlet)] : this.discoverOutlets());
    if (requestedOutlets.length > 0) {
      hdrs['X-RawGo-SPA-Outlets'] = requestedOutlets.join(',');
    }

    if (seq > 0) {
      hdrs['X-RawGo-SPA-Seq'] = String(seq);
    }
    if (isPrefetch) {
      hdrs['X-RawGo-Prefetch'] = '1';
    }
    if (options.isForm) {
      hdrs['X-RawGo-SPA-Form'] = '1';
    }

    const method = String(options.method || 'GET').toUpperCase();
    if (method !== 'GET' && method !== 'HEAD' && !hdrs['X-CSRF-Token']) {
      const csrf = this.document?.querySelector?.('meta[name="csrf-token"]')?.getAttribute?.('content');
      if (csrf) hdrs['X-CSRF-Token'] = csrf;
    }
    return hdrs;
  }

  _parseHTML(htmlString) {
    if (typeof this.options.parseHTML === 'function') {
      return this.options.parseHTML(htmlString, this.document);
    }
    const ParserCtor = this.window?.DOMParser || globalThis.DOMParser;
    if (typeof ParserCtor === 'function') {
      const parser = new ParserCtor();
      return parser.parseFromString(String(htmlString || ''), 'text/html');
    }
    if (this.document && typeof this.document.createElement === 'function') {
      return parseFallbackHTMLDocument(this.document, htmlString);
    }
    return null;
  }

  _importNode(node, deep = true) {
    if (!node) return null;
    if (typeof this.document?.importNode === 'function') {
      try { return this.document.importNode(node, deep); } catch {}
    }
    if (typeof node.cloneNode === 'function') {
      return node.cloneNode(deep);
    }
    return node;
  }

  _findOutletElement(root, name) {
    if (!root || typeof root.querySelectorAll !== 'function') return null;
    const candidates = root.querySelectorAll('[data-sdspa-outlet],[data-raw-spa-outlet]');
    for (const el of Array.from(candidates || [])) {
      const n = (el.getAttribute('data-sdspa-outlet') || el.getAttribute('data-raw-spa-outlet') || 'main').trim() || 'main';
      if (n === name) return el;
    }
    return null;
  }

  _stashKeepAliveViews(outletEl) {
    if (!outletEl || typeof outletEl.querySelectorAll !== 'function') return;
    for (const viewEl of Array.from(outletEl.querySelectorAll('[data-sdspa-keep-alive]') || [])) {
      const key = viewEl.getAttribute('data-sdspa-keep-alive');
      if (!key) continue;
      viewEl.classList?.add?.('sdspa-keep-alive-inactive');
      viewEl.setAttribute?.('aria-hidden', 'true');
      viewEl.setAttribute?.('inert', '');
      viewEl.remove?.();
      this.keepAliveCache.delete(key);
      while (this.keepAliveCache.size >= this.maxKeepAliveViews) {
        const oldestKey = this.keepAliveCache.keys().next().value;
        if (!oldestKey) break;
        const evicted = this.keepAliveCache.get(oldestKey);
        this.keepAliveCache.delete(oldestKey);
        this._teardownReplacedSubtree(evicted);
        try { evicted?.remove?.(); } catch {}
      }
      this.keepAliveCache.set(key, viewEl);
    }
  }

  _restoreKeepAliveViews(outletEl) {
    if (!outletEl || this.keepAliveCache.size === 0 || typeof outletEl.querySelectorAll !== 'function') return;
    for (const placeholder of Array.from(outletEl.querySelectorAll('[data-sdspa-keep-alive]') || [])) {
      const key = placeholder.getAttribute('data-sdspa-keep-alive');
      if (key && this.keepAliveCache.has(key)) {
        const cachedEl = this.keepAliveCache.get(key);
        this.keepAliveCache.delete(key);
        this.keepAliveCache.set(key, cachedEl);
        cachedEl.classList?.remove?.('sdspa-keep-alive-inactive');
        cachedEl.removeAttribute?.('aria-hidden');
        cachedEl.removeAttribute?.('inert');
        placeholder.replaceWith?.(cachedEl);
      }
    }
  }

  _replaceOutletContent(targetEl, sourceEl, swapMode = 'innerHTML') {
    if (!targetEl || !sourceEl) return;
    if (swapMode === 'none') return;
    if (swapMode === 'delete') {
      targetEl.remove?.();
      return;
    }
    if (swapMode === 'outerHTML') {
      const imported = this._importNode(sourceEl, true);
      targetEl.replaceWith?.(imported);
      return;
    }

    // Preserve permanent direct/nested nodes inside targetEl if sourceEl carries matching permanent placeholders
    const sourceChildren = Array.from(sourceEl.childNodes || []).map((ch) => this._importNode(ch, true));
    if (swapMode === 'append') {
      for (const ch of sourceChildren) targetEl.appendChild(ch);
      return;
    }
    if (swapMode === 'prepend') {
      for (let i = sourceChildren.length - 1; i >= 0; i--) {
        if (targetEl.firstChild && typeof targetEl.insertBefore === 'function') {
          targetEl.insertBefore(sourceChildren[i], targetEl.firstChild);
        } else {
          targetEl.appendChild(sourceChildren[i]);
        }
      }
      return;
    }

    if (typeof targetEl.replaceChildren === 'function') {
      targetEl.replaceChildren(...sourceChildren);
    } else {
      while (targetEl.firstChild) {
        targetEl.removeChild(targetEl.firstChild);
      }
      for (const ch of sourceChildren) {
        targetEl.appendChild(ch);
      }
    }
  }

  _syncHeadMetadata(incomingDoc, headerTitle) {
    if (!incomingDoc || !this.document) return;
    const incomingLayout =
      incomingDoc.documentElement?.getAttribute?.('data-sdspa-layout')
      || incomingDoc.documentElement?.getAttribute?.('data-raw-spa-layout')
      || incomingDoc.body?.getAttribute?.('data-sdspa-layout');
    if (incomingLayout && this.document.documentElement?.setAttribute) {
      this.document.documentElement.setAttribute('data-sdspa-layout', incomingLayout);
    }
    for (const attr of ['data-theme', 'data-color-scheme', 'class']) {
      const nextVal = incomingDoc.documentElement?.getAttribute?.(attr);
      if (nextVal !== null && nextVal !== undefined && this.document.documentElement?.setAttribute) {
        this.document.documentElement.setAttribute(attr, nextVal);
      }
    }

    const nextTitle = incomingDoc.title || headerTitle || this.document.title || '';
    if (nextTitle) {
      this.document.title = nextTitle;
    }

    if (incomingDoc.head && this.document.head && typeof incomingDoc.head.querySelectorAll === 'function') {
      // Sync theme stylesheet links (zero-FOUC swap on route-pinned or active theme transitions)
      const incomingThemeLinks = Array.from(
        incomingDoc.head.querySelectorAll('link[rel="stylesheet"][data-raw-theme-css], link[rel="stylesheet"][href*="theme.css"]') || []
      );
      if (incomingThemeLinks.length > 0 && typeof this.document.createElement === 'function') {
        const curThemeLinks = Array.from(
          this.document.head.querySelectorAll('link[rel="stylesheet"][data-raw-theme-css], link[rel="stylesheet"][href*="theme.css"]') || []
        );
        for (const incLink of incomingThemeLinks) {
          const nextHref = incLink.getAttribute('href');
          if (!nextHref) continue;
          const exactMatch = curThemeLinks.find((l) => l.getAttribute('href') === nextHref);
          if (!exactMatch) {
            const replacement = curThemeLinks[0];
            if (replacement) {
              replacement.setAttribute('href', nextHref);
            } else {
              const created = this.document.createElement('link');
              created.setAttribute('rel', 'stylesheet');
              created.setAttribute('href', nextHref);
              created.setAttribute('data-raw-theme-css', '1');
              this.document.head.appendChild(created);
            }
          }
        }
      }
      const metas = Array.from(incomingDoc.head.querySelectorAll('meta[name],meta[property]') || []);
      for (const incMeta of metas) {
        const name = incMeta.getAttribute('name');
        const prop = incMeta.getAttribute('property');
        const content = incMeta.getAttribute('content') ?? '';
        if (name === 'sdspa-epoch') {
          const trimmed = content.trim();
          if (trimmed !== this.sessionEpoch) {
            this.sessionEpoch = trimmed;
            this.clearCache();
          }
        }
        const isManaged =
          incMeta.hasAttribute?.('data-sdspa-head')
          || (name && /^(description|robots|csrf-token|sdspa-.*|twitter:.*)$/i.test(name))
          || (prop && /^og:/i.test(prop));
        if (!isManaged) continue;

        let existing = null;
        if (name && typeof this.document.head.querySelectorAll === 'function') {
          for (const m of Array.from(this.document.head.querySelectorAll('meta[name]') || [])) {
            if (m.getAttribute('name') === name) { existing = m; break; }
          }
        }
        if (!existing && typeof this.document.createElement === 'function') {
          existing = this.document.createElement('meta');
          if (name) existing.setAttribute('name', name);
          if (prop) existing.setAttribute('property', prop);
          this.document.head.appendChild(existing);
        }
        existing?.setAttribute?.('content', content);
      }
    }
  }

  _ensureAnnouncer() {
    if (!this.document) return null;
    let region = this.document.getElementById?.('rawgo-sdspa-announcer')
      || this.document.querySelector?.('#rawgo-sdspa-announcer');
    if (!region && this.document.body && typeof this.document.createElement === 'function') {
      region = this.document.createElement('div');
      region.id = 'rawgo-sdspa-announcer';
      region.className = 'sdspa-sr-only';
      region.setAttribute('aria-live', 'polite');
      region.setAttribute('aria-atomic', 'true');
      region.setAttribute('data-sdspa-permanent', 'rawgo-sdspa-announcer');
      this.document.body.appendChild(region);
    }
    return region;
  }

  _announce(text, politeness = 'polite') {
    if (!text) return;
    const region = this._ensureAnnouncer();
    if (!region) return;
    region.setAttribute?.('aria-live', politeness);
    region.textContent = '';
    region.textContent = text;
  }

  _applyOOBUpdates(container) {
    if (!container || typeof container.querySelectorAll !== 'function') return;
    for (const oob of Array.from(container.querySelectorAll('[data-sdspa-oob]') || [])) {
      const targetSpec = (oob.getAttribute('data-sdspa-oob') || '').trim();
      const mode = (oob.getAttribute('data-sdspa-swap') || 'innerHTML').trim();
      oob.remove?.();
      if (!targetSpec) continue;
      let targetEl = null;
      if (targetSpec.startsWith('#') || targetSpec.startsWith('[') || targetSpec.startsWith('.')) {
        try { targetEl = this.document.querySelector(targetSpec); } catch {}
      } else {
        targetEl = this._findOutletElement(this.document, targetSpec) || this.document.getElementById?.(targetSpec);
      }
      if (!targetEl) continue;
      if (mode !== 'append' && mode !== 'prepend' && mode !== 'none') {
        this._teardownReplacedSubtree(targetEl);
      }
      const source = oob.tagName === 'TEMPLATE' && oob.content ? oob.content : oob;
      this._replaceOutletContent(targetEl, source, mode);
    }
  }

  async _commitNavigation(seq, rawHtml, meta, options = {}) {
    if (seq !== this.navSeq) return false;

    const incomingDoc = this._parseHTML(rawHtml);
    if (!incomingDoc || (!incomingDoc.body && !incomingDoc.documentElement)) {
      return this._hardNavigate(meta.fallbackHref, Boolean(options.replace));
    }

    for (const fn of this.lifecycleHooks.beforeSwap) {
      try { fn({ url: meta.finalUrl, status: meta.status, incomingDoc }); } catch {}
    }
    if (!this._emit('sdspa:before-swap', { url: meta.finalUrl, status: meta.status, incomingDoc }, true)) {
      return false;
    }

    const savedPerm = new Map();
    if (typeof this.document?.querySelectorAll === 'function') {
      for (const el of Array.from(this.document.querySelectorAll(PERMANENT_SELECTOR) || [])) {
        const key =
          el.getAttribute('data-sdspa-permanent')
          || el.getAttribute('data-rn-permanent')
          || el.getAttribute('raw:permanent')
          || el.getAttribute('wire:permanent')
          || el.id;
        if (key) savedPerm.set(key, el);
      }
    }

    const isTargetedOnly = Boolean(
      meta.retarget
      || (Array.isArray(options.outlets) && options.outlets.length > 0 && options.history === 'none')
    );
    if (!isTargetedOnly) {
      this._runPageCleanups();
    }

    const priorLayout = this.getActiveLayout();
    const nextLayout = String(
      meta.layout
      || incomingDoc.documentElement?.getAttribute?.('data-sdspa-layout')
      || incomingDoc.documentElement?.getAttribute?.('data-raw-spa-layout')
      || incomingDoc.body?.getAttribute?.('data-sdspa-layout')
      || ''
    ).trim();
    const layoutChanged = Boolean(priorLayout && nextLayout && priorLayout !== nextLayout);

    this._syncHeadMetadata(incomingDoc, meta.title);
    if (nextLayout && this.document?.documentElement?.setAttribute) {
      this.document.documentElement.setAttribute('data-sdspa-layout', nextLayout);
    }
    this._applyOOBUpdates(incomingDoc.body || incomingDoc);

    let primaryScope = null;

    if (layoutChanged && incomingDoc.body && this.document?.body) {
      this._stashKeepAliveViews(this.document.body);
      this._teardownReplacedSubtree(this.document.body);
      this._replaceOutletContent(this.document.body, incomingDoc.body, 'innerHTML');
      for (const attr of ['class', 'data-theme', 'data-sdspa-layout']) {
        const bv = incomingDoc.body.getAttribute?.(attr);
        if (bv !== null && bv !== undefined) this.document.body.setAttribute?.(attr, bv);
      }
      this._restoreKeepAliveViews(this.document.body);
      primaryScope = this.document.body;
    } else if (meta.retarget) {
      let targetEl = null;
      if (meta.retarget.startsWith('#') || meta.retarget.startsWith('[') || meta.retarget.startsWith('.')) {
        try { targetEl = this.document.querySelector(meta.retarget); } catch {}
      } else {
        targetEl = this._findOutletElement(this.document, meta.retarget) || this.document.getElementById?.(meta.retarget);
      }
      if (targetEl) {
        const swapMode = meta.reswap || options.swap || 'innerHTML';
        if (swapMode !== 'append' && swapMode !== 'prepend' && swapMode !== 'none') {
          this._teardownReplacedSubtree(targetEl);
        }
        const incTarget = this._findOutletElement(incomingDoc, meta.retarget) || incomingDoc.body;
        this._replaceOutletContent(targetEl, incTarget, swapMode);
        primaryScope = targetEl;
      }
    } else {
      const incomingOutlets = Array.from(
        incomingDoc.querySelectorAll?.('[data-sdspa-outlet],[data-raw-spa-outlet]') || []
      );
      let swappedAny = false;
      const filterList = Array.isArray(options.outlets) && options.outlets.length > 0
        ? options.outlets
        : (options.outlet ? [String(options.outlet)] : null);
      const filterSet = filterList ? new Set(filterList) : null;

      for (const incOutlet of incomingOutlets) {
        const name = (incOutlet.getAttribute('data-sdspa-outlet') || incOutlet.getAttribute('data-raw-spa-outlet') || 'main').trim() || 'main';
        if (filterSet && !filterSet.has(name)) continue;
        const curOutlet = this._findOutletElement(this.document, name);
        if (!curOutlet) continue;

        this._stashKeepAliveViews(curOutlet);
        const swapMode = meta.reswap || options.swap || 'innerHTML';
        if (swapMode !== 'append' && swapMode !== 'prepend' && swapMode !== 'none') {
          this._teardownReplacedSubtree(curOutlet);
        }
        this._replaceOutletContent(curOutlet, incOutlet, swapMode);
        this._restoreKeepAliveViews(curOutlet);
        if (!primaryScope || name === 'main') primaryScope = curOutlet;
        swappedAny = true;
      }

      if (!swappedAny && incomingDoc.body && this.document?.body) {
        this._stashKeepAliveViews(this.document.body);
        this._teardownReplacedSubtree(this.document.body);
        this._replaceOutletContent(this.document.body, incomingDoc.body, 'innerHTML');
        this._restoreKeepAliveViews(this.document.body);
        primaryScope = this.document.body;
      }
    }

    // Restore permanent nodes if an outlet replacement swapped out a permanent descendant
    if (savedPerm.size > 0 && typeof this.document?.querySelectorAll === 'function') {
      for (const [key, origNode] of savedPerm.entries()) {
        const stillMounted = typeof this.document.contains === 'function'
          ? this.document.contains(origNode)
          : Boolean(origNode.parentNode);
        if (!stillMounted) {
          for (const cand of Array.from(this.document.querySelectorAll(PERMANENT_SELECTOR) || [])) {
            const ck =
              cand.getAttribute('data-sdspa-permanent')
              || cand.getAttribute('data-rn-permanent')
              || cand.getAttribute('raw:permanent')
              || cand.getAttribute('wire:permanent')
              || cand.id;
            if (ck === key && cand !== origNode) {
              cand.replaceWith?.(origNode);
              break;
            }
          }
        }
      }
    }

    if (seq !== this.navSeq) return false;

    // History management (422 validation errors never pollute browser history!)
    const historyMode = meta.historyMode
      || (meta.status >= 400 ? 'none' : (options.history || (options.replace ? 'replace' : 'push')));
    const historyUrl = meta.historyUrl || meta.finalUrl;
    const parsedFinal = this._parseSameOriginUrl(historyUrl);

    if (meta.status < 400) {
      this.currentUrl = historyUrl;
    }

    if (historyMode !== 'none' && meta.status < 400 && this.history) {
      const stateObj = {
        sdspa: true,
        rawSpa: true,
        sdspaIndex: historyMode === 'replace' ? this.historyIndex : (this.historyIndex += 1),
        url: historyUrl,
        scroll: { x: 0, y: 0 },
      };
      if (historyMode === 'replace' && typeof this.history.replaceState === 'function') {
        this.history.replaceState(stateObj, '', historyUrl);
      } else if (typeof this.history.pushState === 'function') {
        this.history.pushState(stateObj, '', historyUrl);
      }
    }

    // Accessible focus routing & polite/assertive live announcer updates
    const focusRoot = primaryScope || this._findOutletElement(this.document, 'main') || this.document?.body;
    if (meta.status === 422) {
      const errTarget = focusRoot?.querySelector?.(
        '[data-sdspa-error-summary],[aria-invalid="true"],input:invalid,select:invalid,textarea:invalid'
      );
      if (errTarget && typeof errTarget.focus === 'function') {
        const tag = String(errTarget.tagName || '').toUpperCase();
        if (!['INPUT', 'SELECT', 'TEXTAREA', 'BUTTON', 'A'].includes(tag) && !errTarget.hasAttribute?.('tabindex')) {
          errTarget.setAttribute?.('tabindex', '-1');
        }
        errTarget.focus();
      }
      this._announce(meta.announce || 'Validation failed. Please review the highlighted form fields.', 'assertive');
    } else if (options.focus !== false) {
      const heading = focusRoot?.querySelector?.('[data-sdspa-autofocus],[data-raw-autofocus],h1');
      if (heading && typeof heading.focus === 'function') {
        if (!heading.hasAttribute?.('tabindex')) {
          heading.setAttribute?.('tabindex', '-1');
        }
        heading.focus({ preventScroll: true });
      }
      const spoken = meta.announce
        || (this.document?.title ? `Navigated to ${this.document.title}` : (heading?.textContent ? `Navigated to ${heading.textContent.trim()}` : ''));
      if (spoken) {
        this._announce(spoken, 'polite');
      }
    }

    // Scroll coordinate restoration & #hash target scrolling
    const scrollToFn = typeof this.window?.scrollTo === 'function'
      ? this.window.scrollTo.bind(this.window)
      : null;
    const scrollMode = meta.scrollMode || options.scroll || (options.preserveScroll ? 'preserve' : 'auto');
    if (options.restoreScroll && typeof options.restoreScroll.y === 'number') {
      scrollToFn?.(options.restoreScroll.x || 0, options.restoreScroll.y);
    } else if (scrollMode !== 'preserve' && meta.status < 400) {
      if (parsedFinal?.hash) {
        const targetId = decodeURIComponent(parsedFinal.hash.slice(1));
        const hashEl = this.document?.getElementById?.(targetId)
          || this.document?.querySelector?.(`#${targetId}`);
        if (hashEl && typeof hashEl.scrollIntoView === 'function') {
          hashEl.scrollIntoView();
        } else {
          scrollToFn?.(0, 0);
        }
      } else {
        scrollToFn?.(0, 0);
      }
    }

    const liveApi = this.window?.RawGoLive || globalThis.RawGoLive;
    try { liveApi?.scan?.(); } catch {}

    this.navigationsCount += 1;
    this.document?.documentElement?.setAttribute?.('data-sdspa-navigations', String(this.navigationsCount));
    this.document?.documentElement?.setAttribute?.('data-sdspa-url', this.currentUrl);

    const detail = {
      url: this.currentUrl,
      title: this.document?.title || '',
      status: meta.status,
      cached: Boolean(meta.fromCache),
      partial: Boolean(meta.partial),
      seq,
      navigations: this.navigationsCount,
    };
    this.lastNavigation = detail;

    for (const fn of this.lifecycleHooks.afterNavigate) {
      try { fn(detail); } catch {}
    }
    this._emit('sdspa:dom:committed', { url: this.currentUrl, root: this.document, options, detail });
    this._emit('sdspa:navigated', detail);
    return true;
  }

  async prefetch(rawUrl) {
    if (this.delegated && typeof this.delegated.prefetch === 'function') {
      return await this.delegated.prefetch(rawUrl);
    }
    if (this.versionDrifted || !this.fetchImpl) return null;
    const u = this._parseSameOriginUrl(rawUrl);
    if (!u || MUTATING_PATH_RE.test(u.pathname)) return null;

    const key = this.buildCacheKey(u);
    const hit = this._getCachedNavigation(key);
    if (hit) return hit;
    if (this.inflightGets.has(key)) return await this.inflightGets.get(key);

    const reqEpoch = this.sessionEpoch;
    const p = this.fetchImpl(u.href, {
      method: 'GET',
      headers: this._buildRequestHeaders({}, true, 0),
      credentials: 'same-origin',
    }).then(async (resp) => {
      this.inflightGets.delete(key);
      this._inspectSessionEpoch(resp);
      const serverVer = resp.headers?.get?.('X-RawGo-SPA-Version') || '';
      if (resp.headers?.get?.('X-RawGo-SPA-Reload') || (this.bootVersion && serverVer && serverVer !== this.bootVersion)) {
        this.versionDrifted = true;
        this.clearCache();
        return null;
      }
      if (!this._isResponseCacheable(resp)) return null;
      const ct = String(resp.headers?.get?.('Content-Type') || '').toLowerCase();
      if (!ct.includes('text/html') && !ct.includes('application/xhtml+xml')) return null;
      const ttl = this._parseCacheTTL(resp);
      if (ttl <= 0) return null;
      const html = await resp.text();
      const hdrUrl = resp.headers?.get?.('X-RawGo-SPA-URL');
      const resolved = this._parseSameOriginUrl(hdrUrl || resp.url || u.href) || u;
      const entry = {
        html,
        finalUrl: `${resolved.pathname}${resolved.search}`,
        title: resp.headers?.get?.('X-RawGo-SPA-Title') || '',
        status: resp.status,
        partial: resp.headers?.get?.('X-RawGo-SPA-Partial') === '1',
        bytes: html.length * 2,
        expiresAt: Date.now() + ttl,
      };
      const storeKey = reqEpoch !== this.sessionEpoch ? this.buildCacheKey(resolved) : key;
      this._storeNavigationCache(storeKey, entry);
      return entry;
    }).catch(() => {
      this.inflightGets.delete(key);
      return null;
    });

    this.inflightGets.set(key, p);
    return await p;
  }

  async navigate(url, options = {}) {
    const nextUrl = String(url || '').trim();
    if (!nextUrl) return false;

    if (this.delegated) {
      const res = await this.delegated.navigate(nextUrl, options);
      return Boolean(res);
    }

    // Minimal headless mock-document mode (e.g. isomorphic_sdspa_bridge_test.go without fetch/window/DOM)
    if (this._isHeadlessMockOnly()) {
      this._emit('sdspa:page:leaving', { from: this.currentUrl, to: nextUrl, options });
      this._runPageCleanups();
      this.currentUrl = nextUrl;
      this.navigationsCount += 1;
      this._emit('sdspa:dom:committed', { url: nextUrl, root: this.document, options });
      return true;
    }

    const safeUrl = this._parseSafeHttpUrl(nextUrl, this._baseHref());
    if (!safeUrl) {
      this._emit('sdspa:security-blocked', { url: nextUrl });
      return false;
    }
    if (safeUrl.origin !== this._origin() || this.versionDrifted) {
      this._hardNavigate(safeUrl.href, Boolean(options.replace));
      return false;
    }

    const method = String(options.method || 'GET').toUpperCase();
    for (const fn of this.lifecycleHooks.beforeNavigate) {
      try {
        if (fn({ url: safeUrl.href, method, options }) === false) return false;
      } catch {}
    }
    if (!this._emit('sdspa:page:leaving', { from: this.currentUrl, to: safeUrl.pathname + safeUrl.search + safeUrl.hash, options }, true)) {
      return false;
    }

    // Cancel any superseded in-flight navigation via monotonic navSeq + AbortController
    if (this.activeNavAbort) {
      try { this.activeNavAbort.abort(); } catch {}
    }
    const seq = ++this.navSeq;
    const controller = new AbortController();
    this.activeNavAbort = controller;

    // Persist scroll coordinates of current page before navigating away
    if (options.history !== 'none' && this.history && typeof this.history.replaceState === 'function') {
      try {
        this.history.replaceState(
          Object.assign({}, this.history.state || {}, {
            sdspa: true,
            rawSpa: true,
            sdspaIndex: this.historyIndex,
            url: this.currentUrl,
            scroll: {
              x: Number(this.window?.scrollX || 0),
              y: Number(this.window?.scrollY || 0),
            },
          }),
          '',
        );
      } catch {}
    }

    if (method !== 'GET' && method !== 'HEAD') {
      this.clearCache();
    } else if (MUTATING_PATH_RE.test(safeUrl.pathname)) {
      this.clearCache();
    }

    try {
      const hasOutletSubset = Boolean(options.outlet || (Array.isArray(options.outlets) && options.outlets.length > 0));
      const cacheKey = this.buildCacheKey(safeUrl);
      if (method === 'GET' && !options.bypassCache && !hasOutletSubset && !MUTATING_PATH_RE.test(safeUrl.pathname)) {
        let cached = this._getCachedNavigation(cacheKey);
        if (!cached && this.inflightGets.has(cacheKey)) {
          cached = await this.inflightGets.get(cacheKey);
        }
        if (seq !== this.navSeq) return false;
        if (cached && cached.html) {
          return await this._commitNavigation(seq, cached.html, {
            finalUrl: `${cached.finalUrl}${safeUrl.hash || ''}`,
            fallbackHref: safeUrl.href,
            title: cached.title,
            status: cached.status || 200,
            partial: cached.partial,
            fromCache: true,
          }, options);
        }
      }

      if (typeof this.fetchImpl !== 'function') {
        this._hardNavigate(safeUrl.href, Boolean(options.replace));
        return false;
      }

      const headers = this._buildRequestHeaders({ ...options, method }, false, seq);
      const resp = await this.fetchImpl(safeUrl.href, {
        method,
        headers,
        body: options.body || null,
        credentials: 'same-origin',
        redirect: 'follow',
        signal: controller.signal,
      });

      if (seq !== this.navSeq || controller.signal.aborted) {
        return false;
      }

      this._inspectSessionEpoch(resp);

      const serverVer = String(resp.headers?.get?.('X-RawGo-SPA-Version') || '').trim();
      if (!this.bootVersion && serverVer) {
        this.bootVersion = serverVer;
      }

      const explicitLoc = resp.headers?.get?.('X-RawGo-SPA-Location');
      const forceReload = resp.headers?.get?.('X-RawGo-SPA-Reload');
      if (explicitLoc) {
        const locUrl = this._parseSafeHttpUrl(explicitLoc, this._baseHref());
        if (!locUrl) return false;
        if (forceReload || locUrl.origin !== this._origin()) {
          this._hardNavigate(locUrl.href, Boolean(options.replace));
          return false;
        }
        return await this.navigate(locUrl.href, { replace: Boolean(options.replace), bypassCache: true });
      }

      if (forceReload || (this.bootVersion && serverVer && serverVer !== this.bootVersion)) {
        this.versionDrifted = true;
        this.clearCache();
        this._hardNavigate(resp.url || safeUrl.href, Boolean(options.replace));
        return false;
      }

      if (resp.redirected && resp.url) {
        const redir = this._parseSafeHttpUrl(resp.url, this._baseHref());
        if (redir && redir.origin !== this._origin()) {
          this._hardNavigate(redir.href, false);
          return false;
        }
      }

      const ct = String(resp.headers?.get?.('Content-Type') || 'text/html').toLowerCase();
      if (!ct.includes('text/html') && !ct.includes('application/xhtml+xml')) {
        if (method === 'GET') {
          this._hardNavigate(resp.url || safeUrl.href, Boolean(options.replace));
        }
        return false;
      }

      const html = await resp.text();
      if (seq !== this.navSeq || controller.signal.aborted) {
        return false;
      }

      const hdrUrl = resp.headers?.get?.('X-RawGo-SPA-URL');
      const resolved = this._parseSameOriginUrl(hdrUrl || resp.url || safeUrl.href) || safeUrl;
      const finalUrl = `${resolved.pathname}${resolved.search}${safeUrl.hash || ''}`;
      const title = resp.headers?.get?.('X-RawGo-SPA-Title') || '';
      const layoutHdr = String(resp.headers?.get?.('X-RawGo-SPA-Layout') || '').trim();
      const partial = resp.headers?.get?.('X-RawGo-SPA-Partial') === '1';

      if (
        method === 'GET'
        && this._isResponseCacheable(resp)
        && !hasOutletSubset
        && !MUTATING_PATH_RE.test(resolved.pathname)
      ) {
        const ttl = this._parseCacheTTL(resp);
        if (ttl > 0) {
          this._storeNavigationCache(this.buildCacheKey(resolved), {
            html,
            finalUrl: `${resolved.pathname}${resolved.search}`,
            title,
            layout: layoutHdr,
            status: resp.status,
            partial,
            bytes: html.length * 2,
            expiresAt: Date.now() + ttl,
          });
        }
      }

      let historyMode = '';
      let historyUrl = '';
      const pushHdr = resp.headers?.get?.('X-RawGo-SPA-Push-URL');
      const repHdr = resp.headers?.get?.('X-RawGo-SPA-Replace-URL');
      if (pushHdr && this._parseSameOriginUrl(pushHdr)) {
        historyMode = 'push';
        historyUrl = pushHdr;
      } else if (repHdr && this._parseSameOriginUrl(repHdr)) {
        historyMode = 'replace';
        historyUrl = repHdr;
      } else if (resp.status >= 400) {
        historyMode = 'none';
      }

      return await this._commitNavigation(seq, html, {
        finalUrl,
        fallbackHref: resolved.href,
        title,
        status: resp.status,
        partial,
        retarget: resp.headers?.get?.('X-RawGo-SPA-Retarget') || options.retarget || '',
        reswap: resp.headers?.get?.('X-RawGo-SPA-Reswap') || '',
        historyMode,
        historyUrl,
        scrollMode: resp.headers?.get?.('X-RawGo-SPA-Scroll') || '',
        announce: resp.headers?.get?.('X-RawGo-SPA-Announce') || '',
      }, options);
    } catch (error) {
      if (error?.name === 'AbortError' || controller.signal.aborted) {
        return false;
      }
      for (const fn of this.lifecycleHooks.onError) {
        try { fn(error); } catch {}
      }
      this._emit('sdspa:error', { url: safeUrl.href, method, error });
      if (method === 'GET' && !options.noFallback) {
        this._hardNavigate(safeUrl.href, Boolean(options.replace));
      }
      return false;
    } finally {
      if (this.activeNavAbort === controller) {
        this.activeNavAbort = null;
      }
    }
  }

  _initHistoryState() {
    if (!this.history || typeof this.history.replaceState !== 'function') return;
    try {
      if (!this.history.state || !this.history.state.sdspa) {
        this.history.replaceState(
          Object.assign({}, this.history.state || {}, {
            sdspa: true,
            rawSpa: true,
            sdspaIndex: this.historyIndex,
            url: this.currentUrl,
            scroll: {
              x: Number(this.window?.scrollX || 0),
              y: Number(this.window?.scrollY || 0),
            },
          }),
          '',
        );
      }
    } catch {}
  }

  _shouldInterceptAnchor(anchor, event) {
    if (!anchor || String(anchor.tagName || '').toUpperCase() !== 'A') return false;
    if (event) {
      if (event.defaultPrevented) return false;
      if (event.button != null && event.button !== 0) return false;
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return false;
    }
    if (anchor.hasAttribute?.('download')) return false;
    const target = anchor.getAttribute?.('target');
    if (target && target !== '_self') return false;
    const rel = String(anchor.getAttribute?.('rel') || '').toLowerCase();
    if (rel.includes('external')) return false;
    if (anchor.closest?.('[data-sdspa-ignore],[data-sdspa="false"],[raw\\:navigate="false"],[data-raw-navigate="false"]')) {
      return false;
    }
    const rawHref = anchor.getAttribute?.('href');
    if (!rawHref || rawHref.startsWith('#')) return false;
    const u = this._parseSameOriginUrl(rawHref);
    if (!u) return false;
    return true;
  }

  _bindBrowserListeners() {
    if (this._listenerAbort) return;
    const ac = new AbortController();
    this._listenerAbort = ac;
    const sig = ac.signal;

    this.document.addEventListener('click', (e) => {
      const anchor = e.target?.closest?.('a[href]');
      if (!this._shouldInterceptAnchor(anchor, e)) return;
      e.preventDefault?.();
      const replace = anchor.getAttribute?.('data-sdspa-history') === 'replace'
        || anchor.hasAttribute?.('raw:navigate.replace');
      void this.navigate(anchor.getAttribute('href'), { replace, sourceElement: anchor });
    }, { signal: sig });

    let hoverTimer = null;
    this.document.addEventListener('pointerover', (e) => {
      const anchor = e.target?.closest?.('a[href]');
      if (!this._shouldInterceptAnchor(anchor, null)) return;
      if (hoverTimer) clearTimeout(hoverTimer);
      hoverTimer = setTimeout(() => {
        void this.prefetch(anchor.getAttribute('href'));
      }, PREFETCH_HOVER_DELAY_MS);
      hoverTimer?.unref?.();
    }, { signal: sig, passive: true });

    this.document.addEventListener('submit', (e) => {
      if (e.defaultPrevented) return;
      const form = e.target?.closest?.('form');
      if (!form) return;
      if (
        form.hasAttribute?.('live:submit')
        || form.hasAttribute?.('raw:submit')
        || form.hasAttribute?.('wire:submit')
        || form.hasAttribute?.('data-sdspa-ignore')
        || form.getAttribute?.('data-sdspa') === 'false'
      ) {
        return;
      }
      const action = e.submitter?.getAttribute?.('formaction') || form.getAttribute?.('action') || this._baseHref();
      const u = this._parseSameOriginUrl(action);
      if (!u) return;
      e.preventDefault?.();
      const method = String(e.submitter?.getAttribute?.('formmethod') || form.getAttribute?.('method') || 'GET').toUpperCase();
      const body = typeof FormData === 'function' ? new FormData(form) : null;
      void this.navigate(u.href, { method, body: method === 'GET' ? null : body, isForm: true, bypassCache: true });
    }, { signal: sig });

    if (typeof this.window?.addEventListener === 'function') {
      this.window.addEventListener('popstate', (e) => {
        const state = e?.state || this.history?.state || null;
        const targetIdx = typeof state?.sdspaIndex === 'number' ? state.sdspaIndex : 0;
        const direction = targetIdx < this.historyIndex ? 'backward' : 'forward';
        this.historyIndex = targetIdx;
        const targetHref = state?.url || this.location?.href || this.currentUrl;
        void this.navigate(targetHref, {
          history: 'none',
          direction,
          restoreScroll: state?.scroll || { x: 0, y: 0 },
          bypassCache: false,
        });
      }, { signal: sig });

      this.window.addEventListener('pagehide', () => {
        this._runPageCleanups();
      }, { signal: sig });
    }
  }

  stats() {
    if (this.delegated && typeof this.delegated.stats === 'function') {
      return this.delegated.stats();
    }
    return {
      version: this.bootVersion,
      versionDrifted: this.versionDrifted,
      sessionEpoch: this.sessionEpoch,
      navigations: this.navigationsCount,
      navSeq: this.navSeq,
      cacheEntries: this.navCache.size,
      cacheKeys: Array.from(this.navCache.keys()),
      cacheBytes: this.navCacheBytes,
      keepAliveViews: this.keepAliveCache.size,
      delegated: Boolean(this.delegated),
      url: this.currentUrl,
    };
  }

  snapshot() {
    return Object.freeze({
      started: this.started,
      delegated: Boolean(this.delegated),
      currentUrl: this.currentUrl,
      sessionEpoch: this.sessionEpoch,
      versionDrifted: this.versionDrifted,
      navSeq: this.navSeq,
      cacheEntries: this.navCache.size,
      keepAliveViews: this.keepAliveCache.size,
      config: { ...this.config },
    });
  }

  destroy() {
    try { this._listenerAbort?.abort(); } catch {}
    this._listenerAbort = null;
    for (const unsub of this._delegateUnsubs.splice(0, this._delegateUnsubs.length)) {
      try { unsub?.(); } catch {}
    }
    if (this.activeNavAbort) {
      try { this.activeNavAbort.abort(); } catch {}
      this.activeNavAbort = null;
    }
    this._runPageCleanups();
    this.clearCache();
    if (this.window?.RawGoSDSPA === this) {
      delete this.window.RawGoSDSPA;
    }
    this.started = false;
  }
}

export async function bootSdspa(options = {}) {
  const runtime = new SdspaRuntime(options);
  return await runtime.boot();
}

export default SdspaRuntime;
