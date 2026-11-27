// rawgo-js v1.0.0 — Standalone Zero-Dependency Browser JavaScript Foundation for RawGo
// Focused entrypoints:
//   - ./reactivity.mjs  (signal, computed, effect, batch, untracked, createScope)
//   - ./dom.mjs         (isSafeURL, parseStateJSON, sanitizeHTML, setSafeHTML, evalExpr, execStatement, announce, routeFocus, withViewTransition)
//   - ./http.mjs        (createRequestPool, bindFormValidationErrors, clearFormValidationErrors, RequestOutcomeError)
//   - ./enhance.mjs     (mount, enhance, defineBehavior, createReactiveState)
//   - ./diagnostics.mjs (createDiagnostics, redactDiagnosticData)
//
// Zero import side effects: importing this module does not touch the DOM or attach global listeners.

import {
  SIGNAL_BRAND,
  CircularDependencyError,
  isSignal,
  signal,
  computed,
  effect,
  batch,
  untracked,
  createScope,
} from './reactivity.mjs';
import {
  SecurityPolicyError,
  ExpressionSyntaxError,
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
} from './dom.mjs';
import {
  RequestOutcomeError,
  resolveCSRFToken,
  createRequestPool,
  bindFormValidationErrors,
  clearFormValidationErrors,
} from './http.mjs';
import {
  defineBehavior,
  createReactiveState,
  mount,
  enhance,
} from './enhance.mjs';
import {
  createDiagnostics,
  redactDiagnosticData,
} from './diagnostics.mjs';

export const Version = '1.0.0';

/**
 * Creates a self-contained RawGo browser application instance with its own behavior registry,
 * shared bounded request pool, and diagnostics collector.
 * @param {object} [appOptions]
 */
export function createApp(appOptions = {}) {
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

export {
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
  createDiagnostics,
  redactDiagnosticData,
};
