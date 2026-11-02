'use strict';

import { reactiveComponents } from './ReactiveComponentRegistry.js';

const BOOT = Symbol.for('RawNodeReactive.ReactiveComponentBoot');

export async function bootReactiveComponents(options = {}) {
  const globalObject = typeof globalThis !== 'undefined' ? globalThis : {};
  const existing = globalObject[BOOT];
  if (existing?.promise) return await existing.promise;

  const record = existing || {
    state: 'created',
    promise: null,
    registry: reactiveComponents,
  };
  globalObject[BOOT] = record;
  const external = globalObject.RawNode?.reactiveComponentsConfig
    || globalObject.__RAWNODE_REACTIVE_COMPONENTS__
    || {};
  const registryOptions = {
    ...(external.registry || {}),
    ...(options.registry || {}),
  };
  if (!reactiveComponents.booted && !reactiveComponents.frozen && Object.keys(registryOptions).length) {
    reactiveComponents.configure(registryOptions);
  }
  const bootOptions = {
    ...(external.boot || {}),
    ...options,
  };
  delete bootOptions.registry;

  record.state = 'booting';
  record.promise = reactiveComponents.boot(bootOptions)
    .then((registry) => {
      record.state = 'running';
      return registry;
    })
    .catch((error) => {
      record.state = 'failed';
      record.promise = null;
      throw error;
    });
  return await record.promise;
}

export async function stopReactiveComponents(options = {}) {
  const globalObject = typeof globalThis !== 'undefined' ? globalThis : {};
  const record = globalObject[BOOT];
  await reactiveComponents.stop(options);
  if (record) {
    record.state = 'stopped';
    record.promise = null;
  }
  return reactiveComponents;
}

export function reactiveComponentBootState() {
  const globalObject = typeof globalThis !== 'undefined' ? globalThis : {};
  const record = globalObject[BOOT];
  return Object.freeze({
    state: record?.state || 'created',
    booted: reactiveComponents.booted,
    snapshot: reactiveComponents.snapshot(),
  });
}

export default bootReactiveComponents;
