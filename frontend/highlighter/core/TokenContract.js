'use strict';

import { TokenContractError, HighlighterInputLimitError } from './errors.js';
import { byteLength } from './safe.js';

const TOKEN_TYPE = /^[a-z][a-z0-9_-]{0,63}$/i;

/** Validate and normalize a tokenizer result without mutating tokenizer-owned objects. */
export function validateTokenResult(source, result, options = {}) {
  const maxTokens = Number(options.maxTokens) || 1_000_000;
  const preserveSource = options.preserveSource !== false;
  const strict = options.strict === true;
  const maxExpansionRatio = Math.max(1, Number(options.maxExpansionRatio) || 8);

  if (!Array.isArray(result)) {
    throw new TokenContractError('Tokenizer must return an array of tokens.', {
      code: 'HIGHLIGHTER_TOKENS_NOT_ARRAY', details: { actual: typeof result },
    });
  }
  if (result.length > maxTokens) {
    throw new HighlighterInputLimitError(`Tokenizer emitted more than ${maxTokens} tokens.`, {
      code: 'HIGHLIGHTER_TOKEN_COUNT_LIMIT', details: { count: result.length, maxTokens },
    });
  }

  const output = [];
  let reconstructed = '';
  let emittedBytes = 0;
  for (let index = 0; index < result.length; index++) {
    const token = result[index];
    if (!token || typeof token !== 'object') {
      throw new TokenContractError(`Token at index ${index} is not an object.`, {
        code: 'HIGHLIGHTER_TOKEN_INVALID', details: { index },
      });
    }
    const type = typeof token.type === 'string' && TOKEN_TYPE.test(token.type) ? token.type : 'text';
    if (strict && type === 'text' && token.type !== 'text') {
      throw new TokenContractError(`Token at index ${index} has an invalid type.`, {
        code: 'HIGHLIGHTER_TOKEN_TYPE_INVALID', details: { index, type: token.type },
      });
    }
    if (typeof token.value !== 'string') {
      if (strict) {
        throw new TokenContractError(`Token at index ${index} must contain a string value.`, {
          code: 'HIGHLIGHTER_TOKEN_VALUE_INVALID', details: { index, actual: typeof token.value },
        });
      }
    }
    const value = String(token.value ?? '');
    if (!value) continue;
    reconstructed += value;
    emittedBytes += byteLength(value);
    const previous = output[output.length - 1];
    if (previous && previous.type === type && !hasMetadata(token) && !hasMetadata(previous)) previous.value += value;
    else output.push(copyToken(token, type, value));
  }

  const sourceText = String(source ?? '');
  if (preserveSource && reconstructed !== sourceText) {
    throw new TokenContractError('Tokenizer output does not reconstruct the original source exactly.', {
      code: 'HIGHLIGHTER_SOURCE_CONSERVATION_FAILED',
      details: {
        sourceLength: sourceText.length,
        reconstructedLength: reconstructed.length,
        mismatchAt: firstMismatch(sourceText, reconstructed),
      },
    });
  }
  const sourceBytes = Math.max(1, byteLength(sourceText));
  if (emittedBytes > sourceBytes * maxExpansionRatio) {
    throw new HighlighterInputLimitError('Tokenizer output exceeds the accepted expansion ratio.', {
      code: 'HIGHLIGHTER_TOKEN_EXPANSION_LIMIT', details: { emittedBytes, sourceBytes, maxExpansionRatio },
    });
  }

  return Object.freeze(output.map((token) => Object.freeze(token)));
}

/** Add immutable UTF-16 offsets and 1-based line/column positions without changing token values. */
export function enrichTokenPositions(tokens, options = {}) {
  let offset = Number.isSafeInteger(options.startOffset) ? options.startOffset : 0;
  let line = Number.isSafeInteger(options.startLine) && options.startLine > 0 ? options.startLine : 1;
  let column = Number.isSafeInteger(options.startColumn) && options.startColumn > 0 ? options.startColumn : 1;
  const output = [];
  for (const token of tokens || []) {
    const value = String(token?.value ?? '');
    if (!value) continue;
    const positioned = { ...token, start: token.start ?? offset, end: token.end ?? offset + value.length, line: token.line ?? line, column: token.column ?? column };
    output.push(Object.freeze(positioned));
    for (let index = 0; index < value.length; index++) {
      if (value[index] === '\n') { line++; column = 1; }
      else column++;
    }
    offset += value.length;
  }
  return Object.freeze(output);
}

export function reconstructTokens(tokens) {
  let output = '';
  for (const token of tokens || []) output += String(token?.value ?? '');
  return output;
}

function copyToken(token, type, value) {
  const output = { type, value };
  for (const key of ['start', 'end', 'line', 'column', 'language', 'flags', 'scopes', 'stateBefore', 'stateAfter']) {
    if (token[key] !== undefined) output[key] = Array.isArray(token[key]) ? [...token[key]] : token[key];
  }
  return output;
}
function hasMetadata(token) { return token && Object.keys(token).some((key) => key !== 'type' && key !== 'value'); }
function firstMismatch(left, right) {
  const maximum = Math.min(left.length, right.length);
  for (let index = 0; index < maximum; index++) if (left[index] !== right[index]) return index;
  return maximum;
}

export default validateTokenResult;
