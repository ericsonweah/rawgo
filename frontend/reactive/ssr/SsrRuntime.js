
'use strict';

import { ReactiveRuntime } from '../runtime/ReactiveRuntime.js';
import { StateSerializer } from './StateSerializer.js';
import { AssetCollector } from './AssetCollector.js';
import { HydrationManifest } from '../hydration/HydrationManifest.js';
import { StringRenderer } from '../rendering/StringRenderer.js';
import { escapeHtml } from '../internal/utils.js';

function createRequestRuntime(baseRuntime, requestSignals, ownsRuntime) {
  const facade = Object.create(baseRuntime);
  facade.signal = (initial, opts = {}) => {
    const sig = baseRuntime.signal(initial, { ...opts, registry: false, name: undefined });
    if (opts.name && opts.name !== '__proto__' && opts.name !== 'constructor' && opts.name !== 'prototype') {
      requestSignals.set(opts.name, sig);
      if (ownsRuntime) baseRuntime.signals.set(opts.name, sig, { replace: true });
    }
    return sig;
  };
  facade.snapshotSignals = () => {
    const out = ownsRuntime ? baseRuntime.snapshotSignals() : {};
    for (const [name, sig] of requestSignals.entries()) {
      if (name === '__proto__' || name === 'constructor' || name === 'prototype') continue;
      try { out[name] = sig(); } catch {}
    }
    return out;
  };
  facade.restoreSignals = (snapshot = {}) => {
    for (const [name, value] of Object.entries(snapshot)) {
      if (name === '__proto__' || name === 'constructor' || name === 'prototype') continue;
      const existing = requestSignals.get(name);
      if (existing?.set) existing.set(value);
      else facade.signal(value, { name });
    }
  };
  facade.close = (...args) => baseRuntime.close(...args);
  return facade;
}

export class SsrRuntime {
  constructor(options = {}) {
    this.ownsRuntime = !options.runtime;
    this.runtime = options.runtime || new ReactiveRuntime({ ...options, server: true, profile: options.profile || 'production' });
    this.serializer = options.serializer || new StateSerializer({ buildId: this.runtime.config.buildId, ...(options.state || {}) });
    this.assets = new AssetCollector(this.runtime.assets);
    this.hydration = new HydrationManifest({ buildId: this.runtime.config.buildId });
    this.renderer = options.renderer || new StringRenderer({ security: this.runtime.security });
    this.scope = this.runtime.scope('ssr-request', { signal: options.signal });
    this.requestSignals = new Map();
    this.requestRuntime = createRequestRuntime(this.runtime, this.requestSignals, this.ownsRuntime);
    this.context = {
      runtime: this.requestRuntime,
      scope: this.scope,
      assets: this.assets,
      hydration: this.hydration,
      signal: this.scope.signal,
      url: options.url || '/',
      request: options.request || null,
      response: options.response || null,
      state: { ...(options.initialState || {}) },
      createSignal: (initial, opts = {}) => this.requestRuntime.signal(initial, opts),
    };
    this._activeRenders = 0;
  }
  async render(app, options = {}) {
    await this.runtime.boot();
    const isConcurrent = this._activeRenders > 0 || options.url !== undefined || options.head !== undefined;
    this._activeRenders += 1;
    const reqSignals = isConcurrent ? new Map() : this.requestSignals;
    const reqRuntime = isConcurrent ? createRequestRuntime(this.runtime, reqSignals, false) : this.requestRuntime;
    const reqAssets = isConcurrent ? new AssetCollector(this.runtime.assets) : this.assets;
    const reqHydration = isConcurrent ? new HydrationManifest({ buildId: this.runtime.config.buildId }) : this.hydration;
    const reqContext = isConcurrent
      ? {
          ...this.context,
          runtime: reqRuntime,
          assets: reqAssets,
          hydration: reqHydration,
          url: options.url || this.context.url,
          state: { ...this.context.state, ...(options.initialState || {}) },
          createSignal: (initial, opts = {}) => reqRuntime.signal(initial, opts),
        }
      : this.context;

    try {
      const html = await this.runtime.withScope(this.scope, () => this.renderer.render(app, reqContext));
      const signalsSnapshot = reqRuntime.snapshotSignals();
      const assetsSnapshot = this.ownsRuntime && !isConcurrent
        ? this.runtime.assets.serializeState()
        : { buildId: this.runtime.assets.manifest.buildId, assets: [...reqAssets.ids], collected: [...reqAssets.ids] };
      let headHtml = reqAssets.renderHead();
      if (options.head?.title) {
        headHtml = `<title>${escapeHtml(options.head.title)}</title>${headHtml ? `\n${headHtml}` : ''}`;
      }
      return {
        html,
        head: headHtml,
        scripts: reqAssets.renderScripts(),
        state: this.serializer.script({ ...reqContext.state, signals: signalsSnapshot, assets: assetsSnapshot, hydration: reqHydration.toJSON() }, { nonce: options.nonce }),
        context: reqContext,
      };
    } finally {
      this._activeRenders = Math.max(0, this._activeRenders - 1);
    }
  }
  close() {
    if (this._closePromise) return this._closePromise;
    // Publish the shared outcome before aborting, since abort listeners can reenter.
    let resolveClose, rejectClose;
    this._closePromise = new Promise((resolve, reject) => { resolveClose = resolve; rejectClose = reject; });
    const cleanup = async () => {
      const errors = [];
      try { await this.scope.close(); } catch (error) { errors.push(error); }
      if (this.ownsRuntime) {
        try { await this.runtime.close(); } catch (error) { errors.push(error); }
      }
      if (errors.length === 1) throw errors[0];
      if (errors.length > 1) throw new AggregateError(errors, 'SSR request and runtime did not close cleanly.');
    };
    cleanup().then(resolveClose, rejectClose);
    return this._closePromise;
  }
}

async function closeAfterRender(ssr, failed, failure) {
  try { await ssr.close(); }
  catch (error) {
    if (failed) throw new AggregateError([failure, error], 'SSR render and cleanup failed.');
    throw error;
  }
}

export async function renderToString(app, options = {}) {
  const ssr = new SsrRuntime(options);
  let failed = false, failure;
  try {
    const result = await ssr.render(app, options);
    return options.fullResult ? result : result.html;
  } catch (error) { failed = true; failure = error; throw error; }
  finally { await closeAfterRender(ssr, failed, failure); }
}

export async function* renderToStream(app, options = {}) {
  const ssr = new SsrRuntime(options);
  let failed = false, failure;
  try {
    const result = await ssr.render(app, options);
    if (options.documentStart) yield options.documentStart;
    if (result.head) yield result.head;
    yield result.html;
    yield result.state;
    if (result.scripts) yield result.scripts;
    if (options.documentEnd) yield options.documentEnd;
  } catch (error) { failed = true; failure = error; throw error; }
  finally { await closeAfterRender(ssr, failed, failure); }
}
