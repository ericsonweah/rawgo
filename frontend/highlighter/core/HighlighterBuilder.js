'use strict';

import { HighlighterRuntime } from './HighlighterRuntime.js';
import { LanguageRegistry } from './LanguageRegistry.js';
import { HtmlRenderer } from './HtmlRenderer.js';

export class HighlighterBuilder {
  constructor(options = {}) { this.options = { ...options }; this.definitions = []; this.aliases = []; }
  profile(profile, overrides = {}) { this.options.profile = profile; this.options.profileOverrides = overrides; return this; }
  cache(options) { this.options.cacheOptions = { ...(this.options.cacheOptions || {}), ...(options || {}) }; return this; }
  metrics(options) { this.options.metricsOptions = { ...(this.options.metricsOptions || {}), ...(options || {}) }; return this; }
  diagnostics(options) { this.options.diagnosticsOptions = { ...(this.options.diagnosticsOptions || {}), ...(options || {}) }; return this; }
  language(name, tokenizer, options = {}) { this.definitions.push([name, tokenizer, options]); return this; }
  alias(name, target) { this.aliases.push([name, target]); return this; }
  build() {
    const registry = this.options.registry || new LanguageRegistry({ duplicatePolicy: 'reject', validateCustom: true });
    for (const [name, tokenizer, options] of this.definitions) registry.register(name, tokenizer, options);
    for (const [name, target] of this.aliases) registry.alias(name, target, { replace: true });
    return new HighlighterRuntime({ ...this.options, registry, renderer: this.options.renderer || new HtmlRenderer(this.options.rendererOptions) });
  }
}

export function createHighlighterBuilder(options = {}) { return new HighlighterBuilder(options); }
export default HighlighterBuilder;
