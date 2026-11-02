
'use strict';

import { ComponentDefinition } from './ComponentDefinition.js';

export class ComponentBuilder {
  constructor(nameOrOptions) { this.value = typeof nameOrOptions === 'string' ? { name: nameOrOptions } : { ...(nameOrOptions || {}) }; }
  props(value) { this.value.props = value; return this; }
  emits(...value) { this.value.emits = value.flat(); return this; }
  slots(...value) { this.value.slots = value.flat(); return this; }
  setup(value) { this.value.setup = value; return this; }
  load(value) { this.value.loader = value; return this; }
  template(value) { this.value.template = value; return this; }
  render(value) { this.value.render = value; return this; }
  styles(...value) { this.value.styles = value.flat(); return this; }
  assets(...value) { this.value.assets = value.flat(); return this; }
  provide(value) { this.value.provide = { ...(this.value.provide || {}), ...value }; return this; }
  expose(...value) { this.value.expose = value.flat(); return this; }
  hydrate(value) { this.value.hydration = value; return this; }
  suspense(value) { this.value.suspense = value; return this; }
  catch(value) { this.value.errorBoundary = value; return this; }
  keepAlive(value = true) { this.value.keepAlive = value; return this; }
  shadow(value = true) { this.value.shadow = value; return this; }
  on(name, callback) { this.value.lifecycle = { ...(this.value.lifecycle || {}), [name]: callback }; return this; }
  build() { return new ComponentDefinition(this.value); }
}
export function componentBuilder(nameOrOptions) { return new ComponentBuilder(nameOrOptions); }
export function defineComponent(input) { return input instanceof ComponentDefinition ? input : new ComponentDefinition(input); }
