'use strict';

export const RENDER_LIMITS = Object.freeze({
  maxDepth: 24,
  maxNodes: 10_000,
  maxStateBytes: 64 * 1024,
  maxIslands: 128,
  maxHeadTags: 64,
  maxTitleChars: 240,
  maxMetaChars: 1_024,
  maxStreamChunks: 256,
  maxStreamChunkBytes: 64 * 1024,
  maxStreamBytes: 512 * 1024,
  maxLoadingBytes: 32 * 1024,
  maxConcurrentStreams: 32,
  maxStreamTimeoutMs: 5_000,
  maxLoaderTimeoutMs: 2_500,
  maxHeadTimeoutMs: 1_000,
});

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype']);
const SAFE_META_NAMES = new Set(['description', 'robots', 'viewport', 'theme-color', 'color-scheme', 'referrer']);
const SAFE_META_PREFIXES = ['og:', 'twitter:'];

export function renderingError(code, message, details = {}) {
  const error = new Error(message);
  error.name = 'NexosRenderingError';
  error.code = code;
  error.details = Object.freeze({ ...details });
  return error;
}

export class RenderNotFoundSignal extends Error {
  constructor(details = {}) {
    super('Nexos route triggered notFound().');
    this.name = 'RenderNotFoundSignal';
    this.code = 'NEXOS_NOT_FOUND_SIGNAL';
    this.status = 404;
    this.details = Object.freeze({ ...details });
  }
}

export class RenderRedirectSignal extends Error {
  constructor(location, status = 307) {
    const normalized = normalizeRedirectLocation(location);
    if (![301, 302, 303, 307, 308].includes(status)) {
      throw renderingError('NEXOS_REDIRECT_STATUS_INVALID', 'Redirect status must be 301, 302, 303, 307, or 308.', { status });
    }
    super(`Nexos route redirected to ${normalized}.`);
    this.name = 'RenderRedirectSignal';
    this.code = 'NEXOS_REDIRECT_SIGNAL';
    this.location = normalized;
    this.status = status;
  }
}

export function notFound(details = {}) {
  throw new RenderNotFoundSignal(details);
}

export function redirect(location, status = 307) {
  throw new RenderRedirectSignal(location, status);
}

export function normalizeRedirectLocation(location) {
  const value = String(location ?? '').trim();
  if (!value.startsWith('/') || value.startsWith('//') || /[\u0000-\u001f\u007f\\]/u.test(value)) {
    throw renderingError('NEXOS_REDIRECT_LOCATION_INVALID', 'Redirects must target a normalized same-origin path.', { location });
  }
  return value;
}

export function escapeHtml(value) {
  return String(value ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

export function sanitizeUntrustedHtml(dirtyHtml) {
  const raw = String(dirtyHtml ?? '');
  if (typeof globalThis.DOMParser === 'function') {
    const parser = new globalThis.DOMParser();
    const doc = parser.parseFromString(raw, 'text/html');
    const dangerousTags = ['script', 'iframe', 'object', 'embed', 'base', 'meta', 'link', 'style', 'form', 'svg', 'math'];
    for (const tag of dangerousTags) {
      for (const el of Array.from(doc.querySelectorAll(tag))) {
        el.remove();
      }
    }
    const walker = doc.createTreeWalker(doc.body, 1);
    let node = walker.currentNode;
    while (node) {
      if (node.attributes) {
        for (const attr of Array.from(node.attributes)) {
          const name = attr.name.toLowerCase();
          const val = attr.value.trim().toLowerCase();
          if (name.startsWith('on') || name === 'srcdoc' || name === 'formaction') {
            node.removeAttribute(attr.name);
          } else if (['href', 'src', 'xlink:href', 'action'].includes(name)) {
            if (val.startsWith('javascript:') || val.startsWith('vbscript:') || val.startsWith('data:')) {
              node.removeAttribute(attr.name);
            }
          }
        }
      }
      node = walker.nextNode();
    }
    return doc.body.innerHTML;
  }
  return escapeHtml(raw);
}

export function escapeAttribute(value) {
  return escapeHtml(value);
}

export function safeJsonScript(value, limits = RENDER_LIMITS) {
  const normalized = safeData(value, limits);
  const encoded = JSON.stringify(normalized)
    .replaceAll('<', '\\u003c')
    .replaceAll('>', '\\u003e')
    .replaceAll('&', '\\u0026')
    .replaceAll('\u2028', '\\u2028')
    .replaceAll('\u2029', '\\u2029');
  const bytes = byteLengthUtf8(encoded);
  if (bytes > (limits.maxStateBytes ?? RENDER_LIMITS.maxStateBytes)) {
    throw renderingError('NEXOS_STATE_BUDGET_EXCEEDED', 'Serialized route state exceeds the configured byte budget.', {
      bytes,
      maxStateBytes: limits.maxStateBytes ?? RENDER_LIMITS.maxStateBytes,
    });
  }
  return encoded;
}

export function safeData(value, limits = RENDER_LIMITS) {
  const seen = new Set();
  let nodes = 0;

  function visit(current, depth, path) {
    nodes += 1;
    if (nodes > (limits.maxNodes ?? RENDER_LIMITS.maxNodes)) {
      throw renderingError('NEXOS_STATE_NODE_BUDGET_EXCEEDED', 'Serializable data exceeds the maximum node count.', { path, nodes });
    }
    if (depth > (limits.maxDepth ?? RENDER_LIMITS.maxDepth)) {
      throw renderingError('NEXOS_STATE_DEPTH_EXCEEDED', 'Serializable data exceeds the maximum depth.', { path, depth });
    }
    if (current === null || typeof current === 'string' || typeof current === 'boolean') return current;
    if (typeof current === 'number') {
      if (!Number.isFinite(current)) {
        throw renderingError('NEXOS_STATE_NON_FINITE_NUMBER', 'Serializable data cannot contain NaN or Infinity.', { path });
      }
      return current;
    }
    if (typeof current !== 'object') {
      throw renderingError('NEXOS_STATE_UNSERIALIZABLE', `Unsupported serializable value of type '${typeof current}'.`, { path });
    }
    if (seen.has(current)) {
      throw renderingError('NEXOS_STATE_CYCLE', 'Serializable data cannot contain circular references.', { path });
    }
    if (Array.isArray(current)) {
      seen.add(current);
      const copy = current.map((entry, index) => visit(entry, depth + 1, `${path}[${index}]`));
      seen.delete(current);
      return Object.freeze(copy);
    }
    const proto = Object.getPrototypeOf(current);
    if (proto !== Object.prototype && proto !== null) {
      throw renderingError('NEXOS_STATE_PROTOTYPE_FORBIDDEN', 'Serializable data must use plain objects and arrays.', { path });
    }
    if (Object.getOwnPropertySymbols(current).length > 0) {
      throw renderingError('NEXOS_STATE_SYMBOL_FORBIDDEN', 'Serializable data cannot contain symbol keys.', { path });
    }
    seen.add(current);
    const out = {};
    for (const key of Object.keys(current).sort()) {
      if (FORBIDDEN_KEYS.has(key)) {
        throw renderingError('NEXOS_STATE_FORBIDDEN_KEY', `Forbidden object key '${key}' in serializable state.`, { path, key });
      }
      const next = current[key];
      if (next !== undefined) out[key] = visit(next, depth + 1, `${path}.${key}`);
    }
    seen.delete(current);
    return Object.freeze(out);
  }

  const normalized = visit(value === undefined ? null : value, 0, '$');
  const bytes = byteLengthUtf8(JSON.stringify(normalized));
  if (bytes > (limits.maxStateBytes ?? RENDER_LIMITS.maxStateBytes)) {
    throw renderingError('NEXOS_STATE_BUDGET_EXCEEDED', 'Serializable data exceeds the configured byte budget.', {
      bytes,
      maxStateBytes: limits.maxStateBytes ?? RENDER_LIMITS.maxStateBytes,
    });
  }
  return normalized;
}

export function normalizeHead(contributions = [], limits = RENDER_LIMITS) {
  let title = 'NexosJS';
  let description = null;
  let canonical = null;
  let robots = null;
  const metaByKey = new Map();

  for (const raw of contributions) {
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
      throw renderingError('NEXOS_HEAD_INVALID', 'Head contributions must be plain objects.');
    }
    const allowedKeys = new Set(['title', 'description', 'canonical', 'robots', 'meta']);
    for (const key of Object.keys(raw)) {
      if (!allowedKeys.has(key)) {
        throw renderingError('NEXOS_HEAD_KEY_FORBIDDEN', `Unsupported head field '${key}'.`, { key });
      }
    }
    if (raw.title !== undefined) title = validateHeadText('title', raw.title, limits.maxTitleChars ?? RENDER_LIMITS.maxTitleChars);
    if (raw.description !== undefined) description = validateHeadText('description', raw.description, limits.maxMetaChars ?? RENDER_LIMITS.maxMetaChars);
    if (raw.robots !== undefined) robots = validateHeadText('robots', raw.robots, 128);
    if (raw.canonical !== undefined) canonical = normalizeCanonicalHref(raw.canonical);
    if (raw.meta !== undefined) {
      if (!Array.isArray(raw.meta)) throw renderingError('NEXOS_HEAD_META_INVALID', 'head.meta must be an array.');
      for (const item of raw.meta) {
        const normalized = normalizeMetaEntry(item, limits);
        metaByKey.set(normalized.key, normalized);
      }
    }
  }

  if (description !== null) metaByKey.set('name:description', { key: 'name:description', attr: 'name', name: 'description', content: description });
  if (robots !== null) metaByKey.set('name:robots', { key: 'name:robots', attr: 'name', name: 'robots', content: robots });
  if (metaByKey.size > (limits.maxHeadTags ?? RENDER_LIMITS.maxHeadTags)) {
    throw renderingError('NEXOS_HEAD_BUDGET_EXCEEDED', 'Head metadata exceeds the maximum tag count.', { count: metaByKey.size });
  }

  const meta = [...metaByKey.values()].sort((a, b) => a.key.localeCompare(b.key)).map((entry) => Object.freeze({
    [entry.attr]: entry.name,
    content: entry.content,
  }));
  return Object.freeze({ title, canonical, meta: Object.freeze(meta) });
}

export function renderHeadHtml(head) {
  const tags = [
    '<meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width, initial-scale=1">',
    `<title>${escapeHtml(head.title)}</title>`,
  ];
  if (head.canonical) tags.push(`<link rel="canonical" href="${escapeAttribute(head.canonical)}">`);
  for (const item of head.meta || []) {
    const attr = item.name ? 'name' : 'property';
    const key = item.name || item.property;
    tags.push(`<meta ${attr}="${escapeAttribute(key)}" content="${escapeAttribute(item.content)}">`);
  }
  return tags.join('');
}

function validateHeadText(field, value, maxChars) {
  const text = String(value ?? '').trim();
  if (!text || text.length > maxChars || /[\u0000-\u001f\u007f]/u.test(text)) {
    throw renderingError('NEXOS_HEAD_TEXT_INVALID', `Invalid head ${field} value.`, { field });
  }
  return text;
}

function normalizeCanonicalHref(href) {
  const value = String(href ?? '').trim();
  if (value.startsWith('/') && !value.startsWith('//') && !/[\u0000-\u001f\u007f\\]/u.test(value)) return value;
  throw renderingError('NEXOS_HEAD_CANONICAL_INVALID', 'Canonical head URLs must be normalized origin-relative paths.', { href });
}

function normalizeMetaEntry(item, limits) {
  if (!item || typeof item !== 'object' || Array.isArray(item)) {
    throw renderingError('NEXOS_HEAD_META_INVALID', 'Head meta entries must be plain objects.');
  }
  const keys = Object.keys(item);
  if (keys.some((key) => !['name', 'property', 'content'].includes(key)) || (Boolean(item.name) === Boolean(item.property))) {
    throw renderingError('NEXOS_HEAD_META_INVALID', 'Head meta entries require content and either name or property.');
  }
  const attr = item.name ? 'name' : 'property';
  const rawName = String(item[attr] ?? '').trim().toLowerCase();
  const safeName = SAFE_META_NAMES.has(rawName) || SAFE_META_PREFIXES.some((prefix) => rawName.startsWith(prefix));
  if (!safeName || !/^[a-z0-9:_-]{2,64}$/u.test(rawName)) {
    throw renderingError('NEXOS_HEAD_META_FORBIDDEN', `Forbidden head meta ${attr} '${rawName}'.`, { [attr]: rawName });
  }
  const content = validateHeadText('meta.content', item.content, limits.maxMetaChars ?? RENDER_LIMITS.maxMetaChars);
  return { key: `${attr}:${rawName}`, attr, name: rawName, content };
}

function byteLengthUtf8(str) {
  if (typeof TextEncoder === 'function') {
    return new TextEncoder().encode(str).byteLength;
  }
  return str.length;
}
