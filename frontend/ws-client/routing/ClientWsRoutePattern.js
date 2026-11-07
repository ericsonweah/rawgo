'use strict';

import {
  ClientWsRouteConfigurationError,
} from './errors/ClientWsRouteError.js';
import { normalizeName } from './safe.js';

export class ClientWsRoutePattern {
  constructor(pattern, options = {}) {
    this.pattern = normalizeName(pattern, {
      label: 'WebSocket event pattern',
      maxLength: options.maxLength || 512,
    });

    this.separator = options.separator || inferSeparator(this.pattern);
    this.maxSegments = Math.max(1, Number(options.maxSegments) || 64);
    this.tokens = compileTokens(
      this.pattern,
      this.separator,
      this.maxSegments,
    );
    this.dynamic = this.tokens.some((token) => token.type !== 'static');
    this.score = this.tokens.reduce(
      (score, token) => score + (
        token.type === 'static'
          ? 10
          : token.type === 'param'
            ? 4
            : 1
      ),
      0,
    );

    Object.freeze(this.tokens);
  }

  match(value, constraints = null) {
    const parts = split(value, this.separator);
    const params = Object.create(null);
    let cursor = 0;

    for (const token of this.tokens) {
      if (token.type === 'wildcard') {
        const rest = parts.slice(cursor).join(this.separator);
        if (!matchesConstraint(readConstraint(constraints, token.name), rest)) {
          return null;
        }
        params[token.name] = rest;
        cursor = parts.length;
        break;
      }

      if (cursor >= parts.length) return null;
      const current = parts[cursor++];

      if (token.type === 'static') {
        if (current !== token.value) return null;
        continue;
      }

      if (!matchesConstraint(readConstraint(constraints, token.name), current)) {
        return null;
      }

      params[token.name] = current;
    }

    return cursor === parts.length ? params : null;
  }

  build(params = {}, constraints = null) {
    const source = params && typeof params === 'object'
      ? params
      : Object.create(null);

    const output = [];

    for (const token of this.tokens) {
      if (token.type === 'static') {
        output.push(token.value);
        continue;
      }

      const value = source[token.name];

      if (value == null || value === '') {
        throw new ClientWsRouteConfigurationError(
          `Missing WebSocket route parameter '${token.name}'.`,
          {
            event: this.pattern,
            details: {
              parameter: token.name,
            },
          },
        );
      }

      const normalized = String(value);

      if (token.type === 'param' && normalized.includes(this.separator)) {
        throw new ClientWsRouteConfigurationError(
          `WebSocket route parameter '${token.name}' contains the route separator.`,
          {
            event: this.pattern,
            details: {
              parameter: token.name,
              separator: this.separator,
            },
          },
        );
      }

      if (!matchesConstraint(readConstraint(constraints, token.name), normalized)) {
        throw new ClientWsRouteConfigurationError(
          `WebSocket route parameter '${token.name}' does not satisfy its constraint.`,
          {
            event: this.pattern,
            details: {
              parameter: token.name,
            },
          },
        );
      }

      output.push(normalized);
    }

    return output.join(this.separator);
  }

  parameters() {
    return this.tokens
      .filter((token) => token.type !== 'static')
      .map((token) => ({
        name: token.name,
        wildcard: token.type === 'wildcard',
      }));
  }
}

export function compareClientWsRoutePatterns(left, right) {
  return (
    right.score - left.score ||
    right.tokens.length - left.tokens.length ||
    left.pattern.localeCompare(right.pattern)
  );
}

function inferSeparator(pattern) {
  return pattern.includes('/') ? '/' : ':';
}

function compileTokens(pattern, separator, maximum) {
  const parts = split(pattern, separator);

  if (parts.length > maximum) {
    throw new ClientWsRouteConfigurationError(
      `WebSocket route pattern exceeds ${maximum} segments.`,
      {
        event: pattern,
      },
    );
  }

  const names = new Set();
  let wildcardSeen = false;

  return parts.map((part, index) => {
    if (part.startsWith('*')) {
      if (wildcardSeen || index !== parts.length - 1) {
        throw new ClientWsRouteConfigurationError(
          'A WebSocket route wildcard is allowed only once and must be the final segment.',
          {
            event: pattern,
          },
        );
      }

      wildcardSeen = true;
      const name = part.slice(1) || 'wildcard';
      validateParameter(name, names, pattern);

      return Object.freeze({
        type: 'wildcard',
        name,
      });
    }

    if (part.startsWith(':')) {
      const name = part.slice(1);
      validateParameter(name, names, pattern);

      return Object.freeze({
        type: 'param',
        name,
      });
    }

    return Object.freeze({
      type: 'static',
      value: part,
    });
  });
}

function split(value, separator) {
  const input = String(value || '');

  if (separator === '/') {
    return input
      .replace(/^\/+|\/+$/gu, '')
      .split('/')
      .filter(Boolean);
  }

  return input
    .split(separator)
    .filter((item) => item.length > 0);
}

function validateParameter(name, names, pattern) {
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/u.test(name)) {
    throw new ClientWsRouteConfigurationError(
      `Invalid WebSocket route parameter '${name}'.`,
      {
        event: pattern,
      },
    );
  }

  if (names.has(name)) {
    throw new ClientWsRouteConfigurationError(
      `Duplicate WebSocket route parameter '${name}'.`,
      {
        event: pattern,
      },
    );
  }

  names.add(name);
}

function readConstraint(constraints, name) {
  return constraints?.get?.(name) ?? constraints?.[name];
}

function matchesConstraint(constraint, value) {
  if (!constraint) return true;
  if (typeof constraint === 'function') return constraint(value) === true;

  if (constraint instanceof RegExp) {
    constraint.lastIndex = 0;
    return constraint.test(value);
  }

  if (Array.isArray(constraint)) return constraint.includes(value);
  return String(constraint) === String(value);
}

export default ClientWsRoutePattern;
