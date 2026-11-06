// rawgo-js: Scoped Mounting, Declarative Bindings, Progressive Forms/Links & Lifecycle Management
// Zero third-party dependencies. Zero global side effects on import.

import { signal, effect, batch, createScope, isSignal } from './reactivity.mjs';
import {
  isSafeURL,
  parseStateJSON,
  setSafeHTML,
  sanitizeHTML,
  evalExpr,
  execStatement,
  getPathValue,
  setPathValue,
  announce,
  routeFocus,
  withViewTransition,
  SecurityPolicyError,
} from './dom.mjs';
import {
  createRequestPool,
  bindFormValidationErrors,
  clearFormValidationErrors,
  RequestOutcomeError,
} from './http.mjs';
import { createDiagnostics } from './diagnostics.mjs';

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
export function defineBehavior(name, factory) {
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
export function createReactiveState(initialPlainState = {}, diagnostics = null) {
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
export function mount(rootElement, options = {}) {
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

export const enhance = mount;
