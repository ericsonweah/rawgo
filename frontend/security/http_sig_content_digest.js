'use strict';

/**
 * @rawgo/frontend/security/http-sig-content-digest (v1.14.0)
 *
 * Zero-dependency Browser/Node ESM security module providing:
 *  1. RFC 9530 `computeContentDigestHeader` & `verifyContentDigestHeader` (`sha-256=:<base64>:`).
 *  2. RFC 9421 Canonical HTTP Message Signatures (`Signature-Input` & `Signature`) supporting
 *     WebCrypto `ed25519`, `ecdsa-p256-sha256`, and Post-Quantum Composite `mldsa65-ed25519`
 *     (WebCrypto `Ed25519` + pure-ESM FIPS 204 `ML-DSA-65` reused from `../auth/pqc_hybrid.js`)
 *     with bounded replay-window nonce enforcement.
 *  3. W3C Trusted Types & CSP Nonce Guard (`installRawGoTrustedTypesPolicy`, `CSPNonceGuard`).
 */

import {
  ALG_MLDSA65_ED25519,
  COMPOSITE_PQ_JWK_KTY,
  COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519,
  COMPOSITE_PQ_SEED_BYTES,
  MLDSA65_SIGNATURE_BYTES,
  ED25519_SIGNATURE_BYTES,
  COMPOSITE_PQ_SIGNATURE_BYTES,
  encodeBase64URL,
  deriveMLDSA65KeyPair,
  signMLDSA65Deterministic,
  verifyMLDSA65,
  buildCompositePQSigningInput,
  validateCompositePQPublicJWK,
  computeCompositePQJWKThumbprint,
} from '../auth/pqc_hybrid.js';

export const HTTP_SIG_ALG_ED25519 = 'ed25519';
export const HTTP_SIG_ALG_ECDSA_P256_SHA256 = 'ecdsa-p256-sha256';
export const HTTP_SIG_ALG_MLDSA65_ED25519 = 'mldsa65-ed25519';
export const COMPOSITE_PQ_HTTP_SIG_CONTEXT = 'RFC9421-HTTP-Message-Signatures';
export const DEFAULT_TRUSTED_TYPES_POLICY_NAME = 'rawgo#security';

const ED25519_PKCS8_PREFIX = new Uint8Array([
  0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06,
  0x03, 0x2b, 0x65, 0x70, 0x04, 0x22, 0x04, 0x20,
]);

const DERIVED_COMPONENTS = new Set([
  '@method',
  '@target-uri',
  '@authority',
  '@scheme',
  '@request-target',
  '@path',
  '@query',
  '@status',
]);

const FORBIDDEN_CONTAINER_BLOCK_RE = /<\s*(script|iframe|object|style|template|frameset)\b[^>]*>[\s\S]*?<\s*\/\s*\1\s*>/gi;
const FORBIDDEN_HTML_TAGS_RE = /<\s*\/?\s*(?:script|iframe|object|embed|applet|base|meta|link|style|template|form|frame|frameset)\b[^>]*>/gi;
const INLINE_EVENT_ATTR_RE = /\s+on[a-z0-9_-]+\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)/gi;
const DANGEROUS_URI_ATTR_RE = /\s+(?:href|src|xlink:href|action|formaction|srcdoc|background|poster)\s*=\s*(?:"\s*(?:javascript:|vbscript:|data:(?!image\/(?:png|jpeg|gif|webp);base64,))[^"]*"|'\s*(?:javascript:|vbscript:|data:(?!image\/(?:png|jpeg|gif|webp);base64,))[^']*'|(?:\s*(?:javascript:|vbscript:|data:)[^\s>]*))/gi;

const textEncoder = new TextEncoder();

function getCrypto(override) {
  const c = override || globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (crypto.subtle + crypto.getRandomValues) is required');
  }
  return c;
}

function toBodyBytes(body) {
  if (body === undefined || body === null) return new Uint8Array(0);
  if (typeof body === 'string') return textEncoder.encode(body);
  if (body instanceof Uint8Array) return body;
  if (ArrayBuffer.isView(body)) {
    return new Uint8Array(body.buffer, body.byteOffset, body.byteLength);
  }
  if (body instanceof ArrayBuffer) return new Uint8Array(body);
  throw new TypeError('Unsupported HTTP body type');
}

function concatBytes(...arrays) {
  let total = 0;
  for (const a of arrays) total += a.byteLength;
  const out = new Uint8Array(total);
  let off = 0;
  for (const a of arrays) {
    out.set(a, off);
    off += a.byteLength;
  }
  return out;
}

function constantTimeEqual(a, b) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array) || a.length !== b.length) {
    return false;
  }
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a[i] ^ b[i];
  return diff === 0;
}

function bytesToStdBase64(bytes) {
  const u8 = toBodyBytes(bytes);
  if (typeof Buffer !== 'undefined') {
    return Buffer.from(u8.buffer, u8.byteOffset, u8.byteLength).toString('base64');
  }
  let bin = '';
  for (let i = 0; i < u8.length; i++) bin += String.fromCharCode(u8[i]);
  return btoa(bin);
}

function decodeStrictStdBase64(b64) {
  if (typeof b64 !== 'string' || b64.length === 0 || b64.length % 4 !== 0 || !/^[A-Za-z0-9+/]+={0,2}$/.test(b64)) {
    throw new Error('Invalid canonical RFC 4648 base64 byte sequence');
  }
  let out;
  if (typeof Buffer !== 'undefined') {
    const buf = Buffer.from(b64, 'base64');
    out = new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength).slice();
  } else {
    const bin = atob(b64);
    out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  }
  if (bytesToStdBase64(out) !== b64) {
    throw new Error('Non-canonical base64 padding or tail bits');
  }
  return out;
}

function assertNoForbiddenHeaderChars(val, label) {
  const s = String(val);
  if (s.includes('\r') || s.includes('\n') || s.includes('\0')) {
    throw new Error(`Forbidden CR/LF/NUL character in ${label}`);
  }
}

function trimOWS(s) {
  return String(s).replace(/^[ \t]+|[ \t]+$/g, '');
}

function isHTTPToken(s) {
  return /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/.test(s);
}

function isRFC8941Key(s) {
  return /^[a-z*][a-z0-9_\-.*]{0,63}$/.test(s);
}

function formatRFC8941String(s) {
  const str = String(s);
  for (let i = 0; i < str.length; i++) {
    const code = str.charCodeAt(i);
    if (code < 0x20 || code > 0x7e) {
      throw new Error('Invalid non-printable character in RFC 8941 string');
    }
  }
  return `"${str.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`;
}

// ============================================================================
// 1. RFC 9530 `Content-Digest` (`sha-256=:<StdBase64>:`)
// ============================================================================

/**
 * Computes an RFC 9530 `Content-Digest` header value (`"sha-256=:<StdBase64>:"`).
 */
export async function computeContentDigestHeader(body, options = {}) {
  const cryptoObj = getCrypto(options.crypto);
  const bytes = toBodyBytes(body);
  const sum = new Uint8Array(await cryptoObj.subtle.digest('SHA-256', bytes));
  return `sha-256=:${bytesToStdBase64(sum)}:`;
}

function splitRFC8941TopLevelComma(raw) {
  const s = String(raw || '');
  const parts = [];
  let inQuotes = false;
  let inBytes = false;
  let inParens = false;
  let start = 0;

  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if (inQuotes) {
      if (ch === '\\') {
        i++;
        if (i >= s.length) throw new Error('Unterminated escape in RFC 8941 string');
        continue;
      }
      if (ch === '"') inQuotes = false;
      continue;
    }
    if (inBytes) {
      if (ch === ':') inBytes = false;
      continue;
    }
    if (ch === '"') inQuotes = true;
    else if (ch === ':') inBytes = true;
    else if (ch === '(') {
      if (inParens) throw new Error('Nested RFC 8941 inner list');
      inParens = true;
    } else if (ch === ')') {
      if (!inParens) throw new Error('Unmatched closing parenthesis');
      inParens = false;
    } else if (ch === ',' && !inParens) {
      const member = trimOWS(s.slice(start, i));
      if (!member) throw new Error('Empty RFC 8941 dictionary member');
      parts.push(member);
      start = i + 1;
    }
  }
  if (inQuotes || inBytes || inParens) {
    throw new Error('Unterminated RFC 8941 structured field');
  }
  const tail = trimOWS(s.slice(start));
  if (tail) parts.push(tail);
  return parts;
}

/**
 * Verifies an RFC 9530 `Content-Digest` dictionary header (`sha-256=:<base64>:`) against `body` in constant time.
 */
export async function verifyContentDigestHeader(headerValue, body, options = {}) {
  const raw = String(headerValue || '').trim();
  if (!raw) throw new Error('Missing Content-Digest header');
  assertNoForbiddenHeaderChars(raw, 'Content-Digest');

  const members = splitRFC8941TopLevelComma(raw);
  if (members.length === 0) throw new Error('Empty Content-Digest dictionary');

  const seenKeys = new Set();
  let expectedSHA256 = null;
  for (const member of members) {
    const eq = member.indexOf('=');
    if (eq <= 0) throw new Error('Malformed Content-Digest dictionary member');
    const key = member.slice(0, eq);
    if (!isRFC8941Key(key) || seenKeys.has(key)) {
      throw new Error(`Invalid or duplicate Content-Digest key "${key}"`);
    }
    seenKeys.add(key);

    const valPart = member.slice(eq + 1);
    if (!valPart.startsWith(':')) continue;
    const endColon = valPart.indexOf(':', 1);
    if (endColon < 0) throw new Error('Unterminated Content-Digest byte sequence');
    const rest = trimOWS(valPart.slice(endColon + 1));
    if (rest && !rest.startsWith(';')) {
      throw new Error('Malformed trailing tokens in Content-Digest');
    }
    if (key === 'sha-256') {
      const decoded = decodeStrictStdBase64(valPart.slice(1, endColon));
      if (decoded.length !== 32) throw new Error('Invalid sha-256 digest length');
      expectedSHA256 = decoded;
    }
  }
  if (!expectedSHA256) {
    throw new Error('Content-Digest dictionary does not contain sha-256');
  }

  const cryptoObj = getCrypto(options.crypto);
  const actual = new Uint8Array(await cryptoObj.subtle.digest('SHA-256', toBodyBytes(body)));
  if (!constantTimeEqual(expectedSHA256, actual)) {
    throw new Error('RFC 9530 Content-Digest sha-256 mismatch');
  }
  return true;
}

// ============================================================================
// 2. RFC 9421 Canonical Base + `mldsa65-ed25519` / `ed25519` Signer & Verifier
// ============================================================================

function collectNormalizedHeaders(headersInput) {
  const map = new Map();
  if (!headersInput) return map;

  const appendEntry = (rawName, rawVal) => {
    const name = String(rawName || '').trim().toLowerCase();
    if (!name || !isHTTPToken(name)) {
      throw new Error(`Invalid HTTP header name "${rawName}"`);
    }
    const valStr = String(rawVal ?? '');
    assertNoForbiddenHeaderChars(valStr, `header "${name}"`);
    if (!map.has(name)) map.set(name, []);
    map.get(name).push(trimOWS(valStr));
  };

  if (typeof Headers !== 'undefined' && headersInput instanceof Headers) {
    headersInput.forEach((v, k) => appendEntry(k, v));
  } else if (Array.isArray(headersInput)) {
    for (const pair of headersInput) {
      if (!Array.isArray(pair) || pair.length < 2) throw new Error('Invalid header tuple');
      appendEntry(pair[0], pair[1]);
    }
  } else if (typeof headersInput === 'object') {
    for (const [k, v] of Object.entries(headersInput)) {
      if (v === undefined || v === null) continue;
      if (Array.isArray(v)) {
        for (const item of v) appendEntry(k, item);
      } else {
        appendEntry(k, v);
      }
    }
  }
  return map;
}

export function serializeSignatureParams(params = {}) {
  const components = Array.isArray(params.components) ? params.components : [];
  const seen = new Set();
  const quoted = [];
  for (const rawComp of components) {
    const c = String(rawComp || '');
    assertNoForbiddenHeaderChars(c, 'component identifier');
    if (c.startsWith('@')) {
      if (!DERIVED_COMPONENTS.has(c)) {
        throw new Error(`Unsupported RFC 9421 derived component "${c}"`);
      }
    } else if (c !== c.toLowerCase() || !isHTTPToken(c)) {
      throw new Error(`RFC 9421 HTTP field component "${c}" must be lowercase token`);
    }
    if (seen.has(c)) throw new Error(`Duplicate covered component "${c}"`);
    seen.add(c);
    quoted.push(`"${c}"`);
  }

  let out = `(${quoted.join(' ')})`;
  if (params.created !== undefined && params.created !== null) {
    if (!Number.isInteger(params.created) || params.created < 0) {
      throw new Error('RFC 9421 created must be a non-negative integer');
    }
    out += `;created=${params.created}`;
  }
  if (params.expires !== undefined && params.expires !== null) {
    if (!Number.isInteger(params.expires) || params.expires < 0) {
      throw new Error('RFC 9421 expires must be a non-negative integer');
    }
    out += `;expires=${params.expires}`;
  }
  if (params.keyid) out += `;keyid=${formatRFC8941String(params.keyid)}`;
  if (params.alg) out += `;alg=${formatRFC8941String(params.alg)}`;
  if (params.nonce) out += `;nonce=${formatRFC8941String(params.nonce)}`;
  if (params.tag) out += `;tag=${formatRFC8941String(params.tag)}`;
  return out;
}

/**
 * Constructs the canonical RFC 9421 §2.5 signature base string, matching Go `BuildRFC9421SignatureBase` byte-for-byte.
 */
export function buildCanonicalHTTPMessageSignatureBase(requestInit, params = {}) {
  if (!requestInit || typeof requestInit !== 'object') {
    throw new Error('buildCanonicalHTTPMessageSignatureBase requires requestInit');
  }
  const sigParamsStr = params.rawSerializedParams || serializeSignatureParams(params);
  const headerMap = collectNormalizedHeaders(requestInit.headers);

  let parsedURL = null;
  if (requestInit.url !== undefined && requestInit.url !== null) {
    const rawURL = String(requestInit.url);
    assertNoForbiddenHeaderChars(rawURL, 'request url');
    parsedURL = new URL(rawURL);
  }

  const resolveDerived = (comp) => {
    switch (comp) {
      case '@method': {
        const m = String(requestInit.method || 'GET').trim().toUpperCase();
        if (!isHTTPToken(m)) throw new Error(`Invalid @method "${m}"`);
        return m;
      }
      case '@scheme': {
        if (!parsedURL) throw new Error('@scheme requires url');
        const s = parsedURL.protocol.replace(/:$/, '').toLowerCase();
        if (s !== 'http' && s !== 'https') throw new Error(`Unsupported @scheme "${s}"`);
        return s;
      }
      case '@authority': {
        if (parsedURL) return parsedURL.host.toLowerCase();
        const hostVals = headerMap.get('host');
        if (!hostVals?.length) throw new Error('Missing @authority');
        return hostVals[0].toLowerCase();
      }
      case '@path': {
        if (!parsedURL) throw new Error('@path requires url');
        return parsedURL.pathname || '/';
      }
      case '@query': {
        if (!parsedURL) return '?';
        return parsedURL.search ? parsedURL.search : '?';
      }
      case '@request-target': {
        if (!parsedURL) throw new Error('@request-target requires url');
        const p = parsedURL.pathname || '/';
        if (parsedURL.search) return `${p}${parsedURL.search}`;
        if (parsedURL.href.includes('?')) return `${p}?`;
        return p;
      }
      case '@target-uri': {
        return `${resolveDerived('@scheme')}://${resolveDerived('@authority')}${resolveDerived('@request-target')}`;
      }
      case '@status': {
        const code = params.status ?? requestInit.status;
        if (!Number.isInteger(code) || code < 100 || code > 599) {
          throw new Error('@status requires valid 3-digit HTTP status');
        }
        return String(code);
      }
      default:
        throw new Error(`Unsupported derived component "${comp}"`);
    }
  };

  const lines = [];
  for (const comp of params.components || []) {
    let val;
    if (comp.startsWith('@')) {
      val = resolveDerived(comp);
    } else if (comp === 'host' && !headerMap.has('host') && parsedURL) {
      val = parsedURL.host.toLowerCase();
    } else {
      const vals = headerMap.get(comp);
      if (!vals?.length) throw new Error(`Missing covered HTTP header component "${comp}"`);
      val = vals.join(', ');
    }
    assertNoForbiddenHeaderChars(val, `component "${comp}"`);
    lines.push(`"${comp}": ${val}`);
  }
  lines.push(`"@signature-params": ${sigParamsStr}`);
  return lines.join('\n');
}

function consumeQuotedString(str, start) {
  if (str[start] !== '"') throw new Error('Expected opening quote');
  let out = '';
  for (let i = start + 1; i < str.length; i++) {
    const ch = str[i];
    if (ch === '\\') {
      i++;
      if (i >= str.length || (str[i] !== '"' && str[i] !== '\\')) {
        throw new Error('Invalid escape sequence');
      }
      out += str[i];
      continue;
    }
    if (ch === '"') return { value: out, next: i + 1 };
    const code = ch.charCodeAt(0);
    if (code < 0x20 || code > 0x7e) throw new Error('Invalid char in RFC 8941 string');
    out += ch;
  }
  throw new Error('Unterminated RFC 8941 string');
}

function parseSignatureInputDictionary(rawHeader) {
  const members = splitRFC8941TopLevelComma(rawHeader);
  const out = new Map();
  for (const m of members) {
    const eq = m.indexOf('=');
    if (eq <= 0) throw new Error('Malformed Signature-Input member');
    const label = m.slice(0, eq);
    if (!isRFC8941Key(label) || out.has(label)) {
      throw new Error(`Invalid or duplicate Signature-Input label "${label}"`);
    }
    const val = trimOWS(m.slice(eq + 1));
    if (!val.startsWith('(')) throw new Error('Signature-Input member must start with "("');

    let i = 1;
    const components = [];
    const seenComps = new Set();
    while (i < val.length) {
      while (i < val.length && val[i] === ' ') i++;
      if (val[i] === ')') {
        i++;
        break;
      }
      const { value: comp, next } = consumeQuotedString(val, i);
      if (comp.startsWith('@')) {
        if (!DERIVED_COMPONENTS.has(comp)) throw new Error(`Unsupported derived component "${comp}"`);
      } else if (comp !== comp.toLowerCase() || !isHTTPToken(comp)) {
        throw new Error(`Invalid field component "${comp}"`);
      }
      if (seenComps.has(comp)) throw new Error(`Duplicate component "${comp}"`);
      seenComps.add(comp);
      components.push(comp);
      i = next;
      if (i < val.length && val[i] !== ' ' && val[i] !== ')') {
        throw new Error('Malformed Signature-Input inner list delimiter');
      }
    }

    const parsed = { label, components, rawSerializedParams: val };
    const seenParams = new Set();
    while (i < val.length) {
      while (i < val.length && (val[i] === ' ' || val[i] === '\t')) i++;
      if (i >= val.length) break;
      if (val[i] !== ';') throw new Error('Expected ";" in Signature-Input parameters');
      i++;
      while (i < val.length && (val[i] === ' ' || val[i] === '\t')) i++;
      const keyStart = i;
      while (i < val.length && val[i] !== '=' && val[i] !== ';' && val[i] !== ' ' && val[i] !== '\t') i++;
      const pKey = val.slice(keyStart, i);
      if (!isRFC8941Key(pKey) || seenParams.has(pKey)) {
        throw new Error(`Invalid or duplicate signature parameter "${pKey}"`);
      }
      seenParams.add(pKey);
      if (i >= val.length || val[i] !== '=') {
        parsed[pKey] = true;
        continue;
      }
      i++;
      if (val[i] === '"') {
        const { value: sVal, next } = consumeQuotedString(val, i);
        i = next;
        parsed[pKey] = sVal;
      } else if (/[-0-9]/.test(val[i])) {
        const numStart = i;
        if (val[i] === '-') i++;
        while (i < val.length && /[0-9]/.test(val[i])) i++;
        const n = Number.parseInt(val.slice(numStart, i), 10);
        if (!Number.isSafeInteger(n) || n < 0) throw new Error(`Invalid integer parameter "${pKey}"`);
        parsed[pKey] = n;
      } else {
        while (i < val.length && val[i] !== ';' && val[i] !== ' ' && val[i] !== '\t') i++;
      }
    }
    out.set(label, parsed);
  }
  return out;
}

function parseSignatureDictionary(rawHeader) {
  const members = splitRFC8941TopLevelComma(rawHeader);
  const out = new Map();
  for (const m of members) {
    const eq = m.indexOf('=');
    if (eq <= 0) throw new Error('Malformed Signature dictionary member');
    const label = m.slice(0, eq);
    if (!isRFC8941Key(label) || out.has(label)) {
      throw new Error(`Invalid or duplicate Signature label "${label}"`);
    }
    const valPart = trimOWS(m.slice(eq + 1));
    if (!valPart.startsWith(':')) throw new Error('Signature value must be an RFC 8941 byte sequence');
    const endColon = valPart.indexOf(':', 1);
    if (endColon < 0) throw new Error('Unterminated Signature byte sequence');
    const sigBytes = decodeStrictStdBase64(valPart.slice(1, endColon));
    if (sigBytes.length === 0) throw new Error('Empty signature bytes');
    out.set(label, sigBytes);
  }
  return out;
}

export class HTTPSignatureReplayWindowCache {
  #maxEntries;
  #defaultTTLSeconds;
  #entries = new Map();

  constructor({ maxEntries = 8192, defaultTTLSeconds = 600 } = {}) {
    this.#maxEntries = maxEntries > 0 ? maxEntries : 8192;
    this.#defaultTTLSeconds = defaultTTLSeconds > 0 ? defaultTTLSeconds : 600;
  }

  checkAndRecord(scopeKey, nonce, expiresAtSeconds, nowSeconds = Math.floor(Date.now() / 1000)) {
    if (!nonce) return;
    const compositeKey = `${scopeKey || 'default'}:${nonce}`;
    const existingExp = this.#entries.get(compositeKey);
    if (existingExp !== undefined) {
      if (nowSeconds < existingExp) {
        throw new Error('Replayed RFC 9421 HTTP message signature nonce rejected');
      }
      this.#entries.delete(compositeKey);
    }

    if (this.#entries.size >= this.#maxEntries) {
      for (const [k, exp] of this.#entries) {
        if (nowSeconds >= exp) this.#entries.delete(k);
      }
      while (this.#entries.size >= this.#maxEntries) {
        const oldest = this.#entries.keys().next().value;
        this.#entries.delete(oldest);
      }
    }

    const ttlExp = Number.isInteger(expiresAtSeconds) && expiresAtSeconds > nowSeconds
      ? expiresAtSeconds
      : nowSeconds + this.#defaultTTLSeconds;
    this.#entries.set(compositeKey, ttlExp);
  }
}

/**
 * Deterministically derives a hybrid Post-Quantum (`mldsa65-ed25519`) RFC 9421 HTTP signer/verifier
 * from a 64-byte seed (`mldsa65_seed[32] || ed25519_seed[32]`), matching Go `DeriveCompositePQKeyPair`.
 */
export async function derivePQCompositeHTTPSigner(seed64, options = {}) {
  const cryptoObj = getCrypto(options.crypto);
  const seed = toBodyBytes(seed64);
  if (seed.length !== COMPOSITE_PQ_SEED_BYTES) {
    throw new Error(`Composite PQ seed must be ${COMPOSITE_PQ_SEED_BYTES} bytes`);
  }
  const mldsaKey = deriveMLDSA65KeyPair(seed.subarray(0, 32));
  const pkcs8 = concatBytes(ED25519_PKCS8_PREFIX, seed.subarray(32, 64));
  const edPrivKey = await cryptoObj.subtle.importKey('pkcs8', pkcs8, { name: 'Ed25519' }, true, ['sign']);
  const exportedEd = await cryptoObj.subtle.exportKey('jwk', edPrivKey);

  const publicJWK = Object.freeze({
    kty: COMPOSITE_PQ_JWK_KTY,
    alg: ALG_MLDSA65_ED25519,
    x_mldsa65: encodeBase64URL(mldsaKey.publicKey),
    x_ed25519: exportedEd.x,
  });
  const jkt = await computeCompositePQJWKThumbprint(publicJWK);
  return Object.freeze({
    alg: HTTP_SIG_ALG_MLDSA65_ED25519,
    jkt,
    publicJWK,
    mldsaKey,
    edPrivKey,
  });
}

export async function generatePQCompositeHTTPSigner(options = {}) {
  const cryptoObj = getCrypto(options.crypto);
  const seed64 = cryptoObj.getRandomValues(new Uint8Array(COMPOSITE_PQ_SEED_BYTES));
  try {
    return await derivePQCompositeHTTPSigner(seed64, options);
  } finally {
    seed64.fill(0);
  }
}

/**
 * Signs an HTTP request under RFC 9421 + RFC 9530 `Content-Digest`, supporting classical
 * WebCrypto (`ed25519`, `ecdsa-p256-sha256`) and Post-Quantum Composite (`mldsa65-ed25519`).
 */
export async function signHTTPMessage(request, options = {}) {
  if (!request || typeof request !== 'object') {
    throw new Error('signHTTPMessage requires a request object');
  }
  const cryptoObj = getCrypto(options.crypto);
  const label = String(options.label || 'sig1').trim();
  if (!isRFC8941Key(label)) throw new Error(`Invalid RFC 9421 label "${label}"`);

  const alg = String(options.alg || options.signer?.alg || HTTP_SIG_ALG_MLDSA65_ED25519).trim();
  const outHeaders = {};
  if (request.headers && typeof request.headers === 'object') {
    if (typeof Headers !== 'undefined' && request.headers instanceof Headers) {
      request.headers.forEach((v, k) => { outHeaders[k] = v; });
    } else if (Array.isArray(request.headers)) {
      for (const [k, v] of request.headers) outHeaders[k] = v;
    } else {
      Object.assign(outHeaders, request.headers);
    }
  }

  const hasBody = request.body !== undefined && request.body !== null;
  const existingDigestKey = Object.keys(outHeaders).find((k) => k.toLowerCase() === 'content-digest');
  const requestedComps = Array.isArray(options.components)
    ? options.components.map((c) => String(c).trim().toLowerCase())
    : null;
  const needDigest = Boolean(
    options.includeContentDigest
    || hasBody
    || existingDigestKey
    || (requestedComps && requestedComps.includes('content-digest')),
  );

  let contentDigest = existingDigestKey ? outHeaders[existingDigestKey] : '';
  if (needDigest && !contentDigest) {
    contentDigest = await computeContentDigestHeader(request.body, { crypto: cryptoObj });
    outHeaders['Content-Digest'] = contentDigest;
  }

  let components = requestedComps;
  if (!components || components.length === 0) {
    components = ['@method', '@target-uri', '@authority'];
    if (needDigest) components.push('content-digest');
  } else if (options.includeContentDigest && !components.includes('content-digest')) {
    components.push('content-digest');
  }

  const created = typeof options.created === 'number'
    ? options.created
    : Math.floor(Date.now() / 1000);
  const ttlSeconds = options.ttlSeconds ?? 300;
  const expires = options.omitExpires
    ? undefined
    : (typeof options.expires === 'number' ? options.expires : created + ttlSeconds);

  let nonce = options.nonce ?? '';
  if (!nonce && !options.disableAutoNonce) {
    nonce = encodeBase64URL(cryptoObj.getRandomValues(new Uint8Array(16)));
  }
  const keyid = options.keyid || options.signer?.jkt || '';

  const params = {
    components,
    created,
    expires,
    keyid,
    alg,
    nonce,
    tag: options.tag || '',
  };
  const serializedParams = serializeSignatureParams(params);
  const signatureBase = buildCanonicalHTTPMessageSignatureBase(
    { ...request, headers: outHeaders },
    { ...params, rawSerializedParams: serializedParams },
  );
  const baseBytes = textEncoder.encode(signatureBase);

  let sigBytes;
  if (alg === HTTP_SIG_ALG_MLDSA65_ED25519) {
    const signer = options.signer;
    if (!signer?.mldsaKey || !signer?.edPrivKey) {
      throw new Error('mldsa65-ed25519 signing requires a PQ composite signer from derivePQCompositeHTTPSigner/generatePQCompositeHTTPSigner');
    }
    const ctxStr = options.context || COMPOSITE_PQ_HTTP_SIG_CONTEXT;
    const mPrime = buildCompositePQSigningInput(baseBytes, ctxStr);
    const mlSig = signMLDSA65Deterministic(signer.mldsaKey, mPrime, COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519);
    const edSig = new Uint8Array(await cryptoObj.subtle.sign({ name: 'Ed25519' }, signer.edPrivKey, mPrime));
    sigBytes = concatBytes(mlSig, edSig);
  } else if (alg === HTTP_SIG_ALG_ED25519) {
    if (!options.privateKey) throw new Error('ed25519 signing requires WebCrypto privateKey');
    sigBytes = new Uint8Array(await cryptoObj.subtle.sign({ name: 'Ed25519' }, options.privateKey, baseBytes));
  } else if (alg === HTTP_SIG_ALG_ECDSA_P256_SHA256) {
    if (!options.privateKey) throw new Error('ecdsa-p256-sha256 signing requires WebCrypto privateKey');
    sigBytes = new Uint8Array(
      await cryptoObj.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, options.privateKey, baseBytes),
    );
  } else {
    throw new Error(`Unsupported HTTP signature algorithm "${alg}"`);
  }

  const signatureInput = `${label}=${serializedParams}`;
  const signature = `${label}=:${bytesToStdBase64(sigBytes)}:`;
  outHeaders['Signature-Input'] = signatureInput;
  outHeaders.Signature = signature;

  return {
    headers: outHeaders,
    contentDigest,
    signatureInput,
    signature,
    signatureBase,
    params,
  };
}

export async function signPQCompositeHTTPMessage(request, signer, options = {}) {
  return signHTTPMessage(request, {
    ...options,
    alg: HTTP_SIG_ALG_MLDSA65_ED25519,
    signer,
  });
}

/**
 * Verifies an RFC 9421 + RFC 9530 HTTP Message Signature, enforcing dual FIPS 204 `ML-DSA-65` + `Ed25519`
 * cryptographic verification when `alg="mldsa65-ed25519"`, `Content-Digest` integrity, and replay-window nonces.
 */
export async function verifyHTTPMessage(request, options = {}) {
  if (!request || typeof request !== 'object') {
    throw new Error('verifyHTTPMessage requires a request object');
  }
  const cryptoObj = getCrypto(options.crypto);
  const headerMap = collectNormalizedHeaders(request.headers);

  const sigInputRaw = headerMap.get('signature-input')?.join(', ') || '';
  const sigRaw = headerMap.get('signature')?.join(', ') || '';
  if (!sigInputRaw || !sigRaw) {
    throw new Error('Missing Signature-Input or Signature header');
  }

  const inputDict = parseSignatureInputDictionary(sigInputRaw);
  const sigDict = parseSignatureDictionary(sigRaw);

  let targetLabel = options.label ? String(options.label).trim() : '';
  if (!targetLabel) {
    for (const lbl of inputDict.keys()) {
      if (sigDict.has(lbl)) {
        targetLabel = lbl;
        break;
      }
    }
  }
  if (!targetLabel || !inputDict.has(targetLabel) || !sigDict.has(targetLabel)) {
    throw new Error('Matching RFC 9421 signature label not found');
  }

  const params = inputDict.get(targetLabel);
  const sigBytes = sigDict.get(targetLabel);

  const allowedAlgs = options.allowedAlgorithms || [
    HTTP_SIG_ALG_MLDSA65_ED25519,
    HTTP_SIG_ALG_ED25519,
    HTTP_SIG_ALG_ECDSA_P256_SHA256,
  ];
  if (!params.alg || !allowedAlgs.includes(params.alg)) {
    throw new Error(`Disallowed or missing RFC 9421 signature algorithm "${params.alg}"`);
  }

  const nowSec = typeof options.nowSeconds === 'number'
    ? options.nowSeconds
    : Math.floor(Date.now() / 1000);
  const skew = options.clockSkewSeconds ?? 60;
  const maxAge = options.maxAgeSeconds ?? 300;

  if (!Number.isInteger(params.created)) {
    throw new Error('RFC 9421 signature missing created timestamp');
  }
  if (params.created > nowSec + skew || nowSec - params.created > maxAge + skew) {
    throw new Error('RFC 9421 signature created timestamp outside freshness window');
  }
  if (params.expires !== undefined) {
    if (params.expires < params.created || nowSec > params.expires + skew) {
      throw new Error('RFC 9421 signature has expired');
    }
  } else if (options.requireExpires) {
    throw new Error('RFC 9421 signature missing required expires parameter');
  }

  const requiredComps = options.requiredComponents || ['@method', '@target-uri', '@authority'];
  for (const reqComp of requiredComps) {
    if (!params.components.includes(reqComp.toLowerCase())) {
      throw new Error(`Missing required covered component "${reqComp}"`);
    }
  }

  const bodyBytes = toBodyBytes(request.body);
  const hasDigestHeader = headerMap.has('content-digest');
  const coversDigest = params.components.includes('content-digest');
  if ((options.requireContentDigest || bodyBytes.length > 0 || hasDigestHeader) && !coversDigest) {
    throw new Error('Request carries body or Content-Digest without covering "content-digest"');
  }

  let contentDigestVerified = false;
  if (coversDigest || options.requireContentDigest || bodyBytes.length > 0) {
    const digestHdr = headerMap.get('content-digest')?.join(', ') || '';
    await verifyContentDigestHeader(digestHdr, bodyBytes, { crypto: cryptoObj });
    contentDigestVerified = true;
  }

  const signatureBase = buildCanonicalHTTPMessageSignatureBase(request, params);
  const baseBytes = textEncoder.encode(signatureBase);

  if (params.alg === HTTP_SIG_ALG_MLDSA65_ED25519) {
    if (sigBytes.length !== COMPOSITE_PQ_SIGNATURE_BYTES) {
      throw new Error(`Expected ${COMPOSITE_PQ_SIGNATURE_BYTES}B mldsa65-ed25519 signature, got ${sigBytes.length}B`);
    }
    const pubJWK = options.publicJWK || options.signer?.publicJWK;
    const { mlBytes, edBytes } = validateCompositePQPublicJWK(pubJWK);
    const ctxStr = options.context || COMPOSITE_PQ_HTTP_SIG_CONTEXT;
    const mPrime = buildCompositePQSigningInput(baseBytes, ctxStr);

    const mlSig = sigBytes.subarray(0, MLDSA65_SIGNATURE_BYTES);
    const edSig = sigBytes.subarray(MLDSA65_SIGNATURE_BYTES, COMPOSITE_PQ_SIGNATURE_BYTES);

    const edKey = await cryptoObj.subtle.importKey('raw', edBytes, { name: 'Ed25519' }, false, ['verify']);
    const edValid = await cryptoObj.subtle.verify({ name: 'Ed25519' }, edKey, edSig, mPrime);
    const pqValid = verifyMLDSA65(mlBytes, mPrime, mlSig, COMPOSITE_PQ_DOMAIN_MLDSA65_ED25519);
    if (!edValid || !pqValid) {
      throw new Error('Composite mldsa65-ed25519 HTTP signature failed dual verification');
    }
  } else if (params.alg === HTTP_SIG_ALG_ED25519) {
    if (!options.publicKey || sigBytes.length !== ED25519_SIGNATURE_BYTES) {
      throw new Error('Invalid Ed25519 verification key or signature size');
    }
    const ok = await cryptoObj.subtle.verify({ name: 'Ed25519' }, options.publicKey, sigBytes, baseBytes);
    if (!ok) throw new Error('Ed25519 HTTP signature verification failed');
  } else if (params.alg === HTTP_SIG_ALG_ECDSA_P256_SHA256) {
    if (!options.publicKey || sigBytes.length !== 64) {
      throw new Error('Invalid ECDSA P-256 verification key or signature size');
    }
    const ok = await cryptoObj.subtle.verify(
      { name: 'ECDSA', hash: 'SHA-256' },
      options.publicKey,
      sigBytes,
      baseBytes,
    );
    if (!ok) throw new Error('ECDSA P-256 HTTP signature verification failed');
  }

  if (options.replayCache) {
    if (!params.nonce) {
      throw new Error('Nonce parameter is required when replayCache is enabled');
    }
    const expBound = params.expires !== undefined ? params.expires + skew : nowSec + maxAge + skew;
    options.replayCache.checkAndRecord(params.keyid || 'default', params.nonce, expBound, nowSec);
  }

  return {
    valid: true,
    label: targetLabel,
    alg: params.alg,
    keyid: params.keyid || '',
    nonce: params.nonce || '',
    created: params.created,
    expires: params.expires,
    components: params.components,
    contentDigestVerified,
    signatureBase,
  };
}

export async function verifyPQCompositeHTTPMessage(request, publicJWKOrSigner, options = {}) {
  const publicJWK = publicJWKOrSigner?.publicJWK || publicJWKOrSigner;
  return verifyHTTPMessage(request, {
    ...options,
    publicJWK,
    allowedAlgorithms: [HTTP_SIG_ALG_MLDSA65_ED25519],
  });
}

// ============================================================================
// 3. W3C Trusted Types & CSP Nonce Guard (`installRawGoTrustedTypesPolicy`)
// ============================================================================

function escapeAllHTML(str) {
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

/**
 * Sanitizes untrusted HTML strings for W3C Trusted Types sinks, stripping executable tags
 * (`<script>`, `<iframe>`, `<object>`, `<embed>`, `<base>`, `<meta>`, `<style>`, etc.),
 * inline event handlers (`onload`, `onerror`, `onclick`, ...), and dangerous URI schemes.
 */
export function sanitizeTrustedHTML(input, options = {}) {
  const raw = String(input ?? '');
  if (raw.includes('\0')) {
    throw new TypeError('TrustedHTML rejected NUL byte injection');
  }
  if (options.escapeAll) {
    return escapeAllHTML(raw);
  }
  if (options.rejectExecutableMarkup) {
    if (
      FORBIDDEN_HTML_TAGS_RE.test(raw)
      || INLINE_EVENT_ATTR_RE.test(raw)
      || DANGEROUS_URI_ATTR_RE.test(raw)
    ) {
      FORBIDDEN_HTML_TAGS_RE.lastIndex = 0;
      INLINE_EVENT_ATTR_RE.lastIndex = 0;
      DANGEROUS_URI_ATTR_RE.lastIndex = 0;
      throw new TypeError('TrustedHTML rejected executable tag, inline event handler, or unsafe URI');
    }
  }
  let cleaned = raw.replace(FORBIDDEN_CONTAINER_BLOCK_RE, '');
  cleaned = cleaned.replace(FORBIDDEN_HTML_TAGS_RE, '');
  cleaned = cleaned.replace(INLINE_EVENT_ATTR_RE, '');
  cleaned = cleaned.replace(DANGEROUS_URI_ATTR_RE, '');
  return cleaned;
}

/**
 * Validates script URLs assigned to `<script src>` / Worker sinks against strict origin & protocol rules.
 */
export function validateTrustedScriptURL(rawURL, options = {}) {
  const candidate = String(rawURL ?? '').trim();
  if (!candidate || /[\r\n\0]/.test(candidate)) {
    throw new TypeError('TrustedScriptURL rejected empty or control-character URL');
  }
  if (candidate.startsWith('//')) {
    throw new TypeError('TrustedScriptURL rejected protocol-relative URL');
  }

  const baseOrigin = options.baseOrigin
    || (typeof globalThis.location?.origin === 'string' && globalThis.location.origin !== 'null'
      ? globalThis.location.origin
      : 'https://app.rawgo.local');
  const resolved = new URL(candidate, baseOrigin);

  if (resolved.username || resolved.password) {
    throw new TypeError('TrustedScriptURL rejected embedded URL credentials');
  }
  const isLocal = resolved.hostname === 'localhost' || resolved.hostname === '127.0.0.1' || resolved.hostname === '[::1]';
  if (resolved.protocol !== 'https:' && !(options.allowLocalhostHTTP !== false && isLocal && resolved.protocol === 'http:')) {
    throw new TypeError(`TrustedScriptURL rejected insecure protocol "${resolved.protocol}"`);
  }

  const allowedOrigins = new Set([new URL(baseOrigin).origin, ...(options.allowedOrigins || [])]);
  if (!allowedOrigins.has(resolved.origin)) {
    throw new TypeError(`TrustedScriptURL rejected untrusted origin "${resolved.origin}"`);
  }
  if (Array.isArray(options.allowedPathPrefixes) && options.allowedPathPrefixes.length > 0) {
    const okPrefix = options.allowedPathPrefixes.some((pfx) => resolved.pathname.startsWith(pfx));
    if (!okPrefix) {
      throw new TypeError(`TrustedScriptURL rejected path "${resolved.pathname}" outside allowed prefixes`);
    }
  }
  return resolved.href;
}

/**
 * Checks that a CSP nonce is a canonical base64/base64url token with at least `minEntropyBytes` (default 16B = 128-bit).
 */
export function isValidCSPNonce(nonce, minEntropyBytes = 16) {
  if (typeof nonce !== 'string') return false;
  const trimmed = nonce.trim();
  if (trimmed !== nonce || trimmed.length < 22 || !/^[A-Za-z0-9+/_-]+={0,2}$/.test(trimmed)) {
    return false;
  }
  const b64 = trimmed.replace(/-/g, '+').replace(/_/g, '/');
  if (b64.length % 4 === 1) return false;
  const padChars = (b64.match(/=+$/) || [''])[0].length;
  const approxBytes = Math.floor((b64.length * 3) / 4) - padChars;
  return approxBytes >= minEntropyBytes;
}

export function extractCSPNonce(doc = globalThis.document) {
  if (!doc || typeof doc.querySelector !== 'function') return '';
  const meta = doc.querySelector('meta[name="csp-nonce"], meta[property="csp-nonce"]');
  const metaNonce = meta?.getAttribute?.('content') || meta?.content || '';
  if (isValidCSPNonce(metaNonce)) return metaNonce;

  const scriptEl = doc.querySelector('script[nonce]');
  const scriptNonce = scriptEl?.nonce || scriptEl?.getAttribute?.('nonce') || '';
  return isValidCSPNonce(scriptNonce) ? scriptNonce : '';
}

export class CSPNonceGuard {
  #nonce;

  constructor(nonce, { minEntropyBytes = 16 } = {}) {
    if (!isValidCSPNonce(nonce, minEntropyBytes)) {
      throw new Error('CSPNonceGuard requires a valid >= 128-bit base64/base64url nonce');
    }
    this.#nonce = nonce;
  }

  static generate({ byteLength = 16, crypto: cryptoOverride } = {}) {
    if (byteLength < 16) throw new RangeError('CSP nonce requires at least 16 random bytes (128 bits)');
    const c = getCrypto(cryptoOverride);
    const bytes = c.getRandomValues(new Uint8Array(byteLength));
    return new CSPNonceGuard(encodeBase64URL(bytes));
  }

  get nonce() {
    return this.#nonce;
  }

  applyToElement(element) {
    if (!element || typeof element !== 'object') {
      throw new TypeError('applyToElement requires a DOM element');
    }
    element.nonce = this.#nonce;
    if (typeof element.setAttribute === 'function') {
      element.setAttribute('nonce', this.#nonce);
    }
    return element;
  }

  verifyElement(element) {
    if (!element || typeof element !== 'object') return false;
    const candidate = element.nonce || element.getAttribute?.('nonce') || '';
    return constantTimeEqual(textEncoder.encode(candidate), textEncoder.encode(this.#nonce));
  }

  buildCSPHeaderDirective({ requireTrustedTypes = true, policyName = DEFAULT_TRUSTED_TYPES_POLICY_NAME } = {}) {
    const parts = [
      `script-src 'nonce-${this.#nonce}' 'strict-dynamic'`,
      `object-src 'none'`,
      `base-uri 'none'`,
    ];
    if (requireTrustedTypes) {
      parts.push(`trusted-types ${policyName}`);
      parts.push(`require-trusted-types-for 'script'`);
    }
    return parts.join('; ');
  }
}

function createBrandedTrustedValue(typeName, strVal) {
  return Object.freeze({
    __trustedType: typeName,
    toString() {
      return strVal;
    },
    valueOf() {
      return strVal;
    },
  });
}

/**
 * Installs (or returns) RawGo's W3C Trusted Types policy (`rawgo#security`) and optional CSP Nonce Guard,
 * blocking arbitrary string-to-script sinks, script-gadget HTML, and untrusted external script origins.
 */
export function installRawGoTrustedTypesPolicy(options = {}) {
  const target = options.target || globalThis;
  const policyName = String(options.policyName || DEFAULT_TRUSTED_TYPES_POLICY_NAME).trim();
  if (!/^[A-Za-z0-9\-#=_/@.%]+$/.test(policyName)) {
    throw new Error(`Invalid W3C Trusted Types policy name "${policyName}"`);
  }

  const allowedScripts = new Set(options.allowedExactScripts || []);
  const rules = {
    createHTML(input) {
      return sanitizeTrustedHTML(input, {
        escapeAll: Boolean(options.escapeAllHTML),
        rejectExecutableMarkup: Boolean(options.rejectExecutableMarkup),
      });
    },
    createScriptURL(input) {
      return validateTrustedScriptURL(input, {
        baseOrigin: options.baseOrigin,
        allowedOrigins: options.allowedOrigins,
        allowedPathPrefixes: options.allowedPathPrefixes,
        allowLocalhostHTTP: options.allowLocalhostHTTP,
      });
    },
    createScript(input) {
      const s = String(input ?? '');
      if (allowedScripts.has(s)) {
        return s;
      }
      throw new TypeError(`TrustedTypes policy "${policyName}" blocked dynamic string-to-script execution`);
    },
  };

  let policy;
  const ttFactory = target?.trustedTypes;
  if (ttFactory && typeof ttFactory.createPolicy === 'function') {
    policy = ttFactory.createPolicy(policyName, rules);
  } else {
    policy = Object.freeze({
      name: policyName,
      createHTML(input) {
        return createBrandedTrustedValue('TrustedHTML', rules.createHTML(input));
      },
      createScriptURL(input) {
        return createBrandedTrustedValue('TrustedScriptURL', rules.createScriptURL(input));
      },
      createScript(input) {
        return createBrandedTrustedValue('TrustedScript', rules.createScript(input));
      },
    });
  }

  let nonceGuard = null;
  const discoveredNonce = options.cspNonce || extractCSPNonce(options.document || target?.document);
  if (discoveredNonce) {
    nonceGuard = new CSPNonceGuard(discoveredNonce);
  } else if (options.generateCSPNonce) {
    nonceGuard = CSPNonceGuard.generate({ crypto: options.crypto });
  }

  return Object.freeze({
    policyName,
    policy,
    nonceGuard,
    nativeTrustedTypes: Boolean(ttFactory && typeof ttFactory.createPolicy === 'function'),
  });
}
