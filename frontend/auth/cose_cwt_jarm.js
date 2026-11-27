'use strict';

/**
 * @rawgo/frontend/auth/cose-cwt-jarm (v1.15.0)
 *
 * Pure zero-dependency Vanilla ES2022+ & WebCrypto (`globalThis.crypto.subtle`) implementation of:
 *   1. RFC 8949 §4.2.1 Core Deterministic CBOR Encoder & Bounded Definite-Length Decoder
 *      (`encodeDeterministicCBOR`, `decodeCBOR`, `CBORTag`, `cborTag`)
 *   2. RFC 9052 / RFC 9053 `COSE_Sign1` (`ES256` ECDSA P-256 SHA-256) Signer & Verifier +
 *      RFC 9679 `COSE_Key` SHA-256 Thumbprint (`signCOSESign1ES256`, `verifyCOSESign1ES256`,
 *      `computeCOSEKeyThumbprint`)
 *   3. RFC 8392 / RFC 8747 Proof-of-Possession CBOR Web Token (`CWT-PoP`) Client Presentation Builder
 *      (`createCWTPoPPresentation`, `canonicalizeCWTPoPTargetURI`) — bit-for-bit interoperable with
 *      Go `primitives/auth` (`v0.16.0`) `IssuePoPCWT` / `VerifyCWTPoPPresentation`
 *   4. OAuth 2.0 / OpenID FAPI 2.0 `JARM` (`JWT-Secured Authorization Response Mode`) Client
 *      Extractor & Verifier (`extractJARMTokenFromLocation`, `verifyJARMResponseJWT`, `JARMReplayCache`)
 */

export const CBOR_TAG_COSE_SIGN1 = 18;
export const CBOR_TAG_CWT = 61;

export const COSE_ALG_ES256 = -7;
export const COSE_ALG_EDDSA = -8;

export const CWT_CLAIM_ISS = 1;
export const CWT_CLAIM_SUB = 2;
export const CWT_CLAIM_AUD = 3;
export const CWT_CLAIM_EXP = 4;
export const CWT_CLAIM_NBF = 5;
export const CWT_CLAIM_IAT = 6;
export const CWT_CLAIM_CTI = 7;
export const CWT_CLAIM_CNF = 8;
export const CWT_CLAIM_SCOPE = 9;
export const CWT_CLAIM_CNONCE = 39;

export const CWT_CNF_COSE_KEY = 1;
export const CWT_CNF_KEY_ID = 3;
export const COSE_HEADER_HOLDER_COSE_KEY = -65537;

export const JARM_MODE_QUERY_JWT = 'query.jwt';
export const JARM_MODE_FRAGMENT_JWT = 'fragment.jwt';
export const JARM_MODE_FORM_POST_JWT = 'form_post.jwt';
export const JARM_MODE_JWT = 'jwt';

const MAX_CBOR_BYTES = 256 * 1024;
const MAX_CBOR_DEPTH = 16;
const MAX_CBOR_COLLECTION_ITEMS = 8192;
const MAX_JARM_JWT_BYTES = 16 * 1024;
const DEFAULT_CLOCK_SKEW_SECONDS = 30;
const DEFAULT_JARM_MAX_LIFETIME_SECONDS = 900;

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder('utf-8', { fatal: true });

function resolveCrypto(cryptoOverride) {
  const c = cryptoOverride || globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (globalThis.crypto.subtle + getRandomValues) is required');
  }
  return c;
}

export function bytesToBase64URL(bytes) {
  const u8 = toUint8Array(bytes);
  let binary = '';
  const chunkSize = 0x8000;
  for (let i = 0; i < u8.length; i += chunkSize) {
    binary += String.fromCharCode(...u8.subarray(i, i + chunkSize));
  }
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

export function base64URLToBytes(b64u) {
  if (typeof b64u !== 'string' || b64u.length === 0) {
    throw new TypeError('Invalid base64url string');
  }
  const clean = b64u.trim().replace(/=+$/g, '');
  if (!/^[A-Za-z0-9_-]+$/.test(clean) || clean.length % 4 === 1) {
    throw new Error('Malformed base64url encoding');
  }
  const b64 = clean.replace(/-/g, '+').replace(/_/g, '/');
  const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

function toUint8Array(input) {
  if (input instanceof Uint8Array) return input;
  if (input instanceof ArrayBuffer) return new Uint8Array(input);
  if (ArrayBuffer.isView(input)) {
    return new Uint8Array(input.buffer, input.byteOffset, input.byteLength);
  }
  if (typeof input === 'string') return base64URLToBytes(input);
  throw new TypeError('Expected Uint8Array, ArrayBuffer, or base64url string');
}

function concatBytes(...arrays) {
  let total = 0;
  for (const a of arrays) total += a.byteLength;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const a of arrays) {
    out.set(a, offset);
    offset += a.byteLength;
  }
  return out;
}

function constantTimeEqualBytes(a, b) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array)) return false;
  if (a.byteLength !== b.byteLength) return false;
  let diff = 0;
  for (let i = 0; i < a.byteLength; i++) {
    diff |= a[i] ^ b[i];
  }
  return diff === 0;
}

function constantTimeEqualStrings(a, b) {
  if (typeof a !== 'string' || typeof b !== 'string') return false;
  return constantTimeEqualBytes(utf8Encoder.encode(a), utf8Encoder.encode(b));
}

function compareLexicographicBytes(a, b) {
  const minLen = Math.min(a.byteLength, b.byteLength);
  for (let i = 0; i < minLen; i++) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return a.byteLength - b.byteLength;
}

// ============================================================================
// 1. RFC 8949 §4.2.1 Core Deterministic CBOR Encoder & Bounded Decoder
// ============================================================================

export class CBORTag {
  /**
   * @param {number} number
   * @param {any} content
   */
  constructor(number, content) {
    if (!Number.isInteger(number) || number < 0) {
      throw new RangeError(`Invalid CBOR tag number: ${number}`);
    }
    this.number = number;
    this.content = content;
  }
}

export function cborTag(number, content) {
  return new CBORTag(number, content);
}

function encodeCBORHead(major, arg) {
  const prefix = major << 5;
  if (typeof arg === 'bigint') {
    if (arg < 0n || arg > 0xffffffffffffffffn) {
      throw new RangeError('CBOR unsigned argument out of uint64 range');
    }
    if (arg < 24n) return new Uint8Array([prefix | Number(arg)]);
    if (arg <= 0xffn) return new Uint8Array([prefix | 24, Number(arg)]);
    if (arg <= 0xffffn) {
      const n = Number(arg);
      return new Uint8Array([prefix | 25, (n >> 8) & 0xff, n & 0xff]);
    }
    if (arg <= 0xffffffffn) {
      const out = new Uint8Array(5);
      out[0] = prefix | 26;
      new DataView(out.buffer).setUint32(1, Number(arg) >>> 0, false);
      return out;
    }
    const out = new Uint8Array(9);
    out[0] = prefix | 27;
    new DataView(out.buffer).setBigUint64(1, arg, false);
    return out;
  }

  if (!Number.isInteger(arg) || arg < 0) {
    throw new RangeError(`Invalid CBOR header argument: ${arg}`);
  }
  if (arg < 24) return new Uint8Array([prefix | arg]);
  if (arg <= 0xff) return new Uint8Array([prefix | 24, arg]);
  if (arg <= 0xffff) return new Uint8Array([prefix | 25, (arg >> 8) & 0xff, arg & 0xff]);
  if (arg <= 0xffffffff) {
    const out = new Uint8Array(5);
    out[0] = prefix | 26;
    new DataView(out.buffer).setUint32(1, arg >>> 0, false);
    return out;
  }
  const out = new Uint8Array(9);
  out[0] = prefix | 27;
  new DataView(out.buffer).setBigUint64(1, BigInt(arg), false);
  return out;
}

function float32ToExactFloat16(f32) {
  const buf = new ArrayBuffer(4);
  const dv = new DataView(buf);
  dv.setFloat32(0, f32, false);
  const bits = dv.getUint32(0, false);
  const sign = (bits >>> 16) & 0x8000;
  const exp = ((bits >>> 23) & 0xff) - 127;
  const mant = bits & 0x7fffff;

  if (exp === -127 && mant === 0) {
    return { exact: true, half: sign };
  }
  if (exp < -24 || exp > 15) {
    return { exact: false, half: 0 };
  }
  if (exp < -14) {
    const shift = -14 - exp;
    const fullMant = mant | 0x800000;
    const mask = (1 << (13 + shift)) - 1;
    if ((fullMant & mask) !== 0) {
      return { exact: false, half: 0 };
    }
    return { exact: true, half: sign | (fullMant >>> (13 + shift)) };
  }
  if ((mant & 0x1fff) !== 0) {
    return { exact: false, half: 0 };
  }
  return { exact: true, half: sign | ((exp + 15) << 10) | (mant >>> 13) };
}

function decodeFloat16(half) {
  const sign = (half & 0x8000) !== 0 ? -1 : 1;
  const exp = (half >>> 10) & 0x1f;
  const mant = half & 0x03ff;
  if (exp === 0) {
    return sign * Math.pow(2, -14) * (mant / 1024);
  }
  if (exp === 31) {
    return mant === 0 ? sign * Infinity : NaN;
  }
  return sign * Math.pow(2, exp - 15) * (1 + mant / 1024);
}

function encodeDeterministicFloat(num) {
  if (Number.isNaN(num)) {
    return new Uint8Array([0xf9, 0x7e, 0x00]);
  }
  if (num === Infinity) {
    return new Uint8Array([0xf9, 0x7c, 0x00]);
  }
  if (num === -Infinity) {
    return new Uint8Array([0xf9, 0xfc, 0x00]);
  }
  const f32 = Math.fround(num);
  if (Object.is(f32, num)) {
    const { exact, half } = float32ToExactFloat16(f32);
    if (exact) {
      return new Uint8Array([0xf9, (half >>> 8) & 0xff, half & 0xff]);
    }
    const out = new Uint8Array(5);
    out[0] = 0xfa;
    new DataView(out.buffer).setFloat32(1, f32, false);
    return out;
  }
  const out = new Uint8Array(9);
  out[0] = 0xfb;
  new DataView(out.buffer).setFloat64(1, num, false);
  return out;
}

/**
 * Encodes a JS value into RFC 8949 §4.2.1 Core Deterministic CBOR bytes.
 * Map keys (both `Map` and plain objects) are sorted by bytewise lexicographic order
 * of their deterministic CBOR encodings, and duplicate encoded keys fail closed.
 *
 * @param {any} value
 * @returns {Uint8Array}
 */
export function encodeDeterministicCBOR(value) {
  return encodeDeterministicDepth(value, 0);
}

function encodeDeterministicDepth(value, depth) {
  if (depth > MAX_CBOR_DEPTH) {
    throw new RangeError('CBOR encoding exceeded maximum nesting depth');
  }
  if (value === null || value === undefined) {
    return new Uint8Array([0xf6]);
  }
  if (typeof value === 'boolean') {
    return new Uint8Array([value ? 0xf5 : 0xf4]);
  }
  if (typeof value === 'number') {
    if (!Object.is(value, -0) && Number.isInteger(value) && Number.isSafeInteger(value)) {
      if (value >= 0) return encodeCBORHead(0, value);
      return encodeCBORHead(1, -1 - value);
    }
    return encodeDeterministicFloat(value);
  }
  if (typeof value === 'bigint') {
    if (value >= 0n) return encodeCBORHead(0, value);
    return encodeCBORHead(1, -1n - value);
  }
  if (typeof value === 'string') {
    const utf8 = utf8Encoder.encode(value);
    return concatBytes(encodeCBORHead(3, utf8.byteLength), utf8);
  }
  if (value instanceof Uint8Array) {
    return concatBytes(encodeCBORHead(2, value.byteLength), value);
  }
  if (value instanceof ArrayBuffer || ArrayBuffer.isView(value)) {
    const u8 = toUint8Array(value);
    return concatBytes(encodeCBORHead(2, u8.byteLength), u8);
  }
  if (value instanceof CBORTag || (value && typeof value === 'object' && value.constructor?.name === 'CBORTag' && Number.isInteger(value.number))) {
    return concatBytes(
      encodeCBORHead(6, value.number),
      encodeDeterministicDepth(value.content, depth + 1),
    );
  }
  if (Array.isArray(value)) {
    const parts = [encodeCBORHead(4, value.length)];
    for (let i = 0; i < value.length; i++) {
      parts.push(encodeDeterministicDepth(value[i], depth + 1));
    }
    return concatBytes(...parts);
  }
  if (value instanceof Map) {
    const pairs = [];
    for (const [k, v] of value.entries()) {
      pairs.push({
        kBytes: encodeDeterministicDepth(k, depth + 1),
        vBytes: encodeDeterministicDepth(v, depth + 1),
      });
    }
    return finalizeDeterministicMapPairs(pairs);
  }
  if (typeof value === 'object') {
    const pairs = [];
    for (const [k, v] of Object.entries(value)) {
      if (v === undefined) continue;
      pairs.push({
        kBytes: encodeDeterministicDepth(k, depth + 1),
        vBytes: encodeDeterministicDepth(v, depth + 1),
      });
    }
    return finalizeDeterministicMapPairs(pairs);
  }
  throw new TypeError(`Unsupported CBOR value type: ${typeof value}`);
}

function finalizeDeterministicMapPairs(pairs) {
  pairs.sort((a, b) => compareLexicographicBytes(a.kBytes, b.kBytes));
  for (let i = 1; i < pairs.length; i++) {
    if (constantTimeEqualBytes(pairs[i - 1].kBytes, pairs[i].kBytes)) {
      throw new Error('Duplicate deterministic CBOR map key');
    }
  }
  const parts = [encodeCBORHead(5, pairs.length)];
  for (const p of pairs) {
    parts.push(p.kBytes, p.vBytes);
  }
  return concatBytes(...parts);
}

/**
 * Decodes a single definite-length RFC 8949 CBOR item and rejects trailing bytes.
 * Returns a `Map` when any map key is not a string (e.g. COSE_Key / CWT integer claims)
 * or when `options.preferMap === true`; returns plain null-prototype/safe objects for pure string-keyed maps.
 *
 * @param {Uint8Array|ArrayBuffer|string} input
 * @param {{ preferMap?: boolean, strictDeterministic?: boolean }} [options]
 * @returns {any}
 */
export function decodeCBOR(input, options = {}) {
  const bytes = toUint8Array(input);
  if (bytes.byteLength === 0 || bytes.byteLength > MAX_CBOR_BYTES) {
    throw new RangeError('CBOR payload empty or exceeds maximum allowed size');
  }
  const dv = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const state = {
    bytes,
    dv,
    offset: 0,
    itemsSeen: 0,
    preferMap: Boolean(options.preferMap),
    strictDeterministic: Boolean(options.strictDeterministic),
  };
  const value = readCBORItem(state, 0);
  if (state.offset !== bytes.byteLength) {
    throw new Error('Trailing unconsumed bytes after CBOR data item');
  }
  return value;
}

function readUintArg(state, addInfo) {
  if (addInfo < 24) return addInfo;
  if (addInfo === 24) {
    if (state.offset + 1 > state.bytes.byteLength) throw new Error('Truncated CBOR uint8');
    const v = state.bytes[state.offset++];
    if (state.strictDeterministic && v < 24) throw new Error('Non-minimal CBOR uint8 argument');
    return v;
  }
  if (addInfo === 25) {
    if (state.offset + 2 > state.bytes.byteLength) throw new Error('Truncated CBOR uint16');
    const v = state.dv.getUint16(state.offset, false);
    state.offset += 2;
    if (state.strictDeterministic && v <= 0xff) throw new Error('Non-minimal CBOR uint16 argument');
    return v;
  }
  if (addInfo === 26) {
    if (state.offset + 4 > state.bytes.byteLength) throw new Error('Truncated CBOR uint32');
    const v = state.dv.getUint32(state.offset, false);
    state.offset += 4;
    if (state.strictDeterministic && v <= 0xffff) throw new Error('Non-minimal CBOR uint32 argument');
    return v;
  }
  if (addInfo === 27) {
    if (state.offset + 8 > state.bytes.byteLength) throw new Error('Truncated CBOR uint64');
    const big = state.dv.getBigUint64(state.offset, false);
    state.offset += 8;
    if (state.strictDeterministic && big <= 0xffffffffn) throw new Error('Non-minimal CBOR uint64 argument');
    if (big <= BigInt(Number.MAX_SAFE_INTEGER)) return Number(big);
    return big;
  }
  throw new Error(`Unsupported or indefinite CBOR additional info: ${addInfo}`);
}

function readCBORItem(state, depth) {
  if (depth > MAX_CBOR_DEPTH) {
    throw new RangeError('CBOR exceeded maximum nesting depth');
  }
  state.itemsSeen++;
  if (state.itemsSeen > MAX_CBOR_COLLECTION_ITEMS * 4) {
    throw new RangeError('CBOR exceeded maximum item count');
  }
  if (state.offset >= state.bytes.byteLength) {
    throw new Error('Unexpected end of CBOR input');
  }
  const ib = state.bytes[state.offset++];
  const major = ib >>> 5;
  const addInfo = ib & 0x1f;

  switch (major) {
    case 0:
      return readUintArg(state, addInfo);

    case 1: {
      const u = readUintArg(state, addInfo);
      if (typeof u === 'bigint') return -1n - u;
      const neg = -1 - u;
      if (!Number.isSafeInteger(neg)) return -1n - BigInt(u);
      return neg;
    }

    case 2: {
      const len = readUintArg(state, addInfo);
      if (typeof len === 'bigint' || len > state.bytes.byteLength - state.offset) {
        throw new Error('Truncated CBOR byte string');
      }
      const slice = state.bytes.slice(state.offset, state.offset + len);
      state.offset += len;
      return slice;
    }

    case 3: {
      const len = readUintArg(state, addInfo);
      if (typeof len === 'bigint' || len > state.bytes.byteLength - state.offset) {
        throw new Error('Truncated CBOR text string');
      }
      const raw = state.bytes.subarray(state.offset, state.offset + len);
      state.offset += len;
      return utf8Decoder.decode(raw);
    }

    case 4: {
      const len = readUintArg(state, addInfo);
      if (typeof len === 'bigint' || len > MAX_CBOR_COLLECTION_ITEMS) {
        throw new RangeError('CBOR array exceeds bounds');
      }
      const arr = new Array(len);
      for (let i = 0; i < len; i++) {
        arr[i] = readCBORItem(state, depth + 1);
      }
      return arr;
    }

    case 5: {
      const len = readUintArg(state, addInfo);
      if (typeof len === 'bigint' || len > MAX_CBOR_COLLECTION_ITEMS) {
        throw new RangeError('CBOR map exceeds bounds');
      }
      const entries = [];
      let allStringKeys = !state.preferMap;
      let prevKeySlice = null;
      for (let i = 0; i < len; i++) {
        const keyStart = state.offset;
        const k = readCBORItem(state, depth + 1);
        const keySlice = state.bytes.subarray(keyStart, state.offset);
        if (state.strictDeterministic && prevKeySlice && compareLexicographicBytes(prevKeySlice, keySlice) >= 0) {
          throw new Error('CBOR map keys out of canonical RFC 8949 §4.2.1 order');
        }
        prevKeySlice = keySlice;
        if (typeof k !== 'string' || k === '__proto__' || k === 'constructor' || k === 'prototype') {
          allStringKeys = false;
        }
        const v = readCBORItem(state, depth + 1);
        entries.push([k, v, keySlice]);
      }
      // Reject duplicate encoded map keys.
      const sortedKeySlices = entries.map((e) => e[2]).sort(compareLexicographicBytes);
      for (let i = 1; i < sortedKeySlices.length; i++) {
        if (constantTimeEqualBytes(sortedKeySlices[i - 1], sortedKeySlices[i])) {
          throw new Error('Duplicate key in CBOR map');
        }
      }
      if (!allStringKeys) {
        const m = new Map();
        for (const [k, v] of entries) m.set(k, v);
        return m;
      }
      const obj = {};
      for (const [k, v] of entries) obj[k] = v;
      return obj;
    }

    case 6: {
      const tagNum = readUintArg(state, addInfo);
      const num = typeof tagNum === 'bigint' ? Number(tagNum) : tagNum;
      const content = readCBORItem(state, depth + 1);
      return new CBORTag(num, content);
    }

    case 7: {
      if (addInfo === 20) return false;
      if (addInfo === 21) return true;
      if (addInfo === 22 || addInfo === 23) return null;
      if (addInfo === 25) {
        if (state.offset + 2 > state.bytes.byteLength) throw new Error('Truncated CBOR float16');
        const half = state.dv.getUint16(state.offset, false);
        state.offset += 2;
        return decodeFloat16(half);
      }
      if (addInfo === 26) {
        if (state.offset + 4 > state.bytes.byteLength) throw new Error('Truncated CBOR float32');
        const f = state.dv.getFloat32(state.offset, false);
        state.offset += 4;
        return f;
      }
      if (addInfo === 27) {
        if (state.offset + 8 > state.bytes.byteLength) throw new Error('Truncated CBOR float64');
        const f = state.dv.getFloat64(state.offset, false);
        state.offset += 8;
        return f;
      }
      throw new Error(`Unsupported CBOR simple/float value: ${addInfo}`);
    }

    default:
      throw new Error(`Invalid CBOR major type: ${major}`);
  }
}

// ============================================================================
// 2. COSE_Key Thumbprint (RFC 9679) & ES256 COSE_Sign1 (RFC 9052 / RFC 9053)
// ============================================================================

function mapLookup(mapOrObj, key) {
  if (mapOrObj instanceof Map) return mapOrObj.get(key);
  if (mapOrObj && typeof mapOrObj === 'object') return mapOrObj[key];
  return undefined;
}

/**
 * Converts a WebCrypto P-256 `CryptoKey`, JWK `{ kty: 'EC', crv: 'P-256', x, y }`,
 * or CBOR `COSE_Key` into a validated integer-keyed `COSE_Key` `Map`.
 *
 * @param {CryptoKey|object|Map|Uint8Array} keyInput
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<Map<number, any>>}
 */
export async function publicKeyToCOSEKeyP256(keyInput, options = {}) {
  const c = resolveCrypto(options.crypto);
  let xBytes;
  let yBytes;

  if (keyInput instanceof Uint8Array) {
    const decoded = decodeCBOR(keyInput, { preferMap: true });
    return publicKeyToCOSEKeyP256(decoded, options);
  }
  if (keyInput instanceof Map) {
    const kty = keyInput.get(1);
    const crv = keyInput.get(-1);
    if (kty !== 2 || crv !== 1) {
      throw new Error('Expected EC2 P-256 COSE_Key (kty=2, crv=1)');
    }
    xBytes = keyInput.get(-2);
    yBytes = keyInput.get(-3);
  } else if (keyInput && typeof keyInput === 'object' && 'type' in keyInput && 'algorithm' in keyInput) {
    const jwk = await c.subtle.exportKey('jwk', keyInput);
    if (jwk.kty !== 'EC' || jwk.crv !== 'P-256' || !jwk.x || !jwk.y) {
      throw new Error('CryptoKey must be a NIST P-256 key');
    }
    xBytes = base64URLToBytes(jwk.x);
    yBytes = base64URLToBytes(jwk.y);
  } else if (keyInput && typeof keyInput === 'object' && keyInput.kty === 'EC' && keyInput.crv === 'P-256') {
    xBytes = base64URLToBytes(keyInput.x);
    yBytes = base64URLToBytes(keyInput.y);
  } else {
    throw new TypeError('Unsupported P-256 public key representation');
  }

  if (!(xBytes instanceof Uint8Array) || !(yBytes instanceof Uint8Array) || xBytes.byteLength !== 32 || yBytes.byteLength !== 32) {
    throw new Error('Invalid P-256 coordinate length in COSE_Key');
  }
  // Validate point is on NIST P-256 curve via WebCrypto import.
  const rawPoint = new Uint8Array(65);
  rawPoint[0] = 0x04;
  rawPoint.set(xBytes, 1);
  rawPoint.set(yBytes, 33);
  await c.subtle.importKey('raw', rawPoint, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);

  return new Map([
    [1, 2],
    [3, COSE_ALG_ES256],
    [-1, 1],
    [-2, xBytes.slice()],
    [-3, yBytes.slice()],
  ]);
}

/**
 * Imports a P-256 public key (`CryptoKey`, JWK, `COSE_Key` `Map`, or CBOR `Uint8Array`)
 * into a WebCrypto `ECDSA` `P-256` verification `CryptoKey`.
 *
 * @param {CryptoKey|object|Map|Uint8Array} keyInput
 * @param {{ crypto?: Crypto }} [options]
 * @returns {Promise<CryptoKey>}
 */
export async function coseKeyToWebCryptoPublicKeyP256(keyInput, options = {}) {
  const c = resolveCrypto(options.crypto);
  if (
    keyInput
    && typeof keyInput === 'object'
    && keyInput.type === 'public'
    && keyInput.algorithm?.name === 'ECDSA'
    && keyInput.algorithm?.namedCurve === 'P-256'
  ) {
    return keyInput;
  }
  const coseMap = await publicKeyToCOSEKeyP256(keyInput, options);
  const raw = new Uint8Array(65);
  raw[0] = 0x04;
  raw.set(coseMap.get(-2), 1);
  raw.set(coseMap.get(-3), 33);
  return c.subtle.importKey('raw', raw, { name: 'ECDSA', namedCurve: 'P-256' }, true, ['verify']);
}

/**
 * Computes the RFC 9679 SHA-256 `COSE_Key` thumbprint (`Uint8Array(32)` by default,
 * or `'base64url'` / `'hex'` when `options.encoding` is specified).
 * Supports NIST P-256 (`EC2`) and `Ed25519` (`OKP`) keys, matching Go `ComputeCOSEKeyThumbprint` bit-for-bit.
 *
 * @param {CryptoKey|object|Map|Uint8Array} keyInput
 * @param {{ encoding?: 'bytes'|'base64url'|'hex', crypto?: Crypto }} [options]
 * @returns {Promise<Uint8Array|string>}
 */
export async function computeCOSEKeyThumbprint(keyInput, options = {}) {
  const c = resolveCrypto(options.crypto);
  let canonicalMap;

  if (keyInput instanceof Uint8Array) {
    return computeCOSEKeyThumbprint(decodeCBOR(keyInput, { preferMap: true }), options);
  }
  if (keyInput instanceof Map && keyInput.get(1) === 1 && keyInput.get(-1) === 6) {
    const x = keyInput.get(-2);
    if (!(x instanceof Uint8Array) || x.byteLength !== 32) {
      throw new Error('Invalid Ed25519 OKP COSE_Key x coordinate');
    }
    canonicalMap = new Map([
      [1, 1],
      [-1, 6],
      [-2, x.slice()],
    ]);
  } else if (keyInput && typeof keyInput === 'object' && keyInput.kty === 'OKP' && keyInput.crv === 'Ed25519') {
    const x = base64URLToBytes(keyInput.x);
    if (x.byteLength !== 32) throw new Error('Invalid Ed25519 JWK x coordinate');
    canonicalMap = new Map([
      [1, 1],
      [-1, 6],
      [-2, x],
    ]);
  } else {
    const p256Map = await publicKeyToCOSEKeyP256(keyInput, options);
    canonicalMap = new Map([
      [1, 2],
      [-1, 1],
      [-2, p256Map.get(-2)],
      [-3, p256Map.get(-3)],
    ]);
  }

  const cborBytes = encodeDeterministicCBOR(canonicalMap);
  const digest = new Uint8Array(await c.subtle.digest('SHA-256', cborBytes));
  if (options.encoding === 'base64url') return bytesToBase64URL(digest);
  if (options.encoding === 'hex') return Array.from(digest, (b) => b.toString(16).padStart(2, '0')).join('');
  return digest;
}

async function resolveES256PrivateKey(keyInput, c) {
  if (keyInput && typeof keyInput === 'object' && keyInput.type === 'private') {
    return keyInput;
  }
  if (keyInput && typeof keyInput === 'object' && keyInput.kty === 'EC' && keyInput.crv === 'P-256' && keyInput.d) {
    return c.subtle.importKey('jwk', keyInput, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign']);
  }
  throw new TypeError('Expected WebCrypto ECDSA P-256 private CryptoKey or private JWK');
}

/**
 * Signs an RFC 9052 `COSE_Sign1` message with WebCrypto `ES256` (`ECDSA` P-256 + `SHA-256`).
 * Supports both `(payload, privateKey, options)` and `({ payload, privateKey, ... })`.
 *
 * @param {Uint8Array|string|object} payloadOrOptions
 * @param {CryptoKey|object} [privateKeyArg]
 * @param {{ kid?: Uint8Array|string, externalAAD?: Uint8Array, unprotectedHeaders?: Map<number, any>, tagged?: boolean, detached?: boolean, crypto?: Crypto }} [optionsArg]
 * @returns {Promise<Uint8Array>}
 */
export async function signCOSESign1ES256(payloadOrOptions, privateKeyArg, optionsArg = {}) {
  let payloadInput;
  let privInput;
  let opts;

  if (
    payloadOrOptions
    && typeof payloadOrOptions === 'object'
    && !(payloadOrOptions instanceof Uint8Array)
    && !(payloadOrOptions instanceof ArrayBuffer)
    && !ArrayBuffer.isView(payloadOrOptions)
    && ('payload' in payloadOrOptions || 'privateKey' in payloadOrOptions)
  ) {
    payloadInput = payloadOrOptions.payload;
    privInput = payloadOrOptions.privateKey;
    opts = payloadOrOptions;
  } else {
    payloadInput = payloadOrOptions;
    privInput = privateKeyArg;
    opts = optionsArg || {};
  }

  const c = resolveCrypto(opts.crypto);
  const privateKey = await resolveES256PrivateKey(privInput, c);
  const payloadBytes = typeof payloadInput === 'string'
    ? utf8Encoder.encode(payloadInput)
    : toUint8Array(payloadInput);

  if (payloadBytes.byteLength === 0) {
    throw new Error('COSE_Sign1 payload must be non-empty');
  }

  const protMap = new Map([[1, COSE_ALG_ES256]]);
  if (opts.protectedHeaders instanceof Map) {
    for (const [k, v] of opts.protectedHeaders.entries()) {
      if (k !== 1) protMap.set(k, v);
    }
  }
  const protectedBytes = encodeDeterministicCBOR(protMap);

  const unprotected = new Map();
  if (opts.unprotectedHeaders instanceof Map) {
    for (const [k, v] of opts.unprotectedHeaders.entries()) {
      unprotected.set(k, v);
    }
  }
  if (opts.kid !== undefined && opts.kid !== null) {
    const kidBytes = typeof opts.kid === 'string' ? utf8Encoder.encode(opts.kid) : toUint8Array(opts.kid);
    if (kidBytes.byteLength > 0) {
      unprotected.set(4, kidBytes);
    }
  }

  const externalAAD = opts.externalAAD ? toUint8Array(opts.externalAAD) : new Uint8Array(0);
  const sigStructure = encodeDeterministicCBOR([
    'Signature1',
    protectedBytes,
    externalAAD,
    payloadBytes,
  ]);

  const rawSig = new Uint8Array(
    await c.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, privateKey, sigStructure),
  );
  if (rawSig.byteLength !== 64) {
    throw new Error(`Unexpected WebCrypto P-256 signature length: ${rawSig.byteLength}`);
  }

  const coseArray = [
    protectedBytes,
    unprotected,
    opts.detached ? null : payloadBytes,
    rawSig,
  ];
  const root = opts.tagged ? new CBORTag(CBOR_TAG_COSE_SIGN1, coseArray) : coseArray;
  return encodeDeterministicCBOR(root);
}

function unwrapCOSETags(decoded) {
  let cur = decoded;
  for (let i = 0; i < 4; i++) {
    if (cur instanceof CBORTag && (cur.number === CBOR_TAG_CWT || cur.number === CBOR_TAG_COSE_SIGN1)) {
      cur = cur.content;
    } else {
      break;
    }
  }
  return cur;
}

/**
 * Verifies an RFC 9052 `COSE_Sign1` message using WebCrypto `ES256` (`ECDSA` P-256 + `SHA-256`).
 * Supports both `(coseBytes, publicKey, options)` and `({ coseSign1, publicKey, ... })`.
 *
 * @param {Uint8Array|string|object} coseOrOptions
 * @param {CryptoKey|object|Map|Uint8Array} [publicKeyArg]
 * @param {{ externalAAD?: Uint8Array, detachedPayload?: Uint8Array, crypto?: Crypto }} [optionsArg]
 */
export async function verifyCOSESign1ES256(coseOrOptions, publicKeyArg, optionsArg = {}) {
  let rawInput;
  let pubInput;
  let opts;

  if (
    coseOrOptions
    && typeof coseOrOptions === 'object'
    && !(coseOrOptions instanceof Uint8Array)
    && !(coseOrOptions instanceof ArrayBuffer)
    && !ArrayBuffer.isView(coseOrOptions)
    && ('coseSign1' in coseOrOptions || 'raw' in coseOrOptions || 'publicKey' in coseOrOptions)
  ) {
    rawInput = coseOrOptions.coseSign1 ?? coseOrOptions.raw;
    pubInput = coseOrOptions.publicKey;
    opts = coseOrOptions;
  } else {
    rawInput = coseOrOptions;
    pubInput = publicKeyArg;
    opts = optionsArg || {};
  }

  const c = resolveCrypto(opts.crypto);
  const rawBytes = toUint8Array(rawInput);
  const decoded = unwrapCOSETags(decodeCBOR(rawBytes, { preferMap: true }));
  if (!Array.isArray(decoded) || decoded.length !== 4) {
    throw new Error('Malformed COSE_Sign1 structure');
  }

  const [protectedBytes, unprotectedHeaders, attachedPayload, sigBytes] = decoded;
  if (!(protectedBytes instanceof Uint8Array) || protectedBytes.byteLength === 0) {
    throw new Error('COSE_Sign1 protected header must be a non-empty bstr');
  }
  if (!(unprotectedHeaders instanceof Map)) {
    throw new Error('COSE_Sign1 unprotected header must be a CBOR map');
  }
  if (!(sigBytes instanceof Uint8Array) || sigBytes.byteLength !== 64) {
    throw new Error('COSE_Sign1 ES256 signature must be 64 bytes');
  }

  const protectedHeaders = decodeCBOR(protectedBytes, { preferMap: true });
  if (!(protectedHeaders instanceof Map)) {
    throw new Error('COSE_Sign1 protected header must decode to a CBOR map');
  }
  if (protectedHeaders.has(2)) {
    throw new Error('Unsupported critical COSE header (crit)');
  }
  const alg = protectedHeaders.get(1);
  if (alg !== COSE_ALG_ES256) {
    throw new Error(`Unsupported COSE_Sign1 algorithm: ${alg}`);
  }

  let payloadBytes;
  if (opts.detachedPayload) {
    const det = toUint8Array(opts.detachedPayload);
    if (attachedPayload !== null && (!(attachedPayload instanceof Uint8Array) || !constantTimeEqualBytes(attachedPayload, det))) {
      throw new Error('COSE_Sign1 attached payload conflicts with detached payload');
    }
    payloadBytes = det;
  } else {
    if (!(attachedPayload instanceof Uint8Array) || attachedPayload.byteLength === 0) {
      throw new Error('COSE_Sign1 missing attached payload');
    }
    payloadBytes = attachedPayload;
  }

  const externalAAD = opts.externalAAD ? toUint8Array(opts.externalAAD) : new Uint8Array(0);
  const sigStructure = encodeDeterministicCBOR([
    'Signature1',
    protectedBytes,
    externalAAD,
    payloadBytes,
  ]);

  const verifyKey = await coseKeyToWebCryptoPublicKeyP256(pubInput, { crypto: c });
  const ok = await c.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, verifyKey, sigBytes, sigStructure);
  if (!ok) {
    throw new Error('COSE_Sign1 ES256 signature verification failed');
  }

  let decodedPayload = null;
  try {
    decodedPayload = decodeCBOR(payloadBytes, { preferMap: true });
  } catch {
    decodedPayload = null;
  }

  const kid = protectedHeaders.get(4) ?? unprotectedHeaders.get(4) ?? null;
  return {
    valid: true,
    alg: COSE_ALG_ES256,
    kid,
    payload: payloadBytes,
    decodedPayload,
    protectedHeaders,
    unprotectedHeaders,
  };
}

// ============================================================================
// 3. RFC 8747 Proof-of-Possession CBOR Web Token (`CWT-PoP`) Client Builder
// ============================================================================

/**
 * Normalizes an HTTP(S) target URI to `scheme://host[:port]/path` (stripping query and fragment),
 * matching Go `CanonicalizeCWTPoPTargetURI` bit-for-bit.
 *
 * @param {string} rawURI
 * @returns {string}
 */
export function canonicalizeCWTPoPTargetURI(rawURI) {
  if (typeof rawURI !== 'string' || rawURI.trim().length === 0) {
    throw new Error('Target URI is required');
  }
  const parsed = new URL(rawURI.trim());
  const scheme = parsed.protocol.replace(/:$/, '').toLowerCase();
  if (scheme !== 'https' && scheme !== 'http') {
    throw new Error(`Unsupported target URI scheme: ${scheme}`);
  }
  const path = parsed.pathname || '/';
  return `${scheme}://${parsed.host.toLowerCase()}${path}`;
}

/**
 * Builds an audience-, nonce-, HTTP-method/target-URI-, timestamp-, and `cwt_sha256`-bound
 * RFC 8747 `CWT-PoP` `COSE_Sign1` presentation compatible with Go `VerifyCWTPoPPresentation`.
 *
 * @param {{
 *   cwt: Uint8Array|string,
 *   holderPrivateKey: CryptoKey|object,
 *   holderPublicKey?: CryptoKey|object|Map|Uint8Array,
 *   aud: string,
 *   nonce?: string,
 *   htm?: string,
 *   htu?: string,
 *   cti?: Uint8Array,
 *   iat?: number,
 *   ttlSeconds?: number,
 *   detachCWT?: boolean,
 *   includeHolderCOSEKey?: boolean,
 *   crypto?: Crypto,
 * }} options
 */
export async function createCWTPoPPresentation(options) {
  if (!options || typeof options !== 'object') {
    throw new TypeError('createCWTPoPPresentation options object is required');
  }
  const c = resolveCrypto(options.crypto);
  const cwtBytes = toUint8Array(options.cwt);
  if (cwtBytes.byteLength === 0) {
    throw new Error('CWT bytes must be non-empty');
  }
  const aud = String(options.aud || '').trim();
  if (!aud) {
    throw new Error('CWT-PoP presentation audience (aud) is required');
  }

  const iatSec = options.iat !== undefined ? Math.floor(Number(options.iat)) : Math.floor(Date.now() / 1000);
  const ttlSec = options.ttlSeconds !== undefined ? Math.floor(Number(options.ttlSeconds)) : 120;
  if (!Number.isFinite(iatSec) || !Number.isFinite(ttlSec) || ttlSec <= 0) {
    throw new RangeError('Invalid CWT-PoP iat or ttlSeconds');
  }
  const expSec = iatSec + ttlSec;

  const ctiBytes = options.cti ? toUint8Array(options.cti) : c.getRandomValues(new Uint8Array(16));
  if (ctiBytes.byteLength < 8) {
    throw new Error('CWT-PoP cti must be at least 8 bytes');
  }

  const cwtSha256 = new Uint8Array(await c.subtle.digest('SHA-256', cwtBytes));

  const claimsMap = new Map([
    [CWT_CLAIM_AUD, aud],
    [CWT_CLAIM_EXP, expSec],
    [CWT_CLAIM_IAT, iatSec],
    [CWT_CLAIM_CTI, ctiBytes],
    ['cwt_sha256', cwtSha256],
  ]);
  if (!options.detachCWT) {
    claimsMap.set('cwt', cwtBytes);
  }
  if (options.nonce !== undefined && String(options.nonce).trim() !== '') {
    claimsMap.set('nonce', String(options.nonce).trim());
  }
  let normalizedHtm = '';
  if (options.htm !== undefined && String(options.htm).trim() !== '') {
    normalizedHtm = String(options.htm).trim().toUpperCase();
    claimsMap.set('htm', normalizedHtm);
  }
  let normalizedHtu = '';
  if (options.htu !== undefined && String(options.htu).trim() !== '') {
    normalizedHtu = canonicalizeCWTPoPTargetURI(String(options.htu));
    claimsMap.set('htu', normalizedHtu);
  }

  const payloadBytes = encodeDeterministicCBOR(claimsMap);

  let kidBytes;
  const unprotectedHeaders = new Map();
  if (options.holderPublicKey) {
    kidBytes = await computeCOSEKeyThumbprint(options.holderPublicKey, { crypto: c });
    if (options.includeHolderCOSEKey) {
      const holderCOSEMap = await publicKeyToCOSEKeyP256(options.holderPublicKey, { crypto: c });
      unprotectedHeaders.set(COSE_HEADER_HOLDER_COSE_KEY, holderCOSEMap);
    }
  } else if (options.kid) {
    kidBytes = typeof options.kid === 'string' ? utf8Encoder.encode(options.kid) : toUint8Array(options.kid);
  }

  const presentationBytes = await signCOSESign1ES256({
    payload: payloadBytes,
    privateKey: options.holderPrivateKey,
    kid: kidBytes,
    unprotectedHeaders,
    crypto: c,
  });

  return {
    presentationBytes,
    presentationBase64URL: bytesToBase64URL(presentationBytes),
    cti: ctiBytes,
    cwtSha256,
    iat: iatSec,
    exp: expSec,
    aud,
    htm: normalizedHtm,
    htu: normalizedHtu,
  };
}

// ============================================================================
// 4. OAuth 2.0 / OpenID FAPI 2.0 `JARM` Response Extractor & JWT Verifier
// ============================================================================

/**
 * Bounded client-side single-use `jti` replay cache for OAuth 2.0 JARM response JWTs.
 */
export class JARMReplayCache {
  constructor({ maxEntries = 1024 } = {}) {
    this.maxEntries = maxEntries;
    this.entries = new Map();
  }

  checkAndRecord(issuer, jti, nowSeconds, expSeconds) {
    if (!issuer || !jti) return false;
    const key = `${issuer}|${jti}`;
    const existingExp = this.entries.get(key);
    if (existingExp !== undefined && nowSeconds < existingExp) {
      return false;
    }
    if (this.entries.size >= this.maxEntries) {
      for (const [k, exp] of this.entries.entries()) {
        if (nowSeconds >= exp) this.entries.delete(k);
      }
      if (this.entries.size >= this.maxEntries) {
        const oldestKey = this.entries.keys().next().value;
        if (oldestKey !== undefined) this.entries.delete(oldestKey);
      }
    }
    this.entries.set(key, expSeconds);
    return true;
  }
}

/**
 * Extracts the compact JARM `response` JWT from a URL string, `URL`, Browser `Location` object
 * (`{ href, search, hash }`), `URLSearchParams`, `FormData`, or `{ response }` POST payload.
 * Strictly rejects ambiguous dual query+fragment `response` parameters and unsigned `?code=` downgrades.
 *
 * @param {string|URL|object} input
 * @param {{ expectedMode?: string }} [options]
 * @returns {{ responseJWT: string, mode: string }}
 */
export function extractJARMTokenFromLocation(input, options = {}) {
  const expectedMode = options.expectedMode ? String(options.expectedMode).trim().toLowerCase() : '';

  if (typeof FormData !== 'undefined' && input instanceof FormData) {
    const resp = input.get('response');
    if (typeof resp !== 'string' || !resp.trim()) {
      throw new Error('Missing JARM response field in FormData');
    }
    if (expectedMode && expectedMode !== JARM_MODE_FORM_POST_JWT) {
      throw new Error(`Expected JARM mode ${expectedMode}, got form_post.jwt`);
    }
    return { responseJWT: resp.trim(), mode: JARM_MODE_FORM_POST_JWT };
  }

  if (input instanceof URLSearchParams) {
    const resp = input.get('response');
    if (!resp || !resp.trim()) {
      throw new Error('Missing JARM response parameter');
    }
    const mode = expectedMode === JARM_MODE_FORM_POST_JWT ? JARM_MODE_FORM_POST_JWT : JARM_MODE_QUERY_JWT;
    return { responseJWT: resp.trim(), mode };
  }

  if (input && typeof input === 'object' && !(input instanceof URL) && typeof input.response === 'string') {
    if (!input.response.trim()) throw new Error('Empty JARM response field');
    if (expectedMode && expectedMode !== JARM_MODE_FORM_POST_JWT) {
      throw new Error(`Expected JARM mode ${expectedMode}, got form_post.jwt`);
    }
    return { responseJWT: input.response.trim(), mode: JARM_MODE_FORM_POST_JWT };
  }

  let searchStr = '';
  let hashStr = '';

  if (typeof input === 'string') {
    const trimmed = input.trim();
    if (!trimmed) throw new Error('Empty JARM callback input');
    if (trimmed.includes('://')) {
      const u = new URL(trimmed);
      searchStr = u.search;
      hashStr = u.hash;
    } else if (trimmed.startsWith('?')) {
      searchStr = trimmed;
    } else if (trimmed.startsWith('#')) {
      hashStr = trimmed;
    } else if (trimmed.startsWith('response=')) {
      const p = new URLSearchParams(trimmed);
      const r = p.get('response');
      if (!r) throw new Error('Missing JARM response parameter');
      if (expectedMode && expectedMode !== JARM_MODE_FORM_POST_JWT) {
        throw new Error(`Expected JARM mode ${expectedMode}, got form_post.jwt`);
      }
      return { responseJWT: r, mode: JARM_MODE_FORM_POST_JWT };
    } else {
      throw new Error('Malformed JARM location string');
    }
  } else if (input instanceof URL) {
    searchStr = input.search;
    hashStr = input.hash;
  } else if (input && typeof input === 'object') {
    searchStr = typeof input.search === 'string' ? input.search : '';
    hashStr = typeof input.hash === 'string' ? input.hash : '';
    if (!searchStr && !hashStr && typeof input.href === 'string') {
      const u = new URL(input.href);
      searchStr = u.search;
      hashStr = u.hash;
    }
  } else {
    throw new TypeError('Unsupported location input for extractJARMTokenFromLocation');
  }

  const qParams = new URLSearchParams(searchStr.startsWith('?') ? searchStr.slice(1) : searchStr);
  const fParams = new URLSearchParams(hashStr.startsWith('#') ? hashStr.slice(1) : hashStr);
  const qResp = qParams.get('response');
  const fResp = fParams.get('response');

  if (qResp && fResp) {
    throw new Error('Ambiguous JARM callback: response parameter present in both query and fragment');
  }
  if (qResp) {
    if (expectedMode && expectedMode !== JARM_MODE_QUERY_JWT && expectedMode !== JARM_MODE_JWT) {
      throw new Error(`Expected JARM mode ${expectedMode}, got query.jwt`);
    }
    return { responseJWT: qResp, mode: JARM_MODE_QUERY_JWT };
  }
  if (fResp) {
    if (expectedMode && expectedMode !== JARM_MODE_FRAGMENT_JWT && expectedMode !== JARM_MODE_JWT) {
      throw new Error(`Expected JARM mode ${expectedMode}, got fragment.jwt`);
    }
    return { responseJWT: fResp, mode: JARM_MODE_FRAGMENT_JWT };
  }
  throw new Error('Missing JARM response JWT parameter (unsigned OAuth parameters rejected)');
}

async function importJARMVerifyKey(keyInput, alg, c) {
  if (keyInput && typeof keyInput === 'object' && keyInput.type === 'public') {
    return keyInput;
  }
  if (alg === 'ES256') {
    if (keyInput && typeof keyInput === 'object' && keyInput.kty === 'EC' && keyInput.crv === 'P-256') {
      return c.subtle.importKey('jwk', keyInput, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);
    }
  } else if (alg === 'EdDSA') {
    if (keyInput && typeof keyInput === 'object' && keyInput.kty === 'OKP' && keyInput.crv === 'Ed25519') {
      const raw = base64URLToBytes(keyInput.x);
      return c.subtle.importKey('raw', raw, { name: 'Ed25519' }, false, ['verify']);
    }
    if (keyInput instanceof Uint8Array && keyInput.byteLength === 32) {
      return c.subtle.importKey('raw', keyInput, { name: 'Ed25519' }, false, ['verify']);
    }
  }
  throw new TypeError(`Incompatible public key for JARM alg ${alg}`);
}

/**
 * Parses and cryptographically verifies an OAuth 2.0 / OpenID FAPI 2.0 JARM response JWT
 * (`ES256` or `EdDSA`), enforcing `iss`, exact `aud === clientId`, constant-time `state` CSRF binding,
 * expiry/lifetime bounds, mutual exclusion of `code` vs `error`, and single-use `jti` anti-replay.
 *
 * @param {string} rawJWT
 * @param {{
 *   issuerPublicKey?: CryptoKey|object|Uint8Array,
 *   trustedIssuerKeys?: Array<CryptoKey|object|Uint8Array>,
 *   expectedIssuer: string,
 *   expectedClientId: string,
 *   expectedState?: string,
 *   replayCache?: JARMReplayCache,
 *   seenJTIs?: Set<string>,
 *   nowSeconds?: number,
 *   clockSkewSeconds?: number,
 *   maxLifetimeSeconds?: number,
 *   crypto?: Crypto,
 * }} options
 */
export async function verifyJARMResponseJWT(rawJWT, options) {
  if (typeof rawJWT !== 'string' || rawJWT.trim().length === 0 || rawJWT.length > MAX_JARM_JWT_BYTES) {
    throw new Error('Invalid or oversized JARM JWT');
  }
  if (!options || typeof options !== 'object') {
    throw new TypeError('verifyJARMResponseJWT options object is required');
  }
  const c = resolveCrypto(options.crypto);
  const expectedIssuer = String(options.expectedIssuer || '').trim();
  const expectedClientId = String(options.expectedClientId || '').trim();
  if (!expectedIssuer || !expectedClientId) {
    throw new Error('expectedIssuer and expectedClientId are required for JARM verification');
  }

  const parts = rawJWT.trim().split('.');
  if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
    throw new Error('Malformed compact JARM JWS');
  }

  const hdrJSONBytes = base64URLToBytes(parts[0]);
  const payloadJSONBytes = base64URLToBytes(parts[1]);
  const sigBytes = base64URLToBytes(parts[2]);
  if (sigBytes.byteLength !== 64) {
    throw new Error('JARM signature must be 64 bytes');
  }

  const header = JSON.parse(utf8Decoder.decode(hdrJSONBytes));
  if (!header || typeof header !== 'object' || Array.isArray(header)) {
    throw new Error('Invalid JARM JWS header');
  }
  if (Array.isArray(header.crit) && header.crit.length > 0) {
    throw new Error('Unsupported critical JARM JWS header');
  }
  if (header.alg !== 'ES256' && header.alg !== 'EdDSA') {
    throw new Error(`Unsupported or insecure JARM signing algorithm: ${header.alg}`);
  }
  const normTyp = header.typ ? String(header.typ).trim().toLowerCase() : '';
  if (normTyp && normTyp !== 'jwt' && normTyp !== 'oauth-authz-resp+jwt') {
    throw new Error(`Unexpected JARM JWT typ: ${header.typ}`);
  }

  const keyCandidates = [];
  if (options.issuerPublicKey) keyCandidates.push(options.issuerPublicKey);
  if (Array.isArray(options.trustedIssuerKeys)) keyCandidates.push(...options.trustedIssuerKeys);
  if (keyCandidates.length === 0) {
    throw new Error('At least one trusted issuerPublicKey is required');
  }

  const signingInputBytes = utf8Encoder.encode(`${parts[0]}.${parts[1]}`);
  const verifyAlg = header.alg === 'EdDSA' ? { name: 'Ed25519' } : { name: 'ECDSA', hash: 'SHA-256' };
  let sigValid = false;
  for (const candidate of keyCandidates) {
    try {
      const cryptoKey = await importJARMVerifyKey(candidate, header.alg, c);
      if (await c.subtle.verify(verifyAlg, cryptoKey, sigBytes, signingInputBytes)) {
        sigValid = true;
        break;
      }
    } catch {
      // Try next trusted key in rotation ring.
    }
  }
  if (!sigValid) {
    throw new Error('JARM JWT cryptographic signature verification failed');
  }

  const claims = JSON.parse(utf8Decoder.decode(payloadJSONBytes));
  if (!claims || typeof claims !== 'object' || Array.isArray(claims)) {
    throw new Error('Invalid JARM JWT claims object');
  }

  if (typeof claims.iss !== 'string' || !constantTimeEqualStrings(claims.iss, expectedIssuer)) {
    throw new Error('JARM iss claim mismatch');
  }

  let audStr = '';
  if (typeof claims.aud === 'string') {
    audStr = claims.aud;
  } else if (Array.isArray(claims.aud) && claims.aud.length === 1 && typeof claims.aud[0] === 'string') {
    audStr = claims.aud[0];
  }
  if (!audStr || !constantTimeEqualStrings(audStr, expectedClientId)) {
    throw new Error('JARM aud claim does not match expected client_id');
  }

  const expectedState = options.expectedState !== undefined ? String(options.expectedState) : '';
  const actualState = claims.state !== undefined ? String(claims.state) : '';
  if (!constantTimeEqualStrings(actualState, expectedState)) {
    throw new Error('JARM state CSRF binding mismatch');
  }

  const nowSec = options.nowSeconds !== undefined ? Number(options.nowSeconds) : Math.floor(Date.now() / 1000);
  const skewSec = options.clockSkewSeconds !== undefined ? Number(options.clockSkewSeconds) : DEFAULT_CLOCK_SKEW_SECONDS;
  const maxLifeSec = options.maxLifetimeSeconds !== undefined
    ? Number(options.maxLifetimeSeconds)
    : DEFAULT_JARM_MAX_LIFETIME_SECONDS;

  if (!Number.isInteger(claims.exp) || !Number.isInteger(claims.iat) || claims.exp <= claims.iat) {
    throw new Error('Missing or invalid JARM iat/exp claims');
  }
  if (claims.exp - claims.iat > maxLifeSec + skewSec) {
    throw new Error('JARM token lifetime exceeds maximum allowed');
  }
  if (nowSec > claims.exp + skewSec || claims.iat > nowSec + skewSec) {
    throw new Error('JARM token is expired or issued in the future');
  }
  if (claims.nbf !== undefined && (!Number.isInteger(claims.nbf) || nowSec + skewSec < claims.nbf)) {
    throw new Error('JARM token is not yet valid (nbf)');
  }

  const hasCode = typeof claims.code === 'string' && claims.code.trim().length > 0;
  const hasErr = typeof claims.error === 'string' && claims.error.trim().length > 0;
  if (hasCode === hasErr) {
    throw new Error('JARM payload must contain either code or error (mutually exclusive)');
  }

  if (typeof claims.jti !== 'string' || claims.jti.trim().length === 0) {
    throw new Error('JARM JWT missing single-use jti claim');
  }
  if (options.replayCache) {
    if (!options.replayCache.checkAndRecord(claims.iss, claims.jti, nowSec, claims.exp + skewSec)) {
      throw new Error('Replayed JARM jti detected');
    }
  }
  if (options.seenJTIs instanceof Set) {
    if (options.seenJTIs.has(claims.jti)) {
      throw new Error('Replayed JARM jti detected');
    }
    options.seenJTIs.add(claims.jti);
  }

  return {
    valid: true,
    header,
    claims,
    iss: claims.iss,
    aud: audStr,
    jti: claims.jti,
    state: actualState,
    code: hasCode ? claims.code : null,
    scope: typeof claims.scope === 'string' ? claims.scope : '',
    isError: hasErr,
    error: hasErr ? claims.error : null,
    errorDescription: typeof claims.error_description === 'string' ? claims.error_description : '',
  };
}
