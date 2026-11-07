import { inspectPushSupport, requestPushPermission, subscribePush, exportPushSubscription, assertPushSubscriptionBinding } from './index.js';

const fault = code => Object.assign(new Error(code), { code });
const errorCode = error => error.code || (/^PUSH_[A-Z_]+$/.test(error.message || '') ? error.message : 'PUSH_LIFECYCLE_FAILED');
const digest = async value => [...new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value)))].map(byte => byte.toString(16).padStart(2, '0')).join('');

/** Explicit document-owned coordinator. PWA remains the sole registration owner. */
export class PushPwaLifecycle {
  #pwa; #key; #endpoint; #csrf; #fetch; #listeners = []; #observers = new Set();
  #closed = false; #revoked = false; #epoch = 0; #pending = null; #requests = new Set();
  #state = 'idle'; #error = null; #binding = null;
  constructor({ pwa, applicationServerKey, endpoint = '/api/push/subscriptions', csrfToken, fetch: fetchInput = globalThis.fetch } = {}) {
    if (!pwa?.config || typeof pwa.start !== 'function' || typeof pwa.subscribe !== 'function' || typeof csrfToken !== 'function' || typeof fetchInput !== 'function' || !(applicationServerKey instanceof Uint8Array) || applicationServerKey.length !== 65 || applicationServerKey[0] !== 4) throw new TypeError('PUSH_LIFECYCLE_CONFIGURATION');
    const url = new URL(endpoint, pwa.config.origin);
    if (url.origin !== pwa.config.origin || url.search || url.hash || url.username || url.password || url.pathname.endsWith('/')) throw new TypeError('PUSH_LIFECYCLE_ENDPOINT');
    this.#pwa = pwa; this.#key = new Uint8Array(applicationServerKey); this.#endpoint = url.href; this.#csrf = csrfToken; this.#fetch = fetchInput.bind(globalThis);
  }
  snapshot() { return Object.freeze({ state: this.#state, lastError: this.#error, enrolled: this.#binding?.state === 'active', watching: this.#listeners.length > 0, disposed: this.#closed }); }
  subscribe(listener) { this.#open(); if (typeof listener !== 'function' || this.#observers.size >= 64) throw new TypeError('PUSH_LIFECYCLE_LISTENER'); this.#observers.add(listener); return () => this.#observers.delete(listener); }
  #emit() { for (const listener of this.#observers) try { listener(this.snapshot())?.catch?.(() => {}); } catch {} }
  #open() { if (this.#closed) throw fault('PUSH_LIFECYCLE_DISPOSED'); }
  #fence(epoch) { this.#open(); if (this.#revoked || epoch !== this.#epoch) throw fault('PUSH_LIFECYCLE_SUPERSEDED'); }
  #registration(registration = this.#pwa.registration) {
    const config = this.#pwa.config;
    if (globalThis.location?.origin !== config.origin || !registration || registration.scope !== config.origin + config.scope || [registration.active, registration.waiting, registration.installing].some(worker => worker && worker.scriptURL !== config.origin + config.workerURL)) throw fault('PUSH_PWA_REGISTRATION_REQUIRED');
    return registration;
  }
  async #existingRegistration() {
    if (this.#pwa.registration) return this.#registration();
    const inspection = await this.#pwa.inspect?.();
    if (inspection?.conflicts.length) throw fault('PWA_REGISTRATION_CONFLICT');
    const registration = inspection?.registrations[0];
    return registration ? this.#registration(registration) : null;
  }
  async #request(suffix, method, body, epoch) {
    this.#open(); if (epoch !== this.#epoch) throw fault('PUSH_LIFECYCLE_SUPERSEDED');
    const token = this.#csrf();
    if (typeof token !== 'string' || token.length < 32 || token.length > 2048) throw fault('PUSH_CSRF_REQUIRED');
    const controller = new AbortController(); this.#requests.add(controller);
    const timer = setTimeout(() => controller.abort(), 15000);
    try {
      const response = await this.#fetch(this.#endpoint + suffix, { method, credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal: controller.signal,
        headers: { 'content-type': 'application/json', 'x-csrf-token': token }, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
      if (epoch !== this.#epoch) throw fault('PUSH_LIFECYCLE_SUPERSEDED');
      const data = await response.json();
      if (!response.ok) throw fault(/^PUSH_[A-Z_]+$/.test(data.code || '') ? data.code : 'PUSH_SUBSCRIPTION_UNAVAILABLE');
      return data;
    } finally { clearTimeout(timer); this.#requests.delete(controller); }
  }
  #run(operation) {
    this.#open(); if (this.#revoked) return Promise.reject(fault('PUSH_SESSION_REVOKED'));
    if (this.#pending) return this.#pending;
    const epoch = this.#epoch;
    const pending = operation(epoch).catch(error => { if (!this.#closed && epoch === this.#epoch) { this.#state = 'error'; this.#error = errorCode(error); this.#emit(); } throw error; }).finally(() => { if (this.#pending === pending) this.#pending = null; });
    this.#pending = pending; return pending;
  }
  async #persist(subscription, epoch) {
    this.#fence(epoch);
    const exported = exportPushSubscription(subscription), id = await digest(exported.endpoint);
    this.#fence(epoch);
    let current;
    try { current = await this.#request('/' + id, 'GET', undefined, epoch); }
    catch (error) { if (error.code !== 'PUSH_SUBSCRIPTION_NOT_FOUND') throw error; }
    const binding = await this.#request('', 'PUT', { subscription: exported, expectedVersion: current?.version ?? 0 }, epoch);
    this.#fence(epoch); this.#binding = binding; this.#state = 'enrolled'; this.#error = null; this.#emit();
    return this.snapshot();
  }
  /** Invoke directly from a click handler. Permission is requested before any await. */
  enable() {
    this.#open(); if (this.#revoked) return Promise.reject(fault('PUSH_SESSION_REVOKED'));
    if (this.#pending) return this.#pending;
    const permission = requestPushPermission();
    return this.#run(async epoch => {
      if (await permission !== 'granted') throw fault('PUSH_PERMISSION_REQUIRED');
      this.#fence(epoch); await this.#pwa.start({ confirmOwnership: true }); this.#fence(epoch);
      const registration = this.#registration();
      await this.#waitActive(registration, epoch); this.#fence(epoch);
      const subscription = await subscribePush(registration, this.#key);
      try { this.#fence(epoch); return await this.#persist(subscription, epoch); }
      catch (error) { if (this.#closed || this.#revoked || epoch !== this.#epoch) await subscription.unsubscribe(); throw error; }
    });
  }
  async #waitActive(registration, epoch) {
    const deadline = Date.now() + 15000;
    while (registration.active?.state !== 'activated') {
      this.#fence(epoch); if (Date.now() >= deadline) throw fault('PUSH_PWA_ACTIVATION_PENDING');
      await new Promise(resolve => setTimeout(resolve, 50));
    }
  }
  /** Never prompts, registers a worker, or creates a new subscription. */
  reconcile() {
    return this.#run(async epoch => {
      if (inspectPushSupport().permission !== 'granted') { this.#state = 'permission-required'; this.#binding = null; this.#emit(); return this.snapshot(); }
      const registration = await this.#existingRegistration();
      this.#fence(epoch);
      if (!registration) { this.#state = 'subscription-required'; this.#binding = null; this.#emit(); return this.snapshot(); }
      if (registration.active?.state !== 'activated') throw fault('PUSH_PWA_ACTIVATION_PENDING');
      const subscription = await registration.pushManager.getSubscription();
      this.#fence(epoch);
      if (!subscription) { this.#state = 'subscription-required'; this.#binding = null; this.#emit(); return this.snapshot(); }
      assertPushSubscriptionBinding(subscription, this.#key);
      return this.#persist(subscription, epoch);
    });
  }
  watch() {
    this.#open(); if (this.#listeners.length) return;
    const reconcile = () => { if (!this.#revoked) this.reconcile().catch(() => {}); };
    const listen = (target, type, callback) => { target?.addEventListener?.(type, callback); this.#listeners.push(() => target?.removeEventListener?.(type, callback)); };
    listen(globalThis, 'online', reconcile);
    listen(globalThis.navigator?.serviceWorker, 'message', event => {
      if (event.data?.type !== 'rawnode-push-subscription-change') return;
      this.#existingRegistration().then(registration => {
        if (!this.#closed && event.source === registration?.active) reconcile();
      }).catch(() => {});
    });
    this.#listeners.push(this.#pwa.subscribe(reconcile));
  }
  /** Call before host sign-out; host logout must also invoke server revokeSession. */
  async revokeSession() {
    this.#open(); this.#revoked = true; const epoch = ++this.#epoch;
    for (const request of this.#requests) request.abort();
    this.#binding = null;
    try {
      await this.#request('/revoke-session', 'POST', {}, epoch);
      const registration = await this.#existingRegistration();
      const subscription = await registration?.pushManager.getSubscription();
      if (subscription && !await subscription.unsubscribe()) throw fault('PUSH_UNSUBSCRIBE_FAILED');
      this.#open(); if (epoch !== this.#epoch) throw fault('PUSH_LIFECYCLE_SUPERSEDED');
      this.#state = 'revoked'; this.#error = null; this.#emit(); return this.snapshot();
    } catch (error) { if (!this.#closed && epoch === this.#epoch) { this.#state = 'error'; this.#error = error.code || 'PUSH_REVOCATION_FAILED'; this.#emit(); } throw error; }
  }
  async unregister({ confirm = false, clearOffline = false } = {}) {
    this.#open();
    if (confirm !== true || typeof this.#pwa.unregister !== 'function') throw fault('PWA_CONFIRMATION_REQUIRED');
    if (this.#state !== 'revoked') await this.revokeSession();
    this.#open();
    return this.#pwa.unregister({ confirm: true, clearOffline });
  }
  dispose() {
    if (this.#closed) return;
    this.#closed = true; ++this.#epoch;
    for (const request of this.#requests) request.abort();
    for (const remove of this.#listeners.splice(0)) remove();
    this.#observers.clear(); this.#binding = null; this.#state = 'disposed';
  }
}
