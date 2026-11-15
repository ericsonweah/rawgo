'use strict';

import { bytesToBase64URL, base64URLToBytes } from './passkeys.js';
import { computeJWKThumbprintSHA256 } from './dpop.js';

export const GNAP_PROOF_JWS_DETACHED = 'jwsd';
export const GNAP_BINDING_JWS_TYP = 'gnap-binding+jws';
export const GNAP_ROTATION_JWS_TYP = 'gnap-binding-rotation+jws';
export const GNAP_HASH_METHOD_SHA256 = 'sha-256';
export const GNAP_HASH_METHOD_SHA512 = 'sha-512';

export const PQ_HYBRID_SUITE_X25519_MLKEM768 = 'X25519MLKEM768-AES256GCM-v1';
export const PQ_HYBRID_HKDF_DOMAIN_INFO = 'RawGo-X25519MLKEM768-AES256GCM-v1';
export const CLIENT_ENVELOPE_SUITE_P256 = 'P256-HKDF-AES256GCM-v1';

const encoder = new TextEncoder();
const decoder = new TextDecoder();

function getWebCrypto() {
  const c = globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new Error('RawGo GNAP/PQHybrid requires WebCrypto (crypto.subtle)');
  }
  return c;
}

function randomBase64URL(byteLength = 24) {
  const c = getWebCrypto();
  const buf = new Uint8Array(byteLength);
  c.getRandomValues(buf);
  return bytesToBase64URL(buf);
}

function concatBytes(...chunks) {
  let total = 0;
  for (const c of chunks) {
    total += c.byteLength;
  }
  const out = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.byteLength;
  }
  return out;
}

function constantTimeEqualStrings(a, b) {
  if (typeof a !== 'string' || typeof b !== 'string') return false;
  const ba = encoder.encode(a);
  const bb = encoder.encode(b);
  if (ba.length !== bb.length) return false;
  let diff = 0;
  for (let i = 0; i < ba.length; i++) {
    diff |= ba[i] ^ bb[i];
  }
  return diff === 0;
}

export function normalizeGNAPTargetURI(rawURI) {
  const s = String(rawURI || '').trim();
  if (!s) {
    throw new Error('GNAP target URI is required');
  }
  const u = new URL(s);
  u.hash = '';
  if ((u.protocol === 'https:' && u.port === '443') || (u.protocol === 'http:' && u.port === '80')) {
    u.port = '';
  }
  return u.toString();
}

export async function generateGNAPClientKeyPair(options = {}) {
  const c = getWebCrypto();
  const extractable = Boolean(options.extractable);
  const keyPair = await c.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    extractable,
    ['sign', 'verify']
  );
  const exportedPub = await c.subtle.exportKey('jwk', keyPair.publicKey);
  const jkt = await computeJWKThumbprintSHA256(exportedPub);
  const kid = options.kid ? String(options.kid).trim() : jkt;
  const publicJWK = {
    kty: 'EC',
    crv: 'P-256',
    x: exportedPub.x,
    y: exportedPub.y,
    kid,
  };
  return {
    privateKey: keyPair.privateKey,
    publicKey: keyPair.publicKey,
    publicJWK,
    jkt,
    kid,
    proof: GNAP_PROOF_JWS_DETACHED,
  };
}

export async function computeGNAPAccessTokenHash(tokenValue) {
  const tok = String(tokenValue || '').trim();
  if (!tok) {
    throw new Error('GNAP token value is required to compute ath');
  }
  const c = getWebCrypto();
  const digest = await c.subtle.digest('SHA-256', encoder.encode(tok));
  return bytesToBase64URL(new Uint8Array(digest));
}

export async function computeGNAPInteractHash({
  clientNonce,
  asNonce,
  interactRef,
  grantEndpointURI,
  hashMethod = GNAP_HASH_METHOD_SHA256,
} = {}) {
  const cNonce = String(clientNonce || '').trim();
  const sNonce = String(asNonce || '').trim();
  const iRef = String(interactRef || '').trim();
  const gURI = normalizeGNAPTargetURI(grantEndpointURI);
  if (!cNonce || !sNonce || !iRef || !gURI) {
    throw new Error('clientNonce, asNonce, interactRef, and grantEndpointURI are all required');
  }

  const algNorm = String(hashMethod || GNAP_HASH_METHOD_SHA256).trim().toLowerCase();
  let subtleAlg;
  if (algNorm === 'sha-256' || algNorm === 'sha256') {
    subtleAlg = 'SHA-256';
  } else if (algNorm === 'sha-512' || algNorm === 'sha512') {
    subtleAlg = 'SHA-512';
  } else {
    throw new Error(`Unsupported GNAP hash_method: ${hashMethod}`);
  }

  const input = `${cNonce}\n${sNonce}\n${iRef}\n${gURI}`;
  const c = getWebCrypto();
  const digest = await c.subtle.digest(subtleAlg, encoder.encode(input));
  return bytesToBase64URL(new Uint8Array(digest));
}

export async function verifyGNAPInteractCallback({
  callbackURL,
  clientNonce,
  asNonce,
  grantEndpointURI,
  hashMethod = GNAP_HASH_METHOD_SHA256,
} = {}) {
  const parsed = new URL(String(callbackURL || ''));
  const interactRef = parsed.searchParams.get('interact_ref') || '';
  const callbackHash = parsed.searchParams.get('hash') || '';
  if (!interactRef || !callbackHash) {
    throw new Error('GNAP callback URL missing interact_ref or hash parameter');
  }
  const expected = await computeGNAPInteractHash({
    clientNonce,
    asNonce,
    interactRef,
    grantEndpointURI,
    hashMethod,
  });
  if (!constantTimeEqualStrings(expected, callbackHash)) {
    throw new Error('GNAP RFC 9635 §4.2 interaction hash mismatch');
  }
  return { interactRef, hash: callbackHash };
}

function normalizeBodyBytes(body) {
  if (body == null || body === '') return new Uint8Array(0);
  if (body instanceof Uint8Array) return body;
  if (body instanceof ArrayBuffer) return new Uint8Array(body);
  if (ArrayBuffer.isView(body)) {
    return new Uint8Array(body.buffer, body.byteOffset, body.byteLength);
  }
  if (typeof body === 'string') return encoder.encode(body);
  return encoder.encode(JSON.stringify(body));
}

export async function createGNAPDetachedJWS({
  privateKey,
  kid,
  publicJWK,
  method = 'POST',
  uri,
  body,
  accessToken,
  nonce,
  created,
  typ = GNAP_BINDING_JWS_TYP,
} = {}) {
  if (!privateKey) {
    throw new Error('createGNAPDetachedJWS requires a WebCrypto ECDSA P-256 privateKey');
  }
  const c = getWebCrypto();
  const targetURI = normalizeGNAPTargetURI(uri);
  const createdSec = created != null ? Math.floor(Number(created)) : Math.floor(Date.now() / 1000);
  const proofNonce = nonce ? String(nonce).trim() : randomBase64URL(16);

  const header = {
    typ,
    alg: 'ES256',
    htm: String(method || 'POST').toUpperCase(),
    uri: targetURI,
    created: createdSec,
    nonce: proofNonce,
  };
  if (kid) {
    header.kid = String(kid).trim();
  }
  if (publicJWK && typeof publicJWK === 'object') {
    header.jwk = publicJWK;
  }
  if (accessToken) {
    header.ath = await computeGNAPAccessTokenHash(accessToken);
  }

  const b64Header = bytesToBase64URL(encoder.encode(JSON.stringify(header)));
  const rawBody = normalizeBodyBytes(body);
  let b64Payload = '';
  if (rawBody.byteLength > 0) {
    const bodyDigest = await c.subtle.digest('SHA-256', rawBody);
    b64Payload = bytesToBase64URL(new Uint8Array(bodyDigest));
  }

  const signingInput = encoder.encode(`${b64Header}.${b64Payload}`);
  const sigBuf = await c.subtle.sign(
    { name: 'ECDSA', hash: 'SHA-256' },
    privateKey,
    signingInput
  );
  const b64Sig = bytesToBase64URL(new Uint8Array(sigBuf));
  return `${b64Header}..${b64Sig}`;
}

export async function requestGNAPGrant({
  txEndpoint,
  access,
  label,
  interact,
  subject,
  clientKey,
  instanceId,
  fetchImpl = globalThis.fetch,
} = {}) {
  if (typeof fetchImpl !== 'function') {
    throw new Error('fetch implementation is required');
  }
  if (!clientKey || !clientKey.privateKey || !clientKey.publicJWK) {
    throw new Error('clientKey from generateGNAPClientKeyPair() is required');
  }
  if (!Array.isArray(access) || access.length === 0) {
    throw new Error('access must be a non-empty array of GNAP AccessRight objects');
  }

  const normalizedEndpoint = normalizeGNAPTargetURI(txEndpoint);
  let clientNonce = null;
  let interactPayload;

  if (interact) {
    interactPayload = {
      start: Array.isArray(interact.start) ? [...interact.start] : ['redirect'],
    };
    if (interact.finish) {
      clientNonce = interact.finish.nonce ? String(interact.finish.nonce) : randomBase64URL(24);
      interactPayload.finish = {
        method: interact.finish.method || 'redirect',
        uri: interact.finish.uri,
        nonce: clientNonce,
        hash_method: interact.finish.hash_method || GNAP_HASH_METHOD_SHA256,
      };
    }
  }

  const payload = {
    access_token: {
      access,
      ...(label ? { label } : {}),
    },
    client: instanceId
      ? instanceId
      : {
          key: {
            proof: GNAP_PROOF_JWS_DETACHED,
            jwk: clientKey.publicJWK,
          },
        },
    ...(interactPayload ? { interact: interactPayload } : {}),
    ...(subject ? { subject } : {}),
  };

  const bodyText = JSON.stringify(payload);
  const detachedJWS = await createGNAPDetachedJWS({
    privateKey: clientKey.privateKey,
    kid: clientKey.kid,
    method: 'POST',
    uri: normalizedEndpoint,
    body: bodyText,
  });

  const resp = await fetchImpl(normalizedEndpoint, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json',
      'Detached-JWS': detachedJWS,
    },
    body: bodyText,
  });

  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(data.error_description || data.error || `GNAP tx failed (${resp.status})`);
    err.status = resp.status;
    err.code = data.error || 'gnap_error';
    throw err;
  }

  return {
    data,
    clientNonce,
    grantEndpointURI: normalizedEndpoint,
  };
}

export async function continueGNAPGrant({
  continueURI,
  continueToken,
  interactRef,
  hash,
  clientKey,
  fetchImpl = globalThis.fetch,
} = {}) {
  if (typeof fetchImpl !== 'function') {
    throw new Error('fetch implementation is required');
  }
  if (!continueURI || !continueToken) {
    throw new Error('continueURI and continueToken are required');
  }
  if (!clientKey || !clientKey.privateKey) {
    throw new Error('clientKey with privateKey is required');
  }

  const targetURI = normalizeGNAPTargetURI(continueURI);
  const hasBody = Boolean(interactRef || hash);
  const bodyText = hasBody
    ? JSON.stringify({
        ...(interactRef ? { interact_ref: interactRef } : {}),
        ...(hash ? { hash } : {}),
      })
    : '';

  const detachedJWS = await createGNAPDetachedJWS({
    privateKey: clientKey.privateKey,
    kid: clientKey.kid,
    method: 'POST',
    uri: targetURI,
    body: bodyText,
    accessToken: continueToken,
  });

  const headers = {
    Authorization: `GNAP ${continueToken}`,
    Accept: 'application/json',
    'Detached-JWS': detachedJWS,
  };
  if (hasBody) {
    headers['Content-Type'] = 'application/json';
  }

  const resp = await fetchImpl(targetURI, {
    method: 'POST',
    headers,
    ...(hasBody ? { body: bodyText } : {}),
  });

  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(data.error_description || data.error || `GNAP continue failed (${resp.status})`);
    err.status = resp.status;
    err.code = data.error || 'gnap_continue_error';
    throw err;
  }
  return data;
}

export async function rotateGNAPToken({
  rotateURI,
  accessToken,
  clientKey,
  fetchImpl = globalThis.fetch,
} = {}) {
  if (typeof fetchImpl !== 'function') {
    throw new Error('fetch implementation is required');
  }
  if (!rotateURI || !accessToken || !clientKey?.privateKey) {
    throw new Error('rotateURI, accessToken, and clientKey.privateKey are required');
  }

  const targetURI = normalizeGNAPTargetURI(rotateURI);
  const detachedJWS = await createGNAPDetachedJWS({
    privateKey: clientKey.privateKey,
    kid: clientKey.kid,
    method: 'POST',
    uri: targetURI,
    accessToken,
    typ: GNAP_ROTATION_JWS_TYP,
  });

  const resp = await fetchImpl(targetURI, {
    method: 'POST',
    headers: {
      Authorization: `GNAP ${accessToken}`,
      Accept: 'application/json',
      'Detached-JWS': detachedJWS,
    },
  });

  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(data.error_description || data.error || `GNAP rotate failed (${resp.status})`);
    err.status = resp.status;
    err.code = data.error || 'gnap_rotate_error';
    throw err;
  }
  return data;
}

export async function revokeGNAPToken({
  revokeURI,
  accessToken,
  clientKey,
  fetchImpl = globalThis.fetch,
} = {}) {
  if (typeof fetchImpl !== 'function') {
    throw new Error('fetch implementation is required');
  }
  if (!revokeURI || !accessToken || !clientKey?.privateKey) {
    throw new Error('revokeURI, accessToken, and clientKey.privateKey are required');
  }

  const targetURI = normalizeGNAPTargetURI(revokeURI);
  const detachedJWS = await createGNAPDetachedJWS({
    privateKey: clientKey.privateKey,
    kid: clientKey.kid,
    method: 'POST',
    uri: targetURI,
    accessToken,
  });

  const resp = await fetchImpl(targetURI, {
    method: 'POST',
    headers: {
      Authorization: `GNAP ${accessToken}`,
      Accept: 'application/json',
      'Detached-JWS': detachedJWS,
    },
  });

  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const err = new Error(data.error_description || data.error || `GNAP revoke failed (${resp.status})`);
    err.status = resp.status;
    err.code = data.error || 'gnap_revoke_error';
    throw err;
  }
  return data;
}

export async function fetchWithGNAPBoundToken(url, options = {}) {
  const {
    accessToken,
    clientKey,
    fetchImpl = globalThis.fetch,
    method = 'GET',
    headers: rawHeaders = {},
    body,
    ...rest
  } = options;

  if (typeof fetchImpl !== 'function') {
    throw new Error('fetch implementation is required');
  }
  if (!accessToken || !clientKey?.privateKey) {
    throw new Error('accessToken and clientKey.privateKey are required for GNAP bound requests');
  }

  const targetURI = normalizeGNAPTargetURI(url);
  const bodyBytes = normalizeBodyBytes(body);
  const detachedJWS = await createGNAPDetachedJWS({
    privateKey: clientKey.privateKey,
    kid: clientKey.kid,
    method,
    uri: targetURI,
    body: bodyBytes,
    accessToken,
  });

  const mergedHeaders = new Headers(rawHeaders);
  mergedHeaders.set('Authorization', `GNAP ${accessToken}`);
  mergedHeaders.set('Detached-JWS', detachedJWS);

  return fetchImpl(targetURI, {
    ...rest,
    method: String(method).toUpperCase(),
    headers: mergedHeaders,
    ...(bodyBytes.byteLength > 0 ? { body: bodyBytes } : {}),
  });
}

// ============================================================================
// Classical & Hybrid Post-Quantum Envelope WebCrypto Client Helpers
// ============================================================================

function buildEnvelopeGCMAAD(domainInfo, kid, ekClassic, kemCiphertext, callerAAD) {
  const domBytes = encoder.encode(domainInfo);
  const kidBytes = encoder.encode(String(kid || ''));
  const kidLen = new Uint8Array(2);
  new DataView(kidLen.buffer).setUint16(0, kidBytes.byteLength, false);

  const aadBytes = normalizeBodyBytes(callerAAD);
  const aadLen = new Uint8Array(8);
  new DataView(aadLen.buffer).setBigUint64(0, BigInt(aadBytes.byteLength), false);

  return concatBytes(domBytes, kidLen, kidBytes, ekClassic, kemCiphertext, aadLen, aadBytes);
}

export async function deriveHybridEnvelopeKey({
  mlkemSharedSecret,
  classicSharedSecret,
  ephemeralPublicBytes,
  recipientPublicBytes,
  mlkemEncapsKeyBytes,
  domainInfo = PQ_HYBRID_HKDF_DOMAIN_INFO,
} = {}) {
  const c = getWebCrypto();
  const ssPQ = mlkemSharedSecret instanceof Uint8Array ? mlkemSharedSecret : new Uint8Array(0);
  const ssClassic = classicSharedSecret instanceof Uint8Array ? classicSharedSecret : new Uint8Array(0);
  if (ssClassic.byteLength === 0) {
    throw new Error('classicSharedSecret must be non-empty');
  }

  let ekKemHash = new Uint8Array(0);
  if (mlkemEncapsKeyBytes instanceof Uint8Array && mlkemEncapsKeyBytes.byteLength > 0) {
    ekKemHash = new Uint8Array(await c.subtle.digest('SHA-256', mlkemEncapsKeyBytes));
  }

  // Matches RawGo Go stdlib combiner:
  // ss_mlkem || ss_classic || ek_classic || pk_classic || sha256(ek_mlkem)
  const ikm = concatBytes(
    ssPQ,
    ssClassic,
    ephemeralPublicBytes || new Uint8Array(0),
    recipientPublicBytes || new Uint8Array(0),
    ekKemHash
  );

  const baseKey = await c.subtle.importKey('raw', ikm, 'HKDF', false, ['deriveKey']);
  return c.subtle.deriveKey(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: new Uint8Array(0),
      info: encoder.encode(domainInfo),
    },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt']
  );
}

export async function generateClientEnvelopeKeyPair(options = {}) {
  const c = getWebCrypto();
  const keyPair = await c.subtle.generateKey(
    { name: 'ECDH', namedCurve: 'P-256' },
    true,
    ['deriveBits']
  );
  const rawPub = new Uint8Array(await c.subtle.exportKey('raw', keyPair.publicKey));
  const pubHash = new Uint8Array(await c.subtle.digest('SHA-256', rawPub));
  const kid = options.kid ? String(options.kid).trim() : `env_${bytesToBase64URL(pubHash.slice(0, 12))}`;
  return {
    kid,
    publicKey: keyPair.publicKey,
    privateKey: keyPair.privateKey,
    rawPublicBytes: rawPub,
    mlkemEncapsKeyBytes: options.mlkemEncapsKeyBytes || new Uint8Array(0),
  };
}

export async function sealClientHybridEnvelope({
  recipientPublicKey,
  recipientRawPublicBytes,
  recipientKID = '',
  mlkemEncapsKeyBytes = new Uint8Array(0),
  kemEncapsulate = null,
  plaintext,
  aad = new Uint8Array(0),
} = {}) {
  const c = getWebCrypto();
  if (!recipientPublicKey) {
    throw new Error('recipientPublicKey is required');
  }

  const pkBytes =
    recipientRawPublicBytes instanceof Uint8Array && recipientRawPublicBytes.byteLength > 0
      ? recipientRawPublicBytes
      : new Uint8Array(await c.subtle.exportKey('raw', recipientPublicKey));

  const ephPair = await c.subtle.generateKey(
    { name: 'ECDH', namedCurve: 'P-256' },
    true,
    ['deriveBits']
  );
  const ekClassic = new Uint8Array(await c.subtle.exportKey('raw', ephPair.publicKey));
  const ssClassic = new Uint8Array(
    await c.subtle.deriveBits({ name: 'ECDH', public: recipientPublicKey }, ephPair.privateKey, 256)
  );

  let ssMLKEM = new Uint8Array(0);
  let ctMLKEM = new Uint8Array(0);
  let suite = CLIENT_ENVELOPE_SUITE_P256;
  let domainInfo = CLIENT_ENVELOPE_SUITE_P256;

  if (typeof kemEncapsulate === 'function') {
    const kemOut = await kemEncapsulate(mlkemEncapsKeyBytes);
    ssMLKEM = kemOut.sharedSecret;
    ctMLKEM = kemOut.ciphertext;
    suite = PQ_HYBRID_SUITE_X25519_MLKEM768;
    domainInfo = PQ_HYBRID_HKDF_DOMAIN_INFO;
  }

  const aesKey = await deriveHybridEnvelopeKey({
    mlkemSharedSecret: ssMLKEM,
    classicSharedSecret: ssClassic,
    ephemeralPublicBytes: ekClassic,
    recipientPublicBytes: pkBytes,
    mlkemEncapsKeyBytes,
    domainInfo,
  });

  const nonce = new Uint8Array(12);
  c.getRandomValues(nonce);
  const gcmAAD = buildEnvelopeGCMAAD(domainInfo, recipientKID, ekClassic, ctMLKEM, aad);
  const ptBytes = normalizeBodyBytes(plaintext);
  const ctBuf = await c.subtle.encrypt(
    { name: 'AES-GCM', iv: nonce, additionalData: gcmAAD, tagLength: 128 },
    aesKey,
    ptBytes
  );

  return {
    suite,
    kid: recipientKID,
    ephemeralPubB64: bytesToBase64URL(ekClassic),
    kemCiphertextB64: ctMLKEM.byteLength > 0 ? bytesToBase64URL(ctMLKEM) : '',
    nonceB64: bytesToBase64URL(nonce),
    ciphertextB64: bytesToBase64URL(new Uint8Array(ctBuf)),
  };
}

export async function openClientHybridEnvelope({
  recipientPrivateKey,
  recipientRawPublicBytes,
  recipientKID = '',
  mlkemEncapsKeyBytes = new Uint8Array(0),
  kemDecapsulate = null,
  envelope,
  aad = new Uint8Array(0),
  asText = false,
} = {}) {
  const c = getWebCrypto();
  if (!recipientPrivateKey || !envelope || typeof envelope !== 'object') {
    throw new Error('recipientPrivateKey and envelope are required');
  }
  if (recipientKID && envelope.kid && recipientKID !== envelope.kid) {
    throw new Error('Envelope kid mismatch');
  }

  const ekClassic = base64URLToBytes(envelope.ephemeralPubB64 || '');
  const ctMLKEM = envelope.kemCiphertextB64 ? base64URLToBytes(envelope.kemCiphertextB64) : new Uint8Array(0);
  const nonce = base64URLToBytes(envelope.nonceB64 || '');
  const ciphertext = base64URLToBytes(envelope.ciphertextB64 || '');
  if (nonce.byteLength !== 12 || ciphertext.byteLength < 16) {
    throw new Error('Invalid envelope nonce or ciphertext');
  }

  const ephPubKey = await c.subtle.importKey(
    'raw',
    ekClassic,
    { name: 'ECDH', namedCurve: 'P-256' },
    false,
    []
  );
  const ssClassic = new Uint8Array(
    await c.subtle.deriveBits({ name: 'ECDH', public: ephPubKey }, recipientPrivateKey, 256)
  );

  let ssMLKEM = new Uint8Array(0);
  let domainInfo = CLIENT_ENVELOPE_SUITE_P256;
  if (envelope.suite === PQ_HYBRID_SUITE_X25519_MLKEM768) {
    if (typeof kemDecapsulate !== 'function' || ctMLKEM.byteLength === 0) {
      throw new Error('Hybrid PQ envelope requires kemDecapsulate provider');
    }
    ssMLKEM = await kemDecapsulate(ctMLKEM);
    domainInfo = PQ_HYBRID_HKDF_DOMAIN_INFO;
  } else if (envelope.suite !== CLIENT_ENVELOPE_SUITE_P256) {
    throw new Error(`Unsupported envelope suite: ${envelope.suite}`);
  }

  const aesKey = await deriveHybridEnvelopeKey({
    mlkemSharedSecret: ssMLKEM,
    classicSharedSecret: ssClassic,
    ephemeralPublicBytes: ekClassic,
    recipientPublicBytes: recipientRawPublicBytes,
    mlkemEncapsKeyBytes,
    domainInfo,
  });

  const gcmAAD = buildEnvelopeGCMAAD(domainInfo, envelope.kid || '', ekClassic, ctMLKEM, aad);
  const plainBuf = await c.subtle.decrypt(
    { name: 'AES-GCM', iv: nonce, additionalData: gcmAAD, tagLength: 128 },
    aesKey,
    ciphertext
  );
  const bytes = new Uint8Array(plainBuf);
  return asText ? decoder.decode(bytes) : bytes;
}
