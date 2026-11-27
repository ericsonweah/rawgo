'use strict';

import { ReactiveComponent } from '../component/client/ReactiveComponent.js';
import { LiveClientBridge } from './LiveClientBridge.js';

export class LiveClientComponent extends ReactiveComponent {
  static serverComponent = null;
  static serverActions = [];

  async initialize(context) {
    await super.initialize(context);
    this.live = new LiveClientBridge(this, {
      serverComponent: this.constructor.serverComponent,
      serverActions: this.constructor.serverActions,
      selector: this.host?.getAttribute?.('data-rn-live-selector') || null,
      timeoutMs: Number(this.host?.getAttribute?.('data-rn-live-timeout')) || 15_000,
      requireSignedSnapshot: this.host?.getAttribute?.('data-rn-live-require-signature') !== 'false',
    });
    this.live.attach();
  }

  bindings() {
    return {
      liveConnection: () => this.live?.connection?.() || 'unavailable',
      livePending: () => this.live?.pending?.() || false,
      liveError: () => this.live?.error?.()?.message || '',
      liveAcknowledged: () => this.live?.acknowledged?.() || false,
      serverAction: (name, params, options) => this.serverAction(name, params, options),
    };
  }

  serverAction(name, params = [], options = {}) {
    return this.live.serverAction(name, params, options);
  }

  async reconcileServer() {}

  async beforeUnmount(context) {
    this.live?.close?.('component-unmount');
    await super.beforeUnmount(context);
  }
}

export default LiveClientComponent;
