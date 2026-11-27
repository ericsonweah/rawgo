'use strict';

/**
 * Zero-dependency RFC 9101 JWT-Secured Authorization Request (JAR) &
 * RFC 9396 Rich Authorization Requests (RAR) WebCrypto client (@rawgo/frontend/auth).
 *
 * Pure browser & server-side ES module using only standard WebCrypto (`crypto.subtle`)
 * and URL/Fetch APIs — zero third-party packages.
 */

import { bytesToBase64URL } from './passkeys.js';
import { computeJWKThumbprintSHA256 } from './dpop.js';

export const JAR_JWT_TYP = 'oauth-authz-req+jwt';

const STANDARD_RAR_ARRAY_FIELDS = Object.freeze([
  'locations',
  'actions',
  'datatypes',
  'privileges',
]);

const FORBIDDEN_JAR_CLAIM_NAMES = Object.freeze(['request', 'request_uri']);

export class JARError extends Error {
  /**
   * @param {string} code
   * @param {string} [description]
   * @param {number} [status]
   */
  constructor(code, description = '', status = 400) {
    super(description ? `${code}: ${description}` : code);
    this.name = 'JARError';
    this.code = String(code || 'invalid_request_object');
    this.description = String(description || '');
    this.status = status;
  }
}

export class RARError extends Error {
  /**
   * @param {string} code
   * @param {string} [description]
   */
  constructor(code, description = '') {
    super(description ? `${code}: ${description}` : code);
    this.name = 'RARError';
    this.code = String(code || 'invalid_authorization_details');
    this.description = String(description || '');
  }
}

function resolveCrypto(cryptoOverride) {
  const cryptoObj = cryptoOverride || globalThis.crypto;
  if (!cryptoObj || !cryptoObj.subtle || typeof cryptoObj.getRandomValues !== 'function') {
    throw new Error('WebCrypto API (globalThis.crypto.subtle + getRandomValues) is required for JAR/RAR');
  }
  return cryptoObj;
}

function encodeUTF8(str) {
  return new TextEncoder().encode(String(str));
}

function encodeJSONBase64URL(obj) {
  return bytesToBase64URL(encodeUTF8(JSON.stringify(obj)));
}

function generateRandomJTI(cryptoObj, byteLength = 16) {
  const bytes = new Uint8Array(byteLength);
  cryptoObj.getRandomValues(bytes);
  return bytesToBase64URL(bytes);
}

function isPlainObject(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return false;
  }
  const proto = Object.getPrototypeOf(value);
  return proto === Object.prototype || proto === null;
}

function cloneJSONValue(value, path = 'authorization_details') {
  if (value === null || typeof value === 'string' || typeof value === 'boolean') {
    return value;
  }
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) {
      throw new RARError('invalid_authorization_details', `${path} must not contain NaN or Infinity`);
    }
    return value;
  }
  if (Array.isArray(value)) {
    return value.map((item, idx) => cloneJSONValue(item, `${path}[${idx}]`));
  }
  if (isPlainObject(value)) {
    const out = {};
    for (const [k, v] of Object.entries(value)) {
      if (v !== undefined) {
        out[k] = cloneJSONValue(v, `${path}.${k}`);
      }
    }
    return out;
  }
  throw new RARError('invalid_authorization_details', `${path} contains unsupported non-JSON value`);
}

function deepEqualJSON(a, b) {
  if (a === b) return true;
  if (typeof a !== typeof b || a === null || b === null) return false;
  if (Array.isArray(a)) {
    if (!Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!deepEqualJSON(a[i], b[i])) return false;
    }
    return true;
  }
  if (isPlainObject(a) && isPlainObject(b)) {
    const aKeys = Object.keys(a);
    const bKeys = Object.keys(b);
    if (aKeys.length !== bKeys.length) return false;
    for (const k of aKeys) {
      if (!Object.prototype.hasOwnProperty.call(b, k) || !deepEqualJSON(a[k], b[k])) {
        return false;
      }
    }
    return true;
  }
  return false;
}

/**
 * Validates and normalizes a single RFC 9396 `authorization_details` object.
 * Preserves domain-specific extension fields alongside standard RFC 9396 members.
 * @param {Record<string, unknown>} detail
 * @returns {Record<string, unknown>}
 */
export function validateAuthorizationDetail(detail) {
  if (!isPlainObject(detail)) {
    throw new RARError('invalid_authorization_details', 'each authorization_details entry must be a JSON object');
  }
  if (typeof detail.type !== 'string' || detail.type.trim().length === 0) {
    throw new RARError('invalid_authorization_details', 'authorization_details entry requires a non-empty string "type"');
  }

  for (const field of STANDARD_RAR_ARRAY_FIELDS) {
    if (detail[field] !== undefined) {
      if (!Array.isArray(detail[field])) {
        throw new RARError(
          'invalid_authorization_details',
          `authorization_details.${field} must be an array of non-empty strings`,
        );
      }
      for (const item of detail[field]) {
        if (typeof item !== 'string' || item.trim().length === 0) {
          throw new RARError(
            'invalid_authorization_details',
            `authorization_details.${field} elements must be non-empty strings`,
          );
        }
      }
    }
  }

  if (detail.identifier !== undefined && (typeof detail.identifier !== 'string' || detail.identifier.trim().length === 0)) {
    throw new RARError(
      'invalid_authorization_details',
      'authorization_details.identifier must be a non-empty string when present',
    );
  }

  const normalized = cloneJSONValue(detail);
  normalized.type = detail.type.trim();
  return normalized;
}

/**
 * Validates and normalizes a non-empty RFC 9396 `authorization_details` array.
 * @param {Array<Record<string, unknown>>} details
 * @returns {Array<Record<string, unknown>>}
 */
export function validateAuthorizationDetails(details) {
  if (!Array.isArray(details) || details.length === 0) {
    throw new RARError('invalid_authorization_details', 'authorization_details must be a non-empty array');
  }
  return details.map((item) => validateAuthorizationDetail(item));
}

/**
 * Parses a JSON string or array into a validated RFC 9396 `authorization_details` array.
 * @param {string | Array<Record<string, unknown>>} input
 * @returns {Array<Record<string, unknown>>}
 */
export function parseAuthorizationDetails(input) {
  if (typeof input === 'string') {
    let parsed;
    try {
      parsed = JSON.parse(input);
    } catch (err) {
      throw new RARError('invalid_authorization_details', `malformed authorization_details JSON: ${err.message}`);
    }
    return validateAuthorizationDetails(parsed);
  }
  return validateAuthorizationDetails(input);
}

/**
 * Serializes and validates an RFC 9396 `authorization_details` array into a JSON string
 * suitable for `application/x-www-form-urlencoded` OAuth2 requests (`/oauth/par`, `/oauth/token`, `/oauth/bc-authorize`).
 * @param {Array<Record<string, unknown>>} details
 * @returns {string}
 */
export function serializeAuthorizationDetails(details) {
  return JSON.stringify(validateAuthorizationDetails(details));
}

function isStringArraySubset(requestedArr, grantedArr) {
  if (!Array.isArray(grantedArr) || grantedArr.length === 0) {
    return false;
  }
  if (!Array.isArray(requestedArr) || requestedArr.length === 0) {
    return false;
  }
  const grantedSet = new Set(grantedArr);
  for (const item of requestedArr) {
    if (!grantedSet.has(item)) {
      return false;
    }
  }
  return true;
}

/**
 * Checks whether a single `requested` authorization detail object is covered by (a subset of)
 * a `granted` authorization detail object under RFC 9396 token/refresh narrowing rules.
 * @param {Record<string, unknown>} requested
 * @param {Record<string, unknown>} granted
 * @returns {boolean}
 */
export function isAuthorizationDetailSubset(requested, granted) {
  const req = validateAuthorizationDetail(requested);
  const gr = validateAuthorizationDetail(granted);

  if (req.type !== gr.type) {
    return false;
  }

  for (const field of STANDARD_RAR_ARRAY_FIELDS) {
    if (gr[field] !== undefined) {
      if (req[field] === undefined) {
        return false;
      }
      if (!isStringArraySubset(req[field], gr[field])) {
        return false;
      }
    } else if (req[field] !== undefined) {
      return false;
    }
  }

  if (gr.identifier !== undefined || req.identifier !== undefined) {
    if (req.identifier !== gr.identifier) {
      return false;
    }
  }

  const standardKeys = new Set(['type', 'identifier', ...STANDARD_RAR_ARRAY_FIELDS]);
  for (const [k, grVal] of Object.entries(gr)) {
    if (standardKeys.has(k)) continue;
    if (!Object.prototype.hasOwnProperty.call(req, k) || !deepEqualJSON(req[k], grVal)) {
      return false;
    }
  }
  for (const k of Object.keys(req)) {
    if (standardKeys.has(k)) continue;
    if (!Object.prototype.hasOwnProperty.call(gr, k)) {
      return false;
    }
  }

  return true;
}

/**
 * Checks whether every element of `requestedDetails` is narrowed/covered by at least one
 * element of `grantedDetails` per RFC 9396 §6.
 * @param {Array<Record<string, unknown>>} requestedDetails
 * @param {Array<Record<string, unknown>>} grantedDetails
 * @returns {boolean}
 */
export function isAuthorizationDetailsSubset(requestedDetails, grantedDetails) {
  const reqList = validateAuthorizationDetails(requestedDetails);
  const grList = validateAuthorizationDetails(grantedDetails);
  return reqList.every((reqItem) => grList.some((grItem) => isAuthorizationDetailSubset(reqItem, grItem)));
}

/**
 * Fluent builder for RFC 9396 `authorization_details` payloads, including convenience helpers
 * for ISO 20022 / instant payment initiation and multi-currency FX Payment-versus-Payment (PvP) deals.
 */
export class RARBuilder {
  constructor(initialDetails = []) {
    this._items = [];
    if (Array.isArray(initialDetails) && initialDetails.length > 0) {
      for (const d of initialDetails) {
        this.add(d);
      }
    }
  }

  /**
   * Appends a validated authorization detail object.
   * @param {Record<string, unknown>} detail
   * @returns {RARBuilder}
   */
  add(detail) {
    this._items.push(validateAuthorizationDetail(detail));
    return this;
  }

  /**
   * Appends a FAPI 2.0 / ISO 20022 `payment_initiation` authorization detail.
   */
  addPaymentInitiation({
    instructedAmount,
    creditorName,
    creditorAccount,
    creditorBIC,
    locations,
    actions = ['initiate', 'status'],
    identifier,
    ...extra
  } = {}) {
    if (!isPlainObject(instructedAmount) || !instructedAmount.currency || !instructedAmount.amount) {
      throw new RARError(
        'invalid_authorization_details',
        'payment_initiation requires instructedAmount { currency, amount }',
      );
    }
    return this.add({
      type: 'payment_initiation',
      actions,
      ...(locations ? { locations } : {}),
      ...(identifier ? { identifier } : {}),
      instructedAmount: {
        currency: String(instructedAmount.currency),
        amount: String(instructedAmount.amount),
      },
      ...(creditorName ? { creditorName: String(creditorName) } : {}),
      ...(creditorAccount ? { creditorAccount } : {}),
      ...(creditorBIC ? { creditorBIC: String(creditorBIC) } : {}),
      ...extra,
    });
  }

  /**
   * Appends a treasury `fx_pvp_settlement` authorization detail for atomic multi-currency PvP execution.
   */
  addFXPvPSettlement({
    sellCurrency,
    buyCurrency,
    maxSellAmountMinor,
    counterpartyBIC,
    settlementRail = 'PVP_CLS',
    locations,
    actions = ['quote', 'settle'],
    identifier,
    ...extra
  } = {}) {
    if (!sellCurrency || !buyCurrency) {
      throw new RARError(
        'invalid_authorization_details',
        'fx_pvp_settlement requires sellCurrency and buyCurrency',
      );
    }
    if (!Number.isSafeInteger(maxSellAmountMinor) || maxSellAmountMinor <= 0) {
      throw new RARError(
        'invalid_authorization_details',
        'fx_pvp_settlement requires positive safe integer maxSellAmountMinor',
      );
    }
    return this.add({
      type: 'fx_pvp_settlement',
      actions,
      ...(locations ? { locations } : {}),
      ...(identifier ? { identifier } : {}),
      sellCurrency: String(sellCurrency).toUpperCase(),
      buyCurrency: String(buyCurrency).toUpperCase(),
      maxSellAmountMinor,
      settlementRail: String(settlementRail),
      ...(counterpartyBIC ? { counterpartyBIC: String(counterpartyBIC).toUpperCase() } : {}),
      ...extra,
    });
  }

  /**
   * Returns a frozen array of validated RFC 9396 `authorization_details` objects.
   */
  build() {
    const validated = validateAuthorizationDetails(this._items);
    return Object.freeze(validated.map((item) => Object.freeze(item)));
  }

  /**
   * Serializes the built `authorization_details` array to canonical JSON string.
   */
  toJSON() {
    return serializeAuthorizationDetails(this._items);
  }
}

/**
 * Generates an asymmetric signing keypair via WebCrypto (`ES256` ECDSA P-256 by default,
 * or `RS256` RSASSA-PKCS1-v1_5 2048-bit) for signing RFC 9101 JAR Request Objects,
 * returning the sanitized public JWK (`use: 'sig'`, `alg`, `kid`) ready for client `jwks` registration.
 */
export async function generateJARKeyPair({
  alg = 'ES256',
  extractable = false,
  kid = '',
  crypto: cryptoOverride,
} = {}) {
  const cryptoObj = resolveCrypto(cryptoOverride);
  const subtle = cryptoObj.subtle;
  const normalizedAlg = String(alg || 'ES256').toUpperCase();

  let keyPair;
  let publicJwkBase;
  if (normalizedAlg === 'ES256') {
    keyPair = await subtle.generateKey(
      { name: 'ECDSA', namedCurve: 'P-256' },
      Boolean(extractable),
      ['sign', 'verify'],
    );
    const exported = await subtle.exportKey('jwk', keyPair.publicKey);
    publicJwkBase = {
      kty: 'EC',
      crv: 'P-256',
      x: exported.x,
      y: exported.y,
    };
  } else if (normalizedAlg === 'RS256') {
    keyPair = await subtle.generateKey(
      {
        name: 'RSASSA-PKCS1-v1_5',
        modulusLength: 2048,
        publicExponent: new Uint8Array([0x01, 0x00, 0x01]),
        hash: { name: 'SHA-256' },
      },
      Boolean(extractable),
      ['sign', 'verify'],
    );
    const exported = await subtle.exportKey('jwk', keyPair.publicKey);
    publicJwkBase = {
      kty: 'RSA',
      n: exported.n,
      e: exported.e,
    };
  } else {
    throw new JARError('unsupported_alg', `JARClient supports ES256 and RS256 (got ${normalizedAlg})`);
  }

  const thumbprint = await computeJWKThumbprintSHA256(publicJwkBase, { subtle });
  const effectiveKid = kid ? String(kid) : thumbprint;
  const publicJwk = Object.freeze({
    ...publicJwkBase,
    use: 'sig',
    alg: normalizedAlg,
    kid: effectiveKid,
  });

  return {
    alg: normalizedAlg,
    kid: effectiveKid,
    thumbprint,
    privateKey: keyPair.privateKey,
    publicKey: keyPair.publicKey,
    publicJwk,
  };
}

function encodeFormBody(params) {
  const usp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') {
      usp.set(k, String(v));
    }
  }
  return usp.toString();
}

/**
 * RFC 9101 JWT-Secured Authorization Request (`JAR`) & RFC 9396 `RAR` client.
 *
 * Signs authorization, PAR (`/oauth/par`), and CIBA (`/oauth/bc-authorize`) request parameters
 * as `typ: "oauth-authz-req+jwt"` compact JWS tokens with `ES256` or `RS256` using WebCrypto.
 */
export class JARClient {
  /**
   * @param {object} options
   * @param {string} options.clientId - OAuth2 `client_id` (also set as JWT `iss`)
   * @param {string} options.audience - Authorization Server issuer identifier (`aud`)
   * @param {'ES256' | 'RS256'} [options.alg='ES256']
   * @param {string} [options.kid]
   * @param {number} [options.lifetimeSeconds=300]
   * @param {boolean} [options.extractable=false]
   * @param {object} [options.keyPair] - Pre-generated keypair `{ privateKey, publicKey, publicJwk?, alg?, kid? }`
   * @param {Crypto} [options.crypto]
   * @param {typeof fetch} [options.fetchImpl]
   */
  constructor(options = {}) {
    const {
      clientId,
      audience,
      alg = 'ES256',
      kid = '',
      lifetimeSeconds = 300,
      extractable = false,
      keyPair = null,
      crypto: cryptoOverride,
      fetchImpl = globalThis.fetch?.bind(globalThis),
    } = options;

    if (!clientId || typeof clientId !== 'string') {
      throw new TypeError('JARClient requires a non-empty clientId string');
    }
    if (!audience || typeof audience !== 'string') {
      throw new TypeError('JARClient requires a non-empty audience (Authorization Server issuer) string');
    }

    this.clientId = clientId;
    this.audience = audience;
    this.alg = String(alg || 'ES256').toUpperCase();
    if (this.alg !== 'ES256' && this.alg !== 'RS256') {
      throw new JARError('unsupported_alg', `Unsupported JAR signing algorithm: ${this.alg}`);
    }
    this.kid = kid ? String(kid) : '';
    this.lifetimeSeconds = Number(lifetimeSeconds) > 0 ? Math.floor(Number(lifetimeSeconds)) : 300;
    this.extractable = Boolean(extractable);
    this.crypto = resolveCrypto(cryptoOverride);
    this.fetchImpl = fetchImpl;

    this._keyPair = keyPair;
    this._keyPairPromise = null;
  }

  async ensureKeyPair() {
    if (this._keyPair) {
      if (!this._keyPair.publicJwk) {
        const exported = await this.crypto.subtle.exportKey('jwk', this._keyPair.publicKey);
        const base =
          this.alg === 'RS256'
            ? { kty: 'RSA', n: exported.n, e: exported.e }
            : { kty: 'EC', crv: 'P-256', x: exported.x, y: exported.y };
        const thumbprint = await computeJWKThumbprintSHA256(base, { crypto: this.crypto });
        const effectiveKid = this._keyPair.kid || this.kid || thumbprint;
        this._keyPair.kid = effectiveKid;
        this._keyPair.alg = this._keyPair.alg || this.alg;
        this._keyPair.publicJwk = Object.freeze({
          ...base,
          use: 'sig',
          alg: this._keyPair.alg,
          kid: effectiveKid,
        });
      }
      return this._keyPair;
    }

    if (!this._keyPairPromise) {
      this._keyPairPromise = generateJARKeyPair({
        alg: this.alg,
        extractable: this.extractable,
        kid: this.kid,
        crypto: this.crypto,
      }).then((kp) => {
        this._keyPair = kp;
        return kp;
      });
    }
    return this._keyPairPromise;
  }

  /**
   * Returns the client's public signing JWK (`{ kty, ..., use: 'sig', alg, kid }`).
   */
  async getPublicJWK() {
    const kp = await this.ensureKeyPair();
    return kp.publicJwk;
  }

  /**
   * Returns an RFC 7517 JWKS object (`{ keys: [publicJwk] }`) suitable for client registration (`jwks`).
   */
  async getPublicJWKS() {
    const jwk = await this.getPublicJWK();
    return { keys: [jwk] };
  }

  /**
   * Signs an RFC 9101 Request Object (`typ: "oauth-authz-req+jwt"`).
   *
   * @param {Record<string, unknown>} [claims={}] - OAuth2 authorization / PAR / CIBA parameters
   * @param {object} [options={}]
   * @param {number} [options.iat]
   * @param {number} [options.nbf]
   * @param {number} [options.exp]
   * @param {string} [options.jti]
   * @returns {Promise<string>} Compact JWS Request Object
   */
  async createRequestObject(claims = {}, options = {}) {
    if (!isPlainObject(claims)) {
      throw new JARError('invalid_request_object', 'JAR claims must be a plain object');
    }
    for (const forbidden of FORBIDDEN_JAR_CLAIM_NAMES) {
      if (Object.prototype.hasOwnProperty.call(claims, forbidden) && claims[forbidden] !== undefined) {
        throw new JARError(
          'invalid_request_object',
          `RFC 9101 §4 forbids "${forbidden}" inside a signed Request Object`,
        );
      }
    }
    if (claims.client_id !== undefined && String(claims.client_id) !== this.clientId) {
      throw new JARError('invalid_request_object', 'claims.client_id must match JARClient.clientId');
    }

    const kp = await this.ensureKeyPair();
    const nowSec = typeof options.iat === 'number' ? Math.floor(options.iat) : Math.floor(Date.now() / 1000);
    const notBefore = typeof options.nbf === 'number' ? Math.floor(options.nbf) : nowSec;
    const expiresAt =
      typeof options.exp === 'number' ? Math.floor(options.exp) : nowSec + this.lifetimeSeconds;
    if (expiresAt <= notBefore) {
      throw new JARError('invalid_request_object', 'JAR exp must be strictly greater than nbf');
    }

    const payload = {};
    for (const [k, v] of Object.entries(claims)) {
      if (v === undefined) continue;
      if (k === 'authorization_details') {
        if (v instanceof RARBuilder) {
          payload.authorization_details = v.build();
        } else if (typeof v === 'string') {
          payload.authorization_details = parseAuthorizationDetails(v);
        } else {
          payload.authorization_details = validateAuthorizationDetails(v);
        }
      } else {
        payload[k] = v;
      }
    }

    payload.iss = this.clientId;
    payload.aud = this.audience;
    payload.client_id = this.clientId;
    payload.iat = nowSec;
    payload.nbf = notBefore;
    payload.exp = expiresAt;
    payload.jti = options.jti ? String(options.jti) : generateRandomJTI(this.crypto);

    const header = {
      typ: JAR_JWT_TYP,
      alg: kp.alg || this.alg,
      kid: kp.kid,
    };

    const signingInput = `${encodeJSONBase64URL(header)}.${encodeJSONBase64URL(payload)}`;
    const signAlgorithm =
      header.alg === 'RS256'
        ? { name: 'RSASSA-PKCS1-v1_5' }
        : { name: 'ECDSA', hash: { name: 'SHA-256' } };

    const sigBuf = await this.crypto.subtle.sign(signAlgorithm, kp.privateKey, encodeUTF8(signingInput));
    const sigBytes = new Uint8Array(sigBuf);
    if (header.alg === 'ES256' && sigBytes.byteLength !== 64) {
      throw new JARError(
        'invalid_signature',
        `Unexpected WebCrypto ECDSA P-256 signature length: ${sigBytes.byteLength}`,
      );
    }

    return `${signingInput}.${bytesToBase64URL(sigBytes)}`;
  }

  /**
   * Builds RFC 9101 authorization parameters (`{ client_id, request }`) for `/oauth/authorize`,
   * `/oauth/par`, or `/oauth/bc-authorize`.
   */
  async buildAuthorizationFormParams(claims = {}, options = {}) {
    const request = await this.createRequestObject(claims, options);
    return {
      client_id: this.clientId,
      request,
    };
  }

  /**
   * Executes an RFC 9126 Pushed Authorization Request (`POST /oauth/par`) secured by an
   * RFC 9101 signed `request` JWT (with optional Basic client secret and optional RFC 9449 `DPoPClient`).
   */
  async pushAuthorizationRequest(
    parEndpoint,
    claims = {},
    { clientSecret = '', dpopClient = null, signal, jwtOptions = {} } = {},
  ) {
    if (typeof this.fetchImpl !== 'function') {
      throw new Error('fetch implementation is required for JARClient.pushAuthorizationRequest');
    }
    if (!parEndpoint || typeof parEndpoint !== 'string') {
      throw new TypeError('parEndpoint must be a non-empty URL string');
    }

    const requestObject = await this.createRequestObject(claims, jwtOptions);
    const form = {
      client_id: this.clientId,
      request: requestObject,
    };
    const bodyEncoded = encodeFormBody(form);

    const doPost = async () => {
      const headers = {
        'Content-Type': 'application/x-www-form-urlencoded',
        Accept: 'application/json',
      };
      if (clientSecret) {
        const raw = `${encodeURIComponent(this.clientId)}:${encodeURIComponent(clientSecret)}`;
        headers.Authorization = `Basic ${globalThis.btoa(raw)}`;
      }
      if (dpopClient) {
        headers.DPoP = await dpopClient.createProof({ method: 'POST', url: parEndpoint });
      }
      return this.fetchImpl(parEndpoint, {
        method: 'POST',
        headers,
        body: bodyEncoded,
        signal,
      });
    };

    let res = await doPost();
    if (dpopClient && res.headers) {
      const nextNonce = res.headers.get('DPoP-Nonce') || res.headers.get('dpop-nonce');
      if (nextNonce && typeof dpopClient.setNonce === 'function') {
        dpopClient.setNonce(parEndpoint, nextNonce);
      }
    }
    let data = await res.json().catch(() => ({}));
    if (!res.ok && data.error === 'use_dpop_nonce' && dpopClient) {
      res = await doPost();
      const retryNonce = res.headers?.get('DPoP-Nonce') || res.headers?.get('dpop-nonce');
      if (retryNonce && typeof dpopClient.setNonce === 'function') {
        dpopClient.setNonce(parEndpoint, retryNonce);
      }
      data = await res.json().catch(() => ({}));
    }

    if (!res.ok || !data.request_uri) {
      throw new JARError(
        data.error || 'par_failed',
        data.error_description || `HTTP ${res.status}`,
        res.status,
      );
    }

    return {
      requestUri: String(data.request_uri),
      expiresIn: Number(data.expires_in || 60),
      requestObject,
    };
  }
}
