package sdspa

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUpgrade5EpochMetaHeadersAndVersionSkewFallback(t *testing.T) {
	var currentEpoch atomic.Value
	currentEpoch.Store("tenant-alpha:user-1")

	eng, err := NewEngine(Config{
		Endpoint:      "/_sdspa",
		Version:       "v1.0.0",
		DefaultLayout: "app",
		SessionEpochProvider: func(r *http.Request) string {
			v, _ := currentEpoch.Load().(string)
			return v
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer func() { _ = eng.Shutdown(context.Background()) }()

	mux := http.NewServeMux()
	mux.HandleFunc("/render-page", func(w http.ResponseWriter, r *http.Request) {
		_ = eng.RenderPage(w, r, Page{
			Title:       "Dashboard",
			Layout:      "app",
			CachePolicy: CacheAllow,
			Outlets: map[string]string{
				"main": `<h1>Dashboard</h1><p>Welcome</p>`,
			},
		})
	})
	mux.HandleFunc("/wrapped-ssr", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html data-sdspa data-sdspa-layout="app"><head><title>Wrapped</title></head><body><main data-sdspa-outlet="main"><h1>Wrapped SSR</h1></main></body></html>`))
	})

	handler := eng.Wrap(mux)

	// 1. Initial SSR via RenderPage emits <meta name="sdspa-epoch"> + X-RawGo-SPA-Epoch
	reqSSR := httptest.NewRequest(http.MethodGet, "/render-page", nil)
	recSSR := httptest.NewRecorder()
	handler.ServeHTTP(recSSR, reqSSR)
	if recSSR.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial SSR, got %d", recSSR.Code)
	}
	if got := recSSR.Header().Get(HeaderSessionEpoch); got != "tenant-alpha:user-1" {
		t.Fatalf("expected %s=tenant-alpha:user-1, got %q", HeaderSessionEpoch, got)
	}
	ssrBody := recSSR.Body.String()
	if !strings.Contains(ssrBody, `<meta name="sdspa-epoch" content="tenant-alpha:user-1">`) {
		t.Fatalf("expected <meta name=\"sdspa-epoch\"> in RenderPage SSR output, got:\n%s", ssrBody)
	}

	// 2. Initial SSR via Engine.Wrap on plain HTML handler also injects <meta name="sdspa-epoch">
	reqWrap := httptest.NewRequest(http.MethodGet, "/wrapped-ssr", nil)
	recWrap := httptest.NewRecorder()
	handler.ServeHTTP(recWrap, reqWrap)
	if got := recWrap.Header().Get(HeaderSessionEpoch); got != "tenant-alpha:user-1" {
		t.Fatalf("expected %s on wrapped SSR, got %q", HeaderSessionEpoch, got)
	}
	if !strings.Contains(recWrap.Body.String(), `<meta name="sdspa-epoch" content="tenant-alpha:user-1">`) {
		t.Fatalf("expected <meta name=\"sdspa-epoch\"> in wrapped SSR HTML, got:\n%s", recWrap.Body.String())
	}

	// 3. HeadHTMLForRequest helper emits <meta name="sdspa-epoch">
	headHTML := string(eng.HeadHTMLForRequest(reqSSR, "nonce-xyz"))
	if !strings.Contains(headHTML, `<meta name="sdspa-epoch" content="tenant-alpha:user-1">`) {
		t.Fatalf("expected HeadHTMLForRequest to include sdspa-epoch meta, got: %s", headHTML)
	}

	// 4. Version-skew on SDSPA request returns X-RawGo-SPA-Reload: version + X-RawGo-SPA-Cache: no-store + full document
	reqSkew := httptest.NewRequest(http.MethodGet, "/wrapped-ssr", nil)
	reqSkew.Header.Set(HeaderSPA, "1")
	reqSkew.Header.Set(HeaderLayout, "app")
	reqSkew.Header.Set(HeaderOutlets, "main")
	reqSkew.Header.Set(HeaderVersion, "v0.9.0-stale")
	reqSkew.Header.Set("Sec-Fetch-Site", "same-origin")
	recSkew := httptest.NewRecorder()
	handler.ServeHTTP(recSkew, reqSkew)

	if got := recSkew.Header().Get(HeaderReload); got != "version" {
		t.Fatalf("expected %s=version on version mismatch, got %q", HeaderReload, got)
	}
	if got := recSkew.Header().Get(HeaderVersion); got != "v1.0.0" {
		t.Fatalf("expected %s=v1.0.0, got %q", HeaderVersion, got)
	}
	if got := recSkew.Header().Get(HeaderCache); got != string(CacheNoStore) {
		t.Fatalf("expected %s=no-store on version mismatch, got %q", HeaderCache, got)
	}
	if got := recSkew.Header().Get(HeaderExtracted); got != "" {
		t.Fatalf("expected no partial extraction when version skew reload is signaled, got %q", got)
	}
	if eng.Stats().VersionMismatches != 1 {
		t.Fatalf("expected VersionMismatches=1, got %d", eng.Stats().VersionMismatches)
	}
}

func TestUpgrade5ClientJSEpochIsolationKeepAliveTeardownSeqAndSkew(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}

	var activeEpoch atomic.Value
	activeEpoch.Store("epoch-alice")

	var activeVersion atomic.Value
	activeVersion.Store("v1.0.0")

	var dashboardHits atomic.Int32
	var slowSeqSeen atomic.Value
	var fastSeqSeen atomic.Value

	mux := http.NewServeMux()
	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		hit := dashboardHits.Add(1)
		ep, _ := activeEpoch.Load().(string)
		ver, _ := activeVersion.Load().(string)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "private, max-age=60")
		w.Header().Set(HeaderCache, string(CacheAllow))
		w.Header().Set(HeaderSessionEpoch, ep)
		w.Header().Set(HeaderVersion, ver)
		w.Header().Set(HeaderExtracted, "1")
		_, _ = w.Write([]byte(
			`<title>Dashboard ` + ep + `</title>` +
				`<main data-sdspa-outlet="main">` +
				`<h1>Dashboard ` + ep + `</h1>` +
				`<div id="ephemeral-live" data-live-id="dash-live-` + ep + `">Live ` + ep + `</div>` +
				`<div data-sdspa-keep-alive="secret-panel"><span data-live-id="ka-live-` + ep + `">Secret ` + ep + `</span></div>` +
				`<div id="perm-shell" data-sdspa-permanent="perm-shell"><span data-live-id="perm-live">Permanent</span></div>` +
				`<p data-hit="` + string(rune('0'+hit)) + `"></p>` +
				`</main>`,
		))
	})

	mux.HandleFunc("/public", func(w http.ResponseWriter, _ *http.Request) {
		ep, _ := activeEpoch.Load().(string)
		ver, _ := activeVersion.Load().(string)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "private, max-age=60")
		w.Header().Set(HeaderCache, string(CacheAllow))
		w.Header().Set(HeaderSessionEpoch, ep)
		w.Header().Set(HeaderVersion, ver)
		w.Header().Set(HeaderExtracted, "1")
		_, _ = w.Write([]byte(
			`<title>Public</title>` +
				`<main data-sdspa-outlet="main">` +
				`<h1>Public Page</h1>` +
				`<div id="perm-shell" data-sdspa-permanent="perm-shell">Placeholder</div>` +
				`</main>`,
		))
	})

	mux.HandleFunc("/switch-bob", func(w http.ResponseWriter, _ *http.Request) {
		activeEpoch.Store("epoch-bob")
		ver, _ := activeVersion.Load().(string)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set(HeaderCache, string(CacheNoStore))
		w.Header().Set(HeaderSessionEpoch, "epoch-bob")
		w.Header().Set(HeaderVersion, ver)
		w.Header().Set(HeaderExtracted, "1")
		_, _ = w.Write([]byte(
			`<title>Bob Home</title><main data-sdspa-outlet="main"><h1>Bob Home</h1><div id="perm-shell" data-sdspa-permanent="perm-shell">Placeholder</div></main>`,
		))
	})

	mux.HandleFunc("/unauthorized", func(w http.ResponseWriter, _ *http.Request) {
		ver, _ := activeVersion.Load().(string)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set(HeaderCache, string(CacheNoStore))
		w.Header().Set(HeaderVersion, ver)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`<main data-sdspa-outlet="main"><h1>Sign In Required</h1></main>`))
	})

	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		slowSeqSeen.Store(r.Header.Get(HeaderRequestSeq))
		select {
		case <-time.After(120 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		ep, _ := activeEpoch.Load().(string)
		ver, _ := activeVersion.Load().(string)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set(HeaderSessionEpoch, ep)
		w.Header().Set(HeaderVersion, ver)
		w.Header().Set(HeaderExtracted, "1")
		_, _ = w.Write([]byte(`<title>Slow Route</title><main data-sdspa-outlet="main"><h1>Slow Route Stale</h1></main>`))
	})

	mux.HandleFunc("/fast", func(w http.ResponseWriter, r *http.Request) {
		fastSeqSeen.Store(r.Header.Get(HeaderRequestSeq))
		ep, _ := activeEpoch.Load().(string)
		ver, _ := activeVersion.Load().(string)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set(HeaderSessionEpoch, ep)
		w.Header().Set(HeaderVersion, ver)
		w.Header().Set(HeaderExtracted, "1")
		_, _ = w.Write([]byte(`<title>Fast Route</title><main data-sdspa-outlet="main"><h1>Fast Route Winner</h1></main>`))
	})

	mux.HandleFunc("/v2-deploy", func(w http.ResponseWriter, _ *http.Request) {
		activeVersion.Store("v2.0.0")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set(HeaderVersion, "v2.0.0")
		w.Header().Set(HeaderReload, "version")
		w.Header().Set(HeaderCache, string(CacheNoStore))
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><body><h1>Deployed v2</h1></body></html>`))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	nodeHarness := `
const clientJS = process.argv[1];
const baseURL = process.argv[2];

class MockComment {
  constructor(data) {
    this.nodeType = 8;
    this.nodeValue = String(data || '');
    this.parentNode = null;
  }
  get nextSibling() {
    if (!this.parentNode) return null;
    const idx = this.parentNode.childNodes.indexOf(this);
    return idx >= 0 && idx + 1 < this.parentNode.childNodes.length ? this.parentNode.childNodes[idx + 1] : null;
  }
}

class MockText {
  constructor(data) {
    this.nodeType = 3;
    this.nodeValue = String(data || '');
    this.parentNode = null;
  }
  get textContent() { return this.nodeValue; }
  set textContent(v) { this.nodeValue = String(v ?? ''); }
  get nextSibling() {
    if (!this.parentNode) return null;
    const idx = this.parentNode.childNodes.indexOf(this);
    return idx >= 0 && idx + 1 < this.parentNode.childNodes.length ? this.parentNode.childNodes[idx + 1] : null;
  }
}

function matchesSingle(el, rawSel) {
  if (!el || el.nodeType !== 1) return false;
  const sel = rawSel.trim();
  if (!sel) return false;
  if (sel === '*') return true;
  if (sel.startsWith('#')) return el.id === sel.slice(1);
  if (sel.startsWith('.')) return el.classList.contains(sel.slice(1));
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

function splitSelectors(selectorGroup) {
  const out = [];
  let cur = '';
  let depth = 0;
  for (let i = 0; i < selectorGroup.length; i++) {
    const ch = selectorGroup[i];
    if (ch === '[') depth++;
    else if (ch === ']') depth = Math.max(0, depth - 1);
    if (ch === ',' && depth === 0) {
      if (cur.trim()) out.push(cur.trim());
      cur = '';
    } else {
      cur += ch;
    }
  }
  if (cur.trim()) out.push(cur.trim());
  return out;
}

function matchesSelector(el, selectorGroup) {
  const parts = splitSelectors(String(selectorGroup || ''));
  return parts.some((part) => {
    const chain = part.split(/\s+/).filter(Boolean);
    if (chain.length === 1) return matchesSingle(el, chain[0]);
    if (!matchesSingle(el, chain[chain.length - 1])) return false;
    let p = el.parentNode;
    for (let i = chain.length - 2; i >= 0; i--) {
      while (p && !matchesSingle(p, chain[i])) p = p.parentNode;
      if (!p) return false;
      p = p.parentNode;
    }
    return true;
  });
}

class MockElement {
  constructor(tagName, ownerDoc) {
    this.nodeType = 1;
    this.tagName = String(tagName || 'DIV').toUpperCase();
    this.ownerDocument = ownerDoc;
    this.parentNode = null;
    this.childNodes = [];
    this._attrs = new Map();
    this.style = {};
    this.hidden = false;
    const self = this;
    this.classList = {
      _set: new Set(),
      add(...cls) { cls.forEach((c) => this._set.add(c)); self._attrs.set('class', Array.from(this._set).join(' ')); },
      remove(...cls) { cls.forEach((c) => this._set.delete(c)); self._attrs.set('class', Array.from(this._set).join(' ')); },
      contains(c) { return this._set.has(c); },
      toggle(c, force) {
        const next = force !== undefined ? !!force : !this._set.has(c);
        if (next) this.add(c); else this.remove(c);
        return next;
      }
    };
    this._listeners = new Map();
  }
  get id() { return this._attrs.get('id') || ''; }
  set id(v) { if (v) this._attrs.set('id', String(v)); else this._attrs.delete('id'); }
  get className() { return this._attrs.get('class') || ''; }
  set className(v) {
    this.classList._set = new Set(String(v || '').split(/\s+/).filter(Boolean));
    this._attrs.set('class', String(v || ''));
  }
  get attributes() {
    return Array.from(this._attrs.entries()).map(([name, value]) => ({ name, value }));
  }
  get firstChild() { return this.childNodes[0] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const idx = this.parentNode.childNodes.indexOf(this);
    return idx >= 0 && idx + 1 < this.parentNode.childNodes.length ? this.parentNode.childNodes[idx + 1] : null;
  }
  get textContent() {
    return this.childNodes.map((c) => c.textContent ?? c.nodeValue ?? '').join('');
  }
  set textContent(v) {
    this.childNodes.forEach((c) => { c.parentNode = null; });
    this.childNodes = v ? [new MockText(String(v))] : [];
    this.childNodes.forEach((c) => { c.parentNode = this; });
  }
  getAttribute(name) { return this._attrs.has(name) ? this._attrs.get(name) : null; }
  setAttribute(name, val) {
    const s = String(val ?? '');
    this._attrs.set(name, s);
    if (name === 'class') this.classList._set = new Set(s.split(/\s+/).filter(Boolean));
  }
  removeAttribute(name) { this._attrs.delete(name); }
  hasAttribute(name) { return this._attrs.has(name); }
  appendChild(node) {
    if (!node) return node;
    if (node.nodeType === 11) {
      for (const ch of Array.from(node.childNodes)) this.appendChild(ch);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }
  prepend(node) {
    if (this.firstChild) return this.insertBefore(node, this.firstChild);
    return this.appendChild(node);
  }
  insertBefore(newNode, refNode) {
    if (!refNode) return this.appendChild(newNode);
    if (newNode.nodeType === 11) {
      for (const ch of Array.from(newNode.childNodes)) this.insertBefore(ch, refNode);
      return newNode;
    }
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
    nodes.forEach((n) => this.appendChild(n));
  }
  remove() {
    if (this.parentNode) this.parentNode.removeChild(this);
  }
  contains(target) {
    let cur = target;
    while (cur) {
      if (cur === this) return true;
      cur = cur.parentNode;
    }
    return false;
  }
  matches(sel) { return matchesSelector(this, sel); }
  closest(sel) {
    let cur = this;
    while (cur && cur.nodeType === 1) {
      if (matchesSelector(cur, sel)) return cur;
      cur = cur.parentNode;
    }
    return null;
  }
  querySelectorAll(sel) {
    const res = [];
    const walk = (node) => {
      for (const ch of node.childNodes || []) {
        if (ch.nodeType === 1) {
          if (matchesSelector(ch, sel)) res.push(ch);
          walk(ch);
        }
      }
    };
    walk(this);
    return res;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  focus() { if (this.ownerDocument) this.ownerDocument.activeElement = this; }
  scrollIntoView() {}
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, []);
    this._listeners.get(type).push(fn);
  }
  dispatchEvent(ev) {
    for (const fn of this._listeners.get(ev.type) || []) fn(ev);
    return !ev.defaultPrevented;
  }
}

class MockDocument {
  constructor() {
    this.readyState = 'complete';
    this.documentElement = new MockElement('html', this);
    this.head = new MockElement('head', this);
    this.body = new MockElement('body', this);
    this.documentElement.appendChild(this.head);
    this.documentElement.appendChild(this.body);
    this.title = 'Initial';
    this.activeElement = this.body;
    this.currentScript = null;
    this._listeners = new Map();
  }
  createElement(tag) { return new MockElement(tag, this); }
  createTextNode(txt) { return new MockText(txt); }
  createComment(txt) { return new MockComment(txt); }
  createDocumentFragment() {
    const frag = new MockElement('#fragment', this);
    frag.nodeType = 11;
    return frag;
  }
  importNode(node, deep = true) {
    if (node.nodeType === 3) return new MockText(node.nodeValue);
    if (node.nodeType === 8) return new MockComment(node.nodeValue);
    const copy = new MockElement(node.tagName, this);
    for (const [k, v] of node._attrs.entries()) copy.setAttribute(k, v);
    if (deep) {
      for (const ch of node.childNodes) copy.appendChild(this.importNode(ch, true));
    }
    return copy;
  }
  contains(node) { return this.documentElement.contains(node); }
  getElementById(id) { return this.documentElement.querySelector('#' + id); }
  querySelector(sel) { return this.documentElement.querySelector(sel); }
  querySelectorAll(sel) { return this.documentElement.querySelectorAll(sel); }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, []);
    this._listeners.get(type).push(fn);
  }
  dispatchEvent(ev) {
    for (const fn of this._listeners.get(ev.type) || []) fn(ev);
    return !ev.defaultPrevented;
  }
}

function parseHTMLIntoDoc(html) {
  const doc = new MockDocument();
  const src = String(html || '');
  const titleM = src.match(/<title[^>]*>([\s\S]*?)<\/title>/i);
  if (titleM) doc.title = titleM[1].trim();
  const stripped = src.replace(/<!doctype[^>]*>/ig, '').replace(/<title[^>]*>[\s\S]*?<\/title>/ig, '');
  const stack = [doc.body];
  const voidTags = new Set(['meta', 'link', 'br', 'hr', 'img', 'input']);
  const tokenRe = /<\/([a-zA-Z0-9:-]+)\s*>|<([a-zA-Z0-9:-]+)((?:\s+[^\s=/>"']+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>]+))?)*)\s*(\/?)>/g;
  let last = 0;
  let m;
  while ((m = tokenRe.exec(stripped)) !== null) {
    if (m.index > last) {
      const txt = stripped.slice(last, m.index);
      if (txt) stack[stack.length - 1].appendChild(doc.createTextNode(txt));
    }
    last = tokenRe.lastIndex;
    if (m[1]) {
      const closeTag = m[1].toUpperCase();
      if (closeTag === 'HTML' || closeTag === 'HEAD' || closeTag === 'BODY') continue;
      for (let i = stack.length - 1; i > 0; i--) {
        if (stack[i].tagName === closeTag) { stack.length = i; break; }
      }
      continue;
    }
    const openTag = m[2].toLowerCase();
    const attrs = m[3] || '';
    if (openTag === 'html' || openTag === 'head' || openTag === 'body') continue;
    const el = doc.createElement(openTag);
    const attrRe = /([^\s=/>"']+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
    let am;
    while ((am = attrRe.exec(attrs)) !== null) {
      if (am[1] && am[1] !== '/') el.setAttribute(am[1], am[2] ?? am[3] ?? am[4] ?? '');
    }
    if (openTag === 'meta' || openTag === 'link') {
      doc.head.appendChild(el);
      continue;
    }
    stack[stack.length - 1].appendChild(el);
    if (!m[4] && !voidTags.has(openTag)) stack.push(el);
  }
  if (last < stripped.length) {
    stack[stack.length - 1].appendChild(doc.createTextNode(stripped.slice(last)));
  }
  return doc;
}

class MockDOMParser {
  parseFromString(html) { return parseHTMLIntoDoc(html); }
}

const doc = new MockDocument();
doc.documentElement.setAttribute('data-sdspa', '');
doc.documentElement.setAttribute('data-sdspa-layout', 'app');
doc.documentElement.setAttribute('data-sdspa-version', 'v1.0.0');

// Initial SSR starts anonymous ("") before first authenticated navigation
const epochMeta = doc.createElement('meta');
epochMeta.setAttribute('name', 'sdspa-epoch');
epochMeta.setAttribute('content', '');
doc.head.appendChild(epochMeta);

const mainOutlet = doc.createElement('main');
mainOutlet.setAttribute('data-sdspa-outlet', 'main');
const initLive = doc.createElement('div');
initLive.setAttribute('data-live-id', 'initial-live');
mainOutlet.appendChild(initLive);
const origPerm = doc.createElement('div');
origPerm.id = 'perm-shell';
origPerm.setAttribute('data-sdspa-permanent', 'perm-shell');
const origPermLive = doc.createElement('span');
origPermLive.setAttribute('data-live-id', 'perm-live');
origPerm.appendChild(origPermLive);
mainOutlet.appendChild(origPerm);
doc.body.appendChild(mainOutlet);

const assignedUrls = [];
let locUrl = new URL(baseURL + '/');
const locationObj = {
  get href() { return locUrl.href; },
  get origin() { return locUrl.origin; },
  get pathname() { return locUrl.pathname; },
  get search() { return locUrl.search; },
  get hash() { return locUrl.hash; },
  assign(u) { assignedUrls.push(u); locUrl = new URL(u, locUrl.href); },
  replace(u) { assignedUrls.push(u); locUrl = new URL(u, locUrl.href); },
};

const historyObj = {
  state: null,
  pushState(st, _t, u) { this.state = st; if (u) locUrl = new URL(u, locUrl.href); },
  replaceState(st, _t, u) { this.state = st; if (u) locUrl = new URL(u, locUrl.href); },
};

const liveUnmountedIds = [];
const uviewDisposedTags = [];

const win = {
  document: doc,
  location: locationObj,
  history: historyObj,
  DOMParser: MockDOMParser,
  CustomEvent,
  navigator: {},
  scrollX: 0,
  scrollY: 0,
  scrollTo() {},
  addEventListener() {},
  RawGoLive: {
    unmountSubtree(el) {
      const nodes = [
        ...(el.hasAttribute?.('data-live-id') ? [el] : []),
        ...(el.querySelectorAll ? el.querySelectorAll('[data-live-id]') : []),
      ];
      for (const n of nodes) liveUnmountedIds.push(n.getAttribute('data-live-id'));
    },
    scan() {},
  },
  RawGoUniversalView: {
    disposeSubtree(el) {
      uviewDisposedTags.push(el.tagName);
      if (el.querySelector('[data-sdspa-permanent]')) {
        throw new Error('permanent element leaked into disposeSubtree!');
      }
    },
  },
};

globalThis.window = win;
globalThis.document = doc;
globalThis.DOMParser = MockDOMParser;

// Evaluate ClientJS in global scope
(0, eval)(clientJS);

const api = win.RawGoSDSPA;
if (!api) throw new Error('window.RawGoSDSPA did not mount');

// 1. Navigate to /dashboard (transitions "" -> "epoch-alice", tears down initial-live, skips perm-live!)
await api.navigate('/dashboard');
if (!liveUnmountedIds.includes('initial-live')) {
  throw new Error('expected initial-live to be unmounted on swap: ' + JSON.stringify(liveUnmountedIds));
}
if (liveUnmountedIds.includes('perm-live')) {
  throw new Error('expected permanent perm-live NOT to be unmounted: ' + JSON.stringify(liveUnmountedIds));
}
if (uviewDisposedTags.length === 0) {
  throw new Error('expected RawGoUniversalView.disposeSubtree to be called');
}
if (doc.getElementById('perm-shell') !== origPerm) {
  throw new Error('expected [data-sdspa-permanent] identity to survive outlet swap');
}

const st1 = api.stats();
if (st1.sessionEpoch !== 'epoch-alice') {
  throw new Error('expected sessionEpoch=epoch-alice, got ' + st1.sessionEpoch);
}
if (!st1.cacheKeys.includes('epoch-alice|app|/dashboard')) {
  throw new Error('expected epoch-scoped cache key epoch-alice|app|/dashboard, got ' + JSON.stringify(st1.cacheKeys));
}

// 2. Navigate to /public -> stashes [data-sdspa-keep-alive="secret-panel"] into keepAliveCache
await api.navigate('/public');
if (api.stats().keepAliveViews !== 1) {
  throw new Error('expected keepAliveViews=1 after leaving /dashboard, got ' + api.stats().keepAliveViews);
}

// Revisit /dashboard under epoch-alice -> cache hit!
const cacheRes = await api.navigate('/dashboard');
if (!cacheRes || !cacheRes.cached) {
  throw new Error('expected cached hit for /dashboard under epoch-alice');
}

// Leave to /public again so secret-panel is back in keepAliveCache
await api.navigate('/public');
if (api.stats().keepAliveViews !== 1) {
  throw new Error('expected keepAliveViews=1 before epoch switch');
}

// 3. Switch account to epoch-bob -> MUST flush navCache AND keepAliveCache (and unmount ka-live-epoch-alice!)
await api.navigate('/switch-bob');
const stBob = api.stats();
if (stBob.sessionEpoch !== 'epoch-bob') {
  throw new Error('expected sessionEpoch=epoch-bob, got ' + stBob.sessionEpoch);
}
if (stBob.keepAliveViews !== 0) {
  throw new Error('expected keepAliveCache to be purged on epoch switch, got ' + stBob.keepAliveViews);
}
if (!liveUnmountedIds.includes('ka-live-epoch-alice')) {
  throw new Error('expected evicted keep-alive Live component ka-live-epoch-alice to be unmounted: ' + JSON.stringify(liveUnmountedIds));
}
if (stBob.cacheEntries !== 0) {
  throw new Error('expected navCache flushed on epoch switch + no-store response, got ' + stBob.cacheEntries);
}

// Navigating to /dashboard under epoch-bob MUST fetch fresh Bob content, never Alice's!
const bobDash = await api.navigate('/dashboard');
if (!bobDash || bobDash.cached || !doc.querySelector('h1').textContent.includes('epoch-bob')) {
  throw new Error('expected fresh epoch-bob dashboard, got ' + doc.querySelector('h1')?.textContent);
}

// 4. 401 Unauthorized flushes navCache & keepAliveCache
await api.navigate('/public');
await api.navigate('/unauthorized');
if (api.stats().cacheEntries !== 0 || api.stats().keepAliveViews !== 0) {
  throw new Error('expected 401 response to purge navCache and keepAliveCache');
}

// 5. Interrupted navigation sequence: slow nav #1 superseded by fast nav #2
const pSlow = api.navigate('/slow');
await new Promise((r) => setTimeout(r, 15));
const pFast = api.navigate('/fast');
const [resSlow, resFast] = await Promise.all([pSlow, pFast]);
await new Promise((r) => setTimeout(r, 140));
if (resSlow !== null) {
  throw new Error('expected superseded slow navigation to resolve to null');
}
if (!resFast || doc.querySelector('h1')?.textContent !== 'Fast Route Winner' || api.stats().url !== '/fast') {
  throw new Error('expected fast navigation to win deterministically, got h1=' + doc.querySelector('h1')?.textContent);
}

// 6. Version skew fallback triggers window.location.assign and clears cache
await api.navigate('/v2-deploy');
if (!api.stats().versionDrifted || assignedUrls.length !== 1 || !assignedUrls[0].endsWith('/v2-deploy')) {
  throw new Error('expected version skew to fall back to location.assign(/v2-deploy), got ' + JSON.stringify({ drifted: api.stats().versionDrifted, assignedUrls }));
}

console.log(JSON.stringify({ ok: true }));
`

	cmd := exec.Command("node", "--input-type=module", "-e", nodeHarness, ClientJS, srv.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ClientJS Upgrade 5 Node verification failed: %v\nOutput:\n%s", err, string(out))
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &parsed); err != nil || parsed["ok"] != true {
		t.Fatalf("unexpected Node output: %s", string(out))
	}
	if hits := dashboardHits.Load(); hits != 2 {
		t.Fatalf("expected /dashboard to be hit exactly twice (once for epoch-alice, once for epoch-bob), got %d", hits)
	}
	if s1, _ := slowSeqSeen.Load().(string); s1 == "" {
		t.Fatalf("expected /slow to receive X-RawGo-SPA-Seq header")
	}
	if s2, _ := fastSeqSeen.Load().(string); s2 == "" {
		t.Fatalf("expected /fast to receive X-RawGo-SPA-Seq header")
	}
}
