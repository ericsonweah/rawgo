'use strict';

import { ThemeValidationError } from './errors.js';
import { byteLength, deepFreeze, isPlainObject, normalizeIdentifier, sanitizeColor, sanitizeFontFamily } from './safe.js';

const REQUIRED_COLORS = Object.freeze([
  'bg', 'header', 'border', 'text', 'comment', 'string', 'keyword', 'variable', 'func', 'class',
  'property', 'constant', 'boolean', 'number', 'operator', 'punctuation', 'tag', 'attr', 'directive',
  'echo', 'live', 'lineNumber', 'lineHighlight', 'accent', 'accentText', 'accentSoft', 'muted',
  'selection', 'focus', 'shadow', 'buttonBg', 'buttonHoverBg', 'scrollbarThumb', 'scrollbarTrack',
  'success', 'danger',
]);

export class ThemeRegistry {
  constructor(options = {}) {
    this.themes = new Map();
    this.aliases = new Map();
    this.order = [];
    this.frozen = false;
    this.duplicatePolicy = options.duplicatePolicy || 'replace';
    this.security = options.security || 'validate';
    this.limits = { maxThemeBytes: 512 * 1024, maxScopeRules: 10_000, ...(options.limits || {}) };
  }

  register(key, theme, options = {}) {
    this.assertMutable();
    const canonical = normalizeThemeKey(key);
    const report = validateThemeDefinition(theme, { ...this.limits, strict: (options.security || this.security) === 'strict' });
    if (!report.ok) throw new ThemeValidationError(`Theme '${canonical}' is invalid.`, { details: { key: canonical, issues: report.issues } });
    const duplicate = options.duplicate || this.duplicatePolicy;
    if (this.themes.has(canonical)) {
      if (duplicate === 'ignore') return this.themes.get(canonical);
      if (duplicate !== 'replace') throw new ThemeValidationError(`Theme '${canonical}' is already registered.`, { code: 'HIGHLIGHTER_THEME_DUPLICATE' });
    } else this.order.push(canonical);
    const normalized = normalizeThemeDefinition(theme, report);
    this.themes.set(canonical, normalized);
    for (const alias of options.aliases || theme?.aliases || []) this.alias(alias, canonical, { replace: true });
    return normalized;
  }

  alias(alias, key, options = {}) {
    this.assertMutable();
    const name = normalizeThemeKey(alias);
    const canonical = this.resolveKey(key, null);
    if (!canonical || !this.themes.has(canonical)) throw new ThemeValidationError(`Cannot alias unknown theme '${key}'.`);
    if (this.aliases.has(name) && options.replace !== true) throw new ThemeValidationError(`Theme alias '${name}' already exists.`);
    this.aliases.set(name, canonical);
    return this;
  }

  unregister(key) {
    this.assertMutable();
    const canonical = this.resolveKey(key, null);
    if (!canonical || !this.themes.delete(canonical)) return false;
    this.order = this.order.filter((item) => item !== canonical);
    for (const [alias, target] of this.aliases) if (target === canonical) this.aliases.delete(alias);
    return true;
  }

  resolveKey(key, fallback = 'rawnode-auto') {
    const normalized = normalizeIdentifier(key);
    if (!normalized) return fallback;
    const canonical = this.aliases.get(normalized) || normalized;
    return this.themes.has(canonical) ? canonical : fallback;
  }
  get(key, fallback = 'rawnode-auto') { return this.themes.get(this.resolveKey(key, fallback)) || this.themes.get(fallback) || null; }
  has(key) { const canonical = this.resolveKey(key, null); return !!canonical && this.themes.has(canonical); }
  keys() { return this.order.filter((key) => this.themes.has(key)); }
  list() { return this.keys().map((key) => Object.freeze({ key, name: this.themes.get(key)?.name || key, scheme: this.themes.get(key)?.scheme || 'dark' })); }
  validate(theme, options = {}) { return validateThemeDefinition(theme, { ...this.limits, ...options }); }
  freeze() { this.frozen = true; return this; }
  snapshot() { return deepFreeze({ frozen: this.frozen, themes: this.list(), aliases: Object.fromEntries(this.aliases) }); }
  assertMutable() { if (this.frozen) throw new ThemeValidationError('Theme registry is frozen.', { code: 'HIGHLIGHTER_THEME_REGISTRY_FROZEN' }); }
}

export function validateThemeDefinition(input, options = {}) {
  const issues = [];
  const maxThemeBytes = Number(options.maxThemeBytes) || 512 * 1024;
  const maxScopeRules = Number(options.maxScopeRules) || 10_000;
  let bytes = 0;
  try { bytes = byteLength(JSON.stringify(input)); } catch { issues.push(issue('error', 'THEME_NOT_SERIALIZABLE', 'Theme is not serializable.')); }
  if (bytes > maxThemeBytes) issues.push(issue('error', 'THEME_SIZE_LIMIT', `Theme exceeds ${maxThemeBytes} bytes.`, { bytes, maxThemeBytes }));
  if (!isPlainObject(input)) issues.push(issue('error', 'THEME_NOT_OBJECT', 'Theme must be a plain object.'));
  const colors = isPlainObject(input?.colors) ? input.colors : {};
  for (const key of REQUIRED_COLORS) {
    const value = colors[key];
    if (value == null) issues.push(issue(options.strict ? 'error' : 'warning', 'THEME_COLOR_MISSING', `Theme color '${key}' is missing.`, { key }));
    else if (!sanitizeColor(value, '')) issues.push(issue('error', 'THEME_COLOR_UNSAFE', `Theme color '${key}' is not an accepted CSS color value.`, { key }));
  }
  if (input?.font && sanitizeFontFamily(input.font, '') === '') issues.push(issue('error', 'THEME_FONT_UNSAFE', 'Theme font stack is unsafe.'));
  for (const [group, rules] of [['tokenColors', input?.tokenColors], ['scopeStyles', input?.scopeStyles], ['scopeColors', input?.scopeColors]]) {
    if (rules != null && !Array.isArray(rules)) issues.push(issue('error', 'THEME_RULES_INVALID', `${group} must be an array.`, { group }));
    if (Array.isArray(rules) && rules.length > maxScopeRules) issues.push(issue('error', 'THEME_RULE_LIMIT', `${group} exceeds ${maxScopeRules} rules.`, { group, count: rules.length }));
  }
  validateScopeRules(input?.scopeStyles, issues, 'scopeStyles');
  validateScopeRules(input?.scopeColors, issues, 'scopeColors');
  return deepFreeze({ ok: !issues.some((entry) => entry.level === 'error'), bytes, issues, requiredColors: REQUIRED_COLORS });
}

function validateScopeRules(rules, issues, group) {
  for (const [index, rule] of (Array.isArray(rules) ? rules : []).entries()) {
    const scopes = Array.isArray(rule?.scopes) ? rule.scopes : [];
    if (!scopes.length || scopes.some((scope) => !/^[a-z0-9_.:-]+$/i.test(String(scope)))) issues.push(issue('error', 'THEME_SCOPE_INVALID', `${group}[${index}] contains an invalid scope.`, { group, index }));
    const css = String(rule?.css || '').trim();
    if (!css || /(?:<\/style|url\s*\(|expression\s*\(|@import|[{}<>]|\/\*)/i.test(css)) issues.push(issue('error', 'THEME_SCOPE_CSS_UNSAFE', `${group}[${index}] contains unsafe CSS.`, { group, index }));
    const declarations = css.split(';').map((entry) => entry.trim()).filter(Boolean);
    for (const declaration of declarations) {
      if (!/^(?:color|font-style|font-weight|text-decoration)\s*:/i.test(declaration)) {
        issues.push(issue('error', 'THEME_SCOPE_PROPERTY_DENIED', `${group}[${index}] uses a denied CSS property.`, { group, index, declaration }));
      }
    }
  }
}
function normalizeThemeDefinition(input, report) {
  return deepFreeze({
    ...input,
    name: String(input?.name || 'Theme').trim(),
    scheme: String(input?.scheme || 'dark').toLowerCase() === 'light' ? 'light' : 'dark',
    font: sanitizeFontFamily(input?.font),
    colors: Object.fromEntries(Object.entries(input?.colors || {}).map(([key, value]) => [key, sanitizeColor(value)])),
    tokenColors: Array.isArray(input?.tokenColors) ? input.tokenColors.map((entry) => ({ ...entry })) : undefined,
    scopeStyles: Array.isArray(input?.scopeStyles) ? input.scopeStyles.map((entry) => ({ scopes: [...entry.scopes], css: String(entry.css) })) : undefined,
    scopeColors: Array.isArray(input?.scopeColors) ? input.scopeColors.map((entry) => ({ scopes: [...entry.scopes], css: String(entry.css) })) : undefined,
    validation: report,
  });
}
function normalizeThemeKey(value) {
  const key = normalizeIdentifier(value);
  if (!key) throw new ThemeValidationError('Theme key is empty or invalid.', { code: 'HIGHLIGHTER_THEME_KEY_INVALID' });
  return key;
}
function issue(level, code, message, details = null) { return Object.freeze({ level, code, message, details }); }

export { REQUIRED_COLORS as CODE_HIGHLIGHTER_REQUIRED_THEME_COLORS };
export default ThemeRegistry;
