#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  ACR_MULTI_FACTOR,
  ACR_PASSWORD,
  ACR_PHISHING_RESISTANT_HARDWARE,
  CBORTag,
  CBOR_TAG_DATETIME_STRING,
  CBOR_TAG_ENCODED_CBOR_BYTES,
  CBOR_TAG_FULL_DATE,
  COSE_ALG_EDDSA,
  COSE_ALG_ES256,
  CREDENTIAL_FORMAT_MSO_MDOC,
  JWE_ALG_ECDH_ES_A256KW,
  MDOC_DEFAULT_NAMESPACE_MDL,
  MDOC_DOCTYPE_MDL,
  OPENID4VP_MODE_DIRECT_POST_JWT,
  OPENID4VP_RESPONSE_TYPE,
  STATUS_INVALID,
  STATUS_LIST_JWT_TYP,
  STATUS_SUSPENDED,
  STATUS_VALID,
  STEP_UP_ERROR_CODE,
  base64URLToBytes,
  buildVPAuthorizationResponse,
  bytesToBase64URL,
  cborTag,
  computeMDOCSessionTranscript,
  createMDOCDevicePresentation,
  decodeCBOR,
  decodeStatusListJWT,
  decryptVPResponseJWE,
  encodeCBOR,
  evaluateDCQLQuery,
  fetchWithStepUpAuth,
  getStatusAtIndex,
  issueMDOC,
  parseMDOC,
  parseStepUpWWWAuthenticate,
  selectMDOCDisclosures,
} from '../auth/index.js';
import { RAWGO_FRONTEND_VERSION } from '../index.js';

const encoder = new TextEncoder();

async function compressZlib(rawBytes) {
  const cs = new CompressionStream('deflate');
  const writer = cs.writable.getWriter();
  const reader = cs.readable.getReader();
  const writeDone = writer.write(rawBytes).then(() => writer.close());
  const chunks = [];
  let total = 0;
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    if (value && value.byteLength > 0) {
      chunks.push(value);
      total += value.byteLength;
    }
  }
  await writeDone;
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.byteLength;
  }
  return out;
}

async function signCompactJWS(header, payload, privateKey, alg = 'ES256') {
  const h = bytesToBase64URL(encoder.encode(JSON.stringify(header)));
  const p = bytesToBase64URL(encoder.encode(JSON.stringify(payload)));
  const input = `${h}.${p}`;
  const sigAlg = alg === 'EdDSA' ? { name: 'Ed25519' } : { name: 'ECDSA', hash: 'SHA-256' };
  const sig = await globalThis.crypto.subtle.sign(sigAlg, privateKey, encoder.encode(input));
  return `${input}.${bytesToBase64URL(new Uint8Array(sig))}`;
}

assert.equal(RAWGO_FRONTEND_VERSION, '1.15.0', '@rawgo/frontend version must be 1.15.0');

// ============================================================================
// 1. RFC 8949 CBOR Tag 24 (`0xd8 0x18`), Tag 0 / 1004 & Deterministic COSE Maps
// ============================================================================
{
  const innerBytes = encodeCBOR({ digestID: 0, elementIdentifier: 'age_over_21', elementValue: true });
  const tag24Encoded = encodeCBOR(cborTag(CBOR_TAG_ENCODED_CBOR_BYTES, innerBytes));
  // Major 6 + arg 24 => 0xd8, 0x18 followed by bstr header
  assert.equal(tag24Encoded[0], 0xd8);
  assert.equal(tag24Encoded[1], 0x18);

  const decodedTag24 = decodeCBOR(tag24Encoded);
  assert.ok(decodedTag24 instanceof CBORTag);
  assert.equal(decodedTag24.number, 24);
  assert.deepEqual(decodedTag24.content, innerBytes);

  const dateTags = encodeCBOR({
    signed: cborTag(CBOR_TAG_DATETIME_STRING, '2026-11-14T15:00:00Z'),
    birth_date: cborTag(CBOR_TAG_FULL_DATE, '1990-05-20'),
  });
  const decodedDates = decodeCBOR(dateTags);
  assert.equal(decodedDates.signed.number, 0);
  assert.equal(decodedDates.signed.content, '2026-11-14T15:00:00Z');
  assert.equal(decodedDates.birth_date.number, 1004);
  assert.equal(decodedDates.birth_date.content, '1990-05-20');

  // Integer-keyed COSE_Key map preserves negative & positive integer keys in a Map
  const coseKeyMap = new Map([
    [1, 2],
    [3, COSE_ALG_ES256],
    [-1, 1],
    [-2, new Uint8Array(32).fill(0xaa)],
    [-3, new Uint8Array(32).fill(0xbb)],
  ]);
  const decodedCOSE = decodeCBOR(encodeCBOR(coseKeyMap));
  assert.ok(decodedCOSE instanceof Map);
  assert.equal(decodedCOSE.get(1), 2);
  assert.equal(decodedCOSE.get(3), COSE_ALG_ES256);
  assert.equal(decodedCOSE.get(-1), 1);
  assert.equal(decodedCOSE.get(-2).byteLength, 32);

  // Prototype pollution safety & trailing garbage rejection
  const protoSafe = decodeCBOR(encodeCBOR({ ['__proto__']: { polluted: true }, safe: 1 }));
  assert.equal(({}).polluted, undefined);
  assert.equal(protoSafe.safe, 1);
  assert.throws(() => decodeCBOR(new Uint8Array([0x01, 0x02])), /Trailing bytes/);
}

// ============================================================================
// 2. ISO/IEC 18013-5 `mso_mdoc` Selective Disclosure & Device Presentation (ES256 + EdDSA)
// ============================================================================
{
  // 2a. ES256 issuer + ES256 holder device key
  const issuerKP = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const deviceKP = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const devicePubJWK = await globalThis.crypto.subtle.exportKey('jwk', deviceKP.publicKey);
  delete devicePubJWK.key_ops;
  delete devicePubJWK.ext;

  const issuedMDOC = await issueMDOC({
    docType: MDOC_DOCTYPE_MDL,
    nameSpaces: {
      [MDOC_DEFAULT_NAMESPACE_MDL]: {
        family_name: 'Lovelace',
        given_name: 'Ada',
        age_over_21: true,
        resident_address: '10 St James Square, London',
        portrait: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
      },
    },
    issuerPrivateKey: issuerKP.privateKey,
    alg: 'ES256',
    keyId: 'mdl-issuer-es256',
    devicePublicJwk: devicePubJWK,
    signedAt: '2026-11-14T12:00:00Z',
    validFrom: '2026-11-14T12:00:00Z',
    validUntil: '2027-11-14T12:00:00Z',
    status: { idx: 7, uri: 'https://issuer.rawgo.example/oauth/statuslist/mdl-1' },
  });

  const parsedFull = parseMDOC(issuedMDOC);
  assert.equal(parsedFull.docType, MDOC_DOCTYPE_MDL);
  assert.equal(parsedFull.claimsByNamespace[MDOC_DEFAULT_NAMESPACE_MDL].age_over_21, true);
  assert.equal(parsedFull.claimsByNamespace[MDOC_DEFAULT_NAMESPACE_MDL].family_name, 'Lovelace');
  assert.equal(parsedFull.mso.status.status_list.idx, 7);

  // Selectively disclose ONLY age_over_21 and family_name (hiding portrait, resident_address, given_name)
  const selected = selectMDOCDisclosures(issuedMDOC, {
    [MDOC_DEFAULT_NAMESPACE_MDL]: ['age_over_21', 'family_name'],
  });
  assert.deepEqual(Object.keys(selected.claimsByNamespace[MDOC_DEFAULT_NAMESPACE_MDL]).sort(), ['age_over_21', 'family_name']);
  assert.equal(selected.claimsByNamespace[MDOC_DEFAULT_NAMESPACE_MDL].resident_address, undefined);
  assert.equal(selected.claimsByNamespace[MDOC_DEFAULT_NAMESPACE_MDL].portrait, undefined);

  // Verify every disclosed item's SHA-256(Tag24(rawItemBytes)) still matches MSO.valueDigests!
  const expectedDigests = parsedFull.mso.valueDigests[MDOC_DEFAULT_NAMESPACE_MDL];
  for (const item of selected.nameSpaces[MDOC_DEFAULT_NAMESPACE_MDL]) {
    const tag24Bytes = encodeCBOR(cborTag(CBOR_TAG_ENCODED_CBOR_BYTES, item.rawItemBytes));
    const computed = new Uint8Array(await globalThis.crypto.subtle.digest('SHA-256', tag24Bytes));
    assert.deepEqual(computed, expectedDigests.get(item.digestID));
  }

  // Create DeviceResponse presentation bound to (clientId, responseUri, nonce)
  const vpTokenB64 = await createMDOCDevicePresentation({
    mdoc: issuedMDOC,
    selectedClaims: {
      [MDOC_DEFAULT_NAMESPACE_MDL]: ['age_over_21', 'family_name'],
    },
    devicePrivateKey: deviceKP.privateKey,
    alg: 'ES256',
    clientId: 'https://verifier.rawgo.example',
    responseUri: 'https://verifier.rawgo.example/oauth/vp/response',
    nonce: 'vp-nonce-18013-abc',
  });

  const decodedResp = decodeCBOR(base64URLToBytes(vpTokenB64));
  assert.equal(decodedResp.version, '1.0');
  assert.equal(decodedResp.status, 0);
  assert.equal(decodedResp.documents.length, 1);

  const presentedDoc = decodedResp.documents[0];
  assert.equal(presentedDoc.docType, MDOC_DOCTYPE_MDL);
  assert.equal(presentedDoc.issuerSigned.nameSpaces[MDOC_DEFAULT_NAMESPACE_MDL].length, 2);

  // Cryptographically verify detached holder deviceSignature COSE_Sign1!
  const devSigArr = presentedDoc.deviceSigned.deviceAuth.deviceSignature;
  assert.equal(devSigArr.length, 4);
  assert.equal(devSigArr[2], null, 'deviceSignature payload must be detached (null)');
  const { sessionTranscript } = await computeMDOCSessionTranscript({
    clientId: 'https://verifier.rawgo.example',
    responseUri: 'https://verifier.rawgo.example/oauth/vp/response',
    nonce: 'vp-nonce-18013-abc',
  });
  const devNSBytes = presentedDoc.deviceSigned.nameSpaces.content;
  const deviceAuthTag24 = encodeCBOR(
    cborTag(24, encodeCBOR(['DeviceAuthentication', sessionTranscript, MDOC_DOCTYPE_MDL, cborTag(24, devNSBytes)])),
  );
  const sigStructure = encodeCBOR(['Signature1', devSigArr[0], new Uint8Array(0), deviceAuthTag24]);
  const sigValid = await globalThis.crypto.subtle.verify(
    { name: 'ECDSA', hash: 'SHA-256' },
    deviceKP.publicKey,
    devSigArr[3],
    sigStructure,
  );
  assert.equal(sigValid, true, 'Holder ES256 deviceSignature must verify over SessionTranscript');

  // 2b. EdDSA (-8) issuer + EdDSA holder + OpenID4VP DCQL + direct_post.jwt JWE ceremony!
  const edIssuerKP = await globalThis.crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  const edDeviceKP = await globalThis.crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  const edDevicePubJWK = await globalThis.crypto.subtle.exportKey('jwk', edDeviceKP.publicKey);
  delete edDevicePubJWK.key_ops;
  delete edDevicePubJWK.ext;

  const edMDOC = await issueMDOC({
    docType: MDOC_DOCTYPE_MDL,
    nameSpaces: {
      [MDOC_DEFAULT_NAMESPACE_MDL]: {
        age_over_21: true,
        issuing_country: 'US',
        document_number: 'D-99887766',
      },
    },
    issuerPrivateKey: edIssuerKP.privateKey,
    alg: 'EdDSA',
    devicePublicJwk: edDevicePubJWK,
  });

  const parsedEdMDOC = parseMDOC(edMDOC);
  assert.equal(parsedEdMDOC.mso.deviceKeyCOSE.get(3), COSE_ALG_EDDSA);

  const dcqlQuery = {
    credentials: [
      {
        id: 'mdl_age_proof',
        format: CREDENTIAL_FORMAT_MSO_MDOC,
        meta: { doctype_value: MDOC_DOCTYPE_MDL },
        claims: [
          { id: 'over21', path: [MDOC_DEFAULT_NAMESPACE_MDL, 'age_over_21'], values: [true] },
          { id: 'country', path: [MDOC_DEFAULT_NAMESPACE_MDL, 'issuing_country'], values: ['US'] },
        ],
      },
    ],
  };
  const dcqlEval = evaluateDCQLQuery(dcqlQuery, [parsedEdMDOC]);
  assert.equal(dcqlEval.satisfied, true);
  assert.deepEqual(dcqlEval.extractedClaims.mdl_age_proof, { over21: true, country: 'US' });

  const verifierECDH = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDH', namedCurve: 'P-256' },
    true,
    ['deriveBits'],
  );
  const verifierEncJWK = await globalThis.crypto.subtle.exportKey('jwk', verifierECDH.publicKey);
  const pubVerifierEncJWK = {
    kty: 'EC',
    crv: 'P-256',
    x: verifierEncJWK.x,
    y: verifierEncJWK.y,
    kid: 'vp-enc-1',
    use: 'enc',
    alg: JWE_ALG_ECDH_ES_A256KW,
  };

  const vpAuthResp = await buildVPAuthorizationResponse({
    request: {
      response_type: OPENID4VP_RESPONSE_TYPE,
      response_mode: OPENID4VP_MODE_DIRECT_POST_JWT,
      client_id: 'https://verifier.rawgo.example',
      response_uri: 'https://verifier.rawgo.example/oauth/vp/response',
      nonce: 'nonce-eddsa-direct-post-jwt',
      state: 'state-18013',
      dcql_query: dcqlQuery,
      client_metadata: { jwks: { keys: [pubVerifierEncJWK] } },
    },
    credentialsByQueryId: {
      mdl_age_proof: {
        mdoc: edMDOC,
        devicePrivateKey: edDeviceKP.privateKey,
        alg: 'EdDSA',
      },
    },
  });
  assert.equal(vpAuthResp.responseMode, OPENID4VP_MODE_DIRECT_POST_JWT);
  const decryptedVP = await decryptVPResponseJWE(vpAuthResp.response, verifierECDH.privateKey);
  assert.equal(decryptedVP.payload.state, 'state-18013');
  const reparsedPresented = parseMDOC(decryptedVP.payload.vp_token.mdl_age_proof);
  assert.equal(reparsedPresented.claimsByNamespace[MDOC_DEFAULT_NAMESPACE_MDL].age_over_21, true);
  assert.equal(reparsedPresented.claimsByNamespace[MDOC_DEFAULT_NAMESPACE_MDL].document_number, undefined);
}

// ============================================================================
// 3. IETF OAuth Status List (`statuslist+jwt`) 1-bit & 2-bit + Zip-Bomb Defense
// ============================================================================
{
  const slKP = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const slPubJWK = await globalThis.crypto.subtle.exportKey('jwk', slKP.publicKey);

  // 3a. 1-bit status list (10,000 credentials -> 1,250 raw bytes -> tiny zlib stream)
  const raw1Bit = new Uint8Array(1250);
  // Set index 0 = VALID (0), index 7 = INVALID (1), index 8 = INVALID (1), index 9999 = INVALID (1)
  raw1Bit[7 >> 3] |= 1 << (7 & 7);
  raw1Bit[8 >> 3] |= 1 << (8 & 7);
  raw1Bit[9999 >> 3] |= 1 << (9999 & 7);
  const comp1Bit = await compressZlib(raw1Bit);
  assert.ok(comp1Bit.byteLength < 100, `Expected 10k 1-bit status list to compress <100B, got ${comp1Bit.byteLength}B`);

  const slJWT1 = await signCompactJWS(
    { alg: 'ES256', typ: STATUS_LIST_JWT_TYP, kid: 'sl-key-1' },
    {
      iss: 'https://issuer.rawgo.example',
      sub: 'https://issuer.rawgo.example/oauth/statuslist/1bit',
      iat: 1760000000,
      exp: 1760003600,
      ttl: 300,
      status_list: {
        bits: 1,
        lst: bytesToBase64URL(comp1Bit),
      },
    },
    slKP.privateKey,
  );

  const decoded1 = await decodeStatusListJWT(slJWT1, { issuerPublicKey: slPubJWK });
  assert.equal(decoded1.bits, 1);
  assert.equal(decoded1.size, 10000);
  assert.equal(getStatusAtIndex(decoded1, 0), STATUS_VALID);
  assert.equal(getStatusAtIndex(decoded1, 6), STATUS_VALID);
  assert.equal(getStatusAtIndex(decoded1, 7), STATUS_INVALID);
  assert.equal(getStatusAtIndex(decoded1, 8), STATUS_INVALID);
  assert.equal(getStatusAtIndex(decoded1, 9998), STATUS_VALID);
  assert.equal(getStatusAtIndex(decoded1, 9999), STATUS_INVALID);

  // 3b. 2-bit status list (10,000 credentials -> 2,500 raw bytes; 0=VALID, 1=INVALID, 2=SUSPENDED)
  const raw2Bit = new Uint8Array(2500);
  const set2Bit = (idx, st) => {
    const bIdx = idx >> 2;
    const shift = (idx & 3) * 2;
    raw2Bit[bIdx] = (raw2Bit[bIdx] & ~(0x03 << shift)) | ((st & 0x03) << shift);
  };
  set2Bit(3, STATUS_INVALID);
  set2Bit(42, STATUS_SUSPENDED);
  set2Bit(9999, STATUS_SUSPENDED);
  const comp2Bit = await compressZlib(raw2Bit);

  const slJWT2 = await signCompactJWS(
    { alg: 'ES256', typ: STATUS_LIST_JWT_TYP },
    {
      sub: 'https://issuer.rawgo.example/oauth/statuslist/2bit',
      iat: 1760000000,
      status_list: {
        bits: 2,
        lst: bytesToBase64URL(comp2Bit),
      },
    },
    slKP.privateKey,
  );

  const decoded2 = await decodeStatusListJWT(slJWT2, { issuerPublicKey: slKP.publicKey });
  assert.equal(decoded2.bits, 2);
  assert.equal(decoded2.size, 10000);
  assert.equal(getStatusAtIndex(decoded2, 0), STATUS_VALID);
  assert.equal(getStatusAtIndex(decoded2, 3), STATUS_INVALID);
  assert.equal(getStatusAtIndex(decoded2, 42), STATUS_SUSPENDED);
  assert.equal(getStatusAtIndex(decoded2, 9999), STATUS_SUSPENDED);

  // 3c. Zip-bomb DoS protection (> 1 MiB decompressed payload rejected immediately!)
  const zipBombRaw = new Uint8Array(1024 * 1024 + 4096); // > 1 MiB all-zeroes compresses to ~1 KB
  const zipBombComp = await compressZlib(zipBombRaw);
  assert.ok(zipBombComp.byteLength < 8192);
  const zipBombJWT = await signCompactJWS(
    { alg: 'ES256', typ: STATUS_LIST_JWT_TYP },
    {
      sub: 'https://issuer.rawgo.example/oauth/statuslist/bomb',
      iat: 1760000000,
      status_list: { bits: 1, lst: bytesToBase64URL(zipBombComp) },
    },
    slKP.privateKey,
  );
  await assert.rejects(
    () => decodeStatusListJWT(zipBombJWT),
    /exceeds .* byte limit/,
  );
}

// ============================================================================
// 4. RFC 9470 Step-Up Challenge Parsing & `fetchWithStepUpAuth` Auto-Elevation
// ============================================================================
{
  const hdr = `Bearer realm="treasury", error="insufficient_user_authentication", error_description="hardware passkey required", acr_values="${ACR_PHISHING_RESISTANT_HARDWARE} ${ACR_MULTI_FACTOR}", max_age=300, scope="payments:wire"`;
  const parsed = parseStepUpWWWAuthenticate(hdr);
  assert.ok(parsed);
  assert.equal(parsed.scheme, 'Bearer');
  assert.equal(parsed.realm, 'treasury');
  assert.equal(parsed.error, STEP_UP_ERROR_CODE);
  assert.deepEqual(parsed.acrValues, [ACR_PHISHING_RESISTANT_HARDWARE, ACR_MULTI_FACTOR]);
  assert.equal(parsed.maxAge, 300);
  assert.equal(parsed.scope, 'payments:wire');

  assert.equal(parseStepUpWWWAuthenticate('Bearer error="invalid_token"'), null);
  assert.equal(parseStepUpWWWAuthenticate('Bearer error="insufficient_user_authentication", max_age=-5'), null);

  // Intercept 401 insufficient_user_authentication -> elevate via PAR/authorize callback -> retry once -> 200 OK
  let currentToken = `tok_${ACR_PASSWORD}`;
  const seenAuthHeaders = [];
  let challengeCallbackCount = 0;

  const mockFetch = async (_url, reqInit) => {
    const authHeader = new Headers(reqInit.headers).get('Authorization');
    seenAuthHeaders.push(authHeader);
    if (authHeader === `Bearer tok_${ACR_PHISHING_RESISTANT_HARDWARE}`) {
      return new Response(JSON.stringify({ transferred: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    return new Response(JSON.stringify({ error: STEP_UP_ERROR_CODE }), {
      status: 401,
      headers: {
        'WWW-Authenticate': `Bearer realm="treasury", error="${STEP_UP_ERROR_CODE}", acr_values="${ACR_PHISHING_RESISTANT_HARDWARE}", max_age=300`,
      },
    });
  };

  const res = await fetchWithStepUpAuth(
    'https://api.rawgo.example/v1/wire-transfer',
    { method: 'POST', body: JSON.stringify({ amount: 50000 }) },
    {
      fetchImpl: mockFetch,
      getToken: () => currentToken,
      onStepUpChallenge: async (challenge) => {
        challengeCallbackCount++;
        assert.deepEqual(challenge.acrValues, [ACR_PHISHING_RESISTANT_HARDWARE]);
        assert.equal(challenge.maxAge, 300);
        currentToken = `tok_${ACR_PHISHING_RESISTANT_HARDWARE}`;
        return currentToken;
      },
    },
  );
  assert.equal(res.status, 200);
  assert.equal(challengeCallbackCount, 1);
  assert.deepEqual(seenAuthHeaders, [
    `Bearer tok_${ACR_PASSWORD}`,
    `Bearer tok_${ACR_PHISHING_RESISTANT_HARDWARE}`,
  ]);
  const body = await res.json();
  assert.equal(body.transferred, true);

  // Single-retry ceiling: if step-up token still gets 401, do NOT loop!
  let loopCalls = 0;
  const still401Res = await fetchWithStepUpAuth(
    'https://api.rawgo.example/v1/wire-transfer',
    { method: 'GET' },
    {
      fetchImpl: async () => {
        loopCalls++;
        return new Response('', {
          status: 401,
          headers: {
            'WWW-Authenticate': `Bearer error="${STEP_UP_ERROR_CODE}", acr_values="${ACR_PHISHING_RESISTANT_HARDWARE}"`,
          },
        });
      },
      getToken: () => 'tok_initial',
      onStepUpChallenge: async () => 'tok_still_insufficient',
    },
  );
  assert.equal(still401Res.status, 401);
  assert.equal(loopCalls, 2, 'fetchWithStepUpAuth must retry at most once');
}

process.stdout.write('@rawgo/frontend v1.9.0 mdoc (ISO 18013-5), statuslist+jwt, and RFC 9470 Step-Up tests: OK\n');
