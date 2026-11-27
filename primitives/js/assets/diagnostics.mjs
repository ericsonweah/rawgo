// rawgo-js: Opt-In Diagnostics & Bounded Telemetry
// Zero third-party dependencies. Safe by default with secret redaction.

const SENSITIVE_KEY_RE = /(password|passwd|secret|token|authorization|cookie|api[-_]?key|csrf|session)/i;

/**
 * Redacts sensitive keys from diagnostic metadata objects.
 * @param {unknown} value
 * @param {number} [depth=0]
 * @returns {unknown}
 */
export function redactDiagnosticData(value, depth = 0) {
  if (depth > 4 || value === null || value === undefined) {
    return value;
  }
  if (typeof value === 'string') {
    if (value.length > 256) {
      return value.slice(0, 256) + '…[truncated]';
    }
    return value;
  }
  if (typeof value !== 'object') {
    return value;
  }
  if (Array.isArray(value)) {
    return value.slice(0, 20).map((item) => redactDiagnosticData(item, depth + 1));
  }
  const out = Object.create(null);
  for (const [k, v] of Object.entries(value)) {
    if (k === '__proto__' || k === 'constructor' || k === 'prototype') {
      continue;
    }
    if (SENSITIVE_KEY_RE.test(k)) {
      out[k] = '[REDACTED]';
    } else {
      out[k] = redactDiagnosticData(v, depth + 1);
    }
  }
  return out;
}

/**
 * Creates a bounded diagnostics collector.
 * @param {object} [options]
 * @param {boolean} [options.enabled=false]
 * @param {number} [options.maxEvents=100]
 * @param {number} [options.slowThresholdMs=16]
 * @param {(event: object) => void} [options.onEvent]
 */
export function createDiagnostics(options = {}) {
  let enabled = Boolean(options.enabled);
  const maxEvents = Math.max(10, Math.min(1000, Number(options.maxEvents) || 100));
  const slowThresholdMs = Math.max(1, Number(options.slowThresholdMs) || 16);
  const onEvent = typeof options.onEvent === 'function' ? options.onEvent : null;

  const events = [];
  const counters = {
    mounts: 0,
    unmounts: 0,
    activeMounts: 0,
    activeListeners: 0,
    activeEffects: 0,
    signalUpdates: 0,
    domMutations: 0,
    requestsTotal: 0,
    requestsAborted: 0,
    requestsUncertain: 0,
    requestsFailed: 0,
    partialSwaps: 0,
    errorsTotal: 0,
    slowOperations: 0,
  };

  function nowMs() {
    if (typeof performance !== 'undefined' && typeof performance.now === 'function') {
      return performance.now();
    }
    return Date.now();
  }

  function record(type, detail = {}) {
    if (!enabled && type !== 'error') {
      return;
    }
    const entry = {
      type: String(type),
      timestamp: nowMs(),
      detail: redactDiagnosticData(detail),
    };
    if (events.length >= maxEvents) {
      events.shift();
    }
    events.push(entry);
    if (onEvent) {
      try {
        onEvent(entry);
      } catch (_) {
        // Never allow diagnostic hooks to break application flow.
      }
    }
  }

  function increment(counterName, delta = 1) {
    if (Object.prototype.hasOwnProperty.call(counters, counterName)) {
      counters[counterName] = Math.max(0, counters[counterName] + delta);
    }
  }

  function measure(label, fn, meta = {}) {
    const start = nowMs();
    try {
      return fn();
    } finally {
      const durationMs = nowMs() - start;
      if (durationMs >= slowThresholdMs) {
        counters.slowOperations += 1;
        record('slow_op', { label, durationMs: Number(durationMs.toFixed(3)), ...meta });
      }
    }
  }

  return {
    get enabled() {
      return enabled;
    },
    setEnabled(next) {
      enabled = Boolean(next);
    },
    counters,
    increment,
    record,
    measure,
    snapshot() {
      return {
        enabled,
        counters: { ...counters },
        events: events.slice(),
      };
    },
    reset() {
      events.length = 0;
      for (const key of Object.keys(counters)) {
        if (key !== 'activeMounts' && key !== 'activeListeners' && key !== 'activeEffects') {
          counters[key] = 0;
        }
      }
    },
  };
}
