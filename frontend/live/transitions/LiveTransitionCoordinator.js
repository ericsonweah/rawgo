'use strict';

import { boundedInteger, throwIfAborted } from '../shared/safe.js';

export class LiveTransitionCoordinator {
  constructor(options = {}) {
    this.enabled = options.enabled !== false;
    this.timeoutMs = boundedInteger(options.timeoutMs, 1_000, 0, 60_000);
    this.active = new WeakMap();
    this.lifecycle = options.lifecycle || null;
  }

  async enter(root, options = {}) { return await this.run(root, 'enter', options); }
  async leave(root, options = {}) { return await this.run(root, 'leave', options); }

  async run(root, phase, options = {}) {
    if (!this.enabled || !root?.classList) return false;
    throwIfAborted(options.signal);
    const className = options.className
      || root.getAttribute?.(`data-rn-transition-${phase}`)
      || root.getAttribute?.('data-rn-transition')
      || null;
    if (!className) return false;
    this.cancel(root, `superseded-${phase}`);
    const controller = new AbortController();
    this.active.set(root, controller);
    const signal = options.signal || controller.signal;
    await this.lifecycle?.emit?.(`transition:${phase}:before`, { root, className }, { clone: false });
    root.classList.add(className);
    try {
      await waitForTransition(root, options.timeoutMs ?? this.timeoutMs, signal);
      return true;
    } finally {
      root.classList.remove(className);
      if (this.active.get(root) === controller) this.active.delete(root);
      await this.lifecycle?.emit?.(`transition:${phase}:after`, { root, className }, { clone: false });
    }
  }

  cancel(root, reason = 'transition-cancelled') {
    const controller = this.active.get(root);
    if (!controller) return false;
    controller.abort(reason);
    this.active.delete(root);
    return true;
  }

  close() {
    // WeakMap is intentionally not enumerable; active transitions also observe
    // their component scope signal and settle independently.
    this.active = new WeakMap();
  }
}

function waitForTransition(node, timeoutMs, signal) {
  return new Promise((resolve, reject) => {
    let settled = false;
    const finish = () => {
      if (settled) return;
      settled = true;
      cleanup();
      resolve();
    };
    const abort = () => {
      if (settled) return;
      settled = true;
      cleanup();
      reject(signal.reason instanceof Error ? signal.reason : Object.assign(new Error(String(signal.reason || 'Transition aborted.')), { name: 'AbortError' }));
    };
    const cleanup = () => {
      clearTimeout(timer);
      node.removeEventListener?.('transitionend', finish);
      node.removeEventListener?.('animationend', finish);
      signal?.removeEventListener?.('abort', abort);
    };
    node.addEventListener?.('transitionend', finish, { once: true });
    node.addEventListener?.('animationend', finish, { once: true });
    signal?.addEventListener?.('abort', abort, { once: true });
    const timer = setTimeout(finish, Math.max(0, Number(timeoutMs) || 0));
  });
}

export default LiveTransitionCoordinator;
