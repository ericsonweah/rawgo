'use strict';

import {
  AssetManager as FallbackAssetManager,
  CspPolicy as FallbackCspPolicy,
  HydrationManifest as FallbackHydrationManifest,
  ReactiveRuntime as FallbackReactiveRuntime,
  RuntimeScope as FallbackRuntimeScope,
} from './ReactiveBridge.js';
import { ClientRecoveryCoordinator, normalizeGeneration } from './ClientRecovery.js';
import { applyPartialLayoutDiff } from './OptimisticAndPrefetch.js';
import { RENDER_LIMITS, renderingError, renderHeadHtml, safeData } from './RenderContract.js';

function resolveReactive() {
  const r = globalThis.RawGo?.Reactive || globalThis.RawNode?.Reactive;
  return {
    AssetManager: r?.AssetManager || FallbackAssetManager,
    CspPolicy: r?.CspPolicy || FallbackCspPolicy,
    HydrationManifest: r?.HydrationManifest || FallbackHydrationManifest,
    ReactiveRuntime: r?.ReactiveRuntime || FallbackReactiveRuntime,
    RuntimeScope: r?.RuntimeScope || FallbackRuntimeScope,
  };
}

export class NexosBrowserRuntime {
  constructor(options = {}) {
    const { RuntimeScope } = resolveReactive();
    this.document = options.document || globalThis.document || null;
    this.window = options.window || globalThis.window || globalThis;
    this.fetch = options.fetch || globalThis.fetch?.bind(globalThis) || null;
    this.moduleLoader = options.moduleLoader || ((specifier) => import(specifier));
    this.componentResolver = options.componentResolver || defaultComponentResolver;
    this.clientModuleResolver = options.clientModuleResolver || defaultClientModuleResolver;
    this.rootScope = new RuntimeScope({ name: 'nexos-browser-runtime', type: 'application' });
    this.routeScope = null;
    this.reactiveRuntime = null;
    this.currentState = null;
    this.generation = null;
    this.recovery = options.recovery instanceof ClientRecoveryCoordinator ? options.recovery : new ClientRecoveryCoordinator();
    this.cspPolicy = null;
    this.assetManager = null;
    this.hydrationManifest = null;
    this.navigationTokens = 0;
  }

  async boot(options = {}) {
    const { AssetManager, CspPolicy } = resolveReactive();
    const state = options.state || this.readEmbeddedState();
    const verified = await this.verifyStateEnvelope(state);
    this.generation = this.recovery.adopt(this.#resolveGeneration(verified, options.generation), 'boot');
    const origin = this.window?.location?.origin || options.origin || 'http://localhost';
    this.cspPolicy = new CspPolicy({
      nonce: options.nonce || this.#readNonce(),
      allowedOrigins: [origin],
      scriptOrigins: [origin],
    });
    this.assetManager = new AssetManager({
      document: this.document,
    });
    await this.#activateState(verified, { replaceMarkup: false });
    return Object.freeze({
      ok: true,
      routeId: verified.routeId,
      mode: verified.mode,
      buildId: verified.buildId,
      generation: this.generation,
      hydratedIslands: verified.islands.length,
    });
  }

  readEmbeddedState() {
    const node = this.document?.querySelector?.('#nexos-state');
    if (!node) throw renderingError('NEXOS_STATE_ENVELOPE_MISSING', 'Missing #nexos-state script envelope.');
    const raw = String(node.textContent || '');
    if (byteLengthUtf8(raw) > RENDER_LIMITS.maxStateBytes) {
      throw renderingError('NEXOS_STATE_BUDGET_EXCEEDED', 'Embedded state envelope exceeds the byte budget.');
    }
    return JSON.parse(raw);
  }

  async verifyStateEnvelope(envelope) {
    if (!envelope || typeof envelope !== 'object' || envelope.v !== 1 || envelope.kind !== 'nexos.route-state') {
      throw renderingError('NEXOS_STATE_ENVELOPE_INVALID', 'Invalid Nexos route-state envelope.');
    }
    if (!/^[a-f0-9]{64}$/u.test(String(envelope.buildId || '')) || !/^[a-f0-9]{64}$/u.test(String(envelope.hash || ''))) {
      throw renderingError('NEXOS_STATE_HASH_INVALID', 'Route-state envelope requires SHA-256 buildId and hash.');
    }
    if (this.currentState && envelope.buildId !== this.currentState.buildId) {
      throw renderingError('NEXOS_NAVIGATION_BUILD_MISMATCH', 'Navigation response belongs to another build.');
    }
    if (envelope.generation !== undefined) {
      const nextGen = normalizeGeneration({ ...envelope.generation, buildId: envelope.generation.buildId || envelope.buildId });
      if (this.generation) {
        if (nextGen.buildId !== this.generation.buildId) throw renderingError('NEXOS_BUILD_MISMATCH', 'Route state build differs from active generation.');
        if (nextGen.epoch !== this.generation.epoch) throw renderingError('NEXOS_RECOVERY_EPOCH_MISMATCH', 'Route state epoch differs from active generation.');
        if (nextGen.runtimeId !== this.generation.runtimeId) throw renderingError('NEXOS_RUNTIME_GENERATION_STALE', 'Route state runtime generation differs from active generation.');
      }
    }
    const payload = safeData({
      v: envelope.v,
      kind: envelope.kind,
      buildId: envelope.buildId,
      routeId: String(envelope.routeId || ''),
      pathname: String(envelope.pathname || '/'),
      mode: String(envelope.mode || 'server'),
      params: envelope.params || {},
      loaderData: envelope.loaderData ?? null,
      head: envelope.head || { title: 'NexosJS', canonical: null, meta: [] },
      clientRoot: envelope.clientRoot || null,
      islands: Array.isArray(envelope.islands) ? envelope.islands : [],
      ...(envelope.generation !== undefined ? { generation: envelope.generation } : {}),
    });
    const actualHash = await sha256Hex(JSON.stringify(payload));
    if (actualHash !== envelope.hash) {
      throw renderingError('NEXOS_STATE_HASH_MISMATCH', 'Route-state envelope failed SHA-256 verification.');
    }
    return Object.freeze({ ...payload, hash: envelope.hash });
  }

  async navigate(pathname, options = {}) {
    const normalizedPath = normalizeNavigationPath(pathname);
    if (!this.fetch) throw renderingError('NEXOS_NAVIGATION_FETCH_MISSING', 'Browser navigation requires fetch.');
    const token = ++this.navigationTokens;
    const outlet = options.target || this.document?.querySelector?.('[data-nexos-outlet]');
    if (!outlet) throw renderingError('NEXOS_NAVIGATION_OUTLET_MISSING', 'Missing [data-nexos-outlet] container.');

    if (options.prefetchLoading === true) {
      await this.#renderLoadingIfAvailable(normalizedPath, outlet, token, options.signal);
    }

    const generation = this.recovery.assertActive(this.generation);
    const fromPath = this.currentState?.pathname || '';
    const response = await this.fetch(this.#navigationUrl(normalizedPath), {
      method: 'GET',
      headers: {
        accept: 'application/vnd.nexos.page+json',
        ...(fromPath ? { 'x-nexos-from-path': fromPath } : {}),
        ...this.recovery.headers(generation),
      },
      credentials: 'same-origin',
      signal: options.signal,
    });
    if (response.status === 204 && response.headers?.get?.('x-nexos-redirect')) {
      return await this.navigate(response.headers.get('x-nexos-redirect'), { ...options, prefetchLoading: false });
    }
    const payload = await response.json();
    if (!payload || payload.kind !== 'nexos.navigation-response') {
      if (['NEXOS_BUILD_MISMATCH', 'NEXOS_RUNTIME_GENERATION_STALE', 'NEXOS_RECOVERY_EPOCH_MISMATCH'].includes(payload?.error?.code)) {
        this.recovery.retire(generation, payload.error.code);
        await this.dispose();
      }
      throw renderingError(payload?.error?.code || 'NEXOS_NAVIGATION_PAYLOAD_INVALID', 'Invalid navigation payload.');
    }
    this.recovery.verifyResponse(response.headers, generation);
    if (token !== this.navigationTokens) {
      return Object.freeze({ ok: false, aborted: true, pathname: normalizedPath });
    }
    return await this.applyNavigationPayload(normalizedPath, payload, { ...options, outlet, status: response.status });
  }

  async applyNavigationPayload(normalizedPath, payload, options = {}) {
    if (payload.buildId !== this.currentState?.buildId) {
      throw renderingError('NEXOS_NAVIGATION_BUILD_MISMATCH', 'Navigation payload buildId does not match the active build.');
    }
    const outlet = options.outlet || options.target || this.document?.querySelector?.('[data-nexos-outlet]');
    const verified = await this.verifyStateEnvelope(payload.state);
    await this.#activateState(verified, {
      replaceMarkup: true,
      outlet,
      outletHtml: payload.outletHtml,
      headHtml: payload.headHtml,
      layoutDiff: payload.layoutDiff || null,
    });
    if (options.pushState !== false) this.window?.history?.pushState?.({ routeId: verified.routeId }, '', normalizedPath);
    return Object.freeze({
      ok: true,
      status: options.status || payload.status || 200,
      routeId: verified.routeId,
      pathname: normalizedPath,
      layoutDiff: payload.layoutDiff || null,
    });
  }

  async recover(input = {}) {
    const previous = this.generation;
    if (previous) this.recovery.retire(previous, input.reason || 'operational-recovery');
    this.generation = null;
    await this.#disposeRouteScope();
    const state = input.state || this.readEmbeddedState();
    const verified = await this.verifyStateEnvelope(state);
    this.generation = this.recovery.adopt(this.#resolveGeneration(verified, input.generation), 'recovery');
    const outlet = input.target || this.document?.querySelector?.('[data-nexos-outlet]');
    await this.#activateState(verified, {
      replaceMarkup: input.outletHtml !== undefined,
      outlet,
      outletHtml: input.outletHtml,
      headHtml: input.headHtml,
    });
    return Object.freeze({
      ok: true,
      recovered: true,
      previousGeneration: previous,
      generation: this.generation,
      routeId: verified.routeId,
      loaderData: verified.loaderData,
    });
  }

  async dispose() {
    if (this.generation) this.recovery.retire(this.generation, 'runtime-dispose');
    await this.#disposeRouteScope();
    await this.reactiveRuntime?.close?.();
    await this.rootScope.close?.();
  }

  async #activateState(state, { replaceMarkup, outlet, outletHtml, headHtml, layoutDiff }) {
    const { ReactiveRuntime, RuntimeScope } = resolveReactive();
    const target = outlet || this.document?.querySelector?.('[data-nexos-outlet]');
    const manifest = this.#createHydrationManifest(state);
    this.hydrationManifest = manifest;

    const preservedIslandIds = new Set(Array.isArray(layoutDiff?.preservedIslands) ? layoutDiff.preservedIslands : []);
    if (preservedIslandIds.size === 0) {
      await this.#disposeRouteScope();
      this.routeScope = new RuntimeScope({ name: `route:${state.routeId}`, type: 'route', parent: this.rootScope });
      this.recovery.own(() => { void this.#disposeRouteScope(); }, this.generation);
    } else if (!this.routeScope) {
      this.routeScope = new RuntimeScope({ name: `route:${state.routeId}`, type: 'route', parent: this.rootScope });
      this.recovery.own(() => { void this.#disposeRouteScope(); }, this.generation);
    }
    this.currentState = state;
    this.#writeEmbeddedState(state);
    if (replaceMarkup && target) {
      if (layoutDiff && layoutDiff.pivotLayoutId && this.document) {
        applyPartialLayoutDiff(this.document, layoutDiff);
      } else {
        this.#replaceMarkup(target, outletHtml ?? '');
      }
    }
    if (headHtml || state.head) this.#replaceHead(headHtml || renderHeadHtml(state.head), state.head);
    if (state.mode === 'client' && state.clientRoot && target) {
      await this.#mountClientRoot(state, target);
    }
    if (!this.reactiveRuntime && target) {
      this.reactiveRuntime = new ReactiveRuntime({ buildId: state.buildId });
      await this.reactiveRuntime.boot();
    }
    if (target && state.routeId) {
      target.setAttribute?.('data-nexos-route', state.routeId);
    }
    await this.#hydrateIslands(state, target, preservedIslandIds);
  }

  async #mountClientRoot(state, outlet) {
    const root = outlet.querySelector?.('[data-nexos-client-root]') || outlet;
    const mod = await this.moduleLoader(state.clientRoot.module);
    const render = this.clientModuleResolver(mod);
    const cleanup = await render({
      root,
      params: state.params,
      loaderData: state.loaderData,
      state,
      scope: this.routeScope,
    });
    if (typeof cleanup === 'function') this.routeScope.defer(cleanup, { type: 'client-root' });
  }

  #createHydrationManifest(state) {
    const { HydrationManifest } = resolveReactive();
    const manifest = new HydrationManifest({ buildId: state.buildId });
    for (const island of state.islands || []) {
      manifest.add({
        id: island.id,
        module: island.module,
        component: island.exportName || 'default',
        selector: island.selector || `[data-nexos-island="${island.id}"]`,
        policy: island.policy || 'immediate',
        props: island.props || {},
        dependencies: [],
        metadata: { exportName: island.exportName || 'default', assets: island.assets || [] },
      });
    }
    return manifest;
  }

  async #hydrateIslands(state, outlet, preservedIslandIds = new Set()) {
    const scope = this.routeScope;
    const root = outlet || this.document;
    for (const island of state.islands || []) {
      if (preservedIslandIds.has(island.id)) continue;
      const selector = island.selector || `[data-nexos-island="${island.id}"]`;
      const target = root?.querySelector?.(selector) || this.document?.querySelector?.(selector);
      if (!target) continue;
      const mountIsland = async () => {
        if (!scope || scope.state !== 'active') return;
        const mod = await this.moduleLoader(island.module);
        if (scope.state !== 'active') return;
        const fn = this.componentResolver(mod, island, state);
        const cleanup = await fn(target, island.props || {});
        if (typeof cleanup === 'function' && scope.state === 'active') {
          scope.defer(cleanup, { type: 'island', id: island.id });
        }
        target.setAttribute?.('data-nexos-hydrated', 'true');
      };
      const policy = island.policy || 'immediate';
      if (policy === 'idle' && typeof this.window?.requestIdleCallback === 'function') {
        const handle = this.window.requestIdleCallback(() => { void mountIsland(); });
        scope.defer(() => this.window?.cancelIdleCallback?.(handle), { type: 'idle-island' });
      } else if (policy === 'visible' && typeof this.window?.IntersectionObserver === 'function') {
        const obs = new this.window.IntersectionObserver((entries) => {
          if (entries.some((e) => e.isIntersecting)) {
            obs.disconnect();
            void mountIsland();
          }
        });
        obs.observe(target);
        scope.defer(() => obs.disconnect(), { type: 'visible-island' });
      } else {
        await mountIsland();
      }
    }
  }

  async #renderLoadingIfAvailable(pathname, outlet, token, signal) {
    const generation = this.recovery.assertActive(this.generation);
    const res = await this.fetch(this.#navigationUrl(pathname), {
      method: 'GET',
      headers: { accept: 'application/vnd.nexos.loading+json', ...this.recovery.headers(generation) },
      credentials: 'same-origin',
      signal,
    });
    if (!res.ok || token !== this.navigationTokens) return;
    this.recovery.verifyResponse(res.headers, generation);
    const payload = await res.json();
    if (payload?.kind === 'nexos.loading-response' && typeof payload.html === 'string') {
      this.#replaceMarkup(outlet, payload.html);
    }
  }

  async #disposeRouteScope() {
    const scope = this.routeScope;
    this.routeScope = null;
    if (scope && scope.state === 'active') {
      try {
        await scope.close();
      } catch {
        // Ignore cleanup errors during route scope disposal
      }
    }
  }

  #replaceMarkup(target, html) {
    target.innerHTML = String(html ?? '');
  }

  #replaceHead(headHtml, head) {
    if (this.document && head?.title) this.document.title = head.title;
    const headEl = this.document?.head || this.document?.querySelector?.('head');
    if (headEl && typeof headHtml === 'string') headEl.innerHTML = headHtml;
  }

  #writeEmbeddedState(state) {
    const node = this.document?.querySelector?.('#nexos-state');
    if (node) node.textContent = JSON.stringify(state);
  }

  #readNonce() {
    return this.document?.querySelector?.('#nexos-state')?.getAttribute?.('nonce') || null;
  }

  #navigationUrl(pathname) {
    const base = this.window?.location?.origin || 'http://localhost';
    return new URL(pathname, base).toString();
  }

  #resolveGeneration(state, explicit) {
    if (explicit) return normalizeGeneration({ ...explicit, buildId: explicit.buildId || state.buildId });
    if (state.generation) return normalizeGeneration({ ...state.generation, buildId: state.generation.buildId || state.buildId });
    return normalizeGeneration({ buildId: state.buildId, runtimeId: state.hash, epoch: 'r1-49' });
  }
}

function defaultComponentResolver(mod, entry, state) {
  const fn = mod?.[entry.exportName || 'default'] || mod?.hydrate || mod?.mount || mod?.default;
  if (typeof fn !== 'function') {
    throw renderingError('NEXOS_ISLAND_EXPORT_INVALID', `Island module '${entry.module}' does not export a mount function.`);
  }
  return (target, props) => fn({ target, props, state, islandId: entry.id });
}

function defaultClientModuleResolver(mod) {
  const fn = mod?.mountClient || mod?.renderClient || mod?.default || mod?.render;
  if (typeof fn !== 'function') {
    throw renderingError('NEXOS_CLIENT_ROOT_INVALID', 'Client-rendered route module must export mountClient, renderClient, render, or default.');
  }
  return fn;
}

function normalizeNavigationPath(pathname) {
  const value = String(pathname ?? '').trim();
  if (!value.startsWith('/') || value.startsWith('//') || /[\u0000-\u001f\u007f\\]/u.test(value)) {
    throw renderingError('NEXOS_NAVIGATION_PATH_INVALID', 'Browser navigation requires a same-origin path.');
  }
  return value;
}

async function sha256Hex(text) {
  if (globalThis.crypto?.subtle) {
    const bytes = new TextEncoder().encode(text);
    const digest = await globalThis.crypto.subtle.digest('SHA-256', bytes);
    return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
  }
  const { createHash } = await import('node:crypto');
  return createHash('sha256').update(text, 'utf8').digest('hex');
}

function byteLengthUtf8(str) {
  if (typeof TextEncoder === 'function') {
    return new TextEncoder().encode(str).byteLength;
  }
  return str.length;
}

export default NexosBrowserRuntime;
