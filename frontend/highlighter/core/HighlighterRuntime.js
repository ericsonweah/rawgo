'use strict';

import {
  HighlightAbortedError,
  HighlighterConfigurationError,
  HighlighterInputLimitError,
  LanguageNotFoundError,
  TokenizerError,
} from './errors.js';
import { resolveCodeHighlighterProfile } from './profiles.js';
import { assertNotAborted, byteLength, countLines, fnv1a64, now, stableStringify } from './safe.js';
import { BoundedLruCache } from './BoundedLruCache.js';
import { HighlighterMetrics } from './HighlighterMetrics.js';
import { HighlighterDiagnostics } from './HighlighterDiagnostics.js';
import { HtmlRenderer } from './HtmlRenderer.js';
import { LanguageDetector } from './LanguageDetector.js';
import { HighlighterHookBus } from './HookBus.js';
import { HighlighterPluginManager } from './PluginManager.js';
import { IncrementalHighlighter } from './IncrementalHighlighter.js';
import { enrichTokenPositions } from './TokenContract.js';
import { AnsiRenderer, PlainRenderer, SemanticTokenRenderer, TokenArrayRenderer } from './Renderers.js';

export const CODE_HIGHLIGHTER_VERSION = '4.0.0';
export const CODE_HIGHLIGHTER_TOKEN_SCHEMA = 2;

export class HighlighterRuntime {
  constructor(options = {}) {
    this.profile = resolveCodeHighlighterProfile(options.profile || 'compat', options.profileOverrides || {});
    if (!options.registry) throw new TypeError('HighlighterRuntime requires a language registry.');
    this.registry = options.registry;
    this.renderer = options.renderer || new HtmlRenderer(options.rendererOptions);
    this.metrics = options.metrics || new HighlighterMetrics({ ...this.profile.metrics, ...(options.metricsOptions || {}) });
    this.diagnostics = options.diagnostics || new HighlighterDiagnostics({ ...this.profile.diagnostics, ...(options.diagnosticsOptions || {}) });
    this.detector = options.detector || new LanguageDetector({ registry: this.registry });
    this.cache = options.cache || new BoundedLruCache({ ...this.profile.cache, ...(options.cacheOptions || {}) });
    this.hooks = options.hooks || new HighlighterHookBus({ errorPolicy: this.profile.name === 'strict' ? 'propagate' : 'isolate' });
    this.plugins = options.pluginManager || new HighlighterPluginManager(this, { duplicatePolicy: this.profile.name === 'compat' ? 'replace' : 'reject' });
    for (const plugin of options.plugins || []) this.plugins.use(plugin);
    this.closed = false;
    this.startedAt = Date.now();
  }

  registerLanguage(name, tokenizer, options = {}) {
    return this.registry.register(name, tokenizer, {
      duplicate: options.duplicate || this.profile.duplicateLanguagePolicy,
      ...options,
    });
  }

  tokenize(source, language = 'rawpress', options = {}) {
    return this.tokenizeDetailed(source, language, options).tokens;
  }

  tokenizeDetailed(source, language = 'rawpress', options = {}) {
    this.assertOpen();
    const profile = options.profile ? resolveCodeHighlighterProfile(options.profile, options.profileOverrides || {}) : this.profile;
    const text = String(source ?? '');
    const sourceBytes = byteLength(text);
    const started = now();
    const requested = String(language || 'rawpress').trim().toLowerCase();
    assertNotAborted(options.signal);

    try {
      this.enforceSourceLimits(text, sourceBytes, profile, options);
      const selected = requested === 'auto'
        ? this.detector.detect(text, options.detect || options).language
        : requested;
      this.hooks.emit('tokenize:before', { sourceBytes, requestedLanguage: requested, language: selected, profile: profile.name });
      const result = this.registry.tokenize(text, selected, {
        signal: options.signal,
        profile,
        limits: { ...profile.limits, ...(options.limits || {}) },
        preserveSource: profile.preserveSource,
        strict: options.strictTokens ?? profile.strictTokens,
        validate: options.validateTokens ?? profile.validateCustomTokenizers,
        maxExpansionRatio: options.maxExpansionRatio,
      });
      const tokens = options.positions === true ? enrichTokenPositions(result.tokens, options.positionOptions) : result.tokens;
      const durationMs = now() - started;
      const deadlineMs = Number(options.deadlineMs ?? profile.limits.deadlineMs) || 0;
      if (deadlineMs > 0 && durationMs > deadlineMs) {
        throw new HighlighterInputLimitError(`Tokenization exceeded its ${deadlineMs}ms deadline.`, {
          code: 'HIGHLIGHTER_DEADLINE_EXCEEDED', details: { durationMs, deadlineMs, language: result.language },
        });
      }
      this.metrics.inc('tokenize_total').observe('tokenize_duration_ms', durationMs).observe('source_bytes', sourceBytes).observe('tokens', tokens.length);
      if (durationMs >= this.metrics.slowMs) this.metrics.inc('slow_tokenize_total');
      this.hooks.emit('tokenize:after', { sourceBytes, language: result.language, tokens: tokens.length, durationMs, profile: profile.name });
      return Object.freeze({
        version: CODE_HIGHLIGHTER_VERSION,
        tokenSchema: CODE_HIGHLIGHTER_TOKEN_SCHEMA,
        requestedLanguage: requested,
        language: result.language,
        definition: publicDefinition(result.definition),
        source: text,
        sourceBytes,
        sourceHash: fnv1a64(text),
        tokens,
        durationMs,
        fallback: false,
      });
    } catch (error) {
      return this.handleTokenizeFailure(error, text, requested, sourceBytes, started, profile, options);
    }
  }

  highlight(source, language = 'rawpress', options = {}) {
    return this.highlightDetailed(source, language, {
      ...options,
      includeTokens: options.includeTokens === true,
    }).html;
  }

  highlightDetailed(source, language = 'rawpress', options = {}) {
    this.assertOpen();
    const text = String(source ?? '');
    if (!text && options.wrapLines !== true) {
      return Object.freeze({ html: '', tokens: Object.freeze([]), language: this.registry.resolveName(language), sourceHash: fnv1a64(''), sourceBytes: 0, durationMs: 0, cache: 'miss', fallback: false, version: CODE_HIGHLIGHTER_VERSION, tokenSchema: CODE_HIGHLIGHTER_TOKEN_SCHEMA });
    }
    const profile = options.profile ? resolveCodeHighlighterProfile(options.profile, options.profileOverrides || {}) : this.profile;
    const sourceHash = fnv1a64(text);
    const renderOptions = normalizeRenderOptions(options, profile);
    const cacheKey = `${CODE_HIGHLIGHTER_VERSION}|${profile.name}|${String(language).toLowerCase()}|${sourceHash}|${stableStringify(cacheOptions(renderOptions))}`;
    const cacheEnabled = options.cache !== false && profile.cache.enabled !== false;
    if (cacheEnabled) {
      const cached = this.cache.get(cacheKey);
      if (cached) {
        this.metrics.inc('highlight_total').inc('cache_hit_total');
        return Object.freeze({ ...cached, cache: 'hit' });
      }
    }

    const started = now();
    this.hooks.emit('highlight:before', { sourceBytes: byteLength(text), language: String(language), profile: profile.name });
    const tokenized = this.tokenizeDetailed(text, language, { ...options, profile });
    let html;
    try {
      html = this.renderer.render(tokenized.tokens, renderOptions);
    } catch (error) {
      if (profile.oversizePolicy === 'throw' || options.throwOnError === true) throw error;
      this.metrics.inc('fallback_total');
      this.diagnostics.record('render-fallback', { error, language: tokenized.language, sourceBytes: tokenized.sourceBytes, reason: error.code || error.name });
      html = this.renderer.render([{ type: 'text', value: text }], { ...renderOptions, wrapLines: false, highlightLines: null });
    }
    const durationMs = now() - started;
    const result = Object.freeze({
      version: CODE_HIGHLIGHTER_VERSION,
      tokenSchema: CODE_HIGHLIGHTER_TOKEN_SCHEMA,
      html,
      tokens: renderOptions.includeTokens ? tokenized.tokens : undefined,
      requestedLanguage: tokenized.requestedLanguage,
      language: tokenized.language,
      sourceHash: tokenized.sourceHash,
      sourceBytes: tokenized.sourceBytes,
      durationMs,
      fallback: tokenized.fallback,
      cache: 'miss',
      metadata: Object.freeze({
        wrapLines: renderOptions.wrapLines,
        startLine: renderOptions.startLine,
        highlightLines: renderOptions.highlightLines?.toString?.() || null,
        lineStates: Object.fromEntries(Object.entries(renderOptions.lineStates || {}).map(([key, value]) => [key, value?.toString?.() || null])),
        grammarVersion: tokenized.definition?.version || null,
      }),
    });
    this.metrics.inc('highlight_total').inc('cache_miss_total').observe('highlight_duration_ms', durationMs).observe('output_bytes', byteLength(html));
    if (durationMs >= this.metrics.slowMs) this.metrics.inc('slow_highlight_total');
    if (cacheEnabled) this.cache.set(cacheKey, result, { bytes: byteLength(html) + tokenized.sourceBytes + (renderOptions.includeTokens ? tokenized.tokens.length * 64 : 0) + 512 });
    this.hooks.emit('highlight:after', { language: result.language, sourceBytes: result.sourceBytes, outputBytes: byteLength(html), durationMs, cache: result.cache, fallback: result.fallback });
    return result;
  }

  async highlightAsync(source, language = 'rawpress', options = {}) {
    this.assertOpen();
    assertNotAborted(options.signal);
    if (options.worker && typeof options.worker.highlight === 'function') {
      return options.worker.highlight(source, language, { ...options, worker: undefined });
    }
    // The async core remains deterministic and cancellable. Browser consumers use
    // WorkerHighlighter for true off-main-thread execution above the configured threshold.
    await Promise.resolve();
    assertNotAborted(options.signal);
    return this.highlightDetailed(source, language, options);
  }

  render(source, language = 'rawpress', target = 'html', options = {}) {
    const format = String(target || 'html').toLowerCase();
    if (format === 'html') return options.detailed === true ? this.highlightDetailed(source, language, options) : this.highlight(source, language, options);
    const tokenized = this.tokenizeDetailed(source, language, { ...options, positions: format === 'semantic' || options.positions === true });
    const rendererOptions = { ...options, language: tokenized.language };
    if (format === 'plain' || format === 'text') return new PlainRenderer().render(tokenized.tokens, rendererOptions);
    if (format === 'tokens' || format === 'json') return new TokenArrayRenderer().render(tokenized.tokens, rendererOptions);
    if (format === 'semantic') return new SemanticTokenRenderer().render(tokenized.tokens, rendererOptions);
    if (format === 'ansi') return new AnsiRenderer(options.theme).render(tokenized.tokens, rendererOptions);
    throw new HighlighterConfigurationError(`Unsupported code-highlighter render target '${format}'.`, { code: 'HIGHLIGHTER_RENDER_TARGET_INVALID', status: 400, details: { target: format } });
  }
  toHtml(source, language = 'rawpress', options = {}) { return this.highlight(source, language, options); }
  toPlain(source, language = 'rawpress', options = {}) { return this.render(source, language, 'plain', options); }
  toTokens(source, language = 'rawpress', options = {}) { return this.render(source, language, 'tokens', options); }
  toSemanticTokens(source, language = 'rawpress', options = {}) { return this.render(source, language, 'semantic', options); }
  toAnsi(source, language = 'rawpress', options = {}) { return this.render(source, language, 'ansi', options); }

  detect(source, options = {}) { return this.detector.detect(source, options); }
  languages() { return this.registry.list(); }
  use(plugin, options = {}) { this.plugins.use(plugin, options); return this; }
  on(name, listener, options = {}) { return this.hooks.on(name, listener, options); }
  incremental(language, source = '', options = {}) { return new IncrementalHighlighter(this, language, source, options); }
  clearCache() { this.cache.clear(); return this; }
  freeze() { this.registry.freeze(); this.plugins.freeze(); return this; }

  health() {
    return Object.freeze({
      ok: !this.closed,
      live: !this.closed,
      ready: !this.closed && this.registry.has('text'),
      profile: this.profile.name,
      version: CODE_HIGHLIGHTER_VERSION,
      uptimeMs: Date.now() - this.startedAt,
      languages: this.registry.list().length,
      cache: this.cache.snapshot(),
      diagnostics: this.diagnostics.snapshot(),
    });
  }
  snapshot() { return Object.freeze({ ...this.health(), registry: this.registry.snapshot(), metrics: this.metrics.snapshot(), hooks: this.hooks.snapshot(), plugins: this.plugins.snapshot() }); }
  close() { if (this.closed) return; this.closed = true; this.plugins.close(); this.hooks.clear(); this.cache.clear(); }

  enforceSourceLimits(text, sourceBytes, profile, options) {
    const limits = { ...profile.limits, ...(options.limits || {}) };
    if (sourceBytes > limits.maxSourceBytes) {
      throw new HighlighterInputLimitError(`Source exceeds ${limits.maxSourceBytes} bytes.`, {
        code: 'HIGHLIGHTER_SOURCE_SIZE_LIMIT', details: { sourceBytes, maxSourceBytes: limits.maxSourceBytes },
      });
    }
    const lines = countLines(text);
    if (lines > limits.maxLines) {
      throw new HighlighterInputLimitError(`Source exceeds ${limits.maxLines} lines.`, {
        code: 'HIGHLIGHTER_SOURCE_LINE_LIMIT', details: { lines, maxLines: limits.maxLines },
      });
    }
  }

  handleTokenizeFailure(error, text, requested, sourceBytes, started, profile, options) {
    const durationMs = now() - started;
    const shouldThrow = options.throwOnError === true || profile.fallbackPolicy === 'throw'
      || (error instanceof LanguageNotFoundError && profile.strictLanguage);
    this.metrics.inc('tokenize_error_total').inc('fallback_total');
    this.hooks.emit('tokenize:error', { error, language: requested, sourceBytes, durationMs, profile: profile.name });
    this.diagnostics.record('tokenize-fallback', { error, language: requested, sourceBytes, durationMs, reason: error.code || error.name, source: text });
    if (shouldThrow) throw error;
    return Object.freeze({
      version: CODE_HIGHLIGHTER_VERSION,
      tokenSchema: CODE_HIGHLIGHTER_TOKEN_SCHEMA,
      requestedLanguage: requested,
      language: 'text',
      definition: publicDefinition(this.registry.get('text')),
      source: text,
      sourceBytes,
      sourceHash: fnv1a64(text),
      tokens: Object.freeze(text ? [Object.freeze({ type: 'text', value: text })] : []),
      durationMs,
      fallback: true,
      error,
    });
  }

  assertOpen() { if (this.closed) throw new TokenizerError('Code highlighter runtime is closed.', { code: 'HIGHLIGHTER_CLOSED' }); }
}

function normalizeRenderOptions(options, profile) {
  const lineStates = normalizeLineStates(options.lineStates);
  return {
    wrapLines: options.wrapLines === true || !!options.highlightLines || Object.values(lineStates).some((range) => Number(range?.size || 0) > 0),
    startLine: Number.isSafeInteger(options.startLine) && options.startLine > 0 ? options.startLine : 1,
    highlightLines: options.highlightLines || null,
    lineStates,
    lineAnnotations: options.lineAnnotations || null,
    includeTokens: options.includeTokens !== false,
    maxOutputBytes: Number(options.maxOutputBytes || profile.limits.maxOutputBytes),
    maxLines: Number(options.maxLines || profile.limits.maxLines),
  };
}
function cacheOptions(options) {
  return {
    wrapLines: options.wrapLines,
    startLine: options.startLine,
    highlightLines: options.highlightLines?.toString?.() || null,
    lineStates: Object.fromEntries(Object.entries(options.lineStates || {}).map(([key, value]) => [key, value?.toString?.() || null])),
    lineAnnotations: normalizeAnnotationsForCache(options.lineAnnotations),
    includeTokens: options.includeTokens,
    maxOutputBytes: options.maxOutputBytes,
  };
}
function normalizeLineStates(value) {
  const source = value && typeof value === 'object' ? value : {};
  return Object.freeze({
    added: source.added || null,
    removed: source.removed || null,
    warning: source.warning || null,
    error: source.error || null,
    focused: source.focused || source.focus || null,
  });
}
function normalizeAnnotationsForCache(value) {
  if (!value) return null;
  if (value instanceof Map) return [...value.entries()].map(([line, annotation]) => [line, annotation]);
  return value;
}
function publicDefinition(definition) {
  if (!definition) return null;
  return Object.freeze({ name: definition.name, version: definition.version, builtIn: definition.builtIn, workerSafe: definition.workerSafe, incremental: definition.incremental });
}

export default HighlighterRuntime;
