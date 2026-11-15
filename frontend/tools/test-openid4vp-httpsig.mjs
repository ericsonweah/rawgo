#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  HTTP_SIG_ALG_ECDSA_P256_SHA256,
  HTTP_SIG_ALG_ED25519,
  HTTP_SIG_ALG_HMAC_SHA256,
  HTTP_SIG_ALG_RSA_PSS_SHA512,
  HTTP_SIG_ALG_RSA_V1_5_SHA256,
  JWE_ALG_ECDH_ES,
  JWE_ALG_ECDH_ES_A256KW,
  JWE_ALG_RSA_OAEP_256,
  OPENID4VP_MODE_DIRECT_POST,
  OPENID4VP_MODE_DIRECT_POST_JWT,
  OPENID4VP_RESPONSE_TYPE,
  OPENID4VP_RESP_JWE_TYP,
  SDJWT_KB_TYP,
  SDJWT_TYP,
  SDJWT_VC_TYP,
  base64URLToBytes,
  buildRFC9421SignatureBase,
  buildVPAuthorizationResponse,
  bytesToBase64URL,
  computeContentDigestSHA256,
  decryptVPResponseJWE,
  evaluateDCQLQuery,
  inspectWebAuthnAttestation,
  parseSDJWT,
  signHTTPMessageRFC9421,
  verifyHTTPMessageRFC9421,
} from '../auth/index.js';
import { RAWGO_FRONTEND_VERSION } from '../index.js';

const encoder = new TextEncoder();
const decoder = new TextDecoder();

function decodeJWTPart(part) {
  return JSON.parse(decoder.decode(base64URLToBytes(part)));
}

async function sha256B64U(ascii) {
  const dig = await globalThis.crypto.subtle.digest('SHA-256', encoder.encode(ascii));
  return bytesToBase64URL(new Uint8Array(dig));
}

async function createMockIssuedSDJWT(issuerPrivKey, holderPubJWK, vct, plainClaims, sdDisclosures) {
  const disclosureSegments = [];
  const sdDigests = [];
  for (const [salt, claimName, claimValue] of sdDisclosures) {
    const raw = bytesToBase64URL(encoder.encode(JSON.stringify([salt, claimName, claimValue])));
    disclosureSegments.push(raw);
    sdDigests.push(await sha256B64U(raw));
  }
  const header = { alg: 'ES256', typ: SDJWT_TYP };
  const payload = {
    iss: 'https://issuer.rawgo.example',
    vct,
    iat: 1760000000,
    exp: 1960000000,
    cnf: { jwk: holderPubJWK },
    _sd_alg: 'sha-256',
    _sd: sdDigests,
    ...plainClaims,
  };
  const h = bytesToBase64URL(encoder.encode(JSON.stringify(header)));
  const p = bytesToBase64URL(encoder.encode(JSON.stringify(payload)));
  const input = `${h}.${p}`;
  const sig = await globalThis.crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, issuerPrivKey, encoder.encode(input));
  const jws = `${input}.${bytesToBase64URL(new Uint8Array(sig))}`;
  return `${jws}~${disclosureSegments.join('~')}~`;
}

// Minimal CBOR encoder for constructing binary WebAuthn attestationObject test fixtures.
function encodeCBORHead(major, len) {
  if (len < 24) return new Uint8Array([(major << 5) | len]);
  if (len < 256) return new Uint8Array([(major << 5) | 24, len]);
  if (len < 65536) return new Uint8Array([(major << 5) | 25, (len >> 8) & 0xff, len & 0xff]);
  const out = new Uint8Array(5);
  out[0] = (major << 5) | 26;
  new DataView(out.buffer).setUint32(1, len >>> 0, false);
  return out;
}

function concatU8(...parts) {
  let n = 0;
  for (const p of parts) n += p.byteLength;
  const out = new Uint8Array(n);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.byteLength;
  }
  return out;
}

function encodeCBORValue(v) {
  if (typeof v === 'number' && Number.isInteger(v)) {
    if (v >= 0) return encodeCBORHead(0, v);
    return encodeCBORHead(1, -1 - v);
  }
  if (v instanceof Uint8Array) {
    return concatU8(encodeCBORHead(2, v.byteLength), v);
  }
  if (typeof v === 'string') {
    const u8 = encoder.encode(v);
    return concatU8(encodeCBORHead(3, u8.byteLength), u8);
  }
  if (Array.isArray(v)) {
    return concatU8(encodeCBORHead(4, v.length), ...v.map(encodeCBORValue));
  }
  if (v && typeof v === 'object') {
    const entries = Object.entries(v);
    const chunks = [encodeCBORHead(5, entries.length)];
    for (const [k, val] of entries) {
      chunks.push(encodeCBORValue(k), encodeCBORValue(val));
    }
    return concatU8(...chunks);
  }
  throw new Error(`Unsupported test CBOR value: ${typeof v}`);
}

function buildTestAuthData({ rpId = 'example.com', flags = 0x45, signCount = 7, aaguidHex = '2fc0579f811347eab116bb5a8db9202a' }) {
  const rpHash = new Uint8Array(32).fill(0xab);
  rpHash[0] = rpId.charCodeAt(0);
  const header = new Uint8Array(37);
  header.set(rpHash, 0);
  header[32] = flags;
  new DataView(header.buffer).setUint32(33, signCount >>> 0, false);
  if ((flags & 0x40) === 0) return header;

  const aaguid = new Uint8Array(16);
  for (let i = 0; i < 16; i++) {
    aaguid[i] = Number.parseInt(aaguidHex.slice(i * 2, i * 2 + 2), 16);
  }
  const credId = encoder.encode('cred-test-01');
  const credLen = new Uint8Array([0x00, credId.byteLength]);
  const dummyCOSEKey = encodeCBORValue({ kty: 2, alg: -7 });
  return concatU8(header, aaguid, credLen, credId, dummyCOSEKey);
}

assert.equal(RAWGO_FRONTEND_VERSION, '1.12.0', '@rawgo/frontend version must be 1.12.0');

// ============================================================================
// 1. DCQL Evaluator (`evaluateDCQLQuery`)
// ============================================================================
{
  const walletCredentials = [
    {
      format: SDJWT_TYP,
      vct: 'urn:rawgo:credential:identity:1',
      claims: {
        given_name: 'Ada',
        family_name: 'Lovelace',
        age_over_21: true,
        address: { country: 'US', locality: 'Boston' },
        nationalities: ['GB', 'US'],
      },
    },
    {
      format: SDJWT_VC_TYP,
      vct: 'urn:rawgo:credential:employee:1',
      claims: {
        department: 'Cryptography',
        clearance: 3,
      },
    },
  ];

  const dcqlQuery = {
    credentials: [
      {
        id: 'pid_cred',
        format: SDJWT_TYP,
        meta: { vct_values: ['urn:rawgo:credential:identity:1'] },
        claims: [
          { id: 'first_name', path: ['given_name'] },
          { id: 'country', path: ['address', 'country'], values: ['US', 'CA'] },
          { id: 'second_nat', path: ['nationalities', 1], values: ['US'] },
        ],
      },
      {
        id: 'emp_cred',
        format: SDJWT_VC_TYP,
        meta: { vct_values: ['urn:rawgo:credential:employee:1'] },
        claims: [
          { path: ['department'], values: ['Cryptography'] },
        ],
      },
      {
        id: 'driver_license',
        format: SDJWT_TYP,
        meta: { vct_values: ['urn:org.iso.18013.5.1.mDL'] },
        claims: [{ path: ['driving_privileges'] }],
      },
    ],
    credential_sets: [
      {
        options: [['driver_license'], ['pid_cred', 'emp_cred']],
        required: true,
      },
      {
        options: [['driver_license']],
        required: false,
      },
    ],
  };

  const res = evaluateDCQLQuery(dcqlQuery, walletCredentials);
  assert.equal(res.satisfied, true);
  assert.equal(res.extractedClaims.pid_cred.first_name, 'Ada');
  assert.equal(res.extractedClaims.pid_cred.country, 'US');
  assert.equal(res.extractedClaims.pid_cred.second_nat, 'US');
  assert.equal(res.extractedClaims.emp_cred.department, 'Cryptography');
  assert.equal(res.missingQueryIds.length, 0);

  // Unsatisfied required credential_set must return satisfied: false
  const strictFail = evaluateDCQLQuery(
    {
      credentials: dcqlQuery.credentials,
      credential_sets: [{ options: [['driver_license']], required: true }],
    },
    walletCredentials,
  );
  assert.equal(strictFail.satisfied, false);
  assert.deepEqual(strictFail.missingQueryIds, ['driver_license']);
}

// ============================================================================
// 2. OpenID4VP Wallet Response Builder (`direct_post` & `direct_post.jwt`)
// ============================================================================
{
  const issuerKP = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const holderKP = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const holderPubFull = await globalThis.crypto.subtle.exportKey('jwk', holderKP.publicKey);
  const holderPubJWK = { kty: 'EC', crv: 'P-256', x: holderPubFull.x, y: holderPubFull.y };

  const rawSDJWT = await createMockIssuedSDJWT(
    issuerKP.privateKey,
    holderPubJWK,
    'urn:rawgo:credential:identity:1',
    { sub: 'acct-ada' },
    [
      ['salt-given', 'given_name', 'Ada'],
      ['salt-email', 'email', 'ada@rawgo.dev'],
      ['salt-ssn', 'tax_id', '999-00-1234'],
    ],
  );

  // 2a. direct_post with selective disclosure derived from dcql_query
  const directPostReq = {
    response_type: OPENID4VP_RESPONSE_TYPE,
    response_mode: OPENID4VP_MODE_DIRECT_POST,
    client_id: 'https://verifier.rawgo.example',
    response_uri: 'https://verifier.rawgo.example/oauth/vp/response',
    nonce: 'vp-nonce-987654321',
    state: 'vp-state-abc',
    dcql_query: {
      credentials: [
        {
          id: 'identity_cred',
          format: SDJWT_TYP,
          meta: { vct_values: ['urn:rawgo:credential:identity:1'] },
          claims: [{ path: ['given_name'] }],
        },
      ],
    },
  };

  const dpOut = await buildVPAuthorizationResponse({
    request: directPostReq,
    credentialsByQueryId: { identity_cred: rawSDJWT },
    holderPrivateKey: holderKP.privateKey,
    holderAlg: 'ES256',
    iat: 1760000100,
  });

  assert.equal(dpOut.responseMode, OPENID4VP_MODE_DIRECT_POST);
  assert.equal(dpOut.state, 'vp-state-abc');
  const parsedPres = await parseSDJWT(dpOut.vp_token.identity_cred);
  assert.equal(parsedPres.disclosures.length, 1, 'only given_name should be disclosed');
  assert.equal(parsedPres.disclosures[0].claimName, 'given_name');
  assert.ok(parsedPres.kbJWT.length > 0);
  const kbHeader = decodeJWTPart(parsedPres.kbJWT.split('.')[0]);
  const kbPayload = decodeJWTPart(parsedPres.kbJWT.split('.')[1]);
  assert.equal(kbHeader.typ, SDJWT_KB_TYP);
  assert.equal(kbPayload.aud, 'https://verifier.rawgo.example');
  assert.equal(kbPayload.nonce, 'vp-nonce-987654321');

  // 2b. direct_post.jwt encrypted to verifier's ECDH-ES+A256KW, X25519 ECDH-ES, and RSA-OAEP-256 keys
  const verifierECDH = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDH', namedCurve: 'P-256' },
    true,
    ['deriveBits'],
  );
  const verifierPubRaw = await globalThis.crypto.subtle.exportKey('jwk', verifierECDH.publicKey);
  const verifierPubJWK = {
    kty: 'EC',
    crv: 'P-256',
    x: verifierPubRaw.x,
    y: verifierPubRaw.y,
    use: 'enc',
    alg: JWE_ALG_ECDH_ES_A256KW,
    kid: 'verifier-enc-1',
  };

  const encryptedReq = {
    ...directPostReq,
    response_mode: OPENID4VP_MODE_DIRECT_POST_JWT,
    client_metadata: {
      jwks: { keys: [verifierPubJWK] },
    },
  };

  const jwtOut = await buildVPAuthorizationResponse({
    request: encryptedReq,
    credentialsByQueryId: { identity_cred: rawSDJWT },
    holderPrivateKey: holderKP.privateKey,
    holderAlg: 'ES256',
  });
  assert.equal(jwtOut.responseMode, OPENID4VP_MODE_DIRECT_POST_JWT);
  assert.equal(typeof jwtOut.response, 'string');
  assert.equal(jwtOut.response.split('.').length, 5);
  assert.deepEqual(jwtOut.formFields, { response: jwtOut.response });

  const decrypted = await decryptVPResponseJWE(jwtOut.response, verifierECDH.privateKey);
  assert.equal(decrypted.header.typ, OPENID4VP_RESP_JWE_TYP);
  assert.equal(decrypted.header.alg, JWE_ALG_ECDH_ES_A256KW);
  assert.equal(decrypted.payload.state, 'vp-state-abc');
  assert.equal(decrypted.payload.vp_token.identity_cred, jwtOut.vp_token.identity_cred);

  // Also test X25519 ECDH-ES and RSA-OAEP-256 VP response JWE round-trips
  const x25519KP = await globalThis.crypto.subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
  const xPub = await globalThis.crypto.subtle.exportKey('jwk', x25519KP.publicKey);
  const xOut = await buildVPAuthorizationResponse({
    request: { ...directPostReq, response_mode: OPENID4VP_MODE_DIRECT_POST_JWT },
    credentialsByQueryId: { identity_cred: rawSDJWT },
    holderPrivateKey: holderKP.privateKey,
    serverEncryptionJWK: { kty: 'OKP', crv: 'X25519', x: xPub.x, alg: JWE_ALG_ECDH_ES, kid: 'x25519-vp' },
  });
  const xDec = await decryptVPResponseJWE(xOut.response, x25519KP.privateKey);
  assert.equal(xDec.header.alg, JWE_ALG_ECDH_ES);
  assert.equal(xDec.payload.state, 'vp-state-abc');

  const rsaKP = await globalThis.crypto.subtle.generateKey(
    { name: 'RSA-OAEP', modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: 'SHA-256' },
    true,
    ['encrypt', 'decrypt'],
  );
  const rsaPub = await globalThis.crypto.subtle.exportKey('jwk', rsaKP.publicKey);
  const rsaOut = await buildVPAuthorizationResponse({
    request: { ...directPostReq, response_mode: OPENID4VP_MODE_DIRECT_POST_JWT },
    credentialsByQueryId: { identity_cred: rawSDJWT },
    holderPrivateKey: holderKP.privateKey,
    serverEncryptionJWK: { kty: 'RSA', n: rsaPub.n, e: rsaPub.e, alg: JWE_ALG_RSA_OAEP_256, kid: 'rsa-vp' },
  });
  const rsaDec = await decryptVPResponseJWE(rsaOut.response, rsaKP.privateKey);
  assert.equal(rsaDec.header.alg, JWE_ALG_RSA_OAEP_256);
  assert.equal(rsaDec.payload.state, 'vp-state-abc');
}

// ============================================================================
// 3. RFC 9530 Content-Digest & RFC 9421 HTTP Message Signatures
// ============================================================================
{
  // RFC 9530 Appendix A.1 SHA-256 vector for '{"hello": "world"}'
  const digest = await computeContentDigestSHA256('{"hello": "world"}');
  assert.equal(digest, 'sha-256=:X48E9qOokqqrvdts8nOJRJN3OWDUoyWxBf7kbu9DBPE=:');

  const emptyDigest = await computeContentDigestSHA256('');
  assert.equal(emptyDigest, 'sha-256=:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=:');

  // Derived & multi-header canonical signature base
  const base = buildRFC9421SignatureBase(
    {
      method: 'post',
      url: 'https://API.RawGo.Example:443/v1/orders?limit=10&sort=asc',
      headers: {
        'Content-Type': 'application/json',
        'Content-Digest': digest,
        'X-Multi': [' alpha ', 'beta'],
      },
      status: 201,
    },
    {
      components: [
        '@method',
        '@target-uri',
        '@authority',
        '@scheme',
        '@request-target',
        '@path',
        '@query',
        '@status',
        'content-type',
        'content-digest',
        'x-multi',
      ],
      created: 1760000000,
      expires: 1760000300,
      keyid: 'key-p256-1',
      alg: HTTP_SIG_ALG_ECDSA_P256_SHA256,
      nonce: 'nonce-xyz',
    },
  );

  const expectedLines = [
    '"@method": POST',
    '"@target-uri": https://api.rawgo.example/v1/orders?limit=10&sort=asc',
    '"@authority": api.rawgo.example',
    '"@scheme": https',
    '"@request-target": /v1/orders?limit=10&sort=asc',
    '"@path": /v1/orders',
    '"@query": ?limit=10&sort=asc',
    '"@status": 201',
    '"content-type": application/json',
    `"content-digest": ${digest}`,
    '"x-multi": alpha, beta',
    '"@signature-params": ("@method" "@target-uri" "@authority" "@scheme" "@request-target" "@path" "@query" "@status" "content-type" "content-digest" "x-multi");created=1760000000;expires=1760000300;keyid="key-p256-1";alg="ecdsa-p256-sha256";nonce="nonce-xyz"',
  ];
  assert.equal(base, expectedLines.join('\n'));

  // Reject CRLF header injection and uppercase field components
  assert.throws(() =>
    buildRFC9421SignatureBase(
      { method: 'GET', url: 'https://example.com/', headers: { 'x-bad': 'ok\r\n"@method": DELETE' } },
      { components: ['x-bad'], created: 1 },
    ),
  );
  assert.throws(() =>
    buildRFC9421SignatureBase(
      { method: 'GET', url: 'https://example.com/', headers: { 'x-ok': '1' } },
      { components: ['X-Ok'], created: 1 },
    ),
  );

  const reqTemplate = {
    method: 'POST',
    url: 'https://api.rawgo.example/v1/payments?currency=USD',
    headers: { 'content-type': 'application/json' },
    body: '{"amount":4200,"currency":"USD"}',
  };

  // 3a. ed25519
  const edKP = await globalThis.crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  const edSigned = await signHTTPMessageRFC9421(reqTemplate, {
    privateKey: edKP.privateKey,
    alg: HTTP_SIG_ALG_ED25519,
    keyid: 'ed-key-1',
    components: ['@method', '@path', '@query', 'content-type', 'content-digest'],
    created: 1760000000,
    expires: 1760000300,
    nonce: 'ed-nonce-1',
  });
  assert.ok(edSigned.contentDigest.startsWith('sha-256=:'));
  const edVerified = await verifyHTTPMessageRFC9421(
    { ...reqTemplate, headers: edSigned.headers },
    { publicKey: edKP.publicKey },
  );
  assert.equal(edVerified.valid, true);

  // 3b. ecdsa-p256-sha256 (must produce exact 64-byte raw r || s signature)
  const p256KP = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const p256Signed = await signHTTPMessageRFC9421(reqTemplate, {
    privateKey: p256KP.privateKey,
    alg: HTTP_SIG_ALG_ECDSA_P256_SHA256,
    keyid: 'p256-key-1',
    components: ['@method', '@target-uri', 'content-digest'],
    created: 1760000000,
    nonce: 'p256-nonce-1',
  });
  const rawSigB64 = p256Signed.signature.slice('sig1=:'.length, -1);
  const rawSigBytes = Buffer.from(rawSigB64, 'base64');
  assert.equal(rawSigBytes.byteLength, 64, 'RFC 9421 §3.3.3 requires 64-byte raw r || s ECDSA P-256 signature');
  const p256Verified = await verifyHTTPMessageRFC9421(
    { ...reqTemplate, headers: p256Signed.headers },
    { publicKey: p256KP.publicKey },
  );
  assert.equal(p256Verified.valid, true);

  // Tampering with body must fail Content-Digest check
  await assert.rejects(() =>
    verifyHTTPMessageRFC9421(
      { ...reqTemplate, body: '{"amount":999999,"currency":"USD"}', headers: p256Signed.headers },
      { publicKey: p256KP.publicKey },
    ),
  );

  // 3c. rsa-pss-sha512 (saltLength 64)
  const rsaPssKP = await globalThis.crypto.subtle.generateKey(
    { name: 'RSA-PSS', modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: 'SHA-512' },
    true,
    ['sign', 'verify'],
  );
  const rsaPssSigned = await signHTTPMessageRFC9421(reqTemplate, {
    privateKey: rsaPssKP.privateKey,
    alg: HTTP_SIG_ALG_RSA_PSS_SHA512,
    keyid: 'rsapss-key-1',
    generateNonce: true,
  });
  const rsaPssVerified = await verifyHTTPMessageRFC9421(
    { ...reqTemplate, headers: rsaPssSigned.headers },
    { publicKey: rsaPssKP.publicKey },
  );
  assert.equal(rsaPssVerified.valid, true);

  // 3d. rsa-v1_5-sha256
  const rsaV15KP = await globalThis.crypto.subtle.generateKey(
    { name: 'RSASSA-PKCS1-v1_5', modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: 'SHA-256' },
    true,
    ['sign', 'verify'],
  );
  const rsaV15Signed = await signHTTPMessageRFC9421(reqTemplate, {
    privateKey: rsaV15KP.privateKey,
    alg: HTTP_SIG_ALG_RSA_V1_5_SHA256,
    keyid: 'rsav15-key-1',
  });
  const rsaV15Verified = await verifyHTTPMessageRFC9421(
    { ...reqTemplate, headers: rsaV15Signed.headers },
    { publicKey: rsaV15KP.publicKey },
  );
  assert.equal(rsaV15Verified.valid, true);

  // 3e. hmac-sha256
  const sharedSecret = globalThis.crypto.getRandomValues(new Uint8Array(32));
  const hmacSigned = await signHTTPMessageRFC9421(reqTemplate, {
    privateKey: sharedSecret,
    alg: HTTP_SIG_ALG_HMAC_SHA256,
    keyid: 'hmac-key-1',
  });
  const hmacVerified = await verifyHTTPMessageRFC9421(
    { ...reqTemplate, headers: hmacSigned.headers },
    { publicKey: sharedSecret },
  );
  assert.equal(hmacVerified.valid, true);
}

// ============================================================================
// 4. WebAuthn CBOR Attestation Inspector (`inspectWebAuthnAttestation`)
// ============================================================================
{
  // 4a. packed x5c attestation
  const packedX5CBytes = encodeCBORValue({
    fmt: 'packed',
    authData: buildTestAuthData({
      flags: 0x45, // UP | UV | AT
      signCount: 42,
      aaguidHex: '2fc0579f811347eab116bb5a8db9202a',
    }),
    attStmt: {
      alg: -7,
      sig: new Uint8Array(70).fill(0x30),
      x5c: [new Uint8Array([0x30, 0x82, 0x01, 0x00])],
    },
  });
  const infoPacked = inspectWebAuthnAttestation(bytesToBase64URL(packedX5CBytes));
  assert.equal(infoPacked.fmt, 'packed');
  assert.equal(infoPacked.aaguid, '2fc0579f-8113-47ea-b116-bb5a8db9202a');
  assert.equal(infoPacked.signCount, 42);
  assert.equal(infoPacked.hasX5C, true);
  assert.equal(infoPacked.x5cCount, 1);
  assert.equal(infoPacked.alg, -7);
  assert.equal(infoPacked.userPresent, true);
  assert.equal(infoPacked.userVerified, true);

  // 4b. none attestation
  const noneBytes = encodeCBORValue({
    fmt: 'none',
    authData: buildTestAuthData({
      flags: 0x5d, // UP | UV | BE | BS | AT
      signCount: 0,
      aaguidHex: 'fbfc3007154e4ecc8c0b6e020557d7bd',
    }),
    attStmt: {},
  });
  const infoNone = inspectWebAuthnAttestation(noneBytes);
  assert.equal(infoNone.fmt, 'none');
  assert.equal(infoNone.aaguid, 'fbfc3007-154e-4ecc-8c0b-6e020557d7bd');
  assert.equal(infoNone.signCount, 0);
  assert.equal(infoNone.hasX5C, false);
  assert.equal(infoNone.backupEligible, true);
  assert.equal(infoNone.backupState, true);

  // 4c. fido-u2f attestation
  const u2fBytes = encodeCBORValue({
    fmt: 'fido-u2f',
    authData: buildTestAuthData({
      flags: 0x41, // UP | AT
      signCount: 11,
      aaguidHex: '00000000000000000000000000000000',
    }),
    attStmt: {
      sig: new Uint8Array(71).fill(0x31),
      x5c: [new Uint8Array([0x30, 0x82, 0x01, 0x22])],
    },
  });
  const infoU2F = inspectWebAuthnAttestation(u2fBytes);
  assert.equal(infoU2F.fmt, 'fido-u2f');
  assert.equal(infoU2F.aaguid, '00000000-0000-0000-0000-000000000000');
  assert.equal(infoU2F.signCount, 11);
  assert.equal(infoU2F.hasX5C, true);
}

console.log('OpenID4VP + DCQL, RFC 9421 HTTP Message Signatures + RFC 9530 Content-Digest, and WebAuthn CBOR Attestation tests: ALL PASSED');
