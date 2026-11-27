'use strict';

import { RECOVERY_HEADERS } from './ClientRecovery.js';
import { renderingError } from './RenderContract.js';

const CONFLICT_CODES = new Set([
  'NEXOS_RECOVERY_EPOCH_MISMATCH',
  'NEXOS_RUNTIME_GENERATION_STALE',
  'NEXOS_BUILD_MISMATCH',
]);

/**
 * First-class optimistic UI state container with automatic rollback on R1.49 epoch conflict (409 Conflict).
 */
export function useOptimistic(initialState, reducer = (state, patch) => ({ ...state, ...patch }), options = {}) {
  let authoritativeState = cloneValue(initialState);
  let pendingMutations = [];
  let projectedState = cloneValue(initialState);
  const listeners = new Set();
  let seq = 0;

  const recompute = () => {
    let acc = cloneValue(authoritativeState);
    for (const item of pendingMutations) {
      acc = reducer(acc, item.payload);
    }
    projectedState = acc;
    return projectedState;
  };

  const notify = (meta = {}) => {
    const snapshot = Object.freeze({
      state: projectedState,
      authoritativeState,
      pendingCount: pendingMutations.length,
      ...meta,
    });
    for (const fn of listeners) {
      fn(snapshot);
    }
  };

  const applyOptimistic = (payload, mutationId = `opt-${++seq}`) => {
    pendingMutations.push({
      id: String(mutationId),
      payload: cloneValue(payload),
      timestamp: Date.now(),
    });
    recompute();
    notify({ optimisticApplied: true, mutationId: String(mutationId) });
    return projectedState;
  };

  const commit = (nextAuthoritativeState, mutationId = null) => {
    if (nextAuthoritativeState !== undefined) {
      authoritativeState = cloneValue(nextAuthoritativeState);
    }
    if (mutationId === null || mutationId === '*') {
      pendingMutations = [];
    } else {
      pendingMutations = pendingMutations.filter((m) => m.id !== String(mutationId));
    }
    recompute();
    notify({ committed: true, mutationId });
    return projectedState;
  };

  const rollback = (mutationId = '*', reason = 'optimistic-rollback', extra = {}) => {
    if (mutationId === '*' || mutationId === null) {
      pendingMutations = [];
    } else {
      pendingMutations = pendingMutations.filter((m) => m.id !== String(mutationId));
    }
    recompute();
    notify({ rolledBack: true, reason, mutationId, ...extra });
    return projectedState;
  };

  const executeMutation = async (payload, invokeFn, execOptions = {}) => {
    const id = String(execOptions.idempotencyKey || `mut-${++seq}`);
    applyOptimistic(payload, id);
    try {
      const response = await invokeFn(payload, { idempotencyKey: id });
      const nextState = typeof execOptions.extractState === 'function'
        ? execOptions.extractState(response, authoritativeState)
        : (response?.data ?? response ?? authoritativeState);
      commit(nextState, id);
      return Object.freeze({
        ok: true,
        rolledBack: false,
        idempotencyKey: id,
        state: projectedState,
        response,
      });
    } catch (err) {
      const isEpochConflict = err?.status === 409 || CONFLICT_CODES.has(err?.code);
      rollback(isEpochConflict ? '*' : id, err?.code || 'mutation-failed', {
        conflictStatus: err?.status || 0,
        epochConflict: isEpochConflict,
      });
      if (isEpochConflict) {
        const handler = execOptions.onEpochConflict || options.onEpochConflict;
        if (typeof handler === 'function') {
          await handler(err);
        }
      }
      if (execOptions.throwOnError === true) {
        throw err;
      }
      return Object.freeze({
        ok: false,
        rolledBack: true,
        epochConflict: isEpochConflict,
        errorCode: err?.code || 'NEXOS_ACTION_FAILED',
        status: err?.status || 500,
        state: projectedState,
      });
    }
  };

  return Object.freeze({
    getState: () => projectedState,
    getAuthoritativeState: () => authoritativeState,
    getPendingMutations: () => Object.freeze([...pendingMutations]),
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    applyOptimistic,
    commit,
    rollback,
    executeMutation,
  });
}

/**
 * Offline mutation queue with FIFO replay, idempotency keys, optimistic UI integration,
 * and automatic rollback on R1.49 epoch conflict (409 Conflict).
 */
export class OfflineMutationQueue {
  constructor(options = {}) {
    this.actionClient = options.actionClient || null;
    this.optimistic = options.optimistic || null;
    this.online = options.online !== false;
    this.onEpochConflict = options.onEpochConflict || null;
    this.extractState = options.extractState || null;
    this.queue = [];
    this.seq = 0;
  }

  setOnline(online) {
    this.online = Boolean(online);
  }

  size() {
    return this.queue.length;
  }

  enqueue(actionName, { params = {}, body = {}, optimisticPayload, idempotencyKey } = {}) {
    const key = String(idempotencyKey || `offline-${actionName}-${++this.seq}`).trim();
    const patch = optimisticPayload !== undefined ? optimisticPayload : body;
    if (this.optimistic) {
      this.optimistic.applyOptimistic(patch, key);
    }
    const entry = {
      actionName,
      params,
      body,
      idempotencyKey: key,
      enqueuedAt: Date.now(),
    };
    this.queue.push(entry);
    return Object.freeze({
      queued: true,
      idempotencyKey: key,
      queueLength: this.queue.length,
      projectedState: this.optimistic ? this.optimistic.getState() : null,
    });
  }

  async flush() {
    if (!this.online) {
      return Object.freeze({ ok: false, offline: true, flushed: 0, remaining: this.queue.length });
    }
    let flushed = 0;
    while (this.queue.length > 0) {
      const item = this.queue[0];
      const fn = this.actionClient?.[item.actionName];
      if (typeof fn !== 'function') {
        throw renderingError('NEXOS_OFFLINE_ACTION_UNKNOWN', `Unknown offline action '${item.actionName}'.`);
      }
      try {
        const res = await fn({
          params: item.params,
          body: item.body,
          idempotencyKey: item.idempotencyKey,
        });
        this.queue.shift();
        flushed += 1;
        if (this.optimistic) {
          const nextAuth = typeof this.extractState === 'function'
            ? this.extractState(res, this.optimistic.getAuthoritativeState())
            : (res?.data ?? this.optimistic.getAuthoritativeState());
          this.optimistic.commit(nextAuth, item.idempotencyKey);
        }
      } catch (err) {
        const isEpochConflict = err?.status === 409 || CONFLICT_CODES.has(err?.code);
        if (isEpochConflict) {
          this.queue = [];
          if (this.optimistic) {
            this.optimistic.rollback('*', err.code || 'NEXOS_RECOVERY_EPOCH_MISMATCH', {
              conflictStatus: err.status || 409,
              epochConflict: true,
            });
          }
          if (typeof this.onEpochConflict === 'function') {
            await this.onEpochConflict(err);
          }
          return Object.freeze({
            ok: false,
            rolledBack: true,
            epochConflict: true,
            conflictCode: err.code || 'NEXOS_RECOVERY_EPOCH_MISMATCH',
            flushed,
            remaining: 0,
          });
        }
        throw err;
      }
    }
    return Object.freeze({
      ok: true,
      rolledBack: false,
      flushed,
      remaining: 0,
      state: this.optimistic ? this.optimistic.getState() : null,
    });
  }
}

/**
 * Speculative prefetch router with generation-fenced cache and nested layout diff application.
 */
export class SpeculativePrefetchRouter {
  constructor(options = {}) {
    this.runtime = options.runtime || null;
    this.fetch = options.fetch || options.runtime?.fetch || globalThis.fetch?.bind(globalThis) || null;
    this.ttlMs = Number(options.ttlMs) > 0 ? Number(options.ttlMs) : 30000;
    this.maxEntries = Number(options.maxEntries) > 0 ? Number(options.maxEntries) : 64;
    this.cache = new Map();
  }

  #cacheKey(fromPath, toPath, epoch) {
    return `${epoch || 'default'}::${fromPath || ''}->${toPath}`;
  }

  invalidateAll() {
    this.cache.clear();
  }

  async prefetch(toPath, options = {}) {
    if (!this.fetch) throw renderingError('NEXOS_PREFETCH_FETCH_MISSING', 'SpeculativePrefetchRouter requires fetch.');
    const fromPath = options.fromPath ?? this.runtime?.currentState?.pathname ?? '';
    const gen = this.runtime?.generation || options.generation;
    const key = this.#cacheKey(fromPath, toPath, gen?.epoch);
    const now = Date.now();
    const existing = this.cache.get(key);
    if (existing && existing.expiresAt > now) {
      return Object.freeze({ ok: true, cached: true, key, payload: existing.payload });
    }

    const baseUrl = this.runtime?.window?.location?.origin || options.baseUrl || 'http://localhost';
    const headers = {
      accept: 'application/vnd.nexos.page+json',
      ...(fromPath ? { 'x-nexos-from-path': fromPath } : {}),
      ...(gen ? {
        [RECOVERY_HEADERS.build]: gen.buildId,
        [RECOVERY_HEADERS.runtime]: gen.runtimeId,
        [RECOVERY_HEADERS.epoch]: gen.epoch,
      } : {}),
    };
    const res = await this.fetch(new URL(toPath, baseUrl).toString(), {
      method: 'GET',
      credentials: 'same-origin',
      headers,
    });
    if (!res.ok) {
      return Object.freeze({ ok: false, status: res.status });
    }
    const payload = await res.json();
    if (this.cache.size >= this.maxEntries) {
      const oldestKey = this.cache.keys().next().value;
      if (oldestKey !== undefined) this.cache.delete(oldestKey);
    }
    this.cache.set(key, {
      payload,
      epoch: gen?.epoch || '',
      expiresAt: now + this.ttlMs,
    });
    return Object.freeze({ ok: true, cached: false, key, payload });
  }

  getPrefetched(toPath, fromPath = '') {
    const epoch = this.runtime?.generation?.epoch || '';
    const key = this.#cacheKey(fromPath, toPath, epoch);
    const entry = this.cache.get(key);
    if (!entry) return null;
    if (entry.expiresAt <= Date.now() || entry.epoch !== epoch) {
      this.cache.delete(key);
      return null;
    }
    return entry.payload;
  }

  async navigate(toPath, options = {}) {
    const fromPath = options.fromPath ?? this.runtime?.currentState?.pathname ?? '';
    let payload = this.getPrefetched(toPath, fromPath);
    if (!payload) {
      const pref = await this.prefetch(toPath, { ...options, fromPath });
      if (!pref.ok) {
        throw renderingError('NEXOS_PREFETCH_NAVIGATION_FAILED', `Navigation to '${toPath}' failed (${pref.status}).`);
      }
      payload = pref.payload;
    }
    if (this.runtime && typeof this.runtime.applyNavigationPayload === 'function') {
      return await this.runtime.applyNavigationPayload(toPath, payload, options);
    }
    if (payload.layoutDiff && this.runtime?.document) {
      applyPartialLayoutDiff(this.runtime.document, payload.layoutDiff);
    }
    return Object.freeze({
      ok: true,
      pathname: toPath,
      routeId: payload.routeId,
      layoutDiff: payload.layoutDiff || null,
    });
  }
}

/**
 * Applies a partial nested layout diff to the DOM, swapping only the pivot layout outlet
 * (`[data-nexos-layout-outlet="<pivotLayoutId>"]`) and updating parallel named slots
 * (`[data-nexos-slot="<slotName>"]`) while preserving outer layouts and their islands.
 */
export function applyPartialLayoutDiff(document, layoutDiff) {
  if (!document || !layoutDiff) {
    throw renderingError('NEXOS_LAYOUT_DIFF_INVALID', 'applyPartialLayoutDiff requires document and layoutDiff.');
  }
  const selector = layoutDiff.targetOutletSelector || (
    layoutDiff.pivotLayoutId
      ? `[data-nexos-layout-outlet="${layoutDiff.pivotLayoutId}"]`
      : '[data-nexos-outlet]'
  );
  const targetOutlet = document.querySelector?.(selector) || document.querySelector?.('[data-nexos-outlet]');
  if (!targetOutlet) {
    throw renderingError('NEXOS_LAYOUT_OUTLET_MISSING', `Missing layout outlet for selector '${selector}'.`);
  }
  targetOutlet.innerHTML = String(layoutDiff.swappedLeafHtml ?? '');
  if (layoutDiff.toRouteId) {
    targetOutlet.setAttribute?.('data-nexos-active-leaf', layoutDiff.toRouteId);
  }

  const updatedSlotNames = [];
  if (layoutDiff.updatedSlots && typeof layoutDiff.updatedSlots === 'object') {
    for (const [slotName, slotHtml] of Object.entries(layoutDiff.updatedSlots)) {
      const slotEl = document.querySelector?.(`[data-nexos-slot="${slotName}"]`);
      if (slotEl) {
        slotEl.innerHTML = String(slotHtml ?? '');
        updatedSlotNames.push(slotName);
      }
    }
  }

  return Object.freeze({
    applied: true,
    pivotLayoutId: layoutDiff.pivotLayoutId || '',
    targetOutletSelector: selector,
    preservedLayoutIds: Array.isArray(layoutDiff.preservedLayoutIds) ? [...layoutDiff.preservedLayoutIds] : [],
    preservedIslands: Array.isArray(layoutDiff.preservedIslands) ? [...layoutDiff.preservedIslands] : [],
    updatedSlots: updatedSlotNames,
  });
}

/**
 * Applies an out-of-order streaming suspense `<template data-nexos-boundary="B1">` swap
 * into the corresponding `[data-nexos-suspense="B1"]` placeholder container.
 */
export function applySuspenseTemplateSwap(document, boundaryId) {
  const tpl = document?.querySelector?.(`template[data-nexos-boundary="${boundaryId}"]`);
  const placeholder = document?.querySelector?.(`[data-nexos-suspense="${boundaryId}"]`);
  if (!tpl || !placeholder) {
    return Object.freeze({ swapped: false, boundaryId });
  }
  placeholder.innerHTML = String(tpl.innerHTML ?? '');
  placeholder.setAttribute?.('data-nexos-suspense-resolved', 'true');
  tpl.remove?.();
  return Object.freeze({ swapped: true, boundaryId });
}

/**
 * Parses an RSC-style NexosJS Flight wire stream (`<rowId>:<kind>:<json>\n`) into structured rows.
 */
export function parseFlightStream(streamText) {
  const lines = String(streamText ?? '').trim().split('\n');
  const rows = [];
  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line) continue;
    const firstColon = line.indexOf(':');
    const secondColon = firstColon >= 0 ? line.indexOf(':', firstColon + 1) : -1;
    if (firstColon <= 0 || secondColon <= firstColon + 1) {
      throw renderingError('NEXOS_FLIGHT_PARSE_ERROR', `Malformed Flight row: ${line}`);
    }
    const rowId = Number.parseInt(line.slice(0, firstColon), 10);
    const kind = line.slice(firstColon + 1, secondColon);
    const payload = JSON.parse(line.slice(secondColon + 1));
    rows.push(Object.freeze({ rowId, kind, payload }));
  }
  return Object.freeze(rows);
}

function cloneValue(val) {
  if (val === null || typeof val !== 'object') return val;
  return JSON.parse(JSON.stringify(val));
}
