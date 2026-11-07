'use strict';

import { boundedInteger } from '../shared/safe.js';

export class LiveCommandRegistry {
  constructor(options = {}) {
    this.commands = new Map();
    this.maxCommands = boundedInteger(options.maxCommands, 256, 1, 10_000);
    this.closed = false;
  }

  register(name, handler, options = {}) {
    if (this.closed) throw Object.assign(new Error('Command registry is closed.'), { code: 'LIVE_COMMAND_REGISTRY_CLOSED' });
    const key = normalizeName(name);
    if (typeof handler !== 'function') throw new TypeError(`Live browser command '${key}' must be a function.`);
    if (!this.commands.has(key) && this.commands.size >= this.maxCommands) throw Object.assign(new Error('Browser command limit exceeded.'), { code: 'LIVE_COMMAND_LIMIT' });
    if (this.commands.has(key) && options.replace !== true) throw Object.assign(new Error(`Browser command already registered: ${key}`), { code: 'LIVE_COMMAND_DUPLICATE' });
    this.commands.set(key, Object.freeze({ name: key, handler, policy: options.policy || null, description: options.description || null }));
    return () => this.unregister(key);
  }

  unregister(name) { return this.commands.delete(normalizeName(name)); }
  has(name) { return this.commands.has(normalizeName(name)); }
  get(name) { return this.commands.get(normalizeName(name)) || null; }
  list() { return Array.from(this.commands.values(), ({ name, description }) => ({ name, description })); }
  close() { this.closed = true; this.commands.clear(); }
}

function normalizeName(name) {
  const value = String(name || '').trim();
  if (!/^[a-z][a-z0-9_.:-]{0,127}$/i.test(value)) throw Object.assign(new Error(`Invalid browser command name: ${value}`), { code: 'LIVE_COMMAND_NAME_INVALID' });
  return value;
}

export default LiveCommandRegistry;
