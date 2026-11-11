'use strict';

export const NEXOS_VERSION = '0.2.0-r1.49';
export const NEXOS_PACKAGE = '@rawgo/nexos';

export {
  RENDER_LIMITS,
  RenderNotFoundSignal,
  RenderRedirectSignal,
  escapeAttribute,
  escapeHtml,
  normalizeHead,
  normalizeRedirectLocation,
  notFound,
  redirect,
  renderHeadHtml,
  renderingError,
  safeData,
  safeJsonScript,
  sanitizeUntrustedHtml,
} from './RenderContract.js';

export {
  ClientRecoveryCoordinator,
  RECOVERY_HEADERS,
  normalizeEpoch,
  normalizeGeneration,
  normalizeHexId,
  readGenerationFromDocument,
  recoveryError,
} from './ClientRecovery.js';

export { createActionClient } from './ActionClient.js';
export { createHttpClient } from './HttpClient.js';
export { NexosBrowserRuntime } from './BrowserRuntime.js';
export {
  OfflineMutationQueue,
  SpeculativePrefetchRouter,
  applyPartialLayoutDiff,
  applySuspenseTemplateSwap,
  parseFlightStream,
  useOptimistic,
} from './OptimisticAndPrefetch.js';

import { NexosBrowserRuntime } from './BrowserRuntime.js';
import { ClientRecoveryCoordinator, RECOVERY_HEADERS, normalizeEpoch, normalizeGeneration, normalizeHexId, readGenerationFromDocument } from './ClientRecovery.js';
import { createActionClient } from './ActionClient.js';
import { createHttpClient } from './HttpClient.js';
import {
  OfflineMutationQueue,
  SpeculativePrefetchRouter,
  applyPartialLayoutDiff,
  applySuspenseTemplateSwap,
  parseFlightStream,
  useOptimistic,
} from './OptimisticAndPrefetch.js';
import {
  RENDER_LIMITS,
  escapeAttribute,
  escapeHtml,
  normalizeHead,
  normalizeRedirectLocation,
  notFound,
  redirect,
  renderHeadHtml,
  renderingError,
  safeData,
  safeJsonScript,
  sanitizeUntrustedHtml,
} from './RenderContract.js';

export const Nexos = Object.freeze({
  version: NEXOS_VERSION,
  RENDER_LIMITS,
  RECOVERY_HEADERS,
  NexosBrowserRuntime,
  ClientRecoveryCoordinator,
  createActionClient,
  createHttpClient,
  useOptimistic,
  OfflineMutationQueue,
  SpeculativePrefetchRouter,
  applyPartialLayoutDiff,
  applySuspenseTemplateSwap,
  parseFlightStream,
  normalizeGeneration,
  normalizeEpoch,
  normalizeHexId,
  readGenerationFromDocument,
  safeData,
  safeJsonScript,
  escapeHtml,
  escapeAttribute,
  sanitizeUntrustedHtml,
  normalizeHead,
  renderHeadHtml,
  notFound,
  redirect,
  normalizeRedirectLocation,
  renderingError,
});

export default Nexos;
