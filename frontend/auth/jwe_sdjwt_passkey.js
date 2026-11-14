'use strict';

/**
 * Zero-dependency RFC 9101 JWE-Encrypted JAR (`JWS-in-JWE`), RFC 9901 Selective-Disclosure JWT
 * (`dc+sd-jwt` + `kb+jwt`), OpenID4VCI Proof JWT, and WebAuthn Level 3 `prf` + Conditional UI
 * browser/Node companion (@rawgo/frontend/auth v1.6.0).
 *
 * Uses exclusively native ES2022 + WebCrypto (`globalThis.crypto.subtle`) — 0 npm dependencies.
 */

import {
  bytesToBase64URL,
  base64URLToBytes,
} from './passkeys.js';
import { computeJWKThumbprintSHA256 } from './dpop.js';

export const JWE_ALG_RSA_OAEP_256 = 'RSA-OAEP-256';
export const JWE_ALG_ECDH_ES = 'ECDH-ES';
export const JWE_ALG_ECDH_ES_A256KW = 'ECDH-ES+A256KW';
export const JWE_ENC_A256GCM = 'A256GCM';

export const SDJWT_TYP = 'dc+sd-jwt';
export const SDJWT_VC_TYP = 'vc+sd-jwt';
export const SDJWT_KB_TYP = 'kb+jwt';
export const OPENID4VCI_PROOF_TYP = 'openid4vci-proof+jwt';

const MAX_COMPACT_JWE_BYTES = 64 * 1024;
const MAX_SDJWT_BYTES = 64 * 1024;
const FORBIDDEN_PRIVATE_JWK_KEYS = Object.freeze(['d', 'p', 'q', 'dp', 'dq', 'qi', 'oth', 'k']);
const WEBAUTHN_PRF_DOMAIN_PREFIX = new Uint8Array([
  0x57, 0x65, 0x62, 0x41, 0x75, 0x74, 0x68, 0x6e, 0x20, 0x50, 0x52, 0x46, 0x00, // "WebAuthn PRF\x00"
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

function uint32BE(val) {
  const b = new Uint8Array(4);
  new DataView(b.buffer).setUint32(0, val >>> 0, false);
  return b;
}

function lengthPrefixed(bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(0);
  return concatBytes(uint32BE(u8.byteLength), u8);
}

function assertPublicJWKOnly(jwk) {
  if (!jwk || typeof jwk !== 'object') {
    throw new Error('Invalid recipient public JWK');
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

/**
 * NIST SP 800-56A §5.8.1 Concat KDF with SHA-256 per RFC 7518 §4.6.2.
 * @param {Uint8Array} sharedSecret
 * @param {string} algId
 * @param {Uint8Array} [apu]
 * @param {Uint8Array} [apv]
 * @param {number} [keyDataLenBits]
 * @param {Crypto} [cryptoObj]
 * @returns {Promise<Uint8Array>}
 */
export async function concatKDFSHA256(
  sharedSecret,
  algId,
  apu = new Uint8Array(0),
  apv = new Uint8Array(0),
  keyDataLenBits = 256,
  cryptoObj = globalThis.crypto,
) {
  const c = resolveCrypto(cryptoObj);
  if (!(sharedSecret instanceof Uint8Array) || sharedSecret.byteLength === 0) {
    throw new Error('concatKDFSHA256 requires non-empty sharedSecret');
  }
  if (keyDataLenBits <= 0 || keyDataLenBits % 8 !== 0 || keyDataLenBits > 8192) {
    throw new Error('Invalid Concat KDF keyDataLenBits');
  }
  const outBytes = keyDataLenBits / 8;
  const reps = Math.ceil(outBytes / 32);
  const otherInfo = concatBytes(
    lengthPrefixed(encodeUTF8(algId)),
    lengthPrefixed(apu),
    lengthPrefixed(apv),
    uint32BE(keyDataLenBits),
  );

  const chunks = [];
  for (let round = 1; round <= reps; round++) {
    const input = concatBytes(uint32BE(round), sharedSecret, otherInfo);
    const dig = await c.subtle.digest('SHA-256', input);
    chunks.push(new Uint8Array(dig));
  }
  return concatBytes(...chunks).subarray(0, outBytes);
}

function validateInnerSignedJWS(signedJWS) {
  const trimmed = String(signedJWS || '').trim();
  if (!trimmed || /\s/.test(trimmed)) {
    throw new Error('Inner JAR request object must be a compact 3-part signed JWS');
  }
  const parts = trimmed.split('.');
  if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
    throw new Error('Inner JAR request object must be a 3-part signed JWS');
  }
  let hdr;
  try {
    hdr = JSON.parse(decodeUTF8(base64URLToBytes(parts[0])));
  } catch {
    throw new Error('Malformed inner JWS protected header');
  }
  if (!hdr || !['ES256', 'RS256', 'EdDSA'].includes(hdr.alg)) {
    throw new Error(`Unsupported or unsigned inner JWS alg "${hdr?.alg || ''}"`);
  }
  return trimmed;
}

/**
 * Encrypts a signed 3-part RFC 9101 JAR JWS into a 5-part Compact JWE (`JWS-in-JWE`)
 * compatible with Go `auth.DecryptJARRequestObject` and `OAuth2Server`.
 *
 * Supports `RSA-OAEP-256`, `ECDH-ES`, and `ECDH-ES+A256KW` (`P-256` & `X25519`) with `A256GCM`.
 *
 * @param {string} signedJWS
 * @param {JsonWebKey} recipientPublicJWK
 * @param {object} [options]
 * @param {'RSA-OAEP-256'|'ECDH-ES'|'ECDH-ES+A256KW'} [options.alg]
 * @param {'A256GCM'} [options.enc]
 * @param {string} [options.kid]
 * @param {string} [options.cty]
 * @param {string} [options.typ]
 * @param {Uint8Array|string} [options.apu]
 * @param {Uint8Array|string} [options.apv]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<string>}
 */
export async function encryptJARRequestObject(signedJWS, recipientPublicJWK, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const innerJWS = validateInnerSignedJWS(signedJWS);
  assertPublicJWKOnly(recipientPublicJWK);

  const enc = String(options.enc || JWE_ENC_A256GCM).trim();
  if (enc !== JWE_ENC_A256GCM) {
    throw new Error(`Unsupported JWE content encryption "${enc}"; only A256GCM is supported`);
  }

  let alg = String(options.alg || recipientPublicJWK.alg || '').trim();
  if (!alg) {
    alg = recipientPublicJWK.kty === 'RSA' ? JWE_ALG_RSA_OAEP_256 : JWE_ALG_ECDH_ES_A256KW;
  }
  if (recipientPublicJWK.alg && recipientPublicJWK.alg !== alg) {
    throw new Error(`Recipient JWK is pinned to alg "${recipientPublicJWK.alg}", got "${alg}"`);
  }

  const cty = String(options.cty || 'oauth-authz-req+jwt').trim();
  const ctyNorm = cty.toLowerCase().replace(/^application\//, '');
  if (ctyNorm !== 'jwt' && ctyNorm !== 'oauth-authz-req+jwt') {
    throw new Error(`Invalid JAR JWE cty "${cty}"`);
  }

  const kid = String(options.kid || recipientPublicJWK.kid || (await computeAnyJWKThumbprint(recipientPublicJWK, cryptoObj))).trim();
  const apuBytes = options.apu ? toUint8Array(options.apu) : new Uint8Array(0);
  const apvBytes = options.apv ? toUint8Array(options.apv) : new Uint8Array(0);

  const protectedHeader = {
    alg,
    enc,
    kid,
    typ: String(options.typ || 'oauth-authz-req+jwt'),
    cty,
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
    const wrapped = await cryptoObj.subtle.encrypt({ name: 'RSA-OAEP' }, rsaPub, cekBytes);
    encryptedKeyBytes = new Uint8Array(wrapped);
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
      const ephem = await cryptoObj.subtle.generateKey(
        { name: 'ECDH', namedCurve: 'P-256' },
        true,
        ['deriveBits'],
      );
      const epkFull = await cryptoObj.subtle.exportKey('jwk', ephem.publicKey);
      protectedHeader.epk = { kty: 'EC', crv: 'P-256', x: epkFull.x, y: epkFull.y };
      const bits = await cryptoObj.subtle.deriveBits(
        { name: 'ECDH', public: recipPub },
        ephem.privateKey,
        256,
      );
      sharedZ = new Uint8Array(bits);
    } else if (recipientPublicJWK.kty === 'OKP' && recipientPublicJWK.crv === 'X25519') {
      const recipPub = await cryptoObj.subtle.importKey(
        'jwk',
        sanitizePublicJWK(recipientPublicJWK),
        { name: 'X25519' },
        false,
        [],
      );
      const ephem = await cryptoObj.subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
      const epkFull = await cryptoObj.subtle.exportKey('jwk', ephem.publicKey);
      protectedHeader.epk = { kty: 'OKP', crv: 'X25519', x: epkFull.x };
      const bits = await cryptoObj.subtle.deriveBits(
        { name: 'X25519', public: recipPub },
        ephem.privateKey,
        256,
      );
      sharedZ = new Uint8Array(bits);
    } else {
      throw new Error(`${alg} requires a P-256 EC or X25519 OKP public JWK`);
    }

    if (alg === JWE_ALG_ECDH_ES) {
      cekBytes = await concatKDFSHA256(sharedZ, enc, apuBytes, apvBytes, 256, cryptoObj);
      encryptedKeyBytes = new Uint8Array(0);
    } else {
      const kekBytes = await concatKDFSHA256(sharedZ, JWE_ALG_ECDH_ES_A256KW, apuBytes, apvBytes, 256, cryptoObj);
      cekBytes = cryptoObj.getRandomValues(new Uint8Array(32));
      const kwKey = await cryptoObj.subtle.importKey('raw', kekBytes, { name: 'AES-KW' }, false, ['wrapKey']);
      const cekCryptoKey = await cryptoObj.subtle.importKey('raw', cekBytes, { name: 'AES-GCM' }, true, ['encrypt']);
      const wrapped = await cryptoObj.subtle.wrapKey('raw', cekCryptoKey, kwKey, { name: 'AES-KW' });
      encryptedKeyBytes = new Uint8Array(wrapped);
    }
  } else {
    throw new Error(`Unsupported JWE key management alg "${alg}"`);
  }

  const protectedB64 = bytesToBase64URL(encodeUTF8(JSON.stringify(protectedHeader)));
  const aad = encodeUTF8(protectedB64);
  const iv = cryptoObj.getRandomValues(new Uint8Array(12));

  const gcmKey = await cryptoObj.subtle.importKey('raw', cekBytes, { name: 'AES-GCM' }, false, ['encrypt']);
  const sealedBuf = await cryptoObj.subtle.encrypt(
    { name: 'AES-GCM', iv, additionalData: aad, tagLength: 128 },
    gcmKey,
    encodeUTF8(innerJWS),
  );
  const sealed = new Uint8Array(sealedBuf);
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
    throw new Error('Encrypted JAR compact JWE exceeds 64 KiB limit');
  }
  return compact;
}

/**
 * Decrypts a 5-part Compact JWE carrying a signed RFC 9101 JAR Request Object using WebCrypto.
 * Enforces <= 64 KiB size, `A256GCM`, `cty` (`JWT` or `oauth-authz-req+jwt`), and 3-part inner JWS.
 *
 * @param {string} compactJWE
 * @param {CryptoKey | JsonWebKey} recipientPrivateKeyOrJWK
 * @param {object} [options]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<{ innerJWS: string, header: Record<string, unknown> }>}
 */
export async function decryptJARRequestObject(compactJWE, recipientPrivateKeyOrJWK, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const trimmed = String(compactJWE || '').trim();
  if (!trimmed || trimmed.length > MAX_COMPACT_JWE_BYTES || /\s/.test(trimmed)) {
    throw new Error('Invalid or oversized compact JWE');
  }
  const parts = trimmed.split('.');
  if (parts.length !== 5 || !parts[0] || !parts[2] || !parts[3] || !parts[4]) {
    throw new Error('Compact JWE must contain 5 base64url segments');
  }

  const header = JSON.parse(decodeUTF8(base64URLToBytes(parts[0])));
  if (Array.isArray(header.crit) && header.crit.length > 0) {
    throw new Error('Unsupported critical JWE header extension');
  }
  if (header.enc !== JWE_ENC_A256GCM) {
    throw new Error(`Unsupported JWE enc "${header.enc}"`);
  }
  const ctyNorm = String(header.cty || '').trim().toLowerCase().replace(/^application\//, '');
  if (ctyNorm !== 'jwt' && ctyNorm !== 'oauth-authz-req+jwt') {
    throw new Error('Encrypted JAR requires cty "JWT" or "oauth-authz-req+jwt"');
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
    if (encryptedKey.byteLength < 256 || header.epk) {
      throw new Error('Invalid RSA-OAEP-256 JWE key parameters');
    }
    const rsaPriv = recipientPrivateKeyOrJWK instanceof CryptoKey
      ? recipientPrivateKeyOrJWK
      : await cryptoObj.subtle.importKey(
        'jwk',
        recipientPrivateKeyOrJWK,
        { name: 'RSA-OAEP', hash: 'SHA-256' },
        false,
        ['decrypt'],
      );
    const cekBuf = await cryptoObj.subtle.decrypt({ name: 'RSA-OAEP' }, rsaPriv, encryptedKey);
    const cek = new Uint8Array(cekBuf);
    if (cek.byteLength !== 32) throw new Error('Invalid CEK length');
    gcmKey = await cryptoObj.subtle.importKey('raw', cek, { name: 'AES-GCM' }, false, ['decrypt']);
  } else if (header.alg === JWE_ALG_ECDH_ES || header.alg === JWE_ALG_ECDH_ES_A256KW) {
    if (!header.epk || typeof header.epk !== 'object') {
      throw new Error('Missing epk header in ECDH JWE');
    }
    assertPublicJWKOnly(header.epk);
    let sharedZ;
    if (header.epk.kty === 'EC' && header.epk.crv === 'P-256') {
      const epkKey = await cryptoObj.subtle.importKey(
        'jwk',
        sanitizePublicJWK(header.epk),
        { name: 'ECDH', namedCurve: 'P-256' },
        false,
        [],
      );
      const privKey = recipientPrivateKeyOrJWK instanceof CryptoKey
        ? recipientPrivateKeyOrJWK
        : await cryptoObj.subtle.importKey(
          'jwk',
          recipientPrivateKeyOrJWK,
          { name: 'ECDH', namedCurve: 'P-256' },
          false,
          ['deriveBits'],
        );
      sharedZ = new Uint8Array(
        await cryptoObj.subtle.deriveBits({ name: 'ECDH', public: epkKey }, privKey, 256),
      );
    } else if (header.epk.kty === 'OKP' && header.epk.crv === 'X25519') {
      const epkKey = await cryptoObj.subtle.importKey(
        'jwk',
        sanitizePublicJWK(header.epk),
        { name: 'X25519' },
        false,
        [],
      );
      const privKey = recipientPrivateKeyOrJWK instanceof CryptoKey
        ? recipientPrivateKeyOrJWK
        : await cryptoObj.subtle.importKey(
          'jwk',
          recipientPrivateKeyOrJWK,
          { name: 'X25519' },
          false,
          ['deriveBits'],
        );
      sharedZ = new Uint8Array(
        await cryptoObj.subtle.deriveBits({ name: 'X25519', public: epkKey }, privKey, 256),
      );
    } else {
      throw new Error('Unsupported epk curve');
    }

    if (header.alg === JWE_ALG_ECDH_ES) {
      if (encryptedKey.byteLength !== 0) throw new Error('ECDH-ES must have empty encryptedKey');
      const cek = await concatKDFSHA256(sharedZ, header.enc, apu, apv, 256, cryptoObj);
      gcmKey = await cryptoObj.subtle.importKey('raw', cek, { name: 'AES-GCM' }, false, ['decrypt']);
    } else {
      if (encryptedKey.byteLength !== 40) throw new Error('ECDH-ES+A256KW requires 40-byte wrapped key');
      const kek = await concatKDFSHA256(sharedZ, JWE_ALG_ECDH_ES_A256KW, apu, apv, 256, cryptoObj);
      const kwKey = await cryptoObj.subtle.importKey('raw', kek, { name: 'AES-KW' }, false, ['unwrapKey']);
      gcmKey = await cryptoObj.subtle.unwrapKey(
        'raw',
        encryptedKey,
        kwKey,
        { name: 'AES-KW' },
        { name: 'AES-GCM' },
        false,
        ['decrypt'],
      );
    }
  } else {
    throw new Error(`Unsupported or forbidden JWE alg "${header.alg}"`);
  }

  const sealed = concatBytes(ciphertext, tag);
  const plainBuf = await cryptoObj.subtle.decrypt(
    { name: 'AES-GCM', iv, additionalData: encodeUTF8(parts[0]), tagLength: 128 },
    gcmKey,
    sealed,
  );
  const innerJWS = validateInnerSignedJWS(decodeUTF8(new Uint8Array(plainBuf)));
  return { innerJWS, header };
}

// ============================================================================
// RFC 9901 Selective-Disclosure JWT (SD-JWT) & OpenID4VCI Proof JWT
// ============================================================================

async function sha256ASCIIBase64URL(ascii, cryptoObj) {
  const dig = await cryptoObj.subtle.digest('SHA-256', encodeUTF8(ascii));
  return bytesToBase64URL(new Uint8Array(dig));
}

async function importSigningPrivateKey(privateKeyOrJWK, alg, cryptoObj) {
  if (privateKeyOrJWK instanceof CryptoKey) return privateKeyOrJWK;
  if (!privateKeyOrJWK || typeof privateKeyOrJWK !== 'object') {
    throw new Error('Signing private key must be a CryptoKey or JWK');
  }
  if (alg === 'ES256') {
    return cryptoObj.subtle.importKey('jwk', privateKeyOrJWK, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign']);
  }
  if (alg === 'RS256') {
    return cryptoObj.subtle.importKey(
      'jwk',
      privateKeyOrJWK,
      { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' },
      false,
      ['sign'],
    );
  }
  if (alg === 'EdDSA') {
    return cryptoObj.subtle.importKey('jwk', privateKeyOrJWK, { name: 'Ed25519' }, false, ['sign']);
  }
  throw new Error(`Unsupported asymmetric JWS alg "${alg}"`);
}

async function signCompactJWS(header, payload, privateKeyOrJWK, alg, cryptoObj) {
  const key = await importSigningPrivateKey(privateKeyOrJWK, alg, cryptoObj);
  const hB64 = bytesToBase64URL(encodeUTF8(JSON.stringify(header)));
  const pB64 = bytesToBase64URL(encodeUTF8(JSON.stringify(payload)));
  const signingInput = `${hB64}.${pB64}`;
  const data = encodeUTF8(signingInput);

  let sigBuf;
  if (alg === 'ES256') {
    sigBuf = await cryptoObj.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, key, data);
  } else if (alg === 'RS256') {
    sigBuf = await cryptoObj.subtle.sign({ name: 'RSASSA-PKCS1-v1_5' }, key, data);
  } else if (alg === 'EdDSA') {
    sigBuf = await cryptoObj.subtle.sign({ name: 'Ed25519' }, key, data);
  } else {
    throw new Error(`Unsupported signing algorithm "${alg}"`);
  }
  return `${signingInput}.${bytesToBase64URL(new Uint8Array(sigBuf))}`;
}

function collectPlaceholderDigests(val, targetSet) {
  if (!Array.isArray(val)) return;
  for (const elem of val) {
    if (elem && typeof elem === 'object' && !Array.isArray(elem)) {
      const keys = Object.keys(elem);
      if (keys.length === 1 && keys[0] === '...' && typeof elem['...'] === 'string') {
        targetSet.add(elem['...']);
      }
    }
  }
}

/**
 * Parses a compact RFC 9901 SD-JWT (`<issuer-jwt>~<d1>~...~[<kb-jwt>]`), decoding its
 * issuer header, payload, salted disclosures, SHA-256 digests, and optional trailing `kb+jwt`.
 *
 * @param {string} sdjwt
 * @param {object} [options]
 * @param {Crypto} [options.crypto]
 */
export async function parseSDJWT(sdjwt, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const trimmed = String(sdjwt || '').trim();
  if (!trimmed || trimmed.length > MAX_SDJWT_BYTES || /\s/.test(trimmed)) {
    throw new Error('Invalid or oversized SD-JWT');
  }
  const segments = trimmed.split('~');
  if (segments.length < 2 || !segments[0]) {
    throw new Error('SD-JWT must contain at least "<issuer-jwt>~"');
  }

  const issuerJWT = segments[0];
  const jwtParts = issuerJWT.split('.');
  if (jwtParts.length !== 3 || !jwtParts[0] || !jwtParts[1] || !jwtParts[2]) {
    throw new Error('Malformed SD-JWT issuer JWS');
  }

  const header = JSON.parse(decodeUTF8(base64URLToBytes(jwtParts[0])));
  const payload = JSON.parse(decodeUTF8(base64URLToBytes(jwtParts[1])));
  const kbJWT = segments[segments.length - 1] || '';
  const rawDisclosures = segments.slice(1, -1);

  const disclosures = [];
  for (const raw of rawDisclosures) {
    if (!raw) throw new Error('Empty disclosure segment in SD-JWT');
    const arr = JSON.parse(decodeUTF8(base64URLToBytes(raw)));
    if (!Array.isArray(arr) || (arr.length !== 2 && arr.length !== 3) || typeof arr[0] !== 'string' || !arr[0]) {
      throw new Error('Malformed RFC 9901 disclosure array');
    }
    const digest = await sha256ASCIIBase64URL(raw, cryptoObj);
    if (arr.length === 3) {
      if (typeof arr[1] !== 'string' || !arr[1]) {
        throw new Error('Malformed object-property disclosure claim name');
      }
      disclosures.push({
        raw,
        digest,
        salt: arr[0],
        claimName: arr[1],
        value: arr[2],
        isArrayElement: false,
      });
    } else {
      disclosures.push({
        raw,
        digest,
        salt: arr[0],
        claimName: null,
        value: arr[1],
        isArrayElement: true,
      });
    }
  }

  return {
    issuerJWT,
    header,
    payload,
    disclosures,
    kbJWT,
  };
}

/**
 * Selects only the RFC 9901 disclosures matching `claimNames` (plus any selectively disclosable
 * array elements inside selected array claims), returning `<issuer-jwt>~<selected_d1>~...~`.
 *
 * @param {string} sdjwt
 * @param {string[]} claimNames
 * @param {object} [options]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<string>}
 */
export async function selectSDJWTDisclosures(sdjwt, claimNames = [], options = {}) {
  const parsed = await parseSDJWT(sdjwt, options);
  const wanted = new Set(
    (Array.isArray(claimNames) ? claimNames : [])
      .map((n) => String(n || '').trim())
      .filter(Boolean),
  );

  const wantedElementDigests = new Set();
  for (const [k, v] of Object.entries(parsed.payload || {})) {
    if (wanted.has(k)) {
      collectPlaceholderDigests(v, wantedElementDigests);
    }
  }
  for (const d of parsed.disclosures) {
    if (!d.isArrayElement && wanted.has(d.claimName)) {
      collectPlaceholderDigests(d.value, wantedElementDigests);
    }
  }

  const selectedRaw = parsed.disclosures
    .filter((d) => (!d.isArrayElement && wanted.has(d.claimName)) || (d.isArrayElement && wantedElementDigests.has(d.digest)))
    .map((d) => d.raw);

  return selectedRaw.length > 0
    ? `${parsed.issuerJWT}~${selectedRaw.join('~')}~`
    : `${parsed.issuerJWT}~`;
}

/**
 * Creates an RFC 9901 Key-Bound SD-JWT presentation (`<issuer-jwt>~<disclosures>~<kb-jwt>`)
 * computing `sd_hash = base64url(SHA256(ASCII("<issuer-jwt>~<selected_d1>~...~")))` and signing
 * `typ: "kb+jwt"` for verification by Go `auth.VerifySDJWTPresentation`.
 *
 * @param {string} sdjwt
 * @param {object} options
 * @param {string[]} [options.claimNames] - Optional subset of claim names to disclose; if omitted, keeps all disclosures in `sdjwt`.
 * @param {CryptoKey | JsonWebKey} options.holderPrivateKey
 * @param {'ES256'|'RS256'|'EdDSA'} [options.holderAlg]
 * @param {string} options.aud
 * @param {string} options.nonce
 * @param {number} [options.iat]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<string>}
 */
export async function createSDJWTPresentation(sdjwt, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const holderAlg = String(options.holderAlg || 'ES256').trim();
  const aud = String(options.aud || '').trim();
  const nonce = String(options.nonce || '').trim();
  if (!options.holderPrivateKey) {
    throw new Error('createSDJWTPresentation requires holderPrivateKey');
  }
  if (!aud || !nonce) {
    throw new Error('createSDJWTPresentation requires non-empty aud and nonce');
  }

  let baseSDJWT;
  if (Array.isArray(options.claimNames)) {
    baseSDJWT = await selectSDJWTDisclosures(sdjwt, options.claimNames, { crypto: cryptoObj });
  } else {
    const parsed = await parseSDJWT(sdjwt, { crypto: cryptoObj });
    if (parsed.kbJWT) {
      throw new Error('SD-JWT already contains a trailing Key-Binding JWT');
    }
    baseSDJWT = parsed.disclosures.length > 0
      ? `${parsed.issuerJWT}~${parsed.disclosures.map((d) => d.raw).join('~')}~`
      : `${parsed.issuerJWT}~`;
  }

  const sdHash = await sha256ASCIIBase64URL(baseSDJWT, cryptoObj);
  const iat = typeof options.iat === 'number' ? Math.floor(options.iat) : Math.floor(Date.now() / 1000);

  const kbJWT = await signCompactJWS(
    { alg: holderAlg, typ: SDJWT_KB_TYP },
    { iat, aud, nonce, sd_hash: sdHash },
    options.holderPrivateKey,
    holderAlg,
    cryptoObj,
  );
  return `${baseSDJWT}${kbJWT}`;
}

/**
 * Builds and signs an OpenID4VCI Proof JWT (`typ: "openid4vci-proof+jwt"`) binding `c_nonce`
 * and `aud` to the holder's public JWK for `POST /oauth/credential`.
 *
 * @param {object} options
 * @param {CryptoKey | JsonWebKey} options.holderPrivateKey
 * @param {JsonWebKey} options.holderPublicJWK
 * @param {'ES256'|'RS256'|'EdDSA'} [options.holderAlg]
 * @param {string} options.aud
 * @param {string} options.nonce
 * @param {string} [options.clientId]
 * @param {number} [options.iat]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<string>}
 */
export async function buildOpenID4VCIProofJWT(options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const holderAlg = String(options.holderAlg || 'ES256').trim();
  const aud = String(options.aud || options.credentialIssuer || '').trim();
  const nonce = String(options.nonce || '').trim();
  if (!options.holderPrivateKey || !options.holderPublicJWK) {
    throw new Error('buildOpenID4VCIProofJWT requires holderPrivateKey and holderPublicJWK');
  }
  if (!aud || !nonce) {
    throw new Error('buildOpenID4VCIProofJWT requires aud (credential_issuer) and nonce (c_nonce)');
  }

  const jwk = sanitizePublicJWK(options.holderPublicJWK);
  const iat = typeof options.iat === 'number' ? Math.floor(options.iat) : Math.floor(Date.now() / 1000);
  const payload = { aud, iat, nonce };
  if (options.clientId) {
    payload.iss = String(options.clientId).trim();
  }

  return signCompactJWS(
    { typ: OPENID4VCI_PROOF_TYP, alg: holderAlg, jwk },
    payload,
    options.holderPrivateKey,
    holderAlg,
    cryptoObj,
  );
}

// ============================================================================
// WebAuthn Level 3 `prf` Extension & Passkey Conditional UI
// ============================================================================

/**
 * Computes `SHA-256("WebAuthn PRF\x00" || domainInput)` per WebAuthn Level 3 §10.1.4,
 * matching Go `auth.ComputeWebAuthnPRFSalt` byte-for-byte.
 *
 * @param {string | Uint8Array | ArrayBuffer} input
 * @param {object} [options]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<Uint8Array>}
 */
export async function computeWebAuthnPRFSalt(input, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const domainBytes = typeof input === 'string' ? encodeUTF8(input) : toUint8Array(input);
  const combined = concatBytes(WEBAUTHN_PRF_DOMAIN_PREFIX, domainBytes);
  const dig = await cryptoObj.subtle.digest('SHA-256', combined);
  return new Uint8Array(dig);
}

/**
 * Derives `byteLength` bytes of symmetric key material from a 32-byte WebAuthn PRF output
 * using RFC 5869 HKDF-SHA-256 (`crypto.subtle`), matching Go `auth.DeriveWebAuthnPRFKey`.
 *
 * @param {Uint8Array | ArrayBuffer | string} prfOutputBytes
 * @param {string} info
 * @param {number} [byteLength]
 * @param {object} [options]
 * @param {Crypto} [options.crypto]
 * @returns {Promise<Uint8Array>}
 */
export async function deriveWebAuthnPRFKey(prfOutputBytes, info, byteLength = 32, options = {}) {
  const cryptoObj = resolveCrypto(options.crypto);
  const ikm = toUint8Array(prfOutputBytes);
  if (ikm.byteLength < 32) {
    throw new Error('WebAuthn PRF output must be at least 32 bytes');
  }
  if (!Number.isInteger(byteLength) || byteLength <= 0 || byteLength > 255 * 32) {
    throw new Error(`Invalid HKDF output byteLength: ${byteLength}`);
  }
  const baseKey = await cryptoObj.subtle.importKey('raw', ikm, 'HKDF', false, ['deriveBits']);
  const bits = await cryptoObj.subtle.deriveBits(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: new Uint8Array(0),
      info: encodeUTF8(info || ''),
    },
    baseKey,
    byteLength * 8,
  );
  return new Uint8Array(bits);
}

/**
 * Constructs WebAuthn Level 3 `extensions.prf` inputs (`{ prf: { eval, evalByCredential } }`).
 *
 * @param {object} [options]
 * @param {Uint8Array | ArrayBuffer | string} [options.firstSalt]
 * @param {Uint8Array | ArrayBuffer | string} [options.secondSalt]
 * @param {Record<string, { first: Uint8Array | ArrayBuffer | string, second?: Uint8Array | ArrayBuffer | string }>} [options.evalByCredential]
 * @param {boolean} [options.asJSON] - When true, emits base64url strings instead of Uint8Array buffers.
 */
export function buildPRFExtensionInputs({ firstSalt, secondSalt, evalByCredential, asJSON = false } = {}) {
  if (secondSalt !== undefined && firstSalt === undefined) {
    throw new Error('WebAuthn PRF secondSalt requires firstSalt');
  }
  const encodeVal = (v) => {
    const u8 = toUint8Array(v);
    return asJSON ? bytesToBase64URL(u8) : u8;
  };

  const prf = {};
  if (firstSalt !== undefined) {
    prf.eval = { first: encodeVal(firstSalt) };
    if (secondSalt !== undefined) {
      prf.eval.second = encodeVal(secondSalt);
    }
  }
  if (evalByCredential && typeof evalByCredential === 'object') {
    prf.evalByCredential = {};
    for (const [credId, vals] of Object.entries(evalByCredential)) {
      if (!vals || vals.first === undefined) {
        throw new Error(`evalByCredential["${credId}"] requires first salt`);
      }
      const entry = { first: encodeVal(vals.first) };
      if (vals.second !== undefined) {
        entry.second = encodeVal(vals.second);
      }
      prf.evalByCredential[credId] = entry;
    }
  }
  return { prf };
}

/**
 * Extracts validated `{ enabled, first, second }` PRF outputs from a WebAuthn credential or JSON payload.
 * @param {any} credentialOrJSON
 */
export function extractPRFExtensionResults(credentialOrJSON) {
  if (!credentialOrJSON) return null;
  const ext = typeof credentialOrJSON.getClientExtensionResults === 'function'
    ? credentialOrJSON.getClientExtensionResults()
    : credentialOrJSON.clientExtensionResults;
  if (!ext || !ext.prf) return null;

  const rawFirst = ext.prf.results?.first ?? ext.prf.first;
  const rawSecond = ext.prf.results?.second ?? ext.prf.second;
  const first = rawFirst !== undefined ? toUint8Array(rawFirst) : undefined;
  const second = rawSecond !== undefined ? toUint8Array(rawSecond) : undefined;
  const enabled = typeof ext.prf.enabled === 'boolean' ? ext.prf.enabled : Boolean(first && first.byteLength === 32);

  return { enabled, first, second };
}

/**
 * Checks whether autofill-assisted Passkey Conditional UI (`mediation: "conditional"`) is supported.
 * @param {any} [pkc]
 * @returns {Promise<boolean>}
 */
export async function isPasskeyConditionalUIAvailable(pkc = globalThis.PublicKeyCredential) {
  if (!pkc) return false;
  if (typeof pkc.getClientCapabilities === 'function') {
    try {
      const caps = await pkc.getClientCapabilities();
      if (caps && typeof caps.conditionalGet === 'boolean') {
        return caps.conditionalGet;
      }
    } catch {
      // Fall through to isConditionalMediationAvailable.
    }
  }
  if (typeof pkc.isConditionalMediationAvailable === 'function') {
    try {
      return Boolean(await pkc.isConditionalMediationAvailable());
    } catch {
      return false;
    }
  }
  return false;
}

function convertExtensionsJSONToBinary(extensions) {
  if (!extensions || typeof extensions !== 'object') return undefined;
  const out = structuredClone(extensions);
  if (out.prf && typeof out.prf === 'object') {
    if (out.prf.eval && typeof out.prf.eval === 'object') {
      if (out.prf.eval.first !== undefined) out.prf.eval.first = toUint8Array(out.prf.eval.first);
      if (out.prf.eval.second !== undefined) out.prf.eval.second = toUint8Array(out.prf.eval.second);
    }
    if (out.prf.evalByCredential && typeof out.prf.evalByCredential === 'object') {
      for (const [credId, vals] of Object.entries(out.prf.evalByCredential)) {
        if (vals && typeof vals === 'object') {
          const converted = { ...vals };
          if (converted.first !== undefined) converted.first = toUint8Array(converted.first);
          if (converted.second !== undefined) converted.second = toUint8Array(converted.second);
          out.prf.evalByCredential[credId] = converted;
        }
      }
    }
  }
  return out;
}

/**
 * Normalizes a server Conditional UI response (`{ mediation: 'conditional', publicKey }` or flat
 * `PublicKeyCredentialRequestOptionsJSON`) into a `CredentialRequestOptions` object ready for
 * `navigator.credentials.get(...)`, ensuring `allowCredentials` is omitted and binary fields are decoded.
 *
 * @param {Record<string, any>} optionsJSON
 * @param {object} [opts]
 * @param {AbortSignal} [opts.signal]
 */
export function prepareConditionalPasskeyRequestOptions(optionsJSON, opts = {}) {
  if (!optionsJSON || typeof optionsJSON !== 'object') {
    throw new TypeError('prepareConditionalPasskeyRequestOptions requires an options object');
  }
  const rawPK = optionsJSON.publicKey && typeof optionsJSON.publicKey === 'object'
    ? optionsJSON.publicKey
    : optionsJSON;

  const publicKey = {
    challenge: toUint8Array(rawPK.challenge),
    rpId: rawPK.rpId,
    timeout: rawPK.timeout ?? 60000,
    userVerification: rawPK.userVerification || 'preferred',
  };
  // Deliberately omit allowCredentials so browser autofill discovers resident passkeys.
  if (rawPK.extensions) {
    publicKey.extensions = convertExtensionsJSONToBinary(rawPK.extensions);
  }

  const out = {
    mediation: 'conditional',
    publicKey,
  };
  if (opts.signal) {
    out.signal = opts.signal;
  }
  return out;
}
