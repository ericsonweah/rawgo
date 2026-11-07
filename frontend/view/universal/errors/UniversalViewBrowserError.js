'use strict';

export class UniversalViewBrowserError extends Error {
  constructor(message, options = {}) {
    super(message, { cause: options.cause });
    this.name = options.name || 'UniversalViewBrowserError';
    this.code = options.code || 'UNIVERSAL_VIEW_BROWSER_ERROR';
    this.phase = options.phase || null;
    this.descriptorId = options.descriptorId || null;
    this.details = options.details || null;
    this.retryable = options.retryable === true;
  }

  toJSON() {
    return {
      name: this.name,
      code: this.code,
      message: this.message,
      phase: this.phase,
      descriptorId: this.descriptorId,
      details: this.details,
      retryable: this.retryable,
    };
  }
}

export class UniversalViewHydrationError extends UniversalViewBrowserError {
  constructor(message, options = {}) {
    super(message, { ...options, name: 'UniversalViewHydrationError', code: options.code || 'UNIVERSAL_VIEW_HYDRATION_ERROR', phase: options.phase || 'hydrate' });
  }
}

export class UniversalViewModuleError extends UniversalViewBrowserError {
  constructor(message, options = {}) {
    super(message, { ...options, name: 'UniversalViewModuleError', code: options.code || 'UNIVERSAL_VIEW_MODULE_ERROR', phase: options.phase || 'module' });
  }
}

export class UniversalViewStateError extends UniversalViewBrowserError {
  constructor(message, options = {}) {
    super(message, { ...options, name: 'UniversalViewStateError', code: options.code || 'UNIVERSAL_VIEW_STATE_ERROR', phase: options.phase || 'state' });
  }
}
