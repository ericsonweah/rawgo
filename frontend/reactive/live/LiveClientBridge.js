'use strict';

import { computed, signal } from '../libs/reactivity.js';
import { EventBus } from '../internal/EventBus.js';
import { createId, deferred, now } from '../internal/utils.js';
import {
  assertActionName,
  sanitizeComponentValue,
} from '../component/client/security.js';
import { ReactiveComponentActionError } from '../component/client/ReactiveComponentError.js';

const HUB = Symbol.for('RawNodeReactive.LiveClientBridgeHub');

export class LiveClientBridge extends EventBus {
  constructor(component, options = {}) {
    super({ maxListeners: options.maxListeners || 200 });
    if (!component) throw new TypeError('LiveClientBridge requires a ReactiveComponent instance.');
    this.component = component;
    this.options = {
      serverComponent: options.serverComponent || component.constructor.serverComponent || null,
      serverActions: options.serverActions || component.constructor.serverActions || [],
      selector: options.selector || null,
      timeoutMs: Math.max(100, Number(options.timeoutMs) || 15_000),
      requireSignedSnapshot: options.requireSignedSnapshot !== false,
      waitForPatch: options.waitForPatch !== false,
      development: options.development === true,
    };
    this.engine = options.engine || null;
    this.serverRoot = null;
    this.connection = signal('unavailable', { name: `${component.id}:live:connection` });
    this.pendingCount = signal(0, { name: `${component.id}:live:pending-count` });
    this.pending = computed(() => this.pendingCount() > 0, null, { name: `${component.id}:live:pending` });
    this.error = signal(null, { name: `${component.id}:live:error` });
    this.acknowledged = signal(false, { name: `${component.id}:live:acknowledged` });
    this._allowedActions = new Set((this.options.serverActions || []).map(assertActionName));
    this._operations = new Map();
    this._operationOrder = [];
    this._closed = false;
    this._hub = getLiveClientBridgeHub();
    this._hub.add(this);
    component.scope.defer(() => this.close('component-disposed'), { type: 'live-client-bridge' });
  }

  attach(root = null) {
    if (this._closed) throw new Error('LiveClientBridge is closed.');
    const resolved = root || this._resolveServerRoot();
    if (!resolved) {
      this.connection.set(this.resolveEngine() ? 'detached' : 'unavailable');
      return this;
    }
    const actualName = String(resolved.getAttribute?.('raw-name') || '').trim();
    const expected = String(this.options.serverComponent || '').trim();
    if (expected && actualName && actualName !== expected && !actualName.endsWith(`\\${expected}`)) {
      throw new ReactiveComponentActionError(`Live server component mismatch. Expected ${expected}, received ${actualName}.`, {
        code: 'LIVE_CLIENT_COMPONENT_MISMATCH',
        status: 409,
        component: this.component.key,
        details: { expected, actual: actualName },
      });
    }
    this.serverRoot = resolved;
    this.connection.set(this._connectionState());
    this.emit('attached', resolved);
    return this;
  }

  resolveEngine() {
    return this.engine || globalThis.RawNode?.Live || null;
  }

  async serverAction(action, params = [], options = {}) {
    if (this._closed) throw new Error('LiveClientBridge is closed.');
    const name = assertActionName(action);
    if (!this._allowedActions.has(name)) {
      throw new ReactiveComponentActionError(`Server action is not exposed by the client companion: ${name}`, {
        code: 'LIVE_CLIENT_ACTION_NOT_EXPOSED',
        status: 403,
        component: this.component.key,
        action: name,
      });
    }

    const engine = this.resolveEngine();
    if (!engine || typeof engine.call !== 'function') {
      throw new ReactiveComponentActionError('RawNode Live is not initialized. The bridge never creates a second connection.', {
        code: 'LIVE_CLIENT_ENGINE_UNAVAILABLE',
        status: 503,
        component: this.component.key,
        action: name,
      });
    }

    this.attach(options.root || this.serverRoot);
    const root = this.serverRoot;
    if (!root) {
      throw new ReactiveComponentActionError('The paired server Live component is not mounted.', {
        code: 'LIVE_CLIENT_SERVER_ROOT_MISSING',
        status: 409,
        component: this.component.key,
        action: name,
      });
    }

    if (this.options.requireSignedSnapshot) {
      const snapshot = root.getAttribute?.('raw-snapshot');
      const signature = root.getAttribute?.('raw-signature');
      if (!snapshot || !signature) {
        throw new ReactiveComponentActionError('The server Live component does not expose a signed snapshot.', {
          code: 'LIVE_CLIENT_SIGNED_SNAPSHOT_REQUIRED',
          status: 409,
          component: this.component.key,
          action: name,
        });
      }
    }

    const actionSignal = options.signal || this.component.signal;
    if (actionSignal?.aborted) {
      throw actionSignal.reason || abortError();
    }

    const safeParams = sanitizeComponentValue(Array.isArray(params) ? params : [params], {
      label: `live client action params:${this.component.key}.${name}`,
      maxBytes: Math.max(128, Number(options.maxPayloadBytes) || 256 * 1024),
      maxDepth: Math.max(1, Number(options.maxPayloadDepth) || 24),
      maxKeys: Math.max(1, Number(options.maxPayloadKeys) || 4096),
    });
    const operation = this._createOperation(name, safeParams, options);
    this._operations.set(operation.id, operation);
    this._operationOrder.push(operation.id);
    this.pendingCount.set((value) => value + 1);
    this.error.set(null);
    this.acknowledged.set(false);
    this.component.registry?.metrics?.increment?.('liveBridgeCalls');

    try {
      const accepted = engine.call(root, name, safeParams, {
        silent: options.silent === true,
      });
      if (accepted !== true) {
        throw new ReactiveComponentActionError('RawNode Live rejected the client bridge call before transmission.', {
          code: 'LIVE_CLIENT_CALL_REJECTED',
          status: 409,
          component: this.component.key,
          action: name,
        });
      }

      operation.cid = root.getAttribute?.('data-rn-cid') || operation.cid;
      operation.renderId = root.getAttribute?.('data-pending-id') || operation.renderId;
      if (options.waitForResponse === false || this.options.waitForPatch === false) {
        operation.resolveOnAck = true;
      }
      return await operation.deferred.promise;
    } catch (error) {
      this._discardOperation(operation);
      this.error.set(error);
      throw error;
    }
  }

  reconcile(serverRoot, response = null) {
    if (serverRoot) this.serverRoot = serverRoot;
    this.component.registry?.metrics?.increment?.('serverPatchReconciliations');
    this.emit('reconciled', { serverRoot: this.serverRoot, response });
    return this.component.reconcileServer?.(response, this.serverRoot);
  }

  _createOperation(action, params, options) {
    const id = createId(`${this.component.id}:live-action`);
    const timeoutMs = Math.max(100, Number(options.timeoutMs) || this.options.timeoutMs);
    const item = {
      id,
      action,
      params,
      cid: this.serverRoot?.getAttribute?.('data-rn-cid') || null,
      renderId: null,
      startedAt: now(),
      ack: null,
      response: null,
      resolveOnAck: false,
      deferred: deferred(),
      timer: null,
      settled: false,
    };
    item.timer = setTimeout(() => {
      const error = new ReactiveComponentActionError(`Live acknowledgement timed out after ${timeoutMs}ms.`, {
        code: 'LIVE_CLIENT_ACK_TIMEOUT',
        status: 504,
        component: this.component.key,
        action,
        details: { timeoutMs, renderId: item.renderId },
      });
      this.component.registry?.metrics?.increment?.('liveAckTimeouts');
      this._rejectOperation(item, error);
    }, timeoutMs);

    const signal = options.signal || this.component.signal;
    if (signal?.aborted) {
      queueMicrotask(() => this._rejectOperation(item, signal.reason || abortError()));
    } else if (signal?.addEventListener) {
      item.onAbort = () => this._rejectOperation(item, signal.reason || abortError());
      item.abortSignal = signal;
      signal.addEventListener('abort', item.onAbort, { once: true });
    }
    return item;
  }

  _onLiveAction(detail) {
    if (!detail || !this.serverRoot) return;
    const rootCid = this.serverRoot.getAttribute?.('data-rn-cid');
    if (!rootCid || rootCid !== detail.cid) return;
    const operation = this._nextOperation((item) => !item.renderId && item.action === detail.action);
    if (!operation) return;
    operation.cid = detail.cid;
    operation.renderId = detail.renderId;
    this.emit('action', detail);
  }

  _onLiveAck(detail) {
    if (!detail?.renderId) return;
    const operation = this._nextOperation((item) => item.renderId === detail.renderId);
    if (!operation) return;
    operation.ack = detail;
    this.acknowledged.set(true);
    this.emit('ack', detail);
    if (detail.error) {
      this._rejectOperation(operation, new ReactiveComponentActionError(String(detail.error?.message || detail.error), {
        code: detail.error?.code || 'LIVE_CLIENT_SERVER_REJECTED',
        status: detail.error?.status || 400,
        component: this.component.key,
        action: operation.action,
        details: { renderId: operation.renderId },
      }));
      return;
    }
    if (operation.resolveOnAck) this._resolveOperation(operation, { ack: detail, response: null, component: this.serverRoot });
  }

  _onLiveResponse(detail) {
    if (!detail?.renderId) return;
    const operation = this._nextOperation((item) => item.renderId === detail.renderId);
    if (operation) operation.response = detail;
    this.emit('response', detail);
  }

  _onAfterUpdate(detail) {
    if (!detail) return;
    const cid = detail.cid || detail.component?.getAttribute?.('data-rn-cid');
    const currentCid = this.serverRoot?.getAttribute?.('data-rn-cid');
    if (!cid || !currentCid || cid !== currentCid) return;
    const renderId = detail.response?.renderId;
    const operation = this._nextOperation((item) => item.renderId === renderId);
    Promise.resolve(this.reconcile(detail.component, detail.response)).then(
      () => {
        if (!operation || operation.settled) return;
        this._resolveOperation(operation, {
          ack: operation.ack,
          response: detail.response,
          component: detail.component,
          durationMs: now() - operation.startedAt,
        });
      },
      (error) => {
        if (operation && !operation.settled) this._rejectOperation(operation, error);
        else this.error.set(error);
      },
    );
  }

  _onConnection(state, detail) {
    this.connection.set(state);
    if (state === 'connected') this.component.registry?.metrics?.increment?.('liveReconnects');
    this.emit('connection', { state, detail });
  }

  _discardOperation(operation) {
    if (!operation || operation.settled) return false;
    operation.settled = true;
    clearTimeout(operation.timer);
    operation.abortSignal?.removeEventListener?.('abort', operation.onAbort);
    this._operations.delete(operation.id);
    this._operationOrder = this._operationOrder.filter((id) => id !== operation.id);
    this.pendingCount.set((current) => Math.max(0, current - 1));
    return true;
  }

  _resolveOperation(operation, value) {
    if (!this._discardOperation(operation)) return;
    operation.deferred.resolve(value);
  }

  _rejectOperation(operation, error) {
    if (!this._discardOperation(operation)) return;
    this.error.set(error);
    operation.deferred.reject(error);
  }

  _nextOperation(predicate) {
    for (const id of this._operationOrder) {
      const operation = this._operations.get(id);
      if (operation && predicate(operation)) return operation;
    }
    return null;
  }

  _resolveServerRoot() {
    if (this.options.selector) return globalThis.document?.querySelector?.(this.options.selector) || null;
    const host = this.component.host;
    if (!host) return null;
    if (host.matches?.('[raw-live]')) return host;
    return host.closest?.('[raw-live]') || host.querySelector?.('[raw-live]') || null;
  }

  _connectionState() {
    const engine = this.resolveEngine();
    if (!engine) return 'unavailable';
    const rawState = engine.connectionState?.();
    const state = rawState && typeof rawState === 'object'
      ? (rawState.state || (rawState.connected === true ? 'connected' : null))
      : rawState;
    if (state === 'hot' || state === 'open' || state === 'connected') return 'connected';
    if (state === 'offline' || state === 'closed') return 'offline';
    return state || 'connecting';
  }

  close(reason = 'bridge-closed') {
    if (this._closed) return;
    this._closed = true;
    this._hub.remove(this);
    for (const operation of [...this._operations.values()]) {
      this._rejectOperation(operation, new ReactiveComponentActionError(`Live client bridge closed: ${reason}`, {
        code: 'LIVE_CLIENT_BRIDGE_CLOSED',
        status: 499,
        component: this.component.key,
        action: operation.action,
      }));
    }
    this.serverRoot = null;
    this.connection.set('closed');
    super.close();
  }
}

class LiveClientBridgeHub {
  constructor() {
    this.bridges = new Set();
    this.listeners = [];
    this.installed = false;
  }

  add(bridge) {
    this.bridges.add(bridge);
    this.install();
  }

  remove(bridge) {
    this.bridges.delete(bridge);
    if (!this.bridges.size) this.uninstall();
  }

  install() {
    if (this.installed || typeof document === 'undefined') return;
    this.installed = true;
    const listen = (target, event, handler) => {
      target.addEventListener(event, handler);
      this.listeners.push([target, event, handler]);
    };
    listen(document, 'raw:live:action', (event) => this.dispatch('_onLiveAction', event.detail));
    listen(document, 'raw:live:ack', (event) => this.dispatch('_onLiveAck', event.detail));
    listen(document, 'raw:live:response', (event) => this.dispatch('_onLiveResponse', event.detail));
    listen(document, 'raw:after-update', (event) => this.dispatch('_onAfterUpdate', event.detail));
    listen(document, 'raw:connected', (event) => this.dispatch('_onConnection', 'connected', event.detail));
    listen(document, 'raw:disconnected', (event) => this.dispatch('_onConnection', 'offline', event.detail));
    listen(document, 'raw:live:recovered', (event) => this.dispatch('_onConnection', 'connected', event.detail));
    listen(document, 'raw:live:offline', (event) => this.dispatch('_onConnection', 'offline', event.detail));
  }

  uninstall() {
    for (const [target, event, handler] of this.listeners.splice(0)) target.removeEventListener(event, handler);
    this.installed = false;
  }

  dispatch(method, ...args) {
    for (const bridge of [...this.bridges]) {
      try { bridge[method]?.(...args); }
      catch (error) { bridge.error?.set?.(error); }
    }
  }
}

export function getLiveClientBridgeHub() {
  const globalObject = typeof globalThis !== 'undefined' ? globalThis : {};
  if (!globalObject[HUB]) globalObject[HUB] = new LiveClientBridgeHub();
  return globalObject[HUB];
}

function abortError() {
  if (typeof DOMException === 'function') return new DOMException('Live client action aborted.', 'AbortError');
  return Object.assign(new Error('Live client action aborted.'), { name: 'AbortError' });
}

export default LiveClientBridge;
