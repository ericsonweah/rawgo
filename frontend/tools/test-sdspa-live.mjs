#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import { SdspaRuntime, bootSdspa } from '../sdspa/index.js';
import { LiveReactiveAdapter } from '../live/reactive/LiveReactiveAdapter.js';

// ---------------------------------------------------------------------------
// Zero-dependency DOM & Browser Test Harness for Node ESM
// ---------------------------------------------------------------------------

class FakeComment {
  constructor(data = '') {
    this.nodeType = 8;
    this.nodeValue = String(data);
    this.parentNode = null;
  }
  cloneNode() {
    return new FakeComment(this.nodeValue);
  }
}

class FakeText {
  constructor(data = '') {
    this.nodeType = 3;
    this.nodeValue = String(data);
    this.parentNode = null;
  }
  get textContent() {
    return this.nodeValue;
  }
  set textContent(v) {
    this.nodeValue = String(v ?? '');
  }
  cloneNode() {
    return new FakeText(this.nodeValue);
  }
}

function splitSelectorGroup(group) {
  const parts = [];
  let cur = '';
  let depth = 0;
  for (let i = 0; i < group.length; i++) {
    const ch = group[i];
    if (ch === '[') depth++;
    else if (ch === ']') depth = Math.max(0, depth - 1);
    if (ch === ',' && depth === 0) {
      if (cur.trim()) parts.push(cur.trim());
      cur = '';
    } else {
      cur += ch;
    }
  }
  if (cur.trim()) parts.push(cur.trim());
  return parts;
}

function matchSingleSelector(el, rawSel) {
  if (!el || el.nodeType !== 1) return false;
  const sel = rawSel.trim();
  if (!sel) return false;
  if (sel === '*') return true;
  if (sel.startsWith('#')) return el.id === sel.slice(1);
  if (sel.startsWith('.')) return el.classList.contains(sel.slice(1));

  if (sel.endsWith(':invalid')) {
    const tag = sel.slice(0, -':invalid'.length);
    if (tag && el.tagName.toLowerCase() !== tag.toLowerCase()) return false;
    return el.getAttribute('aria-invalid') === 'true' || Boolean(el.invalid);
  }

  const attrOnly = sel.match(/^\[([^=\]]+)(?:="([^"]*)")?\]$/);
  if (attrOnly) {
    const attrName = attrOnly[1].replace(/\\:/g, ':');
    if (attrOnly[2] !== undefined) return el.getAttribute(attrName) === attrOnly[2];
    return el.hasAttribute(attrName);
  }

  const tagAttr = sel.match(/^([a-zA-Z0-9-]+)(?:\[([^=\]]+)(?:="([^"]*)")?\])?$/);
  if (tagAttr) {
    if (el.tagName.toLowerCase() !== tagAttr[1].toLowerCase()) return false;
    if (!tagAttr[2]) return true;
    const attrName = tagAttr[2].replace(/\\:/g, ':');
    if (tagAttr[3] !== undefined) return el.getAttribute(attrName) === tagAttr[3];
    return el.hasAttribute(attrName);
  }
  return false;
}

function matchesSelector(el, selectorGroup) {
  return splitSelectorGroup(String(selectorGroup || '')).some((part) => {
    const chain = part.split(/\s+/).filter(Boolean);
    if (chain.length === 1) return matchSingleSelector(el, chain[0]);
    if (!matchSingleSelector(el, chain[chain.length - 1])) return false;
    let p = el.parentNode;
    for (let i = chain.length - 2; i >= 0; i--) {
      while (p && !matchSingleSelector(p, chain[i])) p = p.parentNode;
      if (!p) return false;
      p = p.parentNode;
    }
    return true;
  });
}

class FakeElement {
  constructor(tagName, ownerDocument) {
    this.nodeType = 1;
    this.tagName = String(tagName || 'div').toUpperCase();
    this.ownerDocument = ownerDocument;
    this.parentNode = null;
    this.childNodes = [];
    this._attrs = new Map();
    this._listeners = new Map();
    this.scrolledIntoViewCount = 0;
    this.lastFocusOptions = null;
    const self = this;
    this.classList = {
      _set: new Set(),
      add(...tokens) {
        tokens.forEach((t) => this._set.add(t));
        self._attrs.set('class', Array.from(this._set).join(' '));
      },
      remove(...tokens) {
        tokens.forEach((t) => this._set.delete(t));
        self._attrs.set('class', Array.from(this._set).join(' '));
      },
      contains(token) {
        return this._set.has(token);
      },
    };
  }

  get id() {
    return this._attrs.get('id') || '';
  }
  set id(v) {
    if (v) this._attrs.set('id', String(v));
    else this._attrs.delete('id');
  }

  get className() {
    return this._attrs.get('class') || '';
  }
  set className(v) {
    const s = String(v || '');
    this._attrs.set('class', s);
    this.classList._set = new Set(s.split(/\s+/).filter(Boolean));
  }

  get firstChild() {
    return this.childNodes[0] || null;
  }

  get textContent() {
    return this.childNodes.map((c) => c.textContent ?? c.nodeValue ?? '').join('');
  }
  set textContent(v) {
    this.childNodes.forEach((c) => { c.parentNode = null; });
    const s = String(v ?? '');
    this.childNodes = s ? [new FakeText(s)] : [];
    this.childNodes.forEach((c) => { c.parentNode = this; });
  }

  getAttribute(name) {
    return this._attrs.has(name) ? this._attrs.get(name) : null;
  }
  setAttribute(name, value) {
    const s = String(value ?? '');
    this._attrs.set(name, s);
    if (name === 'class') {
      this.classList._set = new Set(s.split(/\s+/).filter(Boolean));
    }
  }
  removeAttribute(name) {
    this._attrs.delete(name);
  }
  hasAttribute(name) {
    return this._attrs.has(name);
  }

  appendChild(node) {
    if (!node) return node;
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }

  insertBefore(newNode, refNode) {
    if (!refNode) return this.appendChild(newNode);
    if (newNode.parentNode) newNode.parentNode.removeChild(newNode);
    const idx = this.childNodes.indexOf(refNode);
    newNode.parentNode = this;
    if (idx >= 0) this.childNodes.splice(idx, 0, newNode);
    else this.childNodes.push(newNode);
    return newNode;
  }

  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) {
      this.childNodes.splice(idx, 1);
      node.parentNode = null;
    }
    return node;
  }

  replaceChild(newNode, oldNode) {
    const idx = this.childNodes.indexOf(oldNode);
    if (idx < 0) return oldNode;
    if (newNode.parentNode) newNode.parentNode.removeChild(newNode);
    newNode.parentNode = this;
    oldNode.parentNode = null;
    this.childNodes[idx] = newNode;
    return oldNode;
  }

  replaceWith(newNode) {
    if (this.parentNode) this.parentNode.replaceChild(newNode, this);
  }

  replaceChildren(...nodes) {
    this.childNodes.forEach((c) => { c.parentNode = null; });
    this.childNodes = [];
    for (const n of nodes) this.appendChild(n);
  }

  remove() {
    if (this.parentNode) this.parentNode.removeChild(this);
  }

  cloneNode(deep = true) {
    const copy = new FakeElement(this.tagName, this.ownerDocument);
    for (const [k, v] of this._attrs.entries()) copy.setAttribute(k, v);
    if (deep) {
      for (const ch of this.childNodes) {
        copy.appendChild(ch.cloneNode(true));
      }
    }
    return copy;
  }

  contains(target) {
    let cur = target;
    while (cur) {
      if (cur === this) return true;
      cur = cur.parentNode;
    }
    return false;
  }

  matches(sel) {
    return matchesSelector(this, sel);
  }

  closest(sel) {
    let cur = this;
    while (cur && cur.nodeType === 1) {
      if (matchesSelector(cur, sel)) return cur;
      cur = cur.parentNode;
    }
    return null;
  }

  querySelectorAll(sel) {
    const out = [];
    const walk = (n) => {
      for (const ch of n.childNodes || []) {
        if (ch.nodeType === 1) {
          if (matchesSelector(ch, sel)) out.push(ch);
          walk(ch);
        }
      }
    };
    walk(this);
    return out;
  }

  querySelector(sel) {
    return this.querySelectorAll(sel)[0] || null;
  }

  focus(opts = null) {
    this.lastFocusOptions = opts;
    if (this.ownerDocument) this.ownerDocument.activeElement = this;
  }

  scrollIntoView() {
    this.scrolledIntoViewCount += 1;
  }
}

class FakeDocument {
  constructor() {
    this.documentElement = new FakeElement('html', this);
    this.head = new FakeElement('head', this);
    this.body = new FakeElement('body', this);
    this.documentElement.appendChild(this.head);
    this.documentElement.appendChild(this.body);
    this.title = 'Home';
    this.activeElement = this.body;
    this._listeners = new Map();
    this.listenerRegistrations = 0;
  }

  createElement(tag) {
    return new FakeElement(tag, this);
  }
  createTextNode(txt) {
    return new FakeText(txt);
  }
  createComment(txt) {
    return new FakeComment(txt);
  }
  importNode(node, deep = true) {
    const cloned = node.cloneNode(deep);
    const adopt = (n) => {
      if (n.nodeType === 1) {
        n.ownerDocument = this;
        for (const c of n.childNodes) adopt(c);
      }
    };
    adopt(cloned);
    return cloned;
  }
  contains(node) {
    return this.documentElement.contains(node);
  }
  getElementById(id) {
    return this.documentElement.querySelector(`#${id}`);
  }
  querySelector(sel) {
    return this.documentElement.querySelector(sel);
  }
  querySelectorAll(sel) {
    return this.documentElement.querySelectorAll(sel);
  }
  addEventListener(type, fn, opts) {
    this.listenerRegistrations += 1;
    if (!this._listeners.has(type)) this._listeners.set(type, new Set());
    const set = this._listeners.get(type);
    set.add(fn);
    if (opts?.signal) {
      opts.signal.addEventListener('abort', () => set.delete(fn), { once: true });
    }
  }
  dispatchEvent(ev) {
    for (const fn of Array.from(this._listeners.get(ev.type) || [])) {
      fn(ev);
    }
    return !ev.defaultPrevented;
  }
}

function createFakeBrowser({
  initialUrl = 'http://localhost:3000/',
  version = 'v1.0.0',
  layout = 'studio',
  epoch = '',
  fetchHandler,
} = {}) {
  const doc = new FakeDocument();
  doc.documentElement.setAttribute('data-sdspa', '');
  doc.documentElement.setAttribute('data-sdspa-layout', layout);
  doc.documentElement.setAttribute('data-sdspa-version', version);

  if (epoch !== null) {
    const metaEpoch = doc.createElement('meta');
    metaEpoch.setAttribute('name', 'sdspa-epoch');
    metaEpoch.setAttribute('content', epoch);
    doc.head.appendChild(metaEpoch);
  }

  const mainOutlet = doc.createElement('main');
  mainOutlet.setAttribute('data-sdspa-outlet', 'main');
  const h1 = doc.createElement('h1');
  h1.textContent = 'Initial Home';
  mainOutlet.appendChild(h1);
  doc.body.appendChild(mainOutlet);

  const sidebarOutlet = doc.createElement('aside');
  sidebarOutlet.setAttribute('data-sdspa-outlet', 'sidebar');
  sidebarOutlet.textContent = 'Sidebar v1';
  doc.body.appendChild(sidebarOutlet);

  let currentLoc = new URL(initialUrl);
  const hardNavigations = [];
  const location = {
    get href() { return currentLoc.href; },
    get origin() { return currentLoc.origin; },
    get pathname() { return currentLoc.pathname; },
    get search() { return currentLoc.search; },
    get hash() { return currentLoc.hash; },
    assign(url) {
      hardNavigations.push({ type: 'assign', url });
      currentLoc = new URL(url, currentLoc.href);
    },
    replace(url) {
      hardNavigations.push({ type: 'replace', url });
      currentLoc = new URL(url, currentLoc.href);
    },
  };

  const historyStack = [{ state: null, url: currentLoc.pathname + currentLoc.search + currentLoc.hash }];
  let historyPtr = 0;
  let pushCount = 0;
  const history = {
    get state() {
      return historyStack[historyPtr]?.state ?? null;
    },
    pushState(state, _title, url) {
      pushCount += 1;
      historyStack.splice(historyPtr + 1);
      if (url) currentLoc = new URL(url, currentLoc.href);
      historyStack.push({ state, url: currentLoc.pathname + currentLoc.search + currentLoc.hash });
      historyPtr = historyStack.length - 1;
    },
    replaceState(state, _title, url) {
      if (url) currentLoc = new URL(url, currentLoc.href);
      historyStack[historyPtr] = { state, url: currentLoc.pathname + currentLoc.search + currentLoc.hash };
    },
    get pushCount() {
      return pushCount;
    },
  };

  const winListeners = new Map();
  const scrollCalls = [];
  const win = {
    document: doc,
    location,
    history,
    CustomEvent,
    scrollX: 0,
    scrollY: 0,
    scrollTo(x, y) {
      this.scrollX = x;
      this.scrollY = y;
      scrollCalls.push({ x, y });
    },
    addEventListener(type, fn, opts) {
      if (!winListeners.has(type)) winListeners.set(type, new Set());
      const set = winListeners.get(type);
      set.add(fn);
      if (opts?.signal) {
        opts.signal.addEventListener('abort', () => set.delete(fn), { once: true });
      }
    },
    dispatchPopState(step = -1) {
      historyPtr = Math.max(0, Math.min(historyStack.length - 1, historyPtr + step));
      const entry = historyStack[historyPtr];
      currentLoc = new URL(entry.url, currentLoc.origin);
      const ev = { type: 'popstate', state: entry.state };
      for (const fn of Array.from(winListeners.get('popstate') || [])) {
        fn(ev);
      }
    },
  };

  const makeResponse = ({ status = 200, headers = {}, html = '', url = '' }) => {
    const map = new Map();
    for (const [k, v] of Object.entries({ 'Content-Type': 'text/html; charset=utf-8', ...headers })) {
      map.set(k.toLowerCase(), String(v));
    }
    return {
      status,
      ok: status >= 200 && status < 300,
      redirected: false,
      url,
      headers: {
        get(name) {
          return map.has(String(name).toLowerCase()) ? map.get(String(name).toLowerCase()) : null;
        },
      },
      async text() {
        return html;
      },
    };
  };

  const fetch = async (url, init = {}) => {
    return await fetchHandler(url, init, makeResponse);
  };

  return { doc, win, location, history, hardNavigations, scrollCalls, fetch };
}

// ---------------------------------------------------------------------------
// Suite 1: SdspaRuntime Coherent Navigation System
// ---------------------------------------------------------------------------

async function testSupersededNavigationAbort() {
  const seenRequests = [];
  let resolveSlowHtml;
  const slowHtmlBarrier = new Promise((r) => { resolveSlowHtml = r; });

  const env = createFakeBrowser({
    epoch: 'epoch-1',
    fetchHandler: async (url, init, makeResponse) => {
      const parsed = new URL(url);
      seenRequests.push({
        pathname: parsed.pathname,
        headers: init.headers,
        signal: init.signal,
      });

      if (parsed.pathname === '/slow-report') {
        // Deliberately ignore AbortSignal rejection so slow nav #1 resolves AFTER fast nav #2 commits!
        await slowHtmlBarrier;
        return makeResponse({
          url,
          headers: {
            'X-RawGo-SPA-Version': 'v1.0.0',
            'X-RawGo-SPA-Epoch': 'epoch-1',
            'X-RawGo-SPA-Partial': '1',
          },
          html: '<title>Slow Stale</title><main data-sdspa-outlet="main"><h1>Slow Stale Content</h1></main>',
        });
      }

      return makeResponse({
        url,
        headers: {
          'X-RawGo-SPA-Version': 'v1.0.0',
          'X-RawGo-SPA-Epoch': 'epoch-1',
          'X-RawGo-SPA-Partial': '1',
        },
        html: '<title>Fast Winner</title><main data-sdspa-outlet="main"><h1>Fast Route Winner</h1></main>',
      });
    },
  });

  const rt = await bootSdspa({ window: env.win, document: env.doc, fetch: env.fetch });

  const nav1 = rt.navigate('/slow-report');
  await Promise.resolve();
  const nav2 = rt.navigate('/fast-dashboard');

  const nav2Result = await nav2;
  assert.equal(nav2Result, true, 'fast navigation #2 must commit');
  assert.equal(env.doc.querySelector('h1').textContent, 'Fast Route Winner');
  assert.equal(rt.currentUrl, '/fast-dashboard');

  // Verify request #1 was aborted and both sent monotonic X-RawGo-SPA-Seq & protocol headers
  assert.equal(seenRequests.length, 2);
  assert.equal(seenRequests[0].headers['X-RawGo-SPA'], '1');
  assert.equal(seenRequests[0].headers['X-RawGo-SPA-Layout'], 'studio');
  assert.equal(seenRequests[0].headers['X-RawGo-SPA-Version'], 'v1.0.0');
  assert.equal(seenRequests[0].headers['X-RawGo-SPA-Outlets'], 'main,sidebar');
  assert.equal(seenRequests[0].headers['X-RawGo-SPA-Seq'], '1');
  assert.equal(seenRequests[0].signal.aborted, true, 'superseded navigation AbortSignal must be aborted');
  assert.equal(seenRequests[1].headers['X-RawGo-SPA-Seq'], '2');

  // Now allow slow nav #1 to resolve AFTER nav #2 has already won -> MUST be discarded!
  resolveSlowHtml();
  const nav1Result = await nav1;
  assert.equal(nav1Result, false, 'superseded slow navigation #1 must resolve false and be discarded');
  assert.equal(env.doc.querySelector('h1').textContent, 'Fast Route Winner');
  assert.equal(rt.currentUrl, '/fast-dashboard');

  rt.destroy();
}

async function testEpochScopedCachingAndKeepAlivePurge() {
  let serverEpoch = 'tenant-alpha:alice';
  let projectsFetchCount = 0;
  const unmountedKeepAliveIds = [];

  const env = createFakeBrowser({
    epoch: '', // Initial anonymous SSR load
    fetchHandler: async (url, _init, makeResponse) => {
      const parsed = new URL(url);
      if (parsed.pathname === '/projects') {
        projectsFetchCount += 1;
        return makeResponse({
          url,
          headers: {
            'Cache-Control': 'private, max-age=60',
            'X-RawGo-SPA-Cache': 'allow',
            'X-RawGo-SPA-Epoch': serverEpoch,
            'X-RawGo-SPA-Version': 'v1.0.0',
            'X-RawGo-SPA-Partial': '1',
          },
          html: `<title>Projects ${serverEpoch}</title>`
            + `<main data-sdspa-outlet="main">`
            + `<h1>Projects for ${serverEpoch}</h1>`
            + `<div data-sdspa-keep-alive="editor-pane"><span data-live-id="ka-${serverEpoch}">Draft ${serverEpoch}</span></div>`
            + `</main>`,
        });
      }
      if (parsed.pathname === '/secret-no-store') {
        return makeResponse({
          url,
          headers: {
            'Cache-Control': 'no-store',
            'X-RawGo-SPA-Cache': 'no-store',
            'X-RawGo-SPA-Epoch': serverEpoch,
            'X-RawGo-SPA-Version': 'v1.0.0',
            'X-RawGo-SPA-Partial': '1',
          },
          html: '<title>NoStore</title><main data-sdspa-outlet="main"><h1>NoStore View</h1></main>',
        });
      }
      if (parsed.pathname === '/switch-account') {
        serverEpoch = 'tenant-beta:bob';
        return makeResponse({
          url,
          headers: {
            'Cache-Control': 'no-store',
            'X-RawGo-SPA-Epoch': serverEpoch,
            'X-RawGo-SPA-Version': 'v1.0.0',
            'X-RawGo-SPA-Partial': '1',
          },
          html: '<title>Switched</title><main data-sdspa-outlet="main"><h1>Switched to Bob</h1></main>',
        });
      }
      if (parsed.pathname === '/forbidden') {
        return makeResponse({
          status: 403,
          url,
          headers: { 'X-RawGo-SPA-Version': 'v1.0.0' },
          html: '<main data-sdspa-outlet="main"><h1>403 Forbidden</h1></main>',
        });
      }
      return makeResponse({ url, html: '<main data-sdspa-outlet="main"><h1>Other</h1></main>' });
    },
  });

  env.win.RawGoLive = {
    unmountSubtree(el) {
      for (const n of el.querySelectorAll('[data-live-id]')) {
        unmountedKeepAliveIds.push(n.getAttribute('data-live-id'));
      }
    },
  };

  const rt = await bootSdspa({ window: env.win, document: env.doc, fetch: env.fetch });

  // 1. Navigate from "" -> "tenant-alpha:alice"
  assert.equal(await rt.navigate('/projects'), true);
  assert.equal(rt.sessionEpoch, 'tenant-alpha:alice');
  assert.deepEqual(rt.stats().cacheKeys, ['tenant-alpha:alice|studio|/projects']);
  assert.equal(projectsFetchCount, 1);

  // 2. Navigate to no-store route -> stashes keep-alive view, does NOT cache no-store response
  assert.equal(await rt.navigate('/secret-no-store'), true);
  assert.equal(rt.stats().keepAliveViews, 1);
  assert.deepEqual(rt.stats().cacheKeys, ['tenant-alpha:alice|studio|/projects']);

  // 3. Revisit /projects under same epoch -> served from cache without network hit!
  assert.equal(await rt.navigate('/projects'), true);
  assert.equal(projectsFetchCount, 1, 'same-epoch revisit must hit LRU cache');

  // Leave /projects again so editor-pane is stashed in keepAliveCache
  await rt.navigate('/secret-no-store');
  assert.equal(rt.stats().keepAliveViews, 1);

  // 4. Switch epoch to tenant-beta:bob -> purges BOTH navCache AND keepAliveCache (and unmounts Alice's keep-alive subtree!)
  assert.equal(await rt.navigate('/switch-account'), true);
  assert.equal(rt.sessionEpoch, 'tenant-beta:bob');
  assert.equal(rt.stats().cacheEntries, 0, 'epoch switch must flush navCache');
  assert.equal(rt.stats().keepAliveViews, 0, 'epoch switch must flush keepAliveCache');
  assert.ok(unmountedKeepAliveIds.includes('ka-tenant-alpha:alice'), 'evicted keep-alive Live subtree must be unmounted');

  // 5. Visiting /projects as Bob MUST fetch fresh HTML for Bob, never Alice's!
  assert.equal(await rt.navigate('/projects'), true);
  assert.equal(projectsFetchCount, 2, 'new epoch must fetch fresh /projects');
  assert.equal(env.doc.querySelector('h1').textContent, 'Projects for tenant-beta:bob');

  // 6. 403 Forbidden also flushes cache & keepAliveCache
  await rt.navigate('/secret-no-store');
  assert.equal(rt.stats().keepAliveViews, 1);
  await rt.navigate('/forbidden');
  assert.equal(rt.stats().cacheEntries, 0);
  assert.equal(rt.stats().keepAliveViews, 0);

  rt.destroy();
}

async function testVersionSkewFallbackAndTeardownLifecycle() {
  const eventsOrder = [];

  const env = createFakeBrowser({
    version: 'v1.0.0',
    epoch: 'ep-1',
    fetchHandler: async (url, _init, makeResponse) => {
      const parsed = new URL(url);
      if (parsed.pathname === '/') {
        return makeResponse({
          url,
          headers: {
            'X-RawGo-SPA-Version': 'v1.0.0',
            'X-RawGo-SPA-Epoch': 'ep-1',
            'X-RawGo-SPA-Partial': '1',
          },
          html: '<title>Home</title><main data-sdspa-outlet="main"><h1>Initial Home</h1><div id="perm-dock" data-sdspa-permanent="perm-dock">Placeholder</div></main>',
        });
      }
      if (parsed.pathname === '/next-page') {
        return makeResponse({
          url,
          headers: {
            'X-RawGo-SPA-Version': 'v1.0.0',
            'X-RawGo-SPA-Epoch': 'ep-1',
            'X-RawGo-SPA-Partial': '1',
          },
          html: '<title>Next Page</title><main data-sdspa-outlet="main">'
            + '<h1>Next Page Heading</h1>'
            + '<div id="perm-dock" data-sdspa-permanent="perm-dock">Placeholder</div>'
            + '<section id="section-pricing">Pricing</section>'
            + '</main>',
        });
      }
      if (parsed.pathname === '/validate') {
        return makeResponse({
          status: 422,
          url,
          headers: {
            'X-RawGo-SPA-Version': 'v1.0.0',
            'X-RawGo-SPA-Epoch': 'ep-1',
          },
          html: '<main data-sdspa-outlet="main">'
            + '<h1>Fix Errors</h1>'
            + '<input id="email-field" aria-invalid="true" />'
            + '</main>',
        });
      }
      // Version skew response (v2.0.0 != v1.0.0)
      return makeResponse({
        url,
        headers: {
          'X-RawGo-SPA-Version': 'v2.0.0',
          'X-RawGo-SPA-Reload': 'version',
        },
        html: '<!DOCTYPE html><html><body><h1>New Deploy v2</h1></body></html>',
      });
    },
  });

  // Populate initial main outlet with ephemeral Live component + permanent element
  const main = env.doc.querySelector('[data-sdspa-outlet="main"]');
  const ephemeralLive = env.doc.createElement('div');
  ephemeralLive.setAttribute('data-live-id', 'ephemeral-comp-1');
  main.appendChild(ephemeralLive);

  const permDock = env.doc.createElement('div');
  permDock.id = 'perm-dock';
  permDock.setAttribute('data-sdspa-permanent', 'perm-dock');
  const permInnerLive = env.doc.createElement('span');
  permInnerLive.setAttribute('data-live-id', 'permanent-comp-keep');
  permDock.appendChild(permInnerLive);
  main.appendChild(permDock);

  env.win.RawGoLive = {
    unmountSubtree(rootEl) {
      const ids = rootEl.querySelectorAll('[data-live-id]').map((n) => n.getAttribute('data-live-id'));
      eventsOrder.push(`live:unmount:${ids.join(',')}`);
    },
    scan() {
      eventsOrder.push('live:scan');
    },
  };
  env.win.RawGoUniversalView = {
    disposeSubtree(rootEl) {
      assert.equal(rootEl.querySelector('[data-sdspa-permanent]'), null, 'permanent element must be shielded from disposeSubtree');
      eventsOrder.push('uview:dispose');
    },
  };

  const rt = await bootSdspa({ window: env.win, document: env.doc, fetch: env.fetch });
  rt.onCleanup(() => eventsOrder.push('cleanup:1'));
  rt.onCleanup(() => eventsOrder.push('cleanup:2'));

  // Scroll before leaving to test scroll persistence + popstate restoration
  env.win.scrollTo(0, 420);

  // 1. Navigate to /next-page#section-pricing -> LIFO cleanups, Live/UView teardown, h1 focus, announcer, #hash scroll
  assert.equal(await rt.navigate('/next-page#section-pricing'), true);
  assert.deepEqual(eventsOrder, [
    'cleanup:2',
    'cleanup:1',
    'live:unmount:ephemeral-comp-1',
    'uview:dispose',
    'live:scan',
  ]);
  assert.equal(env.doc.getElementById('perm-dock'), permDock, 'permanent node identity must be preserved');
  assert.equal(env.doc.activeElement?.tagName, 'H1', 'h1 must receive programmatic focus');
  assert.equal(env.doc.activeElement?.getAttribute('tabindex'), '-1');
  const announcer = env.doc.getElementById('rawgo-sdspa-announcer');
  assert.ok(announcer, '#rawgo-sdspa-announcer must be created');
  assert.equal(announcer.textContent, 'Navigated to Next Page');
  assert.equal(env.doc.getElementById('section-pricing')?.scrolledIntoViewCount, 1, '#hash target must scrollIntoView');

  // 2. 422 validation response -> focuses [aria-invalid="true"] WITHOUT pushing history!
  const pushesBefore422 = env.history.pushCount;
  assert.equal(await rt.navigate('/validate', { method: 'POST' }), true);
  assert.equal(env.history.pushCount, pushesBefore422, '422 validation must not pollute browser history');
  assert.equal(env.doc.activeElement?.id, 'email-field', '422 validation must move focus to [aria-invalid="true"]');

  // 3. Popstate back to initial route restores saved scroll coordinates (0, 420)
  env.win.scrollTo(0, 0);
  const scrollCallsBeforePop = env.scrollCalls.length;
  env.win.dispatchPopState(-1);
  await new Promise((r) => setTimeout(r, 10));
  assert.ok(env.scrollCalls.length > scrollCallsBeforePop, 'popstate must invoke scrollTo');
  const lastScroll = env.scrollCalls[env.scrollCalls.length - 1];
  assert.deepEqual(lastScroll, { x: 0, y: 420 }, 'popstate must restore saved scroll coordinates');

  // 4. Version skew triggers hard reload fallback via window.location.assign
  assert.equal(await rt.navigate('/deployed-v2'), false);
  assert.equal(rt.versionDrifted, true);
  assert.equal(env.hardNavigations.length, 1);
  assert.equal(env.hardNavigations[0].type, 'assign');
  assert.equal(env.hardNavigations[0].url, 'http://localhost:3000/deployed-v2');

  rt.destroy();
}

async function testAutomaticDelegationToMountedWindowClient() {
  const env = createFakeBrowser({ fetchHandler: async () => { throw new Error('should delegate'); } });
  const delegatedCalls = [];
  env.win.RawGoSDSPA = {
    async navigate(url, opts) {
      delegatedCalls.push({ url, opts });
      return { url, status: 200 };
    },
    clearCache() {
      delegatedCalls.push({ clearCache: true });
    },
    onCleanup(fn) {
      delegatedCalls.push({ cleanupRegistered: typeof fn === 'function' });
      return () => {};
    },
  };

  const listenersBefore = env.doc.listenerRegistrations;
  const rt = await bootSdspa({ window: env.win, document: env.doc });
  assert.equal(rt.delegated, env.win.RawGoSDSPA, 'must delegate to pre-mounted window.RawGoSDSPA');
  assert.equal(env.doc.listenerRegistrations, listenersBefore, 'must NOT register duplicate DOM listeners when delegating');

  assert.equal(await rt.navigate('/delegated-target'), true);
  assert.equal(delegatedCalls[0].url, '/delegated-target');
  rt.destroy();
}

// ---------------------------------------------------------------------------
// Suite 2: LiveReactiveAdapter Tiered State Precedence Fix
// ---------------------------------------------------------------------------

async function testLiveReactiveAdapterStatePrecedence() {
  const adapter = new LiveReactiveAdapter();
  const state = await adapter.attach('comp-precedence-1', {
    localKeys: ['activeTab'],
    // Colliding 'count' and 'title' in raw local seed MUST NOT shadow authoritative Tier A server seed
    local: {
      count: 1,
      title: 'Stale Local Seed',
      activeTab: 'details',
      ui: { sidebarCollapsed: true },
    },
    server: {
      count: 10,
      title: 'Authoritative v1',
    },
    props: {
      badge: 'PRO',
    },
  });

  const ctx = state.context();

  // 1. Initial Tier A vs Tier B partitioning
  assert.equal(state.get('count'), 10, 'Tier A server seed must win over undeclared colliding local seed');
  assert.equal(ctx.count(), 10, 'field signal must reflect authoritative Tier A server value');
  assert.equal(state.get('title'), 'Authoritative v1');
  assert.equal(state.get('activeTab'), 'details', 'declared Tier B localKeys must remain readable');
  assert.equal(state.get('ui.sidebarCollapsed'), true, 'ui.* namespace must be treated as Tier B local state');
  assert.equal(state.get('badge'), 'PRO', 'props fallback must work');

  // 2. Server projection updates Tier A while preserving Tier B local UI state
  state.projectServer({ count: 25, title: 'Authoritative v2' });
  assert.equal(state.get('count'), 25);
  assert.equal(ctx.count(), 25);
  assert.equal(state.get('title'), 'Authoritative v2');
  assert.equal(ctx.title(), 'Authoritative v2');
  assert.equal(state.get('activeTab'), 'details');
  assert.equal(state.get('ui.sidebarCollapsed'), true);

  // 3. Transient client draft via state.set / fieldSignal.set on a server key NEVER permanently shadows future projectServer!
  ctx.count.set(26);
  assert.equal(state.get('count'), 26, 'transient client draft is visible before server reconciliation');
  assert.equal(ctx.count(), 26);

  state.projectServer({ count: 100, title: 'Authoritative v3' });
  assert.equal(state.get('count'), 100, 'authoritative server update MUST NOT be shadowed by stale client mutation');
  assert.equal(ctx.count(), 100, 'field signal MUST update to authoritative server value');

  // 4. Explicit Tier B setLocal / setLocalState persists across server projections
  await adapter.setLocalState('comp-precedence-1', 'filterText', 'concurrency');
  state.projectServer({ count: 101, title: 'Authoritative v4' });
  assert.equal(state.get('filterText'), 'concurrency', 'explicit setLocal key must survive server projections');
  assert.equal(state.get('count'), 101);

  // 5. Active Tier C optimistic overlay takes precedence while active, then reverts cleanly to Tier A when cleared
  state.setOptimistic({ count: 999 });
  assert.equal(state.get('count'), 999, 'active Tier C optimistic overlay must take precedence');
  assert.equal(ctx.count(), 999);

  state.clearOptimistic();
  assert.equal(state.get('count'), 101, 'clearing Tier C optimistic overlay must reveal authoritative Tier A state');
  assert.equal(ctx.count(), 101);

  adapter.close();
}

// ---------------------------------------------------------------------------
// Execute All Tests
// ---------------------------------------------------------------------------

await testSupersededNavigationAbort();
await testEpochScopedCachingAndKeepAlivePurge();
await testVersionSkewFallbackAndTeardownLifecycle();
await testAutomaticDelegationToMountedWindowClient();
await testLiveReactiveAdapterStatePrecedence();

process.stdout.write('test-sdspa-live.mjs: ALL SDSPA & LiveReactiveAdapter suites PASSED\n');
