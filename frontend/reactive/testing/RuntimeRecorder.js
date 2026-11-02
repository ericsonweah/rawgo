
'use strict';
export class RuntimeRecorder { constructor(runtime) { this.runtime = runtime; this.events = []; this.off = []; for (const name of ['booted', 'runtimeError', 'closed']) this.off.push(runtime.on(name, (...args) => this.events.push({ name, at: Date.now(), args }))); } snapshot() { return { events: this.events.slice(), runtime: this.runtime.snapshot() }; } close() { for (const off of this.off) off(); this.off.length = 0; } }
