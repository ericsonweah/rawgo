
'use strict';

import { RouteDefinition } from './RouteDefinition.js';

export class RouteBuilder {
  constructor(pathOrOptions, component = null) { this.value = typeof pathOrOptions === 'string' ? { path: pathOrOptions, component } : { ...(pathOrOptions || {}) }; this.children = []; }
  name(value) { this.value.name = value; return this; }
  component(value) { this.value.component = value; return this; }
  view(value) { this.value.view = value; return this; }
  layout(value) { this.value.layout = value; return this; }
  load(value) { this.value.loader = value; return this; }
  loader(value) { return this.load(value); }
  action(value) { this.value.action = value; return this; }
  assets(...value) { this.value.assets = (this.value.assets || []).concat(value.flat()); return this; }
  head(value) { this.value.head = value; return this; }
  middleware(...value) { this.value.middleware = (this.value.middleware || []).concat(value.flat()); return this; }
  guard(value) { this.value.beforeEnter = (this.value.beforeEnter || []).concat(value); return this; }
  beforeEnter(value) { return this.guard(value); }
  leave(value) { this.value.beforeLeave = (this.value.beforeLeave || []).concat(value); return this; }
  beforeLeave(value) { return this.leave(value); }
  where(name, pattern) { this.value.constraints = { ...(this.value.constraints || {}), [name]: pattern instanceof RegExp ? pattern.source : String(pattern) }; return this; }
  pending(value) { this.value.pending = value; return this; }
  catch(value) { this.value.errorBoundary = value; return this; }
  cache(value) { this.value.cache = typeof value === 'string' ? { mode: value } : value; return this; }
  prefetch(value = 'intent') { this.value.prefetch = value; return this; }
  hydrate(value) { this.value.hydration = value; return this; }
  scroll(value) { this.value.scroll = value; return this; }
  transition(value) { this.value.transition = value; return this; }
  keepAlive(value = true) { this.value.keepAlive = value; return this; }
  meta(value) { this.value.meta = { ...(this.value.meta || {}), ...value }; return this; }
  child(pathOrBuilder, component = null) { const builder = pathOrBuilder instanceof RouteBuilder ? pathOrBuilder : new RouteBuilder(pathOrBuilder, component); this.children.push(builder); return builder; }
  build(parent = null) { const route = new RouteDefinition(this.value, parent); route.children = this.children.map((child) => child.build(route)); return route; }
}
export function route(pathOrOptions, component) { return new RouteBuilder(pathOrOptions, component); }
