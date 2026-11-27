'use strict';

import { reconstructTokens, enrichTokenPositions } from './TokenContract.js';
import { deepFreeze } from './safe.js';
import { DEFAULT_TOKEN_SCOPE } from './HtmlRenderer.js';

const ANSI_RESET = '\u001b[0m';
const DEFAULT_ANSI = Object.freeze({
  comment: '\u001b[90m', string: '\u001b[32m', keyword: '\u001b[35m', directive: '\u001b[35m', live: '\u001b[36m', echo: '\u001b[36m',
  variable: '\u001b[94m', function: '\u001b[93m', type: '\u001b[96m', property: '\u001b[94m', constant: '\u001b[96m', number: '\u001b[33m',
  boolean: '\u001b[35m', null: '\u001b[35m', operator: '\u001b[37m', punctuation: '\u001b[37m', tag: '\u001b[34m', component: '\u001b[36m', attr: '\u001b[33m',
});

export class PlainRenderer { render(tokens) { return reconstructTokens(tokens); } }

export class TokenArrayRenderer {
  render(tokens, options = {}) {
    const positioned = options.positions === true ? enrichTokenPositions(tokens, options.positionOptions) : tokens || [];
    const output = positioned.map((token) => Object.freeze({
      ...token,
      scopes: Object.freeze(scopesFor(token)),
      language: token.language || options.language || null,
    }));
    return Object.freeze(output);
  }
}

export class SemanticTokenRenderer {
  render(tokens, options = {}) {
    const positioned = enrichTokenPositions(tokens, options.positionOptions);
    const output = [];
    for (const token of positioned) {
      let line = token.line; let column = token.column; let offset = token.start;
      const parts = String(token.value).split('\n');
      for (let index = 0; index < parts.length; index++) {
        const value = parts[index];
        if (value) output.push(Object.freeze({
          line, column, start: offset, length: value.length, type: token.type,
          scopes: Object.freeze(scopesFor(token)), language: token.language || options.language || null,
        }));
        offset += value.length + (index < parts.length - 1 ? 1 : 0);
        if (index < parts.length - 1) { line++; column = 1; }
        else column += value.length;
      }
    }
    return Object.freeze(output);
  }
}

export class AnsiRenderer {
  constructor(theme = null) { this.palette = Object.freeze({ ...DEFAULT_ANSI, ...(theme?.ansi || theme || {}) }); }
  render(tokens, options = {}) {
    const sanitize = options.allowControls === true ? String : sanitizeTerminalText;
    let output = '';
    let active = '';
    for (const token of tokens || []) {
      const value = sanitize(token?.value ?? '');
      const style = token?.type === 'text' ? '' : this.palette[token?.type] || '';
      if (style !== active) { if (active) output += ANSI_RESET; if (style) output += style; active = style; }
      output += value;
    }
    if (active) output += ANSI_RESET;
    return output;
  }
}

export function sanitizeTerminalText(value) {
  return String(value ?? '')
    .replace(/[\u001b\u009b]/g, '')
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/g, '');
}

function scopesFor(token) {
  if (Array.isArray(token?.scopes)) return [...token.scopes];
  if (typeof token?.scopes === 'string') return token.scopes.split(/\s+/).filter(Boolean);
  return String(DEFAULT_TOKEN_SCOPE[token?.type] || token?.type || 'text').split(/\s+/).filter(Boolean);
}

export const CODE_HIGHLIGHTER_RENDER_TARGETS = deepFreeze(['html', 'plain', 'tokens', 'semantic', 'ansi']);
export default Object.freeze({ PlainRenderer, TokenArrayRenderer, SemanticTokenRenderer, AnsiRenderer });
