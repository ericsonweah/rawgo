'use strict';

/** Base error for the RawNode Code Highlighter platform. */
export class CodeHighlighterError extends Error {
  constructor(message, options = {}) {
    super(String(message || 'RawNode Code Highlighter error'), { cause: options.cause });
    this.name = options.name || new.target.name || 'CodeHighlighterError';
    this.code = options.code || 'CODE_HIGHLIGHTER_ERROR';
    this.status = Number.isInteger(options.status) ? options.status : 500;
    this.retryable = options.retryable === true;
    this.details = options.details && typeof options.details === 'object'
      ? Object.freeze({ ...options.details })
      : null;
  }

  toJSON(options = {}) {
    const output = {
      name: this.name,
      code: this.code,
      message: this.message,
      status: this.status,
      retryable: this.retryable,
      details: this.details,
    };
    if (options.stack === true && this.stack) output.stack = this.stack;
    return output;
  }
}

export class HighlighterConfigurationError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_CONFIGURATION_ERROR' }); }
}
export class LanguageRegistrationError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_LANGUAGE_REGISTRATION_ERROR' }); }
}
export class LanguageNotFoundError extends CodeHighlighterError {
  constructor(language, options = {}) {
    super(`Code-highlighter language is not registered: ${language}`, {
      ...options,
      code: options.code || 'HIGHLIGHTER_LANGUAGE_NOT_FOUND',
      status: 400,
      details: { ...(options.details || {}), language: String(language || '') },
    });
  }
}
export class TokenizerError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_TOKENIZER_ERROR' }); }
}
export class TokenContractError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_TOKEN_CONTRACT_ERROR' }); }
}
export class HighlighterInputLimitError extends CodeHighlighterError {
  constructor(message, options = {}) {
    super(message, { ...options, code: options.code || 'HIGHLIGHTER_INPUT_LIMIT', status: 413 });
  }
}
export class HighlightAbortedError extends CodeHighlighterError {
  constructor(message = 'Code highlighting was aborted.', options = {}) {
    super(message, { ...options, code: options.code || 'HIGHLIGHTER_ABORTED', status: 499, retryable: true });
  }
}
export class ThemeValidationError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_THEME_VALIDATION_ERROR', status: 400 }); }
}
export class ThemeCompilationError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_THEME_COMPILATION_ERROR' }); }
}
export class SsrHighlightMismatchError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_SSR_MISMATCH', status: 409 }); }
}
export class CodeComponentRenderError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_COMPONENT_RENDER_ERROR' }); }
}
export class WorkerHighlightError extends CodeHighlighterError {
  constructor(message, options = {}) { super(message, { ...options, code: options.code || 'HIGHLIGHTER_WORKER_ERROR', retryable: true }); }
}

export function serializeHighlighterError(error, options = {}) {
  if (error?.toJSON) return error.toJSON(options);
  return {
    name: error?.name || 'Error',
    code: error?.code || null,
    message: error?.message || String(error),
    stack: options.stack === true ? error?.stack || null : undefined,
  };
}
