'use strict';

// resources/assets/js/reactive/core/RadixRouter.js

import {
  LruMap,
  appendQuery,
  byteLength,
  cooperativeYield,
  createId,
  normalizeMethod,
  normalizePath,
  safeDecode,
  splitPath,
  throwIfAborted,
} from './MvcSupport.js';

const ALL_METHOD = 'ALL';
const DEFAULT_OPTIONS = Object.freeze({
  maxRoutes: 100_000,
  maxDepth: 256,
  maxPathBytes: 16 * 1024,
  maxOptionalVariants: 32,
  maxMatchSteps: 4096,
  cacheSize: 2048,
  duplicate: 'replace', // replace | ignore | error
  decodeParams: true,
  invalidEncoding: 'throw', // throw | raw
  trailingSlash: false,
  frozen: false,
});

class RadixNode {
  constructor(segment = '') {
    this.segment = segment;
    this.staticChildren = new Map();
    this.paramChildren = [];
    this.wildcardChildren = [];
    this.handlers = new Map();
  }
}

function normalizeOptions(options = {}) {
  return Object.freeze({
    ...DEFAULT_OPTIONS,
    ...(options || {}),
    maxRoutes: positiveInt(options.maxRoutes, DEFAULT_OPTIONS.maxRoutes),
    maxDepth: positiveInt(options.maxDepth, DEFAULT_OPTIONS.maxDepth),
    maxPathBytes: positiveInt(options.maxPathBytes, DEFAULT_OPTIONS.maxPathBytes),
    maxOptionalVariants: positiveInt(options.maxOptionalVariants, DEFAULT_OPTIONS.maxOptionalVariants),
    maxMatchSteps: positiveInt(options.maxMatchSteps, DEFAULT_OPTIONS.maxMatchSteps),
    cacheSize: positiveInt(options.cacheSize, DEFAULT_OPTIONS.cacheSize),
  });
}

function positiveInt(value, fallback) {
  const number = Number(value);
  return Number.isSafeInteger(number) && number > 0 ? number : fallback;
}

function escapeRegex(value) {
  return String(value).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function parseSegment(raw, options) {
  if (raw === '*') return { type: 'wildcard', name: 'wildcard', optional: false, pattern: null, score: 1 };
  if (raw.startsWith('*')) {
    const name = raw.slice(1) || 'wildcard';
    assertParamName(name);
    return { type: 'wildcard', name, optional: false, pattern: null, score: 1 };
  }

  const laravel = raw.match(/^\{([A-Za-z_$][A-Za-z0-9_$-]*)(\?)?\}$/);
  if (laravel) {
    return { type: 'param', name: laravel[1], optional: !!laravel[2], pattern: null, score: 10 };
  }

  if (raw.startsWith(':')) {
    const match = raw.match(/^:([A-Za-z_$][A-Za-z0-9_$-]*)(?:\((.*)\))?(\?)?$/);
    if (!match) throw routeError(`Invalid route parameter segment '${raw}'.`, 'ROUTE_PARAM_INVALID');
    const [, name, patternSource, optional] = match;
    let pattern = null;
    if (patternSource) {
      if (byteLength(patternSource) > 4096) throw routeError(`Route parameter constraint for '${name}' is too large.`, 'ROUTE_CONSTRAINT_TOO_LARGE');
      try { pattern = new RegExp(`^(?:${patternSource})$`); }
      catch (cause) {
        const error = routeError(`Invalid route constraint for '${name}'.`, 'ROUTE_CONSTRAINT_INVALID');
        error.cause = cause;
        throw error;
      }
    }
    return { type: 'param', name, optional: !!optional, pattern, score: pattern ? 20 : 10 };
  }

  return { type: 'static', value: raw, optional: false, pattern: null, score: 100 + raw.length };
}

function assertParamName(name) {
  if (!/^[A-Za-z_$][A-Za-z0-9_$-]*$/.test(name)) {
    throw routeError(`Invalid route parameter name '${name}'.`, 'ROUTE_PARAM_INVALID');
  }
}

function expandOptionalSegments(segments, maxVariants) {
  let variants = [[]];
  for (const segment of segments) {
    const descriptor = segment.descriptor;
    if (!descriptor.optional) {
      for (const variant of variants) variant.push(segment);
      continue;
    }
    const withSegment = variants.map((variant) => [...variant, { ...segment, descriptor: { ...descriptor, optional: false } }]);
    variants = [...variants, ...withSegment];
    if (variants.length > maxVariants) {
      throw routeError(`Route expands to more than ${maxVariants} optional variants.`, 'ROUTE_OPTIONAL_VARIANTS_EXCEEDED');
    }
  }
  const seen = new Set();
  return variants.filter((variant) => {
    const key = variant.map((item) => item.raw).join('/');
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

function normalizeWhere(where = null) {
  if (!where || typeof where !== 'object') return Object.freeze({});
  const output = Object.create(null);
  for (const [key, rule] of Object.entries(where)) {
    if (rule instanceof RegExp || typeof rule === 'function' || Array.isArray(rule)) output[key] = rule;
    else if (typeof rule === 'string') {
      try { output[key] = new RegExp(`^(?:${rule})$`); }
      catch { output[key] = rule; }
    } else output[key] = rule;
  }
  return Object.freeze(output);
}

function checkWhere(where, params, context) {
  for (const [key, rule] of Object.entries(where || {})) {
    const value = params[key];
    if (value == null) return false;
    if (rule instanceof RegExp) {
      rule.lastIndex = 0;
      if (!rule.test(String(value))) return false;
    } else if (typeof rule === 'function') {
      if (rule(value, params, context) !== true) return false;
    } else if (Array.isArray(rule)) {
      if (!rule.some((candidate) => String(candidate) === String(value))) return false;
    } else if (String(rule) !== String(value)) return false;
  }
  return true;
}

function cloneMatch(match) {
  if (!match) return null;
  return {
    ...match,
    params: { ...(match.params || {}) },
    allowedMethods: match.allowedMethods ? match.allowedMethods.slice() : undefined,
  };
}

function routeError(message, code, details = null) {
  const error = new Error(message);
  error.name = 'RadixRouterError';
  error.code = code;
  if (details) error.details = details;
  return error;
}

export class RadixRouter {
  constructor(options = {}) {
    this.options = normalizeOptions(options);
    this.root = new RadixNode();
    this.records = new Map();
    this.named = new Map();
    this.matchCache = new LruMap(this.options.cacheSize);
    this.routeCount = 0;
    this.version = 0;
    this.frozen = this.options.frozen === true;
    this.stats = {
      additions: 0,
      replacements: 0,
      removals: 0,
      lookups: 0,
      hits: 0,
      misses: 0,
      cacheHits: 0,
      maxStepsSeen: 0,
    };
  }

  add(method, path, handler, meta = {}) {
    this._assertMutable();
    if (typeof handler !== 'function') throw new TypeError('Route handler must be a function.');

    const methods = Array.isArray(method) ? method.map(normalizeMethod) : [normalizeMethod(method)];
    const normalizedPath = normalizePath(path, this.options);
    const rawSegments = splitPath(normalizedPath, this.options);
    const parsed = rawSegments.map((raw) => ({ raw, descriptor: parseSegment(raw, this.options) }));
    const variants = expandOptionalSegments(parsed, this.options.maxOptionalVariants);
    const duplicatePolicy = meta?.duplicate || this.options.duplicate;

    let additions = 0;
    for (const normalizedMethod of methods) {
      for (const variant of variants) {
        if (!this._peekRecord(normalizedMethod, variant)) additions++;
      }
    }
    if (this.routeCount + additions > this.options.maxRoutes) {
      throw routeError('Route table capacity exceeded.', 'ROUTE_CAPACITY_EXCEEDED', {
        current: this.routeCount,
        requested: additions,
        maxRoutes: this.options.maxRoutes,
      });
    }

    const named = meta?.name ? String(meta.name) : null;
    const namedOwner = named ? this.named.get(named) : null;
    if (
      namedOwner &&
      duplicatePolicy !== 'replace' &&
      !(namedOwner.path === normalizedPath && methods.includes(namedOwner.method) && namedOwner.handler === handler)
    ) {
      throw routeError(`Duplicate route name '${named}'.`, 'ROUTE_NAME_DUPLICATE');
    }

    const records = [];

    for (const normalizedMethod of methods) {
      for (const variant of variants) {
        const record = this._insert(normalizedMethod, normalizedPath, variant, handler, meta);
        records.push(record);
      }
    }

    this._invalidate();
    return records.length === 1 ? records[0] : records;
  }

  route(method, path, ...handlers) {
    let meta = {};
    if (handlers.length && handlers[handlers.length - 1] && typeof handlers[handlers.length - 1] === 'object' && typeof handlers[handlers.length - 1] !== 'function') {
      meta = handlers.pop();
    }
    if (!handlers.length) throw new TypeError('At least one route handler is required.');
    const destination = handlers.pop();
    const middleware = handlers;
    return this.add(method, path, destination, {
      ...meta,
      middleware: [...(meta.middleware || []), ...middleware],
    });
  }

  _peekRecord(method, segments) {
    let node = this.root;
    for (const { descriptor } of segments) {
      if (descriptor.type === 'static') {
        node = node.staticChildren.get(descriptor.value);
      } else if (descriptor.type === 'param') {
        node = node.paramChildren.find((candidate) =>
          candidate.name === descriptor.name && String(candidate.pattern) === String(descriptor.pattern)
        )?.node;
      } else {
        node = node.wildcardChildren.find((candidate) => candidate.name === descriptor.name)?.node;
      }
      if (!node) return null;
    }
    return node.handlers.get(method) || null;
  }

  _insert(method, declaredPath, segments, handler, meta) {
    let node = this.root;
    const params = [];
    let score = 0;

    for (const { descriptor } of segments) {
      score += descriptor.score;
      if (descriptor.type === 'static') {
        let child = node.staticChildren.get(descriptor.value);
        if (!child) node.staticChildren.set(descriptor.value, child = new RadixNode(descriptor.value));
        node = child;
      } else if (descriptor.type === 'param') {
        let child = node.paramChildren.find((candidate) => candidate.name === descriptor.name && String(candidate.pattern) === String(descriptor.pattern));
        if (!child) {
          child = { name: descriptor.name, pattern: descriptor.pattern, node: new RadixNode(`:${descriptor.name}`), score: descriptor.score };
          node.paramChildren.push(child);
          node.paramChildren.sort((a, b) => b.score - a.score);
        }
        params.push(descriptor.name);
        node = child.node;
      } else {
        let child = node.wildcardChildren.find((candidate) => candidate.name === descriptor.name);
        if (!child) {
          child = { name: descriptor.name, node: new RadixNode(`*${descriptor.name}`) };
          node.wildcardChildren.push(child);
        }
        params.push(descriptor.name);
        node = child.node;
      }
    }

    const where = normalizeWhere(meta?.where);
    const signature = `${method} ${segments.map((item) => item.raw).join('/') || '/'}`;
    const existing = node.handlers.get(method);
    const duplicatePolicy = meta?.duplicate || this.options.duplicate;
    if (existing) {
      if (duplicatePolicy === 'error') throw routeError(`Duplicate route '${signature}'.`, 'ROUTE_DUPLICATE');
      if (duplicatePolicy === 'ignore') return existing;
      this._deleteRecord(existing);
      this.stats.replacements++;
    }

    const record = {
      id: createId('route'),
      method,
      path: declaredPath,
      variantPath: `/${segments.map((item) => item.raw).join('/')}`.replace(/\/$/, '') || '/',
      handler,
      meta: meta && typeof meta === 'object' ? { ...meta, where } : { where },
      where,
      name: meta?.name ? String(meta.name) : null,
      params: Object.freeze(params.slice()),
      score,
      node,
      createdAt: Date.now(),
    };

    node.handlers.set(method, record);
    this.records.set(record.id, record);
    if (record.name) {
      const namedOwner = this.named.get(record.name);
      if (
        namedOwner &&
        namedOwner.path === record.path &&
        namedOwner.method === record.method &&
        namedOwner.handler === record.handler
      ) {
        // Optional routes expand to multiple trie leaves. They share one public
        // name while each match record retains that name for diagnostics.
        record.nameOwner = false;
      } else {
        this.name(record, record.name, { replace: duplicatePolicy === 'replace' });
        record.nameOwner = true;
      }
    }
    this.routeCount++;
    this.stats.additions++;
    return record;
  }

  name(recordOrId, name, options = {}) {
    this._assertMutable();
    const record = typeof recordOrId === 'string' ? this.records.get(recordOrId) : recordOrId;
    if (!record) throw routeError('Cannot name an unknown route.', 'ROUTE_NOT_FOUND');
    const normalized = String(name || '').trim();
    if (!normalized) throw new TypeError('Route name is required.');
    const existing = this.named.get(normalized);
    if (existing && existing !== record && options.replace !== true) throw routeError(`Duplicate route name '${normalized}'.`, 'ROUTE_NAME_DUPLICATE');
    if (record.name && this.named.get(record.name) === record) this.named.delete(record.name);
    record.name = normalized;
    this.named.set(normalized, record);
    this._invalidate();
    return record;
  }

  async addMany(definitions = [], options = {}) {
    const output = [];
    const list = Array.isArray(definitions) ? definitions : Array.from(definitions || []);
    const budgetMs = Math.max(1, Number(options.budgetMs) || 6);
    const maxPerSlice = Math.max(1, Number(options.maxPerSlice) || 256);
    let sliceStart = performanceNow();
    let inSlice = 0;

    for (const definition of list) {
      throwIfAborted(options.signal);
      const record = Array.isArray(definition)
        ? this.add(...definition)
        : this.add(definition.method || 'GET', definition.path, definition.handler, definition.meta || definition);
      output.push(record);
      inSlice++;
      if (inSlice >= maxPerSlice || performanceNow() - sliceStart >= budgetMs) {
        await cooperativeYield(options.mode || 'microtask');
        sliceStart = performanceNow();
        inSlice = 0;
      }
    }
    return output;
  }

  lookupSync(method, path, options = {}) {
    this.stats.lookups++;
    const normalizedMethod = normalizeMethod(method);
    const normalizedPath = normalizePath(path, this.options);
    const cacheKey = `${normalizedMethod}\u0000${normalizedPath}`;
    if (options.cache !== false) {
      const cached = this.matchCache.get(cacheKey);
      if (cached !== undefined) {
        // Function constraints may depend on tenant/auth/navigation context. A
        // path-only cache entry is reusable only while those constraints still
        // accept the current context.
        if (cached && !checkWhere(cached.route?.where, cached.params, options.context)) {
          this.matchCache.delete(cacheKey);
        } else {
          this.stats.cacheHits++;
          if (cached === null) this.stats.misses++;
          else this.stats.hits++;
          return cloneMatch(cached);
        }
      }
    }

    const segments = splitPath(normalizedPath, this.options);
    const stack = [{ node: this.root, index: 0, params: Object.create(null), score: 0 }];
    let steps = 0;
    let methodMismatch = null;

    while (stack.length) {
      const state = stack.pop();
      if (++steps > this.options.maxMatchSteps) throw routeError('Route lookup exceeded the configured traversal budget.', 'ROUTE_MATCH_BUDGET_EXCEEDED');
      const { node, index, params, score } = state;

      if (index === segments.length) {
        const record = selectMethod(node.handlers, normalizedMethod);
        if (record && checkWhere(record.where, params, options.context)) {
          const match = {
            handler: record.handler,
            meta: record.meta,
            params,
            route: record,
            method: normalizedMethod,
            path: normalizedPath,
            score: score + record.score,
          };
          this.stats.maxStepsSeen = Math.max(this.stats.maxStepsSeen, steps);
          this.stats.hits++;
          if (options.cache !== false) this.matchCache.set(cacheKey, match);
          return cloneMatch(match);
        }
        if (node.handlers.size) methodMismatch = node;
        for (let wildcardIndex = node.wildcardChildren.length - 1; wildcardIndex >= 0; wildcardIndex--) {
          const wildcard = node.wildcardChildren[wildcardIndex];
          const nextParams = { ...params, [wildcard.name]: '' };
          const wildcardRecord = selectMethod(wildcard.node.handlers, normalizedMethod);
          if (wildcardRecord && checkWhere(wildcardRecord.where, nextParams, options.context)) {
            const match = { handler: wildcardRecord.handler, meta: wildcardRecord.meta, params: nextParams, route: wildcardRecord, method: normalizedMethod, path: normalizedPath, score: score + wildcardRecord.score };
            this.stats.hits++;
            if (options.cache !== false) this.matchCache.set(cacheKey, match);
            return cloneMatch(match);
          }
        }
        continue;
      }

      const raw = segments[index];
      const decoded = safeDecode(raw, { decode: this.options.decodeParams, invalidEncoding: this.options.invalidEncoding });

      // Push lower-priority branches first because the stack is LIFO.
      for (let wildcardIndex = node.wildcardChildren.length - 1; wildcardIndex >= 0; wildcardIndex--) {
        const wildcard = node.wildcardChildren[wildcardIndex];
        const restRaw = segments.slice(index).join('/');
        const rest = safeDecode(restRaw, { decode: this.options.decodeParams, invalidEncoding: this.options.invalidEncoding });
        stack.push({ node: wildcard.node, index: segments.length, params: { ...params, [wildcard.name]: rest }, score: score + 1 });
      }

      for (let paramIndex = node.paramChildren.length - 1; paramIndex >= 0; paramIndex--) {
        const param = node.paramChildren[paramIndex];
        if (param.pattern) {
          param.pattern.lastIndex = 0;
          if (!param.pattern.test(decoded)) continue;
        }
        stack.push({ node: param.node, index: index + 1, params: { ...params, [param.name]: decoded }, score: score + param.score });
      }

      const staticNode = node.staticChildren.get(raw) || (decoded !== raw ? node.staticChildren.get(decoded) : null);
      if (staticNode) stack.push({ node: staticNode, index: index + 1, params, score: score + 100 + raw.length });
    }

    this.stats.maxStepsSeen = Math.max(this.stats.maxStepsSeen, steps);
    this.stats.misses++;
    const miss = options.methodNotAllowed && methodMismatch
      ? { methodNotAllowed: true, allowedMethods: allowedMethods(methodMismatch), params: {}, path: normalizedPath, method: normalizedMethod }
      : null;
    if (options.cache !== false && !miss?.methodNotAllowed) this.matchCache.set(cacheKey, null);
    return miss;
  }

  async lookup(method, path, options = {}) {
    throwIfAborted(options.signal);
    return this.lookupSync(method, path, options);
  }

  match(method, path, options = {}) {
    return this.lookupSync(method, path, options);
  }

  has(method, path) {
    return !!this.lookupSync(method, path, { cache: false });
  }

  remove(recordOrMethod, path = undefined) {
    this._assertMutable();
    let records = [];
    if (typeof recordOrMethod === 'object' && recordOrMethod?.id) records = [recordOrMethod];
    else if (path === undefined && this.records.has(String(recordOrMethod))) records = [this.records.get(String(recordOrMethod))];
    else {
      const method = normalizeMethod(recordOrMethod);
      const normalizedPath = normalizePath(path, this.options);
      records = [...this.records.values()].filter((record) => record.method === method && record.path === normalizedPath);
    }
    let removed = 0;
    for (const record of records) {
      if (!record) continue;
      if (record.node?.handlers?.get(record.method) === record) record.node.handlers.delete(record.method);
      this._deleteRecord(record);
      removed++;
    }
    if (removed) {
      this.stats.removals += removed;
      this._invalidate();
    }
    return removed;
  }

  _deleteRecord(record) {
    this.records.delete(record.id);
    if (record.name && this.named.get(record.name) === record) {
      this.named.delete(record.name);
      const replacement = [...this.records.values()].find((candidate) =>
        candidate.name === record.name &&
        candidate.path === record.path &&
        candidate.method === record.method &&
        candidate.handler === record.handler
      );
      if (replacement) {
        replacement.nameOwner = true;
        this.named.set(record.name, replacement);
      }
    }
    this.routeCount = Math.max(0, this.routeCount - 1);
  }

  clear() {
    this._assertMutable();
    this.root = new RadixNode();
    this.records.clear();
    this.named.clear();
    this.routeCount = 0;
    this._invalidate();
    return this;
  }

  url(name, params = {}, query = {}) {
    const record = this.named.get(String(name));
    if (!record) throw routeError(`Unknown route name '${name}'.`, 'ROUTE_NAME_NOT_FOUND');
    let path = record.path;
    path = path.replace(/\{([A-Za-z_$][A-Za-z0-9_$-]*)(\?)?\}/g, (_all, key, optional) => serializeParam(key, params, optional));
    path = path.replace(/:([A-Za-z_$][A-Za-z0-9_$-]*)(?:\([^)]*\))?(\?)?/g, (_all, key, optional) => serializeParam(key, params, optional));
    path = path.replace(/\*([A-Za-z_$][A-Za-z0-9_$-]*)?/g, (_all, key) => {
      const value = params[key || 'wildcard'];
      if (value == null) return '';
      return String(value).split('/').map((part) => encodeURIComponent(part)).join('/');
    });
    path = normalizePath(path, this.options);
    return appendQuery(path, query);
  }

  freeze() { this.frozen = true; return this; }
  unfreeze() { this.frozen = false; return this; }

  doctor() {
    const diagnostics = [];
    if (this.routeCount > this.options.maxRoutes * 0.9) diagnostics.push({ level: 'warning', code: 'ROUTE_CAPACITY_NEAR_LIMIT', routeCount: this.routeCount });
    for (const record of this.records.values()) {
      if (!record.name) continue;
      const owner = this.named.get(record.name);
      if (!owner || owner.path !== record.path || owner.method !== record.method || owner.handler !== record.handler) {
        diagnostics.push({ level: 'error', code: 'ROUTE_NAME_INDEX_MISMATCH', route: record.path, name: record.name });
      }
    }
    return { ok: !diagnostics.some((item) => item.level === 'error'), diagnostics, snapshot: this.snapshot() };
  }

  snapshot() {
    return {
      version: this.version,
      frozen: this.frozen,
      routeCount: this.routeCount,
      namedRoutes: this.named.size,
      cacheEntries: this.matchCache.size,
      options: { ...this.options },
      stats: { ...this.stats },
      routes: [...this.records.values()].map((record) => ({
        id: record.id,
        method: record.method,
        path: record.path,
        variantPath: record.variantPath,
        name: record.name,
        params: record.params.slice(),
        score: record.score,
      })),
    };
  }

  _assertMutable() {
    if (this.frozen) throw routeError('Route table is frozen.', 'ROUTE_TABLE_FROZEN');
  }

  _invalidate() {
    this.version++;
    this.matchCache.clear();
  }
}

function performanceNow() {
  return globalThis.performance?.now?.() ?? Date.now();
}

function selectMethod(handlers, method) {
  return handlers.get(method)
    || (method === 'HEAD' ? handlers.get('GET') : null)
    || handlers.get(ALL_METHOD)
    || null;
}

function allowedMethods(node) {
  const methods = new Set(node.handlers.keys());
  if (methods.has('GET')) methods.add('HEAD');
  methods.delete(ALL_METHOD);
  return [...methods].sort();
}

function serializeParam(key, params, optional) {
  const value = params?.[key];
  if (value == null || value === '') {
    if (optional) return '';
    throw routeError(`Missing route parameter '${key}'.`, 'ROUTE_PARAM_MISSING', { key });
  }
  let routeValue = value;
  if (routeValue && typeof routeValue === 'object') {
    routeValue = routeValue.toRouteKey?.()
      ?? routeValue.getRouteKey?.()
      ?? routeValue.toParam?.(key)
      ?? routeValue[key]
      ?? routeValue.slug
      ?? routeValue.id;
  }
  if (routeValue == null) throw routeError(`Unable to serialize route parameter '${key}'.`, 'ROUTE_PARAM_UNSERIALIZABLE', { key });
  return encodeURIComponent(String(routeValue));
}

export default RadixRouter;
