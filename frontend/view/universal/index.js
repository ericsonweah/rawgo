'use strict';

export * from './errors/UniversalViewBrowserError.js';
export * from './support/safe.js';
export * from './runtime/ModulePolicy.js';
export * from './runtime/BrowserCapabilityRegistry.js';
export * from './runtime/DomOwnershipRegistry.js';
export * from './runtime/HydrationScope.js';
export * from './runtime/HydrationMarkerScanner.js';
export * from './runtime/hydrateBindings.js';
export * from './runtime/IslandRuntime.js';
export * from './runtime/CompanionRuntime.js';
export * from './runtime/UniversalViewRuntime.js';
export * from './adapters/platform.js';
export {
  IsomorphicBladeEngine,
  hydrateIsomorphicView,
  validateBladeTemplate,
  normalizeViewHtml,
  BladeDiagnosticError,
  RAWGO_VIEW_CONTRACT_VERSION,
} from '../../reactive/isomorphic/IsomorphicBladeEngine.js';

import { UniversalViewRuntime } from './runtime/UniversalViewRuntime.js';

export function createUniversalViewRuntime(options = {}) {
  return new UniversalViewRuntime(options);
}

export default UniversalViewRuntime;
