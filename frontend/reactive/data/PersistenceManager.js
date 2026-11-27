'use strict';

export class MemoryPersistenceDriver {
  constructor() { this.data = new Map(); }
  async get(key) { return this.data.get(String(key)); }
  async set(key, value) { this.data.set(String(key), value); }
  async delete(key) { return this.data.delete(String(key)); }
  async keys(prefix = '') { return [...this.data.keys()].filter(key => key.startsWith(String(prefix))); }
  async clear(prefix = '') { for (const key of await this.keys(prefix)) this.data.delete(key); }
  async close() { this.data.clear(); }
}
export class LocalStorageDriver {
  constructor(options = {}) {
    this.storage = options.storage ?? availableStorage(); this.prefix = options.prefix ?? 'rawnode-reactive:';
    if (!this.storage) throw new Error('Local storage is unavailable. Inject { storage } or use MemoryPersistenceDriver.');
  }
  async get(key) { const value = this.storage.getItem(this.prefix + key); return value == null ? undefined : JSON.parse(value); }
  async set(key, value) { const encoded = JSON.stringify(value); if (encoded === undefined) throw new TypeError('Persistence values must be JSON serializable.'); this.storage.setItem(this.prefix + key, encoded); }
  async delete(key) { const exists = this.storage.getItem(this.prefix + key) !== null; this.storage.removeItem(this.prefix + key); return exists; }
  async keys(prefix = '') { const out = []; for (let index = 0; index < this.storage.length; index++) { const key = this.storage.key(index); if (key?.startsWith(this.prefix + prefix)) out.push(key.slice(this.prefix.length)); } return out; }
  async clear(prefix = '') { for (const key of await this.keys(prefix)) await this.delete(key); }
  async close() {}
}
export class PersistenceManager {
  constructor(options = {}) {
    const storage = options.storage ?? availableStorage();
    this.ownsDriver = !options.driver;
    this.driver = options.driver || (storage ? new LocalStorageDriver({ ...options, storage }) : new MemoryPersistenceDriver());
    this.namespace = String(options.namespace ?? 'app'); this.version = Number(options.version ?? 1);
    if (!this.namespace || this.namespace.includes(':')) throw new TypeError('Persistence namespace must be nonempty and must not contain a colon.');
    if (!Number.isSafeInteger(this.version) || this.version < 1) throw new TypeError('Persistence version must be a positive integer.');
    this.migrations = new Map(Object.entries(options.migrations || {}).map(([k, v]) => [Number(k), v]));
    this.initialization = null;
  }
  key(key) { return `${this.namespace}:${key}`; }
  async initialize() {
    if (!this.initialization) this.initialization = this._initialize().catch(error => { this.initialization = null; throw error; });
    return this.initialization;
  }
  async _initialize() {
    const stored = (await this.driver.get(this.key('__version'))) ?? 0;
    if (!Number.isSafeInteger(stored) || stored < 0) throw new Error('Stored persistence version is invalid.');
    if (stored > this.version) throw new Error(`Cannot downgrade persistence from version ${stored} to ${this.version}.`);
    for (let version = stored + 1; version <= this.version; version++) {
      await this.migrations.get(version)?.(this);
      // Commit each completed migration so a later failure cannot repeat it.
      await this.driver.set(this.key('__version'), version);
    }
    return this;
  }
  get(key) { return this.driver.get(this.key(key)); }
  set(key, value) { return this.driver.set(this.key(key), value); }
  delete(key) { return this.driver.delete(this.key(key)); }
  async clear() {
    const prefix = this.key('');
    if (typeof this.driver.keys !== 'function' || typeof this.driver.delete !== 'function') throw new Error('Namespace-safe clear requires driver.keys(prefix) and driver.delete(key).');
    for (const key of await this.driver.keys(prefix)) if (String(key).startsWith(prefix)) await this.driver.delete(key);
    this.initialization = null;
  }
  close() { if (this.ownsDriver) return this.driver.close?.(); }
}
function availableStorage() { try { return globalThis.localStorage || null; } catch { return null; } }
