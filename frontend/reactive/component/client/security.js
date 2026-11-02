'use strict';

import { byteLength, isPlainObject } from '../../internal/utils.js';

export const BLOCKED_COMPONENT_KEYS = Object.freeze(new Set([
  '__proto__',
  'prototype',
  'constructor',
]));

const ACTION_NAME = /^[A-Za-z_$][A-Za-z0-9_$:-]{0,127}$/;
const COMPONENT_SEGMENT = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;
const SENSITIVE_KEY = /(?:password|passwd|secret|token|authorization|cookie|credential|private[_-]?key|api[_-]?key|signature|checksum)/i;

export class ReactiveComponentSecurityError extends Error {
  constructor(message, options = {}) {
    super(String(message || 'Reactive component security policy rejected the operation.'));
    this.name = 'ReactiveComponentSecurityError';
    this.code = options.code || 'REACTIVE_COMPONENT_SECURITY_ERROR';
    this.details = options.details && typeof options.details === 'object'
      ? Object.freeze({ ...options.details })
      : null;
  }
}

export function normalizeComponentKey(value) {
  const input = String(value ?? '')
    .trim()
    .replace(/\\/g, '/')
    .replace(/\./g, '/')
    .replace(/^\/+|\/+$/g, '')
    .replace(/\/{2,}/g, '/');

  if (!input) {
    throw new ReactiveComponentSecurityError('Component key is required.', {
      code: 'REACTIVE_COMPONENT_KEY_REQUIRED',
    });
  }

  const segments = input.split('/');
  if (segments.length > 32 || segments.some((segment) => !COMPONENT_SEGMENT.test(segment))) {
    throw new ReactiveComponentSecurityError(`Invalid reactive component key: ${input}`, {
      code: 'REACTIVE_COMPONENT_KEY_INVALID',
      details: { key: input },
    });
  }

  return segments.map(toKebab).join('.');
}

export function assertActionName(value) {
  const name = String(value ?? '').trim();
  if (!ACTION_NAME.test(name) || BLOCKED_COMPONENT_KEYS.has(name)) {
    throw new ReactiveComponentSecurityError(`Invalid component action name: ${name || '[empty]'}`, {
      code: 'REACTIVE_COMPONENT_ACTION_INVALID',
      details: { action: name || null },
    });
  }
  return name;
}

export function normalizeActionDefinitions(rawActions) {
  const definitions = new Map();

  if (Array.isArray(rawActions)) {
    for (const item of rawActions) {
      const name = assertActionName(item);
      definitions.set(name, Object.freeze({ name, exposed: true, timeoutMs: 0 }));
    }
    return definitions;
  }

  if (isPlainObject(rawActions)) {
    for (const [rawName, rawDefinition] of Object.entries(rawActions)) {
      const name = assertActionName(rawName);
      if (rawDefinition === false || rawDefinition?.exposed === false) continue;
      const definition = rawDefinition === true || rawDefinition == null
        ? {}
        : (typeof rawDefinition === 'function' ? { handler: rawDefinition } : rawDefinition);
      if (!isPlainObject(definition)) {
        throw new ReactiveComponentSecurityError(`Action definition for ${name} must be an object, function, boolean, or null.`, {
          code: 'REACTIVE_COMPONENT_ACTION_DEFINITION_INVALID',
          details: { action: name },
        });
      }
      definitions.set(name, Object.freeze({
        name,
        exposed: true,
        handler: typeof definition.handler === 'function' ? definition.handler : null,
        timeoutMs: normalizeInteger(definition.timeoutMs ?? definition.timeout, 0, 0, 300_000),
        concurrency: normalizeInteger(definition.concurrency, 0, 0, 10_000),
        metadata: sanitizeComponentValue(definition.metadata || {}, {
          label: `action:${name}:metadata`,
          maxBytes: 32 * 1024,
          maxDepth: 8,
          maxKeys: 128,
        }),
      }));
    }
  }

  return definitions;
}

export function parseComponentProps(value, options = {}) {
  if (value == null || value === '') return Object.create(null);
  if (typeof value === 'object') {
    return sanitizeComponentValue(value, {
      label: options.label || 'component props',
      maxBytes: options.maxBytes,
      maxDepth: options.maxDepth,
      maxKeys: options.maxKeys,
    });
  }

  const text = String(value);
  const maxBytes = normalizeInteger(options.maxBytes, 64 * 1024, 128, 4 * 1024 * 1024);
  if (byteLength(text) > maxBytes) {
    throw new ReactiveComponentSecurityError(`Component props exceed ${maxBytes} bytes.`, {
      code: 'REACTIVE_COMPONENT_PROPS_TOO_LARGE',
      details: { maxBytes },
    });
  }

  let parsed;
  try {
    parsed = JSON.parse(text);
  } catch (cause) {
    throw new ReactiveComponentSecurityError('Component props must contain valid JSON.', {
      code: 'REACTIVE_COMPONENT_PROPS_INVALID_JSON',
      details: { message: cause?.message || String(cause) },
    });
  }

  if (!isPlainObject(parsed)) {
    throw new ReactiveComponentSecurityError('Component props must decode to an object.', {
      code: 'REACTIVE_COMPONENT_PROPS_INVALID_SHAPE',
    });
  }

  return sanitizeComponentValue(parsed, {
    label: options.label || 'component props',
    maxBytes,
    maxDepth: options.maxDepth,
    maxKeys: options.maxKeys,
  });
}

export function sanitizeComponentValue(value, options = {}) {
  const limits = {
    maxBytes: normalizeInteger(options.maxBytes, 256 * 1024, 128, 16 * 1024 * 1024),
    maxDepth: normalizeInteger(options.maxDepth, 24, 1, 128),
    maxKeys: normalizeInteger(options.maxKeys, 4096, 1, 1_000_000),
    label: String(options.label || 'component value'),
  };

  const state = {
    keys: 0,
    seen: new WeakMap(),
  };

  const output = cloneSafe(value, 0, state, limits);
  const size = byteLength(safeStringify(output));
  if (size > limits.maxBytes) {
    throw new ReactiveComponentSecurityError(`${limits.label} exceeds ${limits.maxBytes} bytes.`, {
      code: 'REACTIVE_COMPONENT_VALUE_TOO_LARGE',
      details: { label: limits.label, bytes: size, maxBytes: limits.maxBytes },
    });
  }

  return output;
}

function cloneSafe(value, depth, state, limits) {
  if (depth > limits.maxDepth) {
    throw new ReactiveComponentSecurityError(`${limits.label} exceeds maximum depth ${limits.maxDepth}.`, {
      code: 'REACTIVE_COMPONENT_VALUE_TOO_DEEP',
      details: { label: limits.label, maxDepth: limits.maxDepth },
    });
  }

  if (value == null || typeof value === 'string' || typeof value === 'boolean') return value;
  if (typeof value === 'number') return Number.isFinite(value) ? value : null;
  if (typeof value === 'bigint') return value.toString();
  if (typeof value === 'function' || typeof value === 'symbol') return undefined;
  if (value instanceof Date) return new Date(value.getTime());
  if (value instanceof URL) return String(value);

  if (state.seen.has(value)) {
    throw new ReactiveComponentSecurityError(`${limits.label} contains a cycle.`, {
      code: 'REACTIVE_COMPONENT_VALUE_CYCLIC',
      details: { label: limits.label },
    });
  }

  state.seen.set(value, true);

  if (Array.isArray(value)) {
    const out = new Array(value.length);
    for (let index = 0; index < value.length; index += 1) {
      out[index] = cloneSafe(value[index], depth + 1, state, limits);
    }
    state.seen.delete(value);
    return out;
  }

  if (!isPlainObject(value)) {
    throw new ReactiveComponentSecurityError(`${limits.label} contains an unsupported object type.`, {
      code: 'REACTIVE_COMPONENT_VALUE_UNSUPPORTED',
      details: { label: limits.label, type: value?.constructor?.name || typeof value },
    });
  }

  const out = Object.create(null);
  for (const key of Object.keys(value)) {
    if (BLOCKED_COMPONENT_KEYS.has(key)) {
      throw new ReactiveComponentSecurityError(`Unsafe key rejected in ${limits.label}: ${key}`, {
        code: 'REACTIVE_COMPONENT_UNSAFE_KEY',
        details: { label: limits.label, key },
      });
    }
    state.keys += 1;
    if (state.keys > limits.maxKeys) {
      throw new ReactiveComponentSecurityError(`${limits.label} exceeds maximum key count ${limits.maxKeys}.`, {
        code: 'REACTIVE_COMPONENT_TOO_MANY_KEYS',
        details: { label: limits.label, maxKeys: limits.maxKeys },
      });
    }
    const cloned = cloneSafe(value[key], depth + 1, state, limits);
    if (cloned !== undefined) out[key] = cloned;
  }
  state.seen.delete(value);
  return out;
}

export function sanitizeComponentTemplate(root, options = {}) {
  if (!root || typeof root.querySelectorAll !== 'function') return root;
  const allowInlineStyles = options.allowInlineStyles === true;
  const allowDataImages = options.allowDataImages === true;
  const candidates = [];
  if (root.nodeType === 1) candidates.push(root);
  candidates.push(...root.querySelectorAll('*'));

  for (const element of candidates) {
    const tag = String(element.tagName || '').toLowerCase();
    if (
      tag === 'script'
      || tag === 'iframe'
      || tag === 'object'
      || tag === 'embed'
      || tag === 'base'
      || tag === 'link'
      || tag === 'meta'
    ) {
      element.remove();
      continue;
    }
    if (tag === 'style' && !allowInlineStyles) {
      element.remove();
      continue;
    }

    for (const attribute of [...(element.attributes || [])]) {
      const name = attribute.name.toLowerCase();
      const raw = String(attribute.value || '').trim();
      if (name.startsWith('on') || name === 'srcdoc') {
        element.removeAttribute(attribute.name);
        continue;
      }
      if (name === 'style' && !allowInlineStyles) {
        element.removeAttribute(attribute.name);
        continue;
      }
      if (['href', 'src', 'action', 'formaction', 'poster', 'xlink:href'].includes(name)) {
        if (/^(?:javascript|vbscript):/i.test(raw)) {
          element.removeAttribute(attribute.name);
          continue;
        }
        if (/^data:/i.test(raw) && !(allowDataImages && /^data:image\//i.test(raw))) {
          element.removeAttribute(attribute.name);
        }
      }
      if (name === 'srcset') {
        const candidates = raw.split(',').map((candidate) => candidate.trim().split(/\s+/, 1)[0]).filter(Boolean);
        const unsafe = candidates.some((candidate) => {
          if (/^(?:javascript|vbscript):/i.test(candidate)) return true;
          if (/^data:/i.test(candidate)) return !(allowDataImages && /^data:image\//i.test(candidate));
          return false;
        });
        if (unsafe) element.removeAttribute(attribute.name);
      }
      if (name === 'target' && raw.toLowerCase() === '_blank') {
        const rel = new Set(String(element.getAttribute('rel') || '').split(/\s+/).filter(Boolean));
        rel.add('noopener');
        rel.add('noreferrer');
        element.setAttribute('rel', [...rel].join(' '));
      }
    }
  }

  return root;
}

export function redactComponentState(value, options = {}) {
  if (options.includeSensitive === true) return sanitizeComponentValue(value, {
    label: 'component state',
    maxBytes: options.maxBytes || 256 * 1024,
  });

  const seen = new WeakSet();
  const visit = (input) => {
    if (input == null || typeof input !== 'object') return input;
    if (seen.has(input)) return '[circular]';
    seen.add(input);
    if (Array.isArray(input)) return input.map(visit);
    const out = Object.create(null);
    for (const [key, item] of Object.entries(input)) {
      out[key] = SENSITIVE_KEY.test(key) ? '[redacted]' : visit(item);
    }
    return out;
  };
  return visit(value);
}

export function safeStringify(value) {
  try {
    return JSON.stringify(value);
  } catch {
    return 'null';
  }
}

function toKebab(value) {
  return String(value)
    .replace(/([a-z0-9])([A-Z])/g, '$1-$2')
    .replace(/[_\s]+/g, '-')
    .replace(/-+/g, '-')
    .toLowerCase();
}

function normalizeInteger(value, fallback, min, max) {
  const number = Number(value);
  return Number.isSafeInteger(number) && number >= min && number <= max ? number : fallback;
}
