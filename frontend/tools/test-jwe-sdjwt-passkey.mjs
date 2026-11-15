#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  JARClient,
  JWE_ALG_ECDH_ES,
  JWE_ALG_ECDH_ES_A256KW,
  JWE_ALG_RSA_OAEP_256,
  JWE_ENC_A256GCM,
  OPENID4VCI_PROOF_TYP,
  SDJWT_KB_TYP,
  SDJWT_TYP,
  base64URLToBytes,
  buildOpenID4VCIProofJWT,
  buildPRFExtensionInputs,
  bytesToBase64URL,
  computeWebAuthnPRFSalt,
  concatKDFSHA256,
  createSDJWTPresentation,
  decryptJARRequestObject,
  deriveWebAuthnPRFKey,
  encryptJARRequestObject,
  extractPRFExtensionResults,
  isPasskeyConditionalUIAvailable,
  parseCreationOptions,
  parseRequestOptions,
  parseSDJWT,
  prepareConditionalPasskeyRequestOptions,
  selectSDJWTDisclosures,
  serializePublicKeyCredential,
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

async function signTestJWT(header, payload, privateKey, alg = 'ES256') {
  const h = bytesToBase64URL(encoder.encode(JSON.stringify(header)));
  const p = bytesToBase64URL(encoder.encode(JSON.stringify(payload)));
  const input = `${h}.${p}`;
  const sigAlg = alg === 'EdDSA' ? { name: 'Ed25519' } : { name: 'ECDSA', hash: 'SHA-256' };
  const sig = await globalThis.crypto.subtle.sign(sigAlg, privateKey, encoder.encode(input));
  return `${input}.${bytesToBase64URL(new Uint8Array(sig))}`;
}

assert.equal(RAWGO_FRONTEND_VERSION, '1.12.0', '@rawgo/frontend version must be 1.12.0');

// ============================================================================
// 1. RFC 9101 JWE-Encrypted Request Objects (RSA-OAEP-256, ECDH-ES, ECDH-ES+A256KW)
// ============================================================================
{
  const jarClient = new JARClient({
    clientId: 'fapi-wallet-client',
    audience: 'https://id.rawgo.example',
    alg: 'ES256',
    lifetimeSeconds: 120,
  });

  const signedInnerJWS = await jarClient.createRequestObject({
    response_type: 'code',
    redirect_uri: 'https://wallet.rawgo.example/cb',
    scope: 'openid credential:identity',
    code_challenge: 'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM',
    code_challenge_method: 'S256',
  });
  assert.equal(signedInnerJWS.split('.').length, 3);

  // 1a. RSA-OAEP-256 + A256GCM
  const rsaKP = await globalThis.crypto.subtle.generateKey(
    {
      name: 'RSA-OAEP',
      modulusLength: 2048,
      publicExponent: new Uint8Array([0x01, 0x00, 0x01]),
      hash: 'SHA-256',
    },
    true,
    ['encrypt', 'decrypt'],
  );
  const rsaPubJWK = await globalThis.crypto.subtle.exportKey('jwk', rsaKP.publicKey);
  const rsaServerJWK = {
    kty: 'RSA',
    n: rsaPubJWK.n,
    e: rsaPubJWK.e,
    use: 'enc',
    kid: 'as-enc-rsa-1',
    alg: JWE_ALG_RSA_OAEP_256,
  };

  const jweRSA = await encryptJARRequestObject(signedInnerJWS, rsaServerJWK, {
    alg: JWE_ALG_RSA_OAEP_256,
    enc: JWE_ENC_A256GCM,
  });
  assert.equal(jweRSA.split('.').length, 5);
  const decRSA = await decryptJARRequestObject(jweRSA, rsaKP.privateKey);
  assert.equal(decRSA.innerJWS, signedInnerJWS);
  assert.equal(decRSA.header.alg, JWE_ALG_RSA_OAEP_256);
  assert.equal(decRSA.header.enc, JWE_ENC_A256GCM);
  assert.equal(decRSA.header.kid, 'as-enc-rsa-1');
  assert.equal(decRSA.header.cty, 'oauth-authz-req+jwt');

  // 1b. ECDH-ES & ECDH-ES+A256KW (P-256)
  const p256KP = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDH', namedCurve: 'P-256' },
    true,
    ['deriveBits'],
  );
  const p256PubRaw = await globalThis.crypto.subtle.exportKey('jwk', p256KP.publicKey);
  const p256PrivJWK = await globalThis.crypto.subtle.exportKey('jwk', p256KP.privateKey);
  const p256ServerJWK = {
    kty: 'EC',
    crv: 'P-256',
    x: p256PubRaw.x,
    y: p256PubRaw.y,
    use: 'enc',
    kid: 'as-enc-p256-1',
  };

  const jweP256Direct = await encryptJARRequestObject(signedInnerJWS, p256ServerJWK, {
    alg: JWE_ALG_ECDH_ES,
    enc: JWE_ENC_A256GCM,
    apu: encoder.encode('fapi-wallet-client'),
    apv: encoder.encode('https://id.rawgo.example'),
  });
  assert.equal(jweP256Direct.split('.')[1], '', 'ECDH-ES direct mode must have empty encryptedKey');
  const decP256Direct = await decryptJARRequestObject(jweP256Direct, p256PrivJWK);
  assert.equal(decP256Direct.innerJWS, signedInnerJWS);
  assert.equal(decP256Direct.header.alg, JWE_ALG_ECDH_ES);
  assert.equal(decP256Direct.header.epk.crv, 'P-256');

  const jweP256KW = await encryptJARRequestObject(signedInnerJWS, p256ServerJWK, {
    alg: JWE_ALG_ECDH_ES_A256KW,
    enc: JWE_ENC_A256GCM,
  });
  assert.equal(base64URLToBytes(jweP256KW.split('.')[1]).byteLength, 40, 'RFC 3394 wrapped 256-bit CEK must be 40 bytes');
  const decP256KW = await decryptJARRequestObject(jweP256KW, p256KP.privateKey);
  assert.equal(decP256KW.innerJWS, signedInnerJWS);
  assert.equal(decP256KW.header.alg, JWE_ALG_ECDH_ES_A256KW);

  // 1c. ECDH-ES & ECDH-ES+A256KW (X25519 OKP)
  const x25519KP = await globalThis.crypto.subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
  const x25519PubRaw = await globalThis.crypto.subtle.exportKey('jwk', x25519KP.publicKey);
  const x25519ServerJWK = {
    kty: 'OKP',
    crv: 'X25519',
    x: x25519PubRaw.x,
    use: 'enc',
    kid: 'as-enc-x25519-1',
  };

  const jweX25519Direct = await encryptJARRequestObject(signedInnerJWS, x25519ServerJWK, {
    alg: JWE_ALG_ECDH_ES,
  });
  const decX25519Direct = await decryptJARRequestObject(jweX25519Direct, x25519KP.privateKey);
  assert.equal(decX25519Direct.innerJWS, signedInnerJWS);

  const jweX25519KW = await encryptJARRequestObject(signedInnerJWS, x25519ServerJWK, {
    alg: JWE_ALG_ECDH_ES_A256KW,
  });
  const decX25519KW = await decryptJARRequestObject(jweX25519KW, x25519KP.privateKey);
  assert.equal(decX25519KW.innerJWS, signedInnerJWS);

  // 1d. Concat KDF determinism check
  const kdfOut1 = await concatKDFSHA256(new Uint8Array(32).fill(0x42), 'A256GCM');
  const kdfOut2 = await concatKDFSHA256(new Uint8Array(32).fill(0x42), 'ECDH-ES+A256KW');
  assert.equal(kdfOut1.byteLength, 32);
  assert.equal(kdfOut2.byteLength, 32);
  assert.notDeepEqual(kdfOut1, kdfOut2, 'Concat KDF must domain-separate algID');

  // 1e. Security hardening rejections
  await assert.rejects(
    () => encryptJARRequestObject('{"unsigned":"json"}', p256ServerJWK),
    /3-part signed JWS/,
    'Unsigned payload must not be encrypted as JAR JWE',
  );
  await assert.rejects(
    () => encryptJARRequestObject(signedInnerJWS, { ...p256ServerJWK, d: p256PrivJWK.d }),
    /private\/symmetric parameter "d"/,
    'Private JWK must be rejected as recipient public key',
  );
  const tamperedParts = jweP256KW.split('.');
  const flippedTag = base64URLToBytes(tamperedParts[4]);
  flippedTag[0] ^= 0xff;
  tamperedParts[4] = bytesToBase64URL(flippedTag);
  await assert.rejects(
    () => decryptJARRequestObject(tamperedParts.join('.'), p256KP.privateKey),
    'Tampered GCM authentication tag must fail decryption',
  );
}

// ============================================================================
// 2. RFC 9901 Selective-Disclosure JWT (SD-JWT) & Holder Key-Binding (kb+jwt)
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
  const holderPrivJWK = await globalThis.crypto.subtle.exportKey('jwk', holderKP.privateKey);
  const holderPubJWK = { kty: 'EC', crv: 'P-256', x: holderPubFull.x, y: holderPubFull.y };

  // Build RFC 9901 disclosures (object claims + selectively disclosable array items)
  const makeDisclosure = async (arr) => {
    const raw = bytesToBase64URL(encoder.encode(JSON.stringify(arr)));
    const digest = await sha256B64U(raw);
    return { raw, digest };
  };

  const dEmail = await makeDisclosure(['salt_email_128bit_01', 'email', 'alice@rawgo.dev']);
  const dBirthdate = await makeDisclosure(['salt_birth_128bit_02', 'birthdate', '1992-04-19']);
  const dNatUS = await makeDisclosure(['salt_natus_128bit_03', 'US']);
  const dNatFR = await makeDisclosure(['salt_natfr_128bit_04', 'FR']);
  const dNationalities = await makeDisclosure([
    'salt_nats__128bit_05',
    'nationalities',
    [{ '...': dNatUS.digest }, { '...': dNatFR.digest }],
  ]);
  const decoyDigest = await sha256B64U('decoy_random_entropy_material_99');

  const sdArray = [dEmail.digest, dBirthdate.digest, dNationalities.digest, decoyDigest].sort();
  const issuerJWT = await signTestJWT(
    { alg: 'ES256', typ: SDJWT_TYP, kid: 'issuer-es256-1' },
    {
      iss: 'https://id.rawgo.example',
      sub: 'user-alice-42',
      vct: 'https://credentials.rawgo.example/identity_v1',
      iat: 1700000000,
      exp: 1700086400,
      _sd_alg: 'sha-256',
      _sd: sdArray,
      cnf: { jwk: holderPubJWK },
    },
    issuerKP.privateKey,
    'ES256',
  );

  const issuedSDJWT = [
    issuerJWT,
    dEmail.raw,
    dBirthdate.raw,
    dNatUS.raw,
    dNatFR.raw,
    dNationalities.raw,
    '',
  ].join('~');

  const parsed = await parseSDJWT(issuedSDJWT);
  assert.equal(parsed.header.typ, SDJWT_TYP);
  assert.equal(parsed.disclosures.length, 5);
  assert.equal(parsed.kbJWT, '');

  // Select only ['email', 'nationalities'] -> must omit 'birthdate' while retaining nested array elements
  const filtered = await selectSDJWTDisclosures(issuedSDJWT, ['email', 'nationalities']);
  const filteredParsed = await parseSDJWT(filtered);
  assert.equal(filteredParsed.disclosures.length, 4);
  assert.equal(
    filteredParsed.disclosures.some((d) => d.claimName === 'birthdate'),
    false,
    'Undisclosed birthdate must be stripped from presentation',
  );
  assert.equal(
    filteredParsed.disclosures.filter((d) => d.isArrayElement).length,
    2,
    'Nested array element disclosures for selected nationalities claim must be retained',
  );

  // Create Key-Bound SD-JWT presentation disclosing only ['email']
  const presentation = await createSDJWTPresentation(issuedSDJWT, {
    claimNames: ['email'],
    holderPrivateKey: holderPrivJWK,
    holderAlg: 'ES256',
    aud: 'https://verifier.rawgo.example',
    nonce: 'verifier-fresh-nonce-888',
    iat: 1700000100,
  });

  const presParsed = await parseSDJWT(presentation);
  assert.equal(presParsed.disclosures.length, 1);
  assert.equal(presParsed.disclosures[0].claimName, 'email');
  assert.ok(presParsed.kbJWT, 'Presentation must carry trailing Key-Binding JWT');

  const kbParts = presParsed.kbJWT.split('.');
  assert.equal(kbParts.length, 3);
  const kbHeader = decodeJWTPart(kbParts[0]);
  const kbPayload = decodeJWTPart(kbParts[1]);
  assert.equal(kbHeader.typ, SDJWT_KB_TYP);
  assert.equal(kbHeader.alg, 'ES256');
  assert.equal(kbPayload.aud, 'https://verifier.rawgo.example');
  assert.equal(kbPayload.nonce, 'verifier-fresh-nonce-888');
  assert.equal(kbPayload.iat, 1700000100);

  const expectedSDHash = await sha256B64U(`${issuerJWT}~${dEmail.raw}~`);
  assert.equal(kbPayload.sd_hash, expectedSDHash, 'kb+jwt sd_hash must match SHA-256 of "<issuer-jwt>~<d1>~"');

  const kbSigValid = await globalThis.crypto.subtle.verify(
    { name: 'ECDSA', hash: 'SHA-256' },
    holderKP.publicKey,
    base64URLToBytes(kbParts[2]),
    encoder.encode(`${kbParts[0]}.${kbParts[1]}`),
  );
  assert.equal(kbSigValid, true, 'Holder kb+jwt signature must verify under cnf.jwk');
}

// ============================================================================
// 3. OpenID4VCI Proof JWT (`openid4vci-proof+jwt`)
// ============================================================================
{
  const edKP = await globalThis.crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  const edPubFull = await globalThis.crypto.subtle.exportKey('jwk', edKP.publicKey);
  const edPubJWK = { kty: 'OKP', crv: 'Ed25519', x: edPubFull.x };

  const proofJWT = await buildOpenID4VCIProofJWT({
    holderPrivateKey: edKP.privateKey,
    holderPublicJWK: edPubJWK,
    holderAlg: 'EdDSA',
    aud: 'https://id.rawgo.example',
    nonce: 'c_nonce_single_use_777',
    clientId: 'wallet-app',
    iat: 1700000200,
  });

  const parts = proofJWT.split('.');
  assert.equal(parts.length, 3);
  const hdr = decodeJWTPart(parts[0]);
  const claims = decodeJWTPart(parts[1]);
  assert.equal(hdr.typ, OPENID4VCI_PROOF_TYP);
  assert.equal(hdr.alg, 'EdDSA');
  assert.deepEqual(hdr.jwk, { kty: 'OKP', crv: 'Ed25519', x: edPubFull.x });
  assert.equal(claims.aud, 'https://id.rawgo.example');
  assert.equal(claims.nonce, 'c_nonce_single_use_777');
  assert.equal(claims.iss, 'wallet-app');
  assert.equal(claims.iat, 1700000200);

  const proofValid = await globalThis.crypto.subtle.verify(
    { name: 'Ed25519' },
    edKP.publicKey,
    base64URLToBytes(parts[2]),
    encoder.encode(`${parts[0]}.${parts[1]}`),
  );
  assert.equal(proofValid, true, 'EdDSA OpenID4VCI proof JWT signature must verify');
}

// ============================================================================
// 4. WebAuthn Level 3 `prf` Extension & Passkey Conditional UI
// ============================================================================
{
  const salt1 = await computeWebAuthnPRFSalt('rawgo.vault.master-key.v1');
  assert.equal(salt1.byteLength, 32);
  const expectedDigest = await globalThis.crypto.subtle.digest(
    'SHA-256',
    encoder.encode('WebAuthn PRF\x00rawgo.vault.master-key.v1'),
  );
  assert.deepEqual(salt1, new Uint8Array(expectedDigest));

  const salt2 = await computeWebAuthnPRFSalt('rawgo.vault.master-key.v2');
  assert.notDeepEqual(salt1, salt2);

  // HKDF-SHA-256 key derivation from 32-byte authenticator PRF output
  const fakePRFOutput = new Uint8Array(32);
  for (let i = 0; i < 32; i++) fakePRFOutput[i] = (i * 7 + 13) & 0xff;

  const aesKeyA = await deriveWebAuthnPRFKey(fakePRFOutput, 'rawgo/vault/aes-256-gcm', 32);
  const aesKeyA2 = await deriveWebAuthnPRFKey(fakePRFOutput, 'rawgo/vault/aes-256-gcm', 32);
  const aesKeyB = await deriveWebAuthnPRFKey(fakePRFOutput, 'rawgo/vault/hmac-sha256', 32);
  const wideKey = await deriveWebAuthnPRFKey(fakePRFOutput, 'rawgo/vault/split-key', 64);

  assert.equal(aesKeyA.byteLength, 32);
  assert.deepEqual(aesKeyA, aesKeyA2, 'HKDF-SHA-256 derivation must be deterministic');
  assert.notDeepEqual(aesKeyA, aesKeyB, 'HKDF-SHA-256 derivation must domain-separate info context');
  assert.equal(wideKey.byteLength, 64);

  await assert.rejects(
    () => deriveWebAuthnPRFKey(new Uint8Array(16), 'short-ikm', 32),
    /at least 32 bytes/,
  );

  // PRF extension input builder (binary + JSON) & serializer/parser round-trip
  const extBin = buildPRFExtensionInputs({
    firstSalt: salt1,
    secondSalt: salt2,
    evalByCredential: { cred_abc: { first: salt1 } },
  });
  assert.ok(extBin.prf.eval.first instanceof Uint8Array);
  assert.ok(extBin.prf.eval.second instanceof Uint8Array);
  assert.ok(extBin.prf.evalByCredential.cred_abc.first instanceof Uint8Array);

  const extJSON = buildPRFExtensionInputs({
    firstSalt: salt1,
    secondSalt: salt2,
    asJSON: true,
  });
  assert.equal(typeof extJSON.prf.eval.first, 'string');
  assert.equal(typeof extJSON.prf.eval.second, 'string');

  assert.throws(
    () => buildPRFExtensionInputs({ secondSalt: salt2 }),
    /secondSalt requires firstSalt/,
  );

  // Fallback parseCreationOptions / parseRequestOptions + serializePublicKeyCredential with PRF
  const parsedCreation = parseCreationOptions({
    challenge: bytesToBase64URL(new Uint8Array(32).fill(1)),
    rp: { id: 'rawgo.example', name: 'RawGo' },
    user: { id: bytesToBase64URL(new Uint8Array([1, 2, 3, 4])), name: 'alice', displayName: 'Alice' },
    pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
    extensions: extJSON,
  });
  assert.ok(parsedCreation.extensions.prf.eval.first instanceof Uint8Array);
  assert.deepEqual(parsedCreation.extensions.prf.eval.first, salt1);

  const parsedRequest = parseRequestOptions({
    challenge: bytesToBase64URL(new Uint8Array(32).fill(2)),
    rpId: 'rawgo.example',
    extensions: extJSON,
  });
  assert.deepEqual(parsedRequest.extensions.prf.eval.second, salt2);

  const serializedCred = serializePublicKeyCredential({
    id: 'cred-1',
    rawId: new Uint8Array([10, 20, 30]),
    type: 'public-key',
    response: {
      clientDataJSON: encoder.encode('{"type":"webauthn.get"}'),
      authenticatorData: new Uint8Array(37).fill(9),
      signature: new Uint8Array(64).fill(8),
    },
    getClientExtensionResults: () => ({
      prf: {
        enabled: true,
        results: {
          first: fakePRFOutput,
          second: salt2,
        },
      },
    }),
  });
  assert.equal(serializedCred.clientExtensionResults.prf.enabled, true);
  assert.equal(serializedCred.clientExtensionResults.prf.results.first, bytesToBase64URL(fakePRFOutput));

  const extractedPRF = extractPRFExtensionResults(serializedCred);
  assert.equal(extractedPRF.enabled, true);
  assert.deepEqual(extractedPRF.first, fakePRFOutput);
  assert.deepEqual(extractedPRF.second, salt2);

  // Conditional UI availability & request option normalization
  assert.equal(await isPasskeyConditionalUIAvailable(null), false);
  assert.equal(
    await isPasskeyConditionalUIAvailable({
      getClientCapabilities: async () => ({ conditionalGet: true }),
    }),
    true,
  );
  assert.equal(
    await isPasskeyConditionalUIAvailable({
      isConditionalMediationAvailable: async () => true,
    }),
    true,
  );

  const ac = new AbortController();
  const condReq = prepareConditionalPasskeyRequestOptions(
    {
      mediation: 'conditional',
      publicKey: {
        challenge: bytesToBase64URL(new Uint8Array(32).fill(5)),
        rpId: 'rawgo.example',
        timeout: 45000,
        userVerification: 'preferred',
        allowCredentials: [{ type: 'public-key', id: bytesToBase64URL(new Uint8Array([1, 2])) }],
        extensions: extJSON,
      },
    },
    { signal: ac.signal },
  );
  assert.equal(condReq.mediation, 'conditional');
  assert.equal(condReq.signal, ac.signal);
  assert.equal(condReq.publicKey.allowCredentials, undefined, 'Conditional UI must omit allowCredentials');
  assert.ok(condReq.publicKey.challenge instanceof Uint8Array);
  assert.deepEqual(condReq.publicKey.extensions.prf.eval.first, salt1);
}

process.stdout.write(
  'RFC 9101 JWE JAR + RFC 9901 SD-JWT + OpenID4VCI + WebAuthn L3 PRF/Conditional UI Suite: PASS\n',
);
