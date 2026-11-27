
'use strict';

import { deepFreeze, toArray } from '../internal/utils.js';

export class PageDefinition {
  constructor(input = {}) {
    if (!input.path && !input.name) throw new TypeError('Page requires a path or name.');
    this.path = input.path || null;
    this.name = input.name || input.path || null;
    this.layout = input.layout || null;
    this.component = input.component || null;
    this.view = input.view || null;
    this.loader = input.loader || null;
    this.action = input.action || null;
    this.assets = Object.freeze(toArray(input.assets));
    this.head = input.head || null;
    this.middleware = Object.freeze(toArray(input.middleware));
    this.beforeEnter = Object.freeze(toArray(input.beforeEnter || input.guards));
    this.beforeLeave = Object.freeze(toArray(input.beforeLeave));
    this.roles = Object.freeze(toArray(input.roles));
    this.permissions = Object.freeze(toArray(input.permissions));
    this.policy = input.policy || null;
    this.pending = input.pending || null;
    this.errorBoundary = input.errorBoundary || null;
    this.cache = deepFreeze({ mode: 'none', ...(input.cache || {}) });
    this.prefetch = deepFreeze({ mode: 'intent', ...(typeof input.prefetch === 'object' ? input.prefetch : { mode: input.prefetch ?? 'intent' }) });
    this.hydration = input.hydration || 'immediate';
    this.scroll = input.scroll || 'top';
    this.keepAlive = input.keepAlive || false;
    this.transition = input.transition || null;
    this.meta = deepFreeze({ ...(input.meta || {}) });
    this.hooks = deepFreeze({ ...(input.hooks || {}) });
    Object.freeze(this);
  }
  async resolveHead(context) { return typeof this.head === 'function' ? await this.head(context) : this.head; }
  async authorize(context) {
    if (typeof this.policy === 'function' && !(await this.policy(context))) return false;
    const auth = context.auth || context.runtime?.resolve?.('auth');
    if (this.roles.length && !(await auth?.hasAnyRole?.(this.roles))) return false;
    if (this.permissions.length && !(await auth?.hasEveryPermission?.(this.permissions))) return false;
    return true;
  }
  toRoute() { return { ...this }; }
}
