
'use strict';
export class FakeHistory { constructor(url = '/') { this.entries = [url]; this.index = 0; this.state = null; } pushState(state, _title, url) { this.entries.splice(this.index + 1); this.entries.push(String(url)); this.index++; this.state = state; } replaceState(state, _title, url) { this.entries[this.index] = String(url); this.state = state; } back() { if (this.index > 0) this.index--; return this.entries[this.index]; } forward() { if (this.index < this.entries.length - 1) this.index++; return this.entries[this.index]; } get current() { return this.entries[this.index]; } }
