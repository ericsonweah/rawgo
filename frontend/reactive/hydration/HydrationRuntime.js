'use strict';

import { EventBus } from '../internal/EventBus.js';
import { HydrationManifest } from './HydrationManifest.js';
import { EventReplayBuffer } from './EventReplayBuffer.js';

const INTERACTIONS = ['click', 'focusin', 'pointerdown', 'keydown'];
const ROOT_HYDRATION_OWNER = new WeakMap();
const ELEMENT_HYDRATION_OWNER = new WeakMap();

export class HydrationRuntime extends EventBus {
  constructor(options = {}) {
    super({ maxListeners: options.maxListeners || 200, errorHandler: options.onError });
    this.runtime = options.runtime || null;
    this.manifest = options.manifest instanceof HydrationManifest ? options.manifest : HydrationManifest.from(options.manifest || {});
    this.root = options.root || globalThis.document || null; this.replay = options.replay || new EventReplayBuffer(options.replayOptions);
    this.pending = new Map(); this.hydrated = new Set(); this.inflight = new Map(); this.cleanups = new Map();
    this.strictBuildId = options.strictBuildId !== false; this.started = false; this.controller = new AbortController();
    this.closing = null;
    if (this.root && typeof this.root === 'object') ROOT_HYDRATION_OWNER.set(this.root, this);
  }
  async start() {
    if (this.closed) throw new Error('Hydration runtime is closed.');
    if (this.started || !this.root) return this;
    if (this.root && typeof this.root === 'object') ROOT_HYDRATION_OWNER.set(this.root, this);
    if (this.strictBuildId && this.runtime?.config?.buildId && this.manifest.buildId && this.runtime.config.buildId !== this.manifest.buildId) throw new Error('Hydration manifest build ID does not match the active runtime.');
    // Reject dependency mistakes before scheduling any partial work.
    for (const boundary of this.manifest.boundaries.values()) this._validateDependencies(boundary, []);
    this.started = true; this.replay.start(this.root);
    for (const boundary of this.manifest.boundaries.values()) this.schedule(boundary);
    return this;
  }
  _validateDependencies(boundary, ancestors) {
    if (ancestors.includes(boundary.id)) throw new Error(`Cyclic hydration dependency: ${[...ancestors, boundary.id].join(' -> ')}`);
    for (const id of boundary.dependencies || []) {
      const dependency = this.manifest.get(id);
      if (!dependency) throw new Error(`Unknown hydration dependency ${id} for ${boundary.id}.`);
      this._validateDependencies(dependency, [...ancestors, boundary.id]);
    }
  }
  _element(boundary) { return this.root?.matches?.(boundary.selector) ? this.root : this.root?.querySelector?.(boundary.selector); }
  _cancelPending(id) { const pending = this.pending.get(id); this.pending.delete(id); pending?.dispose?.(); }
  schedule(boundaryOrId) {
    if (this.closed) return null;
    const boundary = typeof boundaryOrId === 'string' ? this.manifest.get(boundaryOrId) : boundaryOrId;
    if (!boundary || this.pending.has(boundary.id) || this.inflight.has(boundary.id) || this.hydrated.has(boundary.id)) return null;
    const element = this._element(boundary);
    if (!element) { this.emit('missing', boundary); return null; }
    if (boundary.policy === 'manual' || boundary.policy === 'never') return null;
    const pending = { handle: null, dispose() {} }; this.pending.set(boundary.id, pending);
    const run = () => {
      this._cancelPending(boundary.id);
      if (!this.closed) void this.hydrate(boundary, element).catch(() => {}); // hydrate emits the error; scheduled work has no awaiting caller.
    };
    switch (boundary.policy) {
      case 'idle': {
        if (typeof globalThis.requestIdleCallback === 'function') {
          pending.handle = globalThis.requestIdleCallback(run); pending.dispose = () => globalThis.cancelIdleCallback?.(pending.handle);
        } else { pending.handle = setTimeout(run, 1); pending.dispose = () => clearTimeout(pending.handle); }
        break;
      }
      case 'visible': {
        if (typeof globalThis.IntersectionObserver === 'function') {
          const observer = new globalThis.IntersectionObserver(entries => { if (entries.some(entry => entry.isIntersecting)) run(); });
          pending.handle = observer; pending.dispose = () => observer.disconnect(); observer.observe(element);
        } else queueMicrotask(run);
        break;
      }
      case 'interaction': {
        pending.handle = run; pending.dispose = () => { for (const type of INTERACTIONS) element.removeEventListener(type, run, true); };
        for (const type of INTERACTIONS) element.addEventListener(type, run, { once: true, capture: true });
        break;
      }
      case 'media': {
        if (boundary.media && typeof globalThis.matchMedia === 'function') {
          const query = globalThis.matchMedia(boundary.media);
          const listener = () => { if (query.matches) run(); };
          pending.handle = listener; pending.dispose = () => query.removeEventListener?.('change', listener);
          if (query.matches) queueMicrotask(run); else query.addEventListener?.('change', listener);
        } else queueMicrotask(run);
        break;
      }
      default: queueMicrotask(run);
    }
    return pending.handle;
  }
  _isSuperseded(boundary, element) {
    if (this.closed || this.controller.signal.aborted) return true;
    if (this.root && typeof this.root === 'object' && ROOT_HYDRATION_OWNER.has(this.root) && ROOT_HYDRATION_OWNER.get(this.root) !== this) return true;
    if (element && typeof element === 'object') {
      if (ELEMENT_HYDRATION_OWNER.has(element) && ELEMENT_HYDRATION_OWNER.get(element) !== this) return true;
      if (element.isConnected === false) return true;
      if (typeof this.root?.contains === 'function' && element !== this.root && !this.root.contains(element)) return true;
    }
    const currentEl = this._element(boundary);
    if (currentEl && currentEl !== element) return true;
    return false;
  }
  async hydrate(boundaryOrId, element = null) {
    if (this.closed) return false;
    const boundary = typeof boundaryOrId === 'string' ? this.manifest.get(boundaryOrId) : boundaryOrId;
    if (!boundary || this.hydrated.has(boundary.id)) return false;
    if (this.inflight.has(boundary.id)) return this.inflight.get(boundary.id);
    element ||= this._element(boundary); if (!element) return false;
    if (element && typeof element === 'object' && (!this.root || !ROOT_HYDRATION_OWNER.has(this.root) || ROOT_HYDRATION_OWNER.get(this.root) === this)) {
      ELEMENT_HYDRATION_OWNER.set(element, this);
    }
    // Create the in-flight record before imports or dependency traversal can yield.
    const operation = Promise.resolve().then(() => this._hydrate(boundary, element));
    this.inflight.set(boundary.id, operation);
    try { return await operation; } finally { if (this.inflight.get(boundary.id) === operation) this.inflight.delete(boundary.id); }
  }
  async _hydrate(boundary, element) {
    try {
      this._validateDependencies(boundary, []);
      for (const dependency of boundary.dependencies || []) {
        if (!this.hydrated.has(dependency) && !await this.hydrate(dependency)) throw new Error(`Hydration dependency failed: ${dependency}`);
      }
      if (this._isSuperseded(boundary, element)) return false;
      this._cancelPending(boundary.id); this.emit('beforeHydrate', boundary, element);
      let module = null;
      if (boundary.module) {
        const importer = this.runtime?.security?.imports;
        module = await (typeof importer?.import === 'function' ? importer.import(boundary.module) : import(/* @vite-ignore */ boundary.module));
      }
      if (this._isSuperseded(boundary, element)) return false;
      const hydrate = module?.hydrate || module?.default?.hydrate || module?.mount || module?.default?.mount || (typeof module?.default === 'function' ? module.default : null);
      let cleanup = null;
      if (typeof hydrate === 'function') {
        const result = await hydrate(element, { props: boundary.props, state: boundary.state, runtime: this.runtime, boundary, signal: this.controller.signal });
        if (typeof result === 'function') cleanup = result;
        else if (result && typeof result.close === 'function') cleanup = () => result.close();
        else if (result && typeof result.unmount === 'function') cleanup = () => result.unmount();
        else if (result && typeof result.dispose === 'function') cleanup = () => result.dispose();
      } else if (boundary.component && this.runtime?.components?.get?.(boundary.component)) {
        const { ComponentInstance } = await import('../components/ComponentInstance.js');
        if (this._isSuperseded(boundary, element)) return false;
        const instance = new ComponentInstance(this.runtime.components.get(boundary.component), { runtime: this.runtime });
        cleanup = () => instance.close();
        try { await instance.mount(element, boundary.props); } catch (error) { await cleanup(); throw error; }
        if (instance.status !== 'mounted') { await cleanup(); throw new Error(`Hydration component failed to mount: ${boundary.component}`); }
      } else if (boundary.module || boundary.component) throw new Error(`No hydration entry point for boundary: ${boundary.id}`);
      if (this._isSuperseded(boundary, element)) { await cleanup?.(); return false; }
      if (cleanup) this.cleanups.set(boundary.id, cleanup);
      element.dataset.rnHydrated = 'true'; delete element.dataset.rnHydrationError;
      this.hydrated.add(boundary.id);
      try { this.replay.replay(element); } catch (error) { this.emit('replayError', error, boundary, element); }
      this.emit('hydrated', boundary, element); return true;
    } catch (error) {
      if (this._isSuperseded(boundary, element)) return false;
      this._cancelPending(boundary.id); this.emit('hydrationError', error, boundary, element);
      element.dataset.rnHydrationError = error?.code || 'HYDRATION_ERROR';
      if (this.runtime?.config?.profile === 'strict') throw error;
      return false;
    }
  }
  snapshot() { return { boundaries: this.manifest.boundaries.size, pending: this.pending.size, hydrated: this.hydrated.size }; }
  close() {
    if (this.closing) return this.closing;
    this.closed = true; this.controller.abort(new Error('Hydration runtime closed.')); this.replay.close();
    if (this.root && typeof this.root === 'object' && ROOT_HYDRATION_OWNER.get(this.root) === this) ROOT_HYDRATION_OWNER.delete(this.root);
    for (const id of this.pending.keys()) this._cancelPending(id);
    const cleanups = [...this.cleanups.values()]; this.cleanups.clear(); super.close();
    this.closing = Promise.allSettled(cleanups.map(cleanup => Promise.resolve().then(cleanup))).then(results => {
      const failures = results.filter(result => result.status === 'rejected').map(result => result.reason);
      if (failures.length) throw new AggregateError(failures, 'Hydration cleanup failed.');
    });
    // Callers may await teardown errors; an ignored close still cannot create an unhandled rejection.
    this.closing.catch(() => {}); return this.closing;
  }
}
export function hydratePage(options) { const runtime = new HydrationRuntime(options); return runtime.start(); }
export function hydrateComponent(options = {}) { const runtime = new HydrationRuntime(options); return runtime.hydrate(options.boundary || options.id, options.element); }
export async function hydrateIslands(options = {}) { const runtime = new HydrationRuntime(options); await runtime.start(); return runtime; }
