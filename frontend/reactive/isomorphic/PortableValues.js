'use strict';

export const MAX_SAFE_JS_INT = 9007199254740991n;
export const MIN_SAFE_JS_INT = -9007199254740991n;
export const MAX_INT64 = 9223372036854775807n;
export const MIN_INT64 = -9223372036854775808n;
export const MAX_UINT64 = 18446744073709551615n;

export const RAWGO_TYPE_KEY = '$rawgo_type';
export const RAWGO_TYPE_INT64 = 'int64';
export const RAWGO_TYPE_UINT64 = 'uint64';
export const RAWGO_TYPE_MONEY = 'money';

export function isSafeJSBigInt(bi) {
  return typeof bi === 'bigint' && bi >= MIN_SAFE_JS_INT && bi <= MAX_SAFE_JS_INT;
}

const ZERO_PADS = ['', '0', '00', '000', '0000', '00000', '000000', '0000000', '00000000'];

export function formatMinorUnitsDecimal(amountMinorBigInt, scale = 2) {
  const s = scale === 2 ? 2 : Math.max(0, Number(scale) || 0);
  const bi = typeof amountMinorBigInt === 'bigint' ? amountMinorBigInt : BigInt(amountMinorBigInt);
  const neg = bi < 0n;
  const mag = neg ? -bi : bi;
  let digits = mag.toString(10);
  if (s === 0) {
    return neg && mag !== 0n ? '-' + digits : digits;
  }
  if (digits.length <= s) {
    const padLen = s - digits.length + 1;
    digits = (padLen < ZERO_PADS.length ? ZERO_PADS[padLen] : '0'.repeat(padLen)) + digits;
  }
  const split = digits.length - s;
  const out = digits.slice(0, split) + '.' + digits.slice(split);
  return neg && mag !== 0n ? '-' + out : out;
}

function normalizeCurrencyFast(currency) {
  if (!currency) return '';
  if (typeof currency === 'string' && currency.length === 3) {
    const c0 = currency.charCodeAt(0);
    const c1 = currency.charCodeAt(1);
    const c2 = currency.charCodeAt(2);
    if (c0 >= 65 && c0 <= 90 && c1 >= 65 && c1 <= 90 && c2 >= 65 && c2 <= 90) {
      return currency;
    }
  }
  return String(currency ?? '').trim().toUpperCase();
}

export class PortableMoney {
  constructor({ amountMinor = 0n, currency = '', scale = 2, decimal = '' } = {}) {
    this.scale = scale === 2 ? 2 : Math.max(0, Number(scale) || 0);
    this.currency = normalizeCurrencyFast(currency);
    if (typeof amountMinor === 'bigint') {
      this.amountMinor = amountMinor;
      this.decimal = formatMinorUnitsDecimal(amountMinor, this.scale);
    } else if (typeof amountMinor === 'number' && Number.isFinite(amountMinor)) {
      this.amountMinor = BigInt(Math.trunc(amountMinor));
      this.decimal = formatMinorUnitsDecimal(this.amountMinor, this.scale);
    } else if (amountMinor !== undefined && amountMinor !== null && String(amountMinor).trim() !== '') {
      this.amountMinor = BigInt(String(amountMinor).trim());
      this.decimal = formatMinorUnitsDecimal(this.amountMinor, this.scale);
    } else if (decimal && String(decimal).trim() !== '') {
      const parsed = PortableMoney.parse(decimal, this.currency, this.scale);
      this.amountMinor = parsed.amountMinor;
      this.decimal = parsed.decimal;
    } else {
      this.amountMinor = 0n;
      this.decimal = this.scale === 2 ? '0.00' : formatMinorUnitsDecimal(0n, this.scale);
    }
  }

  static parse(decimalStr, currency = '', scale = 2) {
    const sc = Math.max(0, Number(scale) || 0);
    let s = String(decimalStr ?? '').trim();
    if (!s) throw new Error('PortableMoney: empty decimal string');
    let neg = false;
    if (s.startsWith('-')) {
      neg = true;
      s = s.slice(1);
    } else if (s.startsWith('+')) {
      s = s.slice(1);
    }
    const parts = s.split('.');
    if (parts.length > 2) throw new Error(`PortableMoney: invalid decimal "${decimalStr}"`);
    const whole = parts[0] || '0';
    let frac = parts[1] || '';
    if (!/^\d+$/.test(whole) || (frac && !/^\d+$/.test(frac))) {
      throw new Error(`PortableMoney: non-digit in "${decimalStr}"`);
    }
    if (frac.length > sc) {
      const extra = frac.slice(sc);
      if (!/^0+$/.test(extra)) {
        throw new Error(`PortableMoney: fractional digits exceed scale ${sc} in "${decimalStr}"`);
      }
      frac = frac.slice(0, sc);
    }
    while (frac.length < sc) frac += '0';
    const mag = BigInt(whole + frac);
    const signed = neg ? -mag : mag;
    if (signed < MIN_INT64 || signed > MAX_INT64) {
      throw new Error(`PortableMoney: 64-bit integer overflow in "${decimalStr}"`);
    }
    return new PortableMoney({ amountMinor: signed, currency, scale: sc });
  }

  format() {
    const dec = this.decimal || formatMinorUnitsDecimal(this.amountMinor, this.scale);
    return this.currency ? this.currency + ' ' + dec : dec;
  }

  toString() {
    return this.format();
  }

  toJSON() {
    const dec = this.decimal || formatMinorUnitsDecimal(this.amountMinor, this.scale);
    return {
      [RAWGO_TYPE_KEY]: RAWGO_TYPE_MONEY,
      amount_minor: this.amountMinor.toString(10),
      currency: this.currency,
      scale: this.scale,
      decimal: dec,
    };
  }
}

const UNHANDLED_PORTABLE = Object.freeze({ formatted: '', handled: false });

export function isPortableEnvelope(val) {
  return Boolean(
    val &&
      typeof val === 'object' &&
      !Array.isArray(val) &&
      typeof val[RAWGO_TYPE_KEY] === 'string'
  );
}

export function formatPortableValue(val) {
  const t = typeof val;
  if (t === 'string' || t === 'number' || t === 'boolean' || val === null || val === undefined) {
    return UNHANDLED_PORTABLE;
  }
  if (t === 'bigint') {
    return { formatted: val.toString(10), handled: true };
  }
  if (val instanceof PortableMoney) {
    return { formatted: val.format(), handled: true };
  }
  if (t === 'object' && !Array.isArray(val) && typeof val[RAWGO_TYPE_KEY] === 'string') {
    const kind = val[RAWGO_TYPE_KEY];
    if (kind === RAWGO_TYPE_INT64 || kind === RAWGO_TYPE_UINT64) {
      return { formatted: String(val.value ?? '0').trim(), handled: true };
    }
    if (kind === RAWGO_TYPE_MONEY) {
      const pm = new PortableMoney({
        amountMinor: val.amount_minor,
        currency: val.currency,
        scale: val.scale,
        decimal: val.decimal,
      });
      return { formatted: pm.format(), handled: true };
    }
  }
  return UNHANDLED_PORTABLE;
}

export function tryExtractBigInt(val) {
  if (typeof val === 'bigint') return val;
  if (typeof val === 'number' && Number.isSafeInteger(val)) return BigInt(val);
  if (val && typeof val === 'object' && !Array.isArray(val) && typeof val[RAWGO_TYPE_KEY] === 'string') {
    const kind = val[RAWGO_TYPE_KEY];
    if (kind === RAWGO_TYPE_INT64 || kind === RAWGO_TYPE_UINT64) {
      try {
        return BigInt(String(val.value ?? '0').trim());
      } catch {
        return null;
      }
    }
  }
  return null;
}

export function revivePortableState(raw) {
  if (raw === null || raw === undefined || typeof raw !== 'object') return raw;
  if (raw instanceof PortableMoney) return raw;
  if (Array.isArray(raw)) {
    const len = raw.length;
    const arr = new Array(len);
    for (let i = 0; i < len; i++) {
      arr[i] = revivePortableState(raw[i]);
    }
    return arr;
  }
  const kind = raw[RAWGO_TYPE_KEY];
  if (typeof kind === 'string') {
    if (kind === RAWGO_TYPE_INT64 || kind === RAWGO_TYPE_UINT64) {
      const v = raw.value;
      return BigInt(typeof v === 'string' ? v.trim() : String(v ?? '0').trim());
    }
    if (kind === RAWGO_TYPE_MONEY) {
      return new PortableMoney({
        amountMinor: raw.amount_minor,
        currency: raw.currency,
        scale: raw.scale,
        decimal: raw.decimal,
      });
    }
  }
  const out = {};
  for (const k in raw) {
    if (!Object.prototype.hasOwnProperty.call(raw, k)) continue;
    if (k === '__proto__' || k === 'constructor' || k === 'prototype') continue;
    out[k] = revivePortableState(raw[k]);
  }
  return out;
}

export function encodePortableValue(val) {
  if (val === null || val === undefined) return val;
  const t = typeof val;
  if (t === 'bigint') {
    if (val >= MIN_SAFE_JS_INT && val <= MAX_SAFE_JS_INT) return Number(val);
    if (val >= 0n && val > MAX_INT64) {
      return { [RAWGO_TYPE_KEY]: RAWGO_TYPE_UINT64, value: val.toString(10) };
    }
    return { [RAWGO_TYPE_KEY]: RAWGO_TYPE_INT64, value: val.toString(10) };
  }
  if (t !== 'object') return val;
  if (val instanceof PortableMoney) {
    return val.toJSON();
  }
  if (Array.isArray(val)) {
    const len = val.length;
    const arr = new Array(len);
    for (let i = 0; i < len; i++) {
      arr[i] = encodePortableValue(val[i]);
    }
    return arr;
  }
  if (typeof val[RAWGO_TYPE_KEY] === 'string') return { ...val };
  const out = {};
  for (const k in val) {
    if (!Object.prototype.hasOwnProperty.call(val, k)) continue;
    if (k === '__proto__' || k === 'constructor' || k === 'prototype') continue;
    out[k] = encodePortableValue(val[k]);
  }
  return out;
}
