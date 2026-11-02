
'use strict';

export class ReactiveError extends Error {
  constructor(message, options = {}) {
    super(message, { cause: options.cause });
    this.name = options.name || 'ReactiveError';
    this.code = options.code || 'REACTIVE_ERROR';
    this.subsystem = options.subsystem || 'runtime';
    this.operation = options.operation || null;
    this.runtimeId = options.runtimeId || null;
    this.navigationId = options.navigationId || null;
    this.componentId = options.componentId || null;
    this.recoverable = options.recoverable !== false;
    this.details = options.details || null;
  }

  toJSON() {
    return {
      name: this.name, code: this.code, message: this.message, subsystem: this.subsystem,
      operation: this.operation, runtimeId: this.runtimeId, navigationId: this.navigationId,
      componentId: this.componentId, recoverable: this.recoverable, details: this.details,
    };
  }
}

export function reactiveError(code, message, options = {}) {
  return new ReactiveError(message, { ...options, code });
}
