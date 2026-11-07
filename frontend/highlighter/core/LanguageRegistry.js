'use strict';

import { LanguageNotFoundError, LanguageRegistrationError, TokenizerError } from './errors.js';
import { byteLength, deepFreeze, normalizeIdentifier } from './safe.js';
import { validateTokenResult } from './TokenContract.js';

export class LanguageRegistry {
  constructor(options = {}) {
    this.languages = new Map();
    this.aliases = new Map();
    this.extensions = new Map();
    this.mimeTypes = new Map();
    this.frozen = false;
    this.duplicatePolicy = options.duplicatePolicy || 'replace';
    this.validateCustom = options.validateCustom === true;
    this.maxLanguageNameBytes = Number(options.maxLanguageNameBytes) || 256;
  }

  register(name, tokenizer, options = {}) {
    this.assertMutable();
    const canonical = normalizeLanguageName(name, this.maxLanguageNameBytes);
    const definition = normalizeDefinition(canonical, tokenizer, options);
    const duplicate = options.duplicate || this.duplicatePolicy;
    if (this.languages.has(canonical)) {
      if (duplicate === 'ignore') return this.languages.get(canonical);
      if (duplicate !== 'replace') {
        throw new LanguageRegistrationError(`Language '${canonical}' is already registered.`, {
          code: 'HIGHLIGHTER_LANGUAGE_DUPLICATE', details: { language: canonical, duplicate },
        });
      }
      this.removeIndexes(this.languages.get(canonical));
    }
    this.languages.set(canonical, definition);
    for (const alias of definition.aliases) this.aliases.set(alias, canonical);
    for (const extension of definition.extensions) this.extensions.set(extension, canonical);
    for (const mime of definition.mimeTypes) this.mimeTypes.set(mime, canonical);
    return definition;
  }

  alias(alias, language, options = {}) {
    this.assertMutable();
    const key = normalizeLanguageName(alias, this.maxLanguageNameBytes);
    const canonical = this.resolveName(language);
    if (!this.languages.has(canonical)) throw new LanguageNotFoundError(language);
    if (this.aliases.has(key) && options.replace !== true) {
      throw new LanguageRegistrationError(`Language alias '${key}' is already registered.`, {
        code: 'HIGHLIGHTER_LANGUAGE_ALIAS_DUPLICATE', details: { alias: key },
      });
    }
    this.aliases.set(key, canonical);
    return this;
  }

  unregister(name) {
    this.assertMutable();
    const canonical = this.resolveName(name);
    const definition = this.languages.get(canonical);
    if (!definition) return false;
    this.languages.delete(canonical);
    this.removeIndexes(definition);
    return true;
  }

  get(name) { return this.languages.get(this.resolveName(name)) || null; }
  has(name) { return this.languages.has(this.resolveName(name)); }
  resolveName(name) {
    const key = normalizeIdentifier(name, 'text');
    return this.aliases.get(key) || key;
  }
  byExtension(extension) { return this.extensions.get(String(extension || '').replace(/^\./, '').toLowerCase()) || null; }
  byMime(mime) { return this.mimeTypes.get(String(mime || '').split(';')[0].trim().toLowerCase()) || null; }

  tokenize(source, language, options = {}) {
    const canonical = this.resolveName(language || 'text');
    const definition = this.languages.get(canonical);
    if (!definition) throw new LanguageNotFoundError(language);
    let raw;
    try {
      raw = definition.tokenizer(String(source ?? ''), {
        language: canonical,
        definition,
        signal: options.signal || null,
        profile: options.profile || null,
        limits: options.limits || null,
        state: options.state,
      });
    } catch (cause) {
      throw new TokenizerError(`Tokenizer '${canonical}' failed: ${cause?.message || cause}`, {
        cause, details: { language: canonical },
      });
    }
    if (raw && typeof raw.then === 'function') {
      throw new TokenizerError(`Tokenizer '${canonical}' returned a Promise from the synchronous tokenization path.`, {
        code: 'HIGHLIGHTER_ASYNC_TOKENIZER_IN_SYNC_PATH', details: { language: canonical },
      });
    }
    const shouldValidate = options.validate !== false && (definition.builtIn || this.validateCustom || options.validate === true);
    const tokens = shouldValidate
      ? validateTokenResult(source, raw, {
          maxTokens: options.limits?.maxTokens,
          preserveSource: options.preserveSource !== false,
          strict: options.strict === true,
          maxExpansionRatio: options.maxExpansionRatio,
        })
      : raw;
    return { language: canonical, definition, tokens };
  }

  list() {
    return Array.from(this.languages.values(), (definition) => publicDefinition(definition))
      .sort((left, right) => left.name.localeCompare(right.name));
  }

  freeze() { this.frozen = true; return this; }
  snapshot() {
    return deepFreeze({
      frozen: this.frozen,
      languages: this.list(),
      aliases: Object.fromEntries([...this.aliases].sort(([a], [b]) => a.localeCompare(b))),
    });
  }

  assertMutable() {
    if (this.frozen) throw new LanguageRegistrationError('Language registry is frozen.', { code: 'HIGHLIGHTER_LANGUAGE_REGISTRY_FROZEN' });
  }
  removeIndexes(definition) {
    for (const [key, value] of this.aliases) if (value === definition.name) this.aliases.delete(key);
    for (const [key, value] of this.extensions) if (value === definition.name) this.extensions.delete(key);
    for (const [key, value] of this.mimeTypes) if (value === definition.name) this.mimeTypes.delete(key);
  }
}

function normalizeLanguageName(value, maxBytes) {
  const name = normalizeIdentifier(value);
  if (!name || byteLength(name) > maxBytes) {
    throw new LanguageRegistrationError('Language name is empty, invalid, or too long.', {
      code: 'HIGHLIGHTER_LANGUAGE_NAME_INVALID', details: { value: String(value ?? ''), maxBytes },
    });
  }
  return name;
}
function normalizeDefinition(name, tokenizer, options) {
  const fn = typeof tokenizer === 'function' ? tokenizer : tokenizer?.tokenizer;
  if (typeof fn !== 'function') {
    throw new LanguageRegistrationError(`Language '${name}' must expose a tokenizer function.`, {
      code: 'HIGHLIGHTER_LANGUAGE_TOKENIZER_REQUIRED', details: { language: name },
    });
  }
  const source = typeof tokenizer === 'object' && tokenizer ? tokenizer : options;
  const list = (value) => Object.freeze([...new Set((Array.isArray(value) ? value : value ? [value] : []).map((entry) => normalizeIdentifier(entry)).filter(Boolean))]);
  return deepFreeze({
    name,
    version: String(source.version || options.version || '1.0.0'),
    tokenizer: fn,
    tokenizeLine: typeof source.tokenizeLine === 'function' ? source.tokenizeLine : null,
    aliases: list(source.aliases || options.aliases),
    extensions: list(source.extensions || options.extensions).map((entry) => entry.replace(/^\./, '')),
    mimeTypes: list(source.mimeTypes || options.mimeTypes),
    builtIn: source.builtIn === true || options.builtIn === true,
    workerSafe: source.workerSafe !== false && options.workerSafe !== false,
    incremental: typeof source.tokenizeLine === 'function',
    owner: String(source.owner || options.owner || (source.builtIn || options.builtIn ? 'rawnode' : 'application')),
    metadata: source.metadata && typeof source.metadata === 'object' ? { ...source.metadata } : {},
  });
}
function publicDefinition(definition) {
  return Object.freeze({
    name: definition.name,
    version: definition.version,
    aliases: [...definition.aliases],
    extensions: [...definition.extensions],
    mimeTypes: [...definition.mimeTypes],
    builtIn: definition.builtIn,
    workerSafe: definition.workerSafe,
    incremental: definition.incremental,
    owner: definition.owner,
    metadata: { ...definition.metadata },
  });
}

export default LanguageRegistry;
