'use strict';

import {
  ClientWsRouteConfigurationError,
} from './errors/ClientWsRouteError.js';

export class ClientWsRouteCollection {
  constructor(options = {}) {
    this.duplicatePolicy = options.duplicatePolicy || 'error';
    this.routes = [];
    this.bySignature = new Map();
    this.byName = new Map();
    this.frozen = false;
  }

  add(route) {
    if (this.frozen) {
      throw new ClientWsRouteConfigurationError(
        'WebSocket client route collection is frozen.',
      );
    }

    const signature = route.signature();
    const existing = this.bySignature.get(signature);

    if (existing) {
      if (this.duplicatePolicy === 'replace') {
        this._remove(existing);
      } else if (this.duplicatePolicy === 'ignore') {
        return existing;
      } else {
        throw new ClientWsRouteConfigurationError(
          `Duplicate WebSocket client route '${signature}'.`,
          {
            route: signature,
          },
        );
      }
    }

    if (route.routeName) this._assertName(route.routeName, route);

    this.routes.push(route);
    this.bySignature.set(signature, route);
    if (route.routeName) this.byName.set(route.routeName, route);

    const originalName = route.name.bind(route);

    route.name = (value) => {
      const previous = route.routeName;
      const result = originalName(value);

      try {
        this._assertName(route.routeName, route);
      } catch (error) {
        route.routeName = previous;
        throw error;
      }

      if (previous && this.byName.get(previous) === route) {
        this.byName.delete(previous);
      }

      this.byName.set(route.routeName, route);
      return result;
    };

    return route;
  }

  get length() {
    return this.routes.length;
  }

  named(name) {
    return this.byName.get(String(name)) || null;
  }

  has(name) {
    return this.byName.has(String(name));
  }

  list(options = {}) {
    return this.routes
      .filter((route) => {
        if (options.kind && route.kind !== options.kind) return false;
        if (options.direction && route.direction !== options.direction) return false;
        if (options.namespace && route.namespaceValue !== options.namespace) return false;
        return true;
      })
      .slice()
      .sort((left, right) => left.order - right.order);
  }

  manifest(options = {}) {
    return this.list(options).map((route) => route.manifest());
  }

  seal() {
    if (this.frozen) return this;

    for (const route of this.routes) route.seal();

    this.frozen = true;
    Object.freeze(this.routes);

    return this;
  }

  _remove(route) {
    const index = this.routes.indexOf(route);
    if (index !== -1) this.routes.splice(index, 1);

    this.bySignature.delete(route.signature());
    if (route.routeName && this.byName.get(route.routeName) === route) {
      this.byName.delete(route.routeName);
    }
  }

  _assertName(name, route) {
    const existing = this.byName.get(name);

    if (existing && existing !== route) {
      throw new ClientWsRouteConfigurationError(
        `Duplicate WebSocket client route name '${name}'.`,
        {
          route: name,
        },
      );
    }
  }
}

export default ClientWsRouteCollection;
