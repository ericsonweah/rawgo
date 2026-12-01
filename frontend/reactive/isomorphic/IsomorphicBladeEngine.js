'use strict';

import { signal, effect, batch } from '../libs/reactivity.js';
import { applyDirectivesTree } from '../directives/directives.js';
import {
  PortableMoney,
  formatPortableValue,
  tryExtractBigInt,
  revivePortableState,
  encodePortableValue,
} from './PortableValues.js';
import {
  sanitizeMarkdownURL,
  renderMarkdownHtml,
  renderMarkdownInline,
  renderMarkdownText,
  protectMarkdownCodeForBlade,
  restoreMarkdownCodeGuards,
  dedentMarkdownBlock,
  findMarkdownEndDirective,
  maskMarkdownRegionsPreservingLines,
} from './MarkdownRenderer.js';
import { StatePrecedenceCoordinator, STATE_TIERS } from './StatePrecedence.js';

export {
  PortableMoney,
  formatPortableValue,
  tryExtractBigInt,
  revivePortableState,
  encodePortableValue,
  sanitizeMarkdownURL,
  renderMarkdownHtml,
  renderMarkdownInline,
  renderMarkdownText,
  StatePrecedenceCoordinator,
  STATE_TIERS,
};

export const RAWGO_VIEW_CONTRACT_VERSION = '1.0.0';

export const DIAG_UNCLOSED_EXPRESSION = 'RAWGO_VIEW_UNCLOSED_EXPRESSION';
export const DIAG_UNCLOSED_DIRECTIVE = 'RAWGO_VIEW_UNCLOSED_DIRECTIVE';
export const DIAG_UNEXPECTED_CLOSING_DIRECTIVE = 'RAWGO_VIEW_UNEXPECTED_CLOSING_DIRECTIVE';
export const DIAG_MALFORMED_EXPRESSION = 'RAWGO_VIEW_MALFORMED_EXPRESSION';
export const DIAG_SERVER_ONLY_DIRECTIVE = 'RAWGO_VIEW_SERVER_ONLY_DIRECTIVE';
export const DIAG_VIEW_NOT_FOUND = 'RAWGO_VIEW_NOT_FOUND';
export const DIAG_PATH_TRAVERSAL = 'RAWGO_VIEW_PATH_TRAVERSAL';
export const DIAG_REVISION_MISMATCH = 'RAWGO_VIEW_REVISION_MISMATCH';

const PARENT_TOKEN = '\u0000__RN_PARENT__\u0000';

const SERVER_ONLY_DIRECTIVES = new Set([
  'php',
  'do',
  'live',
  'livewire',
  'liveQuery',
  'livewireQuery',
  'presence',
  'livePresence',
  'crdt',
  'liveCrdt',
  'liveScripts',
  'rawgoLiveScripts',
]);

const CSS_AT_RULES = new Set([
  'media',
  'supports',
  'container',
  'keyframes',
  'layer',
  'font-face',
  'charset',
  'property',
  'scope',
  'starting-style',
  'view-transition',
  'page',
  'counter-style',
  'font-palette-values',
]);

export function stripThemeStyleBlocks(src) {
  const s = String(src ?? '');
  if (!s.includes('@themeStyle') && !s.includes('data-theme-style')) return s;
  return s.replace(/<style\b[^>]*(?:@themeStyle|data-theme-style)[^>]*>[\s\S]*?<\/style>/gi, '');
}

function isInsideURLAttributeStartJS(written) {
  if (!written || written.length < 6) return false;
  const ltIdx = written.lastIndexOf('<');
  if (ltIdx < 0 || written.indexOf('>', ltIdx) !== -1) return false;
  let pos = written.length - 1;
  if (written[pos] === '"' || written[pos] === "'") pos--;
  while (pos >= ltIdx && (written[pos] === ' ' || written[pos] === '\t' || written[pos] === '\n' || written[pos] === '\r')) pos--;
  if (pos < ltIdx || written[pos] !== '=') return false;
  pos--;
  while (pos >= ltIdx && (written[pos] === ' ' || written[pos] === '\t' || written[pos] === '\n' || written[pos] === '\r')) pos--;
  const nameEnd = pos + 1;
  while (pos >= ltIdx && /[a-zA-Z0-9:_-]/.test(written[pos])) pos--;
  if (pos < ltIdx || !/[\s"']/.test(written[pos])) return false;
  const attrName = written.slice(pos + 1, nameEnd).toLowerCase();
  return (
    attrName === 'href' ||
    attrName === 'src' ||
    attrName === 'action' ||
    attrName === 'formaction' ||
    attrName === 'xlink:href' ||
    attrName === 'poster'
  );
}

function sanitizeBladeAttrURLJS(raw) {
  const str = String(raw ?? '');
  const norm = str.replace(/[\u0000-\u0020\u007f]+/g, '').toLowerCase();
  if (norm.startsWith('javascript:') || norm.startsWith('vbscript:')) return '#';
  if (norm.startsWith('data:')) {
    if (
      norm.startsWith('data:image/png;base64,') ||
      norm.startsWith('data:image/jpeg;base64,') ||
      norm.startsWith('data:image/gif;base64,') ||
      norm.startsWith('data:image/webp;base64,')
    ) {
      return str;
    }
    return '#';
  }
  return str;
}

const BOOLEAN_HTML_ATTRS = new Set([
  'allowfullscreen',
  'async',
  'autofocus',
  'autoplay',
  'checked',
  'controls',
  'default',
  'defer',
  'disabled',
  'formnovalidate',
  'hidden',
  'inert',
  'ismap',
  'itemscope',
  'loop',
  'multiple',
  'muted',
  'nomodule',
  'novalidate',
  'open',
  'playsinline',
  'readonly',
  'required',
  'reversed',
  'selected',
]);

const PREFORMATTED_TAGS = new Set(['pre', 'code', 'textarea', 'script', 'style']);

export class BladeDiagnosticError extends Error {
  constructor({ code, view = 'inline', line = 1, column = 1, directive = '', message = '' }) {
    const loc = line > 0 ? `${view || 'inline'}:${line}:${column}` : (view || 'inline');
    const dirPart = directive ? ` (@${directive})` : '';
    super(`${code} [${loc}]${dirPart}: ${message}`);
    this.name = 'BladeDiagnosticError';
    this.code = code;
    this.view = view || 'inline';
    this.line = line;
    this.column = column;
    this.directive = directive || '';
    this.diagnosticMessage = message;
  }
}

export class SafeHTML {
  constructor(value) {
    this.value = String(value ?? '');
  }
  toString() {
    return this.value;
  }
  toHTML() {
    return this.value;
  }
}

const SAFE_ATTR_NAME_RE = /^[a-zA-Z_:][a-zA-Z0-9:._-]*$/;
const BLADE_HTML_ESCAPE_RE = /[&<>"']/;

function escapeHtmlStringFast(str) {
  if (!BLADE_HTML_ESCAPE_RE.test(str)) return str;
  return str
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function bladeEscapeHtml(val) {
  if (val === null || val === undefined) return '';
  const t = typeof val;
  if (t === 'string') return escapeHtmlStringFast(val);
  if (t === 'number') return String(val);
  if (t === 'bigint') return val.toString(10);
  if (t === 'boolean') return val ? 'true' : 'false';
  if (val instanceof PortableMoney) return escapeHtmlStringFast(val.format());
  if (val instanceof SafeHTML || typeof val?.toHTML === 'function') {
    return val.toHTML();
  }
  if (val instanceof AttributesBag) {
    return val.toString();
  }
  const portable = formatPortableValue(val);
  const str = portable.handled ? portable.formatted : String(val);
  return escapeHtmlStringFast(str);
}

export function bladeRawString(val) {
  if (val === null || val === undefined) return '';
  const t = typeof val;
  if (t === 'string') return val;
  if (t === 'number') return String(val);
  if (t === 'bigint') return val.toString(10);
  if (val instanceof PortableMoney) return val.format();
  if (val instanceof SafeHTML || typeof val?.toHTML === 'function') {
    return val.toHTML();
  }
  if (val instanceof AttributesBag) {
    return val.toString();
  }
  const portable = formatPortableValue(val);
  if (portable.handled) return portable.formatted;
  return String(val);
}

function canonicalizeJsonValue(val) {
  if (val === null || val === undefined || typeof val !== 'object') {
    return val;
  }
  if (Array.isArray(val)) {
    return val.map(canonicalizeJsonValue);
  }
  const proto = Object.getPrototypeOf(val);
  if (proto === Object.prototype || proto === null) {
    const sorted = Object.create(null);
    for (const k of Object.keys(val).sort()) {
      sorted[k] = canonicalizeJsonValue(val[k]);
    }
    return sorted;
  }
  return val;
}

export function bladeSafeJson(val) {
  let raw = JSON.stringify(canonicalizeJsonValue(val ?? null));
  if (raw === undefined) raw = 'null';
  return raw
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026');
}

export function bladeIsTruthy(val) {
  if (val === null || val === undefined || val === false) return false;
  if (typeof val === 'bigint') return val !== 0n;
  if (val instanceof PortableMoney) return val.amountMinor !== 0n;
  const bi = tryExtractBigInt(val);
  if (bi !== null && typeof val === 'object') return bi !== 0n;
  if (typeof val === 'number') return val !== 0 && !Number.isNaN(val);
  if (typeof val === 'string') return val !== '';
  if (Array.isArray(val)) return val.length > 0;
  if (val instanceof SafeHTML) return val.value !== '';
  if (typeof val === 'object') return Object.keys(val).length > 0;
  return Boolean(val);
}

export function bladeIsEmpty(val) {
  return !bladeIsTruthy(val);
}

export function bladeNormClass(value) {
  if (value === null || value === undefined || value === false) return [];
  if (typeof value === 'string') return value.trim().split(/\s+/).filter(Boolean);
  if (Array.isArray(value)) {
    const out = [];
    for (const item of value) out.push(...bladeNormClass(item));
    return out;
  }
  if (typeof value === 'object') {
    const keys = Object.keys(value).sort();
    const out = [];
    for (const k of keys) {
      if (bladeIsTruthy(value[k])) {
        out.push(...k.trim().split(/\s+/).filter(Boolean));
      }
    }
    return out;
  }
  return String(value).trim().split(/\s+/).filter(Boolean);
}

export function bladeMergeClass(a, b) {
  const seen = new Set();
  const out = [];
  for (const c of [...bladeNormClass(a), ...bladeNormClass(b)]) {
    if (!c || seen.has(c)) continue;
    seen.add(c);
    out.push(c);
  }
  return out.join(' ');
}

export function bladeNormStyle(value) {
  if (value === null || value === undefined || value === false) return [];
  if (typeof value === 'string') {
    return value
      .split(';')
      .map((s) => s.trim())
      .filter(Boolean);
  }
  if (Array.isArray(value)) {
    const out = [];
    for (const item of value) out.push(...bladeNormStyle(item));
    return out;
  }
  if (typeof value === 'object') {
    const keys = Object.keys(value).sort();
    const out = [];
    for (const k of keys) {
      const val = value[k];
      if (!bladeIsTruthy(val)) continue;
      const cleanK = k.trim().replace(/;$/, '');
      if (val === true || cleanK.includes(':')) {
        out.push(cleanK);
      } else {
        out.push(`${cleanK}: ${val}`);
      }
    }
    return out;
  }
  return [];
}

export function bladeMergeStyle(a, b) {
  return [...bladeNormStyle(a), ...bladeNormStyle(b)].join('; ');
}

export class AttributesBag {
  constructor(initial = {}) {
    this.keys = [];
    this.attrs = Object.create(null);
    if (initial && typeof initial === 'object') {
      const sorted = Object.keys(initial).sort();
      for (const k of sorted) {
        this.keys.push(k);
        this.attrs[k] = initial[k];
      }
    }
  }

  clone() {
    const out = new AttributesBag();
    out.keys = [...this.keys];
    for (const k of this.keys) out.attrs[k] = this.attrs[k];
    return out;
  }

  all() {
    return { ...this.attrs };
  }

  has(key) {
    return Object.prototype.hasOwnProperty.call(this.attrs, key);
  }

  get(key, defaultVal = null) {
    return this.has(key) ? this.attrs[key] : defaultVal;
  }

  forget(...keys) {
    const drop = new Set(keys.flat());
    for (const k of drop) delete this.attrs[k];
    this.keys = this.keys.filter((k) => !drop.has(k));
    return this;
  }

  only(...keys) {
    const keep = new Set(keys.flat());
    const out = new AttributesBag();
    for (const k of this.keys) {
      if (keep.has(k)) {
        out.keys.push(k);
        out.attrs[k] = this.attrs[k];
      }
    }
    return out;
  }

  except(...keys) {
    const drop = new Set(keys.flat());
    const out = new AttributesBag();
    for (const k of this.keys) {
      if (!drop.has(k)) {
        out.keys.push(k);
        out.attrs[k] = this.attrs[k];
      }
    }
    return out;
  }

  merge(defaults = {}) {
    const out = this.clone();
    if (!defaults || typeof defaults !== 'object') return out;
    const defKeys = Object.keys(defaults).sort();
    for (const k of defKeys) {
      const v = defaults[k];
      if (k === 'class') {
        const merged = bladeMergeClass(v, out.attrs.class);
        if (merged) {
          if (!out.has('class')) out.keys.push('class');
          out.attrs.class = merged;
        }
        continue;
      }
      if (k === 'style') {
        const merged = bladeMergeStyle(v, out.attrs.style);
        if (merged) {
          if (!out.has('style')) out.keys.push('style');
          out.attrs.style = merged;
        }
        continue;
      }
      if (!out.has(k)) {
        out.keys.push(k);
        out.attrs[k] = v;
      }
    }
    return out;
  }

  class(value) {
    const out = this.clone();
    const merged = bladeMergeClass(out.attrs.class, value);
    if (merged) {
      if (!out.has('class')) out.keys.push('class');
      out.attrs.class = merged;
    }
    return out;
  }

  style(value) {
    const out = this.clone();
    const merged = bladeMergeStyle(out.attrs.style, value);
    if (merged) {
      if (!out.has('style')) out.keys.push('style');
      out.attrs.style = merged;
    }
    return out;
  }

  toString() {
    const parts = [];
    for (const k of this.keys) {
      if (!SAFE_ATTR_NAME_RE.test(k)) continue;
      const v = this.attrs[k];
      if (v === null || v === undefined || v === false) continue;
      if (v === true) {
        parts.push(k);
        continue;
      }
      parts.push(`${k}="${bladeEscapeHtml(v)}"`);
    }
    return parts.join(' ');
  }

  toHTML() {
    return this.toString();
  }
}

export class SlotsBag {
  constructor(slots = {}) {
    this.slots = Object.create(null);
    if (slots && typeof slots === 'object') {
      for (const [k, v] of Object.entries(slots)) {
        this.slots[k] = String(v ?? '');
      }
    }
  }

  has(name) {
    return Boolean(this.slots[name] && this.slots[name].trim() !== '');
  }

  any() {
    return Object.keys(this.slots).some((k) => this.has(k));
  }

  get(name, defaultHtml = '') {
    if (this.has(name)) return new SafeHTML(this.slots[name]);
    return new SafeHTML(defaultHtml);
  }
}

const EMPTY_SLOTS_BAG = new SlotsBag({});

export function validateLogicalViewName(name) {
  let trimmed = String(name ?? '').trim();
  if (!trimmed) {
    throw new BladeDiagnosticError({
      code: DIAG_PATH_TRAVERSAL,
      view: String(name ?? ''),
      line: 1,
      column: 1,
      message: 'logical view name must not be empty',
    });
  }
  const nsIdx = trimmed.indexOf('::');
  if (nsIdx > 0) {
    const ns = trimmed.slice(0, nsIdx);
    const rest = trimmed.slice(nsIdx + 2);
    if (!/^[a-zA-Z0-9_-]{1,64}$/.test(ns) || !rest || rest.includes('::')) {
      throw new BladeDiagnosticError({
        code: DIAG_PATH_TRAVERSAL,
        view: String(name ?? ''),
        line: 1,
        column: 1,
        message: `invalid view namespace in identifier "${name}"`,
      });
    }
    trimmed = rest;
  }
  if (
    trimmed.includes('\0') ||
    trimmed.includes('\\') ||
    trimmed.includes(':') ||
    trimmed.startsWith('/') ||
    trimmed.startsWith('.') ||
    trimmed.includes('..') ||
    trimmed.includes('//')
  ) {
    throw new BladeDiagnosticError({
      code: DIAG_PATH_TRAVERSAL,
      view: String(name ?? ''),
      line: 1,
      column: 1,
      message: `path traversal or unsafe characters in view identifier "${name}"`,
    });
  }
}

export function normalizeLogicalViewName(name) {
  const raw = String(name ?? '').trim();
  const nsIdx = raw.indexOf('::');
  const nsPrefix = nsIdx > 0 ? raw.slice(0, nsIdx).toLowerCase() + '::' : '';
  const body = nsIdx > 0 ? raw.slice(nsIdx + 2) : raw;
  return (
    nsPrefix +
    body
      .replace(/\.blade\.html$/i, '')
      .replace(/\.blade\.tmpl$/i, '')
      .replace(/\.blade\.markdown$/i, '')
      .replace(/\.blade\.md$/i, '')
      .replace(/\.html$/i, '')
      .replace(/\.tmpl$/i, '')
      .replace(/\.markdown$/i, '')
      .replace(/\.md$/i, '')
      .replace(/\./g, '/')
  );
}

function computeLineCol(src, offset) {
  const limit = Math.max(0, Math.min(offset, src.length));
  let line = 1;
  let col = 1;
  for (let i = 0; i < limit; i++) {
    if (src[i] === '\n') {
      line++;
      col = 1;
    } else {
      col++;
    }
  }
  return { line, column: col };
}

function findClosingDelimiterOutsideQuotes(s, start, delim) {
  let quote = '';
  let esc = false;
  const max = s.length - delim.length;
  for (let i = start; i <= max; i++) {
    const ch = s[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (s.startsWith(delim, i)) return i;
  }
  return -1;
}

function readBalancedParensChecked(input, pos) {
  let depth = 0;
  let quote = '';
  let esc = false;
  for (let i = pos; i < input.length; i++) {
    const ch = input[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') depth++;
    else if (ch === ')') {
      depth--;
      if (depth === 0) {
        return { inner: input.slice(pos + 1, i), endPos: i + 1 };
      }
    }
  }
  return { inner: '', endPos: -1 };
}

const INVALID_TRAILING_OP_RE = /([+\-*/%]\s*[*/%]|\*\*|&&\s*$|^\s*&&|\|\|\s*$|^\s*\|\||===\s*$|!==\s*$|==\s*$|!=\s*$|\?\?\s*$|^\s*[*/%]|[*/%]\s*$)/;

function validateBladeExpressionSyntax(logicalView, expr, fullSrc, exprOffset) {
  const trimmed = String(expr ?? '').trim();
  if (!trimmed) {
    const { line, column } = computeLineCol(fullSrc, exprOffset);
    throw new BladeDiagnosticError({
      code: DIAG_MALFORMED_EXPRESSION,
      view: logicalView,
      line,
      column,
      message: 'empty Blade expression',
    });
  }
  let quote = '';
  let esc = false;
  let pDepth = 0;
  let bDepth = 0;
  let cDepth = 0;
  for (let i = 0; i < trimmed.length; i++) {
    const ch = trimmed[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') quote = ch;
    else if (ch === '(') pDepth++;
    else if (ch === ')') pDepth--;
    else if (ch === '[') bDepth++;
    else if (ch === ']') bDepth--;
    else if (ch === '{') cDepth++;
    else if (ch === '}') cDepth--;
    if (pDepth < 0 || bDepth < 0 || cDepth < 0) {
      const { line, column } = computeLineCol(fullSrc, exprOffset + i);
      throw new BladeDiagnosticError({
        code: DIAG_MALFORMED_EXPRESSION,
        view: logicalView,
        line,
        column,
        message: `unbalanced delimiter in expression "${trimmed}"`,
      });
    }
  }
  if (quote || pDepth !== 0 || bDepth !== 0 || cDepth !== 0) {
    const { line, column } = computeLineCol(fullSrc, exprOffset);
    throw new BladeDiagnosticError({
      code: DIAG_MALFORMED_EXPRESSION,
      view: logicalView,
      line,
      column,
      message: `unclosed quote or bracket in expression "${trimmed}"`,
    });
  }
  if (INVALID_TRAILING_OP_RE.test(trimmed)) {
    const { line, column } = computeLineCol(fullSrc, exprOffset);
    throw new BladeDiagnosticError({
      code: DIAG_MALFORMED_EXPRESSION,
      view: logicalView,
      line,
      column,
      message: `malformed operator in expression "${trimmed}"`,
    });
  }
}

export function splitTopLevelCSV(s) {
  const str = String(s ?? '').trim();
  if (!str) return [];
  const out = [];
  let start = 0;
  let pDepth = 0;
  let bDepth = 0;
  let cDepth = 0;
  let quote = '';
  let esc = false;
  for (let i = 0; i < str.length; i++) {
    const ch = str[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') pDepth++;
    else if (ch === ')') pDepth--;
    else if (ch === '[') bDepth++;
    else if (ch === ']') bDepth--;
    else if (ch === '{') cDepth++;
    else if (ch === '}') cDepth--;
    else if (ch === ',' && pDepth === 0 && bDepth === 0 && cDepth === 0) {
      const part = str.slice(start, i).trim();
      if (part) out.push(part);
      start = i + 1;
    }
  }
  const tail = str.slice(start).trim();
  if (tail) out.push(tail);
  return out;
}

const VALIDATION_CLOSING_MAP = {
  endif: 'if',
  endunless: 'unless',
  endisset: 'isset',
  endempty: 'empty',
  endswitch: 'switch',
  endforeach: 'foreach',
  endforelse: 'forelse',
  endfor: 'for',
  endwhile: 'while',
  endsection: 'section',
  show: 'section',
  endhasSection: 'hasSection',
  endsectionMissing: 'sectionMissing',
  endauth: 'auth',
  endguest: 'guest',
  enderror: 'error',
  endpush: 'push',
  endPushOnce: 'pushOnce',
  endpushonce: 'pushOnce',
  endprepend: 'prepend',
  endonce: 'once',
  endverbatim: 'verbatim',
  endphp: 'php',
  enddocscode: 'docscode',
  endmarkdown: 'markdown',
  endisland: 'island',
  endfragment: 'fragment',
  endpersist: 'persist',
  endmacro: 'macro',
  endcomponent: 'component',
  endslot: 'slot',
  endhasslot: 'hasslot',
  endunlessslot: 'unlessslot',
  endhasanyslot: 'hasanyslot',
};

const VALIDATION_OPENING_SET = new Set([
  'if',
  'unless',
  'isset',
  'switch',
  'foreach',
  'forelse',
  'for',
  'while',
  'hasSection',
  'sectionMissing',
  'auth',
  'guest',
  'error',
  'push',
  'pushOnce',
  'prepend',
  'once',
  'verbatim',
  'docscode',
  'fragment',
  'persist',
  'macro',
  'component',
  'slot',
  'hasslot',
  'slotexists',
  'unlessslot',
  'hasanyslot',
]);

function isAsciiIdentCharCode(c) {
  return (c >= 97 && c <= 122) || (c >= 65 && c <= 90) || (c >= 48 && c <= 57) || c === 95;
}

export function validateBladeTemplate(logicalView, src, target = 'browser') {
  const viewId = String(logicalView || 'inline').trim() || 'inline';
  const input = maskMarkdownRegionsPreservingLines(stripThemeStyleBlocks(String(src ?? '')));
  const isBrowserTarget = String(target).toLowerCase() === 'browser';

  let i = 0;
  const n = input.length;
  while (i < n) {
    const ch = input.charCodeAt(i);
    if (ch !== 64 && ch !== 123) {
      i++;
      continue;
    }
    if (ch === 64) {
      if (input.startsWith('@verbatim', i)) {
        const endIdx = input.indexOf('@endverbatim', i + 9);
        if (endIdx === -1) {
          const { line, column } = computeLineCol(input, i);
          throw new BladeDiagnosticError({
            code: DIAG_UNCLOSED_DIRECTIVE,
            view: viewId,
            line,
            column,
            directive: 'verbatim',
            message: 'unclosed @verbatim block (missing @endverbatim)',
          });
        }
        i = endIdx + 12;
        continue;
      }
      if (input.startsWith('@docscode', i)) {
        const endIdx = input.indexOf('@enddocscode', i + 9);
        if (endIdx === -1) {
          const { line, column } = computeLineCol(input, i);
          throw new BladeDiagnosticError({
            code: DIAG_UNCLOSED_DIRECTIVE,
            view: viewId,
            line,
            column,
            directive: 'docscode',
            message: 'unclosed @docscode block (missing @enddocscode)',
          });
        }
        i = endIdx + 12;
        continue;
      }
      if (input.startsWith('@{{', i)) {
        i += 3;
        continue;
      }
      if (input.charCodeAt(i + 1) === 64) {
        i += 2;
        continue;
      }
      i++;
      continue;
    }
    // ch === 123 ('{')
    if (input.startsWith('{{--', i)) {
      const endIdx = input.indexOf('--}}', i + 4);
      if (endIdx === -1) {
        const { line, column } = computeLineCol(input, i);
        throw new BladeDiagnosticError({
          code: DIAG_UNCLOSED_EXPRESSION,
          view: viewId,
          line,
          column,
          message: "unclosed Blade comment '{{--' (missing '--}}')",
        });
      }
      i = endIdx + 4;
      continue;
    }
    if (input.startsWith('{!!', i)) {
      const endIdx = findClosingDelimiterOutsideQuotes(input, i + 3, '!!}');
      if (endIdx === -1) {
        const { line, column } = computeLineCol(input, i);
        throw new BladeDiagnosticError({
          code: DIAG_UNCLOSED_EXPRESSION,
          view: viewId,
          line,
          column,
          message: "unclosed raw interpolation '{!!' (missing '!!}')",
        });
      }
      const expr = input.slice(i + 3, endIdx).trim();
      validateBladeExpressionSyntax(viewId, expr, input, i + 3);
      i = endIdx + 3;
      continue;
    }
    if (input.charCodeAt(i + 1) === 123) {
      const endIdx = findClosingDelimiterOutsideQuotes(input, i + 2, '}}');
      if (endIdx === -1) {
        const { line, column } = computeLineCol(input, i);
        throw new BladeDiagnosticError({
          code: DIAG_UNCLOSED_EXPRESSION,
          view: viewId,
          line,
          column,
          message: "unclosed interpolation '{{' (missing '}}')",
        });
      }
      const expr = input.slice(i + 2, endIdx).trim();
      validateBladeExpressionSyntax(viewId, expr, input, i + 2);
      i = endIdx + 2;
      continue;
    }
    i++;
  }

  const stack = [];
  let cursor = 0;
  while (cursor < n) {
    const c0 = input.charCodeAt(cursor);
    if (c0 !== 64 && c0 !== 123) {
      cursor++;
      continue;
    }
    if (c0 === 123) {
      if (input.startsWith('{{--', cursor)) {
        const end = input.indexOf('--}}', cursor + 4);
        if (end === -1) break;
        cursor = end + 4;
        continue;
      }
      cursor++;
      continue;
    }
    // c0 === 64 ('@')
    if (input.startsWith('@verbatim', cursor)) {
      const end = input.indexOf('@endverbatim', cursor + 9);
      if (end === -1) break;
      cursor = end + 12;
      continue;
    }
    if (input.startsWith('@docscode', cursor)) {
      const end = input.indexOf('@enddocscode', cursor + 9);
      if (end === -1) break;
      cursor = end + 12;
      continue;
    }
    if (input.charCodeAt(cursor + 1) === 64 || input.startsWith('@{{', cursor)) {
      cursor += 2;
      continue;
    }
    if (cursor > 0) {
      const prev = input.charCodeAt(cursor - 1);
      if (isAsciiIdentCharCode(prev) || prev === 46 || prev === 45) {
        let domIdx = cursor + 1;
        while (domIdx < n && isAsciiIdentCharCode(input.charCodeAt(domIdx))) domIdx++;
        if (
          domIdx > cursor + 1 &&
          domIdx + 1 < n &&
          input.charCodeAt(domIdx) === 46 &&
          isAsciiIdentCharCode(input.charCodeAt(domIdx + 1)) &&
          !input.startsWith('.fallback', domIdx)
        ) {
          cursor++;
          continue;
        }
      }
    }
    const dirOffset = cursor;
    cursor++;
    const nameStart = cursor;
    while (cursor < n && isAsciiIdentCharCode(input.charCodeAt(cursor))) cursor++;
    const name = input.slice(nameStart, cursor);
    if (!name) continue;
    if (
      cursor < n &&
      (input[cursor] === '=' || (input[cursor] === '.' && !input.startsWith('.fallback', cursor)))
    ) {
      continue;
    }
    if (CSS_AT_RULES.has(name.toLowerCase())) continue;

    let ws = cursor;
    while (ws < n && (input[ws] === ' ' || input[ws] === '\t')) ws++;
    let hasArgs = false;
    let args = '';
    if (ws < n && input[ws] === '(') {
      const { inner, endPos } = readBalancedParensChecked(input, ws);
      if (endPos === -1) {
        const { line, column } = computeLineCol(input, dirOffset);
        throw new BladeDiagnosticError({
          code: DIAG_MALFORMED_EXPRESSION,
          view: viewId,
          line,
          column,
          directive: name,
          message: `unclosed '(' in @${name} directive arguments`,
        });
      }
      args = inner.trim();
      hasArgs = true;
      cursor = endPos;
    }

    if (isBrowserTarget && SERVER_ONLY_DIRECTIVES.has(name)) {
      const { line, column } = computeLineCol(input, dirOffset);
      throw new BladeDiagnosticError({
        code: DIAG_SERVER_ONLY_DIRECTIVE,
        view: viewId,
        line,
        column,
        directive: name,
        message: `directive @${name} is server-owned and cannot be evaluated in browser target`,
      });
    }

    if (hasArgs && args && name !== 'macro' && name !== 'foreach' && name !== 'forelse' && name !== 'for') {
      validateBladeExpressionSyntax(viewId, args, input, ws + 1);
    }

    if (name === 'php' && !hasArgs) {
      const end = input.indexOf('@endphp', cursor);
      if (end === -1) {
        const { line, column } = computeLineCol(input, dirOffset);
        throw new BladeDiagnosticError({
          code: DIAG_UNCLOSED_DIRECTIVE,
          view: viewId,
          line,
          column,
          directive: 'php',
          message: 'unclosed @php block (missing @endphp)',
        });
      }
      cursor = end + 7;
      continue;
    }

    if (name === 'island') {
      if (input.startsWith('.fallback', cursor)) {
        let fbWs = cursor + 9;
        while (fbWs < n && (input[fbWs] === ' ' || input[fbWs] === '\t')) fbWs++;
        if (fbWs < n && input[fbWs] === '(') {
          const { endPos } = readBalancedParensChecked(input, fbWs);
          if (endPos !== -1) cursor = endPos;
        }
        continue;
      }
      stack.push({ name: 'island', offset: dirOffset });
      continue;
    }

    if (name === 'section') {
      const parts = splitTopLevelCSV(args);
      if (parts.length < 2) {
        stack.push({ name: 'section', offset: dirOffset });
      }
      continue;
    }

    if (name === 'empty') {
      if (!hasArgs && stack.length > 0 && stack[stack.length - 1].name === 'forelse') {
        continue;
      }
      if (hasArgs) {
        stack.push({ name: 'empty', offset: dirOffset });
      }
      continue;
    }

    if (name === 'markdown') {
      const endMd = findMarkdownEndDirective(input, cursor);
      const nextMd = input.indexOf('@markdown', cursor);
      if (!hasArgs || (endMd !== -1 && (nextMd === -1 || endMd < nextMd))) {
        stack.push({ name: 'markdown', offset: dirOffset });
      }
      continue;
    }

    if (VALIDATION_OPENING_SET.has(name)) {
      stack.push({ name: name === 'slotexists' ? 'hasslot' : name, offset: dirOffset });
      continue;
    }

    if (Object.prototype.hasOwnProperty.call(VALIDATION_CLOSING_MAP, name)) {
      const expectedOpen = VALIDATION_CLOSING_MAP[name];
      if (stack.length === 0) {
        const { line, column } = computeLineCol(input, dirOffset);
        throw new BladeDiagnosticError({
          code: DIAG_UNEXPECTED_CLOSING_DIRECTIVE,
          view: viewId,
          line,
          column,
          directive: name,
          message: `unexpected closing directive @${name} with no matching opening @${expectedOpen}`,
        });
      }
      const top = stack[stack.length - 1];
      const topNorm = top.name.toLowerCase();
      const expNorm = expectedOpen.toLowerCase();
      const isHasSectionEndif =
        expNorm === 'if' && (topNorm === 'hassection' || topNorm === 'sectionmissing');
      if (topNorm !== expNorm && !isHasSectionEndif) {
        const { line, column } = computeLineCol(input, dirOffset);
        const topLoc = computeLineCol(input, top.offset);
        throw new BladeDiagnosticError({
          code: DIAG_UNEXPECTED_CLOSING_DIRECTIVE,
          view: viewId,
          line,
          column,
          directive: name,
          message: `closing directive @${name} does not match open @${top.name} at line ${topLoc.line}:${topLoc.column}`,
        });
      }
      stack.pop();
    }
  }

  if (stack.length > 0) {
    const unclosed = stack[stack.length - 1];
    const { line, column } = computeLineCol(input, unclosed.offset);
    throw new BladeDiagnosticError({
      code: DIAG_UNCLOSED_DIRECTIVE,
      view: viewId,
      line,
      column,
      directive: unclosed.name,
      message: `unclosed block directive @${unclosed.name}`,
    });
  }
}

export function tokenizeBlade(inputStr, viewName = 'inline') {
  const input = String(inputStr ?? '');
  const tokens = [];
  let cursor = 0;

  const isEmailOrWordAt = () => {
    if (cursor === 0) return false;
    const prev = input[cursor - 1];
    if (!/[A-Za-z0-9_.-]/.test(prev)) return false;
    let i = cursor + 1;
    while (i < input.length && /[A-Za-z0-9_]/.test(input[i])) i++;
    if (i > cursor + 1 && i + 1 < input.length && input[i] === '.' && /[A-Za-z0-9_]/.test(input[i + 1])) {
      return true;
    }
    return false;
  };

  const readDirective = () => {
    if (cursor >= input.length || input[cursor] !== '@') return null;
    const start = cursor;
    cursor++;
    const nameStart = cursor;
    while (cursor < input.length && /[A-Za-z0-9_]/.test(input[cursor])) cursor++;
    const name = input.slice(nameStart, cursor);
    if (!name) {
      cursor = start;
      return null;
    }
    if (
      cursor < input.length &&
      (input[cursor] === '=' || (input[cursor] === '.' && !input.startsWith('.fallback', cursor)))
    ) {
      cursor = start;
      return null;
    }
    if (CSS_AT_RULES.has(name.toLowerCase())) {
      cursor = start;
      return null;
    }
    let ws = cursor;
    while (ws < input.length && (input[ws] === ' ' || input[ws] === '\t')) ws++;
    let args = '';
    let hasArgs = false;
    if (ws < input.length && input[ws] === '(') {
      const { inner, endPos } = readBalancedParensChecked(input, ws);
      if (endPos !== -1) {
        args = inner.trim();
        hasArgs = true;
        cursor = endPos;
      }
    }
    return { name, args, hasArgs };
  };

  const readRawUntilEndDirective = (endName) => {
    const endTag = '@' + endName;
    const start = cursor;
    const idx = input.indexOf(endTag, start);
    if (idx === -1) {
      if (start < input.length) tokens.push({ type: 'text', value: input.slice(start) });
      cursor = input.length;
      return;
    }
    if (idx > start) {
      tokens.push({ type: 'text', value: input.slice(start, idx) });
    }
    cursor = idx;
    const dir = readDirective();
    if (dir) {
      tokens.push({ type: 'directive', ...dir });
    }
  };

  const parseComponentProps = (attrStr) => {
    const props = [];
    const s = String(attrStr ?? '').trim();
    let i = 0;
    while (i < s.length) {
      while (i < s.length && /\s/.test(s[i])) i++;
      if (i >= s.length) break;
      const nameStart = i;
      while (i < s.length && !/[\s=]/.test(s[i])) i++;
      const rawName = s.slice(nameStart, i);
      if (!rawName) break;
      let dynamic = false;
      let cleanName = rawName;
      if (cleanName.startsWith(':')) {
        dynamic = true;
        cleanName = cleanName.slice(1);
      } else if (cleanName.startsWith('x-bind:')) {
        dynamic = true;
        cleanName = cleanName.slice('x-bind:'.length);
      }
      while (i < s.length && /\s/.test(s[i])) i++;
      if (i >= s.length || s[i] !== '=') {
        props.push({ name: cleanName, value: 'true', dynamic: true });
        continue;
      }
      i++; // '='
      while (i < s.length && /\s/.test(s[i])) i++;
      if (i < s.length && (s[i] === '"' || s[i] === "'")) {
        const q = s[i++];
        const valStart = i;
        while (i < s.length && s[i] !== q) {
          if (s[i] === '\\' && i + 1 < s.length) {
            i += 2;
            continue;
          }
          i++;
        }
        const val = s.slice(valStart, i);
        if (i < s.length && s[i] === q) i++;
        if (!dynamic && val.startsWith('{{') && val.endsWith('}}')) {
          props.push({ name: cleanName, value: val.slice(2, -2).trim(), dynamic: true });
        } else {
          props.push({ name: cleanName, value: val, dynamic });
        }
      } else {
        const valStart = i;
        while (i < s.length && !/\s/.test(s[i])) i++;
        props.push({ name: cleanName, value: s.slice(valStart, i), dynamic });
      }
    }
    return props;
  };

  while (cursor < input.length) {
    if (input.startsWith('{{--', cursor)) {
      const end = input.indexOf('--}}', cursor + 4);
      if (end === -1) {
        cursor = input.length;
        break;
      }
      cursor = end + 4;
      continue;
    }
    if (input.startsWith('@@', cursor)) {
      tokens.push({ type: 'text', value: '@' });
      cursor += 2;
      continue;
    }
    if (input.startsWith('@{{', cursor)) {
      tokens.push({ type: 'text', value: '{{' });
      cursor += 3;
      continue;
    }
    if (input.startsWith('{!!', cursor)) {
      const end = findClosingDelimiterOutsideQuotes(input, cursor + 3, '!!}');
      if (end === -1) {
        tokens.push({ type: 'text', value: input.slice(cursor) });
        cursor = input.length;
        continue;
      }
      tokens.push({ type: 'raw_interp', value: input.slice(cursor + 3, end).trim() });
      cursor = end + 3;
      continue;
    }
    if (input.startsWith('{{', cursor)) {
      const end = findClosingDelimiterOutsideQuotes(input, cursor + 2, '}}');
      if (end === -1) {
        tokens.push({ type: 'text', value: input.slice(cursor) });
        cursor = input.length;
        continue;
      }
      tokens.push({ type: 'interp', value: input.slice(cursor + 2, end).trim() });
      cursor = end + 2;
      continue;
    }
    if (input.startsWith('<x-', cursor) || input.startsWith('<x:', cursor)) {
      const end = findTagClosingBracket(input, cursor + 3);
      if (end === -1) {
        tokens.push({ type: 'text', value: input.slice(cursor) });
        cursor = input.length;
        continue;
      }
      let rawTag = input.slice(cursor + 3, end).trim();
      let selfClose = false;
      if (rawTag.endsWith('/')) {
        selfClose = true;
        rawTag = rawTag.slice(0, -1).trim();
      }
      let wsIdx = -1;
      for (let i = 0; i < rawTag.length; i++) {
        if (/\s/.test(rawTag[i])) {
          wsIdx = i;
          break;
        }
      }
      const tagName = wsIdx === -1 ? rawTag : rawTag.slice(0, wsIdx);
      const attrStr = wsIdx === -1 ? '' : rawTag.slice(wsIdx + 1).trim();
      tokens.push({
        type: selfClose ? 'component_self' : 'component_open',
        name: tagName,
        props: parseComponentProps(attrStr),
      });
      cursor = end + 1;
      if (!selfClose && tagName.replace(/^x[-:]/, '') === 'markdown') {
        let closeIdx = input.indexOf('</x-markdown>', cursor);
        let closeLen = '</x-markdown>'.length;
        if (closeIdx === -1) {
          closeIdx = input.indexOf('</x:markdown>', cursor);
          closeLen = '</x:markdown>'.length;
        }
        if (closeIdx !== -1) {
          if (closeIdx > cursor) {
            tokens.push({ type: 'text', value: input.slice(cursor, closeIdx) });
          }
          tokens.push({ type: 'component_close', name: tagName });
          cursor = closeIdx + closeLen;
        }
      }
      continue;
    }
    if (input.startsWith('</x-', cursor) || input.startsWith('</x:', cursor)) {
      const end = input.indexOf('>', cursor + 4);
      if (end === -1) {
        tokens.push({ type: 'text', value: input.slice(cursor) });
        cursor = input.length;
        continue;
      }
      tokens.push({
        type: 'component_close',
        name: input.slice(cursor + 4, end).trim(),
      });
      cursor = end + 1;
      continue;
    }
    if (input[cursor] === '@') {
      if (isEmailOrWordAt()) {
        tokens.push({ type: 'text', value: '@' });
        cursor++;
        continue;
      }
      const dir = readDirective();
      if (!dir) {
        tokens.push({ type: 'text', value: '@' });
        cursor++;
        continue;
      }
      tokens.push({ type: 'directive', ...dir });
      if (dir.name === 'verbatim') {
        readRawUntilEndDirective('endverbatim');
        continue;
      }
      if (dir.name === 'docscode') {
        readRawUntilEndDirective('enddocscode');
        continue;
      }
      if (dir.name === 'markdown') {
        const endMd = findMarkdownEndDirective(input, cursor);
        const nextMd = input.indexOf('@markdown', cursor);
        if (!dir.hasArgs || (endMd !== -1 && (nextMd === -1 || endMd < nextMd))) {
          if (endMd === -1) {
            if (cursor < input.length) tokens.push({ type: 'text', value: input.slice(cursor) });
            cursor = input.length;
          } else {
            if (endMd > cursor) {
              tokens.push({ type: 'text', value: input.slice(cursor, endMd) });
            }
            cursor = endMd;
            const closeDir = readDirective();
            if (closeDir) tokens.push({ type: 'directive', ...closeDir });
          }
          continue;
        }
      }
      if (dir.name === 'php' && !dir.hasArgs) {
        readRawUntilEndDirective('endphp');
        continue;
      }
      if (dir.name === 'island' && input.startsWith('.fallback', cursor)) {
        let fbWs = cursor + '.fallback'.length;
        while (fbWs < input.length && (input[fbWs] === ' ' || input[fbWs] === '\t')) fbWs++;
        if (fbWs < input.length && input[fbWs] === '(') {
          const { inner, endPos } = readBalancedParensChecked(input, fbWs);
          if (endPos !== -1) {
            tokens.push({ type: 'directive', name: 'islandfallback', args: inner.trim(), hasArgs: true });
            tokens.push({ type: 'directive', name: 'endisland', args: '', hasArgs: false });
            cursor = endPos;
          }
        }
      }
      continue;
    }

    const start = cursor;
    while (cursor < input.length) {
      const c = input.charCodeAt(cursor);
      if (c === 64) break; // '@'
      if (c === 123) {
        const c1 = input.charCodeAt(cursor + 1);
        if (c1 === 123 || (c1 === 33 && input.charCodeAt(cursor + 2) === 33)) break;
      } else if (c === 60) {
        const c1 = input.charCodeAt(cursor + 1);
        if (c1 === 120) {
          const c2 = input.charCodeAt(cursor + 2);
          if (c2 === 45 || c2 === 58) break;
        } else if (c1 === 47 && input.charCodeAt(cursor + 2) === 120) {
          const c3 = input.charCodeAt(cursor + 3);
          if (c3 === 45 || c3 === 58) break;
        }
      }
      cursor++;
    }
    if (cursor > start) {
      tokens.push({ type: 'text', value: input.slice(start, cursor) });
    }
  }

  return tokens;
}

const BLOCK_CLOSERS = {
  if: ['endif'],
  unless: ['endunless'],
  isset: ['endisset'],
  empty: ['endempty'],
  switch: ['endswitch'],
  foreach: ['endforeach'],
  forelse: ['endforelse'],
  for: ['endfor'],
  while: ['endwhile'],
  section: ['endsection', 'show'],
  hasSection: ['endhasSection', 'endif'],
  sectionMissing: ['endsectionMissing', 'endif'],
  auth: ['endauth'],
  guest: ['endguest'],
  error: ['enderror'],
  push: ['endpush'],
  pushOnce: ['endPushOnce', 'endpushonce'],
  prepend: ['endprepend'],
  once: ['endonce'],
  verbatim: ['endverbatim'],
  php: ['endphp'],
  docscode: ['enddocscode'],
  markdown: ['endmarkdown'],
  island: ['endisland'],
  fragment: ['endfragment'],
  persist: ['endpersist'],
  macro: ['endmacro'],
  component: ['endcomponent'],
  slot: ['endslot'],
  hasslot: ['endhasslot'],
  slotexists: ['endhasslot'],
  unlessslot: ['endunlessslot'],
  hasanyslot: ['endhasanyslot'],
};

function hasUpperAscii(s) {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c >= 65 && c <= 90) return true;
  }
  return false;
}

function stripLeadingDollar(s) {
  if (typeof s !== 'string') s = String(s ?? '');
  const t = s.trim();
  return t.charCodeAt(0) === 36 ? t.slice(1) : t;
}

function isIdentByteForeach(code) {
  return (
    code === 36 ||
    code === 95 ||
    (code >= 48 && code <= 57) ||
    (code >= 65 && code <= 90) ||
    (code >= 97 && code <= 122)
  );
}

function findTopLevelForeachAs(raw) {
  const n = raw.length;
  let quote = '';
  let p = 0;
  let b = 0;
  let c = 0;
  for (let i = 0; i < n; i++) {
    const ch = raw[i];
    if (quote) {
      if (ch === '\\' && i + 1 < n) {
        i++;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') p++;
    else if (ch === ')' && p > 0) p--;
    else if (ch === '[') b++;
    else if (ch === ']' && b > 0) b--;
    else if (ch === '{') c++;
    else if (ch === '}' && c > 0) c--;
    else if (p === 0 && b === 0 && c === 0 && i + 2 <= n) {
      const c0 = raw.charCodeAt(i) | 32;
      const c1 = raw.charCodeAt(i + 1) | 32;
      if (c0 === 97 && c1 === 115) {
        const prevOk = i > 0 && !isIdentByteForeach(raw.charCodeAt(i - 1)) && raw.charCodeAt(i - 1) !== 46;
        const nextOk = i + 2 < n && !isIdentByteForeach(raw.charCodeAt(i + 2));
        if (prevOk && nextOk) {
          return i;
        }
      }
    }
  }
  return -1;
}

function parseForeachSpec(rawArgs) {
  const raw = String(rawArgs ?? '').trim();
  const asIdx = findTopLevelForeachAs(raw);
  if (asIdx === -1) return null;
  const listRaw = raw.slice(0, asIdx).trim();
  const rhs = raw.slice(asIdx + 2).trim();
  let keyVar = '';
  let valVar = rhs;
  const arrowIdx = findTopLevelToken(rhs, '=>');
  if (arrowIdx !== -1) {
    keyVar = stripLeadingDollar(rhs.slice(0, arrowIdx));
    valVar = stripLeadingDollar(rhs.slice(arrowIdx + 2));
  } else {
    valVar = stripLeadingDollar(valVar);
  }
  return {
    listExpr: compileBladeExpr(listRaw),
    keyVar,
    valVar,
  };
}

export function parseBladeTokens(tokens) {
  const root = { type: 'root', children: [] };
  const stack = [{ node: root, mode: 'children', closers: null }];
  const currentFrame = () => stack[stack.length - 1];
  const appendToCurrent = (child) => {
    const f = currentFrame();
    if (!f) return;
    if (f.mode === 'empty') {
      f.node.emptyChildren = f.node.emptyChildren || [];
      f.node.emptyChildren.push(child);
    } else if (f.mode === 'branch' && f.branch) {
      f.branch.children.push(child);
    } else {
      f.node.children = f.node.children || [];
      f.node.children.push(child);
    }
  };

  const compileProps = (props) => {
    if (!props || props.length === 0) return props;
    for (let i = 0; i < props.length; i++) {
      const p = props[i];
      if (p.dynamic && !p._expr) {
        p._expr = compileBladeExpr(p.value);
      }
    }
    return props;
  };

  for (let tokIdx = 0; tokIdx < tokens.length; tokIdx++) {
    const tok = tokens[tokIdx];
    if (tok.type === 'text') {
      appendToCurrent({ type: 'text', value: tok.value });
      continue;
    }
    if (tok.type === 'interp' || tok.type === 'raw_interp') {
      appendToCurrent({ type: tok.type, value: tok.value, _expr: compileBladeExpr(tok.value) });
      continue;
    }
    if (tok.type === 'component_self') {
      const cleanComp = String(tok.name ?? '').trim().replace(/^x[-:]/, '');
      appendToCurrent({
        type: 'component',
        name: tok.name,
        _cleanComp: cleanComp,
        props: compileProps(tok.props),
        children: [],
      });
      continue;
    }
    if (tok.type === 'component_open') {
      const cleanComp = String(tok.name ?? '').trim().replace(/^x[-:]/, '');
      const compNode = {
        type: 'component',
        name: tok.name,
        _cleanComp: cleanComp,
        props: compileProps(tok.props),
        children: [],
      };
      appendToCurrent(compNode);
      stack.push({ node: compNode, mode: 'children', closers: ['</x-' + tok.name] });
      continue;
    }
    if (tok.type === 'component_close') {
      if (stack.length > 1) {
        const top = currentFrame();
        if (top.node.type === 'component') {
          if (
            top.node.name === tok.name ||
            (tok.name === 'slot' && (top.node.name === 'slot' || top.node.name.startsWith('slot:')))
          ) {
            stack.pop();
          }
        }
      }
      continue;
    }
    if (tok.type === 'directive') {
      const { name, args, hasArgs } = tok;

      // Closing directive check
      let closed = false;
      for (let sIdx = stack.length - 1; sIdx >= 1; sIdx--) {
        const f = stack[sIdx];
        if (f.closers && f.closers.some((c) => c.toLowerCase() === name.toLowerCase())) {
          if (name === 'show' && f.node.name === 'section') {
            f.node.showSection = true;
          }
          stack.length = sIdx;
          closed = true;
          break;
        }
      }
      if (closed) continue;

      if (name === 'elseif') {
        const top = currentFrame();
        if (top && top.node.name === 'if') {
          const br = { type: 'elseif', args, _expr: compileBladeExpr(args), children: [] };
          top.node.branches = top.node.branches || [];
          top.node.branches.push(br);
          top.mode = 'branch';
          top.branch = br;
          continue;
        }
      }

      if (name === 'else') {
        const top = currentFrame();
        if (
          top &&
          ['if', 'unless', 'isset', 'empty', 'error', 'auth', 'guest', 'hasSection', 'sectionMissing'].includes(
            top.node.name
          )
        ) {
          if (top.node.name === 'if') {
            const br = { type: 'else', children: [] };
            top.node.branches = top.node.branches || [];
            top.node.branches.push(br);
            top.mode = 'branch';
            top.branch = br;
          } else {
            top.mode = 'empty';
          }
          continue;
        }
      }

      if (name === 'empty' && !hasArgs) {
        const top = currentFrame();
        if (top && top.node.name === 'forelse') {
          top.mode = 'empty';
          continue;
        }
      }

      if (name === 'case' || name === 'default') {
        const top = currentFrame();
        if (top && top.node.name === 'switch') {
          const br = { type: name, args, _expr: name === 'case' ? compileBladeExpr(args) : null, children: [] };
          top.node.branches = top.node.branches || [];
          top.node.branches.push(br);
          top.mode = 'branch';
          top.branch = br;
          continue;
        }
      }

      if (name === 'section') {
        const parts = splitTopLevelCSV(args);
        if (parts.length >= 2) {
          appendToCurrent({ type: 'directive', name: 'section_inline', args, hasArgs: true });
          continue;
        }
      }

      if (name === 'php' && hasArgs) {
        appendToCurrent({ type: 'directive', name: 'php', args, hasArgs: true });
        continue;
      }

      if (name === 'markdown' && hasArgs && args.trim() !== '') {
        let hasUpcomingEnd = false;
        for (let k = tokIdx + 1; k < tokens.length; k++) {
          if (tokens[k].type === 'directive') {
            if (tokens[k].name === 'endmarkdown') {
              hasUpcomingEnd = true;
              break;
            }
            if (tokens[k].name === 'markdown') break;
          }
        }
        if (!hasUpcomingEnd) {
          appendToCurrent({ type: 'directive', name: 'markdown_inline', args, hasArgs: true });
          continue;
        }
      }

      if (Object.prototype.hasOwnProperty.call(BLOCK_CLOSERS, name)) {
        const dirNode = {
          type: 'directive',
          name,
          args,
          hasArgs,
          children: [],
          branches: [],
          emptyChildren: [],
          _expr:
            name === 'if' || name === 'unless' || name === 'isset' || name === 'empty' || name === 'switch' || name === 'while'
              ? compileBladeExpr(args)
              : null,
          _foreach: name === 'foreach' || name === 'forelse' ? parseForeachSpec(args) : null,
        };
        appendToCurrent(dirNode);
        stack.push({ node: dirNode, mode: 'children', closers: BLOCK_CLOSERS[name] });
        continue;
      }

      appendToCurrent({ type: 'directive', name, args, hasArgs });
    }
  }

  return root;
}

const SCOPE_MISS_RESULT = Object.freeze({ value: null, found: false });

class BladeScope {
  constructor(parent = null, data = null) {
    this.parent = parent;
    this.vars = Object.create(null);
    this._hasUpper = false;
    if (data !== null && data !== undefined) {
      this.vars.__root__ = data;
      if (typeof data === 'object' && !Array.isArray(data)) {
        for (const k in data) {
          if (!Object.prototype.hasOwnProperty.call(data, k)) continue;
          const v = data[k];
          this.vars[k] = v;
          if (k.charCodeAt(0) === 36) {
            const stripped = k.slice(1);
            this.vars[stripped] = v;
            if (!this._hasUpper && hasUpperAscii(stripped)) this._hasUpper = true;
          } else if (!this._hasUpper && hasUpperAscii(k)) {
            this._hasUpper = true;
          }
        }
      }
    }
  }

  get(key) {
    return this.getClean(stripLeadingDollar(key));
  }

  getClean(clean) {
    if (!clean) return SCOPE_MISS_RESULT;
    const keyHasUpper = hasUpperAscii(clean);
    let lowerClean = '';
    for (let s = this; s !== null; s = s.parent) {
      const v = s.vars[clean];
      if (v !== undefined) {
        return { value: v, found: true };
      }
      if (s._hasUpper || keyHasUpper) {
        if (!lowerClean) lowerClean = clean.toLowerCase();
        for (const k in s.vars) {
          if (k !== '__root__' && k.toLowerCase() === lowerClean) {
            const sv = s.vars[k];
            if (sv !== undefined) return { value: sv, found: true };
          }
        }
      }
      const rootObj = s.vars.__root__;
      if (rootObj && typeof rootObj === 'object' && rootObj.Data) {
        const sub = bladeLookupPropClean(rootObj.Data, clean);
        if (sub !== undefined && sub !== null) {
          return { value: sub, found: true };
        }
      }
    }
    return SCOPE_MISS_RESULT;
  }

  getValOrUndefined(clean) {
    const keyHasUpper = hasUpperAscii(clean);
    let lowerClean = '';
    for (let s = this; s !== null; s = s.parent) {
      const v = s.vars[clean];
      if (v !== undefined) return v;
      if (s._hasUpper || keyHasUpper) {
        if (!lowerClean) lowerClean = clean.toLowerCase();
        for (const k in s.vars) {
          if (k !== '__root__' && k.toLowerCase() === lowerClean) {
            const sv = s.vars[k];
            if (sv !== undefined) return sv;
          }
        }
      }
      const rootObj = s.vars.__root__;
      if (rootObj && typeof rootObj === 'object' && rootObj.Data) {
        const sub = bladeLookupPropClean(rootObj.Data, clean);
        if (sub !== undefined && sub !== null) return sub;
      }
    }
    return undefined;
  }

  setLocal(key, val) {
    this.setLocalClean(stripLeadingDollar(key), val);
  }

  setLocalClean(clean, val) {
    if (!clean) return;
    this.vars[clean] = val;
    if (!this._hasUpper && hasUpperAscii(clean)) {
      this._hasUpper = true;
    }
    if (this._trackLoopExtra && clean !== 'loop' && clean !== this._loopK1 && clean !== this._loopK2) {
      this._hasLoopExtra = true;
    }
  }

  assign(key, val) {
    const clean = stripLeadingDollar(key);
    for (let s = this; s; s = s.parent) {
      if (clean in s.vars) {
        s.vars[clean] = val;
        return;
      }
    }
    this.setLocalClean(clean, val);
  }
}

const FORBIDDEN_PROPS = new Set(['__proto__', 'prototype', 'constructor']);

function bladeLookupProp(target, prop) {
  return bladeLookupPropClean(target, stripLeadingDollar(prop));
}

function bladeLookupPropClean(target, cleanProp) {
  if (target === null || target === undefined || !cleanProp) return null;
  if (cleanProp === '__proto__' || cleanProp === 'prototype' || cleanProp === 'constructor') {
    throw new Error(`Forbidden property access: ${cleanProp}`);
  }
  if (typeof target === 'object') {
    const direct = target[cleanProp];
    if (direct !== undefined && Object.prototype.hasOwnProperty.call(target, cleanProp)) {
      return direct;
    }
    if (target instanceof PortableMoney) {
      if (cleanProp in target && typeof direct !== 'function') return direct;
    } else if (target instanceof AttributesBag || target instanceof SlotsBag) {
      return target.get(cleanProp);
    }
    const lowerProp = cleanProp.toLowerCase();
    for (const k in target) {
      if (Object.prototype.hasOwnProperty.call(target, k) && k.toLowerCase() === lowerProp) {
        return target[k];
      }
    }
  }
  return null;
}

function bladeLookupIndex(target, idx) {
  if (target === null || target === undefined || idx === null || idx === undefined) return null;
  if (Array.isArray(target)) {
    const n = Number(idx);
    if (Number.isInteger(n) && n >= 0 && n < target.length) return target[n];
    return null;
  }
  return bladeLookupProp(target, String(idx));
}

function bladeToEntries(val) {
  if (val === null || val === undefined) return [];
  if (Array.isArray(val)) {
    return val.map((v, i) => ({ key: i, val: v }));
  }
  if (typeof val === 'object') {
    const keys = Object.keys(val).sort();
    return keys.map((k) => ({ key: k, val: val[k] }));
  }
  return [];
}

function bladeToNumber(val) {
  if (val === null || val === undefined || val === false || val === '') return 0;
  if (val === true) return 1;
  if (typeof val === 'number') return Number.isNaN(val) ? 0 : val;
  const parsed = Number(String(val).trim());
  return Number.isNaN(parsed) ? 0 : parsed;
}

function bladeCompare(a, b) {
  const biA = tryExtractBigInt(a);
  const biB = tryExtractBigInt(b);
  if (biA !== null && biB !== null && (typeof a === 'bigint' || typeof b === 'bigint' || typeof a === 'object' || typeof b === 'object')) {
    if (biA < biB) return -1;
    if (biA > biB) return 1;
    return 0;
  }
  if (a instanceof PortableMoney && b instanceof PortableMoney && a.currency === b.currency && a.scale === b.scale) {
    if (a.amountMinor < b.amountMinor) return -1;
    if (a.amountMinor > b.amountMinor) return 1;
    return 0;
  }
  const numA = Number(a);
  const numB = Number(b);
  if (
    (typeof a === 'number' || (typeof a === 'string' && a.trim() !== '')) &&
    (typeof b === 'number' || (typeof b === 'string' && b.trim() !== '')) &&
    !Number.isNaN(numA) &&
    !Number.isNaN(numB)
  ) {
    if (numA < numB) return -1;
    if (numA > numB) return 1;
    return 0;
  }
  const sa = String(a ?? '');
  const sb = String(b ?? '');
  if (sa < sb) return -1;
  if (sa > sb) return 1;
  return 0;
}

function bladeLooseEqual(a, b) {
  if (a === null || a === undefined) return b === null || b === undefined;
  if (b === null || b === undefined) return false;
  if (typeof a === 'boolean' || typeof b === 'boolean') {
    return bladeIsTruthy(a) === bladeIsTruthy(b);
  }
  return bladeCompare(a, b) === 0;
}

function isWrappedInOuterParens(s) {
  if (s.length < 2 || s[0] !== '(' || s[s.length - 1] !== ')') return false;
  const { endPos } = readBalancedParensChecked(s, 0);
  return endPos === s.length;
}

function findTopLevelToken(s, token) {
  let p = 0;
  let b = 0;
  let c = 0;
  let quote = '';
  let esc = false;
  for (let i = 0; i <= s.length - token.length; i++) {
    const ch = s[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') p++;
    else if (ch === ')') p--;
    else if (ch === '[') b++;
    else if (ch === ']') b--;
    else if (ch === '{') c++;
    else if (ch === '}') c--;
    else if (p === 0 && b === 0 && c === 0 && s.startsWith(token, i)) {
      if (token === '?' && (s[i + 1] === '?' || s[i + 1] === '.' || s.startsWith('?->', i))) continue;
      if (token === '|' && (s[i + 1] === '|' || (i > 0 && s[i - 1] === '|'))) continue;
      if (token === ':' && (s[i + 1] === ':' || (i > 0 && s[i - 1] === ':'))) continue;
      return i;
    }
  }
  return -1;
}

function findTopLevelTernary(s) {
  let p = 0;
  let b = 0;
  let c = 0;
  let quote = '';
  let esc = false;
  let qIdx = -1;
  let depth = 0;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') p++;
    else if (ch === ')') p--;
    else if (ch === '[') b++;
    else if (ch === ']') b--;
    else if (ch === '{') c++;
    else if (ch === '}') c--;
    else if (p === 0 && b === 0 && c === 0) {
      if (ch === '?' && s[i + 1] !== '?' && s[i + 1] !== '.' && !s.startsWith('?->', i)) {
        if (qIdx === -1) qIdx = i;
        else depth++;
      } else if (ch === ':' && qIdx !== -1) {
        if (depth === 0) return { qIdx, cIdx: i };
        depth--;
      }
    }
  }
  return { qIdx: -1, cIdx: -1 };
}

function findTopLevelAny(s, ops) {
  let p = 0;
  let b = 0;
  let c = 0;
  let quote = '';
  let esc = false;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') p++;
    else if (ch === ')') p--;
    else if (ch === '[') b++;
    else if (ch === ']') b--;
    else if (ch === '{') c++;
    else if (ch === '}') c--;
    else if (p === 0 && b === 0 && c === 0) {
      for (const op of ops) {
        if (s.startsWith(op, i)) {
          if (op === '==' && s[i + 2] === '=') continue;
          if (op === '!=' && s[i + 2] === '=') continue;
          if (op === '<' && s[i + 1] === '=') continue;
          if (op === '>' && (s[i + 1] === '=' || (i > 0 && (s[i - 1] === '-' || s[i - 1] === '=')))) continue;
          return { idx: i, op };
        }
      }
    }
  }
  return { idx: -1, op: '' };
}

function findTopLevelAdditive(s) {
  let p = 0;
  let b = 0;
  let c = 0;
  let quote = '';
  let esc = false;
  let lastIdx = -1;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') p++;
    else if (ch === ')') p--;
    else if (ch === '[') b++;
    else if (ch === ']') b--;
    else if (ch === '{') c++;
    else if (ch === '}') c--;
    else if (p === 0 && b === 0 && c === 0 && i > 0) {
      if (ch === '+' || ch === '-') {
        if (ch === '-' && s[i + 1] === '>') {
          i++;
          continue;
        }
        let prevIdx = i - 1;
        while (prevIdx >= 0 && s[prevIdx] === ' ') prevIdx--;
        if (prevIdx >= 0 && '+-*/%=<>!&|?:,(['.includes(s[prevIdx])) continue;
        lastIdx = i;
      }
    }
  }
  return lastIdx;
}

function findTopLevelMultiplicative(s) {
  let p = 0;
  let b = 0;
  let c = 0;
  let quote = '';
  let esc = false;
  let lastIdx = -1;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (quote) {
      if (esc) {
        esc = false;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        continue;
      }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '(') p++;
    else if (ch === ')') p--;
    else if (ch === '[') b++;
    else if (ch === ']') b--;
    else if (ch === '{') c++;
    else if (ch === '}') c--;
    else if (p === 0 && b === 0 && c === 0 && i > 0) {
      if (ch === '*' || ch === '/' || ch === '%') lastIdx = i;
    }
  }
  return lastIdx;
}

function isSingleStringLiteral(s) {
  if (s.length < 2) return false;
  const q = s[0];
  if (q !== '"' && q !== "'" && q !== '`') return false;
  if (s[s.length - 1] !== q) return false;
  let esc = false;
  for (let i = 1; i < s.length - 1; i++) {
    if (esc) {
      esc = false;
      continue;
    }
    if (s[i] === '\\') {
      esc = true;
      continue;
    }
    if (s[i] === q) return false;
  }
  return true;
}

function unescapeBladeString(s) {
  let out = '';
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '\\' && i + 1 < s.length) {
      i++;
      const ch = s[i];
      if (ch === 'n') out += '\n';
      else if (ch === 't') out += '\t';
      else if (ch === 'r') out += '\r';
      else out += ch;
    } else {
      out += s[i];
    }
  }
  return out;
}

function normalizeMemberOperatorsOutsideQuotes(s) {
  let out = '';
  let quote = '';
  let esc = false;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (quote) {
      if (esc) {
        esc = false;
        out += ch;
        continue;
      }
      if (ch === '\\') {
        esc = true;
        out += ch;
        continue;
      }
      if (ch === quote) quote = '';
      out += ch;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === '`') {
      quote = ch;
      out += ch;
      continue;
    }
    if (s.startsWith('?->', i)) {
      out += '.';
      i += 2;
      continue;
    }
    if (s.startsWith('->', i) || s.startsWith('?.', i)) {
      out += '.';
      i++;
      continue;
    }
    out += ch;
  }
  return out;
}

function parseChainSteps(s) {
  const steps = [];
  let i = 0;
  const n = s.length;
  while (i < n) {
    while (i < n && (s[i] === ' ' || s[i] === '.')) i++;
    if (i >= n) break;
    if (s[i] === '(') {
      const { inner, endPos } = readBalancedParensChecked(s, i);
      steps.push({ kind: 'call', args: inner });
      i = endPos === -1 ? n : endPos;
      continue;
    }
    if (s[i] === '[') {
      let b = 0;
      let quote = '';
      let esc = false;
      let endIdx = n;
      for (let j = i; j < n; j++) {
        const ch = s[j];
        if (quote) {
          if (esc) {
            esc = false;
            continue;
          }
          if (ch === '\\') {
            esc = true;
            continue;
          }
          if (ch === quote) quote = '';
          continue;
        }
        if (ch === '"' || ch === "'" || ch === '`') {
          quote = ch;
          continue;
        }
        if (ch === '[') b++;
        else if (ch === ']') {
          b--;
          if (b === 0) {
            steps.push({ kind: 'index', args: s.slice(i + 1, j).trim() });
            endIdx = j + 1;
            break;
          }
        }
      }
      i = endIdx;
      continue;
    }
    const start = i;
    while (i < n && s[i] !== '.' && s[i] !== '(' && s[i] !== '[' && s[i] !== ' ') i++;
    const ident = s.slice(start, i).trim().replace(/^\$/, '');
    if (ident) {
      steps.push({ kind: 'prop', name: ident });
    }
  }
  return steps;
}

const CMP_OPS = ['===', '!==', '==', '!=', '<=', '>=', '<', '>'];
const INT_LITERAL_RE = /^-?\d+$/;
const FLOAT_LITERAL_RE = /^-?\d+\.\d+$/;

function compileBladeExpr(raw) {
  let s = typeof raw === 'string' ? raw.trim() : String(raw ?? '').trim();
  if (!s) return { op: 'lit', v: null };
  while (isWrappedInOuterParens(s)) {
    s = s.slice(1, -1).trim();
  }
  if (!s) return { op: 'lit', v: null };

  // Fast path for scalar literals and simple $var / $a.b paths without operators
  if (s === 'true' || s === 'TRUE') return { op: 'lit', v: true };
  if (s === 'false' || s === 'FALSE') return { op: 'lit', v: false };
  if (s === 'null' || s === 'NULL' || s === 'nil' || s === 'undefined') return { op: 'lit', v: null };
  if (s === '.' || s === '$') return { op: 'root' };
  if (INT_LITERAL_RE.test(s)) {
    const num = Number(s);
    return { op: 'lit', v: Number.isSafeInteger(num) ? num : BigInt(s) };
  }
  if (FLOAT_LITERAL_RE.test(s)) {
    return { op: 'lit', v: Number(s) };
  }
  const c0 = s.charCodeAt(0);
  if (
    (c0 === 36 || (c0 >= 65 && c0 <= 90) || (c0 >= 97 && c0 <= 122) || c0 === 95) &&
    !/[?|&=<>+\-*/%!'"`()[\]{},\s:]/.test(s)
  ) {
    const clean = c0 === 36 ? s.slice(1) : s;
    if (clean === '.' || clean === '') return { op: 'root' };
    if (clean.indexOf('.') === -1) {
      return { op: 'var', name: clean };
    }
    const parts = clean.split('.').filter(Boolean);
    if (parts.length === 1) return { op: 'var', name: parts[0] };
    if (parts.length === 2) return { op: 'prop1', head: parts[0], p1: parts[1] };
    if (parts.length === 3) return { op: 'prop2', head: parts[0], p1: parts[1], p2: parts[2] };
  }

  // 1. Ternary ? :
  const { qIdx, cIdx } = findTopLevelTernary(s);
  if (qIdx !== -1 && cIdx !== -1) {
    return {
      op: 'ternary',
      c: compileBladeExpr(s.slice(0, qIdx)),
      t: compileBladeExpr(s.slice(qIdx + 1, cIdx)),
      f: compileBladeExpr(s.slice(cIdx + 1)),
    };
  }

  // 2. Nullish coalescing ??
  const qqIdx = findTopLevelToken(s, '??');
  if (qqIdx !== -1) {
    return {
      op: 'nullish',
      l: compileBladeExpr(s.slice(0, qqIdx)),
      r: compileBladeExpr(s.slice(qqIdx + 2)),
    };
  }

  // 3. Logical OR: || or ' or '
  for (const tok of ['||', ' or ']) {
    const idx = findTopLevelToken(s, tok);
    if (idx !== -1) {
      return {
        op: 'or',
        l: compileBladeExpr(s.slice(0, idx)),
        r: compileBladeExpr(s.slice(idx + tok.length)),
      };
    }
  }

  // 4. Logical AND: && or ' and '
  for (const tok of ['&&', ' and ']) {
    const idx = findTopLevelToken(s, tok);
    if (idx !== -1) {
      return {
        op: 'and',
        l: compileBladeExpr(s.slice(0, idx)),
        r: compileBladeExpr(s.slice(idx + tok.length)),
      };
    }
  }

  // 5. Bitwise OR |
  const pipeIdx = findTopLevelToken(s, '|');
  if (pipeIdx !== -1) {
    return {
      op: 'bitor',
      l: compileBladeExpr(s.slice(0, pipeIdx)),
      r: compileBladeExpr(s.slice(pipeIdx + 1)),
    };
  }

  // 6. Equality & relational
  const { idx: cmpIdx, op: cmpOp } = findTopLevelAny(s, CMP_OPS);
  if (cmpIdx !== -1) {
    return {
      op: 'cmp',
      cmp: cmpOp,
      l: compileBladeExpr(s.slice(0, cmpIdx)),
      r: compileBladeExpr(s.slice(cmpIdx + cmpOp.length)),
    };
  }

  // 7. Additive +, -
  const addIdx = findTopLevelAdditive(s);
  if (addIdx !== -1) {
    return {
      op: 'add',
      sub: s[addIdx],
      l: compileBladeExpr(s.slice(0, addIdx)),
      r: compileBladeExpr(s.slice(addIdx + 1)),
    };
  }

  // 8. Multiplicative *, /, %
  const mulIdx = findTopLevelMultiplicative(s);
  if (mulIdx !== -1) {
    return {
      op: 'mul',
      sub: s[mulIdx],
      l: compileBladeExpr(s.slice(0, mulIdx)),
      r: compileBladeExpr(s.slice(mulIdx + 1)),
    };
  }

  // 9. Unary !, not, -
  if (s.charCodeAt(0) === 33) {
    return { op: 'not', a: compileBladeExpr(s.slice(1)) };
  }
  if (s.startsWith('not ')) {
    return { op: 'not', a: compileBladeExpr(s.slice(4)) };
  }
  if (s.charCodeAt(0) === 45 && s.length > 1 && (s.charCodeAt(1) < 48 || s.charCodeAt(1) > 57)) {
    return { op: 'neg', a: compileBladeExpr(s.slice(1)) };
  }

  // 10. Literals
  if (isSingleStringLiteral(s)) {
    return { op: 'lit', v: unescapeBladeString(s.slice(1, -1)) };
  }
  if (s === 'true' || s === 'TRUE') return { op: 'lit', v: true };
  if (s === 'false' || s === 'FALSE') return { op: 'lit', v: false };
  if (s === 'null' || s === 'NULL' || s === 'nil' || s === 'undefined') return { op: 'lit', v: null };
  if (s === '.' || s === '$') return { op: 'root' };
  if (INT_LITERAL_RE.test(s)) {
    const num = Number(s);
    return { op: 'lit', v: Number.isSafeInteger(num) ? num : BigInt(s) };
  }
  if (FLOAT_LITERAL_RE.test(s)) {
    return { op: 'lit', v: Number(s) };
  }
  if (s.startsWith('[') && s.endsWith(']')) {
    return { op: 'arr', inner: s.slice(1, -1), bracket: true };
  }
  if (s.startsWith('{') && s.endsWith('}')) {
    return { op: 'arr', inner: s.slice(1, -1), bracket: false };
  }

  // 11. Path / function / method chain
  let norm = normalizeMemberOperatorsOutsideQuotes(s);
  norm = norm.replace(/^\$\./, '').replace(/^\./, '');
  const steps = parseChainSteps(norm);
  if (steps.length === 0) return { op: 'lit', v: null };
  if (steps.length === 1 && steps[0].kind === 'prop') {
    return { op: 'var', name: steps[0].name };
  }
  if (steps.length === 2 && steps[0].kind === 'prop' && steps[1].kind === 'prop') {
    return { op: 'prop1', head: steps[0].name, p1: steps[1].name };
  }
  if (
    steps.length === 3 &&
    steps[0].kind === 'prop' &&
    steps[1].kind === 'prop' &&
    steps[2].kind === 'prop'
  ) {
    return { op: 'prop2', head: steps[0].name, p1: steps[1].name, p2: steps[2].name };
  }
  for (let i = 0; i < steps.length; i++) {
    if (steps[i].kind === 'index') {
      steps[i]._expr = compileBladeExpr(steps[i].args);
    }
  }
  return { op: 'steps', steps };
}

function containsRawGoEnvelope(val) {
  if (val === null || val === undefined || typeof val !== 'object') return false;
  if (val instanceof PortableMoney) return false;
  if (Array.isArray(val)) {
    for (let i = 0; i < val.length; i++) {
      if (containsRawGoEnvelope(val[i])) return true;
    }
    return false;
  }
  if (typeof val.$rawgo_type === 'string') return true;
  for (const k in val) {
    if (Object.prototype.hasOwnProperty.call(val, k) && containsRawGoEnvelope(val[k])) {
      return true;
    }
  }
  return false;
}

export class IsomorphicBladeEngine {
  constructor(options = {}) {
    this.options = { ...options };
    this.layouts = new Map();
    this.partials = new Map();
    this.components = new Map();
    this.pages = new Map();
    this.directives = new Map();
    this.funcs = new Map();
    this.assetPrefix = options.assetPrefix || '/assets';
    this._viewCache = new Map();
    this._astCache = new Map();
    this._mdBodyCache = new Map();
    this._validatedSet = new Set();
    this._exprCache = new Map();
    this._loadedArtifactRev = '';
    this._loadedArtifactTemplate = '';
    this._loadedArtifactLayout = '';

    if (options.layouts && typeof options.layouts === 'object') {
      for (const [k, v] of Object.entries(options.layouts)) this.registerLayout(k, v);
    }
    if (options.partials && typeof options.partials === 'object') {
      for (const [k, v] of Object.entries(options.partials)) this.registerPartial(k, v);
    }
    if (options.components && typeof options.components === 'object') {
      for (const [k, v] of Object.entries(options.components)) this.registerComponent(k, v);
    }
    if (options.pages && typeof options.pages === 'object') {
      for (const [k, v] of Object.entries(options.pages)) this.registerPage(k, v);
    }
  }

  _invalidateViewCache() {
    if (this._viewCache.size > 0) this._viewCache.clear();
    this._loadedArtifactRev = '';
    this._loadedArtifactTemplate = '';
    this._loadedArtifactLayout = '';
  }

  _getCompiledAST(src, viewName = 'inline') {
    const cleanSrc = stripThemeStyleBlocks(src);
    let ast = this._astCache.get(cleanSrc);
    if (ast !== undefined) return ast;
    const tokens = tokenizeBlade(cleanSrc, viewName);
    ast = parseBladeTokens(tokens);
    if (this._astCache.size >= 512) {
      const firstKey = this._astCache.keys().next().value;
      this._astCache.delete(firstKey);
    }
    this._astCache.set(cleanSrc, ast);
    return ast;
  }

  _getCompiledExpr(raw) {
    let expr = this._exprCache.get(raw);
    if (expr !== undefined) return expr;
    expr = compileBladeExpr(raw);
    if (this._exprCache.size >= 2048) {
      const firstKey = this._exprCache.keys().next().value;
      this._exprCache.delete(firstKey);
    }
    this._exprCache.set(raw, expr);
    return expr;
  }

  registerLayout(name, source) {
    const norm = normalizeLogicalViewName(name);
    const src = String(source ?? '');
    this.layouts.set(name, src);
    this.layouts.set(norm, src);
    this._invalidateViewCache();
    return this;
  }

  registerPartial(name, source) {
    const norm = normalizeLogicalViewName(name);
    const src = String(source ?? '');
    this.partials.set(name, src);
    this.partials.set(norm, src);
    this._invalidateViewCache();
    return this;
  }

  registerComponent(name, source) {
    let clean = String(name ?? '').trim().replace(/^x-/, '');
    clean = clean.replace(/^components[./]/, '');
    const slash = clean.replace(/\./g, '/');
    const src = String(source ?? '');
    this.components.set(clean, src);
    this.components.set(slash, src);
    this.components.set('components/' + slash, src);
    this.components.set('components.' + slash.replace(/\//g, '.'), src);
    this._invalidateViewCache();
    return this;
  }

  registerPage(name, source) {
    const norm = normalizeLogicalViewName(name);
    const src = String(source ?? '');
    this.pages.set(name, src);
    this.pages.set(norm, src);
    this._invalidateViewCache();
    return this;
  }

  registerView(name, source) {
    return this.registerPage(name, source);
  }

  directive(name, fn) {
    const clean = String(name ?? '').trim().replace(/^@/, '');
    this.directives.set(clean, fn);
    return this;
  }

  registerFunction(name, fn) {
    this.funcs.set(String(name ?? '').trim(), fn);
    return this;
  }

  loadArtifact(artifact) {
    if (!artifact || typeof artifact !== 'object') return this;
    const revKey = artifact.revision ? `${artifact.view || ''}:${artifact.revision}` : '';
    const tplStr = artifact.template || '';
    const layoutStr = artifact.layoutTemplate || '';
    if (
      revKey &&
      this._loadedArtifactRev === revKey &&
      this._loadedArtifactTemplate === tplStr &&
      this._loadedArtifactLayout === layoutStr &&
      !artifact.partials &&
      !artifact.components
    ) {
      return this;
    }
    if (artifact.layout && artifact.layoutTemplate) {
      this.registerLayout(artifact.layout, artifact.layoutTemplate);
    }
    if (artifact.partials && typeof artifact.partials === 'object') {
      for (const k in artifact.partials) {
        if (Object.prototype.hasOwnProperty.call(artifact.partials, k)) {
          this.registerPartial(k, artifact.partials[k]);
        }
      }
    }
    if (artifact.components && typeof artifact.components === 'object') {
      for (const k in artifact.components) {
        if (Object.prototype.hasOwnProperty.call(artifact.components, k)) {
          this.registerComponent(k, artifact.components[k]);
        }
      }
    }
    if (artifact.view && artifact.template) {
      this.registerPage(artifact.view, artifact.template);
      this.registerPartial(artifact.view, artifact.template);
    }
    if (revKey) {
      this._loadedArtifactRev = revKey;
      this._loadedArtifactTemplate = tplStr;
      this._loadedArtifactLayout = layoutStr;
    }
    return this;
  }

  async fetchManifest(url = '/_view/manifest', fetchImpl = globalThis.fetch) {
    if (typeof fetchImpl !== 'function') {
      throw new Error('IsomorphicBladeEngine.fetchManifest requires a fetch implementation');
    }
    const resp = await fetchImpl(url, { headers: { Accept: 'application/json' } });
    if (!resp.ok) {
      throw new Error(`IsomorphicBladeEngine.fetchManifest failed with status ${resp.status}`);
    }
    const manifest = await resp.json();
    this.manifest = manifest;
    return manifest;
  }

  async fetchArtifact(artifactUrl, fetchImpl = globalThis.fetch) {
    if (typeof fetchImpl !== 'function') {
      throw new Error('IsomorphicBladeEngine.fetchArtifact requires a fetch implementation');
    }
    const resp = await fetchImpl(artifactUrl, { headers: { Accept: 'application/json' } });
    if (!resp.ok) {
      throw new Error(`IsomorphicBladeEngine.fetchArtifact failed with status ${resp.status}`);
    }
    const artifact = await resp.json();
    this.loadArtifact(artifact);
    return artifact;
  }

  lookupView(name) {
    if (typeof name === 'string') {
      const cached = this._viewCache.get(name);
      if (cached !== undefined) return cached;
    }
    validateLogicalViewName(name);
    const clean = String(name ?? '').trim();
    const cachedClean = this._viewCache.get(clean);
    if (cachedClean !== undefined) return cachedClean;

    const norm = normalizeLogicalViewName(clean);
    const bareNorm = norm.includes('::') ? norm.slice(norm.indexOf('::') + 2) : norm;
    const nsPrefix = norm.includes('::') ? norm.slice(0, norm.indexOf('::') + 2) : '';
    const compTrim = bareNorm.replace(/^x[-:]/, '').replace(/^components\//, '');
    const candidates = [
      clean,
      norm,
      nsPrefix + 'components/' + compTrim,
      nsPrefix + 'partials/' + bareNorm,
      nsPrefix + 'parts/' + bareNorm,
      nsPrefix + 'templates/' + bareNorm,
      nsPrefix + 'layouts/' + bareNorm,
      nsPrefix + bareNorm + '/layout',
      nsPrefix + bareNorm + '/index',
      bareNorm,
      compTrim,
      'components/' + compTrim,
      'partials/' + bareNorm,
      'parts/' + bareNorm,
      'templates/' + bareNorm,
      'layouts/' + bareNorm,
      bareNorm + '/layout',
      bareNorm + '/index',
    ];
    let found = null;
    for (const cand of candidates) {
      if (this.components.has(cand)) {
        found = this.components.get(cand);
        break;
      }
      if (this.partials.has(cand)) {
        found = this.partials.get(cand);
        break;
      }
      if (this.layouts.has(cand)) {
        found = this.layouts.get(cand);
        break;
      }
      if (this.pages.has(cand)) {
        found = this.pages.get(cand);
        break;
      }
    }
    if (found !== null && this._viewCache.size < 512) {
      this._viewCache.set(clean, found);
      if (typeof name === 'string' && name !== clean) {
        this._viewCache.set(name, found);
      }
    }
    return found;
  }

  render(viewName, data = {}, options = {}) {
    return this.renderView(viewName, data, options);
  }

  renderView(viewName, data = {}, options = {}) {
    const src = this.lookupView(viewName);
    if (src === null) {
      throw new BladeDiagnosticError({
        code: DIAG_VIEW_NOT_FOUND,
        view: viewName,
        line: 1,
        column: 1,
        message: `view "${viewName}" not found`,
      });
    }
    if (!options.viewName) {
      const nextOpts = { ...options, viewName };
      return this.renderString(src, data, nextOpts);
    }
    return this.renderString(src, data, options);
  }

  renderString(src, data = {}, options = {}) {
    const viewName = options.viewName || options.logicalView || 'inline';
    const target = options.target || 'browser';
    if (options.validate !== false) {
      const valKey = `${target}\u0000${viewName}\u0000${src}`;
      if (!this._validatedSet.has(valKey)) {
        validateBladeTemplate(viewName, src, target);
        if (this._validatedSet.size >= 512) {
          const oldestVal = this._validatedSet.values().next().value;
          this._validatedSet.delete(oldestVal);
        }
        this._validatedSet.add(valKey);
      }
    }
    const env = this._createRenderEnv(data, options);
    return env.renderRoot(src, options.fragment || '');
  }

  renderToString(src, data = {}, options = {}) {
    return this.renderString(src, data, options);
  }

  _createRenderEnv(data, options = {}) {
    const engine = this;
    const escapeByDefault = options.escapeInterpolation !== false;
    const rootData = options._stateRevived || !containsRawGoEnvelope(data) ? data : revivePortableState(data);
    const env = {
      engine,
      extendsLayout: '',
      sections: null,
      stacks: null,
      pushOnceKeys: null,
      onceSet: null,
      macros: null,
      fragments: null,
      markdownEscMap: null,
      markdownEscSeq: 0,
      rootScope: new BladeScope(null, rootData),

      _ensureSections() {
        return this.sections || (this.sections = Object.create(null));
      },
      _ensureStacks() {
        return this.stacks || (this.stacks = Object.create(null));
      },
      _ensurePushOnce() {
        return this.pushOnceKeys || (this.pushOnceKeys = new Set());
      },
      _ensureOnceSet() {
        return this.onceSet || (this.onceSet = new Set());
      },
      _ensureMacros() {
        return this.macros || (this.macros = Object.create(null));
      },
      _ensureFragments() {
        return this.fragments || (this.fragments = Object.create(null));
      },

      renderRoot(src, fragment = '') {
        const ast = engine._getCompiledAST(src, options.viewName || 'inline');
        const bodyOut = this.evalNodes(ast.children, this.rootScope);

        if (fragment) {
          if (this.fragments && Object.prototype.hasOwnProperty.call(this.fragments, fragment)) {
            return this.fragments[fragment];
          }
          if (this.sections && Object.prototype.hasOwnProperty.call(this.sections, fragment)) {
            return this.sections[fragment];
          }
        }

        if (this.extendsLayout) {
          let nextLayoutName = this.extendsLayout;
          let lastOut = bodyOut;
          if (!this.sections || !this.sections.content) {
            if (bodyOut.trim() !== '') {
              this._ensureSections().content = bodyOut;
            }
          }
          const seenLayouts = new Set([normalizeLogicalViewName(nextLayoutName)]);
          for (let depth = 0; depth < 16; depth++) {
            const layoutSrc = engine.lookupView(nextLayoutName);
            if (layoutSrc === null) {
              return lastOut;
            }
            if (options.validate !== false) {
              const target = options.target || 'browser';
              const valKey = `${target}\u0000${nextLayoutName}\u0000${layoutSrc}`;
              if (!engine._validatedSet.has(valKey)) {
                validateBladeTemplate(nextLayoutName, layoutSrc, target);
                engine._validatedSet.add(valKey);
              }
            }
            const childSections = this.sections ? { ...this.sections } : {};
            this.extendsLayout = '';
            this.sections = Object.create(null);
            const layoutScope = new BladeScope(this.rootScope, null);
            layoutScope.setLocalClean('__child_sections__', childSections);
            const lAst = engine._getCompiledAST(layoutSrc, nextLayoutName);
            lastOut = this.evalNodes(lAst.children, layoutScope);

            const merged = Object.create(null);
            if (this.sections) {
              for (const k of Object.keys(this.sections)) merged[k] = this.sections[k];
            }
            for (const k of Object.keys(childSections)) {
              const descVal = childSections[k];
              if (this.sections && Object.prototype.hasOwnProperty.call(this.sections, k)) {
                const parentVal = this.sections[k];
                if (String(descVal).includes(PARENT_TOKEN)) {
                  merged[k] = String(descVal).replaceAll(PARENT_TOKEN, parentVal);
                } else if (descVal !== '') {
                  merged[k] = descVal;
                }
              } else {
                merged[k] = descVal;
              }
            }
            this.sections = merged;

            if (!this.extendsLayout) {
              return lastOut;
            }
            nextLayoutName = this.extendsLayout;
            const normNext = normalizeLogicalViewName(nextLayoutName);
            if (seenLayouts.has(normNext)) {
              throw new Error(`Blade: cyclic @extends inheritance detected at "${nextLayoutName}"`);
            }
            seenLayouts.add(normNext);
          }
          throw new Error('Blade: @extends chain exceeded maximum depth of 16');
        }
        return bodyOut;
      },

      evalNodes(nodes, scope) {
        if (!nodes || nodes.length === 0) return '';
        let out = '';
        for (let i = 0; i < nodes.length; i++) {
          out += this.evalNode(nodes[i], scope, out);
        }
        return out;
      },

      evalNode(node, scope, prevOut = '') {
        if (!node) return '';
        const t = node.type;
        if (t === 'text') return node.value;
        if (t === 'interp') {
          const val = node._expr ? this.evalCompiled(node._expr, scope) : this.evalExpr(node.value, scope);
          let safeVal = val;
          if (escapeByDefault && !(val instanceof SafeHTML) && isInsideURLAttributeStartJS(prevOut)) {
            safeVal = sanitizeBladeAttrURLJS(bladeRawString(val));
          }
          const out = escapeByDefault ? bladeEscapeHtml(safeVal) : bladeRawString(val);
          if (this.markdownEscMap) {
            const tok = `\u0000BLADE_ESC_${this.markdownEscSeq++}\u0000`;
            this.markdownEscMap[tok] = out;
            return tok;
          }
          return out;
        }
        if (t === 'raw_interp') {
          const val = node._expr ? this.evalCompiled(node._expr, scope) : this.evalExpr(node.value, scope);
          return bladeRawString(val);
        }
        if (t === 'component') {
          return this.evalComponentNode(node, scope);
        }
        if (t === 'directive') {
          return this.evalDirective(node, scope);
        }
        return '';
      },

      evalComponentNode(node, scope) {
        const props = Object.create(null);
        const nodeProps = node.props;
        if (nodeProps) {
          for (let i = 0; i < nodeProps.length; i++) {
            const p = nodeProps[i];
            props[p.name] = p.dynamic
              ? p._expr
                ? this.evalCompiled(p._expr, scope)
                : this.evalExpr(p.value, scope)
              : p.value;
          }
        }
        const children = node.children || [];
        let hasNamedSlots = false;
        for (let i = 0; i < children.length; i++) {
          const ch = children[i];
          if (
            (ch.type === 'component' && (ch.name === 'slot' || ch.name.startsWith('slot:'))) ||
            (ch.type === 'directive' && ch.name === 'slot')
          ) {
            hasNamedSlots = true;
            break;
          }
        }
        let slots = null;
        let defaultChildren = children;
        if (hasNamedSlots) {
          slots = Object.create(null);
          defaultChildren = [];
          for (let i = 0; i < children.length; i++) {
            const child = children[i];
            if (child.type === 'component' && (child.name === 'slot' || child.name.startsWith('slot:'))) {
              let slotName = 'slot';
              if (child.name.startsWith('slot:')) {
                slotName = child.name.slice(5);
              } else {
                for (const sp of child.props || []) {
                  if (sp.name === 'name') {
                    slotName = sp.dynamic ? String(this.evalExpr(sp.value, scope) ?? 'slot') : sp.value;
                  }
                }
              }
              slots[slotName] = this.evalNodes(child.children, scope).trim();
            } else if (child.type === 'directive' && child.name === 'slot') {
              const parts = splitTopLevelCSV(child.args);
              const slotName = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? 'slot') : 'slot';
              slots[slotName] = this.evalNodes(child.children, scope).trim();
            } else {
              defaultChildren.push(child);
            }
          }
        }
        const rawDefOut = this.evalNodes(defaultChildren, scope);
        const cleanComp = node._cleanComp || String(node.name ?? '').trim().replace(/^x[-:]/, '');
        const defOut = cleanComp === 'markdown' ? rawDefOut : rawDefOut.trim();
        return this.renderComponent(node.name, cleanComp, props, slots, defOut, scope);
      },

      renderBladeMarkdownBody(rawBody, { trusted = false, plain = false } = {}, scope) {
        let cachedMd = engine._mdBodyCache.get(rawBody);
        if (!cachedMd) {
          const dedented = dedentMarkdownBlock(rawBody);
          if (!dedented.trim()) {
            cachedMd = { empty: true, ast: null, guards: null };
          } else {
            const { masked, guards } = protectMarkdownCodeForBlade(dedented);
            const tokens = tokenizeBlade(masked, 'markdown');
            cachedMd = { empty: false, ast: parseBladeTokens(tokens), guards };
          }
          if (engine._mdBodyCache.size >= 256) {
            const oldestMd = engine._mdBodyCache.keys().next().value;
            engine._mdBodyCache.delete(oldestMd);
          }
          engine._mdBodyCache.set(rawBody, cachedMd);
        }
        if (cachedMd.empty) return '';
        const prevMap = this.markdownEscMap;
        const escMap = Object.create(null);
        this.markdownEscMap = escMap;
        let evaluated = '';
        try {
          evaluated = this.evalNodes(cachedMd.ast.children, scope);
        } finally {
          this.markdownEscMap = prevMap;
        }
        const restored = restoreMarkdownCodeGuards(evaluated, cachedMd.guards);
        if (plain) {
          return bladeEscapeHtml(renderMarkdownText(restored));
        }
        return renderMarkdownHtml(restored, { trusted, preEscaped: escMap });
      },

      renderComponent(compName, cleanCompHint, props, slots, defaultSlot, parentScope) {
        const cleanComp = cleanCompHint || String(compName ?? '').trim().replace(/^x[-:]/, '');
        if (cleanComp === 'markdown' && !engine.components.has('markdown') && !engine.components.has('components/markdown')) {
          const parseMdBool = (v) => {
            if (v === null || v === undefined) return false;
            if (typeof v === 'boolean') return v;
            const s = String(v).trim().toLowerCase();
            if (!s || s === 'false' || s === '0' || s === 'no' || s === 'off') return false;
            return true;
          };
          const trusted = parseMdBool(props.trusted);
          const plain = parseMdBool(props.plain);
          if (!String(defaultSlot ?? '').trim() && props.content !== undefined && props.content !== null) {
            const contentStr = bladeRawString(props.content);
            if (plain) return bladeEscapeHtml(renderMarkdownText(contentStr));
            return renderMarkdownHtml(contentStr, { trusted });
          }
          return this.renderBladeMarkdownBody(defaultSlot, { trusted, plain }, parentScope);
        }
        const src = engine.lookupView(compName);
        if (src === null) return defaultSlot;
        const compScope = new BladeScope(parentScope, null);
        const needsAttrBag = src.indexOf('attributes') !== -1 || src.indexOf('@props') !== -1;
        if (needsAttrBag) {
          compScope.setLocalClean('attributes', new AttributesBag(props));
        }
        const slotsBag = slots ? new SlotsBag(slots) : EMPTY_SLOTS_BAG;
        const defaultSlotHtml = new SafeHTML(defaultSlot);
        compScope.setLocalClean('slots', slotsBag);
        compScope.setLocalClean('slot', defaultSlotHtml);
        if (slots) {
          for (const sName in slots) {
            if (Object.prototype.hasOwnProperty.call(slots, sName)) {
              compScope.setLocal(sName, new SafeHTML(slots[sName]));
            }
          }
        }
        for (const k in props) {
          if (Object.prototype.hasOwnProperty.call(props, k)) {
            const v = props[k];
            compScope.setLocal(k, v);
            if (k.indexOf('-') !== -1) {
              const camel = k.replace(/-([a-z])/g, (_, c) => c.toUpperCase());
              if (camel !== k) compScope.setLocalClean(camel, v);
            }
          }
        }
        const ast = engine._getCompiledAST(src, compName);
        return this.evalNodes(ast.children, compScope);
      },

      evalDirective(node, scope) {
        const { name, args } = node;
        switch (name) {
          case 'if': {
            if (bladeIsTruthy(node._expr ? this.evalCompiled(node._expr, scope) : this.evalExpr(args, scope))) {
              return this.evalNodes(node.children, scope);
            }
            for (const br of node.branches || []) {
              if (br.type === 'elseif') {
                if (bladeIsTruthy(br._expr ? this.evalCompiled(br._expr, scope) : this.evalExpr(br.args, scope))) {
                  return this.evalNodes(br.children, scope);
                }
              } else if (br.type === 'else') {
                return this.evalNodes(br.children, scope);
              }
            }
            return '';
          }
          case 'unless': {
            if (!bladeIsTruthy(node._expr ? this.evalCompiled(node._expr, scope) : this.evalExpr(args, scope))) {
              return this.evalNodes(node.children, scope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'isset': {
            const v = node._expr ? this.evalCompiled(node._expr, scope) : this.evalExpr(args, scope);
            if (v !== null && v !== undefined) {
              return this.evalNodes(node.children, scope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'empty': {
            const v = node._expr ? this.evalCompiled(node._expr, scope) : this.evalExpr(args, scope);
            if (bladeIsEmpty(v)) {
              return this.evalNodes(node.children, scope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'auth': {
            if (this.isAuthenticated(scope)) {
              return this.evalNodes(node.children, scope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'guest': {
            if (!this.isAuthenticated(scope)) {
              return this.evalNodes(node.children, scope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'switch': {
            const swVal = node._expr ? this.evalCompiled(node._expr, scope) : this.evalExpr(args, scope);
            let matched = false;
            let defBranch = null;
            let out = '';
            for (const br of node.branches || []) {
              if (br.type === 'default') {
                defBranch = br;
                continue;
              }
              const cVal = br._expr ? this.evalCompiled(br._expr, scope) : this.evalExpr(br.args, scope);
              if (matched || bladeLooseEqual(swVal, cVal)) {
                matched = true;
                out += this.evalNodes(br.children, scope);
                if (this.branchHasBreak(br.children)) break;
              }
            }
            if (!matched && defBranch) {
              out += this.evalNodes(defBranch.children, scope);
            }
            return out;
          }
          case 'foreach':
            return this.evalForeach(node, scope, false);
          case 'forelse':
            return this.evalForeach(node, scope, true);
          case 'for':
            return this.evalFor(node, scope);
          case 'while':
            return this.evalWhile(node, scope);
          case 'extends': {
            const val = this.evalExpr(args, scope);
            this.extendsLayout = String(val ?? '').trim();
            return '';
          }
          case 'section_inline': {
            const parts = splitTopLevelCSV(args);
            if (parts.length >= 2) {
              const secName = String(this.evalExpr(parts[0], scope) ?? '');
              const secVal = this.evalExpr(parts[1], scope);
              this._ensureSections()[secName] = escapeByDefault ? bladeEscapeHtml(secVal) : bladeRawString(secVal);
            }
            return '';
          }
          case 'section': {
            const parts = splitTopLevelCSV(args);
            const secName = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? '') : '';
            const content = this.evalNodes(node.children, scope);
            if (node.showSection) {
              return this.resolveSectionOrYield(secName, content, scope);
            }
            this._ensureSections()[secName] = content;
            return '';
          }
          case 'parent':
            return PARENT_TOKEN;
          case 'yield': {
            const parts = splitTopLevelCSV(args);
            if (parts.length === 0) return '';
            const secName = String(this.evalExpr(parts[0], scope) ?? '');
            let defVal = '';
            if (parts.length >= 2) {
              const dv = this.evalExpr(parts[1], scope);
              defVal = escapeByDefault ? bladeEscapeHtml(dv) : bladeRawString(dv);
            }
            const cs = scope.getValOrUndefined('__child_sections__');
            if (cs && typeof cs === 'object' && cs[secName]) {
              return String(cs[secName]).replaceAll(PARENT_TOKEN, defVal);
            }
            if (this.sections && this.sections[secName]) {
              return String(this.sections[secName]).replaceAll(PARENT_TOKEN, defVal);
            }
            return defVal;
          }
          case 'hasSection': {
            const secName = String(this.evalExpr(args, scope) ?? '');
            if (this.hasSection(secName, scope)) {
              return this.evalNodes(node.children, scope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'sectionMissing': {
            const secName = String(this.evalExpr(args, scope) ?? '');
            if (!this.hasSection(secName, scope)) {
              return this.evalNodes(node.children, scope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'include':
          case 'includeIf': {
            const parts = splitTopLevelCSV(args);
            if (parts.length === 0) return '';
            const vName = String(this.evalExpr(parts[0], scope) ?? '');
            let extra = null;
            if (parts.length >= 2) {
              const ev = this.evalExpr(parts[1], scope);
              if (ev && typeof ev === 'object') extra = ev;
            }
            return this.includeView(vName, extra, scope, name === 'includeIf');
          }
          case 'includeWhen':
          case 'includeUnless': {
            const parts = splitTopLevelCSV(args);
            if (parts.length < 2) return '';
            const cond = bladeIsTruthy(this.evalExpr(parts[0], scope));
            if ((name === 'includeWhen' && !cond) || (name === 'includeUnless' && cond)) {
              return '';
            }
            const vName = String(this.evalExpr(parts[1], scope) ?? '');
            let extra = null;
            if (parts.length >= 3) {
              const ev = this.evalExpr(parts[2], scope);
              if (ev && typeof ev === 'object') extra = ev;
            }
            return this.includeView(vName, extra, scope, true);
          }
          case 'includeFirst': {
            const parts = splitTopLevelCSV(args);
            if (parts.length === 0) return '';
            const candidates = this.evalExpr(parts[0], scope);
            let extra = null;
            if (parts.length >= 2) {
              const ev = this.evalExpr(parts[1], scope);
              if (ev && typeof ev === 'object') extra = ev;
            }
            if (Array.isArray(candidates)) {
              for (const c of candidates) {
                const vName = String(c ?? '');
                if (engine.lookupView(vName) !== null) {
                  return this.includeView(vName, extra, scope, true);
                }
              }
            }
            return '';
          }
          case 'each': {
            const parts = splitTopLevelCSV(args);
            if (parts.length < 3) return '';
            const vName = String(this.evalExpr(parts[0], scope) ?? '');
            const entries = bladeToEntries(this.evalExpr(parts[1], scope));
            const iterVar = String(this.evalExpr(parts[2], scope) ?? 'item').replace(/^\$/, '');
            if (entries.length === 0) {
              if (parts.length >= 4) {
                const emptyView = String(this.evalExpr(parts[3], scope) ?? '');
                return this.includeView(emptyView, null, scope, true);
              }
              return '';
            }
            let out = '';
            for (const entry of entries) {
              out += this.includeView(vName, { [iterVar]: entry.val, key: entry.key }, scope, true);
            }
            return out;
          }
          case 'push':
          case 'prepend': {
            const parts = splitTopLevelCSV(args);
            const stackName = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? '') : 'default';
            const content = this.evalNodes(node.children, scope);
            const stacks = this._ensureStacks();
            const list = stacks[stackName] || (stacks[stackName] = []);
            if (name === 'prepend') list.unshift(content);
            else list.push(content);
            return '';
          }
          case 'pushOnce': {
            const parts = splitTopLevelCSV(args);
            const stackName = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? '') : 'default';
            const subKey = parts.length >= 2 ? String(this.evalExpr(parts[1], scope) ?? '') : stackName;
            const fullKey = `${stackName}:${subKey}`;
            const pushOnce = this._ensurePushOnce();
            if (!pushOnce.has(fullKey)) {
              pushOnce.add(fullKey);
              const content = this.evalNodes(node.children, scope);
              const stacks = this._ensureStacks();
              const list = stacks[stackName] || (stacks[stackName] = []);
              list.push(content);
            }
            return '';
          }
          case 'stack': {
            const parts = splitTopLevelCSV(args);
            const stackName = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? '') : 'default';
            const items = this.stacks ? this.stacks[stackName] : null;
            if (!items || items.length === 0) {
              if (parts.length >= 2) {
                return bladeRawString(this.evalExpr(parts[1], scope));
              }
              return '';
            }
            return items.join('\n');
          }
          case 'csrf': {
            let tok = this.csrfToken(scope);
            if (args.trim() !== '') {
              const v = this.evalExpr(args, scope);
              if (v) tok = String(v);
            }
            return `<input type="hidden" name="_csrf" value="${bladeEscapeHtml(tok)}">`;
          }
          case 'method': {
            const m = String(this.evalExpr(args, scope) ?? 'POST').trim().toUpperCase();
            return `<input type="hidden" name="_method" value="${bladeEscapeHtml(m)}">`;
          }
          case 'error': {
            const parts = splitTopLevelCSV(args);
            const field = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? '') : '';
            const msg = this.fieldError(field, scope);
            if (msg !== null) {
              const errScope = new BladeScope(scope, null);
              errScope.setLocalClean('message', msg);
              return this.evalNodes(node.children, errScope);
            }
            return this.evalNodes(node.emptyChildren, scope);
          }
          case 'class': {
            const cls = this.evalOrderedClassExpr(args, scope);
            return cls ? ` class="${bladeEscapeHtml(cls)}"` : '';
          }
          case 'style': {
            const st = this.evalOrderedStyleExpr(args, scope);
            return st ? ` style="${bladeEscapeHtml(st)}"` : '';
          }
          case 'checked':
          case 'selected':
          case 'disabled':
          case 'readonly':
          case 'required': {
            return bladeIsTruthy(this.evalExpr(args, scope)) ? ` ${name}` : '';
          }
          case 'json':
          case 'js': {
            const parts = splitTopLevelCSV(args);
            const expr = parts.length > 0 ? parts[0] : 'null';
            return bladeSafeJson(this.evalExpr(expr, scope));
          }
          case 'jsondd':
            return `<pre>${bladeSafeJson(this.evalExpr(args, scope))}</pre>`;
          case 'props': {
            const pairs = this.parsePropsPairs(args);
            const ab = scope.getValOrUndefined('attributes');
            const attrBag = ab instanceof AttributesBag ? ab : null;
            for (const p of pairs) {
              const key = p.staticKey ? p.keyExpr : String(this.evalExpr(p.keyExpr, scope) ?? '');
              const defVal = this.evalExpr(p.valExpr, scope);
              const existing = scope.getValOrUndefined(stripLeadingDollar(key));
              if (existing === null || existing === undefined) {
                scope.setLocal(key, defVal);
              }
              if (attrBag) attrBag.forget(key);
            }
            return '';
          }
          case 'component': {
            const parts = splitTopLevelCSV(args);
            if (parts.length === 0) return '';
            const compName = String(this.evalExpr(parts[0], scope) ?? '');
            let props = {};
            if (parts.length >= 2) {
              const mp = this.evalExpr(parts[1], scope);
              if (mp && typeof mp === 'object') props = mp;
            }
            const slots = Object.create(null);
            const defaultChildren = [];
            for (const child of node.children || []) {
              if (child.type === 'directive' && child.name === 'slot') {
                const sParts = splitTopLevelCSV(child.args);
                const sName = sParts.length > 0 ? String(this.evalExpr(sParts[0], scope) ?? 'slot') : 'slot';
                slots[sName] = this.evalNodes(child.children, scope).trim();
              } else {
                defaultChildren.push(child);
              }
            }
            const defOut = this.evalNodes(defaultChildren, scope).trim();
            return this.renderComponent(compName, null, props, slots, defOut, scope);
          }
          case 'hasslot':
          case 'slotexists': {
            const slotName = String(this.evalExpr(args, scope) ?? '');
            const sb = scope.getValOrUndefined('slots');
            if (sb instanceof SlotsBag && sb.has(slotName)) {
              return this.evalNodes(node.children, scope);
            }
            return '';
          }
          case 'unlessslot': {
            const slotName = String(this.evalExpr(args, scope) ?? '');
            const sb = scope.getValOrUndefined('slots');
            if (!(sb instanceof SlotsBag && sb.has(slotName))) {
              return this.evalNodes(node.children, scope);
            }
            return '';
          }
          case 'hasanyslot': {
            const sb = scope.getValOrUndefined('slots');
            if (sb instanceof SlotsBag && sb.any()) {
              return this.evalNodes(node.children, scope);
            }
            return '';
          }
          case 'slotdefault': {
            const parts = splitTopLevelCSV(args);
            if (parts.length < 2) return '';
            const slotName = String(this.evalExpr(parts[0], scope) ?? '');
            const sb = scope.getValOrUndefined('slots');
            if (!(sb instanceof SlotsBag && sb.has(slotName))) {
              return bladeRawString(this.evalExpr(parts[1], scope));
            }
            return '';
          }
          case 'once': {
            const content = this.evalNodes(node.children, scope);
            const key = args.trim() ? String(this.evalExpr(args, scope) ?? content) : content;
            const onceSet = this._ensureOnceSet();
            if (!onceSet.has(key)) {
              onceSet.add(key);
              return content;
            }
            return '';
          }
          case 'macro': {
            const parts = splitTopLevelCSV(args);
            if (parts.length === 0) return '';
            const mName = parts[0].replace(/^['"()$\s]+|['"()$\s]+$/g, '');
            const params = parts
              .slice(1)
              .map((p) => p.replace(/^['"$\s]+|['"$\s]+$/g, ''))
              .filter(Boolean);
            this._ensureMacros()[mName] = { params, children: node.children };
            return '';
          }
          case 'call':
            return this.evalCallDirective(args, scope);
          case 'island': {
            const parts = splitTopLevelCSV(args);
            const idStr = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? '') : '';
            return `<div data-rn-island="${bladeEscapeHtml(idStr)}">${this.evalNodes(node.children, scope)}</div>`;
          }
          case 'islandfallback':
            return bladeRawString(this.evalExpr(args, scope));
          case 'verbatim':
            return (node.children || []).map((c) => c.value || '').join('');
          case 'docscode': {
            const raw = (node.children || []).map((c) => c.value || '').join('');
            return `<pre><code>${bladeEscapeHtml(raw)}</code></pre>`;
          }
          case 'markdown_inline': {
            const parts = splitTopLevelCSV(args);
            if (parts.length === 0) return '';
            const val = this.evalExpr(parts[0], scope);
            const trusted = parts.length >= 2 && bladeIsTruthy(this.evalExpr(parts[1], scope));
            return renderMarkdownHtml(bladeRawString(val), { trusted });
          }
          case 'markdown': {
            let trusted = false;
            let plain = false;
            if (node.hasArgs && args.trim()) {
              const argVal = this.evalExpr(args, scope);
              if (argVal && typeof argVal === 'object' && !Array.isArray(argVal)) {
                trusted = bladeIsTruthy(argVal.trusted);
                plain = bladeIsTruthy(argVal.plain);
              } else {
                trusted = bladeIsTruthy(argVal);
              }
            }
            const raw = (node.children || []).map((c) => c.value || '').join('');
            return this.renderBladeMarkdownBody(raw, { trusted, plain }, scope);
          }
          case 'fragment': {
            const parts = splitTopLevelCSV(args);
            const fragName = parts.length > 0 ? String(this.evalExpr(parts[0], scope) ?? '') : '';
            const content = this.evalNodes(node.children, scope);
            if (fragName) this._ensureFragments()[fragName] = content;
            return content;
          }
          case 'persist': {
            const parts = splitTopLevelCSV(args);
            let persistKey = 'default';
            if (parts.length > 0) {
              const s = String(this.evalExpr(parts[0], scope) ?? '').trim();
              if (s) persistKey = s;
            }
            const escKey = bladeEscapeHtml(persistKey);
            const domId = `raw-persist-${escKey}`;
            return `<div id="${domId}" data-rn-key="${domId}" data-rn-permanent="${escKey}" raw:permanent="${escKey}">${this.evalNodes(node.children, scope)}</div>`;
          }
          case 'entangle': {
            const parts = splitTopLevelCSV(args);
            if (parts.length === 0) return '';
            const field = String(this.evalExpr(parts[0], scope) ?? '').trim();
            if (!field) return '';
            const isLive = parts.length >= 2 && bladeIsTruthy(this.evalExpr(parts[1], scope));
            const esc = bladeEscapeHtml(field);
            const attrName = isLive ? 'raw:entangle.live' : 'raw:entangle';
            return `${attrName}="${esc}" data-rn-signal="${esc}"`;
          }
          case 'sdspa':
          case 'spa': {
            let wsPath = '/ws/live';
            if (args.trim()) {
              const s = String(this.evalExpr(args, scope) ?? '').trim();
              if (s) wsPath = s;
            }
            return `data-raw-spa="true" data-rawgo-live-ws="${bladeEscapeHtml(wsPath)}"`;
          }
          case 'spaOutlet':
          case 'outlet': {
            let outletName = 'main';
            if (args.trim()) {
              const s = String(this.evalExpr(args, scope) ?? '').trim();
              if (s) outletName = s;
            }
            return `data-raw-spa-outlet="${bladeEscapeHtml(outletName)}"`;
          }
          case 'navigate': {
            let mode = '';
            if (args.trim()) {
              mode = String(this.evalExpr(args, scope) ?? '').trim().toLowerCase();
            }
            if (mode === 'hover' || mode === 'prefetch') return 'raw:navigate.hover';
            if (mode === 'replace') return 'raw:navigate.replace';
            return 'raw:navigate';
          }
          case 'prefetch':
            return 'raw:prefetch';
          case 'php':
          case 'do': {
            let code = '';
            if (node.hasArgs && args.trim()) {
              code = args;
            } else if (node.children && node.children.length > 0) {
              code = node.children.map((c) => c.value || '').join('');
            }
            if (code) {
              const stmts = code.split(';');
              for (let i = 0; i < stmts.length; i++) {
                const st = stmts[i].trim();
                if (st) this.evalStatement(st, scope);
              }
            }
            return '';
          }
          default: {
            if (engine.directives.has(name)) {
              const fn = engine.directives.get(name);
              return String(fn(args, (expr) => this.evalExpr(expr, scope)) ?? '');
            }
            return '';
          }
        }
      },

      evalForeach(node, scope, isForelse) {
        const spec = node._foreach || parseForeachSpec(node.args);
        if (!spec) return '';
        const listVal = this.evalCompiled(spec.listExpr, scope);
        const isArr = Array.isArray(listVal);
        const entries = isArr ? null : bladeToEntries(listVal);
        const total = isArr ? listVal.length : entries.length;
        if (total === 0) {
          return isForelse ? this.evalNodes(node.emptyChildren, scope) : '';
        }
        const { keyVar, valVar } = spec;
        const parentLoop = scope.getValOrUndefined('loop');
        let depth = 1;
        if (parentLoop && typeof parentLoop === 'object' && typeof parentLoop.depth === 'number') {
          depth = parentLoop.depth + 1;
        }
        const loopScope = new BladeScope(scope, null);
        loopScope._trackLoopExtra = true;
        loopScope._loopK1 = keyVar;
        loopScope._loopK2 = valVar;
        loopScope._hasLoopExtra = false;
        const loopMeta = {
          index: 0,
          iteration: 1,
          remaining: total - 1,
          count: total,
          first: true,
          last: total === 1,
          even: false,
          odd: true,
          depth,
          parent: parentLoop || null,
        };
        loopScope.setLocalClean('loop', loopMeta);
        let out = '';
        for (let idx = 0; idx < total; idx++) {
          if (idx > 0 && loopScope._hasLoopExtra) {
            for (const k in loopScope.vars) {
              if (k !== 'loop' && k !== keyVar && k !== valVar) {
                delete loopScope.vars[k];
              }
            }
            loopScope._hasLoopExtra = false;
          }
          if (isArr) {
            if (keyVar) loopScope.setLocalClean(keyVar, idx);
            if (valVar) loopScope.setLocalClean(valVar, listVal[idx]);
          } else {
            const entry = entries[idx];
            if (keyVar) loopScope.setLocalClean(keyVar, entry.key);
            if (valVar) loopScope.setLocalClean(valVar, entry.val);
          }
          loopMeta.index = idx;
          loopMeta.iteration = idx + 1;
          loopMeta.remaining = total - idx - 1;
          loopMeta.first = idx === 0;
          loopMeta.last = idx === total - 1;
          loopMeta.even = (idx & 1) === 1;
          loopMeta.odd = (idx & 1) === 0;
          out += this.evalLoopBody(node.children, loopScope);
          const action = this._loopAction;
          this._loopAction = '';
          if (action === 'break') break;
        }
        return out;
      },

      evalFor(node, scope) {
        const parts = String(node.args ?? '').split(';');
        if (parts.length !== 3) return '';
        const forScope = new BladeScope(scope, null);
        this.evalStatement(parts[0], forScope);
        const condExpr = engine._getCompiledExpr(parts[1]);
        let out = '';
        for (let steps = 0; steps < 10000; steps++) {
          if (!bladeIsTruthy(this.evalCompiled(condExpr, forScope))) break;
          out += this.evalLoopBody(node.children, forScope);
          const action = this._loopAction;
          this._loopAction = '';
          if (action === 'break') break;
          this.evalStatement(parts[2], forScope);
        }
        return out;
      },

      evalWhile(node, scope) {
        const condExpr = node._expr || engine._getCompiledExpr(node.args);
        let out = '';
        for (let steps = 0; steps < 10000; steps++) {
          if (!bladeIsTruthy(this.evalCompiled(condExpr, scope))) break;
          out += this.evalLoopBody(node.children, scope);
          const action = this._loopAction;
          this._loopAction = '';
          if (action === 'break') break;
        }
        return out;
      },

      evalLoopBody(nodes, scope) {
        this._loopAction = '';
        if (!nodes || nodes.length === 0) return '';
        let text = '';
        for (let i = 0; i < nodes.length; i++) {
          const n = nodes[i];
          if (n.type === 'directive' && (n.name === 'continue' || n.name === 'break')) {
            if (n.hasArgs && n.args.trim()) {
              if (!bladeIsTruthy(this.evalExpr(n.args, scope))) continue;
            }
            this._loopAction = n.name;
            return text;
          }
          text += this.evalNode(n, scope);
        }
        this._loopAction = '';
        return text;
      },

      branchHasBreak(nodes) {
        return (nodes || []).some((n) => n.type === 'directive' && n.name === 'break');
      },

      resolveSectionOrYield(secName, parentContent, scope) {
        const cs = scope.getValOrUndefined('__child_sections__');
        if (cs && typeof cs === 'object' && cs[secName]) {
          const childContent = String(cs[secName]);
          return childContent.replaceAll(PARENT_TOKEN, parentContent);
        }
        return parentContent;
      },

      hasSection(secName, scope) {
        const cs = scope.getValOrUndefined('__child_sections__');
        if (cs && typeof cs === 'object' && String(cs[secName] ?? '').trim() !== '') {
          return true;
        }
        return Boolean(this.sections && String(this.sections[secName] ?? '').trim() !== '');
      },

      includeView(viewName, extra, parentScope, ignoreMissing = false) {
        const src = engine.lookupView(viewName);
        if (src === null) {
          if (ignoreMissing) return '';
          throw new BladeDiagnosticError({
            code: DIAG_VIEW_NOT_FOUND,
            view: viewName,
            line: 1,
            column: 1,
            message: `included view "${viewName}" not found`,
          });
        }
        const childScope = new BladeScope(parentScope, extra);
        const ast = engine._getCompiledAST(src, viewName);
        return this.evalNodes(ast.children, childScope);
      },

      parsePropsPairs(raw) {
        let s = String(raw ?? '').trim();
        if ((s.startsWith('[') && s.endsWith(']')) || (s.startsWith('{') && s.endsWith('}'))) {
          s = s.slice(1, -1).trim();
        }
        const parts = splitTopLevelCSV(s);
        const out = [];
        for (const p of parts) {
          let delimIdx = findTopLevelToken(p, '=>');
          let delimLen = 2;
          if (delimIdx === -1) {
            delimIdx = findTopLevelToken(p, ':');
            delimLen = 1;
          }
          if (delimIdx === -1) {
            out.push({ keyExpr: p.replace(/^['"]|['"]$/g, ''), valExpr: 'true', staticKey: true });
            continue;
          }
          const rawK = p.slice(0, delimIdx).trim();
          const rawV = p.slice(delimIdx + delimLen).trim();
          const isStatic =
            (rawK.startsWith("'") && rawK.endsWith("'")) ||
            (rawK.startsWith('"') && rawK.endsWith('"')) ||
            /^[A-Za-z_][A-Za-z0-9_-]*$/.test(rawK);
          out.push({
            keyExpr: rawK.replace(/^['"]|['"]$/g, ''),
            valExpr: rawV,
            staticKey: isStatic,
          });
        }
        return out;
      },

      evalCallDirective(rawArgs, scope) {
        const s = String(rawArgs ?? '').trim();
        const pIdx = s.indexOf('(');
        let name = '';
        let argExprs = [];
        if (pIdx !== -1 && s.endsWith(')')) {
          name = s.slice(0, pIdx).trim().replace(/^['"$]+|['"$]+$/g, '');
          argExprs = splitTopLevelCSV(s.slice(pIdx + 1, -1));
        } else {
          const parts = splitTopLevelCSV(s);
          if (parts.length === 0) return '';
          name = String(this.evalExpr(parts[0], scope) ?? '').replace(/^\$/, '');
          argExprs = parts.slice(1);
        }
        const macro = this.macros ? this.macros[name] : null;
        if (!macro) return '';
        const mScope = new BladeScope(scope, null);
        for (let i = 0; i < macro.params.length; i++) {
          const val = i < argExprs.length ? this.evalExpr(argExprs[i], scope) : null;
          mScope.setLocalClean(macro.params[i], val);
        }
        return this.evalNodes(macro.children, mScope);
      },

      evalOrderedClassExpr(raw, scope) {
        const s = String(raw ?? '').trim();
        if ((s.startsWith('[') && s.endsWith(']')) || (s.startsWith('{') && s.endsWith('}'))) {
          const isBracket = s.startsWith('[');
          const parts = splitTopLevelCSV(s.slice(1, -1));
          const seen = new Set();
          const out = [];
          const addTokens = (tokens) => {
            for (let tokIdx = 0; tokIdx < tokens.length; tokIdx++) {
    const tok = tokens[tokIdx];
              if (!tok || seen.has(tok)) continue;
              seen.add(tok);
              out.push(tok);
            }
          };
          for (const p of parts) {
            let delimIdx = findTopLevelToken(p, '=>');
            let delimLen = 2;
            if (delimIdx === -1) {
              delimIdx = findTopLevelToken(p, ':');
              delimLen = 1;
            }
            if (delimIdx === -1) {
              addTokens(bladeNormClass(this.evalExpr(p, scope)));
              continue;
            }
            const rawKey = p.slice(0, delimIdx).trim();
            const rawVal = p.slice(delimIdx + delimLen).trim();
            let key = '';
            if ((rawKey.startsWith("'") && rawKey.endsWith("'")) || (rawKey.startsWith('"') && rawKey.endsWith('"'))) {
              key = unescapeBladeString(rawKey.slice(1, -1));
            } else if (!isBracket && /^[A-Za-z_][A-Za-z0-9_-]*$/.test(rawKey)) {
              key = rawKey;
            } else {
              key = String(this.evalExpr(rawKey, scope) ?? '');
            }
            if (bladeIsTruthy(this.evalExpr(rawVal, scope))) {
              addTokens(key.trim().split(/\s+/).filter(Boolean));
            }
          }
          return out.join(' ');
        }
        return bladeMergeClass(null, this.evalExpr(raw, scope));
      },

      evalOrderedStyleExpr(raw, scope) {
        const s = String(raw ?? '').trim();
        if ((s.startsWith('[') && s.endsWith(']')) || (s.startsWith('{') && s.endsWith('}'))) {
          const isBracket = s.startsWith('[');
          const parts = splitTopLevelCSV(s.slice(1, -1));
          const out = [];
          for (const p of parts) {
            let delimIdx = findTopLevelToken(p, '=>');
            let delimLen = 2;
            if (delimIdx === -1) {
              delimIdx = findTopLevelToken(p, ':');
              delimLen = 1;
            }
            if (delimIdx === -1) {
              out.push(...bladeNormStyle(this.evalExpr(p, scope)));
              continue;
            }
            const rawKey = p.slice(0, delimIdx).trim();
            const rawVal = p.slice(delimIdx + delimLen).trim();
            let key = '';
            if ((rawKey.startsWith("'") && rawKey.endsWith("'")) || (rawKey.startsWith('"') && rawKey.endsWith('"'))) {
              key = unescapeBladeString(rawKey.slice(1, -1));
            } else if (!isBracket && /^[A-Za-z_][A-Za-z0-9_-]*$/.test(rawKey)) {
              key = rawKey;
            } else {
              key = String(this.evalExpr(rawKey, scope) ?? '');
            }
            const val = this.evalExpr(rawVal, scope);
            if (!bladeIsTruthy(val)) continue;
            const cleanK = key.trim().replace(/;$/, '');
            if (val === true || cleanK.includes(':')) {
              out.push(cleanK);
            } else {
              out.push(`${cleanK}: ${val}`);
            }
          }
          return out.join('; ');
        }
        return bladeMergeStyle(null, this.evalExpr(raw, scope));
      },

      evalStatement(stmt, scope) {
        const s = String(stmt ?? '').trim();
        if (!s) return null;
        if (s.endsWith('++')) {
          const vName = s.slice(0, -2).trim().replace(/^\$/, '');
          const { value: cur } = scope.get(vName);
          const next = bladeToNumber(cur) + 1;
          scope.assign(vName, next);
          return next;
        }
        if (s.endsWith('--')) {
          const vName = s.slice(0, -2).trim().replace(/^\$/, '');
          const { value: cur } = scope.get(vName);
          const next = bladeToNumber(cur) - 1;
          scope.assign(vName, next);
          return next;
        }
        const eqIdx = findTopLevelToken(s, '=');
        if (eqIdx !== -1 && s[eqIdx + 1] !== '=' && s[eqIdx + 1] !== '>' && (eqIdx === 0 || !'!<>'.includes(s[eqIdx - 1]))) {
          const lhs = s.slice(0, eqIdx).trim().replace(/^\$/, '');
          const val = this.evalExpr(s.slice(eqIdx + 1), scope);
          scope.assign(lhs, val);
          return val;
        }
        return this.evalExpr(s, scope);
      },

      evalExpr(raw, scope) {
        if (!raw) return null;
        if (typeof raw === 'string') {
          return this.evalCompiled(engine._getCompiledExpr(raw), scope);
        }
        return this.evalCompiled(compileBladeExpr(String(raw)), scope);
      },

      resolveHead(cleanName, scope) {
        if (!cleanName) return null;
        if (cleanName === '__proto__' || cleanName === 'prototype' || cleanName === 'constructor') {
          throw new Error(`Forbidden property access: ${cleanName}`);
        }
        const keyHasUpper = hasUpperAscii(cleanName);
        let lowerClean = '';
        for (let s = scope; s !== null; s = s.parent) {
          const v = s.vars[cleanName];
          if (v !== undefined) return v;
          if (s._hasUpper || keyHasUpper) {
            if (!lowerClean) lowerClean = cleanName.toLowerCase();
            for (const k in s.vars) {
              if (k !== '__root__' && k.toLowerCase() === lowerClean) {
                const sv = s.vars[k];
                if (sv !== undefined) return sv;
              }
            }
          }
          const rootObj = s.vars.__root__;
          if (rootObj && typeof rootObj === 'object' && rootObj.Data) {
            const sub = bladeLookupPropClean(rootObj.Data, cleanName);
            if (sub !== undefined && sub !== null) return sub;
          }
        }
        for (let s = scope; s !== null; s = s.parent) {
          const rootVal = s.vars.__root__;
          if (rootVal !== undefined) {
            if (rootVal !== null) return bladeLookupPropClean(rootVal, cleanName);
            return null;
          }
        }
        return null;
      },

      evalCompiled(expr, scope) {
        if (!expr) return null;
        switch (expr.op) {
          case 'lit':
            return expr.v;
          case 'var':
            return this.resolveHead(expr.name, scope);
          case 'prop1': {
            const h = this.resolveHead(expr.head, scope);
            return h === null || h === undefined ? null : bladeLookupPropClean(h, expr.p1);
          }
          case 'prop2': {
            const h = this.resolveHead(expr.head, scope);
            if (h === null || h === undefined) return null;
            const p1 = bladeLookupPropClean(h, expr.p1);
            return p1 === null || p1 === undefined ? null : bladeLookupPropClean(p1, expr.p2);
          }
          case 'root': {
            for (let s = scope; s !== null; s = s.parent) {
              if (s.vars.__root__ !== undefined) return s.vars.__root__;
            }
            return null;
          }
          case 'ternary':
            return bladeIsTruthy(this.evalCompiled(expr.c, scope))
              ? this.evalCompiled(expr.t, scope)
              : this.evalCompiled(expr.f, scope);
          case 'nullish': {
            const lhs = this.evalCompiled(expr.l, scope);
            if (lhs !== null && lhs !== undefined && lhs !== '') return lhs;
            return this.evalCompiled(expr.r, scope);
          }
          case 'or':
            return bladeIsTruthy(this.evalCompiled(expr.l, scope)) || bladeIsTruthy(this.evalCompiled(expr.r, scope));
          case 'and':
            return bladeIsTruthy(this.evalCompiled(expr.l, scope)) && bladeIsTruthy(this.evalCompiled(expr.r, scope));
          case 'bitor': {
            const lhs = bladeToNumber(this.evalCompiled(expr.l, scope));
            const rhs = bladeToNumber(this.evalCompiled(expr.r, scope));
            return Math.trunc(lhs) | Math.trunc(rhs);
          }
          case 'cmp': {
            const lhs = this.evalCompiled(expr.l, scope);
            const rhs = this.evalCompiled(expr.r, scope);
            switch (expr.cmp) {
              case '===':
              case '==':
                return bladeLooseEqual(lhs, rhs);
              case '!==':
              case '!=':
                return !bladeLooseEqual(lhs, rhs);
              case '<':
                return bladeCompare(lhs, rhs) < 0;
              case '<=':
                return bladeCompare(lhs, rhs) <= 0;
              case '>':
                return bladeCompare(lhs, rhs) > 0;
              case '>=':
                return bladeCompare(lhs, rhs) >= 0;
            }
            return false;
          }
          case 'add': {
            const lhs = this.evalCompiled(expr.l, scope);
            const rhs = this.evalCompiled(expr.r, scope);
            if (expr.sub === '+') {
              if (typeof lhs === 'string' || typeof rhs === 'string') {
                return bladeRawString(lhs) + bladeRawString(rhs);
              }
              const biL = tryExtractBigInt(lhs);
              const biR = tryExtractBigInt(rhs);
              if (biL !== null && biR !== null && (typeof lhs === 'bigint' || typeof rhs === 'bigint')) {
                return biL + biR;
              }
              return bladeToNumber(lhs) + bladeToNumber(rhs);
            }
            const biL = tryExtractBigInt(lhs);
            const biR = tryExtractBigInt(rhs);
            if (biL !== null && biR !== null && (typeof lhs === 'bigint' || typeof rhs === 'bigint')) {
              return biL - biR;
            }
            return bladeToNumber(lhs) - bladeToNumber(rhs);
          }
          case 'mul': {
            const lhs = this.evalCompiled(expr.l, scope);
            const rhs = this.evalCompiled(expr.r, scope);
            const biL = tryExtractBigInt(lhs);
            const biR = tryExtractBigInt(rhs);
            if (biL !== null && biR !== null && (typeof lhs === 'bigint' || typeof rhs === 'bigint')) {
              if (expr.sub === '*') return biL * biR;
              if (expr.sub === '/') return biR === 0n ? 0n : biL / biR;
              if (expr.sub === '%') return biR === 0n ? 0n : biL % biR;
            }
            const lf = bladeToNumber(lhs);
            const rf = bladeToNumber(rhs);
            if (expr.sub === '*') return lf * rf;
            if (expr.sub === '/') return rf === 0 ? 0 : lf / rf;
            if (expr.sub === '%') return Math.trunc(rf) === 0 ? 0 : Math.trunc(lf) % Math.trunc(rf);
            return 0;
          }
          case 'not':
            return !bladeIsTruthy(this.evalCompiled(expr.a, scope));
          case 'neg': {
            const innerVal = this.evalCompiled(expr.a, scope);
            if (typeof innerVal === 'bigint') return -innerVal;
            return -bladeToNumber(innerVal);
          }
          case 'arr':
            return this.evalArrayOrMapLiteral(expr.inner, scope, expr.bracket);
          case 'steps':
            return this.evalSteps(expr.steps, scope);
        }
        return null;
      },

      evalArrayOrMapLiteral(inner, scope, isBracket) {
        const parts = splitTopLevelCSV(inner);
        if (parts.length === 0) return isBracket ? [] : {};
        let hasAssoc = !isBracket;
        for (const p of parts) {
          if (findTopLevelToken(p, '=>') !== -1 || findTopLevelToken(p, ':') !== -1) {
            hasAssoc = true;
            break;
          }
        }
        if (!hasAssoc) {
          return parts.map((p) => this.evalExpr(p, scope));
        }
        const out = Object.create(null);
        for (const p of parts) {
          let delimIdx = findTopLevelToken(p, '=>');
          let delimLen = 2;
          if (delimIdx === -1) {
            delimIdx = findTopLevelToken(p, ':');
            delimLen = 1;
          }
          if (delimIdx === -1) {
            const v = this.evalExpr(p, scope);
            out[String(v ?? '')] = true;
            continue;
          }
          const rawKey = p.slice(0, delimIdx).trim();
          const rawVal = p.slice(delimIdx + delimLen).trim();
          let key = '';
          if ((rawKey.startsWith("'") && rawKey.endsWith("'")) || (rawKey.startsWith('"') && rawKey.endsWith('"'))) {
            key = unescapeBladeString(rawKey.slice(1, -1));
          } else if (!isBracket && /^[A-Za-z_][A-Za-z0-9_-]*$/.test(rawKey)) {
            key = rawKey;
          } else {
            key = String(this.evalExpr(rawKey, scope) ?? '');
          }
          out[key] = this.evalExpr(rawVal, scope);
        }
        return out;
      },

      evalSteps(steps, scope) {
        if (!steps || steps.length === 0) return null;
        if (steps.length >= 2 && steps[0].kind === 'prop' && steps[1].kind === 'call') {
          let cur = this.evalBuiltinOrCustomFunc(steps[0].name, steps[1].args, scope);
          for (let i = 2; i < steps.length; i++) {
            cur = this.applyStep(cur, steps[i], scope);
          }
          return cur;
        }

        let cur = this.resolveHead(steps[0].name, scope);

        for (let i = 1; i < steps.length; i++) {
          if (cur === null || cur === undefined) return null;
          if (i + 1 < steps.length && steps[i].kind === 'prop' && steps[i + 1].kind === 'call') {
            cur = this.invokeMethod(cur, steps[i].name, steps[i + 1].args, scope);
            i++;
            continue;
          }
          cur = this.applyStep(cur, steps[i], scope);
        }
        return cur;
      },

      applyStep(cur, step, scope) {
        if (cur === null || cur === undefined) return null;
        if (step.kind === 'prop') return bladeLookupPropClean(cur, step.name);
        if (step.kind === 'index') {
          const idxVal = step._expr ? this.evalCompiled(step._expr, scope) : this.evalExpr(step.args, scope);
          return bladeLookupIndex(cur, idxVal);
        }
        if (step.kind === 'call' && typeof cur === 'function') {
          const args = splitTopLevelCSV(step.args).map((a) => this.evalExpr(a, scope));
          return cur(...args);
        }
        return null;
      },

      invokeMethod(target, methodName, rawArgs, scope) {
        if (FORBIDDEN_PROPS.has(methodName)) {
          throw new Error(`Forbidden method invocation: ${methodName}`);
        }
        const args = splitTopLevelCSV(rawArgs).map((a) => this.evalExpr(a, scope));
        if (target instanceof AttributesBag) {
          const m = methodName.toLowerCase();
          if (m === 'merge') return target.merge(args[0] || {});
          if (m === 'class') return target.class(args[0]);
          if (m === 'style') return target.style(args[0]);
          if (m === 'only') return target.only(...args);
          if (m === 'except') return target.except(...args);
          if (m === 'has') return target.has(String(args[0] ?? ''));
          if (m === 'get') return target.get(String(args[0] ?? ''), args[1]);
        }
        if (target instanceof SlotsBag) {
          const m = methodName.toLowerCase();
          if (m === 'has') return target.has(String(args[0] ?? ''));
          if (m === 'any') return target.any();
          if (m === 'get') return target.get(String(args[0] ?? ''), String(args[1] ?? ''));
        }
        if (typeof target?.[methodName] === 'function') {
          return target[methodName](...args);
        }
        for (const k of Object.keys(target || {})) {
          if (k.toLowerCase() === methodName.toLowerCase() && typeof target[k] === 'function') {
            return target[k](...args);
          }
        }
        return bladeLookupProp(target, methodName);
      },

      evalBuiltinOrCustomFunc(name, rawArgs, scope) {
        const argExprs = splitTopLevelCSV(rawArgs);
        const evalArg = (idx) => (idx < argExprs.length ? this.evalExpr(argExprs[idx], scope) : null);

        switch (name) {
          case 'asset': {
            const p = String(evalArg(0) ?? '');
            if (p.startsWith('/')) return p;
            return `${engine.assetPrefix.replace(/\/$/, '')}/${p}`;
          }
          case 'old':
          case 'oldValue': {
            if (argExprs.length >= 3) {
              return this.oldValue(String(evalArg(1) ?? ''), String(evalArg(2) ?? ''), scope);
            }
            if (argExprs.length >= 2) {
              return this.oldValue(String(evalArg(0) ?? ''), String(evalArg(1) ?? ''), scope);
            }
            return this.oldValue(String(evalArg(0) ?? ''), '', scope);
          }
          case 'hasError':
          case 'error': {
            const fieldIdx = argExprs.length >= 2 ? 1 : 0;
            return this.fieldError(String(evalArg(fieldIdx) ?? ''), scope) !== null;
          }
          case 'fieldError':
          case 'getError': {
            const fieldIdx = argExprs.length >= 2 ? 1 : 0;
            return this.fieldError(String(evalArg(fieldIdx) ?? ''), scope) ?? '';
          }
          case 'ariaInvalid': {
            const fieldIdx = argExprs.length >= 2 ? 1 : 0;
            if (this.fieldError(String(evalArg(fieldIdx) ?? ''), scope) !== null) {
              return new SafeHTML('aria-invalid="true"');
            }
            return new SafeHTML('');
          }
          case 'entangle': {
            const field = String(evalArg(0) ?? '').trim();
            if (!field) return new SafeHTML('');
            const isLive = argExprs.length >= 2 && bladeIsTruthy(evalArg(1));
            const esc = bladeEscapeHtml(field);
            const attrName = isLive ? 'raw:entangle.live' : 'raw:entangle';
            return new SafeHTML(`${attrName}="${esc}" data-rn-signal="${esc}"`);
          }
          case 'csrfToken':
          case 'csrf_token':
            return this.csrfToken(scope);
          case 'csrfField':
          case 'csrf_field': {
            let tok = this.csrfToken(scope);
            if (argExprs.length >= 1) {
              const s = String(evalArg(0) ?? '');
              if (s) tok = s;
            }
            return new SafeHTML(`<input type="hidden" name="_csrf" value="${bladeEscapeHtml(tok)}">`);
          }
          case 'methodField':
          case 'method_field': {
            const m = String(evalArg(0) ?? 'POST').trim().toUpperCase();
            return new SafeHTML(`<input type="hidden" name="_method" value="${bladeEscapeHtml(m)}">`);
          }
          case 'count':
          case 'len':
          case 'length': {
            const v0 = evalArg(0);
            if (Array.isArray(v0)) return v0.length;
            return bladeToEntries(v0).length;
          }
          case 'empty':
          case 'isEmpty':
            return bladeIsEmpty(evalArg(0));
          case 'isset': {
            const v = evalArg(0);
            return v !== null && v !== undefined;
          }
          case 'upper':
          case 'strtoupper':
            return String(evalArg(0) ?? '').toUpperCase();
          case 'lower':
          case 'strtolower':
            return String(evalArg(0) ?? '').toLowerCase();
          case 'ucfirst':
          case 'capitalize': {
            const s = String(evalArg(0) ?? '');
            return s ? s[0].toUpperCase() + s.slice(1) : '';
          }
          case 'trim':
            return String(evalArg(0) ?? '').trim();
          case 'join':
          case 'implode': {
            const v0 = evalArg(0);
            const sep = argExprs.length >= 2 ? String(evalArg(1) ?? '') : '';
            if (Array.isArray(v0)) return v0.map((x) => String(x ?? '')).join(sep);
            const entries = bladeToEntries(v0);
            return entries.map((e) => String(e.val ?? '')).join(sep);
          }
          case 'json':
            return new SafeHTML(bladeSafeJson(evalArg(0)));
          case 'safeHtml':
          case 'raw':
            return new SafeHTML(bladeRawString(evalArg(0)));
          case 'markdown': {
            const trusted = argExprs.length >= 2 && bladeIsTruthy(evalArg(1));
            return new SafeHTML(renderMarkdownHtml(bladeRawString(evalArg(0)), { trusted }));
          }
          case 'markdownInline': {
            const trusted = argExprs.length >= 2 && bladeIsTruthy(evalArg(1));
            return new SafeHTML(renderMarkdownInline(bladeRawString(evalArg(0)), { trusted }));
          }
          case 'markdownText':
            return renderMarkdownText(bladeRawString(evalArg(0)));
          case 'formatMoney': {
            const v0 = evalArg(0);
            if (v0 instanceof PortableMoney) return v0.format();
            const p = formatPortableValue(v0);
            if (p.handled) return p.formatted;
            const currency = argExprs.length >= 2 ? String(evalArg(1) ?? '') : '';
            const scale = argExprs.length >= 3 ? Number(evalArg(2) ?? 2) : 2;
            const pm = new PortableMoney({ amountMinor: v0 ?? 0, currency, scale });
            return pm.format();
          }
        }

        const cleanName = stripLeadingDollar(name);
        if (this.macros && this.macros[cleanName]) {
          const macro = this.macros[cleanName];
          const mScope = new BladeScope(scope, null);
          for (let i = 0; i < macro.params.length; i++) {
            mScope.setLocalClean(macro.params[i], i < argExprs.length ? evalArg(i) : null);
          }
          return new SafeHTML(this.evalNodes(macro.children, mScope));
        }

        if (engine.funcs.has(name)) {
          const fn = engine.funcs.get(name);
          const args = argExprs.map((_, i) => evalArg(i));
          return fn(...args);
        }

        return null;
      },

      csrfToken(scope) {
        for (const k of ['CSRFToken', 'csrf_token', '_token', '_csrf']) {
          const { value, found } = scope.get(k);
          if (found && value) return String(value);
        }
        return '';
      },

      isAuthenticated(scope) {
        for (const k of ['User', 'user', 'auth']) {
          const { value, found } = scope.get(k);
          if (found && bladeIsTruthy(value)) return true;
        }
        return false;
      },

      fieldError(field, scope) {
        for (const k of ['Errors', 'errors']) {
          const { value, found } = scope.get(k);
          if (!found || !value || typeof value !== 'object') continue;
          const entry = value[field];
          if (Array.isArray(entry) && entry.length > 0) return String(entry[0]);
          if (typeof entry === 'string' && entry !== '') return entry;
        }
        const { value: envObj } = scope.get('__env');
        if (envObj && typeof envObj.hasError === 'function' && envObj.hasError(field)) {
          return typeof envObj.getError === 'function' ? String(envObj.getError(field) ?? '') : 'Invalid';
        }
        return null;
      },

      oldValue(field, fallback, scope) {
        for (const k of ['Old', 'old']) {
          const { value, found } = scope.get(k);
          if (!found || !value || typeof value !== 'object') continue;
          if (Object.prototype.hasOwnProperty.call(value, field) && value[field] !== null && value[field] !== undefined) {
            return String(value[field]);
          }
          if (field.includes('.')) {
            let cur = value;
            for (const part of field.split('.')) {
              cur = cur && typeof cur === 'object' ? cur[part] : undefined;
            }
            if (cur !== null && cur !== undefined) return String(cur);
          }
        }
        return fallback;
      },
    };
    return env;
  }
}

function findTagClosingBracket(s, start) {
  let quote = '';
  for (let i = start + 1; i < s.length; i++) {
    const ch = s[i];
    if (quote) {
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }
    if (ch === '>') return i;
  }
  return -1;
}

function unescapeHtmlEntities(str) {
  const s = typeof str === 'string' ? str : String(str ?? '');
  if (s.indexOf('&') === -1) return s;
  return s
    .replace(/&#34;/g, '"')
    .replace(/&quot;/g, '"')
    .replace(/&#0?39;/g, "'")
    .replace(/&apos;/g, "'")
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&amp;/g, '&');
}

function normalizeEntities(str) {
  const s = typeof str === 'string' ? str : String(str ?? '');
  if (
    s.indexOf('&') === -1 &&
    s.indexOf('<') === -1 &&
    s.indexOf('>') === -1 &&
    s.indexOf('"') === -1 &&
    s.indexOf("'") === -1
  ) {
    return s;
  }
  return bladeEscapeHtml(unescapeHtmlEntities(s));
}

function normalizeHTMLTag(rawTag) {
  let inner = rawTag.slice(1, -1).trim();
  if (inner.toUpperCase().startsWith('!DOCTYPE')) {
    return { norm: '<!DOCTYPE html>', tagName: '!doctype', isClose: false, isSelfClose: true };
  }
  if (inner.startsWith('/')) {
    const tagName = inner.slice(1).trim().toLowerCase();
    return { norm: `</${tagName}>`, tagName, isClose: true, isSelfClose: false };
  }
  let isSelfClose = false;
  if (inner.endsWith('/')) {
    isSelfClose = true;
    inner = inner.slice(0, -1).trim();
  }
  let idx = 0;
  while (idx < inner.length && !/\s/.test(inner[idx])) idx++;
  const tagName = inner.slice(0, idx).toLowerCase();
  const attrPart = inner.slice(idx).trim();
  if (!attrPart) {
    return { norm: `<${tagName}>`, tagName, isClose: false, isSelfClose };
  }

  const attrs = [];
  let pos = 0;
  while (pos < attrPart.length) {
    while (pos < attrPart.length && /\s/.test(attrPart[pos])) pos++;
    if (pos >= attrPart.length) break;
    const nameStart = pos;
    while (pos < attrPart.length && !/[\s=]/.test(attrPart[pos])) pos++;
    const aName = attrPart.slice(nameStart, pos).toLowerCase();
    if (!aName) break;
    while (pos < attrPart.length && /\s/.test(attrPart[pos])) pos++;
    let hasEq = false;
    let aVal = '';
    if (pos < attrPart.length && attrPart[pos] === '=') {
      hasEq = true;
      pos++;
      while (pos < attrPart.length && /\s/.test(attrPart[pos])) pos++;
      if (pos < attrPart.length && (attrPart[pos] === '"' || attrPart[pos] === "'")) {
        const q = attrPart[pos++];
        const vStart = pos;
        while (pos < attrPart.length && attrPart[pos] !== q) pos++;
        aVal = attrPart.slice(vStart, pos);
        if (pos < attrPart.length) pos++;
      } else {
        const vStart = pos;
        while (pos < attrPart.length && !/\s/.test(attrPart[pos])) pos++;
        aVal = attrPart.slice(vStart, pos);
      }
    }
    if (BOOLEAN_HTML_ATTRS.has(aName)) {
      if (!hasEq || aVal === '' || aVal.toLowerCase() === aName || aVal.toLowerCase() === 'true') {
        attrs.push({ name: aName, isBln: true, val: '' });
        continue;
      }
    }
    if (aName === 'class') {
      aVal = aVal.trim().split(/\s+/).filter(Boolean).join(' ');
    } else if (aName === 'style') {
      aVal = aVal
        .split(';')
        .map((s) => s.trim())
        .filter(Boolean)
        .join('; ');
    }
    attrs.push({ name: aName, isBln: false, val: normalizeEntities(aVal) });
  }

  attrs.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  let tagOut = `<${tagName}`;
  for (const a of attrs) {
    if (a.isBln) tagOut += ` ${a.name}`;
    else tagOut += ` ${a.name}="${a.val}"`;
  }
  tagOut += '>';
  return { norm: tagOut, tagName, isClose: false, isSelfClose };
}

export function normalizeViewHtml(inputStr) {
  const input = String(inputStr ?? '');
  let out = '';
  let inPreDepth = 0;
  let i = 0;
  const n = input.length;

  while (i < n) {
    if (input.startsWith('<!--', i)) {
      const end = input.indexOf('-->', i + 4);
      if (end === -1) break;
      i = end + 3;
      continue;
    }
    if (input[i] === '<') {
      const tagEnd = findTagClosingBracket(input, i);
      if (tagEnd === -1) {
        out += input[i++];
        continue;
      }
      const rawTag = input.slice(i, tagEnd + 1);
      const { norm, tagName, isClose, isSelfClose } = normalizeHTMLTag(rawTag);
      if (PREFORMATTED_TAGS.has(tagName)) {
        if (isClose) {
          if (inPreDepth > 0) inPreDepth--;
        } else if (!isSelfClose) {
          inPreDepth++;
        }
      }
      out += norm;
      i = tagEnd + 1;
      continue;
    }
    const textStart = i;
    while (i < n && input[i] !== '<') i++;
    const rawText = input.slice(textStart, i);
    if (inPreDepth > 0) {
      out += normalizeEntities(rawText);
    } else {
      const collapsed = rawText.trim().split(/\s+/).filter(Boolean).join(' ');
      if (collapsed) out += normalizeEntities(collapsed);
    }
  }
  return out.trim();
}

const ACTIVE_HYDRATIONS = new WeakMap();

const DOC_MORPH_TEMPLATES = new WeakMap();

function morphNodeInPlace(existingParent, targetHtml, doc) {
  if (!existingParent || !doc) return;
  let template = DOC_MORPH_TEMPLATES.get(doc);
  if (!template) {
    template = doc.createElement('template');
    DOC_MORPH_TEMPLATES.set(doc, template);
  }
  template.innerHTML = targetHtml;
  patchChildNodes(existingParent, template.content, doc);
}

function isNonEmptyText(s) {
  if (!s) return false;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c !== 32 && c !== 10 && c !== 13 && c !== 9) return true;
  }
  return false;
}

function isCollapsibleWhitespaceTextNode(node, parentIsPre) {
  if (parentIsPre || !node || node.nodeType !== 3) return false;
  return !isNonEmptyText(node.textContent);
}

function patchChildNodes(liveParent, nextParent, doc) {
  const liveRaw = liveParent.childNodes;
  const nextRaw = nextParent.childNodes;
  const liveRawLen = liveRaw ? liveRaw.length : 0;
  const nextRawLen = nextRaw ? nextRaw.length : 0;
  if (liveRawLen === 0 && nextRawLen === 0) return;

  let stripWs = false;
  for (let i = 0; i < liveRawLen; i++) {
    if (liveRaw[i].nodeType === 1) {
      stripWs = true;
      break;
    }
  }
  if (!stripWs) {
    for (let i = 0; i < nextRawLen; i++) {
      if (nextRaw[i].nodeType === 1) {
        stripWs = true;
        break;
      }
    }
  }

  const liveParentPre = stripWs && liveParent.tagName ? PREFORMATTED_TAGS.has(liveParent.tagName.toLowerCase()) : false;
  const nextParentPre = stripWs && nextParent.tagName ? PREFORMATTED_TAGS.has(nextParent.tagName.toLowerCase()) : false;

  const liveChildren = [];
  for (let i = 0; i < liveRawLen; i++) {
    const n = liveRaw[i];
    if (n.nodeType !== 8 && !(stripWs && isCollapsibleWhitespaceTextNode(n, liveParentPre))) {
      liveChildren.push(n);
    }
  }
  const nextChildren = [];
  for (let i = 0; i < nextRawLen; i++) {
    const n = nextRaw[i];
    if (n.nodeType !== 8 && !(stripWs && isCollapsibleWhitespaceTextNode(n, nextParentPre))) {
      nextChildren.push(n);
    }
  }

  const liveLen = liveChildren.length;
  const nextLen = nextChildren.length;
  const max = liveLen > nextLen ? liveLen : nextLen;
  for (let i = 0; i < max; i++) {
    const liveNode = i < liveLen ? liveChildren[i] : null;
    const nextNode = i < nextLen ? nextChildren[i] : null;
    if (!nextNode) {
      if (liveNode && liveNode.parentNode === liveParent) {
        liveParent.removeChild(liveNode);
      }
      continue;
    }
    if (!liveNode) {
      liveParent.appendChild(nextNode);
      continue;
    }
    patchSingleNode(liveParent, liveNode, nextNode, doc);
  }
}

function patchSingleNode(parent, liveNode, nextNode, doc) {
  if (liveNode.nodeType !== nextNode.nodeType) {
    parent.replaceChild(nextNode, liveNode);
    return;
  }
  if (liveNode.nodeType === 3) {
    const nt = nextNode.textContent;
    if (liveNode.textContent !== nt) {
      liveNode.textContent = nt;
    }
    return;
  }
  if (liveNode.nodeType === 1) {
    if (liveNode.tagName !== nextNode.tagName) {
      parent.replaceChild(nextNode, liveNode);
      return;
    }
    // Sync attributes without replacing element identity or allocating Maps
    const liveAttrs = liveNode.attributes;
    const nextAttrs = nextNode.attributes;
    const hasNextAttrFn = typeof nextNode.hasAttribute === 'function';
    if (hasNextAttrFn) {
      if (liveAttrs) {
        for (let i = liveAttrs.length - 1; i >= 0; i--) {
          const name = liveAttrs[i].name;
          if (!nextNode.hasAttribute(name)) {
            liveNode.removeAttribute(name);
          }
        }
      }
      if (nextAttrs) {
        for (let i = 0; i < nextAttrs.length; i++) {
          const a = nextAttrs[i];
          if (liveNode.getAttribute(a.name) !== a.value) {
            liveNode.setAttribute(a.name, a.value);
          }
        }
      }
    } else {
      const nextMap = new Map(Array.from(nextAttrs || []).map((a) => [a.name, a.value]));
      for (const a of Array.from(liveAttrs || [])) {
        if (!nextMap.has(a.name)) liveNode.removeAttribute(a.name);
      }
      for (const [k, v] of nextMap.entries()) {
        if (liveNode.getAttribute(k) !== v) liveNode.setAttribute(k, v);
      }
    }

    // Preserve active focus and dirty form input values
    const isFocused = doc.activeElement === liveNode;
    const tag = liveNode.tagName.toLowerCase();
    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      const hasValueAttr = hasNextAttrFn
        ? nextNode.hasAttribute('value')
        : nextNode.getAttribute?.('value') !== null && nextNode.getAttribute?.('value') !== undefined;
      if (!isFocused && hasValueAttr) {
        const nextVal = nextNode.getAttribute('value');
        if (liveNode.value !== nextVal) {
          liveNode.value = nextVal;
        }
      }
      if (tag === 'input' && (liveNode.type === 'checkbox' || liveNode.type === 'radio')) {
        liveNode.checked = hasNextAttrFn
          ? nextNode.hasAttribute('checked')
          : nextNode.getAttribute?.('checked') !== null && nextNode.getAttribute?.('checked') !== undefined;
      }
      if (tag === 'textarea' && !isFocused) {
        const nextText = nextNode.textContent || '';
        if (liveNode.value !== nextText) liveNode.value = nextText;
      }
      if (tag !== 'select') return;
    }

    patchChildNodes(liveNode, nextNode, doc);
  }
}

export function hydrateIsomorphicView(options = {}) {
  const {
    root,
    artifact,
    template: inlineTemplate,
    view: viewNameOpt,
    state: initialStateOpt = {},
    expectedRevision,
    engine: engineOpt,
    document: docOpt,
    onRevisionMismatch,
    onMismatchRecovery,
  } = options;

  const doc = docOpt || (typeof document !== 'undefined' ? document : null);
  if (!root) {
    throw new Error('hydrateIsomorphicView requires a target root element');
  }

  // If root already has an active hydration instance, dispose it cleanly first
  if (ACTIVE_HYDRATIONS.has(root)) {
    ACTIVE_HYDRATIONS.get(root).dispose();
  }

  const revision = artifact?.revision || options.revision || '';
  if (expectedRevision && revision && expectedRevision !== revision) {
    const err = new BladeDiagnosticError({
      code: DIAG_REVISION_MISMATCH,
      view: artifact?.view || viewNameOpt || 'inline',
      line: 1,
      column: 1,
      message: `expected view revision "${expectedRevision}" but received "${revision}"`,
    });
    if (typeof onRevisionMismatch === 'function') {
      onRevisionMismatch(err);
    }
    throw err;
  }

  const engine = engineOpt instanceof IsomorphicBladeEngine ? engineOpt : new IsomorphicBladeEngine();
  if (artifact) {
    engine.loadArtifact(artifact);
  }

  const viewId = artifact?.view || viewNameOpt || root.getAttribute?.('data-rawgo-shared-view') || 'inline';
  const tplSource = artifact?.template ?? inlineTemplate ?? engine.lookupView(viewId) ?? '';

  const mergedInitialState = {
    ...(revivePortableState(artifact?.state) || {}),
    ...(revivePortableState(initialStateOpt) || {}),
  };

  // Reconcile pre-hydration user input from form controls inside root or bound form
  const formRoot = options.formRoot || options.form || root;
  const bindFormNames = options.bindFormNames ?? Boolean(options.formRoot || options.form);
  if (formRoot && typeof formRoot.querySelectorAll === 'function') {
    const controls = formRoot.querySelectorAll('input, textarea, select');
    for (const ctrl of controls) {
      const key =
        ctrl.getAttribute?.('r-model') ||
        ctrl.getAttribute?.('data-rawgo-field') ||
        ctrl.getAttribute?.('name');
      if (!key || key === '_csrf' || key === '_method') continue;
      if (ctrl.type === 'checkbox') {
        mergedInitialState[key] = Boolean(ctrl.checked);
      } else if (ctrl.type === 'radio') {
        if (ctrl.checked) mergedInitialState[key] = ctrl.value;
      } else if (ctrl.value !== undefined && ctrl.value !== '' && Object.prototype.hasOwnProperty.call(mergedInitialState, key)) {
        mergedInitialState[key] = ctrl.value;
      }
    }
  }

  const signals = Object.create(null);
  const signalKeys = [];
  const keysRevision = signal(0);
  for (const k in mergedInitialState) {
    if (Object.prototype.hasOwnProperty.call(mergedInitialState, k)) {
      signals[k] = signal(mergedInitialState[k]);
      signalKeys.push(k);
    }
  }

  const getSnapshot = () => {
    keysRevision.value;
    const snap = Object.create(null);
    for (let i = 0; i < signalKeys.length; i++) {
      const k = signalKeys[i];
      snap[k] = signals[k].value;
    }
    return snap;
  };

  const stateProxy = new Proxy(Object.create(null), {
    get(_, prop) {
      if (typeof prop !== 'string') return undefined;
      if (Object.prototype.hasOwnProperty.call(signals, prop)) {
        return signals[prop].value;
      }
      return undefined;
    },
    set(_, prop, val) {
      if (typeof prop !== 'string') return false;
      if (!Object.prototype.hasOwnProperty.call(signals, prop)) {
        signals[prop] = signal(val);
        signalKeys.push(prop);
        keysRevision.value += 1;
      } else {
        signals[prop].value = val;
      }
      return true;
    },
  });

  const setState = (patch = {}) => {
    batch(() => {
      let addedKey = false;
      if (patch) {
        for (const k in patch) {
          if (!Object.prototype.hasOwnProperty.call(patch, k)) continue;
          const v = patch[k];
          if (!Object.prototype.hasOwnProperty.call(signals, k)) {
            signals[k] = signal(v);
            signalKeys.push(k);
            addedKey = true;
          } else {
            signals[k].value = v;
          }
        }
      }
      if (addedKey) {
        keysRevision.value += 1;
      }
    });
  };

  const cleanups = [];
  let disposed = false;
  let initialHydrationPass = true;
  let directiveCleanup = null;

  const renderAndSync = () => {
    if (disposed) return '';
    const currentData = getSnapshot();
    const renderedHtml = engine.renderString(tplSource, currentData, {
      viewName: viewId,
      target: 'browser',
      validate: initialHydrationPass,
    });

    if (initialHydrationPass) {
      initialHydrationPass = false;
      const rawExisting = root.innerHTML || '';
      if (rawExisting !== renderedHtml) {
        const existingNorm = normalizeViewHtml(rawExisting);
        const targetNorm = normalizeViewHtml(renderedHtml);
        if (existingNorm !== targetNorm) {
          if (typeof onMismatchRecovery === 'function') {
            onMismatchRecovery({ existingNorm, targetNorm, view: viewId });
          }
          if (doc) {
            morphNodeInPlace(root, renderedHtml, doc);
          } else {
            root.innerHTML = renderedHtml;
          }
        }
      }
      // Attach r-* / @click / :bind directives once on the preserved DOM
      try {
        directiveCleanup = applyDirectivesTree(root, stateProxy);
      } catch {
        // Ignore if root is a minimal mock node in unit tests
      }
    } else if (doc) {
      morphNodeInPlace(root, renderedHtml, doc);
    } else {
      root.innerHTML = renderedHtml;
    }
    return renderedHtml;
  };

  const stopEffect = effect(
    () => {
      renderAndSync();
    },
    { sync: true },
  );
  cleanups.push(stopEffect);

  // Attach input/change listeners on formRoot for [r-model] / [data-rawgo-field] controls
  if (formRoot && typeof formRoot.addEventListener === 'function') {
    const onInputOrChange = (ev) => {
      if (disposed) return;
      const t = ev?.target;
      if (!t || typeof t.getAttribute !== 'function') return;
      const key =
        t.getAttribute('r-model') ||
        t.getAttribute('data-rawgo-field') ||
        (bindFormNames ? t.getAttribute('name') : null);
      if (!key || key === '_csrf' || key === '_method') return;
      if (t.type === 'checkbox') {
        stateProxy[key] = Boolean(t.checked);
      } else if (t.type === 'radio') {
        if (t.checked) stateProxy[key] = t.value;
      } else {
        stateProxy[key] = t.value;
      }
    };
    formRoot.addEventListener('input', onInputOrChange);
    formRoot.addEventListener('change', onInputOrChange);
    cleanups.push(() => {
      formRoot.removeEventListener('input', onInputOrChange);
      formRoot.removeEventListener('change', onInputOrChange);
    });
  }

  // Listen for SDSPA page teardown if document supports events
  if (doc && typeof doc.addEventListener === 'function') {
    const onLeaving = () => handle.dispose();
    doc.addEventListener('sdspa:page:leaving', onLeaving, { once: true });
    cleanups.push(() => doc.removeEventListener('sdspa:page:leaving', onLeaving));
  }

  if (typeof root.setAttribute === 'function') {
    root.setAttribute('data-rawgo-hydrated', 'true');
    if (revision) root.setAttribute('data-rawgo-view-revision', revision);
  }

  const handle = {
    contractVersion: RAWGO_VIEW_CONTRACT_VERSION,
    root,
    view: viewId,
    revision,
    engine,
    state: stateProxy,
    signals,
    setState,
    getSnapshot,
    render: () =>
      engine.renderString(tplSource, getSnapshot(), {
        viewName: viewId,
        target: 'browser',
      }),
    dispose() {
      if (disposed) return;
      disposed = true;
      if (typeof directiveCleanup === 'function') {
        try {
          directiveCleanup();
        } catch {
          // ignore
        }
        directiveCleanup = null;
      }
      while (cleanups.length > 0) {
        const fn = cleanups.pop();
        try {
          if (typeof fn === 'function') fn();
        } catch {
          // ignore
        }
      }
      ACTIVE_HYDRATIONS.delete(root);
      if (typeof root.removeAttribute === 'function') {
        root.removeAttribute('data-rawgo-hydrated');
      }
    },
  };

  ACTIVE_HYDRATIONS.set(root, handle);
  return handle;
}

export default IsomorphicBladeEngine;
