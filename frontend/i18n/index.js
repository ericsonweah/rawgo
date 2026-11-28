/**
 * @rawgo/frontend/i18n — Zero-dependency isomorphic localization, ICU message
 * formatting, and Temporal / Intl.DurationFormat event differential engine.
 */

const RTL_LANGS = new Set([
  'ar', 'arc', 'ckb', 'dv', 'fa', 'ha', 'he', 'iw',
  'khw', 'ks', 'ku', 'ps', 'sd', 'ug', 'ur', 'yi',
]);

export function resolveDirection(locale = 'en') {
  const cleaned = String(locale || 'en').trim().replace(/_/g, '-');
  const parts = cleaned.split('-');
  const lang = (parts[0] || 'en').toLowerCase();
  const script = parts.find((p, idx) => idx > 0 && p.length === 4);
  if (script) {
    const normScript = script[0].toUpperCase() + script.slice(1).toLowerCase();
    if (['Arab', 'Hebr', 'Syrc', 'Thaa', 'Nkoo', 'Adlm'].includes(normScript)) {
      return 'rtl';
    }
    if (normScript === 'Latn') {
      return 'ltr';
    }
  }
  return RTL_LANGS.has(lang) ? 'rtl' : 'ltr';
}

function escapeHTML(str) {
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function findMatchingBrace(str, openIdx) {
  let depth = 0;
  for (let i = openIdx; i < str.length; i++) {
    if (str[i] === '{') depth++;
    else if (str[i] === '}') {
      depth--;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function parseICUBranches(raw) {
  const branches = Object.create(null);
  let i = 0;
  const n = raw.length;
  while (i < n) {
    while (i < n && /\s/.test(raw[i])) i++;
    if (i >= n) break;
    const keyStart = i;
    while (i < n && raw[i] !== '{' && !/\s/.test(raw[i])) i++;
    const key = raw.slice(keyStart, i).trim();
    while (i < n && /\s/.test(raw[i])) i++;
    if (!key || i >= n || raw[i] !== '{') {
      throw new Error('ERR_INVALID_ICU_SYNTAX');
    }
    const end = findMatchingBrace(raw, i);
    if (end < 0) throw new Error('ERR_INVALID_ICU_SYNTAX');
    branches[key] = raw.slice(i + 1, end);
    i = end + 1;
  }
  return branches;
}

export function formatICUMessage(locale, template, args = {}, options = {}) {
  const escapeParams = Boolean(options.escapeHTML);
  const cardinalRules = new Intl.PluralRules(locale, { type: 'cardinal' });
  const ordinalRules = new Intl.PluralRules(locale, { type: 'ordinal' });
  const numberFormatter = new Intl.NumberFormat(locale);

  function evalSegment(tmpl, activeNumber = null) {
    let out = '';
    let i = 0;
    while (i < tmpl.length) {
      const ch = tmpl[i];
      if (ch === '#' && activeNumber !== null) {
        out += numberFormatter.format(activeNumber);
        i++;
        continue;
      }
      if (ch !== '{') {
        out += ch;
        i++;
        continue;
      }
      const end = findMatchingBrace(tmpl, i);
      if (end < 0) throw new Error('ERR_INVALID_ICU_SYNTAX');
      const inner = tmpl.slice(i + 1, end).trim();
      out += evalExpr(inner);
      i = end + 1;
    }
    return out;
  }

  function evalExpr(expr) {
    const firstComma = expr.indexOf(',');
    if (firstComma < 0) {
      const key = expr.trim();
      if (!(key in args) || args[key] === undefined || args[key] === null) {
        return `{${key}}`;
      }
      const val = String(args[key]);
      return escapeParams ? escapeHTML(val) : val;
    }
    const varName = expr.slice(0, firstComma).trim();
    const rest = expr.slice(firstComma + 1).trim();
    const secondComma = rest.indexOf(',');
    if (secondComma < 0) throw new Error('ERR_INVALID_ICU_SYNTAX');
    const kind = rest.slice(0, secondComma).trim().toLowerCase();
    const branches = parseICUBranches(rest.slice(secondComma + 1).trim());
    const rawVal = args[varName];

    if (kind === 'plural' || kind === 'selectordinal') {
      const num = Number(rawVal ?? 0);
      const exactKey = `=${Math.trunc(num)}`;
      if (Number.isInteger(num) && exactKey in branches) {
        return evalSegment(branches[exactKey], num);
      }
      const cat = (kind === 'plural' ? cardinalRules : ordinalRules).select(num);
      const chosen = branches[cat] ?? branches.other;
      if (chosen === undefined) throw new Error('ERR_INVALID_ICU_SYNTAX');
      return evalSegment(chosen, num);
    }

    if (kind === 'select') {
      const selKey = rawVal == null ? '' : String(rawVal);
      const chosen = branches[selKey] ?? branches.other;
      if (chosen === undefined) throw new Error('ERR_INVALID_ICU_SYNTAX');
      return evalSegment(chosen, null);
    }

    throw new Error('ERR_INVALID_ICU_SYNTAX');
  }

  return evalSegment(String(template));
}

function formatDurationFallback(durationObj, style = 'long') {
  const days = durationObj.days || 0;
  const hours = durationObj.hours || 0;
  const minutes = durationObj.minutes || 0;
  if (style === 'narrow') {
    const parts = [];
    if (days) parts.push(`${days}d`);
    if (hours) parts.push(`${hours}h`);
    if (minutes || parts.length === 0) parts.push(`${minutes}m`);
    return parts.join(' ');
  }
  if (style === 'short') {
    const parts = [];
    if (days) parts.push(`${days} ${days === 1 ? 'day' : 'days'}`);
    if (hours) parts.push(`${hours} hr`);
    if (minutes || parts.length === 0) parts.push(`${minutes} min`);
    return parts.join(', ');
  }
  const parts = [];
  if (days) parts.push(`${days} ${days === 1 ? 'day' : 'days'}`);
  if (hours) parts.push(`${hours} ${hours === 1 ? 'hour' : 'hours'}`);
  if (minutes || parts.length === 0) parts.push(`${minutes} ${minutes === 1 ? 'minute' : 'minutes'}`);
  return parts.join(', ');
}
/**
 * Calculates DST-aware or balanced event differentials and formats both localized
 * human durations (via Intl.DurationFormat / .toLocaleString) and ISO 8601 strings (.toString).
 * Uses native Temporal.ZonedDateTime when available, with a zero-dependency fallback.
 */
export function calculateEventDifferential(startInput, endInput, options = {}) {
  const locale = options.locale || 'en-US';
  const style = options.style || 'long';
  const timeZone = options.timeZone || 'UTC';
  const largestUnit = options.largestUnit || 'day';
  const smallestUnit = options.smallestUnit || 'minute';

  const TemporalAPI = options.Temporal || globalThis.Temporal;
  if (TemporalAPI && typeof TemporalAPI.PlainDate === 'function') {
    const resolveZoned = (inp) => {
      if (inp && typeof inp.until === 'function') return inp;
      if (inp && inp.date && inp.time) {
        return TemporalAPI.PlainDate.from(inp.date)
          .toPlainDateTime(inp.time)
          .toZonedDateTime(timeZone);
      }
      return TemporalAPI.Instant.from(String(inp)).toZonedDateTimeISO(timeZone);
    };
    const startZDT = resolveZoned(startInput);
    const endZDT = resolveZoned(endInput);
    const duration = startZDT.until(endZDT, { largestUnit, smallestUnit });
    return {
      sign: duration.sign,
      isExpired: duration.sign < 0,
      iso8601: duration.toString(),
      formatted: duration.toLocaleString(locale, { style }),
      duration,
    };
  }

  // Zero-dependency fallback when native Temporal is not yet present in the runtime
  const toEpochMs = (inp) => {
    if (typeof inp === 'number') return inp;
    if (inp && inp.date && inp.time) {
      return Date.parse(`${inp.date}T${inp.time}Z`);
    }
    return Date.parse(String(inp));
  };
  const diffMs = toEpochMs(endInput) - toEpochMs(startInput);
  const sign = diffMs === 0 ? 0 : diffMs > 0 ? 1 : -1;
  let totalMinutes = Math.trunc(Math.abs(diffMs) / 60000);
  let days = 0;
  let hours = 0;
  if (largestUnit === 'day' || largestUnit === 'month' || largestUnit === 'year') {
    days = Math.trunc(totalMinutes / 1440);
    totalMinutes -= days * 1440;
  }
  hours = Math.trunc(totalMinutes / 60);
  const minutes = smallestUnit === 'hour' ? 0 : totalMinutes - hours * 60;

  const durationObj = {};
  if (days > 0) durationObj.days = days;
  if (hours > 0) durationObj.hours = hours;
  if (minutes > 0 || (days === 0 && hours === 0)) durationObj.minutes = minutes;

  let iso = sign < 0 ? '-P' : 'P';
  if (days > 0) iso += `${days}D`;
  if (hours > 0 || minutes > 0 || days === 0) {
    iso += 'T';
    if (hours > 0) iso += `${hours}H`;
    if (minutes > 0 || (days === 0 && hours === 0)) iso += `${minutes}M`;
  }

  let formatted;
  if (typeof Intl !== 'undefined' && typeof Intl.DurationFormat === 'function') {
    formatted = new Intl.DurationFormat(locale, { style }).format(durationObj);
  } else {
    formatted = formatDurationFallback(durationObj, style);
  }

  return {
    sign,
    isExpired: sign < 0,
    iso8601: iso,
    formatted,
    duration: durationObj,
  };
}

export class I18nClient {
  constructor(bundle = {}) {
    this.locale = bundle.locale || 'en-US';
    this.fallback = bundle.fallback || 'en-US';
    this.direction = bundle.direction || resolveDirection(this.locale);
    this.messages = { ...(bundle.messages || {}) };
    this.sha256 = bundle.sha256 || '';
  }

  t(key, args = {}, options = {}) {
    const tmpl = this.messages[key];
    if (tmpl === undefined) {
      return options.escapeHTML ? escapeHTML(key) : key;
    }
    return formatICUMessage(this.locale, tmpl, args, options);
  }

  formatNumber(value, options = {}) {
    return new Intl.NumberFormat(this.locale, options).format(value);
  }

  formatCurrency(amount, currency = 'USD') {
    return new Intl.NumberFormat(this.locale, {
      style: 'currency',
      currency,
    }).format(amount);
  }

  formatRelativeTime(value, unit = 'day', options = { numeric: 'auto' }) {
    return new Intl.RelativeTimeFormat(this.locale, options).format(value, unit);
  }

  formatDuration(durationObj, options = { style: 'long' }) {
    if (typeof Intl !== 'undefined' && typeof Intl.DurationFormat === 'function') {
      return new Intl.DurationFormat(this.locale, options).format(durationObj);
    }
    return formatDurationFallback(durationObj || {}, options?.style || 'long');
  }
}

export default {
  I18nClient,
  formatICUMessage,
  resolveDirection,
  calculateEventDifferential,
};
