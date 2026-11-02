
'use strict';

import { RouteBuilder } from './RouteBuilder.js';
import { RouteDefinition } from './RouteDefinition.js';

function safeDecode(value) {
  try { return decodeURIComponent(value); } catch { return value; }
}
const BLOCKED = new Set(['__proto__', 'constructor', 'prototype']);

export class RadixRouteTable {
  constructor(routes = []) { this.routes = []; this.named = new Map(); for (const route of routes) this.add(route); }
  add(input, parent = null) {
    const route = input instanceof RouteDefinition ? input : input instanceof RouteBuilder ? input.build(parent) : new RouteDefinition(input, parent);
    this.routes.push(route); this.routes.sort((a, b) => b.record.score - a.record.score);
    if (route.name) { if (this.named.has(route.name)) throw new Error(`Duplicate route name: ${route.name}`); this.named.set(route.name, route); }
    for (const child of route.children || []) this.add(child, route);
    return route;
  }
  match(input) {
    const url = input instanceof URL ? input : new URL(String(input), 'http://rawnode.local');
    for (const route of this.routes) {
      const match = route.record.regex.exec(url.pathname); if (!match) continue;
      const params = {};
      route.record.keys.forEach((key, index) => {
        const value = match[index + 1];
        if (value !== undefined && !BLOCKED.has(key.name)) params[key.name] = safeDecode(value);
      });
      const query = {};
      for (const [key, value] of url.searchParams.entries()) {
        if (!BLOCKED.has(key)) query[key] = value;
      }
      return { route, chain: route.chain(), params, query, url };
    }
    return null;
  }
  url(name, params = {}, query = {}) {
    const route = this.named.get(String(name)); if (!route) throw new Error(`Unknown route name: ${name}`);
    let path = route.path.replace(/:([^/?()]+)(?:\([^)]*\))?(\?)?/g, (_all, key, optional) => {
      const value = params[key]; if (value == null) { if (optional) return ''; throw new Error(`Missing route parameter ${key}`); } return encodeURIComponent(value);
    }).replace(/\*([^/]*)/g, (_all, key) => encodeURI(params[key || 'wildcard'] || ''));
    path = path.replace(/\/+/g, '/'); if (path.length > 1) path = path.replace(/\/$/, ''); const search = new URLSearchParams(); for (const [key, value] of Object.entries(query || {})) for (const item of Array.isArray(value) ? value : [value]) if (item != null) search.append(key, item);
    return search.size ? `${path}?${search}` : path;
  }
  snapshot() { return { routes: this.routes.map((r) => ({ path: r.path, name: r.name, score: r.record.score })), named: [...this.named.keys()] }; }
}
