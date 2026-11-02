
'use strict';

export class EventBus {
  constructor({ maxListeners = 100, errorHandler = null } = {}) {
    this.maxListeners = Math.max(1, Number(maxListeners) || 100);
    this.errorHandler = typeof errorHandler === 'function' ? errorHandler : null;
    this.listeners = new Map();
    this.closed = false;
  }

  on(event, listener, options = {}) {
    if (this.closed) throw new Error('EventBus is closed.');
    if (typeof listener !== 'function') throw new TypeError('listener must be a function');
    const name = String(event);
    let set = this.listeners.get(name);
    if (!set) this.listeners.set(name, set = new Set());
    if (set.size >= this.maxListeners) throw new Error(`Event listener limit exceeded for ${name}`);
    const record = { listener, once: options.once === true, signal: options.signal || null };
    set.add(record);
    const off = () => { set.delete(record); if (!set.size) this.listeners.delete(name); };
    if (record.signal) {
      if (record.signal.aborted) off();
      else record.signal.addEventListener('abort', off, { once: true });
    }
    return off;
  }

  once(event, listener, options = {}) { return this.on(event, listener, { ...options, once: true }); }
  off(event, listener) {
    const set = this.listeners.get(String(event));
    if (!set) return false;
    let removed = false;
    for (const record of set) if (!listener || record.listener === listener) { set.delete(record); removed = true; }
    if (!set.size) this.listeners.delete(String(event));
    return removed;
  }

  emit(event, ...args) {
    const records = [...(this.listeners.get(String(event)) || []), ...(this.listeners.get('*') || [])];
    for (const record of records) {
      if (record.once) this.off(event, record.listener);
      try { record.listener(...args); } catch (error) { this._handleError(error, event); }
    }
    return records.length;
  }

  async emitAsync(event, ...args) {
    const records = [...(this.listeners.get(String(event)) || []), ...(this.listeners.get('*') || [])];
    const results = [];
    for (const record of records) {
      if (record.once) this.off(event, record.listener);
      try { results.push(await record.listener(...args)); }
      catch (error) { this._handleError(error, event); }
    }
    return results;
  }

  _handleError(error, event) {
    if (this.errorHandler) { try { this.errorHandler(error, { event }); return; } catch {} }
    if (event !== 'error' && this.listeners.has('error')) this.emit('error', error, { event });
    else globalThis.console?.error?.('[rawnode-reactive:event]', error);
  }

  removeAllListeners(event = undefined) {
    if (event === undefined) this.listeners.clear();
    else this.listeners.delete(String(event));
  }

  close() { this.closed = true; this.listeners.clear(); }
}

export default EventBus;
