'use strict';

const INSTALL_KEY = Symbol.for('rawnode.code-highlighter.coordinator');

export class DocsCodeCoordinator {
  constructor(options = {}) {
    this.document = options.document || globalThis.document || null;
    this.pendingRoots = new Set();
    this.pendingOptions = Object.create(null);
    this.scheduled = false;
    this.flushing = false;
    this.installed = false;
    this.listeners = [];
    this._promise = null;
    this._resolve = null;
    this.stats = { schedules: 0, reconciliations: 0, batches: 0, elements: 0, failures: 0 };
  }

  schedule(root = this.document, options = {}) {
    if (!root) return Promise.resolve({ elements: 0, failures: 0, batches: 0 });
    this.pendingRoots.add(root);
    this.pendingOptions = mergeOptions(this.pendingOptions, options);
    this.stats.schedules++;
    if (!this._promise) this._promise = new Promise((resolve) => { this._resolve = resolve; });
    if (!this.scheduled && !this.flushing) {
      this.scheduled = true;
      const run = () => void this.flush();
      if (typeof queueMicrotask === 'function') queueMicrotask(run);
      else setTimeout(run, 0);
    }
    return this._promise;
  }

  async flush(options = null) {
    if (options) this.pendingOptions = mergeOptions(this.pendingOptions, options);
    if (this.flushing) return this._promise;
    this.scheduled = false;
    this.flushing = true;
    let elements = 0;
    let failures = 0;
    let batches = 0;

    try {
      // New roots scheduled while a batch is reconciling are consumed by the
      // same promise, preventing SDSPA lifecycle races and early resolution.
      while (this.pendingRoots.size) {
        batches++;
        const roots = [...this.pendingRoots];
        this.pendingRoots.clear();
        const batchOptions = this.pendingOptions;
        this.pendingOptions = Object.create(null);
        for (const root of roots) {
          try { globalThis.customElements?.upgrade?.(root); } catch {}
          const nodes = collect(root);
          for (const node of nodes) {
            elements++;
            try {
              if (typeof node.reconcile === 'function') await node.reconcile(batchOptions);
              else if (typeof node.refresh === 'function') await node.refresh(batchOptions);
              else if (typeof node.render === 'function') await node.render(batchOptions);
            } catch (error) {
              failures++;
              this.stats.failures++;
              console.warn('[RawNode DocsCode] reconciliation failed:', error);
            }
          }
        }
      }
    } finally {
      this.flushing = false;
      this.stats.reconciliations++;
      this.stats.batches += batches;
      this.stats.elements += elements;
      const result = Object.freeze({ elements, failures, batches });
      const resolve = this._resolve;
      this._resolve = null;
      this._promise = null;
      resolve?.(result);
      // A root can be queued from a promise continuation after the final loop
      // but before this finally block completes.
      if (this.pendingRoots.size && !this.scheduled) {
        this.scheduled = true;
        if (typeof queueMicrotask === 'function') queueMicrotask(() => void this.flush());
        else setTimeout(() => void this.flush(), 0);
      }
      return result;
    }
  }

  install() {
    if (this.installed || !this.document) return this;
    this.installed = true;
    const bind = (name, resolver) => {
      const handler = (event) => this.schedule(resolver(event));
      this.document.addEventListener(name, handler);
      this.listeners.push([name, handler]);
    };
    bind('DOMContentLoaded', () => this.document);
    bind('raw:updated', (event) => event?.detail?.component || event?.detail?.root || this.document);
    bind('raw:page', (event) => event?.detail?.container || event?.detail?.root || this.document);
    bind('sdspa:dom:committed', (event) => event?.detail?.root || event?.detail?.container || this.document);
    if (this.document.readyState !== 'loading') void this.schedule(this.document);
    return this;
  }

  refresh(root = this.document, options = {}) { return this.schedule(root, { ...options, force: options.force === true }); }
  reconcile(root = this.document, options = {}) { return this.schedule(root, options); }
  snapshot() {
    return Object.freeze({
      installed: this.installed,
      scheduled: this.scheduled,
      flushing: this.flushing,
      pendingRoots: this.pendingRoots.size,
      stats: Object.freeze({ ...this.stats }),
    });
  }
  close() {
    for (const [name, handler] of this.listeners) this.document?.removeEventListener?.(name, handler);
    this.listeners = [];
    this.installed = false;
    this.pendingRoots.clear();
    this.pendingOptions = Object.create(null);
    const resolve = this._resolve;
    this._resolve = null;
    this._promise = null;
    resolve?.(Object.freeze({ elements: 0, failures: 0, batches: 0, closed: true }));
    if (globalThis[INSTALL_KEY] === this) delete globalThis[INSTALL_KEY];
  }
}

function collect(root) {
  const nodes = [];
  if (root?.nodeType === 1 && root.matches?.('docs-code')) nodes.push(root);
  root?.querySelectorAll?.('docs-code').forEach((node) => nodes.push(node));
  return [...new Set(nodes)];
}

function mergeOptions(current, incoming) {
  const next = { ...(current || {}), ...(incoming || {}) };
  next.force = current?.force === true || incoming?.force === true;
  return next;
}

export function installDocsCodeLifecycle(options = {}) {
  const globalObject = globalThis;
  if (globalObject[INSTALL_KEY]) return globalObject[INSTALL_KEY];
  const coordinator = new DocsCodeCoordinator(options).install();
  globalObject[INSTALL_KEY] = coordinator;
  return coordinator;
}

export default DocsCodeCoordinator;
