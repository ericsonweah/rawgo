'use strict';

const KEYWORDS = new Set(`as async await break case catch class const continue debugger default delete do else export extends finally for from function get if import in instanceof let new of return set static super switch this throw try typeof var void while with yield satisfies using`.split(/\s+/));
const TYPE_KEYWORDS = new Set(`abstract any bigint boolean declare enum implements infer interface intrinsic is keyof module namespace never number object override private protected public readonly require string symbol type undefined unique unknown`.split(/\s+/));
const LITERALS = new Map([['true', 'boolean'], ['false', 'boolean'], ['null', 'null'], ['undefined', 'null'], ['NaN', 'constant'], ['Infinity', 'constant']]);
const BUILTINS = new Set(`Array ArrayBuffer BigInt Boolean Date Error Function JSON Map Math Number Object Promise Proxy Reflect RegExp Set String Symbol Uint8Array WeakMap WeakSet console document globalThis process window`.split(/\s+/));
const OPERATORS = ['>>>=', '===', '!==', '**=', '&&=', '||=', '??=', '>>>', '<<=', '>>=', '=>', '==', '!=', '<=', '>=', '++', '--', '&&', '||', '??', '?.', '**', '+=', '-=', '*=', '/=', '%=', '&=', '|=', '^=', '<<', '>>', '...', '::'];
const PUNCTUATION = new Set(['(', ')', '{', '}', '[', ']', ',', ';']);

export function tokenizeJavaScriptPlus(source, options = {}) {
  const code = String(source ?? '');
  const tokens = [];
  const jsx = options.jsx === true || options.language === 'jsx-v4' || options.language === 'tsx-v4';
  let index = 0;
  let previousSignificant = null;
  let declaration = null;

  const push = (type, value) => {
    if (!value) return;
    const previous = tokens[tokens.length - 1];
    if (previous && previous.type === type) previous.value += value;
    else tokens.push({ type, value });
    if (type !== 'text' && type !== 'comment') previousSignificant = { type, value };
  };

  while (index < code.length) {
    const start = index;
    const char = code[index];

    if (isWhitespace(char)) {
      index = readWhile(code, index, isWhitespace);
      push('text', code.slice(start, index));
    } else if (code.startsWith('//', index)) {
      index = readLine(code, index + 2);
      push('comment', code.slice(start, index));
    } else if (code.startsWith('/*', index)) {
      index = readUntil(code, index + 2, '*/');
      push('comment', code.slice(start, index));
    } else if (char === '"' || char === "'") {
      index = readQuoted(code, index, char);
      push('string', code.slice(start, index));
    } else if (char === '`') {
      index = readTemplate(code, index);
      push('string', code.slice(start, index));
    } else if (char === '/' && isRegexStart(previousSignificant) && code[index + 1] !== '/' && code[index + 1] !== '*') {
      index = readRegex(code, index);
      push('string', code.slice(start, index));
    } else if (char === '@' && isIdentifierStart(code[index + 1])) {
      index++;
      index = readWhile(code, index, isIdentifierPart);
      push('directive', code.slice(start, index));
    } else if (jsx && char === '<' && looksLikeJsxTag(code, index)) {
      const result = readJsxTag(code, index, tokens, push, options);
      index = result;
    } else if (isNumberStart(code, index)) {
      index = readNumber(code, index);
      push('number', code.slice(start, index));
    } else if (isIdentifierStart(char)) {
      index = readWhile(code, index, isIdentifierPart);
      const word = code.slice(start, index);
      let type = 'variable';
      if (KEYWORDS.has(word)) type = 'keyword';
      else if (TYPE_KEYWORDS.has(word)) type = 'type';
      else if (LITERALS.has(word)) type = LITERALS.get(word);
      else if (declaration === 'function') { type = 'function'; declaration = null; }
      else if (declaration === 'type') { type = 'type'; declaration = null; }
      else if (declaration === 'variable') { type = 'variable'; declaration = null; }
      else if (previousSignificant?.value === '.') type = 'property';
      else if (nextNonWhitespace(code, index) === '(') type = 'function';
      else if (BUILTINS.has(word)) type = /^[A-Z]/.test(word) ? 'type' : 'function';
      else if (/^[A-Z][A-Za-z0-9_$]*$/.test(word)) type = 'type';
      push(type, word);
      if (word === 'function') declaration = 'function';
      else if (['class', 'interface', 'type', 'enum', 'namespace', 'module'].includes(word)) declaration = 'type';
      else if (['const', 'let', 'var', 'using'].includes(word)) declaration = 'variable';
    } else {
      const operator = OPERATORS.find((entry) => code.startsWith(entry, index));
      if (operator) { push('operator', operator); index += operator.length; }
      else if (PUNCTUATION.has(char)) { push('punctuation', char); index++; }
      else if ('=:+-*/%!?<>.&|^~'.includes(char)) { push('operator', char); index++; }
      else { push('text', char); index++; }
    }

    // Universal progress invariant for malformed or adversarial source.
    if (index <= start) { push('text', code[start]); index = start + 1; }
  }
  return tokens;
}

export const tokenizeTypeScript = (code, context = {}) => tokenizeJavaScriptPlus(code, { ...context, typescript: true, jsx: false });
export const tokenizeJsx = (code, context = {}) => tokenizeJavaScriptPlus(code, { ...context, jsx: true });
export const tokenizeTsx = (code, context = {}) => tokenizeJavaScriptPlus(code, { ...context, typescript: true, jsx: true });

function readJsxTag(code, start, tokens, push, options) {
  let index = start;
  if (code.startsWith('</', index)) { push('punctuation', '</'); index += 2; }
  else if (code.startsWith('<>', index)) { push('punctuation', '<>'); return index + 2; }
  else if (code.startsWith('</>', index)) { push('punctuation', '</>'); return index + 3; }
  else { push('punctuation', '<'); index++; }
  const nameStart = index;
  index = readWhile(code, index, (char) => isIdentifierPart(char) || char === '-' || char === ':' || char === '.');
  if (index > nameStart) push('component', code.slice(nameStart, index));
  while (index < code.length) {
    const iteration = index;
    if (code.startsWith('/>', index)) { push('punctuation', '/>'); return index + 2; }
    if (code[index] === '>') { push('punctuation', '>'); return index + 1; }
    if (isWhitespace(code[index])) {
      const end = readWhile(code, index, isWhitespace); push('text', code.slice(index, end)); index = end;
    } else if (code[index] === '{') {
      const end = readBalanced(code, index, '{', '}');
      push('punctuation', '{');
      const innerEnd = end > index && code[end - 1] === '}' ? end - 1 : end;
      const inner = code.slice(index + 1, innerEnd);
      for (const token of tokenizeJavaScriptPlus(inner, { ...options, jsx: true })) push(token.type, token.value);
      if (end > index && code[end - 1] === '}') push('punctuation', '}');
      index = end;
    } else {
      const attrStart = index;
      index = readWhile(code, index, (char) => !isWhitespace(char) && !['=', '>', '/', '{'].includes(char));
      if (index > attrStart) push('attr', code.slice(attrStart, index));
      if (isWhitespace(code[index])) continue;
      if (code[index] === '=') { push('punctuation', '='); index++; }
      if (isWhitespace(code[index])) { const end = readWhile(code, index, isWhitespace); push('text', code.slice(index, end)); index = end; }
      if (code[index] === '"' || code[index] === "'") { const end = readQuoted(code, index, code[index]); push('string', code.slice(index, end)); index = end; }
    }
    if (index <= iteration) { push('text', code[index]); index++; }
  }
  return index;
}

function readTemplate(code, start) {
  let index = start + 1;
  let escaped = false;
  while (index < code.length) {
    const char = code[index];
    if (escaped) { escaped = false; index++; continue; }
    if (char === '\\') { escaped = true; index++; continue; }
    if (char === '`') return index + 1;
    if (code.startsWith('${', index)) { index = readBalanced(code, index + 1, '{', '}'); continue; }
    index++;
  }
  return code.length;
}
function readRegex(code, start) {
  let index = start + 1; let escaped = false; let inClass = false;
  while (index < code.length) {
    const char = code[index];
    if (escaped) { escaped = false; index++; continue; }
    if (char === '\\') { escaped = true; index++; continue; }
    if (char === '[') inClass = true;
    else if (char === ']') inClass = false;
    else if (char === '/' && !inClass) { index++; break; }
    else if (char === '\n' || char === '\r') break;
    index++;
  }
  return readWhile(code, index, (char) => /[a-z]/i.test(char));
}
function readBalanced(code, start, open, close) {
  let depth = 0; let index = start;
  while (index < code.length) {
    const char = code[index];
    if (char === '"' || char === "'") { index = readQuoted(code, index, char); continue; }
    if (char === '`') { index = readTemplate(code, index); continue; }
    if (code.startsWith('//', index)) { index = readLine(code, index + 2); continue; }
    if (code.startsWith('/*', index)) { index = readUntil(code, index + 2, '*/'); continue; }
    if (char === open) depth++;
    if (char === close && --depth === 0) return index + 1;
    index++;
  }
  return code.length;
}
function readNumber(code, start) {
  let index = start;
  if (code[index] === '0' && /[xXbBoO]/.test(code[index + 1] || '')) {
    index += 2; index = readWhile(code, index, (char) => /[0-9a-f_]/i.test(char));
  } else {
    if (code[index] === '.') index++;
    index = readWhile(code, index, (char) => /[0-9_]/.test(char));
    if (code[index] === '.') { index++; index = readWhile(code, index, (char) => /[0-9_]/.test(char)); }
    if (/[eE]/.test(code[index] || '')) { const mark = index++; if (/[+-]/.test(code[index] || '')) index++; const before = index; index = readWhile(code, index, (char) => /[0-9_]/.test(char)); if (before === index) index = mark; }
  }
  if (code[index] === 'n') index++;
  return index;
}
function readQuoted(code, start, quote) { let index = start + 1; let escaped = false; while (index < code.length) { const char = code[index]; if (escaped) escaped = false; else if (char === '\\') escaped = true; else if (char === quote) return index + 1; index++; } return code.length; }
function readLine(code, start) { let index = start; while (index < code.length && code[index] !== '\n') index++; return index; }
function readUntil(code, start, close) { const index = code.indexOf(close, start); return index === -1 ? code.length : index + close.length; }
function readWhile(code, start, predicate) { let index = start; while (index < code.length && predicate(code[index])) index++; return index; }
function isWhitespace(char) { return char === ' ' || char === '\t' || char === '\n' || char === '\r' || char === '\f'; }
function isIdentifierStart(char) { return !!char && (/[A-Za-z_$]/.test(char) || char.codePointAt(0) > 0x7f); }
function isIdentifierPart(char) { return !!char && (/[A-Za-z0-9_$]/.test(char) || char.codePointAt(0) > 0x7f); }
function isNumberStart(code, index) { return /[0-9]/.test(code[index] || '') || (code[index] === '.' && /[0-9]/.test(code[index + 1] || '')); }
function nextNonWhitespace(code, start) { let index = start; while (isWhitespace(code[index])) index++; return code[index] || ''; }
function looksLikeJsxTag(code, index) { return /^<\/?[A-Za-z]|^<>|^<\/>/.test(code.slice(index, index + 4)); }
function isRegexStart(previous) { return !previous || previous.type === 'keyword' || previous.type === 'operator' || (previous.type === 'punctuation' && ['(', '[', '{', ',', ';'].includes(previous.value.slice(-1))); }

export default tokenizeJavaScriptPlus;
