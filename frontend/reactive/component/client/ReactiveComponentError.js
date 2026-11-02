'use strict';

export class ReactiveComponentError extends Error {
  constructor(message, options = {}) {
    super(String(message || 'RawNode Reactive component error'), options.cause ? { cause: options.cause } : undefined);
    this.name = options.name || 'ReactiveComponentError';
    this.code = options.code || 'REACTIVE_COMPONENT_ERROR';
    this.status = Number.isInteger(options.status) ? options.status : 500;
    this.component = options.component || null;
    this.action = options.action || null;
    this.recoverable = options.recoverable !== false;
    this.details = options.details && typeof options.details === 'object'
      ? Object.freeze({ ...options.details })
      : null;
  }

  toJSON() {
    return {
      name: this.name,
      code: this.code,
      message: this.message,
      status: this.status,
      component: this.component,
      action: this.action,
      recoverable: this.recoverable,
      details: this.details,
    };
  }
}

export class ReactiveComponentStateError extends ReactiveComponentError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      name: 'ReactiveComponentStateError',
      code: options.code || 'REACTIVE_COMPONENT_STATE_ERROR',
    });
  }
}

export class ReactiveComponentActionError extends ReactiveComponentError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      name: 'ReactiveComponentActionError',
      code: options.code || 'REACTIVE_COMPONENT_ACTION_ERROR',
      status: options.status || 400,
    });
  }
}

export class ReactiveComponentLifecycleError extends ReactiveComponentError {
  constructor(message, options = {}) {
    super(message, {
      ...options,
      name: 'ReactiveComponentLifecycleError',
      code: options.code || 'REACTIVE_COMPONENT_LIFECYCLE_ERROR',
    });
  }
}
