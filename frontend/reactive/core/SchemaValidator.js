'use strict';

import { isPlainObject } from './MvcSupport.js';

function getPathValue(target, path) {
  if (!target || typeof target !== 'object') return undefined;
  if (Object.prototype.hasOwnProperty.call(target, path)) {
    return target[path];
  }
  const parts = String(path || '').split('.').filter(Boolean);
  let cursor = target;
  for (const part of parts) {
    if (cursor == null || typeof cursor !== 'object') return undefined;
    cursor = cursor[part];
  }
  return cursor;
}

function isEmptyValue(value, fieldType = '') {
  if (value === null || value === undefined) return true;
  if (typeof value === 'string') return value.trim().length === 0;
  if (typeof value === 'boolean') return value === false;
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) return true;
    if (fieldType === 'integer' || fieldType === 'number') {
      return value === 0;
    }
    return false;
  }
  if (Array.isArray(value)) return value.length === 0;
  if (value instanceof Map || value instanceof Set) return value.size === 0;
  if (isPlainObject(value)) return Object.keys(value).length === 0;
  return false;
}

function splitRuleString(str) {
  const s = String(str || '').trim();
  if (!s) return [];
  if (s.includes('|')) {
    return s.split('|').map((item) => item.trim()).filter(Boolean);
  }
  // Support Go struct tag comma syntax ("required,email,max=120") when not inside a colon parameter
  if (s.includes(',') && !s.includes(':')) {
    return s.split(',').map((item) => item.trim()).filter(Boolean);
  }
  return [s];
}

function normalizeRules(ruleSpec) {
  if (!ruleSpec) return [];
  if (typeof ruleSpec === 'function') return [ruleSpec];
  if (typeof ruleSpec === 'string') {
    return splitRuleString(ruleSpec);
  }
  if (Array.isArray(ruleSpec)) {
    const out = [];
    for (const item of ruleSpec) {
      if (typeof item === 'string') {
        out.push(...splitRuleString(item));
      } else if (item != null && item !== '') {
        out.push(item);
      }
    }
    return out;
  }
  return [];
}

function parseRuleToken(rawRule) {
  const raw = String(rawRule || '').trim();
  const colonIdx = raw.indexOf(':');
  const eqIdx = raw.indexOf('=');
  let sepIdx = -1;
  if (colonIdx !== -1 && eqIdx !== -1) sepIdx = Math.min(colonIdx, eqIdx);
  else if (colonIdx !== -1) sepIdx = colonIdx;
  else if (eqIdx !== -1) sepIdx = eqIdx;

  if (sepIdx === -1) {
    return { name: raw.toLowerCase(), param: '' };
  }
  return {
    name: raw.slice(0, sepIdx).trim().toLowerCase(),
    param: raw.slice(sepIdx + 1).trim(),
  };
}

function unwrapSchemaInput(rulesOrSchema = {}, options = {}) {
  if (
    rulesOrSchema &&
    typeof rulesOrSchema === 'object' &&
    !Array.isArray(rulesOrSchema) &&
    rulesOrSchema.rules &&
    typeof rulesOrSchema.rules === 'object'
  ) {
    return {
      rulesMap: rulesOrSchema.rules,
      options: {
        labels: { ...(rulesOrSchema.labels || {}), ...(options.labels || {}) },
        messages: { ...(rulesOrSchema.messages || {}), ...(options.messages || {}) },
        groups: options.groups || rulesOrSchema.groups || [],
        fields: { ...(rulesOrSchema.fields || {}), ...(options.fields || {}) },
        stopOnFirstError: options.stopOnFirstError ?? rulesOrSchema.stopOnFirstError ?? false,
      },
    };
  }
  return {
    rulesMap: rulesOrSchema || {},
    options,
  };
}

function formatMessage(field, ruleName, defaultMsg, options = {}, param = '') {
  const custom = options.messages || {};
  const label = options.labels?.[field] || field;
  const specificKey = `${field}.${ruleName}`;
  if (typeof custom[specificKey] === 'string' && custom[specificKey]) {
    return custom[specificKey]
      .replace(/\{field\}|:attribute/g, label)
      .replace(/\{param\}|:param/g, param);
  }
  if (typeof custom[ruleName] === 'string' && custom[ruleName]) {
    return custom[ruleName]
      .replace(/\{field\}|:attribute/g, label)
      .replace(/\{param\}|:param/g, param);
  }
  return defaultMsg;
}

function extractMeasure(value, fieldType = '') {
  if (typeof value === 'number') {
    return Number.isFinite(value) ? { measure: value, kind: 'number' } : null;
  }
  if (Array.isArray(value)) {
    return { measure: value.length, kind: 'array' };
  }
  if (fieldType === 'number' || fieldType === 'integer') {
    const num = Number(String(value).trim());
    if (Number.isFinite(num)) {
      return { measure: num, kind: 'number' };
    }
  }
  if (typeof value === 'string') {
    return { measure: [...value].length, kind: 'string' };
  }
  return null;
}

function checkLuhn(str) {
  const digits = String(str || '').replace(/[\s-]/g, '');
  if (digits.length < 2 || !/^\d+$/.test(digits)) return false;
  let sum = 0;
  let doubleDigit = false;
  for (let i = digits.length - 1; i >= 0; i--) {
    let d = digits.charCodeAt(i) - 48;
    if (doubleDigit) {
      d *= 2;
      if (d > 9) d -= 9;
    }
    sum += d;
    doubleDigit = !doubleDigit;
  }
  return sum % 10 === 0;
}

function checkIPv4(str) {
  const parts = String(str || '').trim().split('.');
  if (parts.length !== 4) return false;
  for (const p of parts) {
    if (!/^\d{1,3}$/.test(p)) return false;
    if (p.length > 1 && p.startsWith('0')) return false;
    const n = Number(p);
    if (n < 0 || n > 255) return false;
  }
  return true;
}

function checkIPv6(str) {
  const s = String(str || '').trim();
  if (!s.includes(':')) return false;
  return /^[0-9a-fA-F:]+(%[0-9a-zA-Z]+)?$/.test(s);
}

function checkPasswordStrength(str) {
  const s = String(str || '');
  if ([...s].length < 8) return false;
  return /[a-z]/.test(s) && /[A-Z]/.test(s) && /\d/.test(s) && /[^A-Za-z0-9\s]/.test(s);
}

function parseListOptions(param) {
  if (!param) return [];
  if (param.includes(',')) return param.split(',').map((s) => s.trim()).filter(Boolean);
  if (param.includes('|')) return param.split('|').map((s) => s.trim()).filter(Boolean);
  return param.split(/\s+/).map((s) => s.trim()).filter(Boolean);
}

function parseBetweenRange(param) {
  if (!param) return null;
  let parts = param.includes('..') ? param.split('..') : param.split(',');
  if (parts.length !== 2) parts = param.trim().split(/\s+/);
  if (parts.length !== 2) return null;
  const min = Number(parts[0].trim());
  const max = Number(parts[1].trim());
  if (!Number.isFinite(min) || !Number.isFinite(max) || min > max) return null;
  return { min, max };
}

export function validateFieldSync(field, values = {}, rulesOrSchema = {}, rawOptions = {}) {
  const key = String(field || '').trim();
  if (!key) return [];
  const { rulesMap, options } = unwrapSchemaInput(rulesOrSchema, rawOptions);
  const rules = normalizeRules(rulesMap?.[key]);
  if (!rules.length) return [];

  const fieldMeta = options.fields?.[key] || {};
  const fieldType = fieldMeta.type || '';
  const label = options.labels?.[key] || fieldMeta.label || key;
  const value = getPathValue(values, key);
  const errors = [];
  let bail = Boolean(fieldMeta.bail);

  for (const rule of rules) {
    if (typeof rule === 'function') {
      const res = rule(value, values, { field: key, label });
      if (typeof res === 'string' && res) errors.push(res);
      else if (res === false) errors.push(formatMessage(key, 'custom', `${label} is invalid.`, options));
      if ((bail || options.stopOnFirstError) && errors.length > 0) return errors;
      continue;
    }

    const { name, param } = parseRuleToken(rule);
    if (!name || name === 'nullable' || name === 'optional' || name === 'omitempty' || name === 'sometimes') {
      continue;
    }
    if (name === 'bail') {
      bail = true;
      continue;
    }

    // 1. Cross-field conditional presence rules
    if (name === 'required_if' || name === 'required_unless') {
      const parts = param.includes(',') ? param.split(',') : param.split(/\s+/);
      const otherField = (parts[0] || '').trim();
      const expectedVal = parts.slice(1).join(' ').trim();
      const otherVal = getPathValue(values, otherField);
      const otherStr = otherVal == null ? '' : String(otherVal);
      const otherLabel = options.labels?.[otherField] || otherField;
      if (name === 'required_if' && otherStr === expectedVal && isEmptyValue(value, fieldType)) {
        errors.push(formatMessage(key, 'required_if', `${label} is required when ${otherLabel}=${expectedVal}.`, options, `${otherLabel}=${expectedVal}`));
        if (bail || options.stopOnFirstError) return errors;
      } else if (name === 'required_unless' && otherStr !== expectedVal && isEmptyValue(value, fieldType)) {
        errors.push(formatMessage(key, 'required_unless', `${label} is required unless ${otherLabel}=${expectedVal}.`, options, `${otherLabel}=${expectedVal}`));
        if (bail || options.stopOnFirstError) return errors;
      }
      continue;
    }

    if (name === 'required_with' || name === 'required_without' || name === 'excluded_with') {
      const otherField = param.trim();
      const otherVal = getPathValue(values, otherField);
      const otherEmpty = isEmptyValue(otherVal);
      const selfEmpty = isEmptyValue(value, fieldType);
      const otherLabel = options.labels?.[otherField] || otherField;
      if (name === 'required_with' && !otherEmpty && selfEmpty) {
        errors.push(formatMessage(key, 'required_with', `${label} is required when ${otherLabel} is present.`, options, otherLabel));
        if (bail || options.stopOnFirstError) return errors;
      } else if (name === 'required_without' && otherEmpty && selfEmpty) {
        errors.push(formatMessage(key, 'required_without', `${label} is required when ${otherLabel} is not present.`, options, otherLabel));
        if (bail || options.stopOnFirstError) return errors;
      } else if (name === 'excluded_with' && !otherEmpty && !selfEmpty) {
        errors.push(formatMessage(key, 'excluded_with', `${label} cannot be provided together with ${otherLabel}.`, options, otherLabel));
        if (bail || options.stopOnFirstError) return errors;
      }
      continue;
    }

    // 2. Non-nil & required checks
    if (name === 'nonnil') {
      if (value === null || value === undefined) {
        errors.push(formatMessage(key, 'nonnil', `${label} must not be null.`, options));
        if (bail || options.stopOnFirstError) return errors;
      }
      continue;
    }

    if (name === 'required') {
      if (isEmptyValue(value, fieldType)) {
        errors.push(formatMessage(key, 'required', `${label} is required.`, options));
        if (bail || options.stopOnFirstError) return errors;
      }
      continue;
    }

    // Skip remaining value checks when empty
    if (isEmptyValue(value, fieldType)) {
      continue;
    }

    const beforeCount = errors.length;
    const strVal = String(value);
    const trimmedStr = strVal.trim();

    switch (name) {
      case 'string': {
        if (typeof value !== 'string') {
          errors.push(formatMessage(key, 'string', `${label} must be a string.`, options));
        }
        break;
      }
      case 'array': {
        if (!Array.isArray(value)) {
          errors.push(formatMessage(key, 'array', `${label} must be an array.`, options));
        }
        break;
      }
      case 'numeric':
      case 'number': {
        if (name === 'numeric' && typeof value === 'string') {
          if (!/^[+-]?(\d+(\.\d+)?|\.\d+)$/.test(trimmedStr)) {
            errors.push(formatMessage(key, name, `${label} must be numeric.`, options));
          }
        } else {
          const num = typeof value === 'number' ? value : Number(trimmedStr);
          if (!Number.isFinite(num)) {
            errors.push(formatMessage(key, name, `${label} must be a valid number.`, options));
          }
        }
        break;
      }
      case 'integer':
      case 'int': {
        const num = typeof value === 'number' ? value : Number(trimmedStr);
        if (!Number.isInteger(num)) {
          errors.push(formatMessage(key, name, `${label} must be an integer.`, options));
        }
        break;
      }
      case 'boolean':
      case 'bool': {
        const ok =
          typeof value === 'boolean' ||
          value === 0 ||
          value === 1 ||
          value === '0' ||
          value === '1' ||
          value === 'true' ||
          value === 'false';
        if (!ok) {
          errors.push(formatMessage(key, name, `${label} must be true or false.`, options));
        }
        break;
      }
      case 'email': {
        if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmedStr)) {
          errors.push(formatMessage(key, 'email', `${label} must be a valid email address.`, options));
        }
        break;
      }
      case 'url':
      case 'http_url': {
        try {
          const parsed = new URL(trimmedStr);
          if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
            errors.push(formatMessage(key, name, `${label} must be a valid http or https URL.`, options));
          }
        } catch {
          errors.push(formatMessage(key, name, `${label} must be a valid URL.`, options));
        }
        break;
      }
      case 'https_url': {
        try {
          const parsed = new URL(trimmedStr);
          if (parsed.protocol !== 'https:' || !parsed.hostname) {
            errors.push(formatMessage(key, 'https_url', `${label} must be a valid https URL.`, options));
          }
        } catch {
          errors.push(formatMessage(key, 'https_url', `${label} must be a valid https URL.`, options));
        }
        break;
      }
      case 'uuid': {
        if (!/^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/.test(trimmedStr)) {
          errors.push(formatMessage(key, 'uuid', `${label} must be a valid UUID.`, options));
        }
        break;
      }
      case 'ulid': {
        if (!/^[0-7][0-9A-HJKMNP-TV-Z]{25}$/i.test(trimmedStr)) {
          errors.push(formatMessage(key, 'ulid', `${label} must be a valid ULID.`, options));
        }
        break;
      }
      case 'ipv4': {
        if (!checkIPv4(trimmedStr)) {
          errors.push(formatMessage(key, 'ipv4', `${label} must be a valid IPv4 address.`, options));
        }
        break;
      }
      case 'ipv6': {
        if (!checkIPv6(trimmedStr)) {
          errors.push(formatMessage(key, 'ipv6', `${label} must be a valid IPv6 address.`, options));
        }
        break;
      }
      case 'ip': {
        if (!checkIPv4(trimmedStr) && !checkIPv6(trimmedStr)) {
          errors.push(formatMessage(key, 'ip', `${label} must be a valid IP address.`, options));
        }
        break;
      }
      case 'cidr': {
        const [ipPart, prefixPart, extra] = trimmedStr.split('/');
        const prefixNum = Number(prefixPart);
        const validV4 = checkIPv4(ipPart) && Number.isInteger(prefixNum) && prefixNum >= 0 && prefixNum <= 32;
        const validV6 = checkIPv6(ipPart) && Number.isInteger(prefixNum) && prefixNum >= 0 && prefixNum <= 128;
        if (extra !== undefined || (!validV4 && !validV6)) {
          errors.push(formatMessage(key, 'cidr', `${label} must be a valid CIDR notation.`, options));
        }
        break;
      }
      case 'hostname': {
        if (
          trimmedStr.length === 0 ||
          trimmedStr.length > 253 ||
          !/^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$/.test(trimmedStr)
        ) {
          errors.push(formatMessage(key, 'hostname', `${label} must be a valid hostname.`, options));
        }
        break;
      }
      case 'alpha': {
        if (!/^\p{L}+$/u.test(strVal)) {
          errors.push(formatMessage(key, 'alpha', `${label} must contain only alphabetic characters.`, options));
        }
        break;
      }
      case 'alphanum': {
        if (!/^[\p{L}\p{N}]+$/u.test(strVal)) {
          errors.push(formatMessage(key, 'alphanum', `${label} must contain only alphanumeric characters.`, options));
        }
        break;
      }
      case 'ascii': {
        if (!/^[\x00-\x7F]+$/.test(strVal)) {
          errors.push(formatMessage(key, 'ascii', `${label} must contain only ASCII characters.`, options));
        }
        break;
      }
      case 'slug': {
        if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(strVal)) {
          errors.push(formatMessage(key, 'slug', `${label} must be a valid lowercase URL slug.`, options));
        }
        break;
      }
      case 'lowercase': {
        if (strVal !== strVal.toLowerCase()) {
          errors.push(formatMessage(key, 'lowercase', `${label} must be lowercase.`, options));
        }
        break;
      }
      case 'uppercase': {
        if (strVal !== strVal.toUpperCase()) {
          errors.push(formatMessage(key, 'uppercase', `${label} must be uppercase.`, options));
        }
        break;
      }
      case 'startswith': {
        if (!strVal.startsWith(param)) {
          errors.push(formatMessage(key, 'startswith', `${label} must start with ${param}.`, options, param));
        }
        break;
      }
      case 'endswith': {
        if (!strVal.endsWith(param)) {
          errors.push(formatMessage(key, 'endswith', `${label} must end with ${param}.`, options, param));
        }
        break;
      }
      case 'contains': {
        if (!strVal.includes(param)) {
          errors.push(formatMessage(key, 'contains', `${label} must contain ${param}.`, options, param));
        }
        break;
      }
      case 'excludes': {
        if (strVal.includes(param)) {
          errors.push(formatMessage(key, 'excludes', `${label} must not contain ${param}.`, options, param));
        }
        break;
      }
      case 'hex': {
        if (!/^[0-9a-fA-F]+$/.test(strVal)) {
          errors.push(formatMessage(key, 'hex', `${label} must be a valid hexadecimal string.`, options));
        }
        break;
      }
      case 'base64': {
        if (!/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(trimmedStr) && !/^[A-Za-z0-9_-]+={0,2}$/.test(trimmedStr)) {
          errors.push(formatMessage(key, 'base64', `${label} must be a valid Base64 string.`, options));
        }
        break;
      }
      case 'semver': {
        if (!/^v?(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/.test(trimmedStr)) {
          errors.push(formatMessage(key, 'semver', `${label} must be a valid semantic version (vX.Y.Z).`, options));
        }
        break;
      }
      case 'json': {
        try {
          JSON.parse(strVal);
        } catch {
          errors.push(formatMessage(key, 'json', `${label} must be valid JSON.`, options));
        }
        break;
      }
      case 'luhn': {
        if (!checkLuhn(strVal)) {
          errors.push(formatMessage(key, 'luhn', `${label} failed checksum validation.`, options));
        }
        break;
      }
      case 'e164': {
        if (!/^\+[1-9]\d{6,14}$/.test(trimmedStr)) {
          errors.push(formatMessage(key, 'e164', `${label} must be a valid E.164 phone number.`, options));
        }
        break;
      }
      case 'iso3166_alpha2': {
        if (!/^[A-Z]{2}$/.test(strVal)) {
          errors.push(formatMessage(key, 'iso3166_alpha2', `${label} must be a valid 2-letter ISO country code.`, options));
        }
        break;
      }
      case 'iso4217': {
        if (!/^[A-Z]{3}$/.test(strVal)) {
          errors.push(formatMessage(key, 'iso4217', `${label} must be a valid 3-letter ISO currency code.`, options));
        }
        break;
      }
      case 'no_control_chars': {
        if (/[\x00-\x08\x0B\x0C\x0E-\x1F\x7F]/.test(strVal)) {
          errors.push(formatMessage(key, 'no_control_chars', `${label} contains disallowed control characters.`, options));
        }
        break;
      }
      case 'password_strength': {
        if (!checkPasswordStrength(strVal)) {
          errors.push(formatMessage(key, 'password_strength', `${label} does not meet password complexity requirements.`, options));
        }
        break;
      }
      case 'min':
      case 'gte': {
        const bound = Number(param);
        const m = extractMeasure(value, fieldType);
        if (Number.isFinite(bound) && m && m.measure < bound) {
          errors.push(formatMessage(key, name, `${label} must be at least ${bound}.`, options, String(bound)));
        }
        break;
      }
      case 'max':
      case 'lte': {
        const bound = Number(param);
        const m = extractMeasure(value, fieldType);
        if (Number.isFinite(bound) && m && m.measure > bound) {
          errors.push(formatMessage(key, name, `${label} must be at most ${bound}.`, options, String(bound)));
        }
        break;
      }
      case 'gt': {
        const bound = Number(param);
        const m = extractMeasure(value, fieldType);
        if (Number.isFinite(bound) && m && !(m.measure > bound)) {
          errors.push(formatMessage(key, 'gt', `${label} must be greater than ${bound}.`, options, String(bound)));
        }
        break;
      }
      case 'lt': {
        const bound = Number(param);
        const m = extractMeasure(value, fieldType);
        if (Number.isFinite(bound) && m && !(m.measure < bound)) {
          errors.push(formatMessage(key, 'lt', `${label} must be less than ${bound}.`, options, String(bound)));
        }
        break;
      }
      case 'len': {
        const expected = Number(param);
        const m = extractMeasure(value, fieldType);
        if (Number.isFinite(expected) && m && m.measure !== expected) {
          errors.push(formatMessage(key, 'len', `${label} must have length ${expected}.`, options, String(expected)));
        }
        break;
      }
      case 'between': {
        const range = parseBetweenRange(param);
        const m = extractMeasure(value, fieldType);
        if (range && m && (m.measure < range.min || m.measure > range.max)) {
          const rangeStr = `${range.min}..${range.max}`;
          errors.push(formatMessage(key, 'between', `${label} must be between ${rangeStr}.`, options, rangeStr));
        }
        break;
      }
      case 'eq': {
        if (strVal !== param) {
          errors.push(formatMessage(key, 'eq', `${label} must equal ${param}.`, options, param));
        }
        break;
      }
      case 'ne': {
        if (strVal === param) {
          errors.push(formatMessage(key, 'ne', `${label} must not equal ${param}.`, options, param));
        }
        break;
      }
      case 'oneof':
      case 'in':
      case 'enum': {
        const allowed = parseListOptions(param);
        if (allowed.length && !allowed.includes(strVal)) {
          const listStr = allowed.join(', ');
          errors.push(formatMessage(key, name, `${label} must be one of: ${listStr}.`, options, listStr));
        }
        break;
      }
      case 'not_in': {
        const denied = parseListOptions(param);
        if (denied.length && denied.includes(strVal)) {
          const listStr = denied.join(', ');
          errors.push(formatMessage(key, 'not_in', `${label} must not be one of: ${listStr}.`, options, listStr));
        }
        break;
      }
      case 'unique_items': {
        if (Array.isArray(value)) {
          const seen = new Set();
          for (const item of value) {
            const k = typeof item === 'object' ? JSON.stringify(item) : item;
            if (seen.has(k)) {
              errors.push(formatMessage(key, 'unique_items', `${label} must not contain duplicate items.`, options));
              break;
            }
            seen.add(k);
          }
        }
        break;
      }
      case 'confirmed': {
        const confirmField = param || `${key}_confirmation`;
        const confirmValue = getPathValue(values, confirmField);
        if (value !== confirmValue) {
          errors.push(formatMessage(key, 'confirmed', `${label} confirmation does not match.`, options, confirmField));
        }
        break;
      }
      case 'eqfield':
      case 'nefield':
      case 'gtfield':
      case 'gtefield':
      case 'ltfield':
      case 'ltefield': {
        const otherField = param.trim();
        const otherValue = getPathValue(values, otherField);
        const otherLabel = options.labels?.[otherField] || otherField;
        const m1 = extractMeasure(value, fieldType);
        const m2 = extractMeasure(otherValue, options.fields?.[otherField]?.type || fieldType);
        let ok = true;
        if (name === 'eqfield') ok = String(value ?? '') === String(otherValue ?? '');
        else if (name === 'nefield') ok = String(value ?? '') !== String(otherValue ?? '');
        else if (m1 && m2 && m1.kind === 'number' && m2.kind === 'number') {
          if (name === 'gtfield') ok = m1.measure > m2.measure;
          else if (name === 'gtefield') ok = m1.measure >= m2.measure;
          else if (name === 'ltfield') ok = m1.measure < m2.measure;
          else if (name === 'ltefield') ok = m1.measure <= m2.measure;
        } else {
          const s1 = String(value ?? '');
          const s2 = String(otherValue ?? '');
          if (name === 'gtfield') ok = s1 > s2;
          else if (name === 'gtefield') ok = s1 >= s2;
          else if (name === 'ltfield') ok = s1 < s2;
          else if (name === 'ltefield') ok = s1 <= s2;
        }
        if (!ok) {
          const defaults = {
            eqfield: `${label} must match ${otherLabel}.`,
            nefield: `${label} must differ from ${otherLabel}.`,
            gtfield: `${label} must be greater than ${otherLabel}.`,
            gtefield: `${label} must be greater than or equal to ${otherLabel}.`,
            ltfield: `${label} must be less than ${otherLabel}.`,
            ltefield: `${label} must be less than or equal to ${otherLabel}.`,
          };
          errors.push(formatMessage(key, name, defaults[name], options, otherLabel));
        }
        break;
      }
      case 'regex':
      case 'pattern': {
        if (param) {
          try {
            const re = new RegExp(param);
            if (!re.test(strVal)) {
              errors.push(formatMessage(key, name, `${label} has an invalid format.`, options, param));
            }
          } catch {}
        }
        break;
      }
      default:
        break;
    }

    if ((bail || options.stopOnFirstError) && errors.length > beforeCount) {
      return errors;
    }
  }

  return errors;
}

export function validateSchemaSync(values = {}, rulesOrSchema = {}, rawOptions = {}) {
  const { rulesMap, options } = unwrapSchemaInput(rulesOrSchema, rawOptions);
  const errors = Object.create(null);
  let valid = true;

  for (const key of Object.keys(rulesMap || {})) {
    const fieldErrors = validateFieldSync(key, values, rulesMap, options);
    if (fieldErrors.length > 0) {
      errors[key] = fieldErrors;
      valid = false;
      if (options.stopOnFirstError) {
        return Object.freeze({ valid, errors });
      }
    }
  }

  // Evaluate multi-field group constraints exported from Go MapSchema
  const groups = Array.isArray(options.groups) ? options.groups : [];
  for (const g of groups) {
    if (!g || !Array.isArray(g.fields) || g.fields.length === 0) continue;
    let presentCount = 0;
    for (const f of g.fields) {
      const val = getPathValue(values, f);
      const fType = options.fields?.[f]?.type || '';
      if (!isEmptyValue(val, fType)) {
        presentCount++;
      }
    }
    const primaryField = g.fields[0];
    const param = g.fields.join(', ');
    let msg = '';
    if (g.kind === 'at_least_one' && presentCount === 0) {
      msg = g.message || formatMessage(primaryField, 'at_least_one', `At least one of [${param}] must be provided.`, options, param);
    } else if (g.kind === 'exactly_one' && presentCount !== 1) {
      msg = g.message || formatMessage(primaryField, 'exactly_one', `Exactly one of [${param}] must be provided.`, options, param);
    } else if (g.kind === 'mutually_exclusive' && presentCount > 1) {
      msg = g.message || formatMessage(primaryField, 'mutually_exclusive', `Fields [${param}] are mutually exclusive.`, options, param);
    }
    if (msg) {
      if (!errors[primaryField]) errors[primaryField] = [];
      errors[primaryField].push(msg);
      valid = false;
      if (options.stopOnFirstError) break;
    }
  }

  return Object.freeze({
    valid,
    errors,
  });
}

export class SchemaValidator {
  constructor(rulesOrSchema = {}, options = {}) {
    const unwrapped = unwrapSchemaInput(rulesOrSchema, options);
    this.rules = { ...(unwrapped.rulesMap || {}) };
    this.options = { ...(unwrapped.options || {}) };
  }

  static fromIsomorphicSchema(schema = {}, options = {}) {
    return new SchemaValidator(schema, options);
  }

  validateField(field, values = {}, options = {}) {
    return validateFieldSync(field, values, this.rules, { ...this.options, ...options });
  }

  validate(values = {}, options = {}) {
    return validateSchemaSync(values, this.rules, { ...this.options, ...options });
  }

  validateAll(values = {}, options = {}) {
    return this.validate(values, options);
  }
}

export function createSchemaValidator(rulesOrSchema = {}, options = {}) {
  return new SchemaValidator(rulesOrSchema, options);
}

/**
 * Synchronizes native HTML5 `:user-invalid` / `checkValidity()` with `aria-invalid`
 * on `blur` (`focusout`), `input`, and `submit` events without premature warnings while typing.
 */
export function syncFormAccessibility(root) {
  if (!root || typeof root.addEventListener !== 'function') return () => {};
  const syncControl = (el) => {
    if (!el || typeof el.checkValidity !== 'function') return;
    const valid = el.checkValidity();
    if (!valid) {
      el.setAttribute('aria-invalid', 'true');
    } else {
      el.removeAttribute('aria-invalid');
    }
  };
  const onBlur = (e) => {
    if (e.target && typeof e.target.checkValidity === 'function') {
      syncControl(e.target);
    }
  };
  const onInput = (e) => {
    if (e.target && e.target.hasAttribute?.('aria-invalid') && typeof e.target.checkValidity === 'function') {
      if (e.target.checkValidity()) {
        e.target.removeAttribute('aria-invalid');
      }
    }
  };
  const onSubmit = () => {
    if (typeof root.querySelectorAll === 'function') {
      root.querySelectorAll('input, textarea, select').forEach(syncControl);
    }
  };
  root.addEventListener('blur', onBlur, true);
  root.addEventListener('input', onInput);
  root.addEventListener('submit', onSubmit);
  return () => {
    root.removeEventListener('blur', onBlur, true);
    root.removeEventListener('input', onInput);
    root.removeEventListener('submit', onSubmit);
  };
}

export default SchemaValidator;
