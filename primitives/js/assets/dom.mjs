// rawgo-js: Safe DOM Utilities, HTML Sanitizer, CSP-Safe Expression Evaluator & Accessibility
// Zero third-party dependencies. Zero eval() / new Function().

import { isSignal } from './reactivity.mjs';

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

const DEFAULT_ALLOWED_TAGS = new Set([
  'a', 'abbr', 'address', 'article', 'aside', 'b', 'bdi', 'bdo', 'blockquote',
  'br', 'button', 'caption', 'cite', 'code', 'col', 'colgroup', 'data', 'dd',
  'del', 'details', 'dfn', 'dialog', 'div', 'dl', 'dt', 'em', 'fieldset',
  'figcaption', 'figure', 'footer', 'form', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
  'header', 'hgroup', 'hr', 'i', 'img', 'input', 'ins', 'kbd', 'label',
  'legend', 'li', 'main', 'mark', 'meter', 'nav', 'ol', 'optgroup', 'option',
  'output', 'p', 'picture', 'pre', 'progress', 'q', 'rp', 'rt', 'ruby', 's',
  'samp', 'section', 'select', 'small', 'source', 'span', 'strong', 'sub',
  'summary', 'sup', 'table', 'tbody', 'td', 'textarea', 'tfoot', 'th', 'thead',
  'time', 'tr', 'u', 'ul', 'var', 'wbr',
]);

const DROP_SUBTREE_TAGS = new Set([
  'script', 'style', 'iframe', 'object', 'embed', 'applet', 'meta', 'base',
  'link', 'template', 'noscript', 'frame', 'frameset', 'svg', 'math',
]);

const URL_ATTRIBUTES = new Set([
  'href', 'src', 'action', 'formaction', 'xlink:href', 'poster', 'cite',
]);

const SAFE_DATA_IMAGE_RE = /^data:image\/(?:png|jpeg|jpg|gif|webp);base64,[a-z0-9+/=\s]+$/i;

export class SecurityPolicyError extends Error {
  constructor(message) {
    super(message);
    this.name = 'SecurityPolicyError';
  }
}

export class ExpressionSyntaxError extends Error {
  constructor(message) {
    super(message);
    this.name = 'ExpressionSyntaxError';
  }
}

/**
 * Validates whether a URL is safe for DOM assignment (blocks javascript:, vbscript:, data:).
 * @param {string} rawUrl
 * @param {object} [options]
 * @param {boolean} [options.allowDataImage=false]
 * @returns {boolean}
 */
export function isSafeURL(rawUrl, options = {}) {
  if (typeof rawUrl !== 'string') {
    return false;
  }
  // Strip ASCII control characters and whitespace used to smuggle schemes like "java\tscript:"
  const normalized = rawUrl.replace(/[\u0000-\u0020\u007f]+/g, '').trim();
  if (normalized === '') {
    return true;
  }
  if (
    normalized.startsWith('#') ||
    normalized.startsWith('/') ||
    normalized.startsWith('./') ||
    normalized.startsWith('../') ||
    normalized.startsWith('?')
  ) {
    return true;
  }
  const schemeMatch = normalized.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):/);
  if (!schemeMatch) {
    // Relative path without explicit scheme
    return true;
  }
  const scheme = schemeMatch[1].toLowerCase();
  if (scheme === 'http' || scheme === 'https' || scheme === 'mailto' || scheme === 'tel') {
    return true;
  }
  if (scheme === 'data' && options.allowDataImage) {
    return SAFE_DATA_IMAGE_RE.test(rawUrl.trim());
  }
  return false;
}

/**
 * Safely parses JSON state while stripping prototype-pollution keys and enforcing a byte limit.
 * @param {string} rawJSON
 * @param {number} [maxBytes=65536]
 * @returns {object}
 */
export function parseStateJSON(rawJSON, maxBytes = 65536) {
  if (typeof rawJSON !== 'string' || rawJSON.trim() === '') {
    return {};
  }
  if (rawJSON.length > maxBytes) {
    throw new SecurityPolicyError(`State JSON exceeds maximum allowed size (${maxBytes} chars)`);
  }
  const parsed = JSON.parse(rawJSON, function (key, value) {
    if (FORBIDDEN_KEYS.has(key)) {
      return undefined;
    }
    return value;
  });
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return {};
  }
  return parsed;
}

/**
 * Sanitizes an untrusted HTML string into a clean DocumentFragment using an inert DOMParser document
 * and strict tag/attribute/URL allowlisting. Never re-serializes via innerHTML (prevents mXSS).
 * @param {string} untrustedHTML
 * @param {object} [options]
 * @param {Document} [options.document]
 * @param {Set<string>} [options.allowedTags]
 * @returns {DocumentFragment}
 */
export function sanitizeHTML(untrustedHTML, options = {}) {
  const doc = options.document || (typeof document !== 'undefined' ? document : null);
  if (!doc) {
    throw new Error('sanitizeHTML requires a DOM Document');
  }
  const allowedTags = options.allowedTags || DEFAULT_ALLOWED_TAGS;
  const fragment = doc.createDocumentFragment();
  if (typeof untrustedHTML !== 'string' || untrustedHTML === '') {
    return fragment;
  }

  let parsedBody = null;
  if (typeof DOMParser !== 'undefined') {
    const parser = new DOMParser();
    const inertDoc = parser.parseFromString(`<!DOCTYPE html><html><body>${untrustedHTML}</body></html>`, 'text/html');
    parsedBody = inertDoc.body;
  } else if (doc.implementation && typeof doc.implementation.createHTMLDocument === 'function') {
    const inertDoc = doc.implementation.createHTMLDocument('');
    inertDoc.body.innerHTML = untrustedHTML;
    parsedBody = inertDoc.body;
  }

  if (!parsedBody) {
    return fragment;
  }

  function sanitizeNode(sourceNode) {
    if (sourceNode.nodeType === 3) {
      // Text node
      return doc.createTextNode(sourceNode.nodeValue || '');
    }
    if (sourceNode.nodeType !== 1) {
      // Drop comments, processing instructions, doctypes
      return null;
    }
    const tag = sourceNode.tagName.toLowerCase();
    if (DROP_SUBTREE_TAGS.has(tag)) {
      return null;
    }
    if (!allowedTags.has(tag)) {
      // Unwrap unknown non-dangerous formatting tags while still sanitizing their children
      const childFrag = doc.createDocumentFragment();
      for (const child of Array.from(sourceNode.childNodes)) {
        const cleanChild = sanitizeNode(child);
        if (cleanChild) {
          childFrag.appendChild(cleanChild);
        }
      }
      return childFrag;
    }

    const cleanEl = doc.createElement(tag);
    for (const attr of Array.from(sourceNode.attributes)) {
      const attrName = attr.name.toLowerCase();
      const attrVal = attr.value;

      // Block inline event handlers (onclick, onerror, onload, etc.) and srcdoc/style
      if (attrName.startsWith('on') || attrName === 'srcdoc' || attrName === 'style') {
        continue;
      }
      if (URL_ATTRIBUTES.has(attrName)) {
        const allowDataImage = tag === 'img' && attrName === 'src';
        if (!isSafeURL(attrVal, { allowDataImage })) {
          continue;
        }
      }
      if (attrName === 'srcset') {
        // Validate every URL candidate in srcset
        const candidates = attrVal.split(',').map((s) => s.trim()).filter(Boolean);
        const allSafe = candidates.every((candidate) => {
          const urlPart = candidate.split(/\s+/)[0];
          return isSafeURL(urlPart, { allowDataImage: tag === 'img' || tag === 'source' });
        });
        if (!allSafe) {
          continue;
        }
      }
      cleanEl.setAttribute(attr.name, attrVal);
    }

    if (tag === 'a' && cleanEl.getAttribute('target') === '_blank') {
      const existingRel = (cleanEl.getAttribute('rel') || '').split(/\s+/).filter(Boolean);
      if (!existingRel.includes('noopener')) existingRel.push('noopener');
      if (!existingRel.includes('noreferrer')) existingRel.push('noreferrer');
      cleanEl.setAttribute('rel', existingRel.join(' '));
    }

    for (const child of Array.from(sourceNode.childNodes)) {
      const cleanChild = sanitizeNode(child);
      if (cleanChild) {
        cleanEl.appendChild(cleanChild);
      }
    }
    return cleanEl;
  }

  for (const child of Array.from(parsedBody.childNodes)) {
    const clean = sanitizeNode(child);
    if (clean) {
      fragment.appendChild(clean);
    }
  }
  return fragment;
}

/**
 * Safely replaces or inserts sanitized HTML into an element.
 * Uses native Element.prototype.setHTML when available and no custom options are passed,
 * then applies RawGo's strict DOM allowlist sanitizer.
 * @param {Element} element
 * @param {string} untrustedHTML
 * @param {object} [options]
 * @param {'innerHTML'|'outerHTML'|'append'|'prepend'|'textContent'} [options.swap='innerHTML']
 */
export function setSafeHTML(element, untrustedHTML, options = {}) {
  if (!element) {
    return;
  }
  const swap = options.swap || 'innerHTML';
  if (swap === 'textContent') {
    element.textContent = String(untrustedHTML ?? '');
    return;
  }

  const fragment = sanitizeHTML(String(untrustedHTML ?? ''), options);
  if (swap === 'innerHTML') {
    element.replaceChildren(fragment);
  } else if (swap === 'append') {
    element.appendChild(fragment);
  } else if (swap === 'prepend') {
    element.prepend(fragment);
  } else if (swap === 'outerHTML' && element.parentNode) {
    element.replaceWith(fragment);
  } else {
    element.replaceChildren(fragment);
  }
}

// ============================================================================
// CSP-Safe Restricted Expression Parser & Evaluator (No eval / new Function)
// ============================================================================

function tokenizeExpr(input) {
  const tokens = [];
  let i = 0;
  const len = input.length;

  while (i < len) {
    const ch = input[i];
    if (ch <= ' ') {
      i += 1;
      continue;
    }
    // Multi-char operators
    const three = input.slice(i, i + 3);
    if (three === '===' || three === '!==') {
      tokens.push({ type: 'op', value: three });
      i += 3;
      continue;
    }
    const two = input.slice(i, i + 2);
    if (
      two === '==' || two === '!=' || two === '>=' || two === '<=' ||
      two === '&&' || two === '||' || two === '??' ||
      two === '+=' || two === '-=' || two === '++' || two === '--'
    ) {
      tokens.push({ type: 'op', value: two });
      i += 2;
      continue;
    }
    if ('+-*/%!><=?(),.:[]'.includes(ch)) {
      tokens.push({ type: 'punct', value: ch });
      i += 1;
      continue;
    }
    if (ch === "'" || ch === '"') {
      const quote = ch;
      i += 1;
      let str = '';
      while (i < len && input[i] !== quote) {
        if (input[i] === '\\' && i + 1 < len) {
          i += 1;
          const esc = input[i];
          if (esc === 'n') str += '\n';
          else if (esc === 't') str += '\t';
          else if (esc === 'r') str += '\r';
          else str += esc;
        } else {
          str += input[i];
        }
        i += 1;
      }
      if (i >= len || input[i] !== quote) {
        throw new ExpressionSyntaxError(`Unterminated string literal in expression: ${input}`);
      }
      i += 1;
      tokens.push({ type: 'string', value: str });
      continue;
    }
    if (ch >= '0' && ch <= '9') {
      let numStr = '';
      while (i < len && ((input[i] >= '0' && input[i] <= '9') || input[i] === '.')) {
        numStr += input[i];
        i += 1;
      }
      const num = Number(numStr);
      if (Number.isNaN(num)) {
        throw new ExpressionSyntaxError(`Invalid number literal "${numStr}"`);
      }
      tokens.push({ type: 'number', value: num });
      continue;
    }
    if ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch === '_' || ch === '$') {
      let id = '';
      while (
        i < len &&
        ((input[i] >= 'a' && input[i] <= 'z') ||
          (input[i] >= 'A' && input[i] <= 'Z') ||
          (input[i] >= '0' && input[i] <= '9') ||
          input[i] === '_' ||
          input[i] === '$')
      ) {
        id += input[i];
        i += 1;
      }
      if (FORBIDDEN_KEYS.has(id)) {
        throw new SecurityPolicyError(`Forbidden identifier "${id}" in expression`);
      }
      tokens.push({ type: 'ident', value: id });
      continue;
    }
    throw new ExpressionSyntaxError(`Unexpected character "${ch}" in expression: ${input}`);
  }
  return tokens;
}

function unwrapSignal(val) {
  return isSignal(val) ? val.value : val;
}

export function getPathValue(state, path) {
  const parts = Array.isArray(path) ? path : String(path).split('.').filter(Boolean);
  let cur = state;
  for (const part of parts) {
    if (FORBIDDEN_KEYS.has(part)) {
      throw new SecurityPolicyError(`Forbidden property access "${part}"`);
    }
    cur = unwrapSignal(cur);
    if (cur === null || cur === undefined) {
      return undefined;
    }
    cur = cur[part];
  }
  return unwrapSignal(cur);
}

export function setPathValue(state, path, nextValue) {
  const parts = Array.isArray(path) ? path : String(path).split('.').filter(Boolean);
  if (parts.length === 0) {
    return;
  }
  for (const part of parts) {
    if (FORBIDDEN_KEYS.has(part)) {
      throw new SecurityPolicyError(`Forbidden property mutation "${part}"`);
    }
  }
  let cur = state;
  for (let i = 0; i < parts.length - 1; i += 1) {
    cur = unwrapSignal(cur[parts[i]]);
    if (!cur || typeof cur !== 'object') {
      return;
    }
  }
  const lastKey = parts[parts.length - 1];
  const existing = cur[lastKey];
  if (isSignal(existing)) {
    existing.value = nextValue;
  } else {
    cur[lastKey] = nextValue;
  }
}

/**
 * Evaluates a restricted, CSP-safe expression against `state` and `context`.
 * Supports property paths, literals, unary/binary operators, ternary `? :`, and registered action calls.
 * @param {string} expr
 * @param {object} state
 * @param {object} [context]
 * @returns {unknown}
 */
export function evalExpr(expr, state = {}, context = {}) {
  if (typeof expr !== 'string' || expr.trim() === '') {
    return undefined;
  }
  const tokens = tokenizeExpr(expr);
  let pos = 0;

  function peek() {
    return tokens[pos] || null;
  }

  function consume() {
    const t = tokens[pos];
    pos += 1;
    return t;
  }

  function match(type, value) {
    const t = peek();
    if (t && t.type === type && (value === undefined || t.value === value)) {
      pos += 1;
      return true;
    }
    return false;
  }

  function parseTernary() {
    const cond = parseLogicalOr();
    if (match('punct', '?')) {
      const truthy = parseTernary();
      if (!match('punct', ':')) {
        throw new ExpressionSyntaxError(`Expected ":" in ternary expression: ${expr}`);
      }
      const falsy = parseTernary();
      return cond ? truthy : falsy;
    }
    return cond;
  }

  function parseLogicalOr() {
    let left = parseLogicalAnd();
    while (peek() && peek().type === 'op' && (peek().value === '||' || peek().value === '??')) {
      const op = consume().value;
      if (op === '||') {
        const right = parseLogicalAnd();
        left = left || right;
      } else {
        const right = parseLogicalAnd();
        left = left ?? right;
      }
    }
    return left;
  }

  function parseLogicalAnd() {
    let left = parseEquality();
    while (match('op', '&&')) {
      const right = parseEquality();
      left = left && right;
    }
    return left;
  }

  function parseEquality() {
    let left = parseComparison();
    while (
      peek() &&
      peek().type === 'op' &&
      (peek().value === '===' || peek().value === '!==' || peek().value === '==' || peek().value === '!=')
    ) {
      const op = consume().value;
      const right = parseComparison();
      if (op === '===') left = left === right;
      else if (op === '!==') left = left !== right;
      else if (op === '==') left = left == right;
      else left = left != right;
    }
    return left;
  }

  function parseComparison() {
    let left = parseAdditive();
    while (
      peek() &&
      ((peek().type === 'op' && (peek().value === '>=' || peek().value === '<=')) ||
        (peek().type === 'punct' && (peek().value === '>' || peek().value === '<')))
    ) {
      const op = consume().value;
      const right = parseAdditive();
      if (op === '>=') left = left >= right;
      else if (op === '<=') left = left <= right;
      else if (op === '>') left = left > right;
      else left = left < right;
    }
    return left;
  }

  function parseAdditive() {
    let left = parseMultiplicative();
    while (peek() && peek().type === 'punct' && (peek().value === '+' || peek().value === '-')) {
      const op = consume().value;
      const right = parseMultiplicative();
      left = op === '+' ? left + right : left - right;
    }
    return left;
  }

  function parseMultiplicative() {
    let left = parseUnary();
    while (peek() && peek().type === 'punct' && (peek().value === '*' || peek().value === '/' || peek().value === '%')) {
      const op = consume().value;
      const right = parseUnary();
      if (op === '*') left = left * right;
      else if (op === '/') left = left / right;
      else left = left % right;
    }
    return left;
  }

  function parseUnary() {
    if (match('punct', '!')) {
      return !parseUnary();
    }
    if (match('punct', '-')) {
      return -parseUnary();
    }
    if (match('punct', '+')) {
      return +parseUnary();
    }
    return parsePrimary();
  }

  function resolveIdentifierRoot(name) {
    if (name === 'true') return { isLiteral: true, value: true };
    if (name === 'false') return { isLiteral: true, value: false };
    if (name === 'null') return { isLiteral: true, value: null };
    if (name === 'undefined') return { isLiteral: true, value: undefined };
    if (name === '$event') return { isLiteral: true, value: context.$event };
    if (name === '$el') return { isLiteral: true, value: context.$el };
    if (name === '$state') return { isLiteral: true, value: state };
    if (context.actions && typeof context.actions[name] === 'function') {
      return { isAction: true, fn: context.actions[name] };
    }
    if (state && Object.prototype.hasOwnProperty.call(state, name)) {
      return { isState: true, value: unwrapSignal(state[name]) };
    }
    if (context && Object.prototype.hasOwnProperty.call(context, name)) {
      return { isContext: true, value: unwrapSignal(context[name]) };
    }
    return { isState: true, value: undefined };
  }

  function parsePrimary() {
    const t = peek();
    if (!t) {
      throw new ExpressionSyntaxError(`Unexpected end of expression: ${expr}`);
    }
    if (match('punct', '(')) {
      const val = parseTernary();
      if (!match('punct', ')')) {
        throw new ExpressionSyntaxError(`Missing closing parenthesis in expression: ${expr}`);
      }
      return val;
    }
    if (t.type === 'string' || t.type === 'number') {
      return consume().value;
    }
    if (t.type === 'ident') {
      const rootName = consume().value;
      const resolved = resolveIdentifierRoot(rootName);

      // Direct action call: actionName(arg1, arg2)
      if (match('punct', '(')) {
        const args = [];
        if (!match('punct', ')')) {
          do {
            args.push(parseTernary());
          } while (match('punct', ','));
          if (!match('punct', ')')) {
            throw new ExpressionSyntaxError(`Missing ")" in call to ${rootName}`);
          }
        }
        const fn = resolved.isAction
          ? resolved.fn
          : typeof resolved.value === 'function'
          ? resolved.value
          : null;
        if (typeof fn !== 'function') {
          throw new ExpressionSyntaxError(`Unknown action or non-callable identifier "${rootName}"`);
        }
        return fn.apply(state, args);
      }

      let cur = resolved.value;
      while (peek() && peek().type === 'punct' && (peek().value === '.' || peek().value === '[')) {
        const accessType = consume().value;
        let propName;
        if (accessType === '.') {
          const propTok = consume();
          if (!propTok || propTok.type !== 'ident') {
            throw new ExpressionSyntaxError(`Expected property identifier after "." in ${expr}`);
          }
          propName = propTok.value;
        } else {
          propName = String(parseTernary());
          if (!match('punct', ']')) {
            throw new ExpressionSyntaxError(`Missing closing "]" in property access: ${expr}`);
          }
        }
        if (FORBIDDEN_KEYS.has(propName)) {
          throw new SecurityPolicyError(`Forbidden property access "${propName}"`);
        }
        cur = unwrapSignal(cur);
        if (cur === null || cur === undefined) {
          cur = undefined;
        } else {
          const member = cur[propName];
          if (typeof member === 'function' && match('punct', '(')) {
            const args = [];
            if (!match('punct', ')')) {
              do {
                args.push(parseTernary());
              } while (match('punct', ','));
              if (!match('punct', ')')) {
                throw new ExpressionSyntaxError(`Missing ")" in method call ${propName}`);
              }
            }
            cur = member.apply(cur, args);
          } else {
            cur = unwrapSignal(member);
          }
        }
      }
      return cur;
    }
    throw new ExpressionSyntaxError(`Unexpected token "${t.value}" in expression: ${expr}`);
  }

  const result = parseTernary();
  if (pos < tokens.length) {
    throw new ExpressionSyntaxError(`Unexpected trailing token "${tokens[pos].value}" in expression: ${expr}`);
  }
  return result;
}

/**
 * Executes a CSP-safe event handler statement (assignment, increment/decrement, or action invocation).
 * @param {string} stmt
 * @param {object} state
 * @param {object} [context]
 * @returns {unknown}
 */
export function execStatement(stmt, state = {}, context = {}) {
  if (typeof stmt !== 'string' || stmt.trim() === '') {
    return undefined;
  }
  const tokens = tokenizeExpr(stmt);
  if (tokens.length >= 2 && tokens[0].type === 'ident') {
    // Gather dotted path on LHS if present
    let idx = 1;
    const path = [tokens[0].value];
    while (
      idx + 1 < tokens.length &&
      tokens[idx].type === 'punct' &&
      tokens[idx].value === '.' &&
      tokens[idx + 1].type === 'ident'
    ) {
      path.push(tokens[idx + 1].value);
      idx += 2;
    }
    const nextTok = tokens[idx];
    if (nextTok && idx === tokens.length - 1 && nextTok.type === 'op' && (nextTok.value === '++' || nextTok.value === '--')) {
      const cur = Number(getPathValue(state, path) || 0);
      const next = nextTok.value === '++' ? cur + 1 : cur - 1;
      setPathValue(state, path, next);
      return next;
    }
    if (nextTok && ((nextTok.type === 'punct' && nextTok.value === '=') || (nextTok.type === 'op' && (nextTok.value === '+=' || nextTok.value === '-=')))) {
      const op = nextTok.value;
      const eqIndex = stmt.indexOf(op);
      const rhsExpr = stmt.slice(eqIndex + op.length).trim();
      const rhsVal = evalExpr(rhsExpr, state, context);
      if (op === '=') {
        setPathValue(state, path, rhsVal);
        return rhsVal;
      }
      const cur = getPathValue(state, path);
      const updated = op === '+=' ? cur + rhsVal : cur - rhsVal;
      setPathValue(state, path, updated);
      return updated;
    }
  }
  return evalExpr(stmt, state, context);
}

// ============================================================================
// Accessibility & View Transition Utilities
// ============================================================================

/**
 * Announces a status message to assistive technologies via a single managed ARIA live region.
 * @param {string} message
 * @param {'polite'|'assertive'} [politeness='polite']
 * @param {Document} [doc=document]
 */
export function announce(message, politeness = 'polite', doc = typeof document !== 'undefined' ? document : null) {
  if (!doc || !doc.body || !message) {
    return null;
  }
  const mode = politeness === 'assertive' ? 'assertive' : 'polite';
  let region = doc.querySelector(`[data-rg-announcer="${mode}"]`);
  if (!region) {
    region = doc.createElement('div');
    region.setAttribute('data-rg-announcer', mode);
    region.setAttribute('aria-live', mode);
    region.setAttribute('aria-atomic', 'true');
    if (mode === 'assertive') {
      region.setAttribute('role', 'alert');
    } else {
      region.setAttribute('role', 'status');
    }
    region.style.cssText =
      'position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0;';
    doc.body.appendChild(region);
  }
  region.textContent = '';
  // Update textContent so screen readers register repeated identical announcements
  region.textContent = String(message);
  return region;
}

/**
 * Routes keyboard focus to the highest-priority target inside `container` after a partial swap or validation error.
 * @param {Element} container
 * @param {object} [options]
 * @param {string} [options.selector]
 * @returns {Element|null}
 */
export function routeFocus(container, options = {}) {
  if (!container || typeof container.querySelector !== 'function') {
    return null;
  }
  const target =
    (options.selector && container.querySelector(options.selector)) ||
    container.querySelector('[data-rg-autofocus], [autofocus]') ||
    container.querySelector('[aria-invalid="true"]') ||
    container.querySelector('[data-rg-focus-target], h1, h2');

  const focusEl = target || container;
  if (!focusEl || typeof focusEl.focus !== 'function') {
    return null;
  }

  const nativelyFocusable = /^(A|BUTTON|INPUT|SELECT|TEXTAREA|SUMMARY)$/.test(focusEl.tagName);
  if (!nativelyFocusable && !focusEl.hasAttribute('tabindex')) {
    focusEl.setAttribute('tabindex', '-1');
  }
  try {
    focusEl.focus({ preventScroll: Boolean(options.preventScroll) });
  } catch (_) {
    focusEl.focus();
  }
  return focusEl;
}

/**
 * Returns true when the user has requested reduced motion.
 * @returns {boolean}
 */
export function prefersReducedMotion() {
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    try {
      return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    } catch (_) {
      return false;
    }
  }
  return false;
}

/**
 * Wraps a DOM mutation in `document.startViewTransition` when supported and reduced motion is not requested.
 * @param {() => void} updateFn
 * @param {object} [options]
 * @param {boolean} [options.transition=true]
 * @param {() => void} [options.afterTransition]
 */
export async function withViewTransition(updateFn, options = {}) {
  const useTransition =
    options.transition === true &&
    !prefersReducedMotion() &&
    typeof document !== 'undefined' &&
    document.visibilityState !== 'hidden' &&
    typeof document.startViewTransition === 'function';

  if (useTransition) {
    try {
      let callbackExecuted = false;
      const vt = document.startViewTransition(() => {
        callbackExecuted = true;
        updateFn();
      });
      if (vt && vt.updateCallbackDone) {
        await vt.updateCallbackDone;
      } else if (!callbackExecuted) {
        updateFn();
      }
      if (typeof options.afterTransition === 'function') {
        options.afterTransition();
      }
      return;
    } catch (_) {
      // Fallback if startViewTransition fails
    }
  }
  updateFn();
  if (typeof options.afterTransition === 'function') {
    options.afterTransition();
  }
}
