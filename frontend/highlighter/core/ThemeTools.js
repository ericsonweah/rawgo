'use strict';

import { deepFreeze, isPlainObject, sanitizeColor, sanitizeFontFamily } from './safe.js';
import { ThemeValidationError } from './errors.js';
import { CODE_HIGHLIGHTER_REQUIRED_THEME_COLORS } from './ThemeRegistry.js';

const VSCODE_COLOR_MAP = Object.freeze({
  bg: ['editor.background'],
  header: ['editorGroupHeader.tabsBackground', 'editorGroupHeader.noTabsBackground', 'sideBar.background'],
  border: ['editorGroup.border', 'editorWidget.border', 'contrastBorder'],
  text: ['editor.foreground'],
  lineNumber: ['editorLineNumber.foreground'],
  lineHighlight: ['editor.lineHighlightBackground'],
  accent: ['button.background', 'focusBorder', 'activityBarBadge.background'],
  accentText: ['button.foreground', 'activityBarBadge.foreground'],
  accentSoft: ['editor.hoverHighlightBackground', 'list.hoverBackground'],
  muted: ['descriptionForeground', 'editorLineNumber.foreground'],
  selection: ['editor.selectionBackground'],
  focus: ['focusBorder'],
  shadow: ['widget.shadow'],
  buttonBg: ['button.secondaryBackground', 'button.background'],
  buttonHoverBg: ['button.hoverBackground'],
  scrollbarThumb: ['scrollbarSlider.background'],
  scrollbarTrack: ['scrollbar.shadow'],
  success: ['testing.iconPassed', 'terminal.ansiGreen', 'gitDecoration.addedResourceForeground'],
  danger: ['errorForeground', 'testing.iconFailed', 'terminal.ansiRed'],
});

const TOKEN_GROUPS = Object.freeze({
  comment: ['comment'],
  string: ['string'],
  keyword: ['keyword', 'storage', 'keyword.control'],
  variable: ['variable'],
  func: ['entity.name.function', 'support.function'],
  class: ['entity.name.class', 'entity.name.type', 'support.type', 'support.class'],
  property: ['variable.other.property', 'support.variable.property'],
  constant: ['constant'],
  boolean: ['constant.language.boolean'],
  number: ['constant.numeric'],
  operator: ['keyword.operator'],
  punctuation: ['punctuation'],
  tag: ['entity.name.tag'],
  attr: ['entity.other.attribute-name'],
  directive: ['keyword.control.directive'],
  echo: ['support.function.echo'],
  live: ['support.function.live'],
});

/** Convert a VS Code theme JSON object into a validated RawNode theme definition. */
export function importVsCodeTheme(input, options = {}) {
  if (!isPlainObject(input)) throw new ThemeValidationError('VS Code theme must be a plain object.', { code: 'HIGHLIGHTER_VSCODE_THEME_INVALID' });
  const fallback = isPlainObject(options.fallbackTheme?.colors)
    ? options.fallbackTheme.colors
    : isPlainObject(options.fallbackColors) ? options.fallbackColors : {};
  const editor = isPlainObject(input.colors) ? input.colors : {};
  const colors = { ...fallback };

  for (const [rawNodeKey, candidates] of Object.entries(VSCODE_COLOR_MAP)) {
    const selected = firstSafeColor(editor, candidates);
    if (selected) colors[rawNodeKey] = selected;
  }

  const tokenColors = Array.isArray(input.tokenColors) ? cloneRules(input.tokenColors) : [];
  for (const [key, scopes] of Object.entries(TOKEN_GROUPS)) {
    const color = findTokenColor(tokenColors, scopes);
    if (color) colors[key] = color;
  }

  // RawNode-specific categories inherit semantically related imported values.
  colors.directive ||= colors.keyword;
  colors.echo ||= colors.func;
  colors.live ||= colors.class;
  colors.boolean ||= colors.keyword;
  colors.null ||= colors.boolean;
  colors.property ||= colors.variable;
  colors.constant ||= colors.number;
  colors.punctuation ||= colors.operator || colors.text;
  colors.attr ||= colors.property;
  colors.tag ||= colors.keyword;
  colors.lineNumber ||= colors.muted || colors.text;
  colors.lineHighlight ||= colors.accentSoft || colors.selection;
  colors.header ||= colors.bg;
  colors.border ||= colors.muted || colors.text;
  colors.accent ||= colors.keyword || colors.func || colors.text;
  colors.accentText ||= colors.bg;
  colors.accentSoft ||= colors.lineHighlight || colors.selection;
  colors.muted ||= colors.comment || colors.text;
  colors.selection ||= colors.accentSoft;
  colors.focus ||= colors.accent;
  colors.shadow ||= 'rgba(0,0,0,0.30)';
  colors.buttonBg ||= colors.header;
  colors.buttonHoverBg ||= colors.accentSoft;
  colors.scrollbarThumb ||= colors.muted;
  colors.scrollbarTrack ||= 'transparent';
  colors.success ||= colors.string || colors.accent;
  colors.danger ||= '#ff6b6b';

  const missing = CODE_HIGHLIGHTER_REQUIRED_THEME_COLORS.filter((key) => !sanitizeColor(colors[key], ''));
  if (missing.length && options.strict === true) {
    throw new ThemeValidationError('VS Code theme could not satisfy the RawNode theme contract.', {
      code: 'HIGHLIGHTER_VSCODE_THEME_INCOMPLETE', details: { missing },
    });
  }

  return deepFreeze({
    name: String(options.name || input.name || 'Imported VS Code Theme').trim(),
    scheme: inferScheme(input, colors, options.scheme),
    font: sanitizeFontFamily(options.font || input.font, undefined),
    colors,
    tokenColors,
    scopedColors: options.scopedColors !== false,
    metadata: Object.freeze({
      source: 'vscode',
      type: input.type || null,
      include: input.include || null,
      missing: Object.freeze(missing),
    }),
  });
}

/** Audit resolvable theme colors against contrast thresholds without mutating the theme. */
export function auditThemeContrast(theme, options = {}) {
  const colors = theme?.colors || {};
  const normalMinimum = Number(options.normalMinimum) || 4.5;
  const largeMinimum = Number(options.largeMinimum) || 3;
  const pairs = options.pairs || [
    ['text', 'bg', normalMinimum],
    ['comment', 'bg', largeMinimum],
    ['lineNumber', 'bg', largeMinimum],
    ['accentText', 'accent', normalMinimum],
    ['success', 'bg', largeMinimum],
    ['danger', 'bg', largeMinimum],
  ];
  const checks = [];
  for (const [foregroundKey, backgroundKey, minimum = normalMinimum] of pairs) {
    const foreground = parseCssColor(colors[foregroundKey]);
    const background = parseCssColor(colors[backgroundKey]);
    if (!foreground || !background) {
      checks.push(Object.freeze({
        foreground: foregroundKey, background: backgroundKey, minimum,
        status: 'unresolved', ratio: null, passes: null,
        reason: 'One or both colors use an unresolved CSS expression.',
      }));
      continue;
    }
    const solidBackground = composite(background, { r: 255, g: 255, b: 255, a: 1 });
    const solidForeground = composite(foreground, solidBackground);
    const ratio = contrastRatio(solidForeground, solidBackground);
    checks.push(Object.freeze({
      foreground: foregroundKey, background: backgroundKey, minimum,
      status: ratio >= minimum ? 'pass' : 'fail', ratio: Number(ratio.toFixed(3)), passes: ratio >= minimum,
      suggestion: ratio >= minimum ? null : bestMonochrome(solidBackground),
    }));
  }
  const resolved = checks.filter((check) => check.passes !== null);
  const failed = checks.filter((check) => check.passes === false);
  return deepFreeze({
    ok: failed.length === 0,
    theme: theme?.name || null,
    scheme: theme?.scheme || null,
    thresholds: { normal: normalMinimum, large: largeMinimum },
    summary: { total: checks.length, resolved: resolved.length, passed: resolved.length - failed.length, failed: failed.length, unresolved: checks.length - resolved.length },
    checks,
  });
}

export function contrastRatio(foreground, background) {
  const left = relativeLuminance(foreground);
  const right = relativeLuminance(background);
  const light = Math.max(left, right);
  const dark = Math.min(left, right);
  return (light + 0.05) / (dark + 0.05);
}

export function parseCssColor(value) {
  const input = String(value || '').trim().toLowerCase();
  if (!input || input === 'transparent' || input.startsWith('var(') || input.startsWith('color(') || input.startsWith('oklch(') || input.startsWith('hsl(')) return null;
  const hex = /^#([0-9a-f]{3,8})$/i.exec(input);
  if (hex) return parseHex(hex[1]);
  const rgb = /^rgba?\(\s*([+-]?[\d.]+)%?\s*[, ]\s*([+-]?[\d.]+)%?\s*[, ]\s*([+-]?[\d.]+)%?(?:\s*[,/]\s*([+-]?[\d.]+)%?)?\s*\)$/i.exec(input);
  if (!rgb) return null;
  const percent = input.includes('%');
  const channel = (value) => clamp(percent ? Number(value) * 2.55 : Number(value), 0, 255);
  const alpha = rgb[4] == null ? 1 : clamp(input.match(/[,/]\s*[^)]*%/) ? Number(rgb[4]) / 100 : Number(rgb[4]), 0, 1);
  return Object.freeze({ r: channel(rgb[1]), g: channel(rgb[2]), b: channel(rgb[3]), a: alpha });
}

function parseHex(value) {
  const expanded = value.length <= 4 ? [...value].map((part) => part + part).join('') : value;
  if (![6, 8].includes(expanded.length)) return null;
  return Object.freeze({
    r: parseInt(expanded.slice(0, 2), 16), g: parseInt(expanded.slice(2, 4), 16), b: parseInt(expanded.slice(4, 6), 16),
    a: expanded.length === 8 ? parseInt(expanded.slice(6, 8), 16) / 255 : 1,
  });
}
function firstSafeColor(colors, keys) { for (const key of keys) { const value = sanitizeColor(colors[key], ''); if (value) return value; } return ''; }
function cloneRules(rules) { return rules.map((rule) => ({ ...rule, scope: Array.isArray(rule?.scope) ? [...rule.scope] : rule?.scope, settings: isPlainObject(rule?.settings) ? { ...rule.settings } : {} })); }
function scopesOf(rule) { const value = rule?.scope; return (Array.isArray(value) ? value : typeof value === 'string' ? value.split(',') : []).map((scope) => String(scope).trim()).filter(Boolean); }
function findTokenColor(rules, wanted) {
  for (let index = rules.length - 1; index >= 0; index--) {
    const scopes = scopesOf(rules[index]);
    if (!scopes.some((scope) => wanted.some((target) => scope === target || scope.startsWith(`${target}.`) || target.startsWith(`${scope}.`)))) continue;
    const color = sanitizeColor(rules[index]?.settings?.foreground, '');
    if (color) return color;
  }
  return '';
}
function inferScheme(input, colors, explicit) {
  if (String(explicit || input?.type || '').toLowerCase() === 'light') return 'light';
  if (String(explicit || input?.type || '').toLowerCase() === 'dark') return 'dark';
  const background = parseCssColor(colors.bg);
  return background && relativeLuminance(background) > 0.5 ? 'light' : 'dark';
}
function relativeLuminance(color) { const convert = (value) => { const normalized = value / 255; return normalized <= 0.03928 ? normalized / 12.92 : ((normalized + 0.055) / 1.055) ** 2.4; }; return 0.2126 * convert(color.r) + 0.7152 * convert(color.g) + 0.0722 * convert(color.b); }
function composite(foreground, background) { const alpha = foreground.a + background.a * (1 - foreground.a); if (alpha <= 0) return { r: 0, g: 0, b: 0, a: 0 }; return { r: (foreground.r * foreground.a + background.r * background.a * (1 - foreground.a)) / alpha, g: (foreground.g * foreground.a + background.g * background.a * (1 - foreground.a)) / alpha, b: (foreground.b * foreground.a + background.b * background.a * (1 - foreground.a)) / alpha, a: alpha }; }
function bestMonochrome(background) { const black = contrastRatio({ r: 0, g: 0, b: 0, a: 1 }, background); const white = contrastRatio({ r: 255, g: 255, b: 255, a: 1 }, background); return black >= white ? '#000000' : '#ffffff'; }
function clamp(value, min, max) { return Math.min(max, Math.max(min, Number.isFinite(value) ? value : min)); }

export default Object.freeze({ importVsCodeTheme, auditThemeContrast, contrastRatio, parseCssColor });
