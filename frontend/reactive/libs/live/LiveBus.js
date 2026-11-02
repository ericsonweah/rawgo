
// resources/assets/js/reactive/libs/live/LiveBus.js
"use strict";

/**
 * LiveBus
 * -------
 * Lightweight synchronous event bus for RawNode Live.
 * No dependencies. No async. No DOM. No transport.
 */

class LiveBus {
  constructor() {
    this._events = new Map();
  }

  on(event, fn) {
    let set = this._events.get(event);
    if (!set) {
      set = new Set();
      this._events.set(event, set);
    }
    set.add(fn);
    return () => set.delete(fn);
  }

  once(event, fn) {
    const off = this.on(event, (...args) => {
      off();
      fn(...args);
    });
    return off;
  }

  off(event, fn) {
    const set = this._events.get(event);
    if (set) set.delete(fn);
  }

  emit(event, payload) {
    const set = this._events.get(event);
    if (!set) return;
    for (const fn of set) {
      try {
        fn(payload);
      } catch (err) {
        console.error(`[LiveBus] handler error for "${event}"`, err);
      }
    }
  }

  clear(event) {
    if (event) this._events.delete(event);
    else this._events.clear();
  }
}

// Singleton — there must only ever be ONE
const liveBus = new LiveBus();

export default {
	liveBus,
	LiveBus
}


export {
	liveBus,
	LiveBus
}
