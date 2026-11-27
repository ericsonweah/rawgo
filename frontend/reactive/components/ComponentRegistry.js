
'use strict';

import { defineComponent } from './ComponentBuilder.js';

export class ComponentRegistry {
  constructor() { this.definitions = new Map(); this.instances = new Map(); }
  register(name, definition, options = {}) { const key = String(name || definition?.name); if (!key) throw new TypeError('Component name is required.'); if (this.definitions.has(key) && options.replace !== true) throw new Error(`Component already registered: ${key}`); const value = defineComponent(typeof definition === 'object' ? { name: key, ...definition } : { name: key, render: definition }); this.definitions.set(key, value); return value; }
  get(name) { return this.definitions.get(String(name)) || null; }
  track(instance) { this.instances.set(instance.id, instance); return () => this.instances.delete(instance.id); }
  snapshot() { return { registered: this.definitions.size, instances: this.instances.size, names: [...this.definitions.keys()] }; }
}
