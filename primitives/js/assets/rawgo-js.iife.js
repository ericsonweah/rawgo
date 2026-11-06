// rawgo-js v1.0.0 — Classic Script (IIFE) Bundle
// Generated deterministically from rawgo-js ES module sources. Zero third-party dependencies.
// Exposes globalThis.RawGoJS without auto-mounting unless [data-rg-auto-mount] is present on the script tag.
(function (global) {
  'use strict';

  // --- Module: diagnostics.mjs ---
  // rawgo-js: Opt-In Diagnostics & Bounded Telemetry
  // Zero third-party dependencies. Safe by default with secret redaction.

  const SENSITIVE_KEY_RE = /(password|passwd|secret|token|authorization|cookie|api[-_]?key|csrf|session)/i;

  /**
   * Redacts sensitive keys from diagnostic metadata objects.
   * @param {unknown} value
   * @param {number} [depth=0]
   * @returns {unknown}
   */
  function redactDiagnosticData(value, depth = 0) {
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
  function createDiagnostics(options = {}) {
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

  // --- Module: reactivity.mjs ---
  // rawgo-js: Fine-Grained Reactive State, Computed Values, Effects, Batching & Scopes
  // Zero third-party dependencies. Zero import side effects.

  const SIGNAL_BRAND = Symbol.for('rawgo.js.signal');

  class CircularDependencyError extends Error {
    constructor(message = 'Circular dependency detected in computed/effect graph') {
      super(message);
      this.name = 'CircularDependencyError';
    }
  }

  let currentObserver = null;
  let currentScope = null;
  let batchDepth = 0;
  const pendingEffects = new Set();
  const computingStack = new Set();

  /**
   * Checks whether a value is a RawGo signal or computed signal.
   * @param {unknown} value
   * @returns {boolean}
   */
  function isSignal(value) {
    return Boolean(value && typeof value === 'object' && value[SIGNAL_BRAND] === true);
  }

  function flushPendingEffects() {
    if (batchDepth > 0) {
      return;
    }
    let iterations = 0;
    while (pendingEffects.size > 0) {
      iterations += 1;
      if (iterations > 1000) {
        pendingEffects.clear();
        throw new CircularDependencyError('Maximum reactive effect flush depth (1000) exceeded');
      }
      const queue = Array.from(pendingEffects);
      pendingEffects.clear();
      for (const eff of queue) {
        if (!eff.disposed) {
          eff.run();
        }
      }
    }
  }

  /**
   * Coalesces multiple signal writes so effects run once when the outermost batch completes.
   * @template T
   * @param {() => T} fn
   * @returns {T}
   */
  function batch(fn) {
    batchDepth += 1;
    try {
      return fn();
    } finally {
      batchDepth -= 1;
      if (batchDepth === 0) {
        flushPendingEffects();
      }
    }
  }

  /**
   * Runs a function without tracking any signal reads inside it.
   * @template T
   * @param {() => T} fn
   * @returns {T}
   */
  function untracked(fn) {
    const prev = currentObserver;
    currentObserver = null;
    try {
      return fn();
    } finally {
      currentObserver = prev;
    }
  }

  /**
   * Creates a reactive signal with deterministic equality checking and subscriber cleanup.
   * @template T
   * @param {T} initialValue
   * @param {object} [options]
   * @param {(a: T, b: T) => boolean} [options.equals]
   * @param {object} [options.diagnostics]
   */
  function signal(initialValue, options = {}) {
    let currentValue = initialValue;
    const equals = typeof options.equals === 'function' ? options.equals : Object.is;
    const diagnostics = options.diagnostics || null;
    const observers = new Set();
    const manualSubscribers = new Set();

    const node = {
      [SIGNAL_BRAND]: true,
      get value() {
        if (currentObserver && !currentObserver.disposed) {
          observers.add(currentObserver);
          currentObserver.dependencies.add(observers);
        }
        return currentValue;
      },
      set value(nextValue) {
        if (equals(currentValue, nextValue)) {
          return;
        }
        currentValue = nextValue;
        if (diagnostics && typeof diagnostics.increment === 'function') {
          diagnostics.increment('signalUpdates', 1);
        }
        const currentObs = Array.from(observers);
        batch(() => {
          for (const obs of currentObs) {
            if (!obs.disposed) {
              obs.notify();
            }
          }
          for (const sub of Array.from(manualSubscribers)) {
            try {
              sub(currentValue);
            } catch (_) {
              // Isolate subscriber errors.
            }
          }
        });
      },
      peek() {
        return currentValue;
      },
      update(updater) {
        node.value = updater(currentValue);
        return currentValue;
      },
      subscribe(fn) {
        if (typeof fn !== 'function') {
          return () => {};
        }
        manualSubscribers.add(fn);
        return () => {
          manualSubscribers.delete(fn);
        };
      },
    };

    return node;
  }

  function cleanupObserverDependencies(observer) {
    for (const depSet of observer.dependencies) {
      depSet.delete(observer);
    }
    observer.dependencies.clear();
  }

  /**
   * Creates a derived reactive value that recomputes lazily and notifies dependents on change.
   * @template T
   * @param {() => T} computeFn
   * @param {object} [options]
   * @param {(a: T, b: T) => boolean} [options.equals]
   */
  function computed(computeFn, options = {}) {
    if (typeof computeFn !== 'function') {
      throw new TypeError('computed() requires a function');
    }
    const equals = typeof options.equals === 'function' ? options.equals : Object.is;
    let cachedValue;
    let dirty = true;
    let hasValue = false;
    let disposed = false;

    const downstreamObservers = new Set();
    const manualSubscribers = new Set();

    const observer = {
      disposed: false,
      dependencies: new Set(),
      notify() {
        if (disposed) {
          return;
        }
        if (!dirty) {
          dirty = true;
          for (const obs of Array.from(downstreamObservers)) {
            if (!obs.disposed) {
              obs.notify();
            }
          }
          if (manualSubscribers.size > 0) {
            pendingEffects.add({
              disposed: false,
              run() {
                const val = node.value;
                for (const sub of Array.from(manualSubscribers)) {
                  sub(val);
                }
              },
            });
          }
        }
      },
      run() {
        return recompute();
      },
    };

    function recompute() {
      if (computingStack.has(observer)) {
        throw new CircularDependencyError('Cycle detected while evaluating computed signal');
      }
      cleanupObserverDependencies(observer);
      computingStack.add(observer);
      const prevObserver = currentObserver;
      currentObserver = observer;
      try {
        const nextVal = computeFn();
        if (!hasValue || !equals(cachedValue, nextVal)) {
          cachedValue = nextVal;
          hasValue = true;
        }
        dirty = false;
        return cachedValue;
      } finally {
        currentObserver = prevObserver;
        computingStack.delete(observer);
      }
    }

    const node = {
      [SIGNAL_BRAND]: true,
      get value() {
        if (!disposed && dirty) {
          recompute();
        }
        if (currentObserver && !currentObserver.disposed) {
          downstreamObservers.add(currentObserver);
          currentObserver.dependencies.add(downstreamObservers);
        }
        return cachedValue;
      },
      peek() {
        if (!disposed && dirty) {
          return untracked(() => recompute());
        }
        return cachedValue;
      },
      subscribe(fn) {
        if (typeof fn !== 'function') {
          return () => {};
        }
        manualSubscribers.add(fn);
        return () => {
          manualSubscribers.delete(fn);
        };
      },
      dispose() {
        if (disposed) {
          return;
        }
        disposed = true;
        observer.disposed = true;
        cleanupObserverDependencies(observer);
        downstreamObservers.clear();
        manualSubscribers.clear();
      },
    };

    if (currentScope) {
      currentScope.onCleanup(() => node.dispose());
    }

    return node;
  }

  /**
   * Registers a reactive side effect that automatically tracks read signals and cleans up on re-run/disposal.
   * @param {(onCleanup: (fn: () => void) => void) => (void | (() => void))} effectFn
   * @param {object} [options]
   * @param {AbortSignal} [options.signal]
   * @param {object} [options.scope]
   * @param {object} [options.diagnostics]
   * @param {(err: unknown) => void} [options.onError]
   * @returns {() => void} Idempotent dispose function
   */
  function effect(effectFn, options = {}) {
    if (typeof effectFn !== 'function') {
      throw new TypeError('effect() requires a function');
    }
    const diagnostics = options.diagnostics || null;
    const onError = typeof options.onError === 'function' ? options.onError : null;
    const cleanups = [];

    function registerCleanup(fn) {
      if (typeof fn === 'function') {
        cleanups.push(fn);
      }
    }

    function runCleanups() {
      while (cleanups.length > 0) {
        const fn = cleanups.pop();
        try {
          fn();
        } catch (_) {
          // Ensure all cleanups execute even if one throws.
        }
      }
    }

    const observer = {
      disposed: false,
      dependencies: new Set(),
      notify() {
        if (observer.disposed) {
          return;
        }
        if (batchDepth > 0) {
          pendingEffects.add(observer);
        } else {
          observer.run();
        }
      },
      run() {
        if (observer.disposed) {
          return;
        }
        if (computingStack.has(observer)) {
          throw new CircularDependencyError('Cycle detected inside reactive effect');
        }
        runCleanups();
        cleanupObserverDependencies(observer);
        computingStack.add(observer);
        const prevObserver = currentObserver;
        currentObserver = observer;
        try {
          const ret = effectFn(registerCleanup);
          if (typeof ret === 'function') {
            registerCleanup(ret);
          }
        } catch (err) {
          if (diagnostics && typeof diagnostics.increment === 'function') {
            diagnostics.increment('errorsTotal', 1);
            diagnostics.record('error', { source: 'effect', message: String(err && err.message ? err.message : err) });
          }
          if (onError) {
            onError(err);
          } else {
            throw err;
          }
        } finally {
          currentObserver = prevObserver;
          computingStack.delete(observer);
        }
      },
    };

    let countedActive = false;
    if (diagnostics && typeof diagnostics.increment === 'function') {
      diagnostics.increment('activeEffects', 1);
      countedActive = true;
    }

    function dispose() {
      if (observer.disposed) {
        return;
      }
      observer.disposed = true;
      pendingEffects.delete(observer);
      runCleanups();
      cleanupObserverDependencies(observer);
      if (countedActive && diagnostics && typeof diagnostics.increment === 'function') {
        diagnostics.increment('activeEffects', -1);
        countedActive = false;
      }
    }

    const targetScope = options.scope || currentScope;
    if (targetScope && typeof targetScope.onCleanup === 'function') {
      targetScope.onCleanup(dispose);
    }

    if (options.signal && typeof options.signal.addEventListener === 'function') {
      if (options.signal.aborted) {
        dispose();
        return dispose;
      }
      const onAbort = () => dispose();
      options.signal.addEventListener('abort', onAbort, { once: true });
      registerCleanup(() => options.signal.removeEventListener('abort', onAbort));
    }

    observer.run();
    return dispose;
  }

  /**
   * Creates a disposable ownership scope for effects, computed signals, listeners, and timers.
   * @param {object} [parentScope]
   */
  function createScope(parentScope = currentScope) {
    let disposed = false;
    const cleanups = [];

    const scope = {
      get disposed() {
        return disposed;
      },
      onCleanup(fn) {
        if (typeof fn !== 'function') {
          return;
        }
        if (disposed) {
          try {
            fn();
          } catch (_) {}
          return;
        }
        cleanups.push(fn);
      },
      run(fn) {
        if (disposed) {
          throw new Error('Cannot run inside a disposed scope');
        }
        const prev = currentScope;
        currentScope = scope;
        try {
          return fn();
        } finally {
          currentScope = prev;
        }
      },
      dispose() {
        if (disposed) {
          return;
        }
        disposed = true;
        while (cleanups.length > 0) {
          const fn = cleanups.pop();
          try {
            fn();
          } catch (_) {}
        }
      },
    };

    if (parentScope && typeof parentScope.onCleanup === 'function') {
      parentScope.onCleanup(() => scope.dispose());
    }

    return scope;
  }

  // --- Module: dom.mjs ---
  // rawgo-js: Safe DOM Utilities, HTML Sanitizer, CSP-Safe Expression Evaluator & Accessibility
  // Zero third-party dependencies. Zero eval() / new Function().

  const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

  const DEFAULT_ALLOWED_TAGS = new Set([
    'a', 'abbr', 'address', 'article', 'aside', 'b', 'bdi', 'bdo', 'blockquote',
    'br', 'button', 'caption', 'cite', 'code', 'col', 'colgroup', 'data', 'dd',
    'del', 'details', 'dfn', 'dialog', 'div', 'dl', 'dt', 'em', 'fieldset',
    'figcaption', 'figure', 'footer', 'form', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
    'header', 'hgroup', 'hr', 'i', 'img', 'input', 'ins', 'kbd', 'label',
    'legend', 'li', 'main', 'mark', 'meter', 'nav', 'ol', 'optgroup', 'option',
    'output', 'p', 'picture', 'pre', 'progress', 'q', 'rp', 'rt', 'ruby', 's',
    'samp', 'section', 'select', 'small', 'source', 'span', 'strong', 'sub',
    'summary', 'sup', 'table', 'tbody', 'td', 'textarea', 'tfoot', 'th', 'thead',
    'time', 'tr', 'u', 'ul', 'var', 'wbr',
  ]);

  const DROP_SUBTREE_TAGS = new Set([
    'script', 'style', 'iframe', 'object', 'embed', 'applet', 'meta', 'base',
    'link', 'template', 'noscript', 'frame', 'frameset', 'svg', 'math',
  ]);

  const URL_ATTRIBUTES = new Set([
    'href', 'src', 'action', 'formaction', 'xlink:href', 'poster', 'cite',
  ]);

  const SAFE_DATA_IMAGE_RE = /^data:image\/(?:png|jpeg|jpg|gif|webp);base64,[a-z0-9+/=\s]+$/i;

  class SecurityPolicyError extends Error {
    constructor(message) {
      super(message);
      this.name = 'SecurityPolicyError';
    }
  }

  class ExpressionSyntaxError extends Error {
    constructor(message) {
      super(message);
      this.name = 'ExpressionSyntaxError';
    }
  }

  /**
   * Validates whether a URL is safe for DOM assignment (blocks javascript:, vbscript:, data:).
   * @param {string} rawUrl
   * @param {object} [options]
   * @param {boolean} [options.allowDataImage=false]
   * @returns {boolean}
   */
  function isSafeURL(rawUrl, options = {}) {
    if (typeof rawUrl !== 'string') {
      return false;
    }
    // Strip ASCII control characters and whitespace used to smuggle schemes like "java\tscript:"
    const normalized = rawUrl.replace(/[\u0000-\u0020\u007f]+/g, '').trim();
    if (normalized === '') {
      return true;
    }
    if (
      normalized.startsWith('#') ||
      normalized.startsWith('/') ||
      normalized.startsWith('./') ||
      normalized.startsWith('../') ||
      normalized.startsWith('?')
    ) {
      return true;
    }
    const schemeMatch = normalized.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):/);
    if (!schemeMatch) {
      // Relative path without explicit scheme
      return true;
    }
    const scheme = schemeMatch[1].toLowerCase();
    if (scheme === 'http' || scheme === 'https' || scheme === 'mailto' || scheme === 'tel') {
      return true;
    }
    if (scheme === 'data' && options.allowDataImage) {
      return SAFE_DATA_IMAGE_RE.test(rawUrl.trim());
    }
    return false;
  }

  /**
   * Safely parses JSON state while stripping prototype-pollution keys and enforcing a byte limit.
   * @param {string} rawJSON
   * @param {number} [maxBytes=65536]
   * @returns {object}
   */
  function parseStateJSON(rawJSON, maxBytes = 65536) {
    if (typeof rawJSON !== 'string' || rawJSON.trim() === '') {
      return {};
    }
    if (rawJSON.length > maxBytes) {
      throw new SecurityPolicyError(`State JSON exceeds maximum allowed size (${maxBytes} chars)`);
    }
    const parsed = JSON.parse(rawJSON, function (key, value) {
      if (FORBIDDEN_KEYS.has(key)) {
        return undefined;
      }
      return value;
    });
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {};
    }
    return parsed;
  }

  /**
   * Sanitizes an untrusted HTML string into a clean DocumentFragment using an inert DOMParser document
   * and strict tag/attribute/URL allowlisting. Never re-serializes via innerHTML (prevents mXSS).
   * @param {string} untrustedHTML
   * @param {object} [options]
   * @param {Document} [options.document]
   * @param {Set<string>} [options.allowedTags]
   * @returns {DocumentFragment}
   */
  function sanitizeHTML(untrustedHTML, options = {}) {
    const doc = options.document || (typeof document !== 'undefined' ? document : null);
    if (!doc) {
      throw new Error('sanitizeHTML requires a DOM Document');
    }
    const allowedTags = options.allowedTags || DEFAULT_ALLOWED_TAGS;
    const fragment = doc.createDocumentFragment();
    if (typeof untrustedHTML !== 'string' || untrustedHTML === '') {
      return fragment;
    }

    let parsedBody = null;
    if (typeof DOMParser !== 'undefined') {
      const parser = new DOMParser();
      const inertDoc = parser.parseFromString(`<!DOCTYPE html><html><body>${untrustedHTML}</body></html>`, 'text/html');
      parsedBody = inertDoc.body;
    } else if (doc.implementation && typeof doc.implementation.createHTMLDocument === 'function') {
      const inertDoc = doc.implementation.createHTMLDocument('');
      inertDoc.body.innerHTML = untrustedHTML;
      parsedBody = inertDoc.body;
    }

    if (!parsedBody) {
      return fragment;
    }

    function sanitizeNode(sourceNode) {
      if (sourceNode.nodeType === 3) {
        // Text node
        return doc.createTextNode(sourceNode.nodeValue || '');
      }
      if (sourceNode.nodeType !== 1) {
        // Drop comments, processing instructions, doctypes
        return null;
      }
      const tag = sourceNode.tagName.toLowerCase();
      if (DROP_SUBTREE_TAGS.has(tag)) {
        return null;
      }
      if (!allowedTags.has(tag)) {
        // Unwrap unknown non-dangerous formatting tags while still sanitizing their children
        const childFrag = doc.createDocumentFragment();
        for (const child of Array.from(sourceNode.childNodes)) {
          const cleanChild = sanitizeNode(child);
          if (cleanChild) {
            childFrag.appendChild(cleanChild);
          }
        }
        return childFrag;
      }

      const cleanEl = doc.createElement(tag);
      for (const attr of Array.from(sourceNode.attributes)) {
        const attrName = attr.name.toLowerCase();
        const attrVal = attr.value;

        // Block inline event handlers (onclick, onerror, onload, etc.) and srcdoc/style
        if (attrName.startsWith('on') || attrName === 'srcdoc' || attrName === 'style') {
          continue;
        }
        if (URL_ATTRIBUTES.has(attrName)) {
          const allowDataImage = tag === 'img' && attrName === 'src';
          if (!isSafeURL(attrVal, { allowDataImage })) {
            continue;
          }
        }
        if (attrName === 'srcset') {
          // Validate every URL candidate in srcset
          const candidates = attrVal.split(',').map((s) => s.trim()).filter(Boolean);
          const allSafe = candidates.every((candidate) => {
            const urlPart = candidate.split(/\s+/)[0];
            return isSafeURL(urlPart, { allowDataImage: tag === 'img' || tag === 'source' });
          });
          if (!allSafe) {
            continue;
          }
        }
        cleanEl.setAttribute(attr.name, attrVal);
      }

      if (tag === 'a' && cleanEl.getAttribute('target') === '_blank') {
        const existingRel = (cleanEl.getAttribute('rel') || '').split(/\s+/).filter(Boolean);
        if (!existingRel.includes('noopener')) existingRel.push('noopener');
        if (!existingRel.includes('noreferrer')) existingRel.push('noreferrer');
        cleanEl.setAttribute('rel', existingRel.join(' '));
      }

      for (const child of Array.from(sourceNode.childNodes)) {
        const cleanChild = sanitizeNode(child);
        if (cleanChild) {
          cleanEl.appendChild(cleanChild);
        }
      }
      return cleanEl;
    }

    for (const child of Array.from(parsedBody.childNodes)) {
      const clean = sanitizeNode(child);
      if (clean) {
        fragment.appendChild(clean);
      }
    }
    return fragment;
  }

  /**
   * Safely replaces or inserts sanitized HTML into an element.
   * Uses native Element.prototype.setHTML when available and no custom options are passed,
   * then applies RawGo's strict DOM allowlist sanitizer.
   * @param {Element} element
   * @param {string} untrustedHTML
   * @param {object} [options]
   * @param {'innerHTML'|'outerHTML'|'append'|'prepend'|'textContent'} [options.swap='innerHTML']
   */
  function setSafeHTML(element, untrustedHTML, options = {}) {
    if (!element) {
      return;
    }
    const swap = options.swap || 'innerHTML';
    if (swap === 'textContent') {
      element.textContent = String(untrustedHTML ?? '');
      return;
    }

    const fragment = sanitizeHTML(String(untrustedHTML ?? ''), options);
    if (swap === 'innerHTML') {
      element.replaceChildren(fragment);
    } else if (swap === 'append') {
      element.appendChild(fragment);
    } else if (swap === 'prepend') {
      element.prepend(fragment);
    } else if (swap === 'outerHTML' && element.parentNode) {
      element.replaceWith(fragment);
    } else {
      element.replaceChildren(fragment);
    }
  }

  // ============================================================================
  // CSP-Safe Restricted Expression Parser & Evaluator (No eval / new Function)
  // ============================================================================

  function tokenizeExpr(input) {
    const tokens = [];
    let i = 0;
    const len = input.length;

    while (i < len) {
      const ch = input[i];
      if (ch <= ' ') {
        i += 1;
        continue;
      }
      // Multi-char operators
      const three = input.slice(i, i + 3);
      if (three === '===' || three === '!==') {
        tokens.push({ type: 'op', value: three });
        i += 3;
        continue;
      }
      const two = input.slice(i, i + 2);
      if (
        two === '==' || two === '!=' || two === '>=' || two === '<=' ||
        two === '&&' || two === '||' || two === '??' ||
        two === '+=' || two === '-=' || two === '++' || two === '--'
      ) {
        tokens.push({ type: 'op', value: two });
        i += 2;
        continue;
      }
      if ('+-*/%!><=?(),.:[]'.includes(ch)) {
        tokens.push({ type: 'punct', value: ch });
        i += 1;
        continue;
      }
      if (ch === "'" || ch === '"') {
        const quote = ch;
        i += 1;
        let str = '';
        while (i < len && input[i] !== quote) {
          if (input[i] === '\\' && i + 1 < len) {
            i += 1;
            const esc = input[i];
            if (esc === 'n') str += '\n';
            else if (esc === 't') str += '\t';
            else if (esc === 'r') str += '\r';
            else str += esc;
          } else {
            str += input[i];
          }
          i += 1;
        }
        if (i >= len || input[i] !== quote) {
          throw new ExpressionSyntaxError(`Unterminated string literal in expression: ${input}`);
        }
        i += 1;
        tokens.push({ type: 'string', value: str });
        continue;
      }
      if (ch >= '0' && ch <= '9') {
        let numStr = '';
        while (i < len && ((input[i] >= '0' && input[i] <= '9') || input[i] === '.')) {
          numStr += input[i];
          i += 1;
        }
        const num = Number(numStr);
        if (Number.isNaN(num)) {
          throw new ExpressionSyntaxError(`Invalid number literal "${numStr}"`);
        }
        tokens.push({ type: 'number', value: num });
        continue;
      }
      if ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch === '_' || ch === '$') {
        let id = '';
        while (
          i < len &&
          ((input[i] >= 'a' && input[i] <= 'z') ||
            (input[i] >= 'A' && input[i] <= 'Z') ||
            (input[i] >= '0' && input[i] <= '9') ||
            input[i] === '_' ||
            input[i] === '$')
        ) {
          id += input[i];
          i += 1;
        }
        if (FORBIDDEN_KEYS.has(id)) {
          throw new SecurityPolicyError(`Forbidden identifier "${id}" in expression`);
        }
        tokens.push({ type: 'ident', value: id });
        continue;
      }
      throw new ExpressionSyntaxError(`Unexpected character "${ch}" in expression: ${input}`);
    }
    return tokens;
  }

  function unwrapSignal(val) {
    return isSignal(val) ? val.value : val;
  }

  function getPathValue(state, path) {
    const parts = Array.isArray(path) ? path : String(path).split('.').filter(Boolean);
    let cur = state;
    for (const part of parts) {
      if (FORBIDDEN_KEYS.has(part)) {
        throw new SecurityPolicyError(`Forbidden property access "${part}"`);
      }
      cur = unwrapSignal(cur);
      if (cur === null || cur === undefined) {
        return undefined;
      }
      cur = cur[part];
    }
    return unwrapSignal(cur);
  }

  function setPathValue(state, path, nextValue) {
    const parts = Array.isArray(path) ? path : String(path).split('.').filter(Boolean);
    if (parts.length === 0) {
      return;
    }
    for (const part of parts) {
      if (FORBIDDEN_KEYS.has(part)) {
        throw new SecurityPolicyError(`Forbidden property mutation "${part}"`);
      }
    }
    let cur = state;
    for (let i = 0; i < parts.length - 1; i += 1) {
      cur = unwrapSignal(cur[parts[i]]);
      if (!cur || typeof cur !== 'object') {
        return;
      }
    }
    const lastKey = parts[parts.length - 1];
    const existing = cur[lastKey];
    if (isSignal(existing)) {
      existing.value = nextValue;
    } else {
      cur[lastKey] = nextValue;
    }
  }

  /**
   * Evaluates a restricted, CSP-safe expression against `state` and `context`.
   * Supports property paths, literals, unary/binary operators, ternary `? :`, and registered action calls.
   * @param {string} expr
   * @param {object} state
   * @param {object} [context]
   * @returns {unknown}
   */
  function evalExpr(expr, state = {}, context = {}) {
    if (typeof expr !== 'string' || expr.trim() === '') {
      return undefined;
    }
    const tokens = tokenizeExpr(expr);
    let pos = 0;

    function peek() {
      return tokens[pos] || null;
    }

    function consume() {
      const t = tokens[pos];
      pos += 1;
      return t;
    }

    function match(type, value) {
      const t = peek();
      if (t && t.type === type && (value === undefined || t.value === value)) {
        pos += 1;
        return true;
      }
      return false;
    }

    function parseTernary() {
      const cond = parseLogicalOr();
      if (match('punct', '?')) {
        const truthy = parseTernary();
        if (!match('punct', ':')) {
          throw new ExpressionSyntaxError(`Expected ":" in ternary expression: ${expr}`);
        }
        const falsy = parseTernary();
        return cond ? truthy : falsy;
      }
      return cond;
    }

    function parseLogicalOr() {
      let left = parseLogicalAnd();
      while (peek() && peek().type === 'op' && (peek().value === '||' || peek().value === '??')) {
        const op = consume().value;
        if (op === '||') {
          const right = parseLogicalAnd();
          left = left || right;
        } else {
          const right = parseLogicalAnd();
          left = left ?? right;
        }
      }
      return left;
    }

    function parseLogicalAnd() {
      let left = parseEquality();
      while (match('op', '&&')) {
        const right = parseEquality();
        left = left && right;
      }
      return left;
    }

    function parseEquality() {
      let left = parseComparison();
      while (
        peek() &&
        peek().type === 'op' &&
        (peek().value === '===' || peek().value === '!==' || peek().value === '==' || peek().value === '!=')
      ) {
        const op = consume().value;
        const right = parseComparison();
        if (op === '===') left = left === right;
        else if (op === '!==') left = left !== right;
        else if (op === '==') left = left == right;
        else left = left != right;
      }
      return left;
    }

    function parseComparison() {
      let left = parseAdditive();
      while (
        peek() &&
        ((peek().type === 'op' && (peek().value === '>=' || peek().value === '<=')) ||
          (peek().type === 'punct' && (peek().value === '>' || peek().value === '<')))
      ) {
        const op = consume().value;
        const right = parseAdditive();
        if (op === '>=') left = left >= right;
        else if (op === '<=') left = left <= right;
        else if (op === '>') left = left > right;
        else left = left < right;
      }
      return left;
    }

    function parseAdditive() {
      let left = parseMultiplicative();
      while (peek() && peek().type === 'punct' && (peek().value === '+' || peek().value === '-')) {
        const op = consume().value;
        const right = parseMultiplicative();
        left = op === '+' ? left + right : left - right;
      }
      return left;
    }

    function parseMultiplicative() {
      let left = parseUnary();
      while (peek() && peek().type === 'punct' && (peek().value === '*' || peek().value === '/' || peek().value === '%')) {
        const op = consume().value;
        const right = parseUnary();
        if (op === '*') left = left * right;
        else if (op === '/') left = left / right;
        else left = left % right;
      }
      return left;
    }

    function parseUnary() {
      if (match('punct', '!')) {
        return !parseUnary();
      }
      if (match('punct', '-')) {
        return -parseUnary();
      }
      if (match('punct', '+')) {
        return +parseUnary();
      }
      return parsePrimary();
    }

    function resolveIdentifierRoot(name) {
      if (name === 'true') return { isLiteral: true, value: true };
      if (name === 'false') return { isLiteral: true, value: false };
      if (name === 'null') return { isLiteral: true, value: null };
      if (name === 'undefined') return { isLiteral: true, value: undefined };
      if (name === '$event') return { isLiteral: true, value: context.$event };
      if (name === '$el') return { isLiteral: true, value: context.$el };
      if (name === '$state') return { isLiteral: true, value: state };
      if (context.actions && typeof context.actions[name] === 'function') {
        return { isAction: true, fn: context.actions[name] };
      }
      if (state && Object.prototype.hasOwnProperty.call(state, name)) {
        return { isState: true, value: unwrapSignal(state[name]) };
      }
      if (context && Object.prototype.hasOwnProperty.call(context, name)) {
        return { isContext: true, value: unwrapSignal(context[name]) };
      }
      return { isState: true, value: undefined };
    }

    function parsePrimary() {
      const t = peek();
      if (!t) {
        throw new ExpressionSyntaxError(`Unexpected end of expression: ${expr}`);
      }
      if (match('punct', '(')) {
        const val = parseTernary();
        if (!match('punct', ')')) {
          throw new ExpressionSyntaxError(`Missing closing parenthesis in expression: ${expr}`);
        }
        return val;
      }
      if (t.type === 'string' || t.type === 'number') {
        return consume().value;
      }
      if (t.type === 'ident') {
        const rootName = consume().value;
        const resolved = resolveIdentifierRoot(rootName);

        // Direct action call: actionName(arg1, arg2)
        if (match('punct', '(')) {
          const args = [];
          if (!match('punct', ')')) {
            do {
              args.push(parseTernary());
            } while (match('punct', ','));
            if (!match('punct', ')')) {
              throw new ExpressionSyntaxError(`Missing ")" in call to ${rootName}`);
            }
          }
          const fn = resolved.isAction
            ? resolved.fn
            : typeof resolved.value === 'function'
            ? resolved.value
            : null;
          if (typeof fn !== 'function') {
            throw new ExpressionSyntaxError(`Unknown action or non-callable identifier "${rootName}"`);
          }
          return fn.apply(state, args);
        }

        let cur = resolved.value;
        while (peek() && peek().type === 'punct' && (peek().value === '.' || peek().value === '[')) {
          const accessType = consume().value;
          let propName;
          if (accessType === '.') {
            const propTok = consume();
            if (!propTok || propTok.type !== 'ident') {
              throw new ExpressionSyntaxError(`Expected property identifier after "." in ${expr}`);
            }
            propName = propTok.value;
          } else {
            propName = String(parseTernary());
            if (!match('punct', ']')) {
              throw new ExpressionSyntaxError(`Missing closing "]" in property access: ${expr}`);
            }
          }
          if (FORBIDDEN_KEYS.has(propName)) {
            throw new SecurityPolicyError(`Forbidden property access "${propName}"`);
          }
          cur = unwrapSignal(cur);
          if (cur === null || cur === undefined) {
            cur = undefined;
          } else {
            const member = cur[propName];
            if (typeof member === 'function' && match('punct', '(')) {
              const args = [];
              if (!match('punct', ')')) {
                do {
                  args.push(parseTernary());
                } while (match('punct', ','));
                if (!match('punct', ')')) {
                  throw new ExpressionSyntaxError(`Missing ")" in method call ${propName}`);
                }
              }
              cur = member.apply(cur, args);
            } else {
              cur = unwrapSignal(member);
            }
          }
        }
        return cur;
      }
      throw new ExpressionSyntaxError(`Unexpected token "${t.value}" in expression: ${expr}`);
    }

    const result = parseTernary();
    if (pos < tokens.length) {
      throw new ExpressionSyntaxError(`Unexpected trailing token "${tokens[pos].value}" in expression: ${expr}`);
    }
    return result;
  }

  /**
   * Executes a CSP-safe event handler statement (assignment, increment/decrement, or action invocation).
   * @param {string} stmt
   * @param {object} state
   * @param {object} [context]
   * @returns {unknown}
   */
  function execStatement(stmt, state = {}, context = {}) {
    if (typeof stmt !== 'string' || stmt.trim() === '') {
      return undefined;
    }
    const tokens = tokenizeExpr(stmt);
    if (tokens.length >= 2 && tokens[0].type === 'ident') {
      // Gather dotted path on LHS if present
      let idx = 1;
      const path = [tokens[0].value];
      while (
        idx + 1 < tokens.length &&
        tokens[idx].type === 'punct' &&
        tokens[idx].value === '.' &&
        tokens[idx + 1].type === 'ident'
      ) {
        path.push(tokens[idx + 1].value);
        idx += 2;
      }
      const nextTok = tokens[idx];
      if (nextTok && idx === tokens.length - 1 && nextTok.type === 'op' && (nextTok.value === '++' || nextTok.value === '--')) {
        const cur = Number(getPathValue(state, path) || 0);
        const next = nextTok.value === '++' ? cur + 1 : cur - 1;
        setPathValue(state, path, next);
        return next;
      }
      if (nextTok && ((nextTok.type === 'punct' && nextTok.value === '=') || (nextTok.type === 'op' && (nextTok.value === '+=' || nextTok.value === '-=')))) {
        const op = nextTok.value;
        const eqIndex = stmt.indexOf(op);
        const rhsExpr = stmt.slice(eqIndex + op.length).trim();
        const rhsVal = evalExpr(rhsExpr, state, context);
        if (op === '=') {
          setPathValue(state, path, rhsVal);
          return rhsVal;
        }
        const cur = getPathValue(state, path);
        const updated = op === '+=' ? cur + rhsVal : cur - rhsVal;
        setPathValue(state, path, updated);
        return updated;
      }
    }
    return evalExpr(stmt, state, context);
  }

  // ============================================================================
  // Accessibility & View Transition Utilities
  // ============================================================================

  /**
   * Announces a status message to assistive technologies via a single managed ARIA live region.
   * @param {string} message
   * @param {'polite'|'assertive'} [politeness='polite']
   * @param {Document} [doc=document]
   */
  function announce(message, politeness = 'polite', doc = typeof document !== 'undefined' ? document : null) {
    if (!doc || !doc.body || !message) {
      return null;
    }
    const mode = politeness === 'assertive' ? 'assertive' : 'polite';
    let region = doc.querySelector(`[data-rg-announcer="${mode}"]`);
    if (!region) {
      region = doc.createElement('div');
      region.setAttribute('data-rg-announcer', mode);
      region.setAttribute('aria-live', mode);
      region.setAttribute('aria-atomic', 'true');
      if (mode === 'assertive') {
        region.setAttribute('role', 'alert');
      } else {
        region.setAttribute('role', 'status');
      }
      region.style.cssText =
        'position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0;';
      doc.body.appendChild(region);
    }
    region.textContent = '';
    // Update textContent so screen readers register repeated identical announcements
    region.textContent = String(message);
    return region;
  }

  /**
   * Routes keyboard focus to the highest-priority target inside `container` after a partial swap or validation error.
   * @param {Element} container
   * @param {object} [options]
   * @param {string} [options.selector]
   * @returns {Element|null}
   */
  function routeFocus(container, options = {}) {
    if (!container || typeof container.querySelector !== 'function') {
      return null;
    }
    const target =
      (options.selector && container.querySelector(options.selector)) ||
      container.querySelector('[data-rg-autofocus], [autofocus]') ||
      container.querySelector('[aria-invalid="true"]') ||
      container.querySelector('[data-rg-focus-target], h1, h2');

    const focusEl = target || container;
    if (!focusEl || typeof focusEl.focus !== 'function') {
      return null;
    }

    const nativelyFocusable = /^(A|BUTTON|INPUT|SELECT|TEXTAREA|SUMMARY)$/.test(focusEl.tagName);
    if (!nativelyFocusable && !focusEl.hasAttribute('tabindex')) {
      focusEl.setAttribute('tabindex', '-1');
    }
    try {
      focusEl.focus({ preventScroll: Boolean(options.preventScroll) });
    } catch (_) {
      focusEl.focus();
    }
    return focusEl;
  }

  /**
   * Returns true when the user has requested reduced motion.
   * @returns {boolean}
   */
  function prefersReducedMotion() {
    if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
      try {
        return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      } catch (_) {
        return false;
      }
    }
    return false;
  }

  /**
   * Wraps a DOM mutation in `document.startViewTransition` when supported and reduced motion is not requested.
   * @param {() => void} updateFn
   * @param {object} [options]
   * @param {boolean} [options.transition=true]
   * @param {() => void} [options.afterTransition]
   */
  async function withViewTransition(updateFn, options = {}) {
    const useTransition =
      options.transition === true &&
      !prefersReducedMotion() &&
      typeof document !== 'undefined' &&
      document.visibilityState !== 'hidden' &&
      typeof document.startViewTransition === 'function';

    if (useTransition) {
      try {
        let callbackExecuted = false;
        const vt = document.startViewTransition(() => {
          callbackExecuted = true;
          updateFn();
        });
        if (vt && vt.updateCallbackDone) {
          await vt.updateCallbackDone;
        } else if (!callbackExecuted) {
          updateFn();
        }
        if (typeof options.afterTransition === 'function') {
          options.afterTransition();
        }
        return;
      } catch (_) {
        // Fallback if startViewTransition fails
      }
    }
    updateFn();
    if (typeof options.afterTransition === 'function') {
      options.afterTransition();
    }
  }

  // --- Module: http.mjs ---
  // rawgo-js: Bounded Request Coordinator, Stale-Response Protection, Honest Failure Semantics & Form Validation
  // Zero third-party dependencies.

  const IDEMPOTENT_METHODS = new Set(['GET', 'HEAD', 'OPTIONS']);

  class RequestOutcomeError extends Error {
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
  function resolveCSRFToken(doc = typeof document !== 'undefined' ? document : null, explicitToken = '') {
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
  function createRequestPool(options = {}) {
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
  function clearFormValidationErrors(formEl) {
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
  function bindFormValidationErrors(formEl, payload = {}) {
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

  // --- Module: enhance.mjs ---
  // rawgo-js: Scoped Mounting, Declarative Bindings, Progressive Forms/Links & Lifecycle Management
  // Zero third-party dependencies. Zero global side effects on import.

  const mountedRoots = new WeakMap();
  const globalBehaviorRegistry = new Map();

  const BOOLEAN_ATTRIBUTES = new Set([
    'disabled', 'hidden', 'checked', 'readonly', 'required', 'selected', 'open', 'inert', 'multiple',
  ]);

  const URL_BOUND_ATTRIBUTES = new Set([
    'href', 'src', 'action', 'formaction', 'xlink:href', 'poster',
  ]);

  /**
   * Registers a named reusable behavior factory globally (or pass `behaviors` map per `mount()`).
   * @param {string} name
   * @param {(ctx: object) => (void | (() => void) | object)} factory
   */
  function defineBehavior(name, factory) {
    if (!name || typeof factory !== 'function') {
      throw new TypeError('defineBehavior(name, factory) requires a non-empty name and factory function');
    }
    globalBehaviorRegistry.set(String(name), factory);
  }

  /**
   * Creates a reactive state store where each top-level property is backed by a signal,
   * and exposes a Proxy so plain property reads/writes in actions track and trigger effects.
   * @param {object} initialPlainState
   * @param {object} [diagnostics]
   */
  function createReactiveState(initialPlainState = {}, diagnostics = null) {
    const signals = Object.create(null);
    for (const [key, val] of Object.entries(initialPlainState)) {
      if (key === '__proto__' || key === 'constructor' || key === 'prototype') {
        continue;
      }
      signals[key] = isSignal(val) ? val : signal(val, { diagnostics });
    }

    const proxy = new Proxy(signals, {
      get(target, prop) {
        if (typeof prop === 'symbol') {
          return target[prop];
        }
        if (prop === '$signals') {
          return target;
        }
        if (Object.prototype.hasOwnProperty.call(target, prop)) {
          const entry = target[prop];
          return isSignal(entry) ? entry.value : entry;
        }
        return undefined;
      },
      set(target, prop, value) {
        if (typeof prop === 'symbol' || prop === '__proto__' || prop === 'constructor' || prop === 'prototype') {
          throw new SecurityPolicyError(`Forbidden state property assignment: ${String(prop)}`);
        }
        if (Object.prototype.hasOwnProperty.call(target, prop) && isSignal(target[prop])) {
          target[prop].value = value;
        } else {
          target[prop] = isSignal(value) ? value : signal(value, { diagnostics });
        }
        return true;
      },
      has(target, prop) {
        return Object.prototype.hasOwnProperty.call(target, prop);
      },
      ownKeys(target) {
        return Reflect.ownKeys(target);
      },
      getOwnPropertyDescriptor(target, prop) {
        if (Object.prototype.hasOwnProperty.call(target, prop)) {
          return { enumerable: true, configurable: true };
        }
        return undefined;
      },
    });

    return { signals, proxy };
  }

  function extractTitleAndFragment(htmlText) {
    let title = '';
    const titleMatch = String(htmlText).match(/<title[^>]*>([\s\S]*?)<\/title>/i);
    if (titleMatch) {
      title = titleMatch[1].trim();
    }
    return { title, html: htmlText };
  }

  /**
   * Mounts RawGo progressive enhancements, declarative bindings, and scoped behaviors onto `rootElement`.
   * Safe to call repeatedly: returns the existing MountHandle if `rootElement` is already mounted.
   * Rolls back all listeners/effects if initialization throws.
   *
   * @param {Element} rootElement
   * @param {object} [options]
   * @param {object} [options.state]
   * @param {object} [options.actions]
   * @param {Record<string, Function>} [options.behaviors]
   * @param {object} [options.diagnostics]
   * @param {object} [options.requestPool]
   * @param {(url: string) => void} [options.onNavigateFallback]
   * @returns {object} MountHandle with `unmount()` / `dispose()`
   */
  function mount(rootElement, options = {}) {
    if (!rootElement || typeof rootElement.querySelectorAll !== 'function') {
      throw new TypeError('mount(rootElement) requires a valid DOM Element');
    }
    if (mountedRoots.has(rootElement)) {
      return mountedRoots.get(rootElement);
    }

    const diagnostics = options.diagnostics || createDiagnostics({ enabled: Boolean(options.debug) });
    const scope = createScope();
    const abortController = new AbortController();
    const ownsRequestPool = !options.requestPool;
    const requestPool =
      options.requestPool ||
      createRequestPool({
        maxConcurrent: options.maxConcurrentRequests || 6,
        timeoutMs: options.requestTimeoutMs ?? 15000,
        csrfToken: options.csrfToken,
        diagnostics,
      });

    let activeListenerCount = 0;
    const childDisposers = new Map(); // Element -> () => void
    const sseSources = new Set();

    function addScopedListener(target, eventType, handler, listenerOptions = {}) {
      if (!target || typeof target.addEventListener !== 'function') {
        return () => {};
      }
      const opts =
        typeof listenerOptions === 'boolean'
          ? { capture: listenerOptions, signal: abortController.signal }
          : { ...listenerOptions, signal: abortController.signal };

      target.addEventListener(eventType, handler, opts);
      activeListenerCount += 1;
      diagnostics.increment('activeListeners', 1);

      let removed = false;
      const remove = () => {
        if (removed) return;
        removed = true;
        try {
          target.removeEventListener(eventType, handler, opts);
        } catch (_) {}
        activeListenerCount = Math.max(0, activeListenerCount - 1);
        diagnostics.increment('activeListeners', -1);
      };
      scope.onCleanup(remove);
      return remove;
    }

    function addDelegatedListener(eventType, selector, handler, listenerOptions = {}) {
      return addScopedListener(
        rootElement,
        eventType,
        (event) => {
          const target = event.target && typeof event.target.closest === 'function' ? event.target.closest(selector) : null;
          if (target && rootElement.contains(target)) {
            handler(event, target);
          }
        },
        listenerOptions
      );
    }

    try {
      // 1. Discover initial state from data-rg-state attribute, <script type="application/json" data-rg-state>, or options.state
      let initialRawState = {};
      const attrState = rootElement.getAttribute && rootElement.getAttribute('data-rg-state');
      if (attrState) {
        Object.assign(initialRawState, parseStateJSON(attrState));
      }
      const stateScript = rootElement.querySelector('script[type="application/json"][data-rg-state]');
      if (stateScript && stateScript.textContent) {
        Object.assign(initialRawState, parseStateJSON(stateScript.textContent));
      }
      if (options.state && typeof options.state === 'object') {
        for (const [k, v] of Object.entries(options.state)) {
          if (k !== '__proto__' && k !== 'constructor' && k !== 'prototype') {
            initialRawState[k] = v;
          }
        }
      }

      const { signals: stateSignals, proxy: stateProxy } = createReactiveState(initialRawState, diagnostics);
      const actions = Object.assign(Object.create(null), options.actions || {});

      // 2. Bind declarative attributes on an element subtree
      function bindSubtree(subtreeRoot) {
        const elements = [subtreeRoot, ...Array.from(subtreeRoot.querySelectorAll('*'))];
        for (const el of elements) {
          if (!el || !el.attributes) continue;
          // Skip nested independent [data-rg-scope] roots unless it is our own rootElement
          if (el !== rootElement && el.hasAttribute('data-rg-scope')) {
            continue;
          }

          const elCleanups = [];
          for (const attr of Array.from(el.attributes)) {
            const name = attr.name;
            const expr = attr.value;

            if (name === 'data-rg-text') {
              elCleanups.push(
                effect(
                  () => {
                    const val = evalExpr(expr, stateSignals, { actions, $el: el });
                    const str = val === null || val === undefined ? '' : String(val);
                    if (el.textContent !== str) {
                      el.textContent = str;
                      diagnostics.increment('domMutations', 1);
                    }
                  },
                  { scope, diagnostics }
                )
              );
            } else if (name === 'data-rg-html') {
              elCleanups.push(
                effect(
                  () => {
                    const val = evalExpr(expr, stateSignals, { actions, $el: el });
                    setSafeHTML(el, val === null || val === undefined ? '' : String(val), {
                      document: el.ownerDocument,
                    });
                    diagnostics.increment('domMutations', 1);
                  },
                  { scope, diagnostics }
                )
              );
            } else if (name === 'data-rg-show') {
              elCleanups.push(
                effect(
                  () => {
                    const visible = Boolean(evalExpr(expr, stateSignals, { actions, $el: el }));
                    if (el.hidden !== !visible) {
                      el.hidden = !visible;
                      diagnostics.increment('domMutations', 1);
                    }
                  },
                  { scope, diagnostics }
                )
              );
            } else if (name.startsWith('data-rg-class:')) {
              const className = name.slice('data-rg-class:'.length);
              if (className) {
                elCleanups.push(
                  effect(
                    () => {
                      const active = Boolean(evalExpr(expr, stateSignals, { actions, $el: el }));
                      el.classList.toggle(className, active);
                      diagnostics.increment('domMutations', 1);
                    },
                    { scope, diagnostics }
                  )
                );
              }
            } else if (name.startsWith('data-rg-bind:')) {
              const targetAttr = name.slice('data-rg-bind:'.length).toLowerCase();
              if (!targetAttr || targetAttr.startsWith('on') || targetAttr === 'srcdoc' || targetAttr === 'style') {
                throw new SecurityPolicyError(`Disallowed attribute binding "${targetAttr}"`);
              }
              elCleanups.push(
                effect(
                  () => {
                    const val = evalExpr(expr, stateSignals, { actions, $el: el });
                    if (URL_BOUND_ATTRIBUTES.has(targetAttr)) {
                      const strUrl = val === null || val === undefined ? '' : String(val);
                      const allowDataImage = el.tagName === 'IMG' && targetAttr === 'src';
                      if (!isSafeURL(strUrl, { allowDataImage })) {
                        diagnostics.increment('errorsTotal', 1);
                        diagnostics.record('security_blocked_url', { attr: targetAttr, url: strUrl });
                        el.removeAttribute(targetAttr);
                        return;
                      }
                      el.setAttribute(targetAttr, strUrl);
                      diagnostics.increment('domMutations', 1);
                      return;
                    }
                    if (BOOLEAN_ATTRIBUTES.has(targetAttr)) {
                      const boolVal = Boolean(val);
                      if (boolVal) {
                        el.setAttribute(targetAttr, '');
                      } else {
                        el.removeAttribute(targetAttr);
                      }
                      if (targetAttr in el) {
                        try {
                          el[targetAttr] = boolVal;
                        } catch (_) {}
                      }
                      diagnostics.increment('domMutations', 1);
                      return;
                    }
                    if (targetAttr.startsWith('aria-')) {
                      if (val === null || val === undefined) {
                        el.removeAttribute(targetAttr);
                      } else {
                        el.setAttribute(targetAttr, String(val));
                      }
                      diagnostics.increment('domMutations', 1);
                      return;
                    }
                    if (val === null || val === undefined || val === false) {
                      el.removeAttribute(targetAttr);
                    } else {
                      el.setAttribute(targetAttr, String(val));
                    }
                    diagnostics.increment('domMutations', 1);
                  },
                  { scope, diagnostics }
                )
              );
            } else if (name === 'data-rg-model') {
              const propPath = expr.trim();
              if (!propPath) continue;
              elCleanups.push(
                effect(
                  () => {
                    const val = getPathValue(stateSignals, propPath);
                    if (el.type === 'checkbox') {
                      el.checked = Boolean(val);
                    } else if (el.type === 'radio') {
                      el.checked = String(el.value) === String(val ?? '');
                    } else {
                      const nextStr = val === null || val === undefined ? '' : String(val);
                      if (el.value !== nextStr) {
                        el.value = nextStr;
                      }
                    }
                  },
                  { scope, diagnostics }
                )
              );
              const eventName = el.type === 'checkbox' || el.type === 'radio' || el.tagName === 'SELECT' ? 'change' : 'input';
              elCleanups.push(
                addScopedListener(el, eventName, () => {
                  let nextVal;
                  if (el.type === 'checkbox') {
                    nextVal = el.checked;
                  } else if (el.type === 'number' || el.type === 'range') {
                    nextVal = el.value === '' ? 0 : Number(el.value);
                  } else {
                    nextVal = el.value;
                  }
                  setPathValue(stateSignals, propPath, nextVal);
                })
              );
            } else if (name.startsWith('data-rg-on:')) {
              const rawEventSpec = name.slice('data-rg-on:'.length);
              const parts = rawEventSpec.split('.');
              const eventType = parts[0];
              const modifiers = new Set(parts.slice(1));
              if (eventType) {
                elCleanups.push(
                  addScopedListener(el, eventType, (event) => {
                    if (modifiers.has('prevent')) event.preventDefault();
                    if (modifiers.has('stop')) event.stopPropagation();
                    if (modifiers.has('self') && event.target !== el) return;
                    batch(() => {
                      execStatement(expr, stateSignals, {
                        actions,
                        $event: event,
                        $el: el,
                      });
                    });
                  })
                );
              }
            }
          }

          // Custom named behavior mounting: data-rg-behavior="counter"
          const behaviorName = el.getAttribute('data-rg-behavior');
          if (behaviorName) {
            const factory =
              (options.behaviors && options.behaviors[behaviorName]) ||
              globalBehaviorRegistry.get(behaviorName);
            if (!factory) {
              throw new Error(`Unregistered behavior "${behaviorName}" requested on element`);
            }
            const behaviorResult = scope.run(() =>
              factory({
                el,
                root: rootElement,
                state: stateProxy,
                signals: stateSignals,
                actions,
                on: (ev, fn, opts) => addScopedListener(el, ev, fn, opts),
                effect: (fn, opts) => effect(fn, { ...opts, scope, diagnostics }),
                request: requestPool.request,
                announce: (msg, pol) => announce(msg, pol, rootElement.ownerDocument),
                signal: abortController.signal,
              })
            );
            if (typeof behaviorResult === 'function') {
              elCleanups.push(behaviorResult);
            } else if (behaviorResult && typeof behaviorResult.dispose === 'function') {
              elCleanups.push(() => behaviorResult.dispose());
            }
          }

          // Managed SSE connection: data-rg-sse="/events" or data-raw-sse="/events"
          const sseUrl = el.getAttribute('data-rg-sse') || el.getAttribute('data-raw-sse');
          if (sseUrl && typeof EventSource !== 'undefined' && isSafeURL(sseUrl)) {
            const source = new EventSource(sseUrl);
            sseSources.add(source);
            const swapMode = el.getAttribute('data-rg-swap') || el.getAttribute('data-raw-swap') || 'innerHTML';
            const onMessage = (e) => {
              setSafeHTML(el, e.data, { swap: swapMode, document: el.ownerDocument });
              diagnostics.increment('domMutations', 1);
            };
            source.addEventListener('message', onMessage);
            const closeSSE = () => {
              source.removeEventListener('message', onMessage);
              source.close();
              sseSources.delete(source);
            };
            elCleanups.push(closeSSE);
            scope.onCleanup(closeSSE);
          }

          if (elCleanups.length > 0) {
            childDisposers.set(el, () => {
              while (elCleanups.length > 0) {
                const fn = elCleanups.pop();
                try {
                  fn();
                } catch (_) {}
              }
            });
          }
        }
      }

      function cleanupSubtree(container) {
        const elements = [container, ...Array.from(container.querySelectorAll('*'))];
        for (const el of elements) {
          const disposer = childDisposers.get(el);
          if (disposer) {
            disposer();
            childDisposers.delete(el);
          }
        }
      }

      async function swapFragment(targetEl, htmlText, swapOptions = {}) {
        if (!targetEl) return;
        const swapMode = swapOptions.swap || targetEl.getAttribute('data-rg-swap') || 'innerHTML';
        const transitionAttr = swapOptions.transition ?? targetEl.getAttribute('data-rg-transition');
        const useTransition = transitionAttr === true || transitionAttr === 'true' || transitionAttr === '';
        const { title, html } = extractTitleAndFragment(htmlText);

        await withViewTransition(
          () => {
            if (swapMode === 'innerHTML' || swapMode === 'outerHTML') {
              cleanupSubtree(targetEl);
            }
            setSafeHTML(targetEl, html, {
              swap: swapMode,
              document: rootElement.ownerDocument,
            });
            if (title && rootElement.ownerDocument) {
              rootElement.ownerDocument.title = title;
            }
            if (swapMode !== 'textContent') {
              bindSubtree(targetEl);
            }
            diagnostics.increment('partialSwaps', 1);
            diagnostics.increment('domMutations', 1);
          },
          {
            transition: useTransition,
            afterTransition: () => {
              if (swapOptions.focus !== false) {
                routeFocus(targetEl);
              }
              if (swapOptions.announceMessage) {
                announce(swapOptions.announceMessage, 'polite', rootElement.ownerDocument);
              }
            },
          }
        );
      }

      // 3. Scoped Delegated Progressive Enhancements (Dialogs, Password Toggles, Forms, Partial Links)

      // Password Toggle: [data-rg-toggle-password] or [data-raw-toggle-password]
      addDelegatedListener('click', '[data-rg-toggle-password], [data-raw-toggle-password]', (event, btn) => {
        event.preventDefault();
        const targetId = btn.getAttribute('data-rg-toggle-password') || btn.getAttribute('data-raw-toggle-password');
        const doc = rootElement.ownerDocument;
        const input = targetId ? doc.getElementById(targetId) : btn.parentElement?.querySelector('input');
        if (!input) return;
        const isPassword = input.type === 'password';
        input.type = isPassword ? 'text' : 'password';
        btn.setAttribute('aria-pressed', isPassword ? 'true' : 'false');
      });

      // Native <dialog> Open/Close: [data-rg-dialog-open] / [data-raw-Modal-open]
      addDelegatedListener('click', '[data-rg-dialog-open], [data-raw-Modal-open]', (event, btn) => {
        event.preventDefault();
        const id = btn.getAttribute('data-rg-dialog-open') || btn.getAttribute('data-raw-Modal-open');
        const dialog = id ? rootElement.ownerDocument.getElementById(id) : null;
        if (dialog && typeof dialog.showModal === 'function') {
          dialog.showModal();
        } else if (dialog) {
          dialog.setAttribute('open', '');
        }
      });

      addDelegatedListener('click', '[data-rg-dialog-close], [data-raw-Modal-close]', (event, btn) => {
        event.preventDefault();
        const id = btn.getAttribute('data-rg-dialog-close') || btn.getAttribute('data-raw-Modal-close');
        const dialog = id ? rootElement.ownerDocument.getElementById(id) : btn.closest('dialog');
        if (dialog && typeof dialog.close === 'function') {
          dialog.close();
        } else if (dialog) {
          dialog.removeAttribute('open');
        }
      });

      // Backdrop click fallback for <dialog closedby="any"> or <dialog data-rg-backdrop-close>
      addDelegatedListener('click', 'dialog[closedby="any"], dialog[data-rg-backdrop-close]', (event, dialog) => {
        if (event.target === dialog) {
          if (typeof dialog.close === 'function') {
            dialog.close();
          } else {
            dialog.removeAttribute('open');
          }
        }
      });

      // Progressive Form Submission: form[data-rg-form], form[data-raw-form]
      addDelegatedListener('submit', 'form[data-rg-form], form[data-raw-form]', async (event, form) => {
        event.preventDefault();
        if (form.getAttribute('aria-busy') === 'true') {
          return;
        }

        clearFormValidationErrors(form);

        // Client-side native HTML5 constraint check
        if (typeof form.checkValidity === 'function' && !form.checkValidity()) {
          const invalidControls = Array.from(form.querySelectorAll(':invalid'));
          for (const ctrl of invalidControls) {
            ctrl.setAttribute('aria-invalid', 'true');
          }
          if (typeof form.reportValidity === 'function') {
            form.reportValidity();
          }
          if (invalidControls[0] && typeof invalidControls[0].focus === 'function') {
            invalidControls[0].focus();
          }
          return;
        }

        const action = form.getAttribute('action') || (typeof location !== 'undefined' ? location.pathname : '/');
        if (!isSafeURL(action)) {
          diagnostics.increment('errorsTotal', 1);
          return;
        }
        const method = (form.getAttribute('method') || 'POST').toUpperCase();
        const targetSel = form.getAttribute('data-rg-target') || form.getAttribute('data-raw-target');
        const swapMode = form.getAttribute('data-rg-swap') || form.getAttribute('data-raw-swap') || 'innerHTML';
        const strategy = form.getAttribute('data-rg-strategy') || (method === 'GET' ? 'latest' : 'drop');
        const concurrencyKey = form.getAttribute('data-rg-key') || `form:${form.id || action}`;

        const submitButtons = Array.from(form.querySelectorAll('[type="submit"], button:not([type])'));
        form.setAttribute('aria-busy', 'true');
        for (const btn of submitButtons) {
          btn.disabled = true;
        }

        try {
          let reqUrl = action;
          let body = null;
          const headers = {};
          if (method === 'GET') {
            const params = new URLSearchParams(new FormData(form));
            reqUrl = action + (action.includes('?') ? '&' : '?') + params.toString();
          } else {
            const enctype = (form.getAttribute('enctype') || '').toLowerCase();
            if (enctype === 'multipart/form-data') {
              body = new FormData(form);
            } else {
              body = new URLSearchParams(new FormData(form)).toString();
              headers['Content-Type'] = 'application/x-www-form-urlencoded;charset=UTF-8';
            }
          }

          const resp = await requestPool.request(reqUrl, {
            method,
            body,
            headers,
            concurrencyKey,
            strategy,
          });

          if (resp.reloadRequired) {
            const dest = resp.redirectTo || reqUrl;
            if (typeof options.onNavigateFallback === 'function') {
              options.onNavigateFallback(dest);
            } else if (typeof window !== 'undefined' && window.location) {
              window.location.assign(dest);
            }
            return;
          }

          if (resp.status === 422 || (resp.status === 400 && resp.data && typeof resp.data === 'object' && resp.data.errors)) {
            bindFormValidationErrors(form, resp.data);
            return;
          }

          if (!resp.ok) {
            const errMessage =
              (resp.data && typeof resp.data === 'object' && resp.data.message) ||
              `Request failed with status ${resp.status}`;
            bindFormValidationErrors(form, { message: errMessage, errors: {} });
            return;
          }

          const targetEl = targetSel ? rootElement.querySelector(targetSel) || rootElement.ownerDocument.querySelector(targetSel) : null;
          if (targetEl && typeof resp.text === 'string') {
            await swapFragment(targetEl, resp.text, {
              swap: swapMode,
              announceMessage: form.getAttribute('data-rg-announce') || 'Form submitted successfully.',
            });
          }
          if (form.hasAttribute('data-rg-reset')) {
            form.reset();
          }
        } catch (err) {
          if (err instanceof RequestOutcomeError && err.stale) {
            return;
          }
          if (err instanceof RequestOutcomeError && err.uncertainOutcome) {
            bindFormValidationErrors(form, {
              message: 'Connection interrupted after sending; please verify before resubmitting.',
              errors: {},
            });
          } else {
            bindFormValidationErrors(form, {
              message: err && err.message ? err.message : 'Unable to complete form submission.',
              errors: {},
            });
          }
        } finally {
          form.removeAttribute('aria-busy');
          for (const btn of submitButtons) {
            btn.disabled = false;
          }
        }
      });

      // Progressive Partial Navigation Links: a[data-rg-link], a[data-rg-target]
      addDelegatedListener('click', 'a[data-rg-link], a[data-rg-target]', async (event, link) => {
        // Preserve standard browser behavior for modified clicks, external links, downloads, and new tabs
        if (
          event.defaultPrevented ||
          event.button !== 0 ||
          event.metaKey ||
          event.ctrlKey ||
          event.shiftKey ||
          event.altKey ||
          link.hasAttribute('download') ||
          (link.getAttribute('target') && link.getAttribute('target') !== '_self')
        ) {
          return;
        }

        const href = link.getAttribute('href') || '';
        if (!href || href.startsWith('#') || !isSafeURL(href)) {
          return;
        }

        const targetSel = link.getAttribute('data-rg-target') || '#main, main, [data-rg-outlet]';
        const targetEl = rootElement.querySelector(targetSel) || rootElement.ownerDocument.querySelector(targetSel);
        if (!targetEl) {
          return;
        }

        event.preventDefault();
        const swapMode = link.getAttribute('data-rg-swap') || 'innerHTML';
        const pushUrl = link.getAttribute('data-rg-push-url') !== 'false';
        const concurrencyKey = link.getAttribute('data-rg-key') || `nav:${targetSel}`;

        link.setAttribute('aria-busy', 'true');
        try {
          const resp = await requestPool.request(href, {
            method: 'GET',
            concurrencyKey,
            strategy: 'latest',
          });

          if (resp.reloadRequired || !resp.ok) {
            const dest = resp.redirectTo || href;
            if (typeof options.onNavigateFallback === 'function') {
              options.onNavigateFallback(dest);
            } else if (typeof window !== 'undefined' && window.location) {
              window.location.assign(dest);
            }
            return;
          }

          if (pushUrl && typeof history !== 'undefined' && typeof history.pushState === 'function') {
            try {
              history.pushState({ rawgoJS: true, href, targetSel, swapMode }, '', href);
            } catch (_) {}
          }

          await swapFragment(targetEl, resp.text, {
            swap: swapMode,
            announceMessage: link.getAttribute('data-rg-announce') || '',
          });
        } catch (err) {
          if (err instanceof RequestOutcomeError && err.stale) {
            return;
          }
          if (link.getAttribute('data-rg-fallback') !== 'none') {
            if (typeof options.onNavigateFallback === 'function') {
              options.onNavigateFallback(href);
            } else if (typeof window !== 'undefined' && window.location) {
              window.location.assign(href);
            }
          }
        } finally {
          link.removeAttribute('aria-busy');
        }
      });

      // Listen for popstate to restore partial navigation targets when history.pushState was used
      if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
        addScopedListener(window, 'popstate', async (event) => {
          const st = event.state;
          if (!st || !st.rawgoJS || !st.href || !st.targetSel) {
            return;
          }
          const targetEl =
            rootElement.querySelector(st.targetSel) || rootElement.ownerDocument.querySelector(st.targetSel);
          if (!targetEl) {
            return;
          }
          try {
            const resp = await requestPool.request(st.href, {
              method: 'GET',
              concurrencyKey: `nav:${st.targetSel}`,
              strategy: 'latest',
            });
            if (resp.ok && !resp.reloadRequired) {
              await swapFragment(targetEl, resp.text, { swap: st.swapMode || 'innerHTML' });
            }
          } catch (_) {}
        });
      }

      // Bind initial DOM tree
      bindSubtree(rootElement);

      diagnostics.increment('mounts', 1);
      diagnostics.increment('activeMounts', 1);
      diagnostics.record('mount', { rootTag: rootElement.tagName });

      let unmounted = false;
      function unmount() {
        if (unmounted) {
          return;
        }
        unmounted = true;
        abortController.abort('Component unmounted');
        for (const disposer of childDisposers.values()) {
          try {
            disposer();
          } catch (_) {}
        }
        childDisposers.clear();
        for (const sse of Array.from(sseSources)) {
          try {
            sse.close();
          } catch (_) {}
        }
        sseSources.clear();
        if (ownsRequestPool) {
          requestPool.dispose();
        }
        scope.dispose();
        mountedRoots.delete(rootElement);
        diagnostics.increment('unmounts', 1);
        diagnostics.increment('activeMounts', -1);
        diagnostics.record('unmount', { rootTag: rootElement.tagName });
      }

      const handle = {
        root: rootElement,
        state: stateProxy,
        signals: stateSignals,
        actions,
        diagnostics,
        requestPool,
        swapFragment,
        /**
         * Narrow integration hook allowing external WebSocket, SSE, PWA, or Web Push listeners
         * to push state updates or sanitized HTML partials into this mounted scope.
         * @param {{ type: 'state'|'swap'|'announce', key?: string, value?: unknown, target?: string, html?: string, swap?: string, message?: string }} payload
         */
        dispatchExternalEvent(payload = {}) {
          if (unmounted || !payload || typeof payload !== 'object') {
            return;
          }
          if (payload.type === 'state' && payload.key) {
            setPathValue(stateSignals, payload.key, payload.value);
          } else if (payload.type === 'swap' && payload.target && typeof payload.html === 'string') {
            const targetEl = rootElement.querySelector(payload.target);
            if (targetEl) {
              swapFragment(targetEl, payload.html, { swap: payload.swap || 'innerHTML', focus: false });
            }
          } else if (payload.type === 'announce' && payload.message) {
            announce(payload.message, payload.politeness || 'polite', rootElement.ownerDocument);
          }
        },
        unmount,
        dispose: unmount,
        get isMounted() {
          return !unmounted;
        },
        get activeListenerCount() {
          return activeListenerCount;
        },
      };

      mountedRoots.set(rootElement, handle);
      return handle;
    } catch (err) {
      // Atomic rollback if mount fails midway
      abortController.abort('Mount failed');
      for (const disposer of childDisposers.values()) {
        try {
          disposer();
        } catch (_) {}
      }
      childDisposers.clear();
      if (ownsRequestPool) {
        requestPool.dispose();
      }
      scope.dispose();
      mountedRoots.delete(rootElement);
      diagnostics.increment('errorsTotal', 1);
      diagnostics.record('mount_rollback', { error: String(err && err.message ? err.message : err) });
      throw err;
    }
  }

  const enhance = mount;

  // --- Module: rawgo-js.mjs ---
  // rawgo-js v1.0.0 — Standalone Zero-Dependency Browser JavaScript Foundation for RawGo
  // Focused entrypoints:
  //   - ./reactivity.mjs  (signal, computed, effect, batch, untracked, createScope)
  //   - ./dom.mjs         (isSafeURL, parseStateJSON, sanitizeHTML, setSafeHTML, evalExpr, execStatement, announce, routeFocus, withViewTransition)
  //   - ./http.mjs        (createRequestPool, bindFormValidationErrors, clearFormValidationErrors, RequestOutcomeError)
  //   - ./enhance.mjs     (mount, enhance, defineBehavior, createReactiveState)
  //   - ./diagnostics.mjs (createDiagnostics, redactDiagnosticData)
  //
  // Zero import side effects: importing this module does not touch the DOM or attach global listeners.

  const Version = '1.0.0';

  /**
   * Creates a self-contained RawGo browser application instance with its own behavior registry,
   * shared bounded request pool, and diagnostics collector.
   * @param {object} [appOptions]
   */
  function createApp(appOptions = {}) {
    const diagnostics = appOptions.diagnostics || createDiagnostics({ enabled: Boolean(appOptions.debug) });
    const requestPool =
      appOptions.requestPool ||
      createRequestPool({
        maxConcurrent: appOptions.maxConcurrentRequests || 6,
        timeoutMs: appOptions.requestTimeoutMs ?? 15000,
        csrfToken: appOptions.csrfToken,
        diagnostics,
      });
    const behaviors = Object.assign(Object.create(null), appOptions.behaviors || {});
    const plugins = [];
    const activeHandles = new Set();

    const app = {
      version: Version,
      diagnostics,
      requestPool,
      behavior(name, factory) {
        behaviors[name] = factory;
        return app;
      },
      use(plugin, pluginOptions = {}) {
        if (typeof plugin === 'function') {
          plugin(app, pluginOptions);
        } else if (plugin && typeof plugin.install === 'function') {
          plugin.install(app, pluginOptions);
        }
        plugins.push(plugin);
        return app;
      },
      mount(target, mountOptions = {}) {
        const rootEl =
          typeof target === 'string' && typeof document !== 'undefined'
            ? document.querySelector(target)
            : target;
        const handle = mount(rootEl, {
          ...appOptions,
          ...mountOptions,
          behaviors: { ...behaviors, ...(mountOptions.behaviors || {}) },
          diagnostics,
          requestPool,
        });
        activeHandles.add(handle);
        return handle;
      },
      unmountAll() {
        for (const h of Array.from(activeHandles)) {
          h.unmount();
        }
        activeHandles.clear();
        requestPool.dispose();
      },
    };

    return app;
  }

  const RawGoJS = Object.freeze({
    Version,
    SIGNAL_BRAND,
    CircularDependencyError,
    SecurityPolicyError,
    ExpressionSyntaxError,
    RequestOutcomeError,
    isSignal,
    signal,
    computed,
    effect,
    batch,
    untracked,
    createScope,
    isSafeURL,
    parseStateJSON,
    sanitizeHTML,
    setSafeHTML,
    evalExpr,
    execStatement,
    getPathValue,
    setPathValue,
    announce,
    routeFocus,
    prefersReducedMotion,
    withViewTransition,
    resolveCSRFToken,
    createRequestPool,
    bindFormValidationErrors,
    clearFormValidationErrors,
    defineBehavior,
    createReactiveState,
    mount,
    enhance,
    createApp,
    createDiagnostics,
    redactDiagnosticData,
  });

  global.RawGoJS = RawGoJS;

  if (typeof document !== 'undefined' && document.currentScript && document.currentScript.hasAttribute('data-rg-auto-mount')) {
    const selector = document.currentScript.getAttribute('data-rg-auto-mount') || '[data-rg-scope]';
    const boot = () => {
      const roots = document.querySelectorAll(selector);
      for (const root of Array.from(roots)) {
        mount(root);
      }
    };
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', boot, { once: true });
    } else {
      boot();
    }
  }
})(typeof globalThis !== 'undefined' ? globalThis : typeof window !== 'undefined' ? window : this);
