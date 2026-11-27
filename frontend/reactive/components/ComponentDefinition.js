
'use strict';

import { deepFreeze, toArray } from '../internal/utils.js';

export class ComponentDefinition {
  constructor(input = {}) {
    if (typeof input === 'function') input = { name: input.name || 'AnonymousComponent', render: input };
    this.name = input.name || 'AnonymousComponent';
    this.props = deepFreeze(normalizeProps(input.props || {}));
    this.emits = Object.freeze(toArray(input.emits));
    this.slots = Object.freeze(toArray(input.slots));
    this.setup = input.setup || null;
    this.loader = input.loader || null;
    this.template = input.template || null;
    this.render = input.render || null;
    this.styles = Object.freeze(toArray(input.styles || input.style));
    this.assets = Object.freeze(toArray(input.assets));
    this.provide = deepFreeze({ ...(input.provide || {}) });
    this.expose = Object.freeze(toArray(input.expose));
    this.hydration = input.hydration || input.hydrate || 'immediate';
    this.suspense = input.suspense || null;
    this.errorBoundary = input.errorBoundary || null;
    this.keepAlive = input.keepAlive || false;
    this.shadow = input.shadow || false;
    this.lifecycle = deepFreeze({ ...(input.lifecycle || {}) });
    this.metadata = deepFreeze({ ...(input.metadata || {}) });
    Object.freeze(this);
  }
}

function normalizeProps(props) {
  if (Array.isArray(props)) return Object.fromEntries(props.map((name) => [name, {}]));
  const output = {};
  for (const [name, definition] of Object.entries(props || {})) {
    if (typeof definition === 'function') output[name] = { type: definition };
    else if (definition == null) output[name] = {};
    else output[name] = { ...definition };
  }
  return output;
}
