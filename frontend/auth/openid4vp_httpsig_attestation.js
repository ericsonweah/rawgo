'use strict';

/**
 * Zero-dependency OpenID4VP 1.0 & DCQL Wallet/Verifier helpers, RFC 9421 HTTP Message Signatures
 * + RFC 9530 Content-Digest, and FIDO2 / WebAuthn CBOR Attestation Inspector
 * (@rawgo/frontend/auth v1.7.0).
 *
 * Pure vanilla ES2022 + WebCrypto (`globalThis.crypto.subtle`) — 0 npm dependencies.
 */

import {
  bytesToBase64URL,
  base64URLToBytes,
} from './passkeys.js';
import { computeJWKThumbprintSHA256 } from './dpop.js';
import {
  JWE_ALG_RSA_OAEP_256,
  JWE_ALG_ECDH_ES,
  JWE_ALG_ECDH_ES_A256KW,
  JWE_ENC_A256GCM,
  SDJWT_TYP,
  SDJWT_VC_TYP,
  concatKDFSHA256,
  parseSDJWT,
  createSDJWTPresentation,
} from './jwe_sdjwt_passkey.js';
import {
  CREDENTIAL_FORMAT_MSO_MDOC,
  createMDOCDevicePresentation,
} from './mdoc_statuslist_stepup.js';

export const OPENID4VP_RESPONSE_TYPE = 'vp_token';
export const OPENID4VP_MODE_DIRECT_POST = 'direct_post';
export const OPENID4VP_MODE_DIRECT_POST_JWT = 'direct_post.jwt';
export const OPENID4VP_RESP_JWE_TYP = 'oauth-authz-resp+jwt';

export const HTTP_SIG_ALG_ED25519 = 'ed25519';
export const HTTP_SIG_ALG_ECDSA_P256_SHA256 = 'ecdsa-p256-sha256';
export const HTTP_SIG_ALG_RSA_PSS_SHA512 = 'rsa-pss-sha512';
export const HTTP_SIG_ALG_RSA_V1_5_SHA256 = 'rsa-v1_5-sha256';
export const HTTP_SIG_ALG_HMAC_SHA256 = 'hmac-sha256';

const MAX_COMPACT_JWE_BYTES = 64 * 1024;
const MAX_CBOR_ATT_BYTES = 256 * 1024;
const FORBIDDEN_PRIVATE_JWK_KEYS = Object.freeze(['d', 'p', 'q', 'dp', 'dq', 'qi', 'oth', 'k']);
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

function resolveCrypto(cryptoOverride) {
  const c = cryptoOverride || globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (globalThis.crypto.subtle + getRandomValues) is required');
  }
  return c;
}

function encodeUTF8(str) {
  return new TextEncoder().encode(String(str));
}

function decodeUTF8(bytes) {
  return new TextDecoder('utf-8', { fatal: true }).decode(bytes);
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

function bytesToStdBase64(bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : toUint8Array(bytes);
  if (typeof Buffer !== 'undefined') {
    return Buffer.from(u8.buffer, u8.byteOffset, u8.byteLength).toString('base64');
  }
  let binary = '';
  for (let i = 0; i < u8.byteLength; i++) {
    binary += String.fromCharCode(u8[i]);
  }
  return globalThis.btoa(binary);
}

function stdBase64ToBytes(b64) {
  const str = String(b64 || '');
  if (!str || /\s/.test(str) || /[^A-Za-z0-9+/=]/.test(str) || str.length % 4 !== 0) {
    throw new Error('Invalid standard base64 byte sequence');
  }
  if (typeof Buffer !== 'undefined') {
    return new Uint8Array(Buffer.from(str, 'base64'));
  }
  const bin = globalThis.atob(str);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

function assertPublicJWKOnly(jwk) {
  if (!jwk || typeof jwk !== 'object') {
    throw new Error('Invalid public JWK');
  }
  for (const field of FORBIDDEN_PRIVATE_JWK_KEYS) {
    if (field in jwk) {
      throw new Error(`Public JWK must not contain private/symmetric parameter "${field}"`);
    }
  }
}

function sanitizePublicJWK(jwk) {
  assertPublicJWKOnly(jwk);
  if (jwk.kty === 'EC' && jwk.crv === 'P-256' && typeof jwk.x === 'string' && typeof jwk.y === 'string') {
    return { kty: 'EC', crv: 'P-256', x: jwk.x, y: jwk.y };
  }
  if (jwk.kty === 'RSA' && typeof jwk.n === 'string' && typeof jwk.e === 'string') {
    return { kty: 'RSA', n: jwk.n, e: jwk.e };
  }
  if (jwk.kty === 'OKP' && (jwk.crv === 'Ed25519' || jwk.crv === 'X25519') && typeof jwk.x === 'string') {
    return { kty: 'OKP', crv: jwk.crv, x: jwk.x };
  }
  throw new Error(`Unsupported JWK kty/crv (${jwk.kty}/${jwk.crv || ''})`);
}

async function computeAnyJWKThumbprint(jwk, cryptoObj) {
  if (jwk && jwk.kty === 'OKP' && jwk.crv === 'X25519') {
    assertPublicJWKOnly(jwk);
    const canonical = JSON.stringify({ crv: 'X25519', kty: 'OKP', x: String(jwk.x) });
    const dig = await cryptoObj.subtle.digest('SHA-256', encodeUTF8(canonical));
    return bytesToBase64URL(new Uint8Array(dig));
  }
  return computeJWKThumbprintSHA256(jwk, cryptoObj);
}

// ============================================================================
// 1. OpenID4VP 1.0 & Digital Credentials Query Language (DCQL)
// ============================================================================

function canonicalJSONValue(v) {
  if (v === null || typeof v !== 'object') return v;
  if (Array.isArray(v)) return v.map(canonicalJSONValue);
  const sorted = {};
  for (const k of Object.keys(v).sort()) {
    sorted[k] = canonicalJSONValue(v[k]);
  }
  return sorted;
}

function dcqlValuesEqual(a, b) {
  return JSON.stringify(canonicalJSONValue(a)) === JSON.stringify(canonicalJSONValue(b));
}

function resolveDCQLClaimPath(claimsObj, pathSegments) {
  if (!Array.isArray(pathSegments) || pathSegments.length === 0) {
    return { found: false, value: undefined };
  }
  let cur = claimsObj;
  for (const seg of pathSegments) {
    if (cur === null || cur === undefined || typeof cur !== 'object') {
      return { found: false, value: undefined };
    }
    if (typeof seg === 'string') {
      if (!seg || Array.isArray(cur) || !Object.prototype.hasOwnProperty.call(cur, seg)) {
        return { found: false, value: undefined };
      }
      cur = cur[seg];
    } else if (typeof seg === 'number' && Number.isInteger(seg) && seg >= 0) {
      if (!Array.isArray(cur) || seg >= cur.length) {
        return { found: false, value: undefined };
      }
      cur = cur[seg];
    } else {
      return { found: false, value: undefined };
    }
  }
  return { found: true, value: cur };
}

function normalizeCandidateCredential(cred) {
  if (!cred || typeof cred !== 'object') {
    throw new Error('Invalid candidate credential entry');
  }
  const claims = { ...(cred.claims && typeof cred.claims === 'object' ? cred.claims : {}) };
  if (cred.payload && typeof cred.payload === 'object') {
    for (const [k, v] of Object.entries(cred.payload)) {
      if (k !== '_sd' && k !== '_sd_alg' && !(k in claims)) {
        claims[k] = v;
      }
    }
  }
  if (Array.isArray(cred.disclosures)) {
    for (const d of cred.disclosures) {
      if (d && !d.isArrayElement && typeof d.claimName === 'string' && !(d.claimName in claims)) {
        claims[d.claimName] = d.value;
      }
    }
  }
  const format = String(cred.format || cred.header?.typ || SDJWT_TYP).trim();
  const vct = String(cred.vct || claims.vct || '').trim();
  const doctype = String(cred.doctype || cred.docType || claims.doctype || '').trim();
  if (cred.claimsByNamespace && typeof cred.claimsByNamespace === 'object') {
    for (const [ns, nsMap] of Object.entries(cred.claimsByNamespace)) {
      if (!(ns in claims)) {
        claims[ns] = nsMap;
      }
    }
  }
  return {
    ...cred,
    format,
    vct,
    doctype,
    claims,
  };
}

function validateDCQLQueryStructure(dcqlQuery) {
  if (!dcqlQuery || typeof dcqlQuery !== 'object' || !Array.isArray(dcqlQuery.credentials) || dcqlQuery.credentials.length === 0) {
    throw new Error('Invalid DCQL query: credentials must be a non-empty array');
  }
  const seenIds = new Set();
  for (const cq of dcqlQuery.credentials) {
    const id = String(cq?.id || '').trim();
    const fmt = String(cq?.format || '').trim();
    if (!id || seenIds.has(id)) {
      throw new Error(`Invalid or duplicate DCQL credential query id "${id}"`);
    }
    if (fmt !== SDJWT_TYP && fmt !== SDJWT_VC_TYP && fmt !== CREDENTIAL_FORMAT_MSO_MDOC) {
      throw new Error(`Unsupported DCQL credential format "${fmt}"`);
    }
    if (fmt === CREDENTIAL_FORMAT_MSO_MDOC && cq.meta?.doctype_value !== undefined) {
      if (typeof cq.meta.doctype_value !== 'string' || !cq.meta.doctype_value.trim()) {
        throw new Error(`DCQL mso_mdoc query "${id}" has invalid meta.doctype_value`);
      }
    }
    seenIds.add(id);
    if (Array.isArray(cq.claims)) {
      for (const cl of cq.claims) {
        if (!Array.isArray(cl?.path) || cl.path.length === 0) {
          throw new Error(`DCQL claim query in "${id}" must have a non-empty path array`);
        }
        if (fmt === CREDENTIAL_FORMAT_MSO_MDOC) {
          if (cl.path.length !== 2 || typeof cl.path[0] !== 'string' || !cl.path[0].trim() || typeof cl.path[1] !== 'string' || !cl.path[1].trim()) {
            throw new Error(`DCQL mso_mdoc claim query in "${id}" must use a 2-segment [namespace, elementIdentifier] path`);
          }
        }
        for (const seg of cl.path) {
          const validStr = typeof seg === 'string' && seg.length > 0;
          const validIdx = typeof seg === 'number' && Number.isInteger(seg) && seg >= 0;
          if (!validStr && !validIdx) {
            throw new Error(`Invalid DCQL claim path segment in "${id}"`);
          }
        }
      }
    }
  }
  if (Array.isArray(dcqlQuery.credential_sets)) {
    for (const cs of dcqlQuery.credential_sets) {
      if (!Array.isArray(cs?.options) || cs.options.length === 0) {
        throw new Error('Invalid DCQL credential_set: options must be non-empty');
      }
      for (const opt of cs.options) {
        if (!Array.isArray(opt) || opt.length === 0) {
          throw new Error('Invalid DCQL credential_set option');
        }
        for (const refId of opt) {
          if (!seenIds.has(String(refId || '').trim())) {
            throw new Error(`DCQL credential_set references unknown credential id "${refId}"`);
          }
        }
      }
    }
  }
}

function matchSingleCredentialQuery(cq, normalizedCred) {
  if (normalizedCred.format !== cq.format) {
    return null;
  }
  if (cq.format === CREDENTIAL_FORMAT_MSO_MDOC) {
    const reqDoctype = cq.meta?.doctype_value ? String(cq.meta.doctype_value).trim() : '';
    if (reqDoctype && normalizedCred.doctype !== reqDoctype) {
      return null;
    }
  }
  const vctValues = cq.meta?.vct_values;
  if (Array.isArray(vctValues) && vctValues.length > 0) {
    if (!normalizedCred.vct || !vctValues.includes(normalizedCred.vct)) {
      return null;
    }
  }
  const extracted = {};
  if (Array.isArray(cq.claims)) {
    for (let idx = 0; idx < cq.claims.length; idx++) {
      const cl = cq.claims[idx];
      const resolved = resolveDCQLClaimPath(normalizedCred.claims, cl.path);
      if (!resolved.found) {
        return null;
      }
      if (Array.isArray(cl.values) && cl.values.length > 0) {
        const matchedVal = cl.values.some((allowed) => dcqlValuesEqual(resolved.value, allowed));
        if (!matchedVal) {
          return null;
        }
      }
      const outKey = cl.id ? String(cl.id) : cl.path.map(String).join('.');
      extracted[outKey] = resolved.value;
    }
  }
  return extracted;
}

/**
 * Evaluates an OpenID4VP 1.0 Digital Credentials Query Language (`DCQLQuery`) against
 * either a wallet credential array or a `{ [queryId]: credential }` map.
 *
 * @param {object} dcqlQuery
 * @param {Array<object> | Record<string, object>} credentials
 */
export function evaluateDCQLQuery(dcqlQuery, credentials) {
  validateDCQLQueryStructure(dcqlQuery);

  const isArrayInput = Array.isArray(credentials);
  const normalizedList = isArrayInput
    ? credentials.map(normalizeCandidateCredential)
    : [];
  const normalizedMap = !isArrayInput && credentials && typeof credentials === 'object'
    ? Object.fromEntries(
      Object.entries(credentials).map(([k, v]) => [k, normalizeCandidateCredential(v)]),
    )
    : {};

  const matchedByQueryId = {};
  const extractedClaims = {};

  for (const cq of dcqlQuery.credentials) {
    const qid = cq.id.trim();
    if (isArrayInput) {
      for (const cand of normalizedList) {
        const ext = matchSingleCredentialQuery(cq, cand);
        if (ext !== null) {
          matchedByQueryId[qid] = cand;
          extractedClaims[qid] = ext;
          break;
        }
      }
    } else if (normalizedMap[qid]) {
      const ext = matchSingleCredentialQuery(cq, normalizedMap[qid]);
      if (ext !== null) {
        matchedByQueryId[qid] = normalizedMap[qid];
        extractedClaims[qid] = ext;
      }
    }
  }

  let satisfied = true;
  const missingQueryIds = [];

  if (Array.isArray(dcqlQuery.credential_sets) && dcqlQuery.credential_sets.length > 0) {
    for (const cs of dcqlQuery.credential_sets) {
      const isRequired = cs.required !== false;
      const optionSatisfied = cs.options.some((opt) =>
        opt.every((refId) => Boolean(matchedByQueryId[String(refId).trim()])),
      );
      if (isRequired && !optionSatisfied) {
        satisfied = false;
        for (const refId of cs.options[0]) {
          const clean = String(refId).trim();
          if (!matchedByQueryId[clean] && !missingQueryIds.includes(clean)) {
            missingQueryIds.push(clean);
          }
        }
      }
    }
  } else {
    for (const cq of dcqlQuery.credentials) {
      const qid = cq.id.trim();
      if (!matchedByQueryId[qid]) {
        satisfied = false;
        missingQueryIds.push(qid);
      }
    }
  }

  return {
    satisfied,
    matchedByQueryId,
    extractedClaims,
    missingQueryIds,
  };
}

/**
 * Encrypts an OpenID4VP `direct_post.jwt` authorization response JSON payload into a 5-part
 * Compact JWE (`typ: "oauth-authz-resp+jwt"`) compatible with Go `DecryptVPAuthorizationResponseJWE`.
 *
 * @param {Record<string, unknown>} responsePayload
 * @param {JsonWebKey} recipientPublicJWK
 * @param {object} [options]
 * @param {'RSA-OAEP-256'|'ECDH-ES'|'ECDH-ES+A256KW'} [options.alg]
 * @param {'A256GCM'} [options.enc]
 * @param {string} [options.kid]
 * @param {Uint8Array|string} [options.apu]
 * @param {Uint8Array|string} [options.apv]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<string>}
 */
export async function encryptVPResponseJWE(responsePayload, recipientPublicJWK, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  if (!responsePayload || typeof responsePayload !== 'object' || responsePayload.vp_token === undefined) {
    throw new Error('encryptVPResponseJWE requires a payload containing vp_token');
  }
  assertPublicJWKOnly(recipientPublicJWK);

  const enc = String(options.enc || JWE_ENC_A256GCM).trim();
  if (enc !== JWE_ENC_A256GCM) {
    throw new Error(`Unsupported JWE enc "${enc}"`);
  }

  let alg = String(options.alg || recipientPublicJWK.alg || '').trim();
  if (!alg) {
    alg = recipientPublicJWK.kty === 'RSA' ? JWE_ALG_RSA_OAEP_256 : JWE_ALG_ECDH_ES_A256KW;
  }
  if (recipientPublicJWK.alg && recipientPublicJWK.alg !== alg) {
    throw new Error(`Recipient JWK is pinned to alg "${recipientPublicJWK.alg}", got "${alg}"`);
  }

  const kid = String(
    options.kid || recipientPublicJWK.kid || (await computeAnyJWKThumbprint(recipientPublicJWK, cryptoObj)),
  ).trim();
  const apuBytes = options.apu ? toUint8Array(options.apu) : new Uint8Array(0);
  const apvBytes = options.apv ? toUint8Array(options.apv) : new Uint8Array(0);

  const protectedHeader = {
    alg,
    enc,
    kid,
    typ: OPENID4VP_RESP_JWE_TYP,
  };
  if (apuBytes.byteLength > 0) protectedHeader.apu = bytesToBase64URL(apuBytes);
  if (apvBytes.byteLength > 0) protectedHeader.apv = bytesToBase64URL(apvBytes);

  let cekBytes;
  let encryptedKeyBytes = new Uint8Array(0);

  if (alg === JWE_ALG_RSA_OAEP_256) {
    if (recipientPublicJWK.kty !== 'RSA') {
      throw new Error('RSA-OAEP-256 requires an RSA public JWK');
    }
    const rsaPub = await cryptoObj.subtle.importKey(
      'jwk',
      sanitizePublicJWK(recipientPublicJWK),
      { name: 'RSA-OAEP', hash: 'SHA-256' },
      false,
      ['encrypt'],
    );
    cekBytes = cryptoObj.getRandomValues(new Uint8Array(32));
    encryptedKeyBytes = new Uint8Array(await cryptoObj.subtle.encrypt({ name: 'RSA-OAEP' }, rsaPub, cekBytes));
  } else if (alg === JWE_ALG_ECDH_ES || alg === JWE_ALG_ECDH_ES_A256KW) {
    let sharedZ;
    if (recipientPublicJWK.kty === 'EC' && recipientPublicJWK.crv === 'P-256') {
      const recipPub = await cryptoObj.subtle.importKey(
        'jwk',
        sanitizePublicJWK(recipientPublicJWK),
        { name: 'ECDH', namedCurve: 'P-256' },
        false,
        [],
      );
      const ephem = await cryptoObj.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, true, ['deriveBits']);
      const epkFull = await cryptoObj.subtle.exportKey('jwk', ephem.publicKey);
      protectedHeader.epk = { kty: 'EC', crv: 'P-256', x: epkFull.x, y: epkFull.y };
      sharedZ = new Uint8Array(await cryptoObj.subtle.deriveBits({ name: 'ECDH', public: recipPub }, ephem.privateKey, 256));
    } else if (recipientPublicJWK.kty === 'OKP' && recipientPublicJWK.crv === 'X25519') {
      const recipPub = await cryptoObj.subtle.importKey('jwk', sanitizePublicJWK(recipientPublicJWK), { name: 'X25519' }, false, []);
      const ephem = await cryptoObj.subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
      const epkFull = await cryptoObj.subtle.exportKey('jwk', ephem.publicKey);
      protectedHeader.epk = { kty: 'OKP', crv: 'X25519', x: epkFull.x };
      sharedZ = new Uint8Array(await cryptoObj.subtle.deriveBits({ name: 'X25519', public: recipPub }, ephem.privateKey, 256));
    } else {
      throw new Error(`${alg} requires a P-256 EC or X25519 OKP public JWK`);
    }

    if (alg === JWE_ALG_ECDH_ES) {
      cekBytes = await concatKDFSHA256(sharedZ, enc, apuBytes, apvBytes, 256, cryptoObj);
    } else {
      const kekBytes = await concatKDFSHA256(sharedZ, JWE_ALG_ECDH_ES_A256KW, apuBytes, apvBytes, 256, cryptoObj);
      cekBytes = cryptoObj.getRandomValues(new Uint8Array(32));
      const kwKey = await cryptoObj.subtle.importKey('raw', kekBytes, { name: 'AES-KW' }, false, ['wrapKey']);
      const cekCryptoKey = await cryptoObj.subtle.importKey('raw', cekBytes, { name: 'AES-GCM' }, true, ['encrypt']);
      encryptedKeyBytes = new Uint8Array(await cryptoObj.subtle.wrapKey('raw', cekCryptoKey, kwKey, { name: 'AES-KW' }));
    }
  } else {
    throw new Error(`Unsupported JWE key management alg "${alg}"`);
  }

  const protectedB64 = bytesToBase64URL(encodeUTF8(JSON.stringify(protectedHeader)));
  const iv = cryptoObj.getRandomValues(new Uint8Array(12));
  const gcmKey = await cryptoObj.subtle.importKey('raw', cekBytes, { name: 'AES-GCM' }, false, ['encrypt']);
  const sealed = new Uint8Array(
    await cryptoObj.subtle.encrypt(
      { name: 'AES-GCM', iv, additionalData: encodeUTF8(protectedB64), tagLength: 128 },
      gcmKey,
      encodeUTF8(JSON.stringify(responsePayload)),
    ),
  );
  const ciphertext = sealed.subarray(0, sealed.byteLength - 16);
  const tag = sealed.subarray(sealed.byteLength - 16);

  const compact = [
    protectedB64,
    bytesToBase64URL(encryptedKeyBytes),
    bytesToBase64URL(iv),
    bytesToBase64URL(ciphertext),
    bytesToBase64URL(tag),
  ].join('.');
  if (compact.length > MAX_COMPACT_JWE_BYTES) {
    throw new Error('Encrypted OpenID4VP response exceeds 64 KiB limit');
  }
  return compact;
}

/**
 * Decrypts a 5-part Compact JWE carrying an OpenID4VP `direct_post.jwt` response payload.
 *
 * @param {string} compactJWE
 * @param {CryptoKey | JsonWebKey} recipientPrivateKeyOrJWK
 * @param {object} [options]
 * @param {Crypto} [options.crypto]
 */
export async function decryptVPResponseJWE(compactJWE, recipientPrivateKeyOrJWK, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const trimmed = String(compactJWE || '').trim();
  if (!trimmed || trimmed.length > MAX_COMPACT_JWE_BYTES || /\s/.test(trimmed)) {
    throw new Error('Invalid or oversized OpenID4VP response JWE');
  }
  const parts = trimmed.split('.');
  if (parts.length !== 5 || !parts[0] || !parts[2] || !parts[3] || !parts[4]) {
    throw new Error('Compact JWE must contain 5 base64url segments');
  }
  const header = JSON.parse(decodeUTF8(base64URLToBytes(parts[0])));
  if (header.enc !== JWE_ENC_A256GCM) {
    throw new Error(`Unsupported JWE enc "${header.enc}"`);
  }
  const encryptedKey = parts[1] ? base64URLToBytes(parts[1]) : new Uint8Array(0);
  const iv = base64URLToBytes(parts[2]);
  const ciphertext = base64URLToBytes(parts[3]);
  const tag = base64URLToBytes(parts[4]);
  if (iv.byteLength !== 12 || tag.byteLength !== 16 || ciphertext.byteLength === 0) {
    throw new Error('Malformed JWE IV, ciphertext, or authentication tag');
  }
  const apu = header.apu ? base64URLToBytes(header.apu) : new Uint8Array(0);
  const apv = header.apv ? base64URLToBytes(header.apv) : new Uint8Array(0);

  let gcmKey;
  if (header.alg === JWE_ALG_RSA_OAEP_256) {
    const rsaPriv = recipientPrivateKeyOrJWK instanceof CryptoKey
      ? recipientPrivateKeyOrJWK
      : await cryptoObj.subtle.importKey('jwk', recipientPrivateKeyOrJWK, { name: 'RSA-OAEP', hash: 'SHA-256' }, false, ['decrypt']);
    const cek = new Uint8Array(await cryptoObj.subtle.decrypt({ name: 'RSA-OAEP' }, rsaPriv, encryptedKey));
    if (cek.byteLength !== 32) throw new Error('Invalid CEK length');
    gcmKey = await cryptoObj.subtle.importKey('raw', cek, { name: 'AES-GCM' }, false, ['decrypt']);
  } else if (header.alg === JWE_ALG_ECDH_ES || header.alg === JWE_ALG_ECDH_ES_A256KW) {
    assertPublicJWKOnly(header.epk);
    let sharedZ;
    if (header.epk.kty === 'EC' && header.epk.crv === 'P-256') {
      const epkKey = await cryptoObj.subtle.importKey('jwk', sanitizePublicJWK(header.epk), { name: 'ECDH', namedCurve: 'P-256' }, false, []);
      const privKey = recipientPrivateKeyOrJWK instanceof CryptoKey
        ? recipientPrivateKeyOrJWK
        : await cryptoObj.subtle.importKey('jwk', recipientPrivateKeyOrJWK, { name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);
      sharedZ = new Uint8Array(await cryptoObj.subtle.deriveBits({ name: 'ECDH', public: epkKey }, privKey, 256));
    } else if (header.epk.kty === 'OKP' && header.epk.crv === 'X25519') {
      const epkKey = await cryptoObj.subtle.importKey('jwk', sanitizePublicJWK(header.epk), { name: 'X25519' }, false, []);
      const privKey = recipientPrivateKeyOrJWK instanceof CryptoKey
        ? recipientPrivateKeyOrJWK
        : await cryptoObj.subtle.importKey('jwk', recipientPrivateKeyOrJWK, { name: 'X25519' }, false, ['deriveBits']);
      sharedZ = new Uint8Array(await cryptoObj.subtle.deriveBits({ name: 'X25519', public: epkKey }, privKey, 256));
    } else {
      throw new Error('Unsupported epk curve');
    }
    if (header.alg === JWE_ALG_ECDH_ES) {
      const cek = await concatKDFSHA256(sharedZ, header.enc, apu, apv, 256, cryptoObj);
      gcmKey = await cryptoObj.subtle.importKey('raw', cek, { name: 'AES-GCM' }, false, ['decrypt']);
    } else {
      const kek = await concatKDFSHA256(sharedZ, JWE_ALG_ECDH_ES_A256KW, apu, apv, 256, cryptoObj);
      const kwKey = await cryptoObj.subtle.importKey('raw', kek, { name: 'AES-KW' }, false, ['unwrapKey']);
      gcmKey = await cryptoObj.subtle.unwrapKey('raw', encryptedKey, kwKey, { name: 'AES-KW' }, { name: 'AES-GCM' }, false, ['decrypt']);
    }
  } else {
    throw new Error(`Unsupported JWE alg "${header.alg}"`);
  }

  const plainBuf = await cryptoObj.subtle.decrypt(
    { name: 'AES-GCM', iv, additionalData: encodeUTF8(parts[0]), tagLength: 128 },
    gcmKey,
    concatBytes(ciphertext, tag),
  );
  return {
    payload: JSON.parse(decodeUTF8(new Uint8Array(plainBuf))),
    header,
  };
}

/**
 * Builds an OpenID4VP 1.0 wallet Authorization Response (`direct_post` or `direct_post.jwt`),
 * binding every presented SD-JWT with a Key-Binding JWT (`kb+jwt`) pinned to `request.client_id`
 * and `request.nonce`, and encrypting the response into a Compact JWE when `response_mode === 'direct_post.jwt'`.
 *
 * @param {object} options
 * @param {object} options.request
 * @param {Record<string, string | { sdjwt: string, claimNames?: string[], holderPrivateKey?: CryptoKey|JsonWebKey, holderAlg?: string }>} options.credentialsByQueryId
 * @param {CryptoKey | JsonWebKey} [options.holderPrivateKey]
 * @param {'ES256'|'RS256'|'EdDSA'} [options.holderAlg]
 * @param {JsonWebKey} [options.serverEncryptionJWK]
 * @param {number} [options.iat]
 * @param {Crypto} [options.crypto]
 */
export async function buildVPAuthorizationResponse(options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const req = options.request;
  if (!req || typeof req !== 'object') {
    throw new Error('buildVPAuthorizationResponse requires request');
  }
  const clientId = String(req.client_id || '').trim();
  const nonce = String(req.nonce || '').trim();
  const responseMode = String(req.response_mode || OPENID4VP_MODE_DIRECT_POST).trim();
  if (!clientId || !nonce) {
    throw new Error('VP authorization request must include non-empty client_id and nonce');
  }
  if (req.response_type && req.response_type !== OPENID4VP_RESPONSE_TYPE) {
    throw new Error(`Unsupported OpenID4VP response_type "${req.response_type}"`);
  }
  if (responseMode !== OPENID4VP_MODE_DIRECT_POST && responseMode !== OPENID4VP_MODE_DIRECT_POST_JWT) {
    throw new Error(`Unsupported OpenID4VP response_mode "${responseMode}"`);
  }
  if (!options.credentialsByQueryId || typeof options.credentialsByQueryId !== 'object') {
    throw new Error('buildVPAuthorizationResponse requires credentialsByQueryId');
  }

  // Map DCQL requested claim names / mdoc namespace claim maps per queryId when available.
  const queryClaimNames = {};
  const queryMDOCNamespaceClaims = {};
  if (req.dcql_query && Array.isArray(req.dcql_query.credentials)) {
    for (const cq of req.dcql_query.credentials) {
      if (cq?.id && Array.isArray(cq.claims) && cq.claims.length > 0) {
        if (cq.format === CREDENTIAL_FORMAT_MSO_MDOC) {
          const nsMap = {};
          for (const cl of cq.claims) {
            if (Array.isArray(cl.path) && cl.path.length === 2) {
              const [ns, elemId] = cl.path;
              if (!nsMap[ns]) nsMap[ns] = [];
              if (!nsMap[ns].includes(elemId)) nsMap[ns].push(elemId);
            }
          }
          queryMDOCNamespaceClaims[cq.id] = nsMap;
        } else {
          queryClaimNames[cq.id] = cq.claims
            .map((cl) => (Array.isArray(cl.path) && typeof cl.path[0] === 'string' ? cl.path[0] : ''))
            .filter(Boolean);
        }
      }
    }
  }

  const state = req.state ? String(req.state) : undefined;
  const responseUri = req.response_uri ? String(req.response_uri) : undefined;
  const encJWK = responseMode === OPENID4VP_MODE_DIRECT_POST_JWT
    ? (options.serverEncryptionJWK || req.client_metadata?.jwks?.keys?.[0])
    : null;

  const vpTokenMap = {};
  const entries = Object.entries(options.credentialsByQueryId);
  if (entries.length === 0) {
    throw new Error('credentialsByQueryId must contain at least one credential presentation');
  }

  for (const [queryId, rawEntry] of entries) {
    const entryObj = typeof rawEntry === 'string' ? { sdjwt: rawEntry } : rawEntry;
    if (entryObj && typeof entryObj.vpToken === 'string' && entryObj.vpToken.trim()) {
      vpTokenMap[queryId] = entryObj.vpToken.trim();
      continue;
    }
    if (entryObj && entryObj.mdoc) {
      const devPrivKey = entryObj.devicePrivateKey || entryObj.holderPrivateKey || options.holderPrivateKey;
      const devAlg = String(entryObj.alg || entryObj.holderAlg || options.holderAlg || 'ES256').trim();
      if (!devPrivKey) {
        throw new Error(`devicePrivateKey is required to sign mdoc DeviceResponse for "${queryId}"`);
      }
      if (!responseUri) {
        throw new Error(`request.response_uri is required for mdoc SessionTranscript ("${queryId}")`);
      }
      const selectedClaims = entryObj.selectedClaims || queryMDOCNamespaceClaims[queryId];
      vpTokenMap[queryId] = await createMDOCDevicePresentation({
        mdoc: entryObj.mdoc,
        selectedClaims,
        devicePrivateKey: devPrivKey,
        devicePublicJwk: entryObj.devicePublicJwk,
        alg: devAlg,
        clientId,
        responseUri,
        nonce,
        jwkThumbprint: entryObj.jwkThumbprint,
        serverEncryptionJwk: encJWK || undefined,
        crypto: cryptoObj,
      });
      continue;
    }
    if (!entryObj || typeof entryObj.sdjwt !== 'string' || !entryObj.sdjwt.trim()) {
      throw new Error(`Missing sdjwt or mdoc for credential query "${queryId}"`);
    }
    const parsed = await parseSDJWT(entryObj.sdjwt, { crypto: cryptoObj });
    if (parsed.kbJWT) {
      vpTokenMap[queryId] = entryObj.sdjwt.trim();
      continue;
    }

    const privKey = entryObj.holderPrivateKey || options.holderPrivateKey;
    const alg = String(entryObj.holderAlg || options.holderAlg || 'ES256').trim();
    if (!privKey) {
      throw new Error(`holderPrivateKey is required to sign kb+jwt for credential "${queryId}"`);
    }
    const claimNames = Array.isArray(entryObj.claimNames)
      ? entryObj.claimNames
      : queryClaimNames[queryId];

    vpTokenMap[queryId] = await createSDJWTPresentation(entryObj.sdjwt, {
      claimNames,
      holderPrivateKey: privKey,
      holderAlg: alg,
      aud: clientId,
      nonce,
      iat: options.iat,
      crypto: cryptoObj,
    });
  }

  if (responseMode === OPENID4VP_MODE_DIRECT_POST_JWT) {
    if (!encJWK) {
      throw new Error('direct_post.jwt requires serverEncryptionJWK or request.client_metadata.jwks.keys[0]');
    }
    const payload = { vp_token: vpTokenMap };
    if (state !== undefined) payload.state = state;
    const compactJWE = await encryptVPResponseJWE(payload, encJWK, {
      alg: options.jweAlg,
      crypto: cryptoObj,
    });
    return {
      responseMode,
      responseUri,
      response: compactJWE,
      vp_token: vpTokenMap,
      state,
      formFields: { response: compactJWE },
    };
  }

  const formFields = { vp_token: JSON.stringify(vpTokenMap) };
  if (state !== undefined) formFields.state = state;

  return {
    responseMode,
    responseUri,
    vp_token: vpTokenMap,
    state,
    formFields,
  };
}

// ============================================================================
// 2. RFC 9421 HTTP Message Signatures & RFC 9530 Content-Digest
// ============================================================================

/**
 * Computes an RFC 9530 `Content-Digest` SHA-256 header value (`"sha-256=:<base64>:"`).
 *
 * @param {string | Uint8Array | ArrayBuffer | null | undefined} body
 * @param {object} [options]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<string>}
 */
export async function computeContentDigestSHA256(body, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  let bytes;
  if (body === undefined || body === null) {
    bytes = new Uint8Array(0);
  } else if (typeof body === 'string') {
    bytes = encodeUTF8(body);
  } else {
    bytes = toUint8Array(body);
  }
  const digest = await cryptoObj.subtle.digest('SHA-256', bytes);
  return `sha-256=:${bytesToStdBase64(new Uint8Array(digest))}:`;
}

function assertNoForbiddenHeaderChars(val, contextLabel) {
  const s = String(val);
  if (s.includes('\r') || s.includes('\n') || s.includes('\0')) {
    throw new Error(`Forbidden CR/LF/NUL character in ${contextLabel}`);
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
      throw new Error('Invalid non-printable character in RFC 8941 string parameter');
    }
  }
  return `"${str.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`;
}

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
    if (!map.has(name)) {
      map.set(name, []);
    }
    map.get(name).push(trimOWS(valStr));
  };

  if (typeof Headers !== 'undefined' && headersInput instanceof Headers) {
    headersInput.forEach((v, k) => appendEntry(k, v));
  } else if (Array.isArray(headersInput)) {
    for (const pair of headersInput) {
      if (!Array.isArray(pair) || pair.length < 2) {
        throw new Error('Invalid header tuple');
      }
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

function serializeRFC9421SignatureParams(params = {}) {
  const components = Array.isArray(params.components) ? params.components : [];
  const seen = new Set();
  const quoted = [];
  for (const comp of components) {
    const c = String(comp || '');
    assertNoForbiddenHeaderChars(c, 'component identifier');
    if (c.startsWith('@')) {
      if (!DERIVED_COMPONENTS.has(c)) {
        throw new Error(`Unsupported RFC 9421 derived component "${c}"`);
      }
    } else {
      if (c !== c.toLowerCase() || !isHTTPToken(c)) {
        throw new Error(`RFC 9421 HTTP field component "${c}" must be a lowercase token`);
      }
    }
    if (seen.has(c)) {
      throw new Error(`Duplicate RFC 9421 component identifier "${c}"`);
    }
    seen.add(c);
    quoted.push(`"${c}"`);
  }

  let out = `(${quoted.join(' ')})`;
  if (params.created !== undefined && params.created !== null) {
    if (!Number.isInteger(params.created) || params.created < 0) {
      throw new Error('RFC 9421 created parameter must be a non-negative integer');
    }
    out += `;created=${params.created}`;
  }
  if (params.expires !== undefined && params.expires !== null) {
    if (!Number.isInteger(params.expires) || params.expires < 0) {
      throw new Error('RFC 9421 expires parameter must be a non-negative integer');
    }
    out += `;expires=${params.expires}`;
  }
  if (params.keyid !== undefined && params.keyid !== null && params.keyid !== '') {
    out += `;keyid=${formatRFC8941String(params.keyid)}`;
  }
  if (params.alg !== undefined && params.alg !== null && params.alg !== '') {
    out += `;alg=${formatRFC8941String(params.alg)}`;
  }
  if (params.nonce !== undefined && params.nonce !== null && params.nonce !== '') {
    out += `;nonce=${formatRFC8941String(params.nonce)}`;
  }
  if (params.tag !== undefined && params.tag !== null && params.tag !== '') {
    out += `;tag=${formatRFC8941String(params.tag)}`;
  }
  return out;
}

/**
 * Builds the canonical RFC 9421 §2.5 signature base string, matching Go `auth.BuildRFC9421SignatureBase`
 * byte-for-byte across derived components (`@method`, `@target-uri`, `@authority`, `@scheme`,
 * `@request-target`, `@path`, `@query`, `@status`) and lowercased HTTP fields.
 *
 * @param {object} requestInit
 * @param {string} [requestInit.method]
 * @param {string | URL} [requestInit.url]
 * @param {Headers | Record<string, string|string[]> | Array<[string, string]>} [requestInit.headers]
 * @param {number} [requestInit.status]
 * @param {object} params
 * @param {string[]} params.components
 * @param {number} [params.created]
 * @param {number} [params.expires]
 * @param {string} [params.keyid]
 * @param {string} [params.alg]
 * @param {string} [params.nonce]
 * @param {string} [params.tag]
 * @param {number} [params.status]
 * @returns {string}
 */
export function buildRFC9421SignatureBase(requestInit, params = {}) {
  if (!requestInit || typeof requestInit !== 'object') {
    throw new Error('buildRFC9421SignatureBase requires requestInit');
  }
  const sigParamsStr = serializeRFC9421SignatureParams(params);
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
        if (!parsedURL) throw new Error('@scheme requires requestInit.url');
        const scheme = parsedURL.protocol.replace(/:$/, '').toLowerCase();
        if (scheme !== 'http' && scheme !== 'https') {
          throw new Error(`Unsupported @scheme "${scheme}"`);
        }
        return scheme;
      }
      case '@authority': {
        if (parsedURL) {
          return parsedURL.host.toLowerCase(); // URL.host strips default :80/:443 automatically
        }
        const hostVals = headerMap.get('host');
        if (!hostVals || hostVals.length === 0) {
          throw new Error('Missing @authority / Host');
        }
        return hostVals[0].toLowerCase();
      }
      case '@path': {
        if (!parsedURL) throw new Error('@path requires requestInit.url');
        return parsedURL.pathname || '/';
      }
      case '@query': {
        if (!parsedURL) return '?';
        // URL.search is "" when absent or "?..." when non-empty; RFC 9421 §2.2.7 always starts with "?"
        if (!parsedURL.search) {
          const hrefStr = parsedURL.href;
          return hrefStr.endsWith('?') ? '?' : '?';
        }
        return parsedURL.search;
      }
      case '@request-target': {
        if (!parsedURL) throw new Error('@request-target requires requestInit.url');
        const p = parsedURL.pathname || '/';
        if (parsedURL.search) return `${p}${parsedURL.search}`;
        if (parsedURL.href.includes('?')) return `${p}?`;
        return p;
      }
      case '@target-uri': {
        const scheme = resolveDerived('@scheme');
        const authority = resolveDerived('@authority');
        const reqTarget = resolveDerived('@request-target');
        return `${scheme}://${authority}${reqTarget}`;
      }
      case '@status': {
        const code = params.status ?? requestInit.status;
        if (!Number.isInteger(code) || code < 100 || code > 599) {
          throw new Error('@status requires a valid 3-digit HTTP status code');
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
      if (!vals || vals.length === 0) {
        throw new Error(`Required HTTP header component "${comp}" is missing`);
      }
      val = vals.join(', ');
    }
    assertNoForbiddenHeaderChars(val, `component "${comp}"`);
    lines.push(`"${comp}": ${val}`);
  }
  lines.push(`"@signature-params": ${sigParamsStr}`);
  return lines.join('\n');
}

async function importRFC9421SigningKey(keyMaterial, alg, usage, cryptoObj) {
  if (keyMaterial instanceof CryptoKey) return keyMaterial;

  if (alg === HTTP_SIG_ALG_HMAC_SHA256) {
    let rawBytes;
    if (keyMaterial && typeof keyMaterial === 'object' && keyMaterial.kty === 'oct' && typeof keyMaterial.k === 'string') {
      rawBytes = base64URLToBytes(keyMaterial.k);
    } else if (typeof keyMaterial === 'string') {
      rawBytes = encodeUTF8(keyMaterial);
    } else {
      rawBytes = toUint8Array(keyMaterial);
    }
    if (rawBytes.byteLength === 0) {
      throw new Error('hmac-sha256 requires a non-empty shared secret');
    }
    return cryptoObj.subtle.importKey('raw', rawBytes, { name: 'HMAC', hash: 'SHA-256' }, false, [usage]);
  }

  if (!keyMaterial || typeof keyMaterial !== 'object') {
    throw new Error(`Signing/verification key for "${alg}" must be a CryptoKey or JWK`);
  }

  switch (alg) {
    case HTTP_SIG_ALG_ED25519:
      return cryptoObj.subtle.importKey('jwk', keyMaterial, { name: 'Ed25519' }, false, [usage]);
    case HTTP_SIG_ALG_ECDSA_P256_SHA256:
      return cryptoObj.subtle.importKey('jwk', keyMaterial, { name: 'ECDSA', namedCurve: 'P-256' }, false, [usage]);
    case HTTP_SIG_ALG_RSA_PSS_SHA512:
      return cryptoObj.subtle.importKey('jwk', keyMaterial, { name: 'RSA-PSS', hash: 'SHA-512' }, false, [usage]);
    case HTTP_SIG_ALG_RSA_V1_5_SHA256:
      return cryptoObj.subtle.importKey('jwk', keyMaterial, { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' }, false, [usage]);
    default:
      throw new Error(`Unsupported RFC 9421 algorithm "${alg}"`);
  }
}

async function signSignatureBaseBytes(baseBytes, alg, privateKey, cryptoObj) {
  const key = await importRFC9421SigningKey(privateKey, alg, 'sign', cryptoObj);
  switch (alg) {
    case HTTP_SIG_ALG_ED25519:
      return new Uint8Array(await cryptoObj.subtle.sign({ name: 'Ed25519' }, key, baseBytes));
    case HTTP_SIG_ALG_ECDSA_P256_SHA256: {
      // WebCrypto ECDSA returns IEEE P1363 64-byte raw r || s, matching RFC 9421 §3.3.3 byte-for-byte.
      const sig = new Uint8Array(await cryptoObj.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, key, baseBytes));
      if (sig.byteLength !== 64) {
        throw new Error(`Expected 64-byte raw r||s P-256 signature, got ${sig.byteLength}`);
      }
      return sig;
    }
    case HTTP_SIG_ALG_RSA_PSS_SHA512:
      return new Uint8Array(await cryptoObj.subtle.sign({ name: 'RSA-PSS', saltLength: 64 }, key, baseBytes));
    case HTTP_SIG_ALG_RSA_V1_5_SHA256:
      return new Uint8Array(await cryptoObj.subtle.sign({ name: 'RSASSA-PKCS1-v1_5' }, key, baseBytes));
    case HTTP_SIG_ALG_HMAC_SHA256:
      return new Uint8Array(await cryptoObj.subtle.sign('HMAC', key, baseBytes));
    default:
      throw new Error(`Unsupported RFC 9421 algorithm "${alg}"`);
  }
}

/**
 * Signs an outbound HTTP request per RFC 9421 & RFC 9530 using WebCrypto (`ed25519`,
 * `ecdsa-p256-sha256` 64-byte raw `r||s`, `rsa-pss-sha512`, `rsa-v1_5-sha256`, or `hmac-sha256`).
 *
 * @param {object} requestInit
 * @param {string} [requestInit.method]
 * @param {string | URL} requestInit.url
 * @param {Headers | Record<string, string|string[]> | Array<[string, string]>} [requestInit.headers]
 * @param {string | Uint8Array | ArrayBuffer | null} [requestInit.body]
 * @param {object} options
 * @param {CryptoKey | JsonWebKey | Uint8Array} options.privateKey
 * @param {'ed25519'|'ecdsa-p256-sha256'|'rsa-pss-sha512'|'rsa-v1_5-sha256'|'hmac-sha256'} options.alg
 * @param {string} [options.keyid]
 * @param {string} [options.label]
 * @param {string[]} [options.components]
 * @param {boolean} [options.includeContentDigest]
 * @param {number} [options.created]
 * @param {number} [options.expires]
 * @param {number} [options.ttlSeconds]
 * @param {string} [options.nonce]
 * @param {boolean} [options.generateNonce]
 * @param {string} [options.tag]
 * @param {Crypto} [options.crypto]
 */
export async function signHTTPMessageRFC9421(requestInit, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  if (!requestInit || typeof requestInit !== 'object') {
    throw new Error('signHTTPMessageRFC9421 requires requestInit');
  }
  const label = String(options.label || 'sig1').trim();
  if (!isRFC8941Key(label)) {
    throw new Error(`Invalid RFC 9421 signature label "${label}"`);
  }
  const alg = String(options.alg || '').trim();
  if (!alg) {
    throw new Error('signHTTPMessageRFC9421 requires options.alg');
  }
  if (!options.privateKey) {
    throw new Error('signHTTPMessageRFC9421 requires options.privateKey');
  }

  const headerMap = collectNormalizedHeaders(requestInit.headers);
  const outHeaders = {};
  for (const [k, vals] of headerMap.entries()) {
    outHeaders[k] = vals.join(', ');
  }

  let components = Array.isArray(options.components) && options.components.length > 0
    ? options.components.map((c) => String(c).trim().toLowerCase())
    : null;

  const hasBody = requestInit.body !== undefined && requestInit.body !== null;
  const coversDigest = Boolean(components && components.includes('content-digest'));
  const needDigest = Boolean(options.includeContentDigest || coversDigest || hasBody);

  let contentDigest = outHeaders['content-digest'] || undefined;
  if (needDigest && !contentDigest) {
    contentDigest = await computeContentDigestSHA256(requestInit.body ?? '', { crypto: cryptoObj });
    outHeaders['content-digest'] = contentDigest;
  }

  if (!components) {
    components = ['@method', '@target-uri'];
    if (needDigest) components.push('content-digest');
  } else if (options.includeContentDigest && !coversDigest) {
    components.push('content-digest');
  }

  const created = typeof options.created === 'number'
    ? Math.floor(options.created)
    : Math.floor(Date.now() / 1000);
  const expires = typeof options.expires === 'number'
    ? Math.floor(options.expires)
    : (typeof options.ttlSeconds === 'number' && options.ttlSeconds > 0 ? created + Math.floor(options.ttlSeconds) : undefined);

  let nonce = options.nonce;
  if (!nonce && options.generateNonce) {
    nonce = bytesToBase64URL(cryptoObj.getRandomValues(new Uint8Array(16)));
  }

  const sigParams = {
    components,
    created,
    expires,
    keyid: options.keyid,
    alg,
    nonce,
    tag: options.tag,
  };

  const signatureParamsValue = serializeRFC9421SignatureParams(sigParams);
  const signatureBase = buildRFC9421SignatureBase(
    {
      method: requestInit.method,
      url: requestInit.url,
      headers: outHeaders,
      status: requestInit.status,
    },
    sigParams,
  );

  const sigBytes = await signSignatureBaseBytes(encodeUTF8(signatureBase), alg, options.privateKey, cryptoObj);
  const signatureInput = `${label}=${signatureParamsValue}`;
  const signature = `${label}=:${bytesToStdBase64(sigBytes)}:`;

  outHeaders['signature-input'] = signatureInput;
  outHeaders.signature = signature;

  return {
    headers: outHeaders,
    signatureInput,
    signature,
    contentDigest,
    signatureBase,
  };
}

/**
 * Verifies an RFC 9421 signed HTTP message in JS/WebCrypto (counterpart to `signHTTPMessageRFC9421`
 * and Go `VerifyHTTPRequestSignature`).
 *
 * @param {object} requestInit
 * @param {object} options
 * @param {CryptoKey | JsonWebKey | Uint8Array} options.publicKey
 * @param {string} [options.alg]
 * @param {string} [options.label]
 * @param {Crypto} [options.crypto]
 */
export async function verifyHTTPMessageRFC9421(requestInit, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const headerMap = collectNormalizedHeaders(requestInit?.headers);
  const sigInputRaw = (headerMap.get('signature-input') || []).join(', ');
  const sigRaw = (headerMap.get('signature') || []).join(', ');
  if (!sigInputRaw || !sigRaw) {
    throw new Error('Missing Signature-Input or Signature header');
  }
  const label = String(options.label || 'sig1').trim();
  const inputPrefix = `${label}=`;
  const sigPrefix = `${label}=:`;
  if (!sigInputRaw.startsWith(inputPrefix) || !sigRaw.startsWith(sigPrefix) || !sigRaw.endsWith(':')) {
    throw new Error(`Signature label "${label}" not found`);
  }

  const paramsPart = sigInputRaw.slice(inputPrefix.length);
  const closeParen = paramsPart.indexOf(')');
  if (!paramsPart.startsWith('(') || closeParen < 0) {
    throw new Error('Malformed Signature-Input inner list');
  }
  const innerStr = paramsPart.slice(1, closeParen).trim();
  const components = innerStr
    ? innerStr.split(/\s+/).map((tok) => {
      if (!tok.startsWith('"') || !tok.endsWith('"')) throw new Error('Malformed component token');
      return tok.slice(1, -1);
    })
    : [];

  const parsedParams = { components };
  const rawSegments = paramsPart.slice(closeParen + 1).split(';').filter(Boolean);
  for (const seg of rawSegments) {
    const eq = seg.indexOf('=');
    if (eq <= 0) continue;
    const k = seg.slice(0, eq).trim();
    const v = seg.slice(eq + 1).trim();
    if (v.startsWith('"') && v.endsWith('"')) {
      parsedParams[k] = v.slice(1, -1).replace(/\\"/g, '"').replace(/\\\\/g, '\\');
    } else {
      parsedParams[k] = Number.parseInt(v, 10);
    }
  }

  if (components.includes('content-digest') && requestInit.body !== undefined && requestInit.body !== null) {
    const expectedDigest = await computeContentDigestSHA256(requestInit.body, { crypto: cryptoObj });
    const actualDigest = (headerMap.get('content-digest') || [])[0];
    if (actualDigest !== expectedDigest) {
      throw new Error('Content-Digest mismatch');
    }
  }

  const alg = String(options.alg || parsedParams.alg || '').trim();
  const signatureBase = buildRFC9421SignatureBase(requestInit, parsedParams);
  const sigBytes = stdBase64ToBytes(sigRaw.slice(sigPrefix.length, -1));
  const verifyKey = await importRFC9421SigningKey(options.publicKey, alg, 'verify', cryptoObj);
  const baseBytes = encodeUTF8(signatureBase);

  let valid = false;
  switch (alg) {
    case HTTP_SIG_ALG_ED25519:
      valid = await cryptoObj.subtle.verify({ name: 'Ed25519' }, verifyKey, sigBytes, baseBytes);
      break;
    case HTTP_SIG_ALG_ECDSA_P256_SHA256:
      if (sigBytes.byteLength !== 64) throw new Error('ecdsa-p256-sha256 signature must be 64 bytes');
      valid = await cryptoObj.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, verifyKey, sigBytes, baseBytes);
      break;
    case HTTP_SIG_ALG_RSA_PSS_SHA512:
      valid = await cryptoObj.subtle.verify({ name: 'RSA-PSS', saltLength: 64 }, verifyKey, sigBytes, baseBytes);
      break;
    case HTTP_SIG_ALG_RSA_V1_5_SHA256:
      valid = await cryptoObj.subtle.verify({ name: 'RSASSA-PKCS1-v1_5' }, verifyKey, sigBytes, baseBytes);
      break;
    case HTTP_SIG_ALG_HMAC_SHA256:
      valid = await cryptoObj.subtle.verify('HMAC', verifyKey, sigBytes, baseBytes);
      break;
    default:
      throw new Error(`Unsupported RFC 9421 algorithm "${alg}"`);
  }
  if (!valid) {
    throw new Error('Invalid RFC 9421 HTTP message signature');
  }
  return { valid: true, label, params: parsedParams, signatureBase };
}

// ============================================================================
// 3. Minimal Zero-Dependency CBOR Reader & WebAuthn Attestation Inspector
// ============================================================================

function formatAAGUIDUUID(bytes16) {
  if (!(bytes16 instanceof Uint8Array) || bytes16.byteLength !== 16) {
    return '00000000-0000-0000-0000-000000000000';
  }
  let hex = '';
  for (let i = 0; i < 16; i++) {
    hex += bytes16[i].toString(16).padStart(2, '0');
  }
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20, 32)}`;
}

function readCBORHead(u8, offset) {
  if (offset >= u8.byteLength) {
    throw new Error('Unexpected EOF in CBOR stream');
  }
  const initial = u8[offset];
  const major = initial >> 5;
  const info = initial & 0x1f;
  let pos = offset + 1;

  if (info < 24) {
    return { major, arg: info, nextOffset: pos };
  }
  if (info === 24) {
    if (pos + 1 > u8.byteLength) throw new Error('Truncated 1-byte CBOR length');
    return { major, arg: u8[pos], nextOffset: pos + 1 };
  }
  if (info === 25) {
    if (pos + 2 > u8.byteLength) throw new Error('Truncated 2-byte CBOR length');
    const val = (u8[pos] << 8) | u8[pos + 1];
    return { major, arg: val, nextOffset: pos + 2 };
  }
  if (info === 26) {
    if (pos + 4 > u8.byteLength) throw new Error('Truncated 4-byte CBOR length');
    const val = new DataView(u8.buffer, u8.byteOffset + pos, 4).getUint32(0, false);
    return { major, arg: val, nextOffset: pos + 4 };
  }
  if (info === 27) {
    if (pos + 8 > u8.byteLength) throw new Error('Truncated 8-byte CBOR length');
    const dv = new DataView(u8.buffer, u8.byteOffset + pos, 8);
    const big = dv.getBigUint64(0, false);
    if (big > BigInt(Number.MAX_SAFE_INTEGER)) {
      throw new Error('CBOR uint64 exceeds safe integer range');
    }
    return { major, arg: Number(big), nextOffset: pos + 8 };
  }
  throw new Error(`Unsupported or indefinite-length CBOR additional info (${info})`);
}

function decodeCBORItem(u8, offset, depth = 0) {
  if (depth > 16) {
    throw new Error('CBOR nesting depth exceeded');
  }
  const { major, arg, nextOffset } = readCBORHead(u8, offset);
  let pos = nextOffset;

  switch (major) {
    case 0: // Unsigned integer
      return { value: arg, nextOffset: pos };
    case 1: // Negative integer (-1 - arg)
      return { value: -1 - arg, nextOffset: pos };
    case 2: { // Byte string
      if (pos + arg > u8.byteLength) throw new Error('Truncated CBOR byte string');
      const slice = u8.slice(pos, pos + arg);
      return { value: slice, nextOffset: pos + arg };
    }
    case 3: { // Text string
      if (pos + arg > u8.byteLength) throw new Error('Truncated CBOR text string');
      const str = decodeUTF8(u8.subarray(pos, pos + arg));
      return { value: str, nextOffset: pos + arg };
    }
    case 4: { // Array
      if (arg > 4096) throw new Error('CBOR array length exceeded');
      const arr = [];
      for (let i = 0; i < arg; i++) {
        const elem = decodeCBORItem(u8, pos, depth + 1);
        arr.push(elem.value);
        pos = elem.nextOffset;
      }
      return { value: arr, nextOffset: pos };
    }
    case 5: { // Map
      if (arg > 4096) throw new Error('CBOR map length exceeded');
      const obj = {};
      for (let i = 0; i < arg; i++) {
        const k = decodeCBORItem(u8, pos, depth + 1);
        pos = k.nextOffset;
        const v = decodeCBORItem(u8, pos, depth + 1);
        pos = v.nextOffset;
        obj[String(k.value)] = v.value;
      }
      return { value: obj, nextOffset: pos };
    }
    case 7: { // Simple / boolean / null
      if (arg === 20) return { value: false, nextOffset: pos };
      if (arg === 21) return { value: true, nextOffset: pos };
      if (arg === 22 || arg === 23) return { value: null, nextOffset: pos };
      return { value: arg, nextOffset: pos };
    }
    default:
      throw new Error(`Unsupported CBOR major type ${major}`);
  }
}

/**
 * Inspects a binary or Base64URL WebAuthn `attestationObject` using a minimal zero-dependency
 * RFC 8949 CBOR reader, extracting `fmt`, 16-byte `aaguid` (as canonical UUID), `signCount`, and `hasX5C`.
 *
 * @param {Uint8Array | ArrayBuffer | ArrayBufferView | string} attestationObjectBytes
 */
export function inspectWebAuthnAttestation(attestationObjectBytes) {
  const raw = toUint8Array(attestationObjectBytes);
  if (raw.byteLength === 0 || raw.byteLength > MAX_CBOR_ATT_BYTES) {
    throw new Error('Invalid or oversized WebAuthn attestationObject');
  }
  const { value: root, nextOffset } = decodeCBORItem(raw, 0, 0);
  if (nextOffset !== raw.byteLength || !root || typeof root !== 'object' || Array.isArray(root)) {
    throw new Error('Malformed WebAuthn attestationObject CBOR map');
  }

  const fmt = typeof root.fmt === 'string' ? root.fmt : '';
  const authData = root.authData;
  const attStmt = root.attStmt;
  if (!fmt || !(authData instanceof Uint8Array) || authData.byteLength < 37 || !attStmt || typeof attStmt !== 'object') {
    throw new Error('WebAuthn attestationObject missing valid fmt, authData, or attStmt');
  }

  const flags = authData[32];
  const signCount = new DataView(authData.buffer, authData.byteOffset + 33, 4).getUint32(0, false);
  const hasAttestedCredentialData = (flags & 0x40) !== 0;

  let aaguid = '00000000-0000-0000-0000-000000000000';
  if (hasAttestedCredentialData) {
    if (authData.byteLength < 55) {
      throw new Error('Truncated attestedCredentialData in authData');
    }
    aaguid = formatAAGUIDUUID(authData.subarray(37, 53));
  }

  const x5cList = Array.isArray(attStmt.x5c) ? attStmt.x5c : [];
  const hasX5C = x5cList.length > 0;

  return {
    fmt,
    aaguid,
    signCount,
    hasX5C,
    x5cCount: x5cList.length,
    alg: typeof attStmt.alg === 'number' ? attStmt.alg : null,
    flags,
    userPresent: (flags & 0x01) !== 0,
    userVerified: (flags & 0x04) !== 0,
    backupEligible: (flags & 0x08) !== 0,
    backupState: (flags & 0x10) !== 0,
  };
}
