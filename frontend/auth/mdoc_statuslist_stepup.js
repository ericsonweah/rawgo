'use strict';

/**
 * Zero-dependency ISO/IEC 18013-5 `mso_mdoc` CBOR/COSE_Sign1 Wallet & Selective Disclosure,
 * IETF OAuth Status List (`statuslist+jwt` zlib DecompressionStream), and RFC 9470 OAuth 2.0
 * Step-Up Authentication Challenge Client (`@rawgo/frontend/auth` v1.8.0).
 *
 * Pure vanilla ES2022 + WebCrypto (`globalThis.crypto.subtle`) + Web Streams (`DecompressionStream('deflate')`)
 * — 0 npm dependencies.
 */

import {
  bytesToBase64URL,
  base64URLToBytes,
} from './passkeys.js';
import { computeJWKThumbprintSHA256 } from './dpop.js';

export const CBOR_TAG_DATETIME_STRING = 0;
export const CBOR_TAG_ENCODED_CBOR_BYTES = 24;
export const CBOR_TAG_FULL_DATE = 1004;

export const CREDENTIAL_FORMAT_MSO_MDOC = 'mso_mdoc';
export const MDOC_DOCTYPE_MDL = 'org.iso.18013.5.1.mDL';
export const MDOC_DEFAULT_NAMESPACE_MDL = 'org.iso.18013.5.1';
export const MDOC_HANDOVER_TYPE_OPENID4VP = 'OpenID4VPHandover';

export const COSE_ALG_ES256 = -7;
export const COSE_ALG_EDDSA = -8;

export const STATUS_LIST_JWT_TYP = 'statuslist+jwt';
export const STATUS_VALID = 0;
export const STATUS_INVALID = 1;
export const STATUS_SUSPENDED = 2;

export const STEP_UP_ERROR_CODE = 'insufficient_user_authentication';
export const ACR_PHISHING_RESISTANT_HARDWARE = 'urn:rawgo:acr:fido2-hardware';
export const ACR_MULTI_FACTOR = 'urn:rawgo:acr:mfa';
export const ACR_PASSWORD = 'urn:rawgo:acr:pwd';

const MAX_CBOR_BYTES = 256 * 1024;
const MAX_CBOR_DEPTH = 16;
const MAX_CBOR_COLLECTION_LEN = 8192;
const MAX_STATUS_LIST_JWT_BYTES = 768 * 1024;
const MAX_STATUS_LIST_COMPRESSED_BYTES = 512 * 1024;
const DEFAULT_MAX_STATUS_LIST_DECOMPRESSED_BYTES = 1024 * 1024; // 1 MiB zip-bomb ceiling

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder('utf-8', { fatal: true });

function resolveCrypto(cryptoOverride) {
  const c = cryptoOverride || globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (globalThis.crypto.subtle + getRandomValues) is required');
  }
  return c;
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

function concatBytes(...chunks) {
  let total = 0;
  for (const c of chunks) total += c.byteLength;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.byteLength;
  }
  return out;
}

function compareByteLexicographic(a, b) {
  const minLen = Math.min(a.byteLength, b.byteLength);
  for (let i = 0; i < minLen; i++) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return a.byteLength - b.byteLength;
}

// ============================================================================
// 1. RFC 8949 Deterministic CBOR Encoder & Bounded Decoder (w/ Tag 24 & Maps)
// ============================================================================

/**
 * Represents an RFC 8949 Major Type 6 Tagged Data Item (e.g. Tag 24 `EncodedCBORBytes`
 * `0xd8 0x18 <bstr>`, Tag 0 RFC 3339 `tdate`, or Tag 1004 `full-date`).
 */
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

/**
 * Convenience constructor for RFC 8949 `CBORTag`.
 *
 * @param {number} number
 * @param {any} content
 */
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
    throw new RangeError(`Invalid CBOR head argument: ${arg}`);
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

/**
 * Encodes a JavaScript value into RFC 8949 §4.2.1 Core Deterministic CBOR bytes.
 * Supports `CBORTag` (including Tag 24 `0xd8 0x18 <bstr>`), `Map` (for integer-keyed
 * `COSE_Key` and `COSE_Sign1` headers), `Uint8Array`, plain objects, arrays, numbers,
 * `BigInt`, booleans, and `null`.
 *
 * @param {any} value
 * @returns {Uint8Array}
 */
export function encodeCBOR(value) {
  return encodeCBORDepth(value, 0);
}

function encodeCBORDepth(value, depth) {
  if (depth > MAX_CBOR_DEPTH) {
    throw new Error('CBOR encoding exceeded maximum nesting depth');
  }
  if (value === null || value === undefined) {
    return new Uint8Array([0xf6]);
  }
  if (typeof value === 'boolean') {
    return new Uint8Array([value ? 0xf5 : 0xf4]);
  }
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) {
      throw new TypeError('CBOR cannot encode non-finite float');
    }
    if (Number.isInteger(value) && Number.isSafeInteger(value)) {
      if (value >= 0) return encodeCBORHead(0, value);
      return encodeCBORHead(1, -1 - value);
    }
    const out = new Uint8Array(9);
    out[0] = 0xfb;
    new DataView(out.buffer).setFloat64(1, value, false);
    return out;
  }
  if (typeof value === 'bigint') {
    if (value >= 0n) {
      return encodeCBORHead(0, value);
    }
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
  if (value instanceof CBORTag) {
    const head = encodeCBORHead(6, value.number);
    const body = encodeCBORDepth(value.content, depth + 1);
    return concatBytes(head, body);
  }
  if (value instanceof Date) {
    const head = encodeCBORHead(6, CBOR_TAG_DATETIME_STRING);
    const body = encodeCBORDepth(value.toISOString().replace(/\.\d{3}Z$/, 'Z'), depth + 1);
    return concatBytes(head, body);
  }
  if (Array.isArray(value)) {
    const parts = [encodeCBORHead(4, value.length)];
    for (let i = 0; i < value.length; i++) {
      parts.push(encodeCBORDepth(value[i], depth + 1));
    }
    return concatBytes(...parts);
  }
  if (value instanceof Map) {
    const encodedEntries = [];
    for (const [k, v] of value.entries()) {
      encodedEntries.push({
        kBytes: encodeCBORDepth(k, depth + 1),
        vBytes: encodeCBORDepth(v, depth + 1),
      });
    }
    encodedEntries.sort((a, b) => compareByteLexicographic(a.kBytes, b.kBytes));
    const parts = [encodeCBORHead(5, encodedEntries.length)];
    for (const entry of encodedEntries) {
      parts.push(entry.kBytes, entry.vBytes);
    }
    return concatBytes(...parts);
  }
  if (typeof value === 'object') {
    const encodedEntries = [];
    for (const [k, v] of Object.entries(value)) {
      if (v === undefined) continue;
      encodedEntries.push({
        kBytes: encodeCBORDepth(k, depth + 1),
        vBytes: encodeCBORDepth(v, depth + 1),
      });
    }
    encodedEntries.sort((a, b) => compareByteLexicographic(a.kBytes, b.kBytes));
    const parts = [encodeCBORHead(5, encodedEntries.length)];
    for (const entry of encodedEntries) {
      parts.push(entry.kBytes, entry.vBytes);
    }
    return concatBytes(...parts);
  }
  throw new TypeError(`Unsupported CBOR value type: ${typeof value}`);
}

function decodeFloat16(bits) {
  const sign = (bits & 0x8000) ? -1 : 1;
  const exp = (bits >> 10) & 0x1f;
  const frac = bits & 0x03ff;
  if (exp === 0) {
    return sign * Math.pow(2, -14) * (frac / 1024);
  }
  if (exp === 0x1f) {
    return frac ? NaN : sign * Infinity;
  }
  return sign * Math.pow(2, exp - 15) * (1 + frac / 1024);
}

/**
 * Decodes a single well-formed RFC 8949 CBOR data item from `input`.
 * Integer-keyed maps (e.g., `COSE_Key` or `MSO.valueDigests` inner maps) decode into `Map`;
 * string-keyed maps decode into plain objects unless `options.mapsAsMap === true`.
 * Major Type 6 tags decode into `CBORTag(number, content)`.
 *
 * @param {Uint8Array | ArrayBuffer} input
 * @param {object} [options]
 * @param {boolean} [options.mapsAsMap=false]
 */
export function decodeCBOR(input, options = {}) {
  const bytes = toUint8Array(input);
  if (bytes.byteLength === 0 || bytes.byteLength > MAX_CBOR_BYTES) {
    throw new Error('CBOR input is empty or exceeds 256 KiB limit');
  }
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  let pos = 0;

  function readArg(info) {
    if (info < 24) return info;
    if (info === 24) {
      if (pos + 1 > bytes.byteLength) throw new Error('Truncated CBOR 1-byte argument');
      return bytes[pos++];
    }
    if (info === 25) {
      if (pos + 2 > bytes.byteLength) throw new Error('Truncated CBOR 2-byte argument');
      const v = view.getUint16(pos, false);
      pos += 2;
      return v;
    }
    if (info === 26) {
      if (pos + 4 > bytes.byteLength) throw new Error('Truncated CBOR 4-byte argument');
      const v = view.getUint32(pos, false);
      pos += 4;
      return v;
    }
    if (info === 27) {
      if (pos + 8 > bytes.byteLength) throw new Error('Truncated CBOR 8-byte argument');
      const big = view.getBigUint64(pos, false);
      pos += 8;
      if (big <= BigInt(Number.MAX_SAFE_INTEGER)) {
        return Number(big);
      }
      return big;
    }
    throw new Error(`Unsupported or indefinite-length CBOR argument (${info})`);
  }

  function readItem(depth) {
    if (depth > MAX_CBOR_DEPTH) {
      throw new Error('CBOR decoding exceeded maximum nesting depth');
    }
    if (pos >= bytes.byteLength) {
      throw new Error('Unexpected end of CBOR buffer');
    }
    const initial = bytes[pos++];
    const major = initial >> 5;
    const info = initial & 0x1f;

    switch (major) {
      case 0:
        return readArg(info);
      case 1: {
        const arg = readArg(info);
        if (typeof arg === 'bigint') {
          const neg = -1n - arg;
          if (neg >= BigInt(Number.MIN_SAFE_INTEGER)) return Number(neg);
          return neg;
        }
        return -1 - arg;
      }
      case 2: {
        const len = Number(readArg(info));
        if (!Number.isSafeInteger(len) || len < 0 || pos + len > bytes.byteLength) {
          throw new Error('CBOR byte string exceeds buffer');
        }
        const out = bytes.slice(pos, pos + len);
        pos += len;
        return out;
      }
      case 3: {
        const len = Number(readArg(info));
        if (!Number.isSafeInteger(len) || len < 0 || pos + len > bytes.byteLength) {
          throw new Error('CBOR text string exceeds buffer');
        }
        const slice = bytes.subarray(pos, pos + len);
        pos += len;
        return utf8Decoder.decode(slice);
      }
      case 4: {
        const count = Number(readArg(info));
        if (!Number.isSafeInteger(count) || count < 0 || count > MAX_CBOR_COLLECTION_LEN) {
          throw new Error('CBOR array length out of bounds');
        }
        const arr = new Array(count);
        for (let i = 0; i < count; i++) {
          arr[i] = readItem(depth + 1);
        }
        return arr;
      }
      case 5: {
        const count = Number(readArg(info));
        if (!Number.isSafeInteger(count) || count < 0 || count > MAX_CBOR_COLLECTION_LEN) {
          throw new Error('CBOR map length out of bounds');
        }
        const pairs = new Array(count);
        let allStringKeys = !options.mapsAsMap;
        for (let i = 0; i < count; i++) {
          const k = readItem(depth + 1);
          const v = readItem(depth + 1);
          if (typeof k !== 'string') {
            allStringKeys = false;
          }
          pairs[i] = [k, v];
        }
        if (!allStringKeys) {
          const m = new Map();
          for (const [k, v] of pairs) {
            if (m.has(k)) throw new Error('Duplicate key in CBOR map');
            m.set(k, v);
          }
          return m;
        }
        const obj = {};
        const seenKeys = new Set();
        for (const [k, v] of pairs) {
          if (seenKeys.has(k)) throw new Error(`Duplicate string key "${k}" in CBOR map`);
          seenKeys.add(k);
          Object.defineProperty(obj, k, {
            value: v,
            enumerable: true,
            configurable: true,
            writable: true,
          });
        }
        return obj;
      }
      case 6: {
        const tagNum = Number(readArg(info));
        if (!Number.isSafeInteger(tagNum) || tagNum < 0) {
          throw new Error('CBOR tag number out of safe integer range');
        }
        const content = readItem(depth + 1);
        return new CBORTag(tagNum, content);
      }
      case 7: {
        if (info === 20) return false;
        if (info === 21) return true;
        if (info === 22) return null;
        if (info === 23) return undefined;
        if (info === 25) {
          if (pos + 2 > bytes.byteLength) throw new Error('Truncated CBOR float16');
          const bits = view.getUint16(pos, false);
          pos += 2;
          return decodeFloat16(bits);
        }
        if (info === 26) {
          if (pos + 4 > bytes.byteLength) throw new Error('Truncated CBOR float32');
          const f = view.getFloat32(pos, false);
          pos += 4;
          return f;
        }
        if (info === 27) {
          if (pos + 8 > bytes.byteLength) throw new Error('Truncated CBOR float64');
          const f = view.getFloat64(pos, false);
          pos += 8;
          return f;
        }
        throw new Error(`Unsupported CBOR simple/float info (${info})`);
      }
      default:
        throw new Error(`Unknown CBOR major type (${major})`);
    }
  }

  const root = readItem(0);
  if (pos !== bytes.byteLength) {
    throw new Error('Trailing bytes after top-level CBOR item');
  }
  return root;
}

// ============================================================================
// 2. ISO/IEC 18013-5 `mso_mdoc` Parsing, Selective Disclosure & Presentation
// ============================================================================

function unwrapCBORValue(v) {
  if (v instanceof CBORTag) {
    if (v.number === CBOR_TAG_DATETIME_STRING || v.number === CBOR_TAG_FULL_DATE) {
      return typeof v.content === 'string' ? v.content : unwrapCBORValue(v.content);
    }
    return unwrapCBORValue(v.content);
  }
  if (Array.isArray(v)) {
    return v.map(unwrapCBORValue);
  }
  if (v instanceof Map) {
    const m = new Map();
    for (const [k, val] of v.entries()) {
      m.set(k, unwrapCBORValue(val));
    }
    return m;
  }
  if (v && typeof v === 'object' && !(v instanceof Uint8Array)) {
    const out = {};
    for (const [k, val] of Object.entries(v)) {
      Object.defineProperty(out, k, {
        value: unwrapCBORValue(val),
        enumerable: true,
        configurable: true,
        writable: true,
      });
    }
    return out;
  }
  return v;
}

function getField(container, key) {
  if (!container) return undefined;
  if (container instanceof Map) return container.get(key);
  if (typeof container === 'object') return container[key];
  return undefined;
}

function decodeIssuerSignedItemBytes(itemBytes) {
  if (!(itemBytes instanceof Uint8Array) || itemBytes.byteLength === 0) {
    throw new Error('Invalid IssuerSignedItemBytes');
  }
  const m = decodeCBOR(itemBytes);
  const digestID = getField(m, 'digestID');
  const random = getField(m, 'random');
  const elementIdentifier = getField(m, 'elementIdentifier');
  const elementValue = getField(m, 'elementValue');
  if (!Number.isInteger(digestID) || digestID < 0) {
    throw new Error('Invalid IssuerSignedItem digestID');
  }
  if (!(random instanceof Uint8Array) || random.byteLength < 16) {
    throw new Error('IssuerSignedItem random salt must be at least 16 bytes');
  }
  if (typeof elementIdentifier !== 'string' || !elementIdentifier.trim()) {
    throw new Error('Invalid IssuerSignedItem elementIdentifier');
  }
  if (elementValue === undefined && !(m instanceof Map ? m.has('elementValue') : Object.prototype.hasOwnProperty.call(m, 'elementValue'))) {
    throw new Error('Missing IssuerSignedItem elementValue');
  }
  return {
    digestID,
    random: random.slice(),
    elementIdentifier,
    elementValue: unwrapCBORValue(elementValue),
    rawItemBytes: itemBytes.slice(),
  };
}

function decodeMSOPayload(msoPayloadBytes) {
  if (!(msoPayloadBytes instanceof Uint8Array) || msoPayloadBytes.byteLength === 0) {
    return null;
  }
  let decoded = decodeCBOR(msoPayloadBytes);
  if (decoded instanceof CBORTag && decoded.number === CBOR_TAG_ENCODED_CBOR_BYTES) {
    if (!(decoded.content instanceof Uint8Array)) {
      throw new Error('MSO Tag 24 must wrap a CBOR byte string');
    }
    decoded = decodeCBOR(decoded.content);
  }
  const version = getField(decoded, 'version');
  const digestAlgorithm = getField(decoded, 'digestAlgorithm');
  const docType = getField(decoded, 'docType');
  const validityRaw = getField(decoded, 'validityInfo');
  const deviceKeyInfo = getField(decoded, 'deviceKeyInfo');
  const deviceKeyCOSE = getField(deviceKeyInfo, 'deviceKey');
  const statusRaw = unwrapCBORValue(getField(decoded, 'status'));
  const valueDigestsRaw = getField(decoded, 'valueDigests');

  return {
    version,
    digestAlgorithm,
    docType,
    validityInfo: unwrapCBORValue(validityRaw),
    deviceKeyCOSE,
    valueDigests: valueDigestsRaw,
    status: statusRaw || undefined,
  };
}

function encodeMDOCDocumentToBase64URL(docType, nameSpaces, issuerAuth) {
  const nsCBOR = {};
  for (const [nsName, items] of Object.entries(nameSpaces)) {
    Object.defineProperty(nsCBOR, nsName, {
      value: items.map((item) => new CBORTag(CBOR_TAG_ENCODED_CBOR_BYTES, item.rawItemBytes)),
      enumerable: true,
      configurable: true,
      writable: true,
    });
  }
  const docMap = {
    docType,
    issuerSigned: {
      nameSpaces: nsCBOR,
      issuerAuth,
    },
  };
  return bytesToBase64URL(encodeCBOR(docMap));
}

/**
 * Parses a base64url-encoded ISO/IEC 18013-5 `Document` (or single-document `DeviceResponse`)
 * while preserving exact Tag-24 `IssuerSignedItemBytes` for zero-mutation selective disclosure.
 *
 * @param {string} mdocB64Url
 */
export function parseMDOC(mdocB64Url) {
  if (typeof mdocB64Url !== 'string' || !mdocB64Url.trim()) {
    throw new Error('parseMDOC requires a non-empty base64url string');
  }
  const rawBytes = base64URLToBytes(mdocB64Url.trim());
  let root = decodeCBOR(rawBytes);
  const docsArr = getField(root, 'documents');
  if (Array.isArray(docsArr)) {
    if (docsArr.length === 0) throw new Error('DeviceResponse contains zero documents');
    root = docsArr[0];
  }

  const docType = getField(root, 'docType');
  if (typeof docType !== 'string' || !docType.trim()) {
    throw new Error('Invalid mdoc: missing docType');
  }
  const issuerSigned = getField(root, 'issuerSigned');
  if (!issuerSigned || typeof issuerSigned !== 'object') {
    throw new Error('Invalid mdoc: missing issuerSigned');
  }
  const issuerAuth = getField(issuerSigned, 'issuerAuth');
  if (!Array.isArray(issuerAuth) || issuerAuth.length !== 4) {
    throw new Error('Invalid mdoc: issuerAuth must be a 4-element COSE_Sign1 array');
  }

  const nameSpacesRaw = getField(issuerSigned, 'nameSpaces');
  const nameSpaces = {};
  const claimsByNamespace = {};

  if (nameSpacesRaw && typeof nameSpacesRaw === 'object') {
    const entries = nameSpacesRaw instanceof Map
      ? Array.from(nameSpacesRaw.entries())
      : Object.entries(nameSpacesRaw);
    for (const [nsName, rawArr] of entries) {
      if (typeof nsName !== 'string' || !nsName.trim() || !Array.isArray(rawArr)) {
        throw new Error('Invalid mdoc issuerSigned.nameSpaces entry');
      }
      const parsedItems = [];
      const nsClaims = {};
      for (const elem of rawArr) {
        if (!(elem instanceof CBORTag) || elem.number !== CBOR_TAG_ENCODED_CBOR_BYTES) {
          throw new Error('IssuerSignedItem must be wrapped in CBOR Tag 24');
        }
        const parsedItem = decodeIssuerSignedItemBytes(elem.content);
        parsedItems.push(parsedItem);
        Object.defineProperty(nsClaims, parsedItem.elementIdentifier, {
          value: parsedItem.elementValue,
          enumerable: true,
          configurable: true,
          writable: true,
        });
      }
      Object.defineProperty(nameSpaces, nsName, {
        value: parsedItems,
        enumerable: true,
        configurable: true,
        writable: true,
      });
      Object.defineProperty(claimsByNamespace, nsName, {
        value: nsClaims,
        enumerable: true,
        configurable: true,
        writable: true,
      });
    }
  }

  const mso = issuerAuth[2] instanceof Uint8Array ? decodeMSOPayload(issuerAuth[2]) : null;
  return {
    format: CREDENTIAL_FORMAT_MSO_MDOC,
    docType,
    doctype: docType,
    nameSpaces,
    claimsByNamespace,
    claims: claimsByNamespace,
    issuerAuth,
    mso,
    encoded: mdocB64Url.trim(),
  };
}

/**
 * Selectively filters an ISO/IEC 18013-5 `mso_mdoc` credential to keep ONLY the requested
 * `{ [namespace]: elementIdentifier[] }` claims without mutating `IssuerSignedItemBytes`
 * or invalidating the issuer's `MobileSecurityObject` `valueDigests`!
 *
 * @param {string | ReturnType<typeof parseMDOC>} mdocInput
 * @param {Record<string, string[]>} namespaceClaimsMap
 */
export function selectMDOCDisclosures(mdocInput, namespaceClaimsMap = {}) {
  const parsed = typeof mdocInput === 'string' ? parseMDOC(mdocInput) : mdocInput;
  if (!parsed || typeof parsed !== 'object' || !parsed.docType || !Array.isArray(parsed.issuerAuth)) {
    throw new Error('selectMDOCDisclosures requires a valid mdoc base64url string or parsed document');
  }
  if (!namespaceClaimsMap || typeof namespaceClaimsMap !== 'object') {
    throw new Error('namespaceClaimsMap must be an object mapping namespace -> elementIdentifiers[]');
  }

  const filteredNameSpaces = {};
  const filteredClaims = {};

  for (const [nsName, requestedIds] of Object.entries(namespaceClaimsMap)) {
    const srcItems = parsed.nameSpaces?.[nsName];
    if (!Array.isArray(srcItems) || !Array.isArray(requestedIds) || requestedIds.length === 0) {
      continue;
    }
    const allowed = new Set(requestedIds.map(String));
    const keptItems = [];
    const nsClaims = {};
    for (const item of srcItems) {
      if (allowed.has(item.elementIdentifier)) {
        keptItems.push({
          digestID: item.digestID,
          random: item.random.slice(),
          elementIdentifier: item.elementIdentifier,
          elementValue: item.elementValue,
          rawItemBytes: item.rawItemBytes.slice(),
        });
        Object.defineProperty(nsClaims, item.elementIdentifier, {
          value: item.elementValue,
          enumerable: true,
          configurable: true,
          writable: true,
        });
      }
    }
    if (keptItems.length > 0) {
      Object.defineProperty(filteredNameSpaces, nsName, {
        value: keptItems,
        enumerable: true,
        configurable: true,
        writable: true,
      });
      Object.defineProperty(filteredClaims, nsName, {
        value: nsClaims,
        enumerable: true,
        configurable: true,
        writable: true,
      });
    }
  }

  const encoded = encodeMDOCDocumentToBase64URL(parsed.docType, filteredNameSpaces, parsed.issuerAuth);
  return {
    format: CREDENTIAL_FORMAT_MSO_MDOC,
    docType: parsed.docType,
    doctype: parsed.docType,
    nameSpaces: filteredNameSpaces,
    claimsByNamespace: filteredClaims,
    claims: filteredClaims,
    issuerAuth: parsed.issuerAuth,
    mso: parsed.mso,
    encoded,
  };
}

/**
 * Computes the canonical OpenID4VP 1.0 / ISO/IEC 18013-5 `SessionTranscript` CBOR structure:
 *
 *   OpenID4VPHandoverInfoBytes = cbor([clientId, nonce, jwkThumbprintBytesOrNull, responseUri])
 *   OpenID4VPHandover          = ["OpenID4VPHandover", sha256(OpenID4VPHandoverInfoBytes)]
 *   SessionTranscript          = [null, null, OpenID4VPHandover]
 *
 * Byte-for-byte identical to Go `auth.ComputeMDOCSessionTranscript`.
 *
 * @param {object} options
 * @param {string} options.clientId
 * @param {string} options.responseUri
 * @param {string} options.nonce
 * @param {Uint8Array | string | null} [options.jwkThumbprint]
 * @param {JsonWebKey} [options.serverEncryptionJwk]
 * @param {Crypto} [options.crypto]
 */
export async function computeMDOCSessionTranscript(options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const clientId = String(options.clientId || '').trim();
  const responseUri = String(options.responseUri || '').trim();
  const nonce = String(options.nonce || '').trim();
  if (!clientId || !responseUri || !nonce) {
    throw new Error('SessionTranscript requires non-empty clientId, responseUri, and nonce');
  }

  let jwkThumbBytes = null;
  if (options.jwkThumbprint instanceof Uint8Array && options.jwkThumbprint.byteLength > 0) {
    jwkThumbBytes = options.jwkThumbprint;
  } else if (typeof options.jwkThumbprint === 'string' && options.jwkThumbprint.trim() !== '') {
    jwkThumbBytes = base64URLToBytes(options.jwkThumbprint.trim());
  } else if (options.serverEncryptionJwk && typeof options.serverEncryptionJwk === 'object') {
    const jwk = options.serverEncryptionJwk;
    let b64Thumb;
    if (jwk.kty === 'OKP' && jwk.crv === 'X25519') {
      const canonical = JSON.stringify({ crv: 'X25519', kty: 'OKP', x: String(jwk.x) });
      const dig = await cryptoObj.subtle.digest('SHA-256', utf8Encoder.encode(canonical));
      b64Thumb = bytesToBase64URL(new Uint8Array(dig));
    } else {
      b64Thumb = await computeJWKThumbprintSHA256(jwk, cryptoObj);
    }
    jwkThumbBytes = base64URLToBytes(b64Thumb);
  }

  const handoverInfoBytes = encodeCBOR([clientId, nonce, jwkThumbBytes, responseUri]);
  const handoverHash = new Uint8Array(await cryptoObj.subtle.digest('SHA-256', handoverInfoBytes));
  const sessionTranscript = [
    null,
    null,
    [MDOC_HANDOVER_TYPE_OPENID4VP, handoverHash],
  ];
  return {
    sessionTranscript,
    encoded: encodeCBOR(sessionTranscript),
  };
}

async function resolveCOSESigningKeyAndAlg(privateKeyInput, publicJwkHint, algHint, cryptoObj) {
  let algName = String(algHint || '').trim();
  if (!algName) {
    if (privateKeyInput && typeof CryptoKey !== 'undefined' && privateKeyInput instanceof CryptoKey) {
      if (privateKeyInput.algorithm?.name === 'Ed25519') {
        algName = 'EdDSA';
      } else {
        algName = 'ES256';
      }
    } else if (privateKeyInput && typeof privateKeyInput === 'object') {
      algName = privateKeyInput.crv === 'Ed25519' ? 'EdDSA' : 'ES256';
    } else if (publicJwkHint && typeof publicJwkHint === 'object') {
      algName = publicJwkHint.crv === 'Ed25519' ? 'EdDSA' : 'ES256';
    } else {
      algName = 'ES256';
    }
  }

  if (algName !== 'ES256' && algName !== 'EdDSA' && algName !== '-7' && algName !== '-8') {
    throw new Error(`Unsupported mdoc COSE algorithm "${algName}" (expected ES256 or EdDSA)`);
  }
  const isEdDSA = algName === 'EdDSA' || algName === '-8';
  const coseAlg = isEdDSA ? COSE_ALG_EDDSA : COSE_ALG_ES256;

  let cryptoKey = privateKeyInput;
  if (!(typeof CryptoKey !== 'undefined' && privateKeyInput instanceof CryptoKey)) {
    if (!privateKeyInput || typeof privateKeyInput !== 'object') {
      throw new Error('Private key must be a WebCrypto CryptoKey or JWK');
    }
    if (isEdDSA) {
      cryptoKey = await cryptoObj.subtle.importKey('jwk', privateKeyInput, { name: 'Ed25519' }, false, ['sign']);
    } else {
      cryptoKey = await cryptoObj.subtle.importKey(
        'jwk',
        privateKeyInput,
        { name: 'ECDSA', namedCurve: 'P-256' },
        false,
        ['sign'],
      );
    }
  }

  return { cryptoKey, coseAlg, isEdDSA };
}

async function signCOSESign1Array(coseAlg, isEdDSA, cryptoKey, keyId, payloadBytes, detached, cryptoObj) {
  const protectedBytes = encodeCBOR(new Map([[1, coseAlg]]));
  const unprotectedMap = new Map();
  if (keyId && String(keyId).trim()) {
    unprotectedMap.set(4, utf8Encoder.encode(String(keyId).trim()));
  }
  const sigStructure = encodeCBOR([
    'Signature1',
    protectedBytes,
    new Uint8Array(0),
    payloadBytes,
  ]);
  const signParams = isEdDSA ? { name: 'Ed25519' } : { name: 'ECDSA', hash: 'SHA-256' };
  const sigBytes = new Uint8Array(await cryptoObj.subtle.sign(signParams, cryptoKey, sigStructure));
  if (sigBytes.byteLength !== 64) {
    throw new Error(`Unexpected COSE_Sign1 signature length (${sigBytes.byteLength})`);
  }
  return [
    protectedBytes,
    unprotectedMap,
    detached ? null : payloadBytes,
    sigBytes,
  ];
}

function jwkToCOSEDeviceKeyMap(publicJwk) {
  if (!publicJwk || typeof publicJwk !== 'object') {
    throw new Error('devicePublicJwk is required');
  }
  if (publicJwk.kty === 'EC' && publicJwk.crv === 'P-256') {
    const x = base64URLToBytes(publicJwk.x);
    const y = base64URLToBytes(publicJwk.y);
    if (x.byteLength !== 32 || y.byteLength !== 32) {
      throw new Error('P-256 COSE_Key requires 32-byte x and y coordinates');
    }
    return new Map([
      [1, 2],
      [3, COSE_ALG_ES256],
      [-1, 1],
      [-2, x],
      [-3, y],
    ]);
  }
  if (publicJwk.kty === 'OKP' && publicJwk.crv === 'Ed25519') {
    const x = base64URLToBytes(publicJwk.x);
    if (x.byteLength !== 32) {
      throw new Error('Ed25519 COSE_Key requires 32-byte x coordinate');
    }
    return new Map([
      [1, 1],
      [3, COSE_ALG_EDDSA],
      [-1, 6],
      [-2, x],
    ]);
  }
  throw new Error(`Unsupported devicePublicJwk kty/crv (${publicJwk.kty}/${publicJwk.crv || ''})`);
}

/**
 * Issues an ISO/IEC 18013-5 `mso_mdoc` `Document` in pure WebCrypto + RFC 8949 CBOR
 * (for wallet fixtures, browser tests, and cross-runtime Go `VerifyMDOCPresentation` verification).
 *
 * @param {object} options
 * @param {string} [options.docType='org.iso.18013.5.1.mDL']
 * @param {Record<string, Record<string, any>>} options.nameSpaces
 * @param {CryptoKey | JsonWebKey} options.issuerPrivateKey
 * @param {'ES256'|'EdDSA'} [options.alg]
 * @param {string} [options.keyId]
 * @param {JsonWebKey} options.devicePublicJwk
 * @param {string | Date} [options.signedAt]
 * @param {string | Date} [options.validFrom]
 * @param {string | Date} [options.validUntil]
 * @param {{ idx: number, uri: string }} [options.status]
 * @param {Crypto} [options.crypto]
 */
export async function issueMDOC(options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const docType = String(options.docType || MDOC_DOCTYPE_MDL).trim();
  if (!docType || !options.nameSpaces || typeof options.nameSpaces !== 'object') {
    throw new Error('issueMDOC requires docType and non-empty nameSpaces');
  }
  const { cryptoKey, coseAlg, isEdDSA } = await resolveCOSESigningKeyAndAlg(
    options.issuerPrivateKey,
    null,
    options.alg,
    cryptoObj,
  );
  const deviceKeyMap = jwkToCOSEDeviceKeyMap(options.devicePublicJwk);

  const now = options.signedAt ? new Date(options.signedAt) : new Date();
  const validFrom = options.validFrom ? new Date(options.validFrom) : now;
  const validUntil = options.validUntil ? new Date(options.validUntil) : new Date(validFrom.getTime() + 365 * 86400 * 1000);
  const fmtISO = (d) => d.toISOString().replace(/\.\d{3}Z$/, 'Z');

  const nsNames = Object.keys(options.nameSpaces).sort();
  if (nsNames.length === 0) {
    throw new Error('issueMDOC requires at least one namespace');
  }

  const encodedNameSpaces = {};
  const valueDigests = {};
  let nextDigestId = 0;

  for (const ns of nsNames) {
    const elems = options.nameSpaces[ns];
    const elemKeys = Object.keys(elems || {}).sort();
    if (elemKeys.length === 0) {
      throw new Error(`issueMDOC namespace "${ns}" must contain at least one element`);
    }
    const nsItemsCBOR = [];
    const nsDigestsMap = new Map();
    for (const elemID of elemKeys) {
      const salt = new Uint8Array(16);
      cryptoObj.getRandomValues(salt);
      const id = nextDigestId++;
      const itemBytes = encodeCBOR({
        digestID: id,
        random: salt,
        elementIdentifier: elemID,
        elementValue: elems[elemID],
      });
      const tag24Item = new CBORTag(CBOR_TAG_ENCODED_CBOR_BYTES, itemBytes);
      const tag24Encoded = encodeCBOR(tag24Item);
      const digest = new Uint8Array(await cryptoObj.subtle.digest('SHA-256', tag24Encoded));
      nsItemsCBOR.push(tag24Item);
      nsDigestsMap.set(id, digest);
    }
    encodedNameSpaces[ns] = nsItemsCBOR;
    valueDigests[ns] = nsDigestsMap;
  }

  const msoMap = {
    version: '1.0',
    digestAlgorithm: 'SHA-256',
    valueDigests,
    deviceKeyInfo: {
      deviceKey: deviceKeyMap,
    },
    docType,
    validityInfo: {
      signed: new CBORTag(CBOR_TAG_DATETIME_STRING, fmtISO(now)),
      validFrom: new CBORTag(CBOR_TAG_DATETIME_STRING, fmtISO(validFrom)),
      validUntil: new CBORTag(CBOR_TAG_DATETIME_STRING, fmtISO(validUntil)),
    },
  };
  if (options.status && Number.isInteger(options.status.idx) && options.status.idx >= 0 && options.status.uri) {
    msoMap.status = {
      status_list: {
        idx: options.status.idx,
        uri: String(options.status.uri).trim(),
      },
    };
  }

  const msoBytes = encodeCBOR(msoMap);
  const msoTag24Bytes = encodeCBOR(new CBORTag(CBOR_TAG_ENCODED_CBOR_BYTES, msoBytes));
  const issuerAuth = await signCOSESign1Array(coseAlg, isEdDSA, cryptoKey, options.keyId, msoTag24Bytes, false, cryptoObj);

  const docCBOR = encodeCBOR({
    docType,
    issuerSigned: {
      nameSpaces: encodedNameSpaces,
      issuerAuth,
    },
  });
  return bytesToBase64URL(docCBOR);
}

/**
 * Creates an ISO/IEC 18013-5 `DeviceResponse` base64url CBOR `vp_token` presentation
 * with optional selective disclosure and holder `COSE_Sign1` `deviceSignature` over
 * `Tag24(["DeviceAuthentication", SessionTranscript, docType, Tag24(deviceNameSpaces)])`.
 *
 * 100% wire-compatible with Go `auth.VerifyMDOCPresentation` and `POST /oauth/vp/response`.
 *
 * @param {object} options
 * @param {string | ReturnType<typeof parseMDOC>} options.mdoc
 * @param {Record<string, string[]>} [options.selectedClaims]
 * @param {CryptoKey | JsonWebKey} options.devicePrivateKey
 * @param {JsonWebKey} [options.devicePublicJwk]
 * @param {string} [options.deviceKeyId]
 * @param {'ES256'|'EdDSA'} [options.alg]
 * @param {string} options.clientId
 * @param {string} options.responseUri
 * @param {string} options.nonce
 * @param {Uint8Array | string | null} [options.jwkThumbprint]
 * @param {JsonWebKey} [options.serverEncryptionJwk]
 * @param {Record<string, any>} [options.deviceNameSpaces]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<string>}
 */
export async function createMDOCDevicePresentation(options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  if (!options.mdoc) {
    throw new Error('createMDOCDevicePresentation requires mdoc');
  }
  if (!options.devicePrivateKey) {
    throw new Error('createMDOCDevicePresentation requires devicePrivateKey');
  }

  let doc = typeof options.mdoc === 'string' ? parseMDOC(options.mdoc) : options.mdoc;
  if (options.selectedClaims && typeof options.selectedClaims === 'object') {
    doc = selectMDOCDisclosures(doc, options.selectedClaims);
  }

  const { sessionTranscript } = await computeMDOCSessionTranscript({
    clientId: options.clientId,
    responseUri: options.responseUri,
    nonce: options.nonce,
    jwkThumbprint: options.jwkThumbprint,
    serverEncryptionJwk: options.serverEncryptionJwk,
    crypto: cryptoObj,
  });

  const { cryptoKey, coseAlg, isEdDSA } = await resolveCOSESigningKeyAndAlg(
    options.devicePrivateKey,
    options.devicePublicJwk,
    options.alg,
    cryptoObj,
  );

  const devNSBytes = encodeCBOR(options.deviceNameSpaces || {});
  const deviceAuthInnerBytes = encodeCBOR([
    'DeviceAuthentication',
    sessionTranscript,
    doc.docType,
    new CBORTag(CBOR_TAG_ENCODED_CBOR_BYTES, devNSBytes),
  ]);
  const deviceAuthTag24Bytes = encodeCBOR(
    new CBORTag(CBOR_TAG_ENCODED_CBOR_BYTES, deviceAuthInnerBytes),
  );

  const deviceSignature = await signCOSESign1Array(
    coseAlg,
    isEdDSA,
    cryptoKey,
    options.deviceKeyId,
    deviceAuthTag24Bytes,
    true,
    cryptoObj,
  );

  const nsCBOR = {};
  for (const [nsName, items] of Object.entries(doc.nameSpaces || {})) {
    Object.defineProperty(nsCBOR, nsName, {
      value: items.map((item) => new CBORTag(CBOR_TAG_ENCODED_CBOR_BYTES, item.rawItemBytes)),
      enumerable: true,
      configurable: true,
      writable: true,
    });
  }

  const deviceResponse = {
    version: '1.0',
    documents: [
      {
        docType: doc.docType,
        issuerSigned: {
          nameSpaces: nsCBOR,
          issuerAuth: doc.issuerAuth,
        },
        deviceSigned: {
          nameSpaces: new CBORTag(CBOR_TAG_ENCODED_CBOR_BYTES, devNSBytes),
          deviceAuth: {
            deviceSignature,
          },
        },
      },
    ],
    status: 0,
  };

  return bytesToBase64URL(encodeCBOR(deviceResponse));
}

// ============================================================================
// 3. IETF OAuth Status List (`statuslist+jwt`, `draft-ietf-oauth-status-list`)
// ============================================================================

async function decompressZlibBounded(compressedBytes, maxDecompressedBytes) {
  if (typeof DecompressionStream !== 'function') {
    throw new Error('DecompressionStream("deflate") is required to decode compressed status lists');
  }
  const ds = new DecompressionStream('deflate');
  const writer = ds.writable.getWriter();
  const reader = ds.readable.getReader();

  const writePromise = writer.write(compressedBytes).then(() => writer.close());
  writePromise.catch(() => {});

  const chunks = [];
  let total = 0;
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      if (value && value.byteLength > 0) {
        total += value.byteLength;
        if (total > maxDecompressedBytes) {
          await reader.cancel('Status list decompressed output exceeds safety limit').catch(() => {});
          throw new Error(`Status list decompressed payload exceeds ${maxDecompressedBytes} byte limit`);
        }
        chunks.push(value);
      }
    }
  } finally {
    reader.releaseLock();
  }
  await writePromise;
  return concatBytes(...chunks);
}

/**
 * Decodes (and optionally verifies) an IETF OAuth Status List Token (`typ: "statuslist+jwt"`),
 * decompressing its RFC 1950 zlib-compressed `status_list.lst` bitstring via
 * `DecompressionStream('deflate')` with a strict 1 MiB zip-bomb ceiling.
 *
 * @param {string} jwtString
 * @param {object} [options]
 * @param {CryptoKey | JsonWebKey} [options.issuerPublicKey]
 * @param {number} [options.maxDecompressedBytes=1048576]
 * @param {Crypto} [options.crypto]
 */
export async function decodeStatusListJWT(jwtString, options = {}) {
  const trimmed = String(jwtString || '').trim();
  if (!trimmed || trimmed.length > MAX_STATUS_LIST_JWT_BYTES || /\s/.test(trimmed)) {
    throw new Error('Invalid or oversized statuslist+jwt token');
  }
  const parts = trimmed.split('.');
  if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
    throw new Error('statuslist+jwt must contain 3 compact JWS segments');
  }

  const header = JSON.parse(utf8Decoder.decode(base64URLToBytes(parts[0])));
  if (header.typ !== STATUS_LIST_JWT_TYP) {
    throw new Error(`Unexpected status list JWT typ "${header.typ}" (expected "${STATUS_LIST_JWT_TYP}")`);
  }

  if (options.issuerPublicKey) {
    const cryptoObj = resolveCrypto(options.crypto);
    const sigBytes = base64URLToBytes(parts[2]);
    const signingInput = utf8Encoder.encode(`${parts[0]}.${parts[1]}`);
    let pubKey = options.issuerPublicKey;
    if (!(typeof CryptoKey !== 'undefined' && pubKey instanceof CryptoKey)) {
      if (header.alg === 'EdDSA') {
        pubKey = await cryptoObj.subtle.importKey('jwk', pubKey, { name: 'Ed25519' }, false, ['verify']);
      } else if (header.alg === 'ES256') {
        pubKey = await cryptoObj.subtle.importKey('jwk', pubKey, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);
      } else if (header.alg === 'RS256') {
        pubKey = await cryptoObj.subtle.importKey('jwk', pubKey, { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' }, false, ['verify']);
      } else {
        throw new Error(`Unsupported statuslist+jwt alg "${header.alg}"`);
      }
    }
    const verifyParams = header.alg === 'EdDSA'
      ? { name: 'Ed25519' }
      : header.alg === 'RS256'
        ? { name: 'RSASSA-PKCS1-v1_5' }
        : { name: 'ECDSA', hash: 'SHA-256' };
    const ok = await cryptoObj.subtle.verify(verifyParams, pubKey, sigBytes, signingInput);
    if (!ok) {
      throw new Error('statuslist+jwt signature verification failed');
    }
  }

  const payload = JSON.parse(utf8Decoder.decode(base64URLToBytes(parts[1])));
  if (!payload || typeof payload.sub !== 'string' || !payload.sub.trim()) {
    throw new Error('statuslist+jwt payload missing non-empty sub claim');
  }
  const slClaim = payload.status_list;
  if (!slClaim || typeof slClaim !== 'object') {
    throw new Error('statuslist+jwt payload missing status_list object');
  }
  const bits = slClaim.bits;
  if (bits !== 1 && bits !== 2) {
    throw new Error(`Unsupported status_list bits (${bits}); expected 1 or 2`);
  }
  if (typeof slClaim.lst !== 'string' || !slClaim.lst.trim()) {
    throw new Error('statuslist+jwt status_list.lst must be a non-empty base64url string');
  }

  const compressed = base64URLToBytes(slClaim.lst.trim());
  if (compressed.byteLength === 0 || compressed.byteLength > MAX_STATUS_LIST_COMPRESSED_BYTES) {
    throw new Error('status_list.lst compressed size out of bounds');
  }

  const maxDecompressedBytes = Number.isInteger(options.maxDecompressedBytes) && options.maxDecompressedBytes > 0
    ? options.maxDecompressedBytes
    : DEFAULT_MAX_STATUS_LIST_DECOMPRESSED_BYTES;
  const rawBytes = await decompressZlibBounded(compressed, maxDecompressedBytes);
  if (rawBytes.byteLength === 0) {
    throw new Error('Decompressed status_list bitstring is empty');
  }

  const entriesPerByte = bits === 1 ? 8 : 4;
  return {
    header,
    payload,
    bits,
    rawBytes,
    size: rawBytes.byteLength * entriesPerByte,
    subject: payload.sub,
    issuer: payload.iss,
    issuedAt: payload.iat,
    expiresAt: payload.exp,
    ttl: payload.ttl,
  };
}

/**
 * Reads the credential status code (`0 = VALID`, `1 = INVALID`, `2 = SUSPENDED`)
 * at `index` from a decoded `StatusList` (LSB-first bit ordering per `draft-ietf-oauth-status-list` §4.1).
 *
 * @param {{ bits: number, rawBytes: Uint8Array }} statusList
 * @param {number} index
 * @returns {0 | 1 | 2 | 3}
 */
export function getStatusAtIndex(statusList, index) {
  if (!statusList || !(statusList.rawBytes instanceof Uint8Array)) {
    throw new TypeError('getStatusAtIndex requires a decoded statusList object');
  }
  const { bits, rawBytes } = statusList;
  if (bits !== 1 && bits !== 2) {
    throw new RangeError(`Unsupported statusList bits (${bits})`);
  }
  if (!Number.isInteger(index) || index < 0) {
    throw new RangeError(`Status list index (${index}) must be a non-negative integer`);
  }
  if (bits === 1) {
    const byteIdx = index >> 3;
    if (byteIdx >= rawBytes.byteLength) {
      throw new RangeError(`Status list index ${index} out of bounds`);
    }
    return (rawBytes[byteIdx] >> (index & 7)) & 0x01;
  }
  const byteIdx = index >> 2;
  if (byteIdx >= rawBytes.byteLength) {
    throw new RangeError(`Status list index ${index} out of bounds`);
  }
  const shift = (index & 3) * 2;
  return (rawBytes[byteIdx] >> shift) & 0x03;
}

// ============================================================================
// 4. RFC 9470 OAuth 2.0 Step-Up Authentication Challenge Client
// ============================================================================

function parseWWWAuthParams(paramStr) {
  const out = {};
  let i = 0;
  const n = paramStr.length;
  while (i < n) {
    while (i < n && (paramStr[i] === ' ' || paramStr[i] === '\t' || paramStr[i] === ',')) i++;
    if (i >= n) break;
    const keyStart = i;
    while (i < n && paramStr[i] !== '=' && paramStr[i] !== ',' && paramStr[i] !== ' ' && paramStr[i] !== '\t') i++;
    const key = paramStr.slice(keyStart, i).trim().toLowerCase();
    while (i < n && (paramStr[i] === ' ' || paramStr[i] === '\t')) i++;
    if (i >= n || paramStr[i] !== '=') {
      while (i < n && paramStr[i] !== ',') i++;
      continue;
    }
    i++; // consume '='
    while (i < n && (paramStr[i] === ' ' || paramStr[i] === '\t')) i++;
    if (i >= n) break;

    let val = '';
    if (paramStr[i] === '"') {
      i++;
      while (i < n) {
        if (paramStr[i] === '\\' && i + 1 < n) {
          i++;
          val += paramStr[i++];
          continue;
        }
        if (paramStr[i] === '"') {
          i++;
          break;
        }
        val += paramStr[i++];
      }
    } else {
      const valStart = i;
      while (i < n && paramStr[i] !== ',' && paramStr[i] !== ' ' && paramStr[i] !== '\t') i++;
      val = paramStr.slice(valStart, i);
    }
    if (key) {
      out[key] = val;
    }
    while (i < n && paramStr[i] !== ',') i++;
  }
  return out;
}

/**
 * Parses an HTTP `WWW-Authenticate` header value and returns the structured RFC 9470
 * step-up challenge when `error="insufficient_user_authentication"` (or `null` otherwise).
 *
 * @param {string | null | undefined} headerValue
 */
export function parseStepUpWWWAuthenticate(headerValue) {
  const trimmed = String(headerValue || '').trim();
  if (!trimmed) return null;
  const spaceIdx = trimmed.indexOf(' ');
  if (spaceIdx <= 0) return null;

  const scheme = trimmed.slice(0, spaceIdx).trim();
  if (!/^(Bearer|DPoP)$/i.test(scheme)) return null;

  const params = parseWWWAuthParams(trimmed.slice(spaceIdx + 1).trim());
  if (params.error !== STEP_UP_ERROR_CODE) {
    return null;
  }

  let maxAge;
  if (params.max_age !== undefined && String(params.max_age).trim() !== '') {
    const rawMaxAge = String(params.max_age).trim();
    if (!/^\d+$/.test(rawMaxAge)) {
      return null;
    }
    maxAge = Number.parseInt(rawMaxAge, 10);
    if (!Number.isSafeInteger(maxAge) || maxAge < 0) {
      return null;
    }
  }

  const acrValues = params.acr_values
    ? String(params.acr_values).trim().split(/\s+/).filter(Boolean)
    : [];

  return {
    scheme,
    realm: params.realm || undefined,
    error: STEP_UP_ERROR_CODE,
    errorDescription: params.error_description || undefined,
    acrValues,
    maxAge,
    scope: params.scope || undefined,
  };
}

/**
 * Executes `fetch(url, init)` with an access token from `getToken()`, automatically
 * intercepting RFC 9470 `401 Unauthorized` + `WWW-Authenticate: ... error="insufficient_user_authentication"`,
 * invoking `onStepUpChallenge(challenge, response)` to elevate authentication (e.g. via `/oauth/par` + `/oauth/authorize`),
 * and retrying the request transparently **at most once** with the fresh elevated token!
 *
 * @param {string | URL} url
 * @param {RequestInit} [init]
 * @param {object} options
 * @param {() => string | Promise<string>} [options.getToken]
 * @param {(challenge: NonNullable<ReturnType<typeof parseStepUpWWWAuthenticate>>, response: Response) => Promise<string | { accessToken: string, tokenType?: string } | null | undefined>} options.onStepUpChallenge
 * @param {typeof fetch} [options.fetchImpl]
 * @param {string} [options.tokenScheme='Bearer']
 * @returns {Promise<Response>}
 */
export async function fetchWithStepUpAuth(url, init = {}, options = {}) {
  const fetchFn = options.fetchImpl || globalThis.fetch;
  if (typeof fetchFn !== 'function') {
    throw new Error('fetch implementation is required');
  }
  if (typeof options.onStepUpChallenge !== 'function') {
    throw new Error('fetchWithStepUpAuth requires an onStepUpChallenge(challenge) callback');
  }

  const defaultScheme = String(options.tokenScheme || 'Bearer').trim() || 'Bearer';
  const initialToken = typeof options.getToken === 'function'
    ? await options.getToken()
    : '';

  const buildRequestInit = (token, schemeOverride) => {
    const headers = new Headers(init?.headers || {});
    if (token && String(token).trim() !== '') {
      const scheme = schemeOverride || defaultScheme;
      headers.set('Authorization', `${scheme} ${String(token).trim()}`);
    }
    return {
      ...init,
      headers,
    };
  };

  const firstResponse = await fetchFn(url, buildRequestInit(initialToken));
  if (firstResponse.status !== 401) {
    return firstResponse;
  }

  const wwwAuth = firstResponse.headers?.get?.('WWW-Authenticate')
    || firstResponse.headers?.get?.('www-authenticate')
    || '';
  const challenge = parseStepUpWWWAuthenticate(wwwAuth);
  if (!challenge) {
    return firstResponse;
  }

  const elevationResult = await options.onStepUpChallenge(challenge, firstResponse);
  let elevatedToken = '';
  let elevatedScheme = defaultScheme;

  if (typeof elevationResult === 'string') {
    elevatedToken = elevationResult.trim();
  } else if (elevationResult && typeof elevationResult === 'object' && typeof elevationResult.accessToken === 'string') {
    elevatedToken = elevationResult.accessToken.trim();
    if (elevationResult.tokenType) {
      elevatedScheme = String(elevationResult.tokenType).trim();
    }
  } else if (elevationResult !== null && elevationResult !== false && typeof options.getToken === 'function') {
    const refreshed = await options.getToken();
    if (typeof refreshed === 'string' && refreshed.trim() !== '' && refreshed.trim() !== String(initialToken || '').trim()) {
      elevatedToken = refreshed.trim();
    }
  }

  if (!elevatedToken) {
    return firstResponse;
  }

  return fetchFn(url, buildRequestInit(elevatedToken, elevatedScheme));
}
