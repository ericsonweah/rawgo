'use strict';

/**
 * Zero-dependency RFC 9449 DPoP (Demonstrating Proof-of-Possession) & RFC 7638 JWK Thumbprint
 * browser/isomorphic WebCrypto client (@rawgo/frontend/auth).
 */

import { bytesToBase64URL, base64URLToBytes } from './passkeys.js';

const FORBIDDEN_PRIVATE_JWK_FIELDS = Object.freeze([
  'd',
  'p',
  'q',
  'dp',
  'dq',
  'qi',
  'oth',
  'k',
]);

const BASE64URL_RE = /^[A-Za-z0-9_-]+$/;

function resolveCrypto(cryptoOverride) {
  const cryptoObj = cryptoOverride || globalThis.crypto;
  if (!cryptoObj || !cryptoObj.subtle) {
    throw new Error('WebCrypto subtle API (globalThis.crypto.subtle) is required for DPoP');
  }
  return cryptoObj;
}

function resolveSubtle(subtleOverride, cryptoOverride) {
  if (subtleOverride) return subtleOverride;
  return resolveCrypto(cryptoOverride).subtle;
}

function assertValidBase64URLField(value, fieldName) {
  if (typeof value !== 'string' || value.length === 0 || !BASE64URL_RE.test(value)) {
    throw new Error(`Invalid JWK "${fieldName}": expected non-empty unpadded base64url string`);
  }
  const decoded = base64URLToBytes(value);
  if (!decoded || decoded.byteLength === 0) {
    throw new Error(`Invalid JWK "${fieldName}": decoded value is empty`);
  }
}

function assertNoPrivateJWKFields(jwk) {
  if (!jwk || typeof jwk !== 'object' || Array.isArray(jwk)) {
    throw new Error('Invalid JWK: expected JSON object');
  }
  for (const field of FORBIDDEN_PRIVATE_JWK_FIELDS) {
    if (Object.prototype.hasOwnProperty.call(jwk, field) && jwk[field] !== undefined) {
      throw new Error(`JWK must not contain private or symmetric key member "${field}"`);
    }
  }
}

function encodeUTF8(str) {
  return new TextEncoder().encode(String(str));
}

function encodeJSONBase64URL(obj) {
  return bytesToBase64URL(encodeUTF8(JSON.stringify(obj)));
}

/**
 * Computes the exact RFC 7638 base64url(SHA-256) JWK Thumbprint over lexicographically
 * ordered required public members ("crv","kty","x","y" for EC; "e","kty","n" for RSA).
 */
export async function computeJWKThumbprintSHA256(publicJwk, options = {}) {
  assertNoPrivateJWKFields(publicJwk);
  const subtle = resolveSubtle(options.subtle, options.crypto);

  const kty = publicJwk.kty;
  let canonicalJSON;
  if (kty === 'EC') {
    if (typeof publicJwk.crv !== 'string' || publicJwk.crv.length === 0) {
      throw new Error('Invalid EC JWK: missing "crv"');
    }
    assertValidBase64URLField(publicJwk.x, 'x');
    assertValidBase64URLField(publicJwk.y, 'y');
    canonicalJSON = JSON.stringify({
      crv: publicJwk.crv,
      kty: 'EC',
      x: publicJwk.x,
      y: publicJwk.y,
    });
  } else if (kty === 'RSA') {
    assertValidBase64URLField(publicJwk.e, 'e');
    assertValidBase64URLField(publicJwk.n, 'n');
    canonicalJSON = JSON.stringify({
      e: publicJwk.e,
      kty: 'RSA',
      n: publicJwk.n,
    });
  } else {
    throw new Error(`Unsupported JWK "kty" for thumbprint: ${String(kty)}`);
  }

  const digest = await subtle.digest('SHA-256', encodeUTF8(canonicalJSON));
  return bytesToBase64URL(new Uint8Array(digest));
}

/**
 * Computes RFC 9449 §4.2 access token hash: base64url(SHA-256(ascii(accessToken))).
 */
export async function computeDPoPATH(accessToken, options = {}) {
  if (typeof accessToken !== 'string' || accessToken.length === 0) {
    throw new Error('Access token must be a non-empty string to compute DPoP ath');
  }
  const subtle = resolveSubtle(options.subtle, options.crypto);
  const digest = await subtle.digest('SHA-256', encodeUTF8(accessToken));
  return bytesToBase64URL(new Uint8Array(digest));
}

/**
 * Normalizes an HTTP target URI per RFC 9449 §4.2 (scheme + authority + path,
 * stripping query and fragment components and canonicalizing default ports).
 */
export function normalizeDPoPHTU(rawUrl, baseOrigin) {
  if (!rawUrl && rawUrl !== '') {
    throw new Error('DPoP target URL is required');
  }
  const fallbackBase = baseOrigin || globalThis.location?.origin || undefined;
  let parsed;
  try {
    parsed = fallbackBase ? new URL(String(rawUrl), fallbackBase) : new URL(String(rawUrl));
  } catch (err) {
    throw new Error(`Invalid DPoP target URL: ${String(rawUrl)}`, { cause: err });
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error(`Unsupported DPoP URL scheme: ${parsed.protocol}`);
  }
  if (parsed.username || parsed.password) {
    throw new Error('DPoP target URL must not include userinfo credentials');
  }
  const path = parsed.pathname || '/';
  return `${parsed.origin}${path}`;
}

/**
 * Generates an ECDSA P-256 keypair via WebCrypto (non-extractable private key by default)
 * and exports its sanitized public JWK { kty: 'EC', crv: 'P-256', x, y } and RFC 7638 jkt.
 */
export async function generateDPoPKeyPair({ extractable = false, crypto: cryptoOverride } = {}) {
  const cryptoObj = resolveCrypto(cryptoOverride);
  const subtle = cryptoObj.subtle;

  const keyPair = await subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    Boolean(extractable),
    ['sign', 'verify']
  );

  const exported = await subtle.exportKey('jwk', keyPair.publicKey);
  const publicJwk = Object.freeze({
    kty: 'EC',
    crv: 'P-256',
    x: exported.x,
    y: exported.y,
  });
  const jkt = await computeJWKThumbprintSHA256(publicJwk, { subtle });

  return {
    privateKey: keyPair.privateKey,
    publicKey: keyPair.publicKey,
    publicJwk,
    jkt,
  };
}

function extractOriginKey(urlOrOrigin, baseOrigin) {
  const fallbackBase = baseOrigin || globalThis.location?.origin || undefined;
  const parsed = fallbackBase
    ? new URL(String(urlOrOrigin), fallbackBase)
    : new URL(String(urlOrOrigin));
  return parsed.origin;
}

function generateRandomJTI(cryptoObj) {
  const bytes = new Uint8Array(16);
  cryptoObj.getRandomValues(bytes);
  return bytesToBase64URL(bytes);
}

/**
 * Browser/isomorphic RFC 9449 DPoP client managing an ECDSA P-256 keypair, per-origin
 * DPoP-Nonce cache, compact dpop+jwt proof generation, and automatic single-retry on
 * 400/401 DPoP-Nonce server challenges.
 */
export class DPoPClient {
  constructor(options = {}) {
    this.crypto = resolveCrypto(options.crypto);
    this.fetchImpl = options.fetch || globalThis.fetch?.bind(globalThis);
    this.baseOrigin = options.baseOrigin || '';
    this.extractable = Boolean(options.extractable);
    this.accessToken = options.accessToken ?? null;
    this.maxCachedOrigins = Number(options.maxCachedOrigins) > 0 ? Number(options.maxCachedOrigins) : 128;

    this._keyPair = options.keyPair || null;
    this._keyPairPromise = null;
    this._nonces = new Map();
  }

  setAccessToken(accessToken) {
    this.accessToken = accessToken ?? null;
  }

  async ensureKeyPair() {
    if (this._keyPair) {
      if (!this._keyPair.publicJwk) {
        const exported = await this.crypto.subtle.exportKey('jwk', this._keyPair.publicKey);
        this._keyPair.publicJwk = Object.freeze({
          kty: 'EC',
          crv: 'P-256',
          x: exported.x,
          y: exported.y,
        });
      }
      if (!this._keyPair.jkt) {
        this._keyPair.jkt = await computeJWKThumbprintSHA256(this._keyPair.publicJwk, {
          crypto: this.crypto,
        });
      }
      return this._keyPair;
    }
    if (!this._keyPairPromise) {
      this._keyPairPromise = generateDPoPKeyPair({
        extractable: this.extractable,
        crypto: this.crypto,
      }).then((kp) => {
        this._keyPair = kp;
        return kp;
      });
    }
    return this._keyPairPromise;
  }

  async getPublicJWK() {
    const kp = await this.ensureKeyPair();
    return kp.publicJwk;
  }

  async getThumbprint() {
    const kp = await this.ensureKeyPair();
    return kp.jkt;
  }

  getNonce(urlOrOrigin) {
    try {
      const origin = extractOriginKey(urlOrOrigin, this.baseOrigin);
      return this._nonces.get(origin) || '';
    } catch {
      return '';
    }
  }

  setNonce(urlOrOrigin, nonce) {
    const trimmed = String(nonce || '').trim();
    if (!trimmed) return;
    const origin = extractOriginKey(urlOrOrigin, this.baseOrigin);
    if (this._nonces.has(origin)) {
      this._nonces.delete(origin);
    } else if (this._nonces.size >= this.maxCachedOrigins) {
      const oldestKey = this._nonces.keys().next().value;
      if (oldestKey !== undefined) {
        this._nonces.delete(oldestKey);
      }
    }
    this._nonces.set(origin, trimmed);
  }

  clearNonces() {
    this._nonces.clear();
  }

  async createProof({ method = 'GET', url, accessToken, nonce, iat, jti } = {}) {
    const kp = await this.ensureKeyPair();
    const htm = String(method || 'GET').trim().toUpperCase();
    if (!htm) {
      throw new Error('DPoP HTTP method (htm) is required');
    }
    const htu = normalizeDPoPHTU(url, this.baseOrigin);
    const effectiveNonce = nonce !== undefined ? String(nonce || '') : this.getNonce(htu);
    const issuedAt = typeof iat === 'number' ? Math.floor(iat) : Math.floor(Date.now() / 1000);
    const proofJti = jti ? String(jti) : generateRandomJTI(this.crypto);

    const header = {
      typ: 'dpop+jwt',
      alg: 'ES256',
      jwk: {
        kty: 'EC',
        crv: 'P-256',
        x: kp.publicJwk.x,
        y: kp.publicJwk.y,
      },
    };

    const payload = {
      jti: proofJti,
      htm,
      htu,
      iat: issuedAt,
    };
    if (accessToken) {
      payload.ath = await computeDPoPATH(String(accessToken), { crypto: this.crypto });
    }
    if (effectiveNonce) {
      payload.nonce = effectiveNonce;
    }

    const signingInput = `${encodeJSONBase64URL(header)}.${encodeJSONBase64URL(payload)}`;
    const sigBuf = await this.crypto.subtle.sign(
      { name: 'ECDSA', hash: { name: 'SHA-256' } },
      kp.privateKey,
      encodeUTF8(signingInput)
    );
    const sigBytes = new Uint8Array(sigBuf);
    if (sigBytes.byteLength !== 64) {
      throw new Error(`Unexpected WebCrypto ECDSA P-256 signature length: ${sigBytes.byteLength}`);
    }
    return `${signingInput}.${bytesToBase64URL(sigBytes)}`;
  }

  async _resolveAccessToken(overrideToken) {
    if (overrideToken !== undefined) {
      return overrideToken ? String(overrideToken) : '';
    }
    if (typeof this.accessToken === 'function') {
      const val = await this.accessToken();
      return val ? String(val) : '';
    }
    return this.accessToken ? String(this.accessToken) : '';
  }

  async fetch(url, init = {}) {
    if (typeof this.fetchImpl !== 'function') {
      throw new Error('fetch implementation is not available for DPoPClient');
    }
    const fallbackBase = this.baseOrigin || globalThis.location?.origin || undefined;
    const resolvedUrl = fallbackBase ? new URL(String(url), fallbackBase).href : String(url);
    const method = String(init.method || 'GET').toUpperCase();
    const { accessToken: overrideAccessToken, nonce: overrideNonce, ...restInit } = init;
    const token = await this._resolveAccessToken(overrideAccessToken);

    const initialNonce = overrideNonce !== undefined ? String(overrideNonce || '') : this.getNonce(resolvedUrl);
    const proof1 = await this.createProof({
      method,
      url: resolvedUrl,
      accessToken: token || undefined,
      nonce: initialNonce,
    });

    const headers1 = new Headers(restInit.headers || {});
    headers1.set('DPoP', proof1);
    if (token) {
      headers1.set('Authorization', `DPoP ${token}`);
    }

    const res1 = await this.fetchImpl(resolvedUrl, {
      ...restInit,
      method,
      headers: headers1,
    });

    const serverNonce =
      res1.headers?.get?.('DPoP-Nonce') || res1.headers?.get?.('dpop-nonce') || '';
    if (serverNonce) {
      this.setNonce(resolvedUrl, serverNonce);
    }

    if ((res1.status === 400 || res1.status === 401) && serverNonce && serverNonce !== initialNonce) {
      try {
        await res1.body?.cancel?.();
      } catch {
        // Ignore body cancellation errors on challenge responses.
      }
      const proof2 = await this.createProof({
        method,
        url: resolvedUrl,
        accessToken: token || undefined,
        nonce: serverNonce,
      });
      const headers2 = new Headers(restInit.headers || {});
      headers2.set('DPoP', proof2);
      if (token) {
        headers2.set('Authorization', `DPoP ${token}`);
      }
      const res2 = await this.fetchImpl(resolvedUrl, {
        ...restInit,
        method,
        headers: headers2,
      });
      const nextNonce =
        res2.headers?.get?.('DPoP-Nonce') || res2.headers?.get?.('dpop-nonce') || '';
      if (nextNonce) {
        this.setNonce(resolvedUrl, nextNonce);
      }
      return res2;
    }

    return res1;
  }
}
