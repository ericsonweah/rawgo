
'use strict';

const FORBIDDEN = new Set(['__proto__', 'prototype', 'constructor', 'globalThis', 'window', 'document', 'Function', 'eval', 'process', 'require', 'import']);

export class ExpressionInterpreter {
  constructor(options = {}) { this.helpers = Object.freeze({ ...(options.helpers || {}) }); this.maxTokens = Math.max(16, Number(options.maxTokens) || 1024); this.cache = new Map(); this.cacheMax = Math.max(16, Number(options.cacheMax) || 1000); }
  compile(expression) {
    const source = String(expression || '').trim(); if (this.cache.has(source)) return this.cache.get(source);
    const tokens = tokenize(source, this.maxTokens); const ast = parse(tokens); const fn = (scope = {}) => evaluate(ast, scope, this.helpers);
    if (this.cache.size >= this.cacheMax) this.cache.delete(this.cache.keys().next().value); this.cache.set(source, fn); return fn;
  }
  evaluate(expression, scope = {}) { return this.compile(expression)(scope); }
}

function tokenize(source, max) {
  const tokens = []; let index = 0;
  while (index < source.length) {
    const char = source[index]; if (/\s/.test(char)) { index++; continue; }
    if (tokens.length >= max) throw new Error('Expression token limit exceeded.');
    if (/['"]/.test(char)) { const quote = char; let value = ''; index++; while (index < source.length && source[index] !== quote) { if (source[index] === '\\') { index++; value += source[index] ?? ''; } else value += source[index]; index++; } if (source[index++] !== quote) throw new Error('Unterminated string literal.'); tokens.push({ type: 'literal', value }); continue; }
    if (/\d/.test(char)) { let value = ''; while (/[\d.]/.test(source[index] || '')) value += source[index++]; tokens.push({ type: 'literal', value: Number(value) }); continue; }
    if (/[A-Za-z_$]/.test(char)) { let value = ''; while (/[\w$]/.test(source[index] || '')) value += source[index++]; if (value === 'true' || value === 'false' || value === 'null' || value === 'undefined') tokens.push({ type: 'literal', value: ({ true: true, false: false, null: null, undefined })[value] }); else { if (FORBIDDEN.has(value)) throw new Error(`Forbidden expression identifier: ${value}`); tokens.push({ type: 'identifier', value }); } continue; }
    const three = source.slice(index, index + 3); const two = source.slice(index, index + 2);
    if (['===', '!=='].includes(three)) { tokens.push({ type: 'operator', value: three }); index += 3; continue; }
    if (['&&', '||', '??', '==', '!=', '<=', '>=', '?.'].includes(two)) { tokens.push({ type: two === '?.' ? 'punctuation' : 'operator', value: two }); index += 2; continue; }
    if ('+-*/%<>!?'.includes(char)) { tokens.push({ type: 'operator', value: char }); index++; continue; }
    if ('.()[],:'.includes(char)) { tokens.push({ type: 'punctuation', value: char }); index++; continue; }
    throw new Error(`Unexpected expression character: ${char}`);
  }
  tokens.push({ type: 'eof', value: '' }); return tokens;
}

function parse(tokens) {
  let index = 0; const peek = () => tokens[index]; const take = () => tokens[index++]; const precedence = { '||': 1, '??': 2, '&&': 3, '==': 4, '!=': 4, '===': 4, '!==': 4, '<': 5, '<=': 5, '>': 5, '>=': 5, '+': 6, '-': 6, '*': 7, '/': 7, '%': 7 };
  const primary = () => {
    const token = take(); let node;
    if (token.type === 'literal') node = { type: 'literal', value: token.value };
    else if (token.type === 'identifier') node = { type: 'identifier', name: token.value };
    else if (token.value === '(') { node = expression(0); if (take().value !== ')') throw new Error('Expected closing parenthesis.'); }
    else if (token.type === 'operator' && ['!', '-', '+'].includes(token.value)) node = { type: 'unary', operator: token.value, argument: primary() };
    else throw new Error(`Unexpected token ${token.value}`);
    while (true) {
      const next = peek();
      if (next.value === '.' || next.value === '?.') { const optional = take().value === '?.'; const property = take(); if (property.type !== 'identifier') throw new Error('Expected property identifier.'); if (FORBIDDEN.has(property.value)) throw new Error('Forbidden property access.'); node = { type: 'member', object: node, property: { type: 'literal', value: property.value }, optional }; continue; }
      if (next.value === '[') { take(); const property = expression(0); if (take().value !== ']') throw new Error('Expected closing bracket.'); node = { type: 'member', object: node, property, optional: false }; continue; }
      if (next.value === '(') { take(); const args = []; if (peek().value !== ')') { do { args.push(expression(0)); if (peek().value !== ',') break; take(); } while (true); } if (take().value !== ')') throw new Error('Expected closing parenthesis.'); node = { type: 'call', callee: node, args }; continue; }
      break;
    }
    return node;
  };
  const expression = (min) => { let left = primary(); while (peek().type === 'operator' && precedence[peek().value] >= min) { const operator = take().value; const right = expression(precedence[operator] + 1); left = { type: 'binary', operator, left, right }; } if (min === 0 && peek().value === '?') { take(); const consequent = expression(0); if (take().value !== ':') throw new Error('Expected colon in conditional expression.'); left = { type: 'conditional', test: left, consequent, alternate: expression(0) }; } return left; };
  const ast = expression(0); if (peek().type !== 'eof') throw new Error(`Unexpected token ${peek().value}`); return ast;
}

function evaluate(node, scope, helpers) {
  switch (node.type) {
    case 'literal': return node.value;
    case 'identifier': return Object.prototype.hasOwnProperty.call(scope, node.name) ? scope[node.name] : helpers[node.name];
    case 'unary': { const value = evaluate(node.argument, scope, helpers); return node.operator === '!' ? !value : node.operator === '-' ? -value : +value; }
    case 'member': { const object = evaluate(node.object, scope, helpers); if (object == null) { if (node.optional) return undefined; throw new TypeError('Cannot read property of null or undefined.'); } const property = evaluate(node.property, scope, helpers); if (FORBIDDEN.has(String(property))) throw new Error('Forbidden property access.'); return object[property]; }
    case 'call': { if (node.callee.type === 'member') { const object = evaluate(node.callee.object, scope, helpers); if (object == null && node.callee.optional) return undefined; const property = evaluate(node.callee.property, scope, helpers); if (FORBIDDEN.has(String(property))) throw new Error('Forbidden method call.'); const fn = object?.[property]; if (typeof fn !== 'function') throw new TypeError('Expression target is not callable.'); return fn.apply(object, node.args.map((arg) => evaluate(arg, scope, helpers))); } const fn = evaluate(node.callee, scope, helpers); if (typeof fn !== 'function') throw new TypeError('Expression target is not callable.'); return fn(...node.args.map((arg) => evaluate(arg, scope, helpers))); }
    case 'conditional': return evaluate(node.test, scope, helpers) ? evaluate(node.consequent, scope, helpers) : evaluate(node.alternate, scope, helpers);
    case 'binary': return binary(node.operator, () => evaluate(node.left, scope, helpers), () => evaluate(node.right, scope, helpers));
    default: throw new Error(`Unknown expression node ${node.type}`);
  }
}
function binary(operator, left, right) { if (operator === '&&') return left() && right(); if (operator === '||') return left() || right(); if (operator === '??') { const value = left(); return value ?? right(); } const a = left(); const b = right(); return ({ '==': () => a == b, '!=': () => a != b, '===': () => a === b, '!==': () => a !== b, '<': () => a < b, '<=': () => a <= b, '>': () => a > b, '>=': () => a >= b, '+': () => a + b, '-': () => a - b, '*': () => a * b, '/': () => a / b, '%': () => a % b })[operator](); }
