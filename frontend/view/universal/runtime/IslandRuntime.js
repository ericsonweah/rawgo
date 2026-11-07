'use strict';

import { UniversalViewHydrationError } from '../errors/UniversalViewBrowserError.js';
import { emit, parseBoundedJson, timeoutPromise } from '../support/safe.js';

const STATES = Object.freeze([
  'discovered',
  'scheduled',
  'loading',
  'mounting',
  'hydrated',
  'failed',
  'disposing',
  'disposed',
]);
const STRATEGIES = new Set([
  'load',
  'idle',
  'visible',
  'interaction',
  'media',
  'manual',
  'never',
]);
const SELECTOR = '[data-rn-island],[data-rnr-island],[data-rawgo-island]';

function strategy(element, declaration = {}) {
  return String(
    declaration.strategy
    || declaration.hydrate
    || element.getAttribute('data-rn-hydrate')
    || element.getAttribute('data-rawgo-hydrate')
    || element.getAttribute('data-rnr-hydrate-on')
    || element.getAttribute('data-rawgo-hydrate-on')
    || element.getAttribute('data-rnr-hydrate')
    || 'load',
  ).trim().toLowerCase();
}

function islandName(element, declaration = {}) {
  return String(
    declaration.name
    || element.getAttribute('data-rn-island')
    || element.getAttribute('data-rawgo-island')
    || element.getAttribute('data-rnr-island')
    || '',
  ).trim();
}

function mountFunction(module) {
  return module?.mount
    || module?.hydrate
    || module?.default?.mount
    || module?.default?.hydrate
    || module?.default
    || module;
}

async function disposeValue(value) {
  if (!value) return;
  if (typeof value === 'function') return await value();
  if (typeof value?.[Symbol.asyncDispose] === 'function') return await value[Symbol.asyncDispose]();
  if (typeof value?.[Symbol.dispose] === 'function') return value[Symbol.dispose]();
  for (const method of ['dispose', 'unmount', 'close', 'destroy', 'stop']) {
    if (typeof value?.[method] === 'function') return await value[method]();
  }
}

function eventClone(event) {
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

function declarationFor(element, byName, declarations) {
  const name = islandName(element);
  if (byName.has(name)) return byName.get(name);
  for (const declaration of declarations) {
    if (!declaration?.selector) continue;
    try { if (element.matches(declaration.selector)) return declaration; }
    catch {}
  }
  return null;
}

export class IslandRuntime {
  constructor(options = {}) {
    this.modulePolicy = options.modulePolicy;
    this.ownership = options.ownership || null;
    this.registry = new Map();
    this.records = new WeakMap();
    this.active = new Set();
    this.timeoutMs = Number(options.timeoutMs) || 15_000;
    this.maxPropsBytes = Number(options.maxPropsBytes) || 256 * 1024;
    this.strictModules = options.strictModules !== false;
    this.requireDeclared = options.requireDeclared
      ?? this.strictModules;
    this.logger = options.logger || console;
    this.metrics = {
      discovered: 0,
      scheduled: 0,
      hydrated: 0,
      failed: 0,
      disposed: 0,
      cancelled: 0,
    };
  }

  register(name, loader) {
    if (!name || typeof loader !== 'function') {
      throw new TypeError('Island registration requires name and loader.');
    }
    this.registry.set(String(name), loader);
    return this;
  }

  unregister(name) {
    return this.registry.delete(String(name));
  }

  scan(root, declarations = [], context = {}) {
    const list = Array.isArray(declarations) ? declarations : [];
    const byName = new Map(
      list
        .filter((declaration) => declaration?.name)
        .map((declaration) => [String(declaration.name), declaration]),
    );
    const elements = [];
    if (root?.nodeType === 1 && root.matches?.(SELECTOR)) elements.push(root);
    elements.push(...(root?.querySelectorAll?.(SELECTOR) || []));
    const records = [];

    for (const element of elements) {
      if (this.ownership?.canMutate(element, 'view', root) === false) continue;
      const name = islandName(element);
      const declaration = declarationFor(element, byName, list);
      if (
        this.requireDeclared
        && !declaration
        && !this.registry.has(name)
      ) {
        throw new UniversalViewHydrationError(
          `Island '${name || '(unnamed)'}' is not authorized by the Universal View descriptor or registry.`,
          {
            code: 'UNIVERSAL_VIEW_ISLAND_UNAUTHORIZED',
            descriptorId: context.descriptor?.id || null,
            details: { name },
          },
        );
      }
      const record = this.schedule(
        element,
        declaration || { name },
        context,
      );
      if (record) records.push(record);
    }
    return records;
  }

  async settleInitial(records = []) {
    const promises = records
      .filter((record) => record?.mode === 'load' && record.promise)
      .map((record) => record.promise);
    if (promises.length) await Promise.all(promises);
    return records;
  }

  schedule(element, declaration = {}, context = {}) {
    const existing = this.records.get(element);
    if (existing && !['failed', 'disposed'].includes(existing.state)) {
      return existing;
    }
    if (existing) this.active.delete(existing);

    const mode = strategy(element, declaration);
    if (!STRATEGIES.has(mode)) {
      throw new UniversalViewHydrationError(
        `Unsupported island hydration strategy '${mode}'.`,
        {
          code: 'UNIVERSAL_VIEW_ISLAND_STRATEGY_INVALID',
          descriptorId: context.descriptor?.id || null,
          details: { mode },
        },
      );
    }

    const record = {
      element,
      name: islandName(element, declaration),
      declaration,
      mode,
      state: 'discovered',
      error: null,
      cleanup: null,
      cancelTrigger: null,
      cancelled: false,
      scope: null,
      promise: null,
      mountCount: 0,
      unmountCount: 0,
    };
    if (!record.name) return null;

    this.records.set(element, record);
    this.active.add(record);
    this.metrics.discovered++;

    const run = (triggerEvent = null) => {
      if (
        record.cancelled
        || ['hydrated', 'loading', 'mounting', 'disposing', 'disposed']
          .includes(record.state)
      ) return record.promise || Promise.resolve(record);
      this._clearTrigger(record);
      record.promise = this.hydrate(
        element,
        declaration,
        { ...context, triggerEvent },
      );
      record.promise.catch((error) => {
        if (declaration.required === false) return;
        this.logger?.error?.(
          '[rawnode-universal-view] island hydration failed',
          error,
        );
      });
      return record.promise;
    };

    record.state = 'scheduled';
    this.metrics.scheduled++;
    element.setAttribute('data-rn-island-state', record.state);

    if (mode === 'never' || mode === 'manual') return record;
    if (mode === 'load') {
      record.promise = run();
      return record;
    }
    if (mode === 'idle') {
      if (typeof requestIdleCallback === 'function') {
        const id = requestIdleCallback(() => run(), { timeout: 2_000 });
        record.cancelTrigger = () => globalThis.cancelIdleCallback?.(id);
      } else {
        const id = setTimeout(() => run(), 0);
        record.cancelTrigger = () => clearTimeout(id);
      }
      return record;
    }
    if (mode === 'visible') {
      if (typeof IntersectionObserver !== 'function') {
        record.promise = run();
        return record;
      }
      const observer = new IntersectionObserver((entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return;
        observer.disconnect();
        run();
      }, { rootMargin: declaration.rootMargin || '128px' });
      observer.observe(element);
      record.cancelTrigger = () => observer.disconnect();
      return record;
    }
    if (mode === 'media') {
      const query = declaration.media
        || element.getAttribute('data-rn-media');
      if (!query || typeof matchMedia !== 'function') {
        record.promise = run();
        return record;
      }
      const media = matchMedia(query);
      const listener = () => {
        if (!media.matches) return;
        media.removeEventListener?.('change', listener);
        media.removeListener?.(listener);
        run();
      };
      if (typeof media.addEventListener === 'function') {
        media.addEventListener('change', listener);
      } else {
        media.addListener?.(listener);
      }
      record.cancelTrigger = () => {
        media.removeEventListener?.('change', listener);
        media.removeListener?.(listener);
      };
      listener();
      return record;
    }
    if (mode === 'interaction') {
      const types = Array.isArray(declaration.events)
        && declaration.events.length
        ? declaration.events.map(String)
        : ['click', 'focusin', 'input', 'pointerenter'];
      const listener = (event) => {
        for (const type of types) {
          element.removeEventListener(type, listener, true);
        }
        try {
          event.preventDefault?.();
          event.stopImmediatePropagation?.();
        } catch {}
        run(event).then(() => {
          const replay = eventClone(event);
          if (replay && event.target?.dispatchEvent) {
            event.target.dispatchEvent(replay);
          }
        }).catch(() => {});
      };
      for (const type of types) {
        element.addEventListener(type, listener, true);
      }
      record.cancelTrigger = () => {
        for (const type of types) {
          element.removeEventListener(type, listener, true);
        }
      };
      return record;
    }
    return record;
  }

  _clearTrigger(record) {
    try { record.cancelTrigger?.(); } catch {}
    record.cancelTrigger = null;
  }

  async hydrate(element, declaration = {}, context = {}) {
    const record = this.records.get(element)
      || this.schedule(element, declaration, context);
    if (!record) return null;
    if (record.state === 'hydrated') return record;
    if (record.cancelled || ['disposing', 'disposed'].includes(record.state)) {
      return record;
    }
    this._clearTrigger(record);

    const scope = context.scope?.child?.({
      root: element,
      descriptor: context.descriptor,
      context: context.viewContext,
    }) || context.scope;
    record.scope = scope;
    scope?.activate?.();
    const controller = new AbortController();
    scope?.own?.(() => controller.abort(), {
      label: `island:${record.name}:abort`,
    });

    try {
      record.state = 'loading';
      element.setAttribute('data-rn-island-state', record.state);
      emit(element, 'rawnode:view:island:loading', {
        name: record.name,
        descriptorId: context.descriptor?.id || null,
      });
      const props = parseBoundedJson(
        element.getAttribute('data-rn-props')
        || element.getAttribute('data-rnr-props')
        || '{}',
        { maxBytes: this.maxPropsBytes },
      );
      const registered = this.registry.get(record.name);
      const specifier = declaration.module
        || declaration.specifier
        || element.getAttribute('data-rn-module');
      if (!registered && !specifier) {
        throw new UniversalViewHydrationError(
          `Island '${record.name}' has no registered or manifested module.`,
          { code: 'UNIVERSAL_VIEW_ISLAND_MODULE_REQUIRED' },
        );
      }
      const module = registered
        ? await registered({
            element,
            props,
            name: record.name,
            signal: controller.signal,
            context,
          })
        : await this.modulePolicy.import(specifier, {
            descriptorId: context.descriptor?.id,
            island: record.name,
            signal: controller.signal,
          });
      if (record.cancelled || controller.signal.aborted || scope?.signal?.aborted) {
        record.state = 'disposed';
        return record;
      }
      record.state = 'mounting';
      element.setAttribute('data-rn-island-state', record.state);
      const mount = mountFunction(module);
      if (typeof mount !== 'function') {
        throw new UniversalViewHydrationError(
          `Island '${record.name}' module does not export mount() or hydrate().`,
          { code: 'UNIVERSAL_VIEW_ISLAND_MOUNT_MISSING' },
        );
      }
      const result = await timeoutPromise(
        mount(element, props, {
          ...context,
          scope,
          signal: controller.signal,
          island: record.name,
          module,
        }),
        declaration.timeoutMs || this.timeoutMs,
        {
          controller,
          code: 'UNIVERSAL_VIEW_ISLAND_TIMEOUT',
          message: `Island '${record.name}' timed out.`,
        },
      );
      if (record.cancelled || controller.signal.aborted || scope?.signal?.aborted) {
        try { await disposeValue(result); } catch {}
        record.state = 'disposed';
        return record;
      }
      record.cleanup = result;
      scope?.own?.(result, { label: `island:${record.name}:cleanup` });
      record.mountCount++;
      record.state = 'hydrated';
      this.metrics.hydrated++;
      element.setAttribute('data-rn-island-state', record.state);
      emit(element, 'rawnode:view:island:hydrated', {
        name: record.name,
        descriptorId: context.descriptor?.id || null,
      });
      return record;
    } catch (error) {
      if (record.cancelled || ['disposing', 'disposed'].includes(record.state)) {
        try { await scope?.dispose?.({ reason: error }); } catch {}
        record.state = 'disposed';
        return record;
      }
      record.state = 'failed';
      record.error = error;
      this.metrics.failed++;
      element.setAttribute('data-rn-island-state', record.state);
      emit(element, 'rawnode:view:island:error', {
        name: record.name,
        error,
        descriptorId: context.descriptor?.id || null,
      });
      try { await scope?.dispose?.({ reason: error }); } catch {}
      if (declaration.required !== false) throw error;
      this.logger?.warn?.(
        '[rawnode-universal-view] optional island failed',
        error,
      );
      return record;
    }
  }

  async hydrateManual(target, context = {}) {
    const record = typeof target === 'string'
      ? [...this.active].find((entry) => entry.name === target)
      : this.records.get(target);
    if (!record) return null;
    record.cancelled = false;
    return await this.hydrate(
      record.element,
      record.declaration,
      context,
    );
  }

  async dispose(root = null) {
    const disposed = [];
    for (const record of [...this.active]) {
      if (
        root
        && record.element !== root
        && !root.contains?.(record.element)
      ) continue;
      if (record.state === 'disposed') continue;
      record.cancelled = true;
      this.metrics.cancelled++;
      this._clearTrigger(record);
      record.state = 'disposing';
      record.element?.setAttribute?.('data-rn-island-state', record.state);
      try { await record.scope?.dispose?.(); } catch {}
      if (record.mountCount > record.unmountCount) record.unmountCount++;
      record.state = 'disposed';
      this.metrics.disposed++;
      record.element?.setAttribute?.('data-rn-island-state', record.state);
      this.records.delete(record.element);
      this.active.delete(record);
      disposed.push(record);
    }
    return disposed;
  }

  snapshot() {
    return {
      registered: [...this.registry.keys()].sort(),
      active: [...this.active].map((record) => ({
        name: record.name,
        mode: record.mode,
        state: record.state,
        mountCount: record.mountCount,
        unmountCount: record.unmountCount,
        error: record.error?.message || null,
      })),
      metrics: { ...this.metrics },
      states: STATES,
    };
  }
}

export default IslandRuntime;
