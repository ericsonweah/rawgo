'use strict';

import { UniversalViewHydrationError } from '../errors/UniversalViewBrowserError.js';
import { emit, timeoutPromise } from '../support/safe.js';

function mountFunction(module) {
  return module?.mount
    || module?.hydrate
    || module?.activate
    || module?.default?.mount
    || module?.default?.hydrate
    || module?.default?.activate
    || module?.default
    || module;
}

async function disposeValue(value) {
  if (!value) return;
  if (typeof value === 'function') return await value();
  if (typeof value?.[Symbol.asyncDispose] === 'function') return await value[Symbol.asyncDispose]();
  if (typeof value?.[Symbol.dispose] === 'function') return value[Symbol.dispose]();
  for (const method of ['dispose', 'unmount', 'deactivate', 'close', 'destroy', 'stop']) {
    if (typeof value?.[method] === 'function') return await value[method]();
  }
}

export class CompanionRuntime {
  constructor(options = {}) {
    this.modulePolicy = options.modulePolicy;
    this.timeoutMs = Number(options.timeoutMs) || 15_000;
    this.records = new Map();
    this.pending = new Map();
    this.inflight = new Map();
    this.metrics = {
      mounted: 0,
      failed: 0,
      disposed: 0,
      cancelled: 0,
      deduped: 0,
    };
  }

  async mountAll(root, declarations = [], context = {}) {
    const mounted = [];
    for (const declaration of declarations || []) {
      const record = await this.mount(root, declaration, context);
      if (record) mounted.push(record);
    }
    return mounted;
  }

  async mount(root, declaration, context = {}) {
    const id = String(
      declaration.id
      || declaration.module
      || `companion:${this.records.size + this.inflight.size}`,
    );
    const descriptorId = context.descriptor?.id || 'view';
    const key = `${descriptorId}:${id}`;
    if (this.records.has(key)) {
      this.metrics.deduped++;
      return this.records.get(key);
    }
    if (this.inflight.has(key)) {
      this.metrics.deduped++;
      return await this.inflight.get(key);
    }

    const operation = this._mount(
      root,
      declaration,
      { ...context, descriptorId },
      { id, key },
    ).finally(() => {
      this.inflight.delete(key);
      this.pending.delete(key);
    });
    this.inflight.set(key, operation);
    return await operation;
  }

  async _mount(root, declaration, context, identity) {
    const { id, key } = identity;
    const scope = context.scope?.child?.({
      root,
      descriptor: context.descriptor,
      context: context.viewContext,
    }) || context.scope;
    scope?.activate?.();
    const controller = new AbortController();
    const pending = {
      id,
      key,
      descriptorId: context.descriptorId,
      scope,
      controller,
      cancelled: false,
    };
    this.pending.set(key, pending);
    scope?.own?.(() => controller.abort(), {
      label: `companion:${id}:abort`,
    });

    try {
      const module = await this.modulePolicy.import(
        declaration.module || declaration.specifier,
        {
          descriptorId: context.descriptorId,
          companion: id,
          signal: controller.signal,
        },
      );
      if (pending.cancelled || controller.signal.aborted || scope?.signal?.aborted) {
        return {
          id,
          key,
          descriptorId: context.descriptorId,
          declaration,
          scope: null,
          state: 'disposed',
          mountCount: 0,
          unmountCount: 0,
        };
      }
      const mount = mountFunction(module);
      if (typeof mount !== 'function') {
        throw new UniversalViewHydrationError(
          `Companion '${id}' does not export mount(), hydrate(), or activate().`,
          { code: 'UNIVERSAL_VIEW_COMPANION_MOUNT_MISSING' },
        );
      }
      const result = await timeoutPromise(
        mount(root, {
          ...context,
          scope,
          signal: controller.signal,
          companion: declaration,
          module,
        }),
        declaration.timeoutMs || this.timeoutMs,
        {
          controller,
          code: 'UNIVERSAL_VIEW_COMPANION_TIMEOUT',
          message: `Companion '${id}' timed out.`,
        },
      );
      if (pending.cancelled || controller.signal.aborted || scope?.signal?.aborted) {
        try { await disposeValue(result); } catch {}
        return {
          id,
          key,
          descriptorId: context.descriptorId,
          declaration,
          scope: null,
          state: 'disposed',
          mountCount: 0,
          unmountCount: 0,
        };
      }
      scope?.own?.(result, { label: `companion:${id}:cleanup` });
      const record = {
        id,
        key,
        descriptorId: context.descriptorId,
        declaration,
        module,
        scope,
        state: 'mounted',
        mountCount: 1,
        unmountCount: 0,
      };
      this.records.set(key, record);
      this.metrics.mounted++;
      emit(root, 'rawnode:view:companion:mounted', {
        id,
        descriptorId: context.descriptorId,
      });
      return record;
    } catch (error) {
      if (pending.cancelled || controller.signal.aborted || scope?.signal?.aborted) {
        try { await scope?.dispose?.({ reason: error }); } catch {}
        return {
          id,
          key,
          descriptorId: context.descriptorId,
          declaration,
          scope: null,
          state: 'disposed',
          mountCount: 0,
          unmountCount: 0,
        };
      }
      this.metrics.failed++;
      try { await scope?.dispose?.({ reason: error }); } catch {}
      emit(root, 'rawnode:view:companion:error', {
        id,
        descriptorId: context.descriptorId,
        error,
      });
      if (declaration.required !== false) throw error;
      return {
        id,
        key,
        descriptorId: context.descriptorId,
        declaration,
        scope: null,
        state: 'failed',
        error,
        mountCount: 0,
        unmountCount: 0,
      };
    }
  }

  async dispose(descriptorId = null) {
    const disposed = [];
    for (const [key, pending] of [...this.pending]) {
      if (descriptorId && pending.descriptorId !== descriptorId) continue;
      pending.cancelled = true;
      this.metrics.cancelled++;
      try { pending.controller.abort(); } catch {}
      try { await pending.scope?.dispose?.(); } catch {}
      this.pending.delete(key);
      disposed.push({
        id: pending.id,
        descriptorId: pending.descriptorId,
        state: 'disposed',
        pending: true,
      });
    }
    for (const [key, record] of [...this.records]) {
      if (descriptorId && record.descriptorId !== descriptorId) continue;
      try { await record.scope?.dispose?.(); } catch {}
      record.state = 'disposed';
      if (record.mountCount > record.unmountCount) record.unmountCount++;
      this.metrics.disposed++;
      this.records.delete(key);
      disposed.push(record);
    }
    return disposed;
  }

  snapshot() {
    return {
      active: [...this.records.values()].map((record) => ({
        id: record.id,
        state: record.state,
        descriptorId: record.descriptorId,
        mountCount: record.mountCount,
        unmountCount: record.unmountCount,
      })),
      pending: [...this.pending.values()].map((record) => ({
        id: record.id,
        descriptorId: record.descriptorId,
        cancelled: record.cancelled,
      })),
      inflight: [...this.inflight.keys()],
      metrics: { ...this.metrics },
    };
  }
}

export default CompanionRuntime;
