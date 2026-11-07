'use strict';

export class SdspaRuntime {
  constructor(options = {}) {
    this.config = options.config
      || globalThis.__RAWGO_SDSPA_CONFIG__
      || globalThis.__RAWNODE_SDSPA_CONFIG__
      || Object.create(null);
    this.document = options.document || globalThis.document || null;
    this.started = false;
    this.currentUrl = globalThis.location?.href || '/';
  }

  async boot() {
    if (this.started) return this;
    this.started = true;
    globalThis.RawGo = globalThis.RawGo || {};
    globalThis.RawGo.sdspa = this;
    globalThis.RawNode = globalThis.RawNode || {};
    globalThis.RawNode.sdspa = this;
    if (this.document?.dispatchEvent) {
      this.document.dispatchEvent(
        new CustomEvent('sdspa:navigation:ready', {
          detail: { url: this.currentUrl, runtime: this },
        })
      );
    }
    return this;
  }

  async navigate(url, options = {}) {
    const nextUrl = String(url || '');
    if (!nextUrl) return false;
    if (this.document?.dispatchEvent) {
      this.document.dispatchEvent(
        new CustomEvent('sdspa:page:leaving', {
          detail: { from: this.currentUrl, to: nextUrl, options },
        })
      );
    }
    this.currentUrl = nextUrl;
    if (this.document?.dispatchEvent) {
      this.document.dispatchEvent(
        new CustomEvent('sdspa:dom:committed', {
          detail: { url: nextUrl, root: this.document, options },
        })
      );
    }
    return true;
  }

  snapshot() {
    return Object.freeze({
      started: this.started,
      currentUrl: this.currentUrl,
      config: { ...this.config },
    });
  }
}

export async function bootSdspa(options = {}) {
  const runtime = new SdspaRuntime(options);
  return await runtime.boot();
}

export default SdspaRuntime;
