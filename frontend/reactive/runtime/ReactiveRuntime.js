
'use strict';

import * as Reactive from '../libs/reactivity.js';
import { EventBus } from '../internal/EventBus.js';
import { createId } from '../internal/utils.js';
import { RuntimeConfiguration } from './RuntimeConfiguration.js';
import { detectRuntimeCapabilities } from './RuntimeCapabilities.js';
import { RuntimeRegistry } from './RuntimeRegistry.js';
import { RuntimeErrorHandler } from './RuntimeErrorHandler.js';
import { RuntimeScope } from '../lifecycle/RuntimeScope.js';
import { Scheduler } from '../scheduler/Scheduler.js';
import { ReactiveMetrics } from '../observability/ReactiveMetrics.js';
import { ReactiveHealth } from '../observability/ReactiveHealth.js';
import { TraceContext } from '../observability/TraceContext.js';
import { ReactiveSecurityPolicy } from '../security/ReactiveSecurityPolicy.js';
import { PluginManager } from '../plugins/PluginManager.js';
import { AssetManager } from '../assets/AssetManager.js';

function ownReactiveWork(scope, create) {
  if (scope.state !== 'active') throw new Error(`Cannot register reactive work in a ${scope.state} scope.`);
  const stop = create();
  // A synchronous effect or immediate watcher can close its owner while starting.
  try { scope.effect(stop); }
  catch (error) { stop(); throw error; }
  return stop;
}

export class ReactiveRuntime extends EventBus {
  constructor(options = {}) {
    const configurationInput = options instanceof RuntimeConfiguration
      ? options
      : (() => {
          const value = { ...options };
          if (options.scheduler instanceof Scheduler) delete value.scheduler;
          if (options.assets instanceof AssetManager) delete value.assets;
          if (options.security instanceof ReactiveSecurityPolicy) delete value.security;
          return value;
        })();
    const configuration = configurationInput instanceof RuntimeConfiguration
      ? configurationInput
      : new RuntimeConfiguration(configurationInput);
    super({ maxListeners: options.maxListeners || 500 });
    this.configuration = configuration;
    this.config = configuration.value;
    this.id = this.config.id || createId('runtime');
    this.state = 'created';
    this.capabilities = detectRuntimeCapabilities();
    this.errors = new RuntimeErrorHandler({ ...this.config.errors, reporter: options.errorReporter });
    this.metrics = new ReactiveMetrics({ prefix: 'rawnode_reactive', ...this.config.metrics });
    this.traces = new TraceContext(options.tracing);
    this.security = options.security instanceof ReactiveSecurityPolicy ? options.security : new ReactiveSecurityPolicy({ ...this.config.security, ...(options.security || {}), imports: { buildId: this.config.buildId, ...(this.config.security?.imports || {}), ...(options.security?.imports || {}) } });
    this.scheduler = options.scheduler instanceof Scheduler ? options.scheduler : new Scheduler({ ...this.config.scheduler, errorHandler: (error, info) => this.handleError(error, { subsystem: 'scheduler', details: info }) });
    this.rootScope = new RuntimeScope({ id: `${this.id}:application`, type: 'application', runtime: this, errorHandler: (error, info) => this.handleError(error, { subsystem: 'lifecycle', details: info }) });
    this.scopes = new Map([[this.rootScope.id, this.rootScope]]);
    this.services = new RuntimeRegistry('service', { duplicate: 'replace' });
    this.components = new RuntimeRegistry('component');
    this.directives = new RuntimeRegistry('directive');
    this.routes = new RuntimeRegistry('route');
    this.signals = new RuntimeRegistry('signal', { duplicate: 'replace' });
    this.resources = new RuntimeRegistry('resource', { duplicate: 'replace' });
    this.assets = options.assets instanceof AssetManager ? options.assets : new AssetManager({ ...this.config.assets, ...(options.assets || {}), security: this.security, metrics: this.metrics });
    const pluginErrorPolicy = this.config.plugins?.errorPolicy || options.plugins?.errorPolicy || 'isolate';
    this.plugins = new PluginManager(this, {
      errorPolicy: pluginErrorPolicy,
      onError: (error, info) => this.handleError(error, { subsystem: 'plugins', details: info, handled: pluginErrorPolicy !== 'throw' }),
    });
    this.health = new ReactiveHealth(this);
    this.router = null;
    this.live = null;
    this.activeScope = this.rootScope;
    this._reactivityPluginOff = Reactive.install({
      onSignalCreate: () => this.metrics.increment('signals_created'),
      onSignalSet: () => this.metrics.increment('signal_updates'),
      onEffectRun: () => this.metrics.increment('effects_run'),
      onEffectDispose: () => this.metrics.increment('effects_disposed'),
      onError: (error, context) => this.handleError(error, { subsystem: 'reactivity', details: context, handled: true }),
    });
    this.provide('runtime', this); this.provide('scheduler', this.scheduler); this.provide('assets', this.assets); this.provide('security', this.security); this.provide('metrics', this.metrics);
  }

  provide(name, value, options = {}) { return this.services.set(name, value, { replace: options.replace !== false }); }
  resolve(name, fallback = undefined) { return this.services.has(name) ? this.services.get(name) : fallback; }
  has(name) { return this.services.has(name); }

  scope(type, options = {}) {
    const parent = options.parent || this.activeScope || this.rootScope;
    const scope = parent.child(type, { ...options, runtime: this });
    this.scopes.set(scope.id, scope);
    scope.once('closed', () => this.scopes.delete(scope.id));
    return scope;
  }
  async withScope(scope, callback) { const previous = this.activeScope; this.activeScope = scope; try { return await callback(scope); } finally { this.activeScope = previous; } }

  signal(initial, options = {}) {
    const value = Reactive.signal(initial, { ...options, registry: false, equals: options.equals || (this.config.compatibility.legacyEquality ? undefined : Object.is) });
    if (options.name) this.signals.set(options.name, value, { replace: options.replace === true });
    return value;
  }
  computed(getter, options = {}) {
    if (options.scope && options.scope.state !== 'active') {
      throw new Error(`Cannot register reactive work in a ${options.scope.state} scope.`);
    }
    const value = Reactive.computed(getter, options.deps, options);
    const scope = options.scope || this.activeScope || this.rootScope;
    if (scope && scope.state === 'active' && typeof value.stop === 'function') {
      scope.defer(() => value.stop(), { type: 'computed' });
    }
    return value;
  }
  effect(fn, options = {}) { return ownReactiveWork(options.scope || this.activeScope || this.rootScope, () => Reactive.effect(fn, options.deps, options)); }
  watch(source, callback, options = {}) { return ownReactiveWork(options.scope || this.activeScope || this.rootScope, () => Reactive.watch(source, callback, options)); }
  batch(fn) { return Reactive.batch(fn); }
  nextTick(fn) { return Reactive.nextTick(fn); }
  snapshotSignals() {
    const output = {};
    for (const [name, value] of this.signals.entriesArray()) {
      if (name === '__proto__' || name === 'constructor' || name === 'prototype') continue;
      try { output[name] = value(); } catch {}
    }
    return output;
  }
  restoreSignals(snapshot = {}) {
    for (const [name, value] of Object.entries(snapshot)) {
      if (name === '__proto__' || name === 'constructor' || name === 'prototype') continue;
      const existing = this.signals.get(name);
      if (existing?.set) existing.set(value);
      else this.signal(value, { name });
    }
  }

  component(name, definition) { if (arguments.length === 1 && typeof name !== 'string') { definition = name; name = definition.name; } return this.components.set(name, definition); }
  directive(name, definition) { return this.directives.set(name, definition); }

  boot() {
    if (this.state === 'closed' || this.state === 'closing') return Promise.reject(new Error(`Runtime cannot boot from state ${this.state}.`));
    if (!this._bootPromise) this._bootPromise = this._boot();
    return this._bootPromise;
  }

  async _boot() {
    if (this.state === 'running') return this;
    if (this.state !== 'created' && this.state !== 'failed') throw new Error(`Runtime cannot boot from state ${this.state}.`);
    this.state = 'booting';
    const span = this.traces.start('runtime.boot', { attributes: { runtimeId: this.id } });
    try {
      await this.plugins.start();
      await this.plugins.hooks.emit('runtime:boot', { runtime: this });
      this.state = 'running'; this.emit('booted', this); span.end('ok'); return this;
    } catch (error) {
      this.state = 'failed';
      this._bootPromise = null;
      span.end('error', { message: error.message });
      this.handleError(error, { subsystem: 'runtime', operation: 'boot' });
      throw error;
    }
  }

  use(plugin, options) { return this.plugins.use(plugin, options); }
  handleError(error, context = {}) { this.metrics.increment('errors', 1, { subsystem: context.subsystem || 'runtime' }); this.emit('runtimeError', error, context); return this.errors.handle(error, { ...context, runtimeId: this.id }); }
  snapshot() {
    return {
      id: this.id, state: this.state, profile: this.config.profile, capabilities: this.capabilities,
      scopes: { active: this.scopes.size, entries: [...this.scopes.values()].map((scope) => scope.snapshot()) },
      scheduler: this.scheduler.snapshot(), assets: this.assets.snapshot(), plugins: this.plugins.snapshot(),
      services: this.services.snapshot(), components: { registered: this.components.entries.size }, directives: { registered: this.directives.entries.size },
      signals: { named: this.signals.entries.size }, resources: { size: this.resources.entries.size }, errors: this.errors.history.length,
    };
  }

  close(reason = undefined) {
    if (!this._closePromise) this._closePromise = this._close(reason);
    return this._closePromise;
  }

  async _close(reason = undefined) {
    if (this.state === 'closed' || this.state === 'closing') return;
    this.state = 'closing';
    try { await this._bootPromise; } catch {}
    this.state = 'closing';
    const errors = [];
    try { await this.plugins.hooks.emit('runtime:closing', { runtime: this, reason }); } catch (error) { errors.push(error); }
    for (const close of [() => this.live?.close?.(), () => this.router?.close?.(), () => this.assets.close(), () => this.plugins.close(), () => this.scheduler.close(), () => this.rootScope.close(reason)]) {
      try { await close(); } catch (error) { errors.push(error); }
    }
    this._reactivityPluginOff?.(); this._reactivityPluginOff = null;
    this.services.clear(); this.components.clear(); this.directives.clear(); this.routes.clear(); this.signals.clear(); this.resources.clear();
    this.state = 'closed'; this.emit('closed', this); super.close();
    if (errors.length === 1) throw errors[0]; if (errors.length > 1) throw new AggregateError(errors, 'Runtime did not close cleanly.');
  }
  async [Symbol.asyncDispose]() { await this.close(); }
}

export function createReactiveRuntime(options = {}) { return new ReactiveRuntime(options); }
export default createReactiveRuntime;
