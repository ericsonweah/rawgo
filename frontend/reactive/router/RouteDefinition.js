
'use strict';

import { deepFreeze, toArray } from '../internal/utils.js';
import { PageDefinition } from '../pages/PageDefinition.js';

export class RouteDefinition {
  constructor(input = {}, parent = null) {
    if (input instanceof PageDefinition) input = input.toRoute();
    if (!input.path) throw new TypeError('Route path is required.');
    this.path = normalizePath(input.path, parent?.path);
    this.name = input.name || null;
    this.component = input.component || null;
    this.view = input.view || null;
    this.layout = input.layout || parent?.layout || null;
    this.loader = input.loader || input.load || null;
    this.action = input.action || null;
    this.assets = Object.freeze(toArray(input.assets));
    this.head = input.head || null;
    this.middleware = Object.freeze([...(parent?.middleware || []), ...toArray(input.middleware)]);
    this.beforeEnter = Object.freeze(toArray(input.beforeEnter || input.guards));
    this.beforeLeave = Object.freeze(toArray(input.beforeLeave));
    this.constraints = deepFreeze({ ...(input.constraints || input.where || {}) });
    this.pending = input.pending || null;
    this.errorBoundary = input.errorBoundary || input.catch || null;
    this.cache = deepFreeze({ mode: 'none', ...(input.cache || {}) });
    this.prefetch = deepFreeze(typeof input.prefetch === 'object' ? input.prefetch : { mode: input.prefetch ?? 'intent' });
    this.hydration = input.hydration || 'immediate';
    this.scroll = input.scroll || 'top';
    this.transition = input.transition || null;
    this.keepAlive = input.keepAlive || false;
    this.meta = deepFreeze({ ...(parent?.meta || {}), ...(input.meta || {}) });
    this.parent = parent;
    this.children = [];
    this.record = compilePattern(this.path, this.constraints);
    Object.seal(this);
  }
  chain() { const output = []; let current = this; while (current) { output.unshift(current); current = current.parent; } return output; }
  async resolveHead(context) { return typeof this.head === 'function' ? await this.head(context) : this.head; }
}

export function normalizePath(path, parent = null) {
  let value = String(path || '/');
  if (parent && !value.startsWith('/')) value = `${parent.replace(/\/$/, '')}/${value}`;
  if (!value.startsWith('/')) value = `/${value}`;
  value = value.replace(/\/+/g, '/');
  return value.length > 1 ? value.replace(/\/$/, '') : value;
}

export function compilePattern(path, constraints = {}) {
  const keys = []; let score = 0;
  const segments = normalizePath(path).split('/').filter(Boolean);
  const pattern = segments.map((segment) => {
    if (segment === '*' || segment.startsWith('*')) { keys.push({ name: segment.slice(1) || 'wildcard', wildcard: true }); score += 1; return '(.*)'; }
    if (segment.startsWith(':')) {
      const optional = segment.endsWith('?');
      const body = segment.slice(1, optional ? -1 : undefined);
      const inline = body.match(/^([^()]+)\((.+)\)$/);
      const name = inline ? inline[1] : body;
      const source = inline?.[2] || constraints[name] || '[^/]+';
      keys.push({ name, optional }); score += optional ? 2 : 3;
      return optional ? `(?:(${source}))?` : `(${source})`;
    }
    score += 10; return escapeRegex(segment);
  });
  const source = segments.length ? `^/${pattern.join('/')}/?$` : '^/?$';
  return { regex: new RegExp(source), keys, score: score + segments.length };
}
function escapeRegex(value) { return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'); }
