'use strict';

/**
 * Zero-dependency OpenID4VCI 1.0 Verifiable Credential Issuance Client, RFC 8693 OAuth 2.0
 * Token Exchange & Delegation Chain Inspector, and RFC 8417 / OpenID SSF + CAEP 1.0
 * Continuous Access Evaluation Guard (`@rawgo/frontend/auth` v1.9.0).
 *
 * Pure vanilla ES2022 + native WebCrypto (`globalThis.crypto.subtle`) — 0 npm dependencies.
 */

import {
  bytesToBase64URL,
  base64URLToBytes,
} from './passkeys.js';

// OpenID4VCI 1.0 constants
export const GRANT_TYPE_PRE_AUTHORIZED_CODE = 'urn:ietf:params:oauth:grant-type:pre-authorized_code';
export const OPENID4VCI_PROOF_JWT_TYP = 'openid4vci-proof+jwt';
export const CREDENTIAL_FORMAT_SD_JWT_VC = 'dc+sd-jwt';
export const CREDENTIAL_FORMAT_MSO_MDOC = 'mso_mdoc';

// RFC 8693 OAuth 2.0 Token Exchange constants
export const GRANT_TYPE_TOKEN_EXCHANGE = 'urn:ietf:params:oauth:grant-type:token-exchange';
export const TOKEN_TYPE_ACCESS_TOKEN = 'urn:ietf:params:oauth:token-type:access_token';
export const TOKEN_TYPE_ID_TOKEN = 'urn:ietf:params:oauth:token-type:id_token';
export const TOKEN_TYPE_JWT = 'urn:ietf:params:oauth:token-type:jwt';

// RFC 8417 Security Event Token & OpenID CAEP 1.0 event constants
export const SECURITY_EVENT_TOKEN_TYP = 'secevent+jwt';
export const CAEP_EVENT_SESSION_REVOKED = 'https://schemas.openid.net/secevent/caep/event-type/session-revoked';
export const CAEP_EVENT_TOKEN_CLAIMS_CHANGE = 'https://schemas.openid.net/secevent/caep/event-type/token-claims-change';
export const CAEP_EVENT_CREDENTIAL_CHANGE = 'https://schemas.openid.net/secevent/caep/event-type/credential-change';
export const CAEP_EVENT_ASSURANCE_LEVEL_CHANGE = 'https://schemas.openid.net/secevent/caep/event-type/assurance-level-change';
export const CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE = 'https://schemas.openid.net/secevent/caep/event-type/device-compliance-change';

const FORBIDDEN_PRIVATE_JWK_FIELDS = Object.freeze(['d', 'p', 'q', 'dp', 'dq', 'qi', 'oth', 'k']);
const MAX_TOKEN_CHARS = 32768;
const MAX_DELEGATION_DEPTH = 32;

const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder('utf-8', { fatal: true });

function resolveCrypto(cryptoOverride) {
  const c = cryptoOverride || globalThis.crypto;
  if (!c || !c.subtle) {
    throw new Error('WebCrypto API (globalThis.crypto.subtle) is required');
  }
  return c;
}

function resolveFetch(fetchOverride) {
  const fn = fetchOverride || globalThis.fetch;
  if (typeof fn !== 'function') {
    throw new Error('Fetch API (globalThis.fetch) is required');
  }
  return fn;
}

function isPlainObject(v) {
  return Boolean(v) && typeof v === 'object' && !Array.isArray(v);
}

function encodeJSONBase64URL(obj) {
  return bytesToBase64URL(utf8Encoder.encode(JSON.stringify(obj)));
}

function decodeJSONBase64URL(segment) {
  if (typeof segment !== 'string' || segment.length === 0) {
    throw new Error('Invalid empty base64url segment');
  }
  const bytes = base64URLToBytes(segment);
  const text = utf8Decoder.decode(bytes);
  const parsed = JSON.parse(text);
  if (!isPlainObject(parsed)) {
    throw new Error('Expected JSON object in JWT segment');
  }
  return parsed;
}

function sanitizePublicJWK(jwk) {
  if (!isPlainObject(jwk) || typeof jwk.kty !== 'string') {
    throw new Error('Invalid public JWK');
  }
  for (const field of FORBIDDEN_PRIVATE_JWK_FIELDS) {
    if (field in jwk) {
      throw new Error(`Private JWK parameter "${field}" is forbidden in public key headers`);
    }
  }
  const out = { kty: jwk.kty };
  if (jwk.kty === 'EC') {
    if (jwk.crv !== 'P-256' || typeof jwk.x !== 'string' || typeof jwk.y !== 'string') {
      throw new Error('EC public JWK requires P-256 curve with x and y coordinates');
    }
    out.crv = jwk.crv;
    out.x = jwk.x;
    out.y = jwk.y;
  } else if (jwk.kty === 'OKP') {
    if (jwk.crv !== 'Ed25519' || typeof jwk.x !== 'string') {
      throw new Error('OKP public JWK requires Ed25519 curve with x coordinate');
    }
    out.crv = jwk.crv;
    out.x = jwk.x;
  } else if (jwk.kty === 'RSA') {
    if (typeof jwk.n !== 'string' || typeof jwk.e !== 'string') {
      throw new Error('RSA public JWK requires n and e parameters');
    }
    out.n = jwk.n;
    out.e = jwk.e;
  } else {
    throw new Error(`Unsupported JWK kty "${jwk.kty}"`);
  }
  if (typeof jwk.kid === 'string' && jwk.kid.trim()) out.kid = jwk.kid.trim();
  if (typeof jwk.alg === 'string' && jwk.alg.trim()) out.alg = jwk.alg.trim();
  if (typeof jwk.use === 'string' && jwk.use.trim()) out.use = jwk.use.trim();
  return out;
}

async function importVerifyCryptoKey(keyOrJwk, alg, cryptoImpl) {
  if (keyOrJwk && typeof keyOrJwk === 'object' && keyOrJwk.type === 'public' && keyOrJwk.algorithm) {
    return keyOrJwk;
  }
  const jwk = sanitizePublicJWK(keyOrJwk);
  const importJwk = { kty: jwk.kty, crv: jwk.crv, x: jwk.x, y: jwk.y, n: jwk.n, e: jwk.e };
  for (const k of Object.keys(importJwk)) {
    if (importJwk[k] === undefined) delete importJwk[k];
  }
  if (alg === 'ES256') {
    if (jwk.kty !== 'EC' || jwk.crv !== 'P-256') throw new Error('ES256 requires EC P-256 JWK');
    return cryptoImpl.subtle.importKey('jwk', importJwk, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);
  }
  if (alg === 'EdDSA') {
    if (jwk.kty !== 'OKP' || jwk.crv !== 'Ed25519') throw new Error('EdDSA requires OKP Ed25519 JWK');
    return cryptoImpl.subtle.importKey('jwk', importJwk, { name: 'Ed25519' }, false, ['verify']);
  }
  if (alg === 'RS256') {
    if (jwk.kty !== 'RSA') throw new Error('RS256 requires RSA JWK');
    return cryptoImpl.subtle.importKey(
      'jwk',
      importJwk,
      { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' },
      false,
      ['verify'],
    );
  }
  throw new Error(`Unsupported asymmetric JWS algorithm "${alg}"`);
}

// ============================================================================
// 1. OpenID4VCI 1.0 Verifiable Credential Issuance Client Helpers
// ============================================================================

/**
 * Parses an OpenID4VCI 1.0 Credential Offer URI (`openid-credential-offer://?credential_offer=...`),
 * HTTPS universal link, JSON string, or plain object.
 */
export function parseCredentialOffer(input) {
  let rawObj = input;
  if (typeof input === 'string') {
    const trimmed = input.trim();
    if (!trimmed || trimmed.length > MAX_TOKEN_CHARS) {
      throw new Error('Invalid or oversized OpenID4VCI credential offer');
    }
    if (trimmed.startsWith('{')) {
      rawObj = JSON.parse(trimmed);
    } else {
      let parsedUrl;
      try {
        parsedUrl = new URL(trimmed);
      } catch {
        throw new Error('Malformed OpenID4VCI credential offer URI');
      }
      const offerParam = parsedUrl.searchParams.get('credential_offer');
      if (!offerParam) {
        throw new Error('OpenID4VCI URI is missing credential_offer parameter');
      }
      rawObj = JSON.parse(offerParam);
    }
  }

  if (!isPlainObject(rawObj)) {
    throw new Error('Credential offer must decode to a JSON object');
  }

  const credentialIssuer = typeof rawObj.credential_issuer === 'string' ? rawObj.credential_issuer.trim() : '';
  if (!credentialIssuer) {
    throw new Error('Credential offer requires credential_issuer');
  }
  let issuerUrl;
  try {
    issuerUrl = new URL(credentialIssuer);
  } catch {
    throw new Error('credential_issuer must be a valid URL');
  }
  if (issuerUrl.protocol !== 'https:' && issuerUrl.protocol !== 'http:') {
    throw new Error('credential_issuer must use https or http scheme');
  }

  if (!Array.isArray(rawObj.credential_configuration_ids) || rawObj.credential_configuration_ids.length === 0) {
    throw new Error('Credential offer requires non-empty credential_configuration_ids');
  }
  const configIds = rawObj.credential_configuration_ids.map((id) => {
    if (typeof id !== 'string' || !id.trim()) {
      throw new Error('credential_configuration_ids entries must be non-empty strings');
    }
    return id.trim();
  });

  const grants = isPlainObject(rawObj.grants) ? rawObj.grants : {};
  const rawPreAuth = grants[GRANT_TYPE_PRE_AUTHORIZED_CODE];
  const rawAuthCode = grants.authorization_code;

  let preAuthorized = null;
  if (isPlainObject(rawPreAuth)) {
    const code = typeof rawPreAuth['pre-authorized_code'] === 'string' ? rawPreAuth['pre-authorized_code'].trim() : '';
    if (!code) {
      throw new Error('pre-authorized_code grant requires non-empty pre-authorized_code');
    }
    let txCode = null;
    if (isPlainObject(rawPreAuth.tx_code)) {
      txCode = {
        inputMode: rawPreAuth.tx_code.input_mode || 'numeric',
        length: typeof rawPreAuth.tx_code.length === 'number' ? rawPreAuth.tx_code.length : undefined,
        description: typeof rawPreAuth.tx_code.description === 'string' ? rawPreAuth.tx_code.description : undefined,
      };
    }
    preAuthorized = {
      preAuthorizedCode: code,
      txCode,
      authorizationServer: rawPreAuth.authorization_server || undefined,
      interval: rawPreAuth.interval || undefined,
    };
  }

  let authorizationCode = null;
  if (isPlainObject(rawAuthCode)) {
    authorizationCode = {
      issuerState: rawAuthCode.issuer_state || undefined,
      authorizationServer: rawAuthCode.authorization_server || undefined,
    };
  }

  return {
    credential_issuer: credentialIssuer,
    credential_configuration_ids: configIds,
    grants,
    credentialIssuer,
    credentialConfigurationIds: configIds,
    preAuthorized,
    authorizationCode,
  };
}

/**
 * Creates a signed OpenID4VCI 1.0 key proof JWT (`typ: "openid4vci-proof+jwt"`) using WebCrypto ES256 or EdDSA.
 */
export async function createOpenID4VCIKeyProof(options = {}) {
  const {
    privateKey,
    publicKey,
    publicJwk,
    alg = 'ES256',
    audience,
    credentialIssuer,
    nonce,
    cNonce,
    clientId,
    issuer,
    useDidJwk = false,
    kid,
    iat,
    crypto: cryptoOverride,
  } = options;

  const cryptoImpl = resolveCrypto(cryptoOverride);
  if (!privateKey) {
    throw new Error('createOpenID4VCIKeyProof requires holder privateKey');
  }
  if (alg !== 'ES256' && alg !== 'EdDSA') {
    throw new Error(`OpenID4VCI proof requires ES256 or EdDSA asymmetric alg, got "${alg}"`);
  }

  const effAud = String(audience || credentialIssuer || '').trim();
  if (!effAud) {
    throw new Error('createOpenID4VCIKeyProof requires audience / credentialIssuer');
  }
  const effNonce = String(nonce || cNonce || '').trim();
  if (!effNonce) {
    throw new Error('createOpenID4VCIKeyProof requires server-issued c_nonce');
  }

  let resolvedJwk = publicJwk;
  if (!resolvedJwk && publicKey) {
    resolvedJwk = await cryptoImpl.subtle.exportKey('jwk', publicKey);
  }
  if (!resolvedJwk && !kid) {
    throw new Error('createOpenID4VCIKeyProof requires publicJwk, extractable publicKey, or did:jwk kid');
  }

  const header = {
    typ: OPENID4VCI_PROOF_JWT_TYP,
    alg,
  };

  if (resolvedJwk) {
    const cleanJwk = sanitizePublicJWK(resolvedJwk);
    delete cleanJwk.kid;
    delete cleanJwk.use;
    delete cleanJwk.alg;
    if (useDidJwk) {
      header.kid = `did:jwk:${encodeJSONBase64URL(cleanJwk)}#0`;
    } else {
      header.jwk = cleanJwk;
      if (typeof kid === 'string' && kid.trim()) {
        header.kid = kid.trim();
      }
    }
  } else if (typeof kid === 'string' && kid.trim()) {
    header.kid = kid.trim();
  }

  const nowSec = typeof iat === 'number' ? Math.floor(iat) : Math.floor(Date.now() / 1000);
  const payload = {
    aud: effAud,
    iat: nowSec,
    nonce: effNonce,
  };
  const effIss = String(clientId || issuer || '').trim();
  if (effIss) {
    payload.iss = effIss;
  }

  const signingInput = `${encodeJSONBase64URL(header)}.${encodeJSONBase64URL(payload)}`;
  const signParams = alg === 'EdDSA' ? { name: 'Ed25519' } : { name: 'ECDSA', hash: 'SHA-256' };
  const rawSig = await cryptoImpl.subtle.sign(signParams, privateKey, utf8Encoder.encode(signingInput));
  return `${signingInput}.${bytesToBase64URL(new Uint8Array(rawSig))}`;
}

/**
 * Redeems an OpenID4VCI 1.0 `pre-authorized_code` (and optional `tx_code` PIN) at `/oauth/token`.
 */
export async function exchangePreAuthorizedCode(options = {}) {
  const {
    tokenEndpoint,
    preAuthorizedCode,
    txCode,
    clientId,
    scope,
    authorizationDetails,
    dpopProof,
    headers: extraHeaders,
    fetch: fetchOverride,
  } = options;

  const fetchImpl = resolveFetch(fetchOverride);
  if (!tokenEndpoint || !preAuthorizedCode) {
    throw new Error('exchangePreAuthorizedCode requires tokenEndpoint and preAuthorizedCode');
  }

  const params = new URLSearchParams();
  params.set('grant_type', GRANT_TYPE_PRE_AUTHORIZED_CODE);
  params.set('pre-authorized_code', String(preAuthorizedCode));
  if (txCode !== undefined && txCode !== null && String(txCode) !== '') {
    params.set('tx_code', String(txCode));
  }
  if (clientId) {
    params.set('client_id', String(clientId));
  }
  if (scope) {
    params.set('scope', Array.isArray(scope) ? scope.join(' ') : String(scope));
  }
  if (authorizationDetails) {
    params.set(
      'authorization_details',
      typeof authorizationDetails === 'string' ? authorizationDetails : JSON.stringify(authorizationDetails),
    );
  }

  const headers = {
    'Content-Type': 'application/x-www-form-urlencoded',
    Accept: 'application/json',
    ...(extraHeaders || {}),
  };
  if (dpopProof) {
    headers.DPoP = dpopProof;
  }

  const resp = await fetchImpl(tokenEndpoint, {
    method: 'POST',
    headers,
    body: params.toString(),
  });
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(body.error_description || body.error || `Token request failed with HTTP ${resp.status}`);
    err.code = body.error || 'token_error';
    err.status = resp.status;
    err.response = body;
    throw err;
  }

  return {
    accessToken: body.access_token,
    tokenType: body.token_type || 'Bearer',
    expiresIn: body.expires_in,
    scope: body.scope,
    cNonce: body.c_nonce,
    cNonceExpiresIn: body.c_nonce_expires_in,
    authorizationDetails: body.authorization_details,
    raw: body,
  };
}

/**
 * Requests a single (or multi-proof) Verifiable Credential (`dc+sd-jwt` or `mso_mdoc`) from the Credential Endpoint.
 */
export async function requestVerifiableCredential(options = {}) {
  const {
    credentialEndpoint,
    accessToken,
    tokenType = 'Bearer',
    credentialConfigurationId,
    format,
    vct,
    doctype,
    proofJwt,
    proofJwts,
    deferred = false,
    dpopProof,
    headers: extraHeaders,
    fetch: fetchOverride,
  } = options;

  const fetchImpl = resolveFetch(fetchOverride);
  if (!credentialEndpoint || !accessToken) {
    throw new Error('requestVerifiableCredential requires credentialEndpoint and accessToken');
  }

  const payload = {};
  if (credentialConfigurationId) payload.credential_configuration_id = credentialConfigurationId;
  if (format) payload.format = format;
  if (vct) payload.vct = vct;
  if (doctype) payload.doctype = doctype;
  if (deferred) payload.deferred = true;

  if (Array.isArray(proofJwts) && proofJwts.length > 0) {
    payload.proofs = { jwt: proofJwts };
  } else if (proofJwt) {
    payload.proof = { proof_type: 'jwt', jwt: proofJwt };
  }

  const authScheme = dpopProof || String(tokenType).toLowerCase() === 'dpop' ? 'DPoP' : 'Bearer';
  const headers = {
    Authorization: `${authScheme} ${accessToken}`,
    'Content-Type': 'application/json',
    Accept: 'application/json',
    ...(extraHeaders || {}),
  };
  if (dpopProof) {
    headers.DPoP = dpopProof;
  }

  const resp = await fetchImpl(credentialEndpoint, {
    method: 'POST',
    headers,
    body: JSON.stringify(payload),
  });
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(body.error_description || body.error || `Credential issuance failed with HTTP ${resp.status}`);
    err.code = body.error || 'credential_error';
    err.status = resp.status;
    err.cNonce = body.c_nonce;
    err.cNonceExpiresIn = body.c_nonce_expires_in;
    err.response = body;
    throw err;
  }

  const isDeferred = resp.status === 202 || Boolean(body.transaction_id && !body.credential);
  return {
    status: resp.status,
    deferred: isDeferred,
    format: body.format,
    credential: body.credential,
    credentials: body.credentials,
    transactionId: body.transaction_id,
    interval: body.interval,
    cNonce: body.c_nonce,
    cNonceExpiresIn: body.c_nonce_expires_in,
    raw: body,
  };
}

/**
 * Requests a batch of Verifiable Credentials from `POST /oauth/vci/batch_credential`.
 */
export async function requestBatchVerifiableCredentials(options = {}) {
  const {
    batchCredentialEndpoint,
    accessToken,
    tokenType = 'Bearer',
    credentialRequests,
    dpopProof,
    headers: extraHeaders,
    fetch: fetchOverride,
  } = options;

  const fetchImpl = resolveFetch(fetchOverride);
  if (!batchCredentialEndpoint || !accessToken || !Array.isArray(credentialRequests) || credentialRequests.length === 0) {
    throw new Error('requestBatchVerifiableCredentials requires batchCredentialEndpoint, accessToken, and credentialRequests');
  }

  const normalizedReqs = credentialRequests.map((item) => {
    const entry = {};
    if (item.credentialConfigurationId || item.credential_configuration_id) {
      entry.credential_configuration_id = item.credentialConfigurationId || item.credential_configuration_id;
    }
    if (item.format) entry.format = item.format;
    if (item.vct) entry.vct = item.vct;
    if (item.doctype) entry.doctype = item.doctype;
    if (item.proof) {
      entry.proof = item.proof;
    } else if (item.proofJwt) {
      entry.proof = { proof_type: 'jwt', jwt: item.proofJwt };
    } else if (item.proofs) {
      entry.proofs = item.proofs;
    }
    return entry;
  });

  const authScheme = dpopProof || String(tokenType).toLowerCase() === 'dpop' ? 'DPoP' : 'Bearer';
  const headers = {
    Authorization: `${authScheme} ${accessToken}`,
    'Content-Type': 'application/json',
    Accept: 'application/json',
    ...(extraHeaders || {}),
  };
  if (dpopProof) {
    headers.DPoP = dpopProof;
  }

  const resp = await fetchImpl(batchCredentialEndpoint, {
    method: 'POST',
    headers,
    body: JSON.stringify({ credential_requests: normalizedReqs }),
  });
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(body.error_description || body.error || `Batch credential request failed with HTTP ${resp.status}`);
    err.code = body.error || 'batch_credential_error';
    err.status = resp.status;
    err.cNonce = body.c_nonce;
    err.response = body;
    throw err;
  }

  return {
    credentialResponses: body.credential_responses || [],
    cNonce: body.c_nonce,
    cNonceExpiresIn: body.c_nonce_expires_in,
    raw: body,
  };
}

/**
 * Polls `POST /oauth/vci/deferred_credential` with a `transaction_id` until ready or returns `{ pending: true }`.
 */
export async function pollDeferredCredential(options = {}) {
  const {
    deferredCredentialEndpoint,
    accessToken,
    tokenType = 'Bearer',
    transactionId,
    maxAttempts = 1,
    intervalMs = 0,
    dpopProof,
    headers: extraHeaders,
    fetch: fetchOverride,
  } = options;

  const fetchImpl = resolveFetch(fetchOverride);
  if (!deferredCredentialEndpoint || !accessToken || !transactionId) {
    throw new Error('pollDeferredCredential requires deferredCredentialEndpoint, accessToken, and transactionId');
  }

  const attempts = Math.max(1, Number(maxAttempts) || 1);
  const authScheme = dpopProof || String(tokenType).toLowerCase() === 'dpop' ? 'DPoP' : 'Bearer';
  const headers = {
    Authorization: `${authScheme} ${accessToken}`,
    'Content-Type': 'application/json',
    Accept: 'application/json',
    ...(extraHeaders || {}),
  };
  if (dpopProof) {
    headers.DPoP = dpopProof;
  }

  for (let attempt = 0; attempt < attempts; attempt++) {
    const resp = await fetchImpl(deferredCredentialEndpoint, {
      method: 'POST',
      headers,
      body: JSON.stringify({ transaction_id: transactionId }),
    });
    const body = await resp.json().catch(() => ({}));
    if (resp.ok) {
      return {
        pending: false,
        format: body.format,
        credential: body.credential,
        cNonce: body.c_nonce,
        cNonceExpiresIn: body.c_nonce_expires_in,
        raw: body,
      };
    }
    if (body.error === 'issuance_pending') {
      if (attempt + 1 < attempts) {
        if (intervalMs > 0) {
          await new Promise((resolve) => setTimeout(resolve, intervalMs));
        }
        continue;
      }
      return {
        pending: true,
        interval: body.interval || 5,
        raw: body,
      };
    }
    const err = new Error(body.error_description || body.error || `Deferred credential request failed with HTTP ${resp.status}`);
    err.code = body.error || 'deferred_credential_error';
    err.status = resp.status;
    err.response = body;
    throw err;
  }

  return { pending: true, interval: 5 };
}

// ============================================================================
// 2. RFC 8693 OAuth 2.0 Token Exchange & Delegation Chain Helpers
// ============================================================================

/**
 * Executes an RFC 8693 OAuth 2.0 Token Exchange (`urn:ietf:params:oauth:grant-type:token-exchange`) request.
 */
export async function exchangeTokenRFC8693(options = {}) {
  const {
    tokenEndpoint,
    subjectToken,
    subjectTokenType = TOKEN_TYPE_ACCESS_TOKEN,
    actorToken,
    actorTokenType = TOKEN_TYPE_ACCESS_TOKEN,
    requestedTokenType = TOKEN_TYPE_ACCESS_TOKEN,
    audience,
    resource,
    scope,
    clientId,
    clientSecret,
    dpopProof,
    headers: extraHeaders,
    fetch: fetchOverride,
  } = options;

  const fetchImpl = resolveFetch(fetchOverride);
  if (!tokenEndpoint || !subjectToken || !subjectTokenType) {
    throw new Error('exchangeTokenRFC8693 requires tokenEndpoint, subjectToken, and subjectTokenType');
  }

  const params = new URLSearchParams();
  params.set('grant_type', GRANT_TYPE_TOKEN_EXCHANGE);
  params.set('subject_token', String(subjectToken));
  params.set('subject_token_type', String(subjectTokenType));
  if (actorToken) {
    params.set('actor_token', String(actorToken));
    params.set('actor_token_type', String(actorTokenType));
  }
  if (requestedTokenType) {
    params.set('requested_token_type', String(requestedTokenType));
  }
  if (audience) {
    params.set('audience', String(audience));
  }
  if (resource) {
    params.set('resource', String(resource));
  }
  if (scope) {
    params.set('scope', Array.isArray(scope) ? scope.join(' ') : String(scope));
  }

  const headers = {
    'Content-Type': 'application/x-www-form-urlencoded',
    Accept: 'application/json',
    ...(extraHeaders || {}),
  };
  if (clientId && clientSecret) {
    const basicRaw = `${encodeURIComponent(clientId)}:${encodeURIComponent(clientSecret)}`;
    headers.Authorization = `Basic ${btoa(basicRaw)}`;
  } else if (clientId) {
    params.set('client_id', String(clientId));
  }
  if (dpopProof) {
    headers.DPoP = dpopProof;
  }

  const resp = await fetchImpl(tokenEndpoint, {
    method: 'POST',
    headers,
    body: params.toString(),
  });
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(body.error_description || body.error || `RFC 8693 token exchange failed with HTTP ${resp.status}`);
    err.code = body.error || 'token_exchange_error';
    err.status = resp.status;
    err.response = body;
    throw err;
  }

  return {
    accessToken: body.access_token,
    issuedTokenType: body.issued_token_type || TOKEN_TYPE_ACCESS_TOKEN,
    tokenType: body.token_type || 'Bearer',
    expiresIn: body.expires_in,
    scope: body.scope,
    raw: body,
  };
}

/**
 * Unrolls nested RFC 8693 §4.1 `act` claims from outermost (current actor) to innermost (initial actor)
 * into an ordered array `[{ sub, client_id }, ...]`.
 */
export function extractDelegationChain(tokenOrClaims) {
  let obj = tokenOrClaims;
  if (typeof tokenOrClaims === 'string') {
    const parts = tokenOrClaims.trim().split('.');
    if (parts.length !== 3) {
      throw new Error('extractDelegationChain expected a 3-part JWT or decoded claims object');
    }
    obj = decodeJSONBase64URL(parts[1]);
  }
  if (!isPlainObject(obj)) {
    return [];
  }

  let cur = isPlainObject(obj.act) ? obj.act : (typeof obj.sub === 'string' && !('iss' in obj) ? obj : null);
  const chain = [];
  const visited = new Set();

  for (let depth = 0; cur && depth < MAX_DELEGATION_DEPTH; depth++) {
    if (visited.has(cur)) {
      throw new Error('Cyclic act delegation claim detected');
    }
    visited.add(cur);
    const sub = typeof cur.sub === 'string' ? cur.sub.trim() : '';
    const clientId = typeof cur.client_id === 'string' ? cur.client_id.trim() : '';
    if (!sub && !clientId) break;
    const entry = { sub };
    if (clientId) {
      entry.client_id = clientId;
    }
    chain.push(entry);
    cur = isPlainObject(cur.act) ? cur.act : null;
  }

  return chain;
}

// ============================================================================
// 3. RFC 8417 Security Event Token (SET) & OpenID CAEP 1.0 Browser Guard
// ============================================================================

function validateSubjectId(subId) {
  if (!isPlainObject(subId) || typeof subId.format !== 'string') {
    throw new Error('SET sub_id must be an object with a format string');
  }
  switch (subId.format) {
    case 'iss_sub':
      if (!subId.iss || !subId.sub) throw new Error('sub_id iss_sub requires iss and sub');
      break;
    case 'opaque':
      if (!subId.id) throw new Error('sub_id opaque requires id');
      break;
    case 'email':
      if (!subId.email || !String(subId.email).includes('@')) throw new Error('sub_id email requires valid email');
      break;
    case 'session_id':
      if (!subId.session_id && !subId.id) throw new Error('sub_id session_id requires session_id or id');
      break;
    case 'scim':
    case 'uri':
      if (!subId.uri && !subId.id) throw new Error(`sub_id ${subId.format} requires uri or id`);
      break;
    default:
      throw new Error(`Unsupported SET sub_id format "${subId.format}"`);
  }
}

/**
 * Cryptographically verifies an RFC 8417 `secevent+jwt` Security Event Token, strictly rejecting
 * regular OAuth access tokens (`at+jwt`), OIDC ID tokens (`JWT`), `"none"`/`HS*` algorithms, and `exp` claims by default.
 */
export async function verifySecurityEventToken(tokenStr, options = {}) {
  const {
    verificationKey,
    jwks,
    expectedIssuer,
    expectedAudience,
    allowExpClaim = false,
    clockSkewSeconds = 60,
    nowSeconds,
    crypto: cryptoOverride,
  } = options;

  const cryptoImpl = resolveCrypto(cryptoOverride);
  if (typeof tokenStr !== 'string' || !tokenStr.trim() || tokenStr.length > MAX_TOKEN_CHARS) {
    throw new Error('Invalid or empty Security Event Token');
  }
  const parts = tokenStr.trim().split('.');
  if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
    throw new Error('Security Event Token must be a 3-segment compact JWS');
  }

  const header = decodeJSONBase64URL(parts[0]);
  if (Array.isArray(header.crit) && header.crit.length > 0) {
    throw new Error('Unsupported critical JWS header extension in SET');
  }
  const normTyp = String(header.typ || '').trim().toLowerCase().replace(/^application\//, '');
  if (normTyp !== SECURITY_EVENT_TOKEN_TYP) {
    throw new Error(`Invalid SET header typ "${header.typ || ''}": expected secevent+jwt`);
  }
  const alg = String(header.alg || '').trim();
  if (alg !== 'ES256' && alg !== 'EdDSA' && alg !== 'RS256') {
    throw new Error(`Unsupported or forbidden SET algorithm "${alg}"`);
  }

  const candidateKeys = [];
  if (verificationKey) {
    if (isPlainObject(verificationKey) && Array.isArray(verificationKey.keys)) {
      candidateKeys.push(...verificationKey.keys);
    } else if (Array.isArray(verificationKey)) {
      candidateKeys.push(...verificationKey);
    } else {
      candidateKeys.push(verificationKey);
    }
  }
  if (jwks) {
    const keysArr = Array.isArray(jwks) ? jwks : jwks.keys;
    if (Array.isArray(keysArr)) candidateKeys.push(...keysArr);
  }
  if (candidateKeys.length === 0) {
    throw new Error('verifySecurityEventToken requires verificationKey or jwks');
  }

  const signingInputBytes = utf8Encoder.encode(`${parts[0]}.${parts[1]}`);
  const sigBytes = base64URLToBytes(parts[2]);
  const verifyParams =
    alg === 'EdDSA'
      ? { name: 'Ed25519' }
      : alg === 'ES256'
        ? { name: 'ECDSA', hash: 'SHA-256' }
        : { name: 'RSASSA-PKCS1-v1_5' };

  let sigValid = false;
  for (const cand of candidateKeys) {
    if (isPlainObject(cand) && header.kid && cand.kid && cand.kid !== header.kid) {
      continue;
    }
    try {
      const pubKey = await importVerifyCryptoKey(cand, alg, cryptoImpl);
      const ok = await cryptoImpl.subtle.verify(verifyParams, pubKey, sigBytes, signingInputBytes);
      if (ok) {
        sigValid = true;
        break;
      }
    } catch {
      // Try next key in JWKS
    }
  }
  if (!sigValid) {
    throw new Error('Security Event Token signature verification failed');
  }

  const claims = decodeJSONBase64URL(parts[1]);

  // Prevent OAuth/OIDC token confusion even if typ was forged
  if ('nonce' in claims || 'at_hash' in claims || 'scope' in claims) {
    throw new Error('Forbidden OAuth/OIDC token claim present in Security Event Token');
  }
  if ('exp' in claims && claims.exp !== undefined && claims.exp !== null) {
    if (!allowExpClaim) {
      throw new Error('RFC 8417 §2.2: exp claim is disallowed in Security Event Token');
    }
    const now = typeof nowSeconds === 'number' ? nowSeconds : Math.floor(Date.now() / 1000);
    if (now >= Number(claims.exp) + clockSkewSeconds) {
      throw new Error('Security Event Token has expired');
    }
  }

  if (typeof claims.jti !== 'string' || !claims.jti.trim()) {
    throw new Error('SET requires non-empty jti');
  }
  if (typeof claims.iss !== 'string' || !claims.iss.trim()) {
    throw new Error('SET requires non-empty iss');
  }
  if (expectedIssuer && claims.iss !== expectedIssuer) {
    throw new Error(`SET iss mismatch: expected "${expectedIssuer}", got "${claims.iss}"`);
  }

  const audList = Array.isArray(claims.aud) ? claims.aud : typeof claims.aud === 'string' ? [claims.aud] : [];
  if (audList.length === 0) {
    throw new Error('SET requires aud claim');
  }
  if (expectedAudience && !audList.includes(expectedAudience)) {
    throw new Error(`SET aud does not include expected audience "${expectedAudience}"`);
  }

  if (typeof claims.iat !== 'number' || !Number.isFinite(claims.iat) || claims.iat <= 0) {
    throw new Error('SET requires valid numeric iat');
  }
  const nowSec = typeof nowSeconds === 'number' ? nowSeconds : Math.floor(Date.now() / 1000);
  if (claims.iat - nowSec > clockSkewSeconds) {
    throw new Error('SET iat is in the future');
  }

  if (claims.sub_id !== undefined) {
    validateSubjectId(claims.sub_id);
  } else if (typeof claims.sub !== 'string' || !claims.sub.trim()) {
    throw new Error('SET requires sub_id or sub claim');
  }

  if (!isPlainObject(claims.events) || Object.keys(claims.events).length === 0) {
    throw new Error('SET requires non-empty events map');
  }
  for (const [evtUri, evtPayload] of Object.entries(claims.events)) {
    if (!evtUri.trim() || !isPlainObject(evtPayload)) {
      throw new Error(`SET event "${evtUri}" payload must be a JSON object`);
    }
  }

  return {
    jti: claims.jti,
    iss: claims.iss,
    aud: audList,
    iat: claims.iat,
    toe: claims.toe,
    txn: claims.txn,
    sub_id: claims.sub_id,
    sub: claims.sub,
    events: claims.events,
    claims,
  };
}

/**
 * Polls an OpenID Shared Signals RFC 8936 endpoint (`POST /oauth/ssf/poll`), optionally verifying all returned SETs.
 */
export async function pollCAEPStream(options = {}) {
  const {
    pollEndpoint,
    streamId,
    ack = [],
    setErrs,
    maxEvents,
    returnImmediately = true,
    accessToken,
    verificationKey,
    jwks,
    expectedIssuer,
    expectedAudience,
    nowSeconds,
    headers: extraHeaders,
    crypto: cryptoOverride,
    fetch: fetchOverride,
  } = options;

  const fetchImpl = resolveFetch(fetchOverride);
  if (!pollEndpoint) {
    throw new Error('pollCAEPStream requires pollEndpoint');
  }

  const reqBody = {
    returnImmediately: Boolean(returnImmediately),
  };
  if (streamId) reqBody.stream_id = streamId;
  if (Array.isArray(ack) && ack.length > 0) reqBody.ack = ack;
  if (isPlainObject(setErrs) && Object.keys(setErrs).length > 0) reqBody.setErrs = setErrs;
  if (typeof maxEvents === 'number' && maxEvents > 0) reqBody.maxEvents = maxEvents;

  const headers = {
    'Content-Type': 'application/json',
    Accept: 'application/json',
    ...(extraHeaders || {}),
  };
  if (accessToken) {
    headers.Authorization = `Bearer ${accessToken}`;
  }

  const resp = await fetchImpl(pollEndpoint, {
    method: 'POST',
    headers,
    body: JSON.stringify(reqBody),
  });
  const body = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(body.description || body.err || `CAEP stream poll failed with HTTP ${resp.status}`);
    err.code = body.err || 'ssf_poll_error';
    err.status = resp.status;
    throw err;
  }

  const sets = isPlainObject(body.sets) ? body.sets : {};
  const jtis = Object.keys(sets);
  const verifiedSets = [];

  if (verificationKey || jwks) {
    for (const jti of jtis) {
      const verified = await verifySecurityEventToken(sets[jti], {
        verificationKey,
        jwks,
        expectedIssuer,
        expectedAudience,
        nowSeconds,
        crypto: cryptoOverride,
      });
      verifiedSets.push(verified);
    }
  }

  return {
    sets,
    jtis,
    verifiedSets,
    moreAvailable: Boolean(body.moreAvailable),
  };
}

/**
 * Browser Continuous Access Evaluation Guard evaluating incoming OpenID CAEP 1.0 SETs
 * against the active browser session token claims (`sub`, `iss`, `iat`, `auth_time`, `acr`).
 */
export class CAEPClientSessionGuard {
  constructor(options = {}) {
    this.requiredAcrs = Array.isArray(options.requiredAcrs) ? [...options.requiredAcrs] : [];
    this.onSessionRevoked = typeof options.onSessionRevoked === 'function' ? options.onSessionRevoked : null;
    this.onStepUpRequired = typeof options.onStepUpRequired === 'function' ? options.onStepUpRequired : null;
    this.onClaimsChanged = typeof options.onClaimsChanged === 'function' ? options.onClaimsChanged : null;
    this.seenJtis = new Set();

    this.sessionClaims = null;
    this.revoked = false;
    this.revocationReason = null;
    this.currentAcr = null;
    this.deviceCompliant = true;
    this.updatedClaims = {};

    if (options.activeToken) {
      this.setActiveSession(options.activeToken);
    }
  }

  setActiveSession(tokenOrClaims) {
    let claims = tokenOrClaims;
    if (typeof tokenOrClaims === 'string') {
      const parts = tokenOrClaims.trim().split('.');
      if (parts.length !== 3) {
        throw new Error('Active token must be a 3-part JWT or claims object');
      }
      claims = decodeJSONBase64URL(parts[1]);
    }
    if (!isPlainObject(claims)) {
      throw new Error('Active session claims must be an object');
    }
    this.sessionClaims = { ...claims };
    this.revoked = false;
    this.revocationReason = null;
    this.currentAcr = typeof claims.acr === 'string' ? claims.acr : null;
    this.deviceCompliant = true;
    this.updatedClaims = {};
    return this.evaluateSession();
  }

  matchesActiveSession(set) {
    if (!this.sessionClaims || !set) return false;
    const sc = this.sessionClaims;
    const subId = set.sub_id;

    if (isPlainObject(subId)) {
      switch (subId.format) {
        case 'iss_sub':
          return (!sc.iss || subId.iss === sc.iss) && (subId.sub === sc.sub || subId.sub === sc.account_id);
        case 'opaque':
          return subId.id === sc.sub || subId.id === sc.account_id;
        case 'email':
          return (
            Boolean(sc.email && String(subId.email).toLowerCase() === String(sc.email).toLowerCase()) ||
            String(subId.email).toLowerCase() === String(sc.sub || '').toLowerCase()
          );
        case 'session_id': {
          const sid = subId.session_id || subId.id;
          return sid === sc.sid || sid === sc.fid || sid === sc.jti;
        }
        case 'scim':
        case 'uri': {
          const rawUri = String(subId.uri || subId.id || '').trim();
          if (!rawUri) return false;
          const tail = rawUri.includes('/') ? rawUri.slice(rawUri.lastIndexOf('/') + 1) : rawUri;
          return (
            rawUri === sc.scim_uri ||
            rawUri === sc.sub ||
            tail === sc.sub ||
            tail === sc.account_id
          );
        }
        default:
          return false;
      }
    }
    return Boolean(set.sub && (set.sub === sc.sub || set.sub === sc.account_id));
  }

  tokenAnchorTimestamp() {
    if (!this.sessionClaims) return 0;
    const iat = typeof this.sessionClaims.iat === 'number' ? this.sessionClaims.iat : 0;
    const authTime = typeof this.sessionClaims.auth_time === 'number' ? this.sessionClaims.auth_time : 0;
    if (authTime > 0 && (iat <= 0 || authTime < iat)) {
      return authTime;
    }
    return iat;
  }

  ingestVerifiedSET(verifiedSet) {
    if (!verifiedSet || typeof verifiedSet.jti !== 'string') {
      throw new Error('ingestVerifiedSET requires a verified SET object');
    }
    if (this.seenJtis.has(verifiedSet.jti)) {
      return { matched: false, duplicate: true, ...this.evaluateSession() };
    }
    this.seenJtis.add(verifiedSet.jti);

    if (!this.matchesActiveSession(verifiedSet)) {
      return { matched: false, duplicate: false, ...this.evaluateSession() };
    }

    const anchorTs = this.tokenAnchorTimestamp();
    const defaultEvtTs =
      typeof verifiedSet.toe === 'number' && verifiedSet.toe > 0 ? verifiedSet.toe : verifiedSet.iat || 0;

    for (const [evtType, payload] of Object.entries(verifiedSet.events || {})) {
      const evtTs =
        typeof payload.event_timestamp === 'number' && payload.event_timestamp > 0
          ? payload.event_timestamp
          : defaultEvtTs;

      if (
        (evtType === CAEP_EVENT_SESSION_REVOKED ||
          evtType === 'https://schemas.openid.net/secevent/risc/event-type/sessions-revoked' ||
          evtType === 'https://schemas.openid.net/secevent/risc/event-type/account-disabled' ||
          evtType === 'https://schemas.openid.net/secevent/risc/event-type/account-purged' ||
          evtType === 'https://schemas.openid.net/secevent/risc/event-type/credential-compromise') &&
        evtTs >= anchorTs
      ) {
        this.revoked = true;
        this.revocationReason = evtType.includes('/risc/') ? 'risc_account_terminated' : 'caep_session_revoked';
        if (this.onSessionRevoked) this.onSessionRevoked({ reason: this.revocationReason, event: payload, set: verifiedSet });
      } else if (evtType === CAEP_EVENT_CREDENTIAL_CHANGE && evtTs >= anchorTs) {
        const changeType = String(payload.change_type || 'revoke').toLowerCase();
        if (changeType === 'revoke' || changeType === 'compromise' || changeType === 'delete') {
          this.revoked = true;
          this.revocationReason = 'caep_session_revoked';
          if (this.onSessionRevoked) this.onSessionRevoked({ reason: this.revocationReason, event: payload, set: verifiedSet });
        }
      } else if (evtType === CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE && evtTs >= anchorTs) {
        const compliant = String(payload.current_status || '').toLowerCase() === 'compliant';
        this.deviceCompliant = compliant;
        if (!compliant) {
          this.revoked = true;
          this.revocationReason = 'caep_session_revoked';
          if (this.onSessionRevoked) this.onSessionRevoked({ reason: this.revocationReason, event: payload, set: verifiedSet });
        }
      } else if (evtType === CAEP_EVENT_ASSURANCE_LEVEL_CHANGE && evtTs >= anchorTs) {
        if (typeof payload.current_level === 'string') {
          this.currentAcr = payload.current_level;
          if (this.requiredAcrs.length > 0 && !this.requiredAcrs.includes(this.currentAcr) && this.onStepUpRequired) {
            this.onStepUpRequired({
              currentAcr: this.currentAcr,
              requiredAcrs: [...this.requiredAcrs],
              event: payload,
              set: verifiedSet,
            });
          }
        }
      } else if (evtType === CAEP_EVENT_TOKEN_CLAIMS_CHANGE && evtTs >= anchorTs) {
        if (isPlainObject(payload.claims)) {
          this.updatedClaims = { ...this.updatedClaims, ...payload.claims };
          if (typeof payload.claims.acr === 'string') {
            this.currentAcr = payload.claims.acr;
          }
          if (this.onClaimsChanged) {
            this.onClaimsChanged({ claims: { ...this.updatedClaims }, event: payload, set: verifiedSet });
          }
        }
      }
    }

    return { matched: true, duplicate: false, ...this.evaluateSession() };
  }

  async ingestSignedSET(rawSetJwt, verifyOptions = {}) {
    const verified = await verifySecurityEventToken(rawSetJwt, verifyOptions);
    return this.ingestVerifiedSET(verified);
  }

  evaluateSession() {
    if (!this.sessionClaims) {
      return {
        active: false,
        revoked: false,
        stepUpRequired: false,
        currentAcr: null,
        deviceCompliant: this.deviceCompliant,
        updatedClaims: {},
        action: 'unauthenticated',
        reason: 'no_active_session',
      };
    }
    if (this.revoked || !this.deviceCompliant) {
      return {
        active: false,
        revoked: true,
        stepUpRequired: false,
        currentAcr: this.currentAcr,
        deviceCompliant: this.deviceCompliant,
        updatedClaims: { ...this.updatedClaims },
        action: 'revoke',
        reason: this.revocationReason || 'caep_session_revoked',
      };
    }
    const stepUpRequired =
      this.requiredAcrs.length > 0 && (!this.currentAcr || !this.requiredAcrs.includes(this.currentAcr));
    return {
      active: !stepUpRequired,
      revoked: false,
      stepUpRequired,
      currentAcr: this.currentAcr,
      deviceCompliant: this.deviceCompliant,
      updatedClaims: { ...this.updatedClaims },
      action: stepUpRequired ? 'step_up' : 'allow',
      reason: stepUpRequired ? 'insufficient_user_authentication' : null,
    };
  }
}
