'use strict';
import { ClientRecoveryCoordinator, readGenerationFromDocument } from './ClientRecovery.js';

export function createHttpClient(manifest, options = {}) {
  if (!manifest || manifest.kind !== 'nexos.http-client') throw new TypeError('Invalid HTTP client manifest.');
  const fetchImpl = options.fetch || globalThis.fetch;
  if (typeof fetchImpl !== 'function') throw new TypeError('createHttpClient requires fetch.');
  const baseUrl = String(options.baseUrl || globalThis.location?.origin || 'http://127.0.0.1');
  const recovery = options.recovery instanceof ClientRecoveryCoordinator
    ? options.recovery
    : new ClientRecoveryCoordinator({ generation: options.generation || readGenerationFromDocument(options.document) });
  return Object.freeze(Object.fromEntries([
    ['recovery', recovery],
    ...manifest.operations.map((op) => [op.id, async (input = {}) => {
      const generation = recovery.assertActive();
      if (input.headers && Object.keys(input.headers).some(k => k.toLowerCase() !== 'x-request-id')) throw httpError('NEXOS_CLIENT_HEADER_FORBIDDEN', 400);
      const url = new URL(bindPath(op.path, input.params), baseUrl);
      for (const [k, v] of Object.entries(input.query || {}).sort(([a], [b]) => a.localeCompare(b))) {
        if (v !== undefined) url.searchParams.set(k, String(v));
      }
      const res = await fetchImpl(url.toString(), {
        method: op.method, credentials: 'same-origin', signal: input.signal,
        headers: {
          accept: 'application/json',
          ...recovery.headers(generation),
          ...(input.headers?.['x-request-id'] ? { 'x-request-id': String(input.headers['x-request-id']) } : {}),
        },
      });
      const payload = await res.json();
      if (!res.ok || payload?.ok !== true) {
        if (['NEXOS_BUILD_MISMATCH', 'NEXOS_RUNTIME_GENERATION_STALE', 'NEXOS_RECOVERY_EPOCH_MISMATCH'].includes(payload?.error?.code)) {
          recovery.retire(generation, payload.error.code);
        }
        throw httpError(payload?.error?.code || 'NEXOS_HTTP_READ_FAILED', res.status);
      }
      recovery.verifyResponse(res.headers, generation);
      return payload.data;
    }]),
  ]));
}

function bindPath(template, params = {}) {
  return String(template).replace(/:([A-Za-z0-9_]+)/g, (_, name) => {
    const value = params?.[name];
    if (typeof value !== 'string' || !value || value.includes('/') || value === '.' || value === '..') throw httpError('NEXOS_CLIENT_PARAM_INVALID', 400);
    const dec = decodeURIComponent(value);
    if (dec.includes('/') || dec.includes('\\') || dec.includes('\0')) throw httpError('NEXOS_CLIENT_PARAM_INVALID', 400);
    return encodeURIComponent(dec);
  });
}

function httpError(code, status) {
  return Object.assign(new Error(code), { name: 'NexosHttpClientError', code, status });
}
