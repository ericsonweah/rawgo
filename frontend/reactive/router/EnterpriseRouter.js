
'use strict';

import { EventBus } from '../internal/EventBus.js';
import { deferred, stableStringify, throwIfAborted } from '../internal/utils.js';
import { signal } from '../libs/reactivity.js';
import { RadixRouteTable } from './RadixRouteTable.js';
import { RouteDefinition } from './RouteDefinition.js';
import { RouteBuilder } from './RouteBuilder.js';
import { NavigationTransaction } from './NavigationTransaction.js';
import { ComponentInstance } from '../components/ComponentInstance.js';

export class EnterpriseRouter extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 500, errorHandler: options.onError });
    this.runtime = options.runtime || null; this.base = options.base || '/'; this.mode = options.mode || 'history'; this.outlet = options.outlet || null;
    this.table = new RadixRouteTable(options.routes || []); this.middleware = [...(options.middleware || [])]; this.beforeEachHooks = []; this.afterEachHooks = [];
    this.current = signal(null, { name: options.signalName || `router:${this.runtime?.id || 'default'}` }); this.status = signal('idle');
    this.activeNavigation = null; this.currentScope = null; this.currentComponent = null; this.currentAssetOwner = null; this.prefetchCache = new Map(); this.keepAlive = new Map(); this.maxKeepAlive = Math.max(1, Number(options.maxKeepAlive) || 10); this._pendingComponents = new Set(); this.closed = false; this.started = false;
    this.serverSpa = options.serverSpa || null; this.render = options.render || null; this.notFound = options.notFound ? (options.notFound instanceof RouteDefinition ? options.notFound : new RouteDefinition({ path: '*', ...options.notFound })) : null; this.errorBoundary = options.errorBoundary || null;
    if (this.runtime) { this.runtime.router = this; this.runtime.provide('router', this); }
  }
  get keepAliveCache() { return this.keepAlive; }
  add(input, component = null) { const route = input instanceof RouteBuilder ? input.build() : this.table.add(typeof input === 'string' ? { path: input, component } : input); if (input instanceof RouteBuilder) this.table.add(route); return route; }
  group(options, callback) {
    const routes = []; const api = { route: (path, component) => { const builder = new RouteBuilder({ path: `${options.prefix || ''}${path}`, component, middleware: options.middleware, meta: options.meta }); routes.push(builder); return builder; } };
    callback(api); for (const builder of routes) this.add(builder); return this;
  }
  beforeEach(fn) { return registerHook(this.beforeEachHooks, fn); }
  afterEach(fn) { return registerHook(this.afterEachHooks, fn); }
  use(fn) { this.middleware.push(fn); return this; }
  match(url) { const loc = typeof location !== 'undefined' ? location : (typeof window !== 'undefined' ? window.location : null); const base = loc?.origin || 'http://rawnode.local'; return this.table.match(new URL(String(url), base)); }
  url(name, params, query) { return this.table.url(name, params, query); }

  async start(options = {}) {
    if (this.closed) throw new Error('Router is closed.');
    if (this.started) return this; this.started = true;
    if (typeof window !== 'undefined') {
      this._onPopState = () => {
        const loc = typeof location !== 'undefined' ? location : window.location;
        void this.navigate(loc?.href || '/', { source: 'popstate', replace: true, history: false }).catch(() => {});
      };
      window.addEventListener('popstate', this._onPopState);
      this._onClick = (event) => this._captureClick(event); document.addEventListener('click', this._onClick, true);
      this._onIntent = (event) => this._captureIntent(event); document.addEventListener('pointerover', this._onIntent, { passive: true, capture: true }); document.addEventListener('focusin', this._onIntent, true);
    }
    const loc = typeof location !== 'undefined' ? location : (typeof window !== 'undefined' ? window.location : null);
    const initial = options.url || loc?.href || '/';
    if (options.navigate !== false) await this.navigate(initial, { source: 'start', replace: true, history: false });
    return this;
  }
  _captureClick(event) {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    const anchor = event.target?.closest?.('a[href]'); if (!anchor || anchor.target && anchor.target !== '_self' || anchor.hasAttribute('download') || anchor.dataset.router === 'false') return;
    const url = new URL(anchor.href, location.href); if (url.origin !== location.origin) return; event.preventDefault(); void this.navigate(url.href, { source: 'link', replace: anchor.dataset.replace === 'true' });
  }
  _captureIntent(event) { const anchor = event.target?.closest?.('a[href]'); if (!anchor) return; const url = new URL(anchor.href, location.href); if (url.origin === location.origin) void this.prefetch(url.href).catch(() => {}); }

  async navigate(target, options = {}) {
    if (this.closed) throw new Error('Router is closed.');
    if (this.activeNavigation?.state === 'pending') this.activeNavigation.abort(new Error('Navigation superseded by a newer request.'));
    const transaction = new NavigationTransaction(this, target, options); this.activeNavigation = transaction; this.status.set('navigating'); this.emit('navigation:start', transaction);
    const trace = this.runtime?.traces?.start?.('router.navigation', { attributes: { navigationId: transaction.id, target: String(target) } });
    try {
      transaction.setPhase('match');
      let match = this.match(target);
      if (!match && this.serverSpa?.enabled) return await this._navigateServerSpa(transaction, target, options, trace);
      if (!match) { if (this.notFound) match = { route: this.notFound, chain: [this.notFound], params: {}, query: {}, url: new URL(String(target), 'http://rawnode.local') }; else throw Object.assign(new Error(`No route matched ${target}`), { code: 'ROUTER_NOT_FOUND' }); }
      transaction.match = match;
      const context = this._context(transaction, match, options);
      transaction.setPhase('leave-guards'); await this._runLeaveGuards(context);
      transaction.setPhase('guards'); await this._runGuards(context);
      transaction.setPhase('middleware'); await runMiddleware([...this.middleware, ...match.route.middleware], context);
      transaction.setPhase('scope'); transaction.scope = this.runtime?.scope?.('navigation', { id: transaction.id, signal: transaction.signal });
      transaction.setPhase('assets');
      if (this.runtime?.assets?.begin) { transaction.assetTransaction = this.runtime.assets.begin({ owner: transaction.id, previousOwner: this.currentAssetOwner, signal: transaction.signal, context }); transaction.assetTransaction.plan(match.route.assets); await transaction.assetTransaction.preload(); await transaction.assetTransaction.acquire(); }
      transaction.setPhase('loader');
      let cached = this._cachedPrefetch(cacheKey(match));
      if (cached?.promise) cached = await abortable(cached.promise, transaction.signal);
      transaction.assertCurrent();
      transaction.data = cached && Object.hasOwn(cached, 'data') ? cached.data : (match.route.loader ? await match.route.loader(context) : null);
      transaction.assertCurrent(); context.data = transaction.data;
      transaction.setPhase('render'); const rendered = await this._renderMatch(context); transaction.assertCurrent();
      transaction.setPhase('head'); const head = await match.route.resolveHead(context); transaction.assertCurrent();
      // Acquire the new owner first. Previous ownership is released only after the
      // navigation is committed, including when the next route has no assets.
      transaction.setPhase('commit'); await transaction.assetTransaction?.commit?.({ releasePrevious: false }); transaction.assertCurrent();
      const hist = typeof history !== 'undefined' ? history : (typeof window !== 'undefined' ? window.history : null);
      transaction.setPhase('history'); if (options.history !== false && hist) hist[transaction.replace ? 'replaceState' : 'pushState'](options.state || {}, '', match.url.pathname + match.url.search + match.url.hash);
      if (head) this.runtime?.assets?.head?.apply?.(head, transaction.id);
      const retire = rendered?.apply?.();
      const previousScope = this.currentScope, previousOwner = this.currentAssetOwner;
      this.currentScope = transaction.scope; this.currentAssetOwner = transaction.id;
      transaction.commit(); this.current.set({ ...match, path: match.url.pathname, data: transaction.data, navigationId: transaction.id, state: options.state || null });
      const result = this.current();
      try {
        await this._retirePrevious(retire, previousScope, previousOwner);
        await this._after(context);
      } finally {
        if (this.activeNavigation === transaction) { this._applyScroll(match.route.scroll, options); this.status.set('idle'); }
      }
      this.emit('navigation:complete', transaction, context); trace?.end('ok', { route: match.route.name || match.route.path }); return result;
    } catch (error) {
      if (transaction.state !== 'committed') {
        const cleanupErrors = [];
        try { await transaction.rollback(); } catch (cleanupError) { cleanupErrors.push(cleanupError); }
        try { await this._releaseOwner(transaction.id); } catch (cleanupError) { cleanupErrors.push(cleanupError); }
        if (cleanupErrors.length) error = new AggregateError([error, ...cleanupErrors], 'Navigation and cleanup failed.', { cause: error });
        const hist = typeof history !== 'undefined' ? history : (typeof window !== 'undefined' ? window.history : null);
        if (options.source === 'popstate' && this.activeNavigation === transaction && this.current()?.url && typeof hist?.replaceState === 'function') {
          const currentUrl = this.current().url;
          try { hist.replaceState(this.current().state || {}, '', currentUrl.pathname + currentUrl.search + currentUrl.hash); } catch {}
        }
      }
      if (this.activeNavigation === transaction) this.status.set(transaction.signal.aborted ? 'idle' : 'error');
      trace?.end(transaction.signal.aborted ? 'aborted' : 'error', { message: error?.message });
      if (transaction.signal.aborted) { this.emit('navigation:aborted', transaction, error); return null; }
      this.emit('navigation:error', error, transaction); if (this.errorBoundary) return this.errorBoundary(error, { router: this, transaction }); if (transaction.match?.route?.errorBoundary) return transaction.match.route.errorBoundary(error, this._context(transaction, transaction.match, options)); throw error;
    } finally { if (this.activeNavigation === transaction) this.activeNavigation = null; }
  }

  _context(transaction, match, options) { return { router: this, runtime: this.runtime, transaction, signal: transaction.signal, route: match.route, chain: match.chain, params: match.params, query: match.query, url: match.url, from: this.current(), data: transaction.data, options, redirect: (to, opts = {}) => this.navigate(to, { ...opts, source: 'redirect', replace: true }) }; }
  async _runLeaveGuards(context) { const current = this.current(); if (!current?.chain) return; for (const route of [...current.chain].reverse()) for (const guard of route.beforeLeave || []) await evaluateGuard(guard, context); }
  async _runGuards(context) { for (const guard of this.beforeEachHooks) await evaluateGuard(guard, context); for (const route of context.chain) for (const guard of route.beforeEnter || []) await evaluateGuard(guard, context); }
  async _after(context) { for (const hook of this.afterEachHooks) await hook(context); }

  async _renderMatch(context) {
    const route = context.route, doc = globalThis.document;
    const outlet = typeof this.outlet === 'string' ? doc?.querySelector?.(this.outlet) : this.outlet;
    // Custom renderers retain their outlet contract and must observe context.signal
    // before mutating it after an await. Built-in rendering stages off-document.
    if (this.render) { await this.render(context, outlet); return null; }
    if (!outlet || !doc) return null;
    const stage = doc.createElement('div'); let instance = null, stopCancellation = null;
    if (route.pending && context.transaction.data instanceof Promise) stage.replaceChildren(normalizeNode(route.pending));
    if (route.component) {
      const key = route.name || route.path;
      instance = route.keepAlive ? this.keepAlive.get(key) : null;
      if (instance) this.keepAlive.delete(key);
      else instance = new ComponentInstance(route.component, { runtime: this.runtime });
      this._pendingComponents.add(instance);
      const cancel = () => { void instance.close().catch(error => this.emit('navigation:cleanup-error', error, context.transaction)); };
      stopCancellation = () => { context.signal.removeEventListener('abort', cancel); this._pendingComponents.delete(instance); };
      if (context.signal.aborted) cancel(); else context.signal.addEventListener('abort', cancel, { once: true });
      context.transaction.defer(async () => { stopCancellation(); await instance.close(); });
      if (instance.status === 'created') await instance.mount(stage, { route: context, data: context.data });
      else {
        instance.target = stage;
        instance.renderTarget = instance.shadowRoot || stage;
        await instance.update({ route: context, data: context.data });
        await instance.definition?.lifecycle?.activated?.(instance._context());
      }
    } else {
      const value = typeof route.view === 'function' ? await route.view(context) : route.view;
      context.transaction.assertCurrent(); renderValue(stage, value);
    }
    context.transaction.assertCurrent();
    return { apply: () => { stopCancellation?.(); return this._installRender(outlet, stage, instance); } };
  }

  _installRender(outlet, stage, instance = null) {
    const previous = this.currentComponent, previousRoute = this.current()?.route;
    const retired = [];
    if (previous) {
      // Keep a retiring component's asynchronous cleanup away from the new DOM.
      const parking = globalThis.document.createElement('div'); parking.replaceChildren(...outlet.childNodes); previous.target = parking; if (!previous.shadowRoot) previous.renderTarget = parking;
      if (previousRoute?.keepAlive) {
        const key = previousRoute.name || previousRoute.path, displaced = this.keepAlive.get(key);
        if (displaced && displaced !== previous) retired.push(displaced);
        if (!this.keepAlive.has(key) && this.keepAlive.size >= this.maxKeepAlive) {
          const oldestKey = this.keepAlive.keys().next().value;
          const evicted = this.keepAlive.get(oldestKey);
          this.keepAlive.delete(oldestKey);
          if (evicted && evicted !== previous) retired.push(evicted);
        }
        try { previous.definition?.lifecycle?.deactivated?.(previous._context()); } catch {}
        this.keepAlive.set(key, previous);
      } else retired.push(previous);
    }
    outlet.replaceChildren(...stage.childNodes);
    if (instance) { instance.target = outlet; if (!instance.shadowRoot) instance.renderTarget = outlet; }
    this.currentComponent = instance;
    return async () => {
      const results = await Promise.allSettled(retired.map(component => component.close()));
      const errors = results.filter(result => result.status === 'rejected').map(result => result.reason);
      if (errors.length) throw new AggregateError(errors, 'Previous route components did not close cleanly.');
    };
  }

  _cachedPrefetch(key) {
    const cached = this.prefetchCache.get(key);
    if (cached?.expiresAt && cached.expiresAt <= Date.now()) { this.prefetchCache.delete(key); return null; }
    return cached;
  }

  async prefetch(target, options = {}) {
    if (this.closed) throw new Error('Router is closed.');
    throwIfAborted(options.signal);
    const match = this.match(target); if (!match || match.route.prefetch.mode === false || match.route.prefetch.mode === 'none') return null;
    const key = cacheKey(match), existing = this._cachedPrefetch(key);
    if (existing) return existing.promise ? abortable(existing.promise, options.signal) : existing;
    const controller = new AbortController();
    const abort = () => controller.abort(options.signal.reason);
    options.signal?.addEventListener('abort', abort, { once: true });
    const context = this._context({ id: `prefetch:${key}`, signal: controller.signal, assertCurrent() { throwIfAborted(controller.signal); } }, match, { ...options, prefetch: true });
    const pending = { controller, createdAt: Date.now(), promise: null };
    this.prefetchCache.set(key, pending);
    const work = (async () => {
      if (match.route.assets.length && this.runtime?.assets) {
        const tx = this.runtime.assets.begin({ owner: `prefetch:${key}`, signal: controller.signal });
        try { tx.plan(match.route.assets); await abortable(tx.preload(), controller.signal); } finally { await tx.rollback(); }
      }
      throwIfAborted(controller.signal);
      const data = match.route.loader ? await abortable(match.route.loader(context), controller.signal) : null;
      throwIfAborted(controller.signal);
      if (this.closed) throw new Error('Router is closed.');
      const createdAt = Date.now(), entry = { data, createdAt, expiresAt: match.route.cache.ttlMs ? createdAt + match.route.cache.ttlMs : 0 };
      if (this.prefetchCache.get(key) === pending) this.prefetchCache.set(key, entry);
      return entry;
    })();
    pending.promise = work;
    try { return await work; }
    catch (error) { if (this.prefetchCache.get(key) === pending) this.prefetchCache.delete(key); throw error; }
    finally { options.signal?.removeEventListener('abort', abort); }
  }

  async _releaseOwner(owner) {
    if (!owner) return;
    const errors = [];
    try { await this.runtime?.assets?.release?.(owner); } catch (error) { errors.push(error); }
    try { await this.runtime?.assets?.head?.release?.(owner); } catch (error) { errors.push(error); }
    if (errors.length === 1) throw errors[0];
    if (errors.length > 1) throw new AggregateError(errors, `Navigation owner ${owner} failed to release.`);
  }

  async _retirePrevious(retire, scope, owner) {
    const errors = [];
    for (const cleanup of [retire, () => { if (scope && scope !== this.currentScope) return scope.close?.(); }, () => this._releaseOwner(owner)]) {
      try { await cleanup?.(); } catch (error) { errors.push(error); }
    }
    if (errors.length === 1) throw errors[0];
    if (errors.length > 1) throw new AggregateError(errors, 'Previous route cleanup failed.');
  }

  async _navigateServerSpa(transaction, target, options, trace) {
    if (!globalThis.document || typeof globalThis.DOMParser !== 'function') throw Object.assign(new Error('Server-SPA navigation requires a browser document and DOMParser.'), { code: 'ROUTER_BROWSER_REQUIRED' });
    const url = new URL(String(target), globalThis.location?.href || 'http://rawnode.local/');
    const route = new RouteDefinition({ path: url.pathname });
    const match = { route, chain: [], params: {}, query: Object.fromEntries(url.searchParams), url };
    transaction.match = match; const context = this._context(transaction, match, options);
    transaction.setPhase('leave-guards'); await this._runLeaveGuards(context);
    transaction.setPhase('guards'); await this._runGuards(context);
    transaction.setPhase('middleware'); await runMiddleware(this.middleware, context);
    transaction.setPhase('scope'); transaction.scope = this.runtime?.scope?.('navigation', { id: transaction.id, signal: transaction.signal });
    transaction.setPhase('server-spa:fetch');
    const transportUrl = new URL(url); transportUrl.searchParams.set(this.serverSpa.queryParam || '__raw_spa_mode', '1');
    const response = await fetch(transportUrl, { signal: transaction.signal, headers: { [this.serverSpa.header || 'X-RawNode-SPA']: '1', Accept: 'text/html' } });
    if (!response.ok) throw new Error(`SPA response failed (${response.status})`);
    const html = await response.text(); transaction.assertCurrent();
    const doc = new DOMParser().parseFromString(html, 'text/html');
    const outlet = typeof this.outlet === 'string' ? document.querySelector(this.outlet) : this.outlet;
    const selector = this.serverSpa.selector || (typeof this.outlet === 'string' ? this.outlet : '#app');
    const incoming = doc.querySelector(selector); if (!outlet || !incoming) throw new Error(`SPA outlet not found: ${selector}`);
    const assetTemplate = doc.querySelector('template[data-rn-assets]'); let assets = [];
    if (assetTemplate) { try { assets = JSON.parse(assetTemplate.innerHTML); } catch {} }
    transaction.setPhase('server-spa:assets');
    if (this.runtime?.assets?.begin) { transaction.assetTransaction = this.runtime.assets.begin({ owner: transaction.id, previousOwner: this.currentAssetOwner, signal: transaction.signal, context }); transaction.assetTransaction.plan(assets); await transaction.assetTransaction.preload(); await transaction.assetTransaction.acquire(); }
    transaction.setPhase('server-spa:render');
    const stage = document.createElement('div'); stage.replaceChildren(...[...incoming.childNodes].map(node => document.importNode(node, true)));
    transaction.setPhase('server-spa:commit'); await transaction.assetTransaction?.commit?.({ releasePrevious: false }); transaction.assertCurrent();
    if (options.history !== false && typeof history !== 'undefined') history[transaction.replace ? 'replaceState' : 'pushState'](options.state || {}, '', url.pathname + url.search + url.hash);
    const retire = this._installRender(outlet, stage);
    document.title = doc.title || document.title;
    const previousScope = this.currentScope, previousOwner = this.currentAssetOwner;
    this.currentScope = transaction.scope; this.currentAssetOwner = transaction.id;
    transaction.commit(); this.current.set({ ...match, data: null, navigationId: transaction.id, state: options.state || null, serverSpa: true });
    const result = this.current();
    try {
      await this._retirePrevious(retire, previousScope, previousOwner);
      await this._after(context);
    } finally { if (this.activeNavigation === transaction) { this._applyScroll(route.scroll, options); this.status.set('idle'); } }
    this.emit('navigation:complete', transaction, context); trace?.end('ok', { serverSpa: true }); return result;
  }

  _applyScroll(policy, options) { if (typeof window === 'undefined' || options.scroll === false) return; if (policy === 'preserve') return; if (typeof policy === 'function') return policy(this.current()); if (policy && typeof policy === 'object') return window.scrollTo(policy); window.scrollTo({ top: 0, left: 0, behavior: policy === 'smooth' ? 'smooth' : 'auto' }); }
  snapshot() { return { started: this.started, closed: this.closed, status: this.status(), current: this.current(), activeNavigation: this.activeNavigation?.snapshot() || null, routes: this.table.snapshot(), prefetchEntries: this.prefetchCache.size, keepAlive: this.keepAlive.size }; }
  close() {
    if (this._closePromise) return this._closePromise;
    // Navigation abort listeners may reenter close before _close first awaits.
    const pending = deferred(); this._closePromise = pending.promise;
    void this._close().then(pending.resolve, pending.reject);
    return this._closePromise;
  }
  async _close() {
    this.closed = true; this.started = false;
    if (this.activeNavigation?.state === 'pending') this.activeNavigation.abort(new Error('Router closed.'));
    for (const entry of this.prefetchCache.values()) entry.controller?.abort(new Error('Router closed.'));
    this.prefetchCache.clear();
    if (typeof window !== 'undefined') { window.removeEventListener('popstate', this._onPopState); document.removeEventListener('click', this._onClick, true); document.removeEventListener('pointerover', this._onIntent, true); document.removeEventListener('focusin', this._onIntent, true); }
    const components = new Set([this.currentComponent, ...this.keepAlive.values(), ...this._pendingComponents].filter(Boolean));
    this.currentComponent = null; this.keepAlive.clear(); this._pendingComponents.clear();
    const errors = [];
    for (const close of [...components].map(component => () => component.close()).concat([() => this.currentScope?.close?.(), () => this._releaseOwner(this.currentAssetOwner)])) {
      try { await close(); } catch (error) { errors.push(error); }
    }
    this.currentScope = null; this.currentAssetOwner = null; this.beforeEachHooks.length = 0; this.afterEachHooks.length = 0;
    this.status.set('idle'); super.close();
    if (errors.length) throw new AggregateError(errors, 'Router did not close cleanly.');
  }
}

function registerHook(hooks, fn) {
  if (typeof fn !== 'function') throw new TypeError('Router hook must be a function.');
  hooks.push(fn); let active = true;
  return () => { if (!active) return; active = false; const index = hooks.indexOf(fn); if (index !== -1) hooks.splice(index, 1); };
}
function abortable(value, signal) {
  if (!signal) return Promise.resolve(value);
  return new Promise((resolve, reject) => {
    const abort = () => { signal.removeEventListener('abort', abort); reject(signal.reason || new Error('Operation aborted.')); };
    const settle = fn => result => { signal.removeEventListener('abort', abort); fn(result); };
    Promise.resolve(value).then(settle(resolve), settle(reject));
    if (signal.aborted) abort(); else signal.addEventListener('abort', abort, { once: true });
  });
}

async function evaluateGuard(guard, context) { throwIfAborted(context.signal); const result = await guard(context); if (result === false) throw Object.assign(new Error('Navigation blocked by guard.'), { code: 'ROUTER_GUARD_REJECTED' }); if (typeof result === 'string' || result instanceof URL) { await context.redirect(result); throw Object.assign(new Error('Navigation redirected.'), { code: 'ROUTER_REDIRECTED' }); } }
async function runMiddleware(stack, context) { let index = -1; const dispatch = async (position) => { if (position <= index) throw new Error('Router middleware called next() more than once.'); index = position; const middleware = stack[position]; if (!middleware) return; return middleware(context, () => dispatch(position + 1)); }; return dispatch(0); }
function cacheKey(match) { return `${match.route.name || match.route.path}:${stableStringify(match.params)}:${stableStringify(match.query)}`; }
function normalizeNode(value) { if (value?.nodeType != null) return value; const node = document.createTextNode(String(value ?? '')); return node; }
function renderValue(outlet, value) { if (value?.nodeType != null) outlet.replaceChildren(value); else if (value == null) outlet.replaceChildren(); else if (typeof value === 'string' && value.trim().startsWith('<')) { const template = document.createElement('template'); template.innerHTML = value; outlet.replaceChildren(template.content.cloneNode(true)); } else outlet.textContent = String(value); return outlet; }

export function createEnterpriseRouter(options = {}) { return new EnterpriseRouter(options); }
