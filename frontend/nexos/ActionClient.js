'use strict';
import { ClientRecoveryCoordinator, readGenerationFromDocument } from './ClientRecovery.js';

export function createActionClient(contracts = [], options = {}) {
  const fetchImpl = options.fetch || globalThis.fetch;
  if (typeof fetchImpl !== 'function') throw new TypeError('createActionClient requires fetch.');
  const baseUrl = String(options.baseUrl || globalThis.location?.origin || 'http://127.0.0.1');
  const recovery = options.recovery instanceof ClientRecoveryCoordinator
    ? options.recovery
    : new ClientRecoveryCoordinator({ generation: options.generation || readGenerationFromDocument(options.document) });
  let csrfToken = options.csrfToken || null;
  let counter = 0;
  const invoke = async (contract, { params = {}, body = {}, idempotencyKey, stepUpToken, headers = {}, signal } = {}) => {
    const generation = recovery.assertActive();
    if (headers && Object.keys(headers).some(k => !['x-request-id'].includes(k.toLowerCase()))) throw clientError('NEXOS_CLIENT_HEADER_FORBIDDEN', 400);
    const path = bindPath(contract.path, params, contract.parameters || []);
    const token = csrfToken || (csrfToken = await fetchCsrf(fetchImpl, baseUrl, `${path}/csrf`, signal, recovery, generation));
    const key = String(idempotencyKey || `${contract.id}-${++counter}`).trim();
    if (!/^[A-Za-z0-9._:-]{8,128}$/.test(key)) throw clientError('NEXOS_IDEMPOTENCY_KEY_INVALID', 400);
    const res = await fetchImpl(new URL(path, baseUrl).toString(), {
      method: 'POST', credentials: 'same-origin', signal,
      headers: {
        accept: 'application/json',
        'content-type': 'application/json',
        'idempotency-key': key,
        'x-csrf-token': token,
        ...recovery.headers(generation),
        ...(stepUpToken ? { 'x-nexos-step-up': String(stepUpToken) } : {}),
        ...(headers['x-request-id'] ? { 'x-request-id': String(headers['x-request-id']) } : {}),
      },
      body: JSON.stringify(body ?? {}),
    });
    const payload = await res.json();
    if (!res.ok || payload?.ok !== true) {
      if (['NEXOS_BUILD_MISMATCH', 'NEXOS_RUNTIME_GENERATION_STALE', 'NEXOS_RECOVERY_EPOCH_MISMATCH'].includes(payload?.error?.code)) {
        recovery.retire(generation, payload.error.code);
      }
      throw Object.assign(clientError(payload?.error?.code || 'NEXOS_ACTION_FAILED', res.status), {
        replayed: payload?.replayed === true, uncertainOutcome: res.status >= 500 || payload?.error?.code === 'NEXOS_ACTION_TIMEOUT',
      });
    }
    recovery.verifyResponse(res.headers, generation);
    return Object.freeze({ status: res.status, data: payload.data, replayed: payload.replayed === true, effectsPending: res.status === 202 || payload.effectsPending === true, idempotencyKey: key });
  };
  return Object.freeze({
    recovery,
    ...Object.fromEntries(contracts.map(contract => [contract.actionName || contract.id, options => invoke(contract, options)])),
  });
}

async function fetchCsrf(fetchImpl, baseUrl, path, signal, recovery, generation) {
  const res = await fetchImpl(new URL(path, baseUrl).toString(), {
    method: 'GET',
    credentials: 'same-origin',
    signal,
    headers: { accept: 'application/json', ...recovery.headers(generation) },
  });
  const payload = await res.json();
  if (!res.ok || !payload?.csrfToken) throw clientError(payload?.error?.code || 'NEXOS_CSRF_BOOTSTRAP_FAILED', res.status);
  recovery.verifyResponse(res.headers, generation);
  return payload.csrfToken;
}

function bindPath(template, params, defs) {
  return String(template).replace(/:([A-Za-z0-9_]+)\*?/g, (_, name) => {
    const def = defs.find(entry => entry.name === name);
    const value = params?.[name];
    if (!def || typeof value !== 'string' || !value || value.includes('/') || value === '.' || value === '..') throw clientError('NEXOS_CLIENT_PARAM_INVALID', 400);
    const dec = decodeURIComponent(value);
    if (dec.includes('/') || dec.includes('\\') || dec.includes('\0')) throw clientError('NEXOS_CLIENT_PARAM_INVALID', 400);
    return encodeURIComponent(dec);
  });
}

function clientError(code, status) {
  return Object.assign(new Error(code), { name: 'NexosActionClientError', code, status });
}
