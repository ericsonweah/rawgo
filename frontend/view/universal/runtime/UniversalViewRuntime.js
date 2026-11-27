'use strict';

import {
  UniversalViewBrowserError,
  UniversalViewHydrationError,
  UniversalViewStateError,
} from '../errors/UniversalViewBrowserError.js';
import {
  deepFreeze,
  emit,
  parseBoundedJson,
  sha256,
  stableStringify,
  utf8Bytes,
} from '../support/safe.js';
import {
  installPageLifecycleGlobal,
  installSdspaLifecycle,
} from '../adapters/platform.js';
import { BrowserCapabilityRegistry } from './BrowserCapabilityRegistry.js';
import { CompanionRuntime } from './CompanionRuntime.js';
import { DomOwnershipRegistry } from './DomOwnershipRegistry.js';
import { HydrationScope } from './HydrationScope.js';
import { IslandRuntime } from './IslandRuntime.js';
import { ModulePolicy } from './ModulePolicy.js';
import { createReactiveContext, hydrateBindings } from './hydrateBindings.js';

const DESCRIPTOR_SELECTOR =
  'script[type="application/json"][data-rn-universal-view], script[type="application/json"][data-rawgo-universal-view]';
const STATE_SELECTOR =
  'script[type="application/json"][data-rn-universal-state], script[type="application/json"][data-rawgo-universal-state]';
const STRATEGIES = new Set([
  'load',
  'idle',
  'visible',
  'interaction',
  'media',
  'manual',
  'never',
]);

function cssEscape(value) {
  if (globalThis.CSS?.escape) return CSS.escape(String(value));
  return String(value).replace(
    /[^a-zA-Z0-9_-]/g,
    (character) => `\\${character.codePointAt(0).toString(16)} `,
  );
}

function descriptorWithoutIntegrity(descriptor) {
  const copy = { ...descriptor };
  delete copy.integrity;
  return copy;
}

function descriptorProfile(options = {}) {
  const name = String(options.profile || 'enterprise');
  const strict = name === 'strict' || name === 'production';
  return Object.freeze({
    name,
    strict,
    strictMarkers: options.strictMarkers ?? strict,
    strictModules: options.strictModules ?? strict,
    requireDescriptorIntegrity:
      options.requireDescriptorIntegrity ?? strict,
    requireStateIntegrity: options.requireStateIntegrity ?? strict,
    requireArtifactIntegrity: options.requireArtifactIntegrity ?? strict,
    requireModuleAuthorization:
      options.requireModuleAuthorization ?? strict,
    hardReloadOnBuildMismatch:
      options.hardReloadOnBuildMismatch ?? strict,
    allowRawHtml: options.allowRawHtml ?? !strict,
    observe: options.observe ?? !strict,
    maxDescriptorBytes: Number(options.maxDescriptorBytes) || 256 * 1024,
    maxStateBytes: Number(options.maxStateBytes) || 256 * 1024,
    maxErrors: Number(options.maxErrors) || 256,
  });
}

function rootFromContext(context, document) {
  const candidate = context.root
    || context.target
    || context.element
    || context.container
    || context.navigation?.target
    || document;
  if (typeof candidate === 'string') {
    try { return document?.querySelector?.(candidate) || document; }
    catch { return document; }
  }
  return candidate || document;
}

function strategyOf(descriptor) {
  const strategy = String(
    descriptor.hydration?.strategy || 'load',
  ).trim().toLowerCase();
  if (!STRATEGIES.has(strategy)) {
    throw new UniversalViewHydrationError(
      `Unsupported Universal View hydration strategy '${strategy}'.`,
      {
        code: 'UNIVERSAL_VIEW_HYDRATION_STRATEGY_INVALID',
        descriptorId: descriptor.id || null,
        details: { strategy },
      },
    );
  }
  return strategy;
}

function replayEvent(event) {
  try {
    const options = { bubbles: true, cancelable: true, composed: true };
    if (
      typeof MouseEvent === 'function'
      && event instanceof MouseEvent
    ) {
      return new MouseEvent(event.type, {
        ...options,
        clientX: event.clientX,
        clientY: event.clientY,
        button: event.button,
        buttons: event.buttons,
        ctrlKey: event.ctrlKey,
        shiftKey: event.shiftKey,
        altKey: event.altKey,
        metaKey: event.metaKey,
      });
    }
    if (
      typeof KeyboardEvent === 'function'
      && event instanceof KeyboardEvent
    ) {
      return new KeyboardEvent(event.type, {
        ...options,
        key: event.key,
        code: event.code,
        repeat: event.repeat,
        ctrlKey: event.ctrlKey,
        shiftKey: event.shiftKey,
        altKey: event.altKey,
        metaKey: event.metaKey,
      });
    }
    return new Event(event.type, options);
  } catch {
    return null;
  }
}

function descriptorModules(descriptor) {
  return [
    descriptor.artifacts?.dom?.module,
    ...(descriptor.islands || []).map((item) => item.module),
    ...(descriptor.companions || []).map((item) => item.module),
  ].filter(Boolean);
}

export class UniversalViewRuntime {
  constructor(options = {}) {
    this.document = options.document || globalThis.document || null;
    this.profile = descriptorProfile(options);
    this.modulePolicy = options.modulePolicy || new ModulePolicy({
      sameOrigin: options.sameOriginModules !== false,
      allowAliases: options.allowModuleAliases !== false,
      allowedPrefixes: options.allowedModulePrefixes,
      allowedOrigins: options.allowedModuleOrigins,
      loader: options.moduleLoader,
      baseUrl: options.baseUrl || this.document?.baseURI,
      requireAuthorization: this.profile.requireModuleAuthorization,
    });
    this.capabilities = options.capabilities
      instanceof BrowserCapabilityRegistry
      ? options.capabilities
      : new BrowserCapabilityRegistry({
          modulePolicy: this.modulePolicy,
          capabilities: options.capabilityLoaders,
        });
    this.ownership = options.ownership
      || new DomOwnershipRegistry(options.ownershipOptions);
    this.islands = options.islands || new IslandRuntime({
      modulePolicy: this.modulePolicy,
      ownership: this.ownership,
      timeoutMs: options.islandTimeoutMs,
      maxPropsBytes: options.maxIslandPropsBytes,
      strictModules: this.profile.strictModules,
      requireDeclared: this.profile.strictModules,
      logger: options.logger,
    });
    this.companions = options.companions || new CompanionRuntime({
      modulePolicy: this.modulePolicy,
      timeoutMs: options.companionTimeoutMs,
    });
    this.logger = options.logger || console;
    this.trustedTypesPolicy = options.trustedTypesPolicy || null;
    this.buildId = options.buildId || null;
    this.scopes = new Map();
    this.pending = new Map();
    this.operations = new Map();
    this.rootScopes = new WeakMap();
    this.rootScope = new HydrationScope({
      id: 'rawnode-universal-view-runtime',
      root: this.document,
      context: Object.create(null),
    }).activate();
    this.started = false;
    this.closed = false;
    this.observer = null;
    this.metrics = {
      descriptors: 0,
      scheduled: 0,
      hydrated: 0,
      skipped: 0,
      mismatches: 0,
      disposed: 0,
      failures: 0,
    };
    this.errors = [];
    this._installGlobal = options.exposeGlobal !== false;
    this._installSdspa = options.sdspa !== false;
  }

  async start(root = this.document) {
    if (this.closed) {
      throw new UniversalViewBrowserError(
        'Universal View runtime is closed.',
        { code: 'UNIVERSAL_VIEW_RUNTIME_CLOSED' },
      );
    }
    if (!this.started) {
      this.started = true;
      if (this._installGlobal) {
        this.rootScope.own(installPageLifecycleGlobal(this), {
          label: 'global',
        });
      }
      if (this._installSdspa) {
        this.rootScope.own(
          installSdspaLifecycle(this, { document: this.document }),
          { label: 'sdspa-lifecycle' },
        );
      }
      if (
        this.profile.observe
        && typeof MutationObserver === 'function'
        && this.document?.documentElement
      ) {
        this.observer = new MutationObserver((mutations) => {
          for (const mutation of mutations) {
            for (const node of mutation.addedNodes || []) {
              if (node.nodeType !== 1) continue;
              if (
                node.matches?.(DESCRIPTOR_SELECTOR)
                || node.querySelector?.(DESCRIPTOR_SELECTOR)
              ) {
                void this.scan(node.parentElement || node).catch((error) => {
                  this.reportError(error, { phase: 'observer' });
                });
              }
            }
          }
        });
        this.observer.observe(this.document.documentElement, {
          childList: true,
          subtree: true,
        });
        this.rootScope.own(this.observer, {
          label: 'descriptor-observer',
        });
      }
      if (this.profile.strict) this.capabilities.freeze();
    }
    await this.scan(root);
    emit(this.document, 'rawnode:view:runtime:started', {
      snapshot: this.snapshot(),
    });
    return this;
  }

  async scan(root = this.document) {
    if (!root?.querySelectorAll && !root?.matches) return [];
    const scripts = [];
    if (root.matches?.(DESCRIPTOR_SELECTOR)) scripts.push(root);
    scripts.push(...(root.querySelectorAll?.(DESCRIPTOR_SELECTOR) || []));
    const output = [];
    for (const script of scripts) {
      const id = script.getAttribute('data-rn-universal-view')
        || script.getAttribute('data-rawgo-universal-view');
      if (
        id
        && (
          this.scopes.has(id)
          || this.pending.has(id)
          || this.operations.has(id)
        )
      ) continue;
      try {
        output.push(await this.hydrateScript(script));
      } catch (error) {
        this.reportError(error, { phase: 'scan', descriptorId: id });
        if (this.profile.strict) throw error;
      }
    }
    return output;
  }

  async hydrateScript(script, options = {}) {
    const descriptor = this.parseDescriptor(script);
    this.metrics.descriptors++;
    await this.verifyDescriptor(descriptor);
    const root = this.findRoot(descriptor, script);
    if (!root) {
      throw new UniversalViewHydrationError(
        `Universal View root not found for '${descriptor.id}'.`,
        {
          code: 'UNIVERSAL_VIEW_ROOT_NOT_FOUND',
          descriptorId: descriptor.id,
          details: { rootSelector: descriptor.rootSelector },
        },
      );
    }

    const existingOwner = this.ownership.ownerOf(root);
    if (existingOwner && existingOwner.owner !== 'view') {
      const error = new UniversalViewHydrationError(
        `Universal View cannot own a ${existingOwner.owner} DOM boundary.`,
        {
          code: 'UNIVERSAL_VIEW_DOM_OWNER_CONFLICT',
          descriptorId: descriptor.id,
          details: { owner: existingOwner.owner },
        },
      );
      if (this.profile.strict) throw error;
      this.metrics.skipped++;
      emit(root, 'rawnode:view:skipped-owner', {
        descriptorId: descriptor.id,
        owner: existingOwner.owner,
      });
      return { descriptor, root, skipped: true, error };
    }

    const strategy = strategyOf(descriptor);
    if (
      descriptor.hydration?.enabled === false
      || strategy === 'never'
    ) {
      this.metrics.skipped++;
      return { descriptor, root, skipped: true };
    }

    await this.verifyBuild(descriptor);
    this.authorizeDescriptorModules(descriptor);
    if (strategy !== 'load' && options.force !== true) {
      return this.scheduleHydration(script, descriptor, root, strategy);
    }
    return await this.hydrateDescriptor(script, descriptor, root);
  }

  authorizeDescriptorModules(descriptor) {
    const modules = descriptorModules(descriptor);
    this.modulePolicy.authorizeMany(modules);
    if (
      this.profile.requireArtifactIntegrity
      && descriptor.artifacts?.dom?.module
      && !descriptor.artifacts?.dom?.sha256
    ) {
      throw new UniversalViewHydrationError(
        'The Universal View DOM artifact lacks required integrity metadata.',
        {
          code: 'UNIVERSAL_VIEW_DOM_ARTIFACT_HASH_REQUIRED',
          descriptorId: descriptor.id,
          details: { module: descriptor.artifacts.dom.module },
        },
      );
    }
    return modules;
  }

  scheduleHydration(script, descriptor, root, strategy) {
    if (this.pending.has(descriptor.id)) {
      return this.pending.get(descriptor.id);
    }
    const scope = new HydrationScope({
      id: `${descriptor.id}:schedule`,
      root,
      descriptor,
      parent: this.rootScope,
    }).activate();
    const record = {
      id: descriptor.id,
      descriptor,
      root,
      script,
      strategy,
      state: 'scheduled',
      scope,
      trigger: null,
      promise: null,
    };
    this.pending.set(descriptor.id, record);
    this.metrics.scheduled++;
    root.setAttribute?.('data-rn-view-hydration', 'scheduled');

    const run = async (event = null) => {
      if (record.state !== 'scheduled' || this.closed) {
        return record.promise;
      }
      record.state = 'running';
      record.trigger?.();
      record.trigger = null;
      await scope.dispose().catch(() => {});
      record.promise = this.hydrateDescriptor(
        script,
        descriptor,
        root,
        { triggerEvent: event },
      );
      try { return await record.promise; }
      finally { this.pending.delete(descriptor.id); }
    };
    record.run = run;

    if (strategy === 'manual') return record;
    if (strategy === 'idle') {
      if (typeof requestIdleCallback === 'function') {
        const id = requestIdleCallback(() => void run(), {
          timeout: descriptor.hydration?.timeoutMs || 2_000,
        });
        record.trigger = () => globalThis.cancelIdleCallback?.(id);
      } else {
        const id = setTimeout(() => void run(), 0);
        record.trigger = () => clearTimeout(id);
      }
      scope.own(() => record.trigger?.(), { label: 'scheduled-idle' });
      return record;
    }
    if (strategy === 'visible') {
      if (typeof IntersectionObserver !== 'function') {
        queueMicrotask(() => void run());
        return record;
      }
      const observer = new IntersectionObserver((entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return;
        observer.disconnect();
        void run();
      }, { rootMargin: descriptor.hydration?.rootMargin || '128px' });
      observer.observe(root);
      record.trigger = () => observer.disconnect();
      scope.own(observer, { label: 'scheduled-visible' });
      return record;
    }
    if (strategy === 'media') {
      const query = descriptor.hydration?.media
        || root.getAttribute?.('data-rn-view-media');
      if (!query || typeof matchMedia !== 'function') {
        queueMicrotask(() => void run());
        return record;
      }
      const media = matchMedia(query);
      const listener = () => {
        if (!media.matches) return;
        media.removeEventListener?.('change', listener);
        media.removeListener?.(listener);
        void run();
      };
      media.addEventListener?.('change', listener);
      if (!media.addEventListener) media.addListener?.(listener);
      record.trigger = () => {
        media.removeEventListener?.('change', listener);
        media.removeListener?.(listener);
      };
      scope.own(record.trigger, { label: 'scheduled-media' });
      listener();
      return record;
    }
    if (strategy === 'interaction') {
      const types = descriptor.hydration?.events
        || ['click', 'focusin', 'input', 'pointerenter'];
      const listener = (event) => {
        for (const type of types) root.removeEventListener(type, listener, true);
        try {
          event.preventDefault?.();
          event.stopImmediatePropagation?.();
        } catch {}
        void run(event).then(() => {
          const replay = replayEvent(event);
          if (replay && event.target?.dispatchEvent) {
            event.target.dispatchEvent(replay);
          }
        }).catch((error) => this.reportError(error, {
          phase: 'interaction-hydration',
          descriptorId: descriptor.id,
        }));
      };
      for (const type of types) root.addEventListener(type, listener, true);
      record.trigger = () => {
        for (const type of types) root.removeEventListener(type, listener, true);
      };
      scope.own(record.trigger, { label: 'scheduled-interaction' });
      return record;
    }
    queueMicrotask(() => void run());
    return record;
  }

  async hydrate(id) {
    const record = this.pending.get(String(id));
    if (!record) return this.scopes.get(String(id)) || null;
    return await record.run();
  }

  async hydrateDescriptor(script, descriptor, root, options = {}) {
    if (this.operations.has(descriptor.id)) {
      return await this.operations.get(descriptor.id);
    }
    const operation = this._hydrateDescriptor(
      script,
      descriptor,
      root,
      options,
    ).finally(() => this.operations.delete(descriptor.id));
    this.operations.set(descriptor.id, operation);
    return await operation;
  }

  async _hydrateDescriptor(script, descriptor, root, options = {}) {
    if (this.scopes.has(descriptor.id)) {
      return {
        descriptor,
        root,
        scope: this.scopes.get(descriptor.id),
        deduped: true,
      };
    }

    const scope = new HydrationScope({
      id: descriptor.id,
      root,
      descriptor,
      context: Object.create(null),
      parent: this.rootScope,
    });
    this.scopes.set(descriptor.id, scope);
    this.rootScopes.set(root, scope);
    this.ownership.claim(root, 'view', { descriptorId: descriptor.id });
    scope.own(() => this.ownership.release(root, 'view'), {
      label: 'dom-ownership',
    });
    scope.own(() => {
      this.scopes.delete(descriptor.id);
      this.rootScopes.delete(root);
    }, { label: 'runtime-index' });

    const assertHydrationActive = () => {
      if (!scope.signal.aborted) return;
      throw new UniversalViewHydrationError(
        `Universal View '${descriptor.id}' hydration was cancelled.`,
        {
          code: 'UNIVERSAL_VIEW_HYDRATION_ABORTED',
          descriptorId: descriptor.id,
          details: { reason: scope.signal.reason?.message || null },
        },
      );
    };

    try {
      scope.state = 'hydrating';
      root.setAttribute?.('data-rn-view-hydration', 'hydrating');
      const state = await this.readState(
        descriptor,
        script.ownerDocument || this.document,
      );
      assertHydrationActive();
      const capabilities = await this.capabilities.resolveMany(
        descriptor.capabilities || [],
        {
          descriptorId: descriptor.id,
          descriptor,
          root,
          signal: scope.signal,
        },
      );
      assertHydrationActive();
      const Reactive = capabilities.reactivity
        || this.capabilities.get('reactivity');
      const viewContext = createReactiveContext(state, Reactive, {
        $descriptor: descriptor,
        $capabilities: this.capabilities,
        $runtime: this,
        $root: root,
        $live: capabilities.live || null,
        $sdspa: capabilities.sdspa || null,
        $editor: capabilities.editor || null,
        $resources: Object.create(null),
      });
      scope.context = viewContext;
      emit(root, 'rawnode:view:hydrating', { descriptor, state });
      let bindingReport = null;
      const domModule = descriptor.artifacts?.dom?.module;
      let bindings = null;
      if (domModule) {
        const module = await this.modulePolicy.import(domModule, {
          descriptorId: descriptor.id,
          descriptor,
          root,
          signal: scope.signal,
          artifact: 'dom',
        });
        assertHydrationActive();
        bindings = module.bindings
          || module.default?.bindings
          || module.default
          || module;
      }
      if (bindings || capabilities.directives) {
        bindingReport = hydrateBindings(
          root,
          bindings || {},
          viewContext,
          {
            scope,
            Reactive,
            directives: capabilities.directives || null,
            ownership: this.ownership,
            strictMarkers: this.profile.strictMarkers,
            allowRawHtml: this.profile.allowRawHtml,
            trustedTypesPolicy: this.trustedTypesPolicy,
          },
        );
        if (bindingReport.mismatches?.length) {
          this.handleMismatch(
            descriptor,
            root,
            bindingReport.mismatches,
          );
        }
      }
      if ((descriptor.islands || []).length) {
        const records = this.islands.scan(
          root,
          descriptor.islands,
          {
            descriptor,
            scope,
            viewContext,
            capabilities,
            runtime: this,
          },
        );
        await this.islands.settleInitial(records);
        assertHydrationActive();
      }
      if ((descriptor.companions || []).length) {
        await this.companions.mountAll(
          root,
          descriptor.companions,
          {
            descriptor,
            scope,
            viewContext,
            capabilities,
            runtime: this,
            triggerEvent: options.triggerEvent || null,
          },
        );
        assertHydrationActive();
      }
      assertHydrationActive();
      scope.activate();
      root.setAttribute?.('data-rn-view-hydration', 'hydrated');
      this.metrics.hydrated++;
      emit(root, 'rawnode:view:hydrated', {
        descriptor,
        scope: scope.snapshot(),
        bindings: bindingReport,
      });
      return {
        descriptor,
        root,
        scope,
        state,
        capabilities,
        bindings: bindingReport,
      };
    } catch (error) {
      const cancelled = scope.signal.aborted
        || error?.code === 'UNIVERSAL_VIEW_HYDRATION_ABORTED';
      if (!cancelled) this.metrics.failures++;
      root.setAttribute?.(
        'data-rn-view-hydration',
        cancelled ? 'disposed' : 'failed',
      );
      await scope.dispose({ reason: error }).catch(() => {});
      if (cancelled) {
        return {
          descriptor,
          root,
          scope,
          cancelled: true,
          error,
        };
      }
      throw new UniversalViewHydrationError(
        `Universal View '${descriptor.id}' failed to hydrate.`,
        {
          cause: error,
          code: error?.code || 'UNIVERSAL_VIEW_HYDRATION_FAILED',
          descriptorId: descriptor.id,
        },
      );
    }
  }

  parseDescriptor(script) {
    try {
      return deepFreeze(parseBoundedJson(
        script.textContent || '{}',
        {
          maxBytes: this.profile.maxDescriptorBytes,
          maxDepth: 32,
          maxKeys: 10_000,
          maxArrayItems: 10_000,
        },
      ));
    } catch (cause) {
      throw new UniversalViewStateError(
        'Universal View descriptor JSON is invalid.',
        {
          cause,
          code: cause?.code || 'UNIVERSAL_VIEW_DESCRIPTOR_JSON',
          descriptorId: script.getAttribute(
            'data-rn-universal-view',
          ),
        },
      );
    }
  }

  async verifyDescriptor(descriptor) {
    if (!descriptor?.id || !descriptor?.view) {
      throw new UniversalViewStateError(
        'Universal View descriptor requires id and view.',
        { code: 'UNIVERSAL_VIEW_DESCRIPTOR_INVALID' },
      );
    }
    const expected = descriptor.integrity?.descriptor;
    if (!expected) {
      if (this.profile.requireDescriptorIntegrity) {
        throw new UniversalViewStateError(
          'Universal View descriptor integrity is required.',
          {
            code: 'UNIVERSAL_VIEW_DESCRIPTOR_HASH_REQUIRED',
            descriptorId: descriptor.id,
          },
        );
      }
      return true;
    }
    const actual = await sha256(stableStringify(
      descriptorWithoutIntegrity(descriptor),
    ));
    if (!actual && this.profile.requireDescriptorIntegrity) {
      throw new UniversalViewStateError(
        'Web Crypto is required to verify Universal View descriptor integrity.',
        {
          code: 'UNIVERSAL_VIEW_CRYPTO_UNAVAILABLE',
          descriptorId: descriptor.id,
        },
      );
    }
    if (actual && actual !== expected) {
      throw new UniversalViewStateError(
        'Universal View descriptor integrity verification failed.',
        {
          code: 'UNIVERSAL_VIEW_DESCRIPTOR_HASH_MISMATCH',
          descriptorId: descriptor.id,
          details: { expected, actual },
        },
      );
    }
    return true;
  }

  async readState(descriptor, document) {
    const id = descriptor.publicState?.id || descriptor.id;
    const escapedId = cssEscape(id);
    const script = document?.querySelector?.(
      `script[type="application/json"][data-rn-universal-state="${escapedId}"], script[type="application/json"][data-rawgo-universal-state="${escapedId}"]`,
    );
    if (!script) {
      if (descriptor.publicState?.bytes > 0) {
        throw new UniversalViewStateError(
          `Public state script is missing for '${id}'.`,
          {
            code: 'UNIVERSAL_VIEW_STATE_SCRIPT_MISSING',
            descriptorId: descriptor.id,
          },
        );
      }
      return Object.create(null);
    }
    const source = script.textContent || '{}';
    if (utf8Bytes(source) > this.profile.maxStateBytes * 2) {
      throw new UniversalViewStateError(
        'Encoded public state exceeds the browser input budget.',
        {
          code: 'UNIVERSAL_VIEW_STATE_SOURCE_BYTES',
          descriptorId: descriptor.id,
        },
      );
    }

    let state;
    try {
      state = parseBoundedJson(source, {
        maxBytes: this.profile.maxStateBytes * 2,
        maxDepth: 24,
        maxKeys: 4_096,
        maxArrayItems: 20_000,
        maxStringBytes: 128 * 1024,
      });
    } catch (cause) {
      throw new UniversalViewStateError(
        'Public state JSON is invalid.',
        {
          cause,
          code: cause?.code || 'UNIVERSAL_VIEW_STATE_JSON',
          descriptorId: descriptor.id,
        },
      );
    }
    const canonical = stableStringify(state);
    const actualBytes = utf8Bytes(canonical);
    if (actualBytes > this.profile.maxStateBytes) {
      throw new UniversalViewStateError(
        'Public state exceeds the browser state budget.',
        {
          code: 'UNIVERSAL_VIEW_STATE_BYTES',
          descriptorId: descriptor.id,
          details: {
            bytes: actualBytes,
            maxBytes: this.profile.maxStateBytes,
          },
        },
      );
    }
    const declaredBytes = Number(descriptor.publicState?.bytes) || 0;
    if (declaredBytes && declaredBytes !== actualBytes) {
      throw new UniversalViewStateError(
        'Public state byte identity does not match the descriptor.',
        {
          code: 'UNIVERSAL_VIEW_STATE_SIZE_MISMATCH',
          descriptorId: descriptor.id,
          details: { expected: declaredBytes, actual: actualBytes },
        },
      );
    }
    const expected = descriptor.publicState?.sha256
      || script.getAttribute('data-rn-state-sha256')
      || script.getAttribute('data-rawgo-state-sha256');
    if (expected) {
      const actual = await sha256(canonical);
      if (!actual && this.profile.requireStateIntegrity) {
        throw new UniversalViewStateError(
          'Web Crypto is required to verify public state integrity.',
          {
            code: 'UNIVERSAL_VIEW_CRYPTO_UNAVAILABLE',
            descriptorId: descriptor.id,
          },
        );
      }
      if (actual && actual !== expected) {
        throw new UniversalViewStateError(
          'Public state integrity verification failed.',
          {
            code: 'UNIVERSAL_VIEW_STATE_HASH_MISMATCH',
            descriptorId: descriptor.id,
            details: { expected, actual },
          },
        );
      }
    } else if (this.profile.requireStateIntegrity) {
      throw new UniversalViewStateError(
        'Public state integrity is required.',
        {
          code: 'UNIVERSAL_VIEW_STATE_HASH_REQUIRED',
          descriptorId: descriptor.id,
        },
      );
    }
    return state;
  }

  findRoot(descriptor, script) {
    const document = script.ownerDocument || this.document;
    if (descriptor.rootSelector) {
      try { return document.querySelector(descriptor.rootSelector); }
      catch (cause) {
        throw new UniversalViewHydrationError(
          `Invalid Universal View root selector '${descriptor.rootSelector}'.`,
          {
            cause,
            code: 'UNIVERSAL_VIEW_ROOT_SELECTOR_INVALID',
            descriptorId: descriptor.id,
          },
        );
      }
    }
    return document.querySelector(
      `[data-rn-view-id="${cssEscape(descriptor.id)}"], [data-rawgo-view-id="${cssEscape(descriptor.id)}"]`,
    ) || document.body || document.documentElement;
  }

  async verifyBuild(descriptor) {
    const current = this.buildId
      || this.document?.documentElement?.getAttribute?.('data-rn-build')
      || null;
    if (!current || !descriptor.buildId || current === descriptor.buildId) {
      return true;
    }
    emit(this.document, 'rawnode:view:build-mismatch', {
      expected: current,
      actual: descriptor.buildId,
      descriptorId: descriptor.id,
    });
    if (
      this.profile.hardReloadOnBuildMismatch
      && typeof globalThis.location?.reload === 'function'
    ) {
      globalThis.location.reload();
    }
    throw new UniversalViewHydrationError(
      'Universal View build identity mismatch.',
      {
        code: 'UNIVERSAL_VIEW_BUILD_MISMATCH',
        descriptorId: descriptor.id,
        details: { expected: current, actual: descriptor.buildId },
      },
    );
  }

  handleMismatch(descriptor, root, mismatches) {
    this.metrics.mismatches += mismatches.length;
    const policy = descriptor.hydration?.mismatch || 'recover-boundary';
    emit(root, 'rawnode:view:hydration-mismatch', {
      descriptorId: descriptor.id,
      policy,
      mismatches,
    });
    if (
      policy === 'reload'
      && typeof globalThis.location?.reload === 'function'
    ) {
      globalThis.location.reload();
    }
    if (
      policy === 'throw'
      || (this.profile.strict && policy !== 'warn')
    ) {
      throw new UniversalViewHydrationError(
        'Universal View hydration markers do not match SSR output.',
        {
          code: 'UNIVERSAL_VIEW_HYDRATION_MISMATCH',
          descriptorId: descriptor.id,
          details: { policy, mismatches },
        },
      );
    }
  }

  async activatePage(context = {}) {
    const root = rootFromContext(context, this.document);
    return await this.scan(root);
  }

  async deactivatePage(context = {}) {
    const root = rootFromContext(context, this.document);
    const disposed = [];

    for (const [id, record] of [...this.pending]) {
      if (
        root
        && record.root !== root
        && !root.contains?.(record.root)
        && !record.root?.contains?.(root)
      ) continue;
      record.state = 'cancelled';
      record.trigger?.();
      await record.scope?.dispose?.().catch(() => {});
      this.pending.delete(id);
      disposed.push({ id, pending: true });
    }

    for (const [id, scope] of [...this.scopes]) {
      if (
        root
        && scope.root !== root
        && !root.contains?.(scope.root)
        && !scope.root?.contains?.(root)
      ) continue;
      await this.islands.dispose(scope.root);
      await this.companions.dispose(id);
      disposed.push(await scope.dispose({
        reason: Object.assign(
          new Error('SDSPA page deactivated.'),
          { code: 'UNIVERSAL_VIEW_PAGE_DEACTIVATED' },
        ),
      }));
      this.metrics.disposed++;
    }
    return disposed;
  }

  async dispose(target = null) {
    if (!target) return await this.deactivatePage({ root: this.document });
    if (typeof target === 'string') {
      const pending = this.pending.get(target);
      if (pending) {
        pending.state = 'cancelled';
        pending.trigger?.();
        await pending.scope?.dispose?.().catch(() => {});
        this.pending.delete(target);
        return { id: target, pending: true, disposed: true };
      }
      const scope = this.scopes.get(target);
      if (!scope) return null;
      await this.islands.dispose(scope.root);
      await this.companions.dispose(target);
      this.metrics.disposed++;
      return await scope.dispose();
    }
    const scope = this.rootScopes.get(target);
    if (!scope) return null;
    return await this.dispose(scope.id);
  }

  reportError(error, context = {}) {
    const normalized = error instanceof Error
      ? error
      : new UniversalViewBrowserError(String(error));
    this.errors.push({
      at: Date.now(),
      code: normalized.code || null,
      message: normalized.message,
      phase: context.phase || null,
      descriptorId: context.descriptorId || normalized.descriptorId || null,
    });
    if (this.errors.length > this.profile.maxErrors) {
      this.errors.splice(0, this.errors.length - this.profile.maxErrors);
    }
    this.logger?.error?.(
      '[rawnode-universal-view]',
      normalized,
      context,
    );
    emit(this.document, 'rawnode:view:error', {
      error: normalized,
      context,
    });
    return normalized;
  }

  snapshot() {
    return deepFreeze({
      started: this.started,
      closed: this.closed,
      profile: this.profile,
      buildId: this.buildId,
      scopes: [...this.scopes.values()].map((scope) => scope.snapshot()),
      pending: [...this.pending.values()].map((record) => ({
        id: record.id,
        strategy: record.strategy,
        state: record.state,
      })),
      operations: [...this.operations.keys()],
      capabilities: this.capabilities.snapshot(),
      modulePolicy: this.modulePolicy.snapshot(),
      ownership: this.ownership.snapshot(),
      islands: this.islands.snapshot(),
      companions: this.companions.snapshot(),
      metrics: { ...this.metrics },
      errors: [...this.errors],
    });
  }

  async close() {
    if (this.closed) return;
    this.closed = true;
    this.observer?.disconnect?.();
    this.observer = null;
    await this.deactivatePage({ root: this.document });
    await this.islands.dispose();
    await this.companions.dispose();
    await this.rootScope.dispose();
    await this.capabilities.close();
    this.scopes.clear();
    this.pending.clear();
    this.operations.clear();
    emit(this.document, 'rawnode:view:runtime:closed', {});
  }

  async [Symbol.asyncDispose]() {
    await this.close();
  }
}

export default UniversalViewRuntime;
