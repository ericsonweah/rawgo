// rawgo-js: Bounded Request Coordinator, Stale-Response Protection, Honest Failure Semantics & Form Validation
// Zero third-party dependencies.

import { announce, routeFocus } from './dom.mjs';

const IDEMPOTENT_METHODS = new Set(['GET', 'HEAD', 'OPTIONS']);

export class RequestOutcomeError extends Error {
  /**
   * @param {string} message
   * @param {object} details
   * @param {'aborted_before_effect'|'uncertain'|'network_error'|'timeout'|'queue_overflow'|'http_error'} details.outcome
   * @param {string} [details.method]
   * @param {string} [details.url]
   * @param {number} [details.status]
   * @param {boolean} [details.stale]
   */
  constructor(message, details = {}) {
    super(message);
    this.name = 'RequestOutcomeError';
    this.outcome = details.outcome || 'network_error';
    this.uncertainOutcome = this.outcome === 'uncertain';
    this.method = details.method || 'GET';
    this.url = details.url || '';
    this.status = details.status || 0;
    this.stale = Boolean(details.stale);
    this.cause = details.cause;
  }
}

/**
 * Discovers a same-origin CSRF token from options or the document's <meta name="csrf-token">.
 * @param {Document|null} doc
 * @param {string} [explicitToken]
 * @returns {string}
 */
export function resolveCSRFToken(doc = typeof document !== 'undefined' ? document : null, explicitToken = '') {
  if (explicitToken) {
    return String(explicitToken);
  }
  if (!doc || typeof doc.querySelector !== 'function') {
    return '';
  }
  const meta = doc.querySelector('meta[name="csrf-token"], meta[name="rawgo-csrf-token"]');
  return meta ? (meta.getAttribute('content') || '').trim() : '';
}

function isSameOriginURL(rawUrl, loc = typeof location !== 'undefined' ? location : null) {
  if (!rawUrl || typeof rawUrl !== 'string') {
    return true;
  }
  if (rawUrl.startsWith('/') && !rawUrl.startsWith('//')) {
    return true;
  }
  if (!loc || !loc.origin) {
    return !/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(rawUrl);
  }
  try {
    const parsed = new URL(rawUrl, loc.origin);
    return parsed.origin === loc.origin;
  } catch (_) {
    return false;
  }
}

/**
 * Creates a bounded request pool with cancellation, timeout, concurrency keys, and stale-response discarding.
 * @param {object} [options]
 * @param {number} [options.maxConcurrent=6]
 * @param {number} [options.maxQueueSize=64]
 * @param {number} [options.timeoutMs=15000]
 * @param {typeof fetch} [options.fetchImpl]
 * @param {string} [options.csrfToken]
 * @param {object} [options.diagnostics]
 */
export function createRequestPool(options = {}) {
  const maxConcurrent = Math.max(1, Number(options.maxConcurrent) || 6);
  const maxQueueSize = Math.max(1, Number(options.maxQueueSize) || 64);
  const defaultTimeoutMs = Math.max(0, Number(options.timeoutMs ?? 15000));
  const fetchFn = options.fetchImpl || (typeof fetch === 'function' ? fetch.bind(globalThis) : null);
  const diagnostics = options.diagnostics || null;

  let activeCount = 0;
  let seqCounter = 0;
  let disposed = false;
  const queue = [];
  const activeControllers = new Set();
  const keyedInFlight = new Map(); // concurrencyKey -> { seq, controller }
  const latestSeqByKey = new Map(); // concurrencyKey -> seq

  function pumpQueue() {
    while (!disposed && activeCount < maxConcurrent && queue.length > 0) {
      const nextJob = queue.shift();
      if (nextJob.controller.signal.aborted) {
        continue;
      }
      executeJob(nextJob);
    }
  }

  async function executeJob(job) {
    activeCount += 1;
    job.dispatched = true;
    const { url, init, method, timeoutMs, controller, key, seq, resolve, reject } = job;

    let timeoutId = null;
    let timedOut = false;
    if (timeoutMs > 0) {
      timeoutId = setTimeout(() => {
        timedOut = true;
        controller.abort(new DOMException('Request timed out', 'TimeoutError'));
      }, timeoutMs);
    }

    try {
      if (!fetchFn) {
        throw new Error('Global fetch API is unavailable');
      }
      const response = await fetchFn(url, {
        ...init,
        method,
        signal: controller.signal,
      });

      const isStale = Boolean(key && latestSeqByKey.get(key) !== seq);
      if (isStale) {
        throw new RequestOutcomeError('Response discarded because a newer request superseded it', {
          outcome: 'aborted_before_effect',
          method,
          url,
          status: response.status,
          stale: true,
        });
      }

      const reloadHeader =
        response.headers && typeof response.headers.get === 'function'
          ? response.headers.get('X-RawGo-JS-Reload') || response.headers.get('X-RawGo-Reload')
          : null;
      const redirectHeader =
        response.headers && typeof response.headers.get === 'function'
          ? response.headers.get('X-RawGo-JS-Location') || response.headers.get('X-RawGo-Redirect')
          : null;

      const contentType =
        (response.headers && typeof response.headers.get === 'function' && response.headers.get('content-type')) || '';

      let data = null;
      let text = '';
      if (contentType.includes('application/json')) {
        text = await response.text();
        data = text ? JSON.parse(text) : null;
      } else {
        text = await response.text();
        data = text;
      }

      if (key && latestSeqByKey.get(key) !== seq) {
        throw new RequestOutcomeError('Response body discarded because a newer request superseded it', {
          outcome: 'aborted_before_effect',
          method,
          url,
          status: response.status,
          stale: true,
        });
      }

      resolve({
        ok: response.ok,
        status: response.status,
        statusText: response.statusText,
        headers: response.headers,
        contentType,
        text,
        data,
        stale: false,
        reloadRequired: reloadHeader === 'true' || reloadHeader === '1',
        redirectTo: redirectHeader || '',
      });
    } catch (err) {
      if (err instanceof RequestOutcomeError) {
        if (diagnostics) diagnostics.increment('requestsAborted', 1);
        reject(err);
        return;
      }
      const isAbort =
        controller.signal.aborted ||
        (err && (err.name === 'AbortError' || err.name === 'TimeoutError'));

      if (isAbort) {
        if (diagnostics) diagnostics.increment('requestsAborted', 1);
        const isIdempotent = IDEMPOTENT_METHODS.has(method);
        const outcome = !isIdempotent && job.dispatched ? 'uncertain' : timedOut ? 'timeout' : 'aborted_before_effect';
        if (outcome === 'uncertain' && diagnostics) {
          diagnostics.increment('requestsUncertain', 1);
        }
        const stale = Boolean(key && latestSeqByKey.get(key) !== seq);
        reject(
          new RequestOutcomeError(
            outcome === 'uncertain'
              ? `Non-idempotent ${method} request to ${url} was aborted after dispatch; server side-effect outcome is uncertain`
              : timedOut
              ? `Request to ${url} timed out after ${timeoutMs}ms`
              : `Request to ${url} was cancelled`,
            { outcome, method, url, stale, cause: err }
          )
        );
        return;
      }

      if (diagnostics) {
        diagnostics.increment('requestsFailed', 1);
        diagnostics.increment('errorsTotal', 1);
      }
      reject(
        new RequestOutcomeError(err && err.message ? err.message : 'Network request failed', {
          outcome: 'network_error',
          method,
          url,
          cause: err,
        })
      );
    } finally {
      if (timeoutId !== null) {
        clearTimeout(timeoutId);
      }
      activeControllers.delete(controller);
      if (key) {
        const currentKeyed = keyedInFlight.get(key);
        if (currentKeyed && currentKeyed.seq === seq) {
          keyedInFlight.delete(key);
        }
      }
      activeCount = Math.max(0, activeCount - 1);
      pumpQueue();
    }
  }

  /**
   * Executes a managed HTTP request through the bounded pool.
   * @param {string} url
   * @param {object} [reqOptions]
   * @param {string} [reqOptions.method='GET']
   * @param {HeadersInit} [reqOptions.headers]
   * @param {BodyInit} [reqOptions.body]
   * @param {AbortSignal} [reqOptions.signal]
   * @param {number} [reqOptions.timeoutMs]
   * @param {string} [reqOptions.concurrencyKey]
   * @param {'latest'|'drop'|'parallel'} [reqOptions.strategy='latest']
   */
  function request(url, reqOptions = {}) {
    if (disposed) {
      return Promise.reject(
        new RequestOutcomeError('Request pool has been disposed', {
          outcome: 'aborted_before_effect',
          method: reqOptions.method || 'GET',
          url,
        })
      );
    }

    const method = String(reqOptions.method || 'GET').toUpperCase();
    const key = reqOptions.concurrencyKey ? String(reqOptions.concurrencyKey) : '';
    const strategy = reqOptions.strategy || (IDEMPOTENT_METHODS.has(method) ? 'latest' : 'drop');

    if (key && keyedInFlight.has(key)) {
      const prev = keyedInFlight.get(key);
      if (strategy === 'drop') {
        return Promise.reject(
          new RequestOutcomeError(`Duplicate request dropped while "${key}" is already in flight`, {
            outcome: 'aborted_before_effect',
            method,
            url,
          })
        );
      }
      if (strategy === 'latest') {
        prev.controller.abort(new DOMException('Superseded by newer request', 'AbortError'));
        keyedInFlight.delete(key);
      }
    }

    if (activeCount >= maxConcurrent && queue.length >= maxQueueSize) {
      return Promise.reject(
        new RequestOutcomeError(`Request queue capacity (${maxQueueSize}) exceeded`, {
          outcome: 'queue_overflow',
          method,
          url,
        })
      );
    }

    seqCounter += 1;
    const seq = seqCounter;
    if (key) {
      latestSeqByKey.set(key, seq);
    }

    const controller = new AbortController();
    activeControllers.add(controller);
    if (key) {
      keyedInFlight.set(key, { seq, controller });
    }

    if (reqOptions.signal && typeof reqOptions.signal.addEventListener === 'function') {
      if (reqOptions.signal.aborted) {
        controller.abort(reqOptions.signal.reason);
      } else {
        reqOptions.signal.addEventListener('abort', () => controller.abort(reqOptions.signal.reason), { once: true });
      }
    }

    const headers = new Headers(reqOptions.headers || {});
    if (!headers.has('X-Requested-With')) {
      headers.set('X-Requested-With', 'XMLHttpRequest');
    }
    if (!headers.has('X-RawGo-JS')) {
      headers.set('X-RawGo-JS', '1');
    }
    if (!IDEMPOTENT_METHODS.has(method) && isSameOriginURL(url)) {
      const csrf = resolveCSRFToken(typeof document !== 'undefined' ? document : null, options.csrfToken);
      if (csrf && !headers.has('X-CSRF-Token')) {
        headers.set('X-CSRF-Token', csrf);
      }
    }

    if (diagnostics) {
      diagnostics.increment('requestsTotal', 1);
    }

    return new Promise((resolve, reject) => {
      const job = {
        url,
        method,
        init: {
          ...reqOptions,
          headers,
        },
        timeoutMs: reqOptions.timeoutMs !== undefined ? Number(reqOptions.timeoutMs) : defaultTimeoutMs,
        controller,
        key,
        seq,
        dispatched: false,
        resolve,
        reject,
      };

      if (controller.signal.aborted) {
        activeControllers.delete(controller);
        if (key && keyedInFlight.get(key)?.seq === seq) {
          keyedInFlight.delete(key);
        }
        if (diagnostics) diagnostics.increment('requestsAborted', 1);
        reject(
          new RequestOutcomeError(`Request to ${url} was cancelled before dispatch`, {
            outcome: 'aborted_before_effect',
            method,
            url,
          })
        );
        return;
      }

      if (activeCount < maxConcurrent) {
        executeJob(job);
      } else {
        queue.push(job);
      }
    });
  }

  function abortAll(reason = 'Request pool aborted') {
    while (queue.length > 0) {
      const queued = queue.shift();
      queued.controller.abort(reason);
      queued.reject(
        new RequestOutcomeError(String(reason), {
          outcome: 'aborted_before_effect',
          method: queued.method,
          url: queued.url,
        })
      );
    }
    for (const ctrl of Array.from(activeControllers)) {
      ctrl.abort(reason);
    }
    activeControllers.clear();
    keyedInFlight.clear();
  }

  function dispose() {
    if (disposed) {
      return;
    }
    disposed = true;
    abortAll('Request pool disposed');
  }

  return {
    request,
    abortAll,
    dispose,
    get activeCount() {
      return activeCount;
    },
    get queuedCount() {
      return queue.length;
    },
  };
}

/**
 * Clears validation state (`aria-invalid` and error messages) inside a form element.
 * @param {HTMLFormElement} formEl
 */
export function clearFormValidationErrors(formEl) {
  if (!formEl || typeof formEl.querySelectorAll !== 'function') {
    return;
  }
  for (const field of Array.from(formEl.querySelectorAll('[aria-invalid="true"]'))) {
    field.removeAttribute('aria-invalid');
  }
  for (const errSlot of Array.from(formEl.querySelectorAll('[data-rg-error-for]'))) {
    errSlot.textContent = '';
    errSlot.hidden = true;
  }
  const summary = formEl.querySelector('[data-rg-form-summary]');
  if (summary) {
    summary.textContent = '';
    summary.hidden = true;
  }
}

/**
 * Binds structured validation errors (`{ message, errors: { field: ["msg"] } }`) onto a form,
 * synchronizes `aria-invalid` and `aria-describedby`, announces the summary, and routes focus.
 * @param {HTMLFormElement} formEl
 * @param {object} payload
 */
export function bindFormValidationErrors(formEl, payload = {}) {
  if (!formEl || !payload || typeof payload !== 'object') {
    return;
  }
  clearFormValidationErrors(formEl);

  const errorsMap = payload.errors && typeof payload.errors === 'object' ? payload.errors : {};
  const fieldNames = Object.keys(errorsMap);
  let firstInvalidControl = null;

  for (const fieldName of fieldNames) {
    if (fieldName === '__proto__' || fieldName === 'constructor' || fieldName === 'prototype') {
      continue;
    }
    const rawMsg = errorsMap[fieldName];
    const message = Array.isArray(rawMsg) ? String(rawMsg[0] || '') : String(rawMsg || '');
    if (!message) {
      continue;
    }

    const control = formEl.querySelector(`[name="${CSS && CSS.escape ? CSS.escape(fieldName) : fieldName}"]`);
    let errEl = formEl.querySelector(
      `[data-rg-error-for="${CSS && CSS.escape ? CSS.escape(fieldName) : fieldName}"]`
    );

    if (control) {
      control.setAttribute('aria-invalid', 'true');
      if (!firstInvalidControl) {
        firstInvalidControl = control;
      }
      if (!errEl && control.parentElement && formEl.ownerDocument) {
        errEl = formEl.ownerDocument.createElement('div');
        errEl.setAttribute('data-rg-error-for', fieldName);
        errEl.className = 'rg-field-error';
        control.insertAdjacentElement('afterend', errEl);
      }
      if (errEl) {
        if (!errEl.id) {
          errEl.id = `rg-err-${fieldName.replace(/[^a-zA-Z0-9_-]/g, '-')}`;
        }
        const existingDesc = (control.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean);
        if (!existingDesc.includes(errEl.id)) {
          existingDesc.push(errEl.id);
          control.setAttribute('aria-describedby', existingDesc.join(' '));
        }
      }
    }

    if (errEl) {
      errEl.textContent = message;
      errEl.hidden = false;
    }
  }

  const summaryText =
    payload.message ||
    (fieldNames.length > 0 ? `Please correct ${fieldNames.length} highlighted field(s).` : 'Validation failed.');

  const summaryEl = formEl.querySelector('[data-rg-form-summary]');
  if (summaryEl) {
    summaryEl.textContent = summaryText;
    summaryEl.hidden = false;
    summaryEl.setAttribute('role', 'alert');
  }

  announce(summaryText, 'assertive', formEl.ownerDocument);
  if (firstInvalidControl && typeof firstInvalidControl.focus === 'function') {
    try {
      firstInvalidControl.focus();
    } catch (_) {}
  } else if (summaryEl) {
    routeFocus(summaryEl);
  }
}
