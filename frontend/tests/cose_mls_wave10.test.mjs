#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

import {
  RAWGO_FRONTEND_VERSION,
  FRONTEND_VERSION,
  Auth,
  Crypto,
  Admin,
  Security,
  Storage,
  encodeDeterministicCBOR,
  computeCOSEKeyThumbprint,
  signCOSESign1ES256,
  verifyCOSESign1ES256,
  createCWTPoPPresentation,
  extractJARMTokenFromLocation,
  verifyJARMResponseJWT,
  JARMReplayCache,
  treeKEMDirectPath,
  treeKEMCopath,
  deriveMLSEpochSecrets,
  DoubleRatchetClient,
} from '../index.js';

import * as coseAliasMod from '#auth/cose-cwt-jarm';
import * as mlsAliasMod from '#crypto/mls-treekem-ratchet';
import * as adminAliasMod from '#admin';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const frontendRoot = path.resolve(__dirname, '..');
const textEncoder = new TextEncoder();

function bytesToHex(u8) {
  return Array.from(u8, (b) => b.toString(16).padStart(2, '0')).join('');
}

// ============================================================================
// 1. Package Manifest & Surface Invariants (v1.15.0, 53 exports, 40 #imports, 0 deps)
// ============================================================================
async function testPackageManifestAndSurface() {
  const pkg = JSON.parse(await readFile(path.join(frontendRoot, 'package.json'), 'utf8'));

  assert.equal(pkg.name, '@rawgo/frontend');
  assert.equal(pkg.version, '1.15.0');
  assert.equal(RAWGO_FRONTEND_VERSION, '1.15.0');
  assert.equal(FRONTEND_VERSION, '1.15.0');

  const exactExports = Object.keys(pkg.exports || {}).filter((k) => !k.includes('*'));
  const exactImports = Object.keys(pkg.imports || {}).filter((k) => !k.includes('*'));
  assert.equal(exactExports.length, 53, `Expected 53 exact exports, got ${exactExports.length}`);
  assert.equal(exactImports.length, 40, `Expected 40 exact #imports, got ${exactImports.length}`);

  assert.equal(pkg.exports['./auth/cose-cwt-jarm'], './auth/cose_cwt_jarm.js');
  assert.equal(pkg.exports['./crypto/mls-treekem-ratchet'], './crypto/mls_treekem_ratchet.js');
  assert.equal(pkg.exports['./admin'], './admin/index.js');
  assert.equal(pkg.imports['#auth/cose-cwt-jarm'], './auth/cose_cwt_jarm.js');
  assert.equal(pkg.imports['#crypto/mls-treekem-ratchet'], './crypto/mls_treekem_ratchet.js');
  assert.equal(pkg.imports['#admin'], './admin/index.js');

  for (const depField of ['dependencies', 'devDependencies', 'optionalDependencies', 'peerDependencies', 'bundledDependencies']) {
    assert.equal(Object.keys(pkg[depField] || {}).length, 0, `${depField} must be empty`);
  }

  assert.equal(Auth.encodeDeterministicCBOR, encodeDeterministicCBOR);
  assert.equal(Auth.createCWTPoPPresentation, createCWTPoPPresentation);
  assert.equal(Auth.verifyJARMResponseJWT, verifyJARMResponseJWT);
  assert.equal(coseAliasMod.signCOSESign1ES256, signCOSESign1ES256);
  assert.equal(mlsAliasMod.DoubleRatchetClient, DoubleRatchetClient);
  assert.equal(Crypto.DoubleRatchetClient, DoubleRatchetClient);
  assert.ok(Admin && adminAliasMod.AdminBlockComposerState && Security && Storage);
}

// ============================================================================
// 2. RFC 8949 §4.2.1 Deterministic CBOR Canonical Sorting & Float16/Tag Checks
// ============================================================================
function testDeterministicCBORCanonicalSorting() {
  const { decodeCBOR, cborTag } = coseAliasMod;

  // Exact parity with Go `TestDeterministicCBORCanonicalMapSortingAndFloatShortestForm`:
  // Keys sorted bytewise lexicographically by encoded CBOR bytes:
  //   10 (0x0a), 100 (0x1864), -1 (0x20), "z" (0x617a), "aa" (0x626161), false (0xf4)
  const mixedMap = new Map([
    ['aa', 5],
    [false, 6],
    [-1, 3],
    [100, 2],
    ['z', 4],
    [10, 1],
  ]);
  const encoded = encodeDeterministicCBOR(mixedMap);
  assert.equal(
    bytesToHex(encoded),
    'a60a011864022003617a0462616105f406',
    'RFC 8949 §4.2.1 canonical map key order must match Go bit-for-bit',
  );

  // Plain JS object keys: shorter UTF-8 strings ("b") sort BEFORE longer strings ("aa")
  const objBytes = encodeDeterministicCBOR({ aa: 1, z: 2, b: 3 });
  assert.equal(bytesToHex(objBytes), 'a3616203617a0262616101');

  const decoded = decodeCBOR(encoded, { preferMap: true, strictDeterministic: true });
  assert.ok(decoded instanceof Map);
  assert.equal(decoded.get(10), 1);
  assert.equal(decoded.get(100), 2);
  assert.equal(decoded.get(-1), 3);
  assert.equal(decoded.get('z'), 4);
  assert.equal(decoded.get('aa'), 5);
  assert.equal(decoded.get(false), 6);

  // Out-of-order map keys must fail when strictDeterministic: true
  const nonCanonicalMapBytes = new Uint8Array([0xa2, 0x62, 0x61, 0x61, 0x01, 0x61, 0x62, 0x02]); // {"aa":1, "b":2}
  assert.throws(() => decodeCBOR(nonCanonicalMapBytes, { strictDeterministic: true }), /canonical/);

  // Shortest IEEE 754 binary16 encoding for 1.5 -> 0xf93e00
  const f16 = encodeDeterministicCBOR(1.5);
  assert.equal(bytesToHex(f16), 'f93e00');
  assert.equal(decodeCBOR(f16), 1.5);

  // Tagged CBOR item round-trip (Tag 61 CWT -> Tag 18 COSE_Sign1)
  const tagged = encodeDeterministicCBOR(cborTag(61, cborTag(18, [new Uint8Array([1, 2])])));
  const decTagged = decodeCBOR(tagged);
  assert.equal(decTagged.number, 61);
  assert.equal(decTagged.content.number, 18);

  // Trailing garbage bytes must be rejected
  assert.throws(() => decodeCBOR(new Uint8Array([0x01, 0x00])), /Trailing/);
}

// ============================================================================
// 3. ES256 COSE_Sign1, RFC 9679 COSE_Key Thumbprint & Go v0.16.0 CWT-PoP Vectors
// ============================================================================
async function testCOSESign1AndCWTPoPGoInteroperability() {
  const {
    CWT_CLAIM_ISS,
    CWT_CLAIM_SUB,
    CWT_CLAIM_CNF,
    CWT_CNF_COSE_KEY,
    CWT_CLAIM_AUD,
    decodeCBOR,
  } = coseAliasMod;

  // Exact golden wire vector from Go `TestCrossLanguageGoldenVectorsV0160`
  const goIssuerJWK = {
    kty: 'EC',
    crv: 'P-256',
    x: 'RxIIZv9vtsCWGynAj5bSeg3UR4Y9ql7wtB22kvB_efk',
    y: '9Ka9yJBOO-S26Cvkw3ucmHZsO3h9ctJZ6Ub0zT-EgXE',
  };
  const goHolderPublicJWK = {
    kty: 'EC',
    crv: 'P-256',
    x: 'Dc-yeXiG5GEOgToUMcAUKw5cPUWpoavIySQQLaq39nI',
    y: 'VVSmywAZj_ugWPExOMmmBOrhGbDezXqFQPrTYemqZ_8',
  };
  const goHolderPrivateJWK = {
    ...goHolderPublicJWK,
    d: '-i9ScCb7Aa6qr-TdI4L3Ilw_bHxTqUImOgNwJVeHx68',
  };
  const goGoldenCWTB64U =
    'hEOhASahBFF3YXZlMTAtaXNzdWVyLWVjMVi1qAF0aHR0cHM6Ly9pZC5yYXdnby5kZXYCa3VzZXJfd2F2ZTEwA3VodHRwczovL2FwaS5yYXdnby5kZXYEGvSGVwAGGmkZp6gHUHdhdmUxMC1jd3QtY3RpMDEIoQGlAQIDJiABIVggDc-yeXiG5GEOgToUMcAUKw5cPUWpoavIySQQLaq39nIiWCBVVKbLABmP-6BY8TE4yaYE6uEZsN7NeoVA-tNh6apn_wlqdmF1bHQ6cmVhZFhAKPeMYWpOs9iUyvmvQApreBa-15efvunL1DdSVkv9_NdoZMQMR1z_LK7gmNn2eNdBO_1P7p78OHoM1QUQv72i1g';

  // 1. RFC 9679 COSE_Key SHA-256 thumbprint must match Go `ComputeCOSEKeyThumbprint` bit-for-bit!
  const thumbHex = await computeCOSEKeyThumbprint(goHolderPublicJWK, { encoding: 'hex' });
  assert.equal(
    thumbHex,
    '633da3f8a815f5d56c53ca3e8ccf79f74fce60fb22b5f269171f3598cfae2339',
    'RFC 9679 COSE_Key thumbprint must match Go v0.16.0 bit-for-bit',
  );

  // 2. Verify Go-issued ES256 CWT directly in WebCrypto `verifyCOSESign1ES256`!
  const verifiedCWT = await verifyCOSESign1ES256(goGoldenCWTB64U, goIssuerJWK);
  assert.equal(verifiedCWT.valid, true);
  assert.equal(verifiedCWT.decodedPayload.get(CWT_CLAIM_ISS), 'https://id.rawgo.dev');
  assert.equal(verifiedCWT.decodedPayload.get(CWT_CLAIM_SUB), 'user_wave10');

  const cnfMap = verifiedCWT.decodedPayload.get(CWT_CLAIM_CNF);
  const embeddedHolderCOSEKey = cnfMap.get(CWT_CNF_COSE_KEY);
  assert.equal(
    await computeCOSEKeyThumbprint(embeddedHolderCOSEKey, { encoding: 'hex' }),
    thumbHex,
  );

  // 3. Create client RFC 8747 CWT-PoP presentation and verify using confirmed holder COSE_Key!
  const pop = await createCWTPoPPresentation({
    cwt: goGoldenCWTB64U,
    holderPrivateKey: goHolderPrivateJWK,
    holderPublicKey: goHolderPublicJWK,
    aud: 'https://api.rawgo.dev',
    nonce: 'nonce-wave10-xyz',
    htm: 'post',
    htu: 'https://API.rawgo.dev/v1/vault/items?limit=10#top',
    iat: 1763289010,
    ttlSeconds: 120,
  });
  assert.equal(pop.htm, 'POST');
  assert.equal(pop.htu, 'https://api.rawgo.dev/v1/vault/items');

  const verifiedPoP = await verifyCOSESign1ES256(pop.presentationBytes, embeddedHolderCOSEKey);
  assert.equal(verifiedPoP.valid, true);
  assert.equal(verifiedPoP.decodedPayload.get(CWT_CLAIM_AUD), 'https://api.rawgo.dev');
  assert.equal(verifiedPoP.decodedPayload.get('nonce'), 'nonce-wave10-xyz');
  assert.equal(verifiedPoP.decodedPayload.get('htm'), 'POST');
  assert.equal(verifiedPoP.decodedPayload.get('htu'), 'https://api.rawgo.dev/v1/vault/items');
  assert.equal(bytesToHex(verifiedPoP.decodedPayload.get('cwt_sha256')), bytesToHex(pop.cwtSha256));

  // 4. Tampering with 1 bit of COSE_Sign1 payload or signature must fail closed!
  const corrupted = pop.presentationBytes.slice();
  corrupted[corrupted.length - 5] ^= 0x01;
  await assert.rejects(() => verifyCOSESign1ES256(corrupted, embeddedHolderCOSEKey), /verification failed/);

  // Wrong holder key must fail closed!
  const wrongKP = await globalThis.crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify']);
  await assert.rejects(() => verifyCOSESign1ES256(pop.presentationBytes, wrongKP.publicKey), /verification failed/);
  assert.ok(decodeCBOR(pop.presentationBytes, { preferMap: true }));
}

// ============================================================================
// 4. OAuth 2.0 / FAPI 2.0 JARM Verification, Location Extraction & Tamper Rejection
// ============================================================================
async function testOAuth2JARMVerificationAndTamperRejection() {
  // 1. Verify Go v0.16.0 Golden EdDSA JARM JWT (`TestCrossLanguageGoldenVectorsV0160`)
  const goJarmEdPubJWK = {
    kty: 'OKP',
    crv: 'Ed25519',
    x: 'zM8U7vnSqrXcvSqjJLcpC7QsDxqSiedLk4Wssug9I2o',
  };
  const goGoldenJARMJWT =
    'eyJhbGciOiJFZERTQSIsImtpZCI6IndhdmUxMC1qYXJtLWVkMSIsInR5cCI6Im9hdXRoLWF1dGh6LXJlc3Arand0In0.eyJpc3MiOiJodHRwczovL2F1dGgucmF3Z28uZGV2IiwiYXVkIjoicmF3Z28tc3BhLWNsaWVudCIsImV4cCI6MTc2MzI4OTYwMCwiaWF0IjoxNzYzMjg5MDAwLCJqdGkiOiJqdGktd2F2ZTEwLWdvbGRlbi0wMSIsInN0YXRlIjoic3RhdGUtd2F2ZTEwLWdvbGRlbiIsImNvZGUiOiJjb2RlX3dhdmUxMF9nb2xkZW5feHl6Iiwic2NvcGUiOiJvcGVuaWQgcHJvZmlsZSJ9.1W7E8yFmvZOuIqOC1BPBBq8SyqRwqIp7fEUtzELjAO8LZ5SaQkykRbypWoqdSp5qmXcQNy29BNR3RCaaubrJAw';

  const qExtracted = extractJARMTokenFromLocation(
    `https://app.rawgo.dev/oauth/callback?response=${encodeURIComponent(goGoldenJARMJWT)}`,
    { expectedMode: 'query.jwt' },
  );
  assert.equal(qExtracted.mode, 'query.jwt');
  assert.equal(qExtracted.responseJWT, goGoldenJARMJWT);

  const fExtracted = extractJARMTokenFromLocation(
    { search: '', hash: `#response=${encodeURIComponent(goGoldenJARMJWT)}` },
    { expectedMode: 'fragment.jwt' },
  );
  assert.equal(fExtracted.mode, 'fragment.jwt');

  const formExtracted = extractJARMTokenFromLocation({ response: goGoldenJARMJWT }, { expectedMode: 'form_post.jwt' });
  assert.equal(formExtracted.mode, 'form_post.jwt');

  // Ambiguous dual query+fragment response or plain unsigned ?code= must throw!
  assert.throws(
    () => extractJARMTokenFromLocation('https://app.rawgo.dev/cb?response=a.b.c#response=d.e.f'),
    /Ambiguous/,
  );
  assert.throws(
    () => extractJARMTokenFromLocation('https://app.rawgo.dev/cb?code=unauthenticated_plain_code'),
    /Missing JARM response/,
  );

  const replayCache = new JARMReplayCache();
  const verified = await verifyJARMResponseJWT(qExtracted.responseJWT, {
    issuerPublicKey: goJarmEdPubJWK,
    expectedIssuer: 'https://auth.rawgo.dev',
    expectedClientId: 'rawgo-spa-client',
    expectedState: 'state-wave10-golden',
    replayCache,
    nowSeconds: 1763289015,
  });
  assert.equal(verified.valid, true);
  assert.equal(verified.code, 'code_wave10_golden_xyz');
  assert.equal(verified.isError, false);

  // Single-use `jti` replay must fail closed!
  await assert.rejects(
    () =>
      verifyJARMResponseJWT(qExtracted.responseJWT, {
        issuerPublicKey: goJarmEdPubJWK,
        expectedIssuer: 'https://auth.rawgo.dev',
        expectedClientId: 'rawgo-spa-client',
        expectedState: 'state-wave10-golden',
        replayCache,
        nowSeconds: 1763289020,
      }),
    /Replayed JARM jti/,
  );

  // State mismatch, wrong audience, expired timestamp, and payload tampering must all fail closed!
  await assert.rejects(
    () =>
      verifyJARMResponseJWT(goGoldenJARMJWT, {
        issuerPublicKey: goJarmEdPubJWK,
        expectedIssuer: 'https://auth.rawgo.dev',
        expectedClientId: 'rawgo-spa-client',
        expectedState: 'wrong-state',
        nowSeconds: 1763289015,
      }),
    /state CSRF/,
  );
  await assert.rejects(
    () =>
      verifyJARMResponseJWT(goGoldenJARMJWT, {
        issuerPublicKey: goJarmEdPubJWK,
        expectedIssuer: 'https://auth.rawgo.dev',
        expectedClientId: 'other-client-id',
        expectedState: 'state-wave10-golden',
        nowSeconds: 1763289015,
      }),
    /aud claim/,
  );
  await assert.rejects(
    () =>
      verifyJARMResponseJWT(goGoldenJARMJWT, {
        issuerPublicKey: goJarmEdPubJWK,
        expectedIssuer: 'https://auth.rawgo.dev',
        expectedClientId: 'rawgo-spa-client',
        expectedState: 'state-wave10-golden',
        nowSeconds: 1763299999,
      }),
    /expired/,
  );

  // Tamper payload (replace code while keeping signature) -> must reject!
  const [hPart, , sPart] = goGoldenJARMJWT.split('.');
  const forgedClaimsB64U = coseAliasMod.bytesToBase64URL(
    textEncoder.encode(
      JSON.stringify({
        iss: 'https://auth.rawgo.dev',
        aud: 'rawgo-spa-client',
        exp: 1763289600,
        iat: 1763289000,
        jti: 'jti-forged',
        state: 'state-wave10-golden',
        code: 'attacker_injected_code',
      }),
    ),
  );
  await assert.rejects(
    () =>
      verifyJARMResponseJWT(`${hPart}.${forgedClaimsB64U}.${sPart}`, {
        issuerPublicKey: goJarmEdPubJWK,
        expectedIssuer: 'https://auth.rawgo.dev',
        expectedClientId: 'rawgo-spa-client',
        expectedState: 'state-wave10-golden',
        nowSeconds: 1763289015,
      }),
    /signature verification failed/,
  );

  // Also test WebCrypto ES256 signed OAuth error JARM token
  const ecAS = await globalThis.crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify']);
  const esHdr = coseAliasMod.bytesToBase64URL(textEncoder.encode(JSON.stringify({ alg: 'ES256', typ: 'JWT' })));
  const esPayload = coseAliasMod.bytesToBase64URL(
    textEncoder.encode(
      JSON.stringify({
        iss: 'https://auth.rawgo.dev',
        aud: 'rawgo-spa-client',
        iat: 1763289000,
        exp: 1763289300,
        jti: 'es256-err-jti-1',
        state: 'st-err',
        error: 'access_denied',
        error_description: 'Consent denied',
      }),
    ),
  );
  const esSig = new Uint8Array(
    await globalThis.crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, ecAS.privateKey, textEncoder.encode(`${esHdr}.${esPayload}`)),
  );
  const esToken = `${esHdr}.${esPayload}.${coseAliasMod.bytesToBase64URL(esSig)}`;
  const esVerified = await verifyJARMResponseJWT(esToken, {
    issuerPublicKey: ecAS.publicKey,
    expectedIssuer: 'https://auth.rawgo.dev',
    expectedClientId: 'rawgo-spa-client',
    expectedState: 'st-err',
    nowSeconds: 1763289010,
  });
  assert.equal(esVerified.isError, true);
  assert.equal(esVerified.error, 'access_denied');
}

// ============================================================================
// 5. RFC 9420 MLS `TreeKEM` Binary Tree Geometry & Epoch Secret Schedule
// ============================================================================
async function testMLSTreeKEMGeometryAndEpochSchedule() {
  const {
    treeKEMNodeWidth,
    treeKEMRoot,
    treeKEMLeft,
    treeKEMRight,
    treeKEMResolution,
    deriveTreeKEMPathSecrets,
  } = mlsAliasMod;

  // Complete 8-leaf binary tree (width = 15, root = 7)
  assert.equal(treeKEMNodeWidth(8), 15);
  assert.equal(treeKEMRoot(8), 7);
  assert.deepEqual(treeKEMDirectPath(0, 8), [1, 3, 7]);
  assert.deepEqual(treeKEMCopath(0, 8), [2, 5, 11]);
  assert.deepEqual(treeKEMDirectPath(3, 8), [5, 3, 7]); // leaf 3 -> node 6
  assert.deepEqual(treeKEMCopath(3, 8), [4, 1, 11]);

  // Non-power-of-2 left-balanced 5-leaf tree (width = 9, nodes 0..8, root = 7):
  // Leaves 0..3 live under node 3; 5th leaf (leafIndex=4 -> nodeIndex=8) attaches directly under root 7!
  assert.equal(treeKEMNodeWidth(5), 9);
  assert.equal(treeKEMRoot(5), 7);
  assert.equal(treeKEMLeft(7), 3);
  assert.equal(treeKEMRight(7, 5), 8);
  assert.deepEqual(treeKEMDirectPath(4, 5), [7]);
  assert.deepEqual(treeKEMCopath(4, 5), [3]);
  assert.deepEqual(treeKEMDirectPath(2, 5), [5, 3, 7]); // leaf 2 -> node 4
  assert.deepEqual(treeKEMCopath(2, 5), [6, 1, 8]);

  // RFC 9420 §4.1.2 resolution with blanked intermediate nodes
  assert.deepEqual(treeKEMResolution(3, 5, new Set([3, 1])), [0, 2, 5]);

  // TreeKEM path secrets + RFC 9420 §8 epoch key schedule chaining across epochs
  const leafSeed = new Uint8Array(32).fill(0x42);
  const path = await deriveTreeKEMPathSecrets(leafSeed, 3);
  assert.equal(path.pathSecrets.length, 3);
  assert.equal(path.nodeSecrets.length, 3);
  assert.equal(path.commitSecret.byteLength, 32);

  const epoch1 = await deriveMLSEpochSecrets({
    initSecret: new Uint8Array(32).fill(0x11),
    commitSecret: path.commitSecret,
    groupContext: { groupId: 'rawgo-room-1', epoch: 1 },
  });
  const epoch2 = await deriveMLSEpochSecrets({
    initSecret: epoch1.nextInitSecret,
    commitSecret: new Uint8Array(32).fill(0x22),
    groupContext: { groupId: 'rawgo-room-1', epoch: 2 },
  });

  for (const k of [
    'joinerSecret',
    'welcomeSecret',
    'epochSecret',
    'senderDataSecret',
    'encryptionSecret',
    'exporterSecret',
    'externalSecret',
    'confirmationKey',
    'membershipKey',
    'resumptionPsk',
    'epochAuthenticator',
    'initSecret',
  ]) {
    assert.equal(epoch1[k].byteLength, 32, `epoch1.${k} must be 32 bytes`);
    assert.notEqual(bytesToHex(epoch1[k]), bytesToHex(epoch2[k]), `${k} must advance across epochs`);
  }
}

// ============================================================================
// 6. `DoubleRatchetClient` Out-of-Order Skipped Ring, Rollback & Forward Secrecy
// ============================================================================
async function testDoubleRatchetOutOfOrderAndForwardSecrecy() {
  const sharedSecret = new Uint8Array(32);
  for (let i = 0; i < 32; i++) sharedSecret[i] = 0xa0 + i;

  const { alice, bob } = await DoubleRatchetClient.createSessionPair(sharedSecret, { maxSkip: 32 });

  // 1. Alice sends 4 messages on her initial sending chain; network delivers them completely out-of-order: 3, 1, 0, 2!
  const m0 = await alice.encrypt('msg-0', 'room:alpha');
  const m1 = await alice.encrypt('msg-1', 'room:alpha');
  const m2 = await alice.encrypt('msg-2', 'room:alpha');
  const m3 = await alice.encrypt('msg-3', 'room:alpha');

  assert.equal(await bob.decryptText(m3, 'room:alpha'), 'msg-3');
  assert.equal(bob.skippedKeyCount, 3, 'Skipped keys 0, 1, 2 must be buffered in skipped-key ring');

  // Forged ciphertext or wrong AAD must fail closed WITHOUT corrupting Bob's ratchet or skipped-key ring!
  const tamperedM1 = {
    header: { ...m1.header },
    ciphertext: m1.ciphertext.slice(),
  };
  tamperedM1.ciphertext[4] ^= 0xff;
  await assert.rejects(() => bob.decrypt(tamperedM1, 'room:alpha'));
  await assert.rejects(() => bob.decrypt(m1, 'room:wrong-aad'));
  assert.equal(bob.skippedKeyCount, 3, 'Failed authentication must not consume skipped key');

  assert.equal(await bob.decryptText(m1, 'room:alpha'), 'msg-1');
  assert.equal(await bob.decryptText(m0, 'room:alpha'), 'msg-0');
  assert.equal(await bob.decryptText(m2, 'room:alpha'), 'msg-2');
  assert.equal(bob.skippedKeyCount, 0, 'All skipped keys must be popped & zeroized after use');

  // Replaying an already-decrypted message MUST fail closed (forward secrecy + single-use message keys)!
  await assert.rejects(() => bob.decrypt(m1, 'room:alpha'));
  await assert.rejects(() => bob.decrypt(m3, 'room:alpha'));

  // 2. Cross-epoch DH ratchet step with delayed prior-epoch message!
  const b0 = await bob.encrypt('bob-reply-0', 'room:alpha');
  const b1 = await bob.encrypt('bob-reply-1', 'room:alpha'); // delayed!
  assert.equal(await alice.decryptText(b0, 'room:alpha'), 'bob-reply-0');

  // Alice replies (advancing DH ratchet), then Bob replies again (advancing DH ratchet), BEFORE b1 arrives!
  const aNext = await alice.encrypt('alice-epoch2-0', 'room:alpha');
  assert.equal(await bob.decryptText(aNext, 'room:alpha'), 'alice-epoch2-0');

  const bEpoch3 = await bob.encrypt('bob-epoch3-0', 'room:alpha');
  // bEpoch3 arrives at Alice BEFORE b1 from Bob's previous sending chain (`pn = 2`)!
  assert.equal(await alice.decryptText(bEpoch3, 'room:alpha'), 'bob-epoch3-0');
  assert.equal(alice.skippedKeyCount, 1, 'Alice must stage skipped key from Bob previous chain via header.pn');
  assert.equal(await alice.decryptText(b1, 'room:alpha'), 'bob-reply-1');
  assert.equal(alice.skippedKeyCount, 0);

  alice.zeroize();
  bob.zeroize();
}

export async function runWave10COSEAndMLSTests() {
  await testPackageManifestAndSurface();
  testDeterministicCBORCanonicalSorting();
  await testCOSESign1AndCWTPoPGoInteroperability();
  await testOAuth2JARMVerificationAndTamperRejection();
  await testMLSTreeKEMGeometryAndEpochSchedule();
  await testDoubleRatchetOutOfOrderAndForwardSecrecy();
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await runWave10COSEAndMLSTests();
  process.stdout.write(
    'Verified @rawgo/frontend v1.15.0 RFC 8949 Deterministic CBOR, ES256 COSE_Sign1 + RFC 8747 CWT-PoP, FAPI 2.0 JARM, MLS TreeKEM & DoubleRatchetClient: OK\n',
  );
}
