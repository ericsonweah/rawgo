'use strict';

export const RECOVERY_HEADERS = Object.freeze({
  build: 'x-nexos-build',
  runtime: 'x-nexos-runtime',
  epoch: 'x-nexos-epoch',
});

const EPOCH_RE = /^[A-Za-z][A-Za-z0-9_-]{0,47}$/;

export function normalizeEpoch(value) {
  const epoch = String(value ?? '').trim();
  if (!EPOCH_RE.test(epoch)) throw recoveryError('NEXOS_RECOVERY_EPOCH_INVALID', 'Invalid recovery epoch.', 400);
  return epoch;
}

export function normalizeHexId(value, code, label, status = 409) {
  const id = String(value ?? '').trim();
  if (!/^[a-f0-9]{64}$/.test(id)) throw recoveryError(code, `Invalid ${label}.`, status);
  return id;
}

export function recoveryError(code, message, status = 409, details = {}) {
  const error = new Error(message);
  error.name = 'NexosRecoveryError';
  error.code = code;
  error.status = status;
  error.details = Object.freeze({ ...details });
  return error;
}

export function readGenerationFromDocument(documentRef = globalThis.document) {
  const raw = documentRef?.querySelector?.('#nexos-state')?.textContent;
  const parsed = raw ? JSON.parse(raw) : null;
  return normalizeGeneration(parsed?.generation || parsed?.recovery);
}

export function normalizeGeneration(input = {}) {
  return Object.freeze({
    buildId: normalizeHexId(input?.buildId, 'NEXOS_BUILD_MISMATCH', 'build identity'),
    runtimeId: normalizeHexId(input?.runtimeId, 'NEXOS_RUNTIME_GENERATION_STALE', 'runtime generation'),
    epoch: normalizeEpoch(input?.epoch || 'r1-49'),
  });
}

export class ClientRecoveryCoordinator {
  #active = null;
  #cleanups = new Map();
  #retired = new Set();
  #events = [];

  constructor(options = {}) {
    if (options.generation) this.adopt(options.generation, 'bootstrap');
  }

  current() { return this.#active; }
  events() { return Object.freeze([...this.#events]); }

  adopt(input, reason = 'adopt') {
    const next = normalizeGeneration(input);
    const key = generationKey(next);
    if (this.#retired.has(key)) throw recoveryError('NEXOS_RUNTIME_GENERATION_RETIRED', 'Cannot adopt a retired recovery generation.');
    const previous = this.#active;
    const prevKey = previous ? generationKey(previous) : null;
    if (prevKey && prevKey !== key) this.retire(previous, `superseded:${reason}`);
    this.#active = next;
    if (!this.#cleanups.has(key)) this.#cleanups.set(key, new Set());
    this.#record('adopted', next, { reason, previous });
    return next;
  }

  headers(expected = this.#active) {
    const generation = this.assertActive(expected);
    return Object.freeze({
      [RECOVERY_HEADERS.build]: generation.buildId,
      [RECOVERY_HEADERS.runtime]: generation.runtimeId,
      [RECOVERY_HEADERS.epoch]: generation.epoch,
    });
  }

  assertActive(expected = this.#active) {
    const active = this.#active;
    if (!active) throw recoveryError('NEXOS_RECOVERY_UNINITIALIZED', 'Recovery generation is not initialized.');
    const target = expected ? normalizeGeneration(expected) : active;
    if (target.buildId !== active.buildId) throw recoveryError('NEXOS_BUILD_MISMATCH', 'Client build differs from active generation.');
    if (target.epoch !== active.epoch) throw recoveryError('NEXOS_RECOVERY_EPOCH_MISMATCH', 'Client recovery epoch is stale.');
    if (target.runtimeId !== active.runtimeId) throw recoveryError('NEXOS_RUNTIME_GENERATION_STALE', 'Client runtime generation is stale.');
    return active;
  }

  verifyResponse(headers = {}, expected = this.#active) {
    const active = this.assertActive(expected);
    const read = (name) => readHeader(headers, name);
    const buildId = read(RECOVERY_HEADERS.build);
    const runtimeId = read(RECOVERY_HEADERS.runtime);
    const epoch = read(RECOVERY_HEADERS.epoch);
    if (buildId !== active.buildId) {
      this.retire(active, 'response-build-mismatch');
      throw recoveryError('NEXOS_BUILD_MISMATCH', 'Server response belongs to another build.');
    }
    if (epoch !== active.epoch) {
      this.retire(active, 'response-epoch-mismatch');
      throw recoveryError('NEXOS_RECOVERY_EPOCH_MISMATCH', 'Server response belongs to another recovery epoch.');
    }
    if (runtimeId !== active.runtimeId) {
      this.retire(active, 'response-runtime-mismatch');
      throw recoveryError('NEXOS_RUNTIME_GENERATION_STALE', 'Server response belongs to another runtime generation.');
    }
    return active;
  }

  own(cleanup, expected = this.#active) {
    if (typeof cleanup !== 'function') throw new TypeError('Recovery cleanup must be a function.');
    const generation = this.assertActive(expected);
    const set = this.#cleanups.get(generationKey(generation));
    set.add(cleanup);
    return () => set.delete(cleanup);
  }

  retire(target = this.#active, reason = 'retired') {
    if (!target) return 0;
    const generation = normalizeGeneration(target);
    const key = generationKey(generation);
    this.#retired.add(key);
    if (this.#active && generationKey(this.#active) === key) this.#active = null;
    const cleanups = [...(this.#cleanups.get(key) || [])].reverse();
    this.#cleanups.delete(key);
    for (const cleanup of cleanups) {
      try { cleanup({ generation, reason }); } catch { /* Cleanup remains best-effort; retirement stays fail-closed. */ }
    }
    this.#record('retired', generation, { reason, count: cleanups.length });
    return cleanups.length;
  }

  #record(type, generation, details) {
    this.#events.push(Object.freeze({ type, generation, ...details }));
    if (this.#events.length > 64) this.#events.shift();
  }
}

function generationKey(generation) {
  return `${generation.buildId}:${generation.epoch}:${generation.runtimeId}`;
}

function readHeader(headers, name) {
  if (!headers) return '';
  if (typeof headers.get === 'function') return String(headers.get(name) || headers.get(name.toLowerCase()) || '').trim();
  const direct = headers[name] ?? headers[name.toLowerCase()];
  return Array.isArray(direct) ? '' : String(direct ?? '').trim();
}
