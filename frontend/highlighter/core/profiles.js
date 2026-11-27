'use strict';

import { deepFreeze, safeMerge } from './safe.js';
import { HighlighterConfigurationError } from './errors.js';

const COMPAT_LIMITS = Object.freeze({
  maxSourceBytes: 16 * 1024 * 1024,
  maxLines: 1_000_000,
  maxTokens: 2_000_000,
  maxOutputBytes: 64 * 1024 * 1024,
  maxHighlightRanges: 10_000,
  maxHighlightSpan: 1_000_000,
  maxNestingDepth: 256,
  maxLanguageNameBytes: 256,
  maxThemeBytes: 2 * 1024 * 1024,
  maxScopeRules: 50_000,
  deadlineMs: 0,
});

const BASE = Object.freeze({
  name: 'compat',
  strictConfiguration: false,
  strictLanguage: false,
  strictTokens: false,
  preserveSource: true,
  validateCustomTokenizers: false,
  duplicateLanguagePolicy: 'replace',
  duplicateThemePolicy: 'replace',
  freezeRegistries: false,
  fallbackPolicy: 'text',
  oversizePolicy: 'text',
  ssrTrust: 'compat',
  themeSecurity: 'compat',
  normalization: 'legacy',
  trim: 'legacy',
  cache: Object.freeze({ enabled: true, maxItems: 512, maxBytes: 32 * 1024 * 1024 }),
  async: Object.freeze({ enabled: true, worker: false, noWorkerPolicy: 'sync', thresholdBytes: 256 * 1024, timeoutMs: 30_000, maxQueued: 128 }),
  diagnostics: Object.freeze({ enabled: true, historyLimit: 256, includeSource: false }),
  metrics: Object.freeze({ enabled: true, prefix: 'rawnode_code_highlighter', slowMs: 25 }),
  limits: COMPAT_LIMITS,
});

export const CODE_HIGHLIGHTER_PROFILES = deepFreeze({
  compat: BASE,
  enterprise: safeMerge(BASE, {
    name: 'enterprise',
    validateCustomTokenizers: true,
    duplicateLanguagePolicy: 'reject',
    duplicateThemePolicy: 'reject',
    ssrTrust: 'verify-when-present',
    themeSecurity: 'validate',
    cache: { maxItems: 2_048, maxBytes: 64 * 1024 * 1024 },
    async: { enabled: true, worker: true, noWorkerPolicy: 'text', thresholdBytes: 64 * 1024, timeoutMs: 30_000, maxQueued: 256 },
    limits: {
      maxSourceBytes: 8 * 1024 * 1024,
      maxLines: 250_000,
      maxTokens: 1_000_000,
      maxOutputBytes: 32 * 1024 * 1024,
      maxHighlightRanges: 2_048,
      maxHighlightSpan: 250_000,
      maxNestingDepth: 128,
      deadlineMs: 15_000,
    },
  }),
  production: safeMerge(BASE, {
    name: 'production',
    strictConfiguration: true,
    validateCustomTokenizers: true,
    duplicateLanguagePolicy: 'reject',
    duplicateThemePolicy: 'reject',
    freezeRegistries: true,
    fallbackPolicy: 'text',
    oversizePolicy: 'text',
    ssrTrust: 'verified',
    themeSecurity: 'strict',
    cache: { maxItems: 2_048, maxBytes: 64 * 1024 * 1024 },
    async: { enabled: true, worker: true, noWorkerPolicy: 'text', thresholdBytes: 48 * 1024, timeoutMs: 20_000, maxQueued: 128 },
    diagnostics: { enabled: true, historyLimit: 128, includeSource: false },
    limits: {
      maxSourceBytes: 4 * 1024 * 1024,
      maxLines: 150_000,
      maxTokens: 500_000,
      maxOutputBytes: 16 * 1024 * 1024,
      maxHighlightRanges: 1_024,
      maxHighlightSpan: 150_000,
      maxNestingDepth: 96,
      maxThemeBytes: 512 * 1024,
      maxScopeRules: 10_000,
      deadlineMs: 10_000,
    },
  }),
  strict: safeMerge(BASE, {
    name: 'strict',
    strictConfiguration: true,
    strictLanguage: true,
    strictTokens: true,
    validateCustomTokenizers: true,
    duplicateLanguagePolicy: 'reject',
    duplicateThemePolicy: 'reject',
    freezeRegistries: true,
    fallbackPolicy: 'throw',
    oversizePolicy: 'throw',
    ssrTrust: 'verified',
    themeSecurity: 'strict',
    cache: { maxItems: 1_024, maxBytes: 32 * 1024 * 1024 },
    async: { enabled: true, worker: true, noWorkerPolicy: 'throw', thresholdBytes: 32 * 1024, timeoutMs: 15_000, maxQueued: 64 },
    limits: {
      maxSourceBytes: 2 * 1024 * 1024,
      maxLines: 100_000,
      maxTokens: 250_000,
      maxOutputBytes: 8 * 1024 * 1024,
      maxHighlightRanges: 512,
      maxHighlightSpan: 100_000,
      maxNestingDepth: 64,
      maxThemeBytes: 256 * 1024,
      maxScopeRules: 5_000,
      deadlineMs: 5_000,
    },
  }),
  test: safeMerge(BASE, {
    name: 'test',
    strictConfiguration: true,
    strictLanguage: true,
    strictTokens: true,
    validateCustomTokenizers: true,
    duplicateLanguagePolicy: 'reject',
    duplicateThemePolicy: 'reject',
    fallbackPolicy: 'throw',
    oversizePolicy: 'throw',
    ssrTrust: 'verified',
    themeSecurity: 'strict',
    cache: { enabled: false, maxItems: 1, maxBytes: 1 },
    async: { enabled: false, worker: false, noWorkerPolicy: 'throw', thresholdBytes: Number.MAX_SAFE_INTEGER, timeoutMs: 1_000, maxQueued: 1 },
    diagnostics: { enabled: true, historyLimit: 1_000, includeSource: false },
    limits: {
      maxSourceBytes: 1024 * 1024,
      maxLines: 50_000,
      maxTokens: 100_000,
      maxOutputBytes: 4 * 1024 * 1024,
      maxHighlightRanges: 256,
      maxHighlightSpan: 50_000,
      deadlineMs: 2_000,
    },
  }),
});

export function resolveCodeHighlighterProfile(profile = 'compat', overrides = {}) {
  const supplied = profile && typeof profile === 'object' ? profile : null;
  const requested = typeof profile === 'string' ? profile : supplied?.name || 'compat';
  const preset = CODE_HIGHLIGHTER_PROFILES[requested];
  if (!preset) {
    throw new HighlighterConfigurationError(`Unsupported code-highlighter profile '${requested}'.`, {
      code: 'HIGHLIGHTER_PROFILE_INVALID',
      details: { requested, supported: Object.keys(CODE_HIGHLIGHTER_PROFILES) },
    });
  }
  return deepFreeze(safeMerge(preset, supplied || {}, overrides || {}, { name: requested }));
}

export default resolveCodeHighlighterProfile;
