#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import http from 'node:http';

import {
  GNAP_PROOF_JWS_DETACHED,
  GNAP_BINDING_JWS_TYP,
  GNAP_ROTATION_JWS_TYP,
  PQ_HYBRID_SUITE_X25519_MLKEM768,
  generateGNAPClientKeyPair,
  computeGNAPAccessTokenHash,
  computeGNAPInteractHash,
  verifyGNAPInteractCallback,
  createGNAPDetachedJWS,
  requestGNAPGrant,
  continueGNAPGrant,
  rotateGNAPToken,
  revokeGNAPToken,
  fetchWithGNAPBoundToken,
  generateClientEnvelopeKeyPair,
  sealClientHybridEnvelope,
  openClientHybridEnvelope,
  bytesToBase64URL,
  base64URLToBytes,
} from '../auth/index.js';

const encoder = new TextEncoder();
const decoder = new TextDecoder();

async function verifyDetachedJWSOnMockServer(req, rawBody, fullURI, clientPublicJWK, expectedToken, allowRotTyp = false) {
  const rawJWS = req.headers['detached-jws'];
  assert.ok(typeof rawJWS === 'string' && rawJWS.length > 0, 'Missing Detached-JWS header');
  const parts = rawJWS.split('.');
  assert.equal(parts.length, 3, 'Detached-JWS must have 3 segments');
  assert.equal(parts[1], '', 'Detached-JWS middle payload segment must be empty');

  const hdr = JSON.parse(decoder.decode(base64URLToBytes(parts[0])));
  assert.equal(hdr.alg, 'ES256');
  assert.ok(hdr.typ === GNAP_BINDING_JWS_TYP || (allowRotTyp && hdr.typ === GNAP_ROTATION_JWS_TYP));
  assert.equal(hdr.htm, req.method);
  assert.equal(hdr.uri, fullURI);
  assert.ok(typeof hdr.nonce === 'string' && hdr.nonce.length >= 8);

  if (expectedToken) {
    const expectedATH = await computeGNAPAccessTokenHash(expectedToken);
    assert.equal(hdr.ath, expectedATH, 'ath mismatch on bound GNAP request');
  }

  let b64Payload = '';
  if (rawBody.byteLength > 0) {
    const digest = await globalThis.crypto.subtle.digest('SHA-256', rawBody);
    b64Payload = bytesToBase64URL(new Uint8Array(digest));
  }

  const verifyKey = await globalThis.crypto.subtle.importKey(
    'jwk',
    { kty: 'EC', crv: 'P-256', x: clientPublicJWK.x, y: clientPublicJWK.y },
    { name: 'ECDSA', namedCurve: 'P-256' },
    false,
    ['verify']
  );

  const signingInput = encoder.encode(`${parts[0]}.${b64Payload}`);
  const sigBytes = base64URLToBytes(parts[2]);
  const valid = await globalThis.crypto.subtle.verify(
    { name: 'ECDSA', hash: 'SHA-256' },
    verifyKey,
    sigBytes,
    signingInput
  );
  assert.equal(valid, true, 'WebCrypto ES256 Detached-JWS verification failed');
  return hdr;
}

function readReqBytes(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => resolve(Buffer.concat(chunks)));
    req.on('error', reject);
  });
}

// 1. Test GNAP ES256 key-bound grant lifecycle + RFC 9635 §4.2 interaction hash + consumed continuation revocation
async function testGNAPWebCryptoLifecycle() {
  let boundClientJWK = null;
  let activeContinueToken = 'cont_tok_initial_1';
  const consumedContinueTokens = new Set();
  let activeAccessToken = null;
  let grantRevoked = false;
  const asNonce = 'as_finish_nonce_xyz987654321';
  const interactRef = 'iref_approved_single_use_01';

  const server = http.createServer(async (req, res) => {
    try {
      const host = req.headers.host;
      const fullURI = `http://${host}${req.url}`;
      const rawBody = await readReqBytes(req);

      if (req.method === 'POST' && req.url === '/gnap/tx') {
        const body = JSON.parse(rawBody.toString('utf8'));
        assert.equal(body.client.key.proof, GNAP_PROOF_JWS_DETACHED);
        boundClientJWK = body.client.key.jwk;
        await verifyDetachedJWSOnMockServer(req, rawBody, fullURI, boundClientJWK, null);

        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(
          JSON.stringify({
            tx_id: 'tx_mock_1',
            interact: {
              redirect: `http://${host}/gnap/interact/ui_1`,
              user_code: 'ABCD-2345',
              finish: asNonce,
            },
            continue: {
              uri: `http://${host}/gnap/continue/tx_mock_1`,
              wait: 5,
              access_token: { value: activeContinueToken, bound: true },
            },
          })
        );
        return;
      }

      if (req.method === 'POST' && req.url === '/gnap/continue/tx_mock_1') {
        const authHdr = String(req.headers.authorization || '');
        assert.ok(authHdr.startsWith('GNAP '));
        const tok = authHdr.slice(5).trim();

        if (consumedContinueTokens.has(tok)) {
          grantRevoked = true;
          activeAccessToken = null;
          res.writeHead(401, { 'Content-Type': 'application/json' });
          res.end(JSON.stringify({ error: 'invalid_continuation', error_description: 'continuation token already consumed' }));
          return;
        }
        assert.equal(tok, activeContinueToken);
        await verifyDetachedJWSOnMockServer(req, rawBody, fullURI, boundClientJWK, tok);

        consumedContinueTokens.add(tok);
        activeContinueToken = 'cont_tok_rotated_2';
        const contBody = rawBody.length > 0 ? JSON.parse(rawBody.toString('utf8')) : {};
        assert.equal(contBody.interact_ref, interactRef);

        activeAccessToken = 'gnap_at_bound_1';
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(
          JSON.stringify({
            access_token: {
              value: activeAccessToken,
              access: [{ type: 'fx-settlement', actions: ['execute', 'read'] }],
              expires_in: 900,
              manage: {
                uri: `http://${host}/gnap/token/rotate`,
                revoke: `http://${host}/gnap/token/revoke`,
              },
            },
            continue: {
              uri: `http://${host}/gnap/continue/tx_mock_1`,
              access_token: { value: activeContinueToken, bound: true },
            },
          })
        );
        return;
      }

      if (req.method === 'POST' && req.url === '/gnap/token/rotate') {
        const tok = String(req.headers.authorization || '').slice(5).trim();
        if (grantRevoked || tok !== activeAccessToken) {
          res.writeHead(401, { 'Content-Type': 'application/json' });
          res.end(JSON.stringify({ error: 'invalid_token' }));
          return;
        }
        await verifyDetachedJWSOnMockServer(req, rawBody, fullURI, boundClientJWK, tok, true);
        activeAccessToken = 'gnap_at_bound_2';
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(
          JSON.stringify({
            access_token: {
              value: activeAccessToken,
              access: [{ type: 'fx-settlement', actions: ['execute', 'read'] }],
              expires_in: 900,
            },
          })
        );
        return;
      }

      if (req.method === 'POST' && req.url === '/gnap/token/revoke') {
        const tok = String(req.headers.authorization || '').slice(5).trim();
        await verifyDetachedJWSOnMockServer(req, rawBody, fullURI, boundClientJWK, tok);
        if (tok === activeAccessToken) activeAccessToken = null;
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ revoked: true }));
        return;
      }

      if (req.method === 'POST' && req.url === '/api/settlements') {
        const tok = String(req.headers.authorization || '').slice(5).trim();
        if (grantRevoked || !activeAccessToken || tok !== activeAccessToken) {
          res.writeHead(401, { 'Content-Type': 'application/json' });
          res.end(JSON.stringify({ error: 'invalid_token' }));
          return;
        }
        await verifyDetachedJWSOnMockServer(req, rawBody, fullURI, boundClientJWK, tok);
        res.writeHead(201, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ status: 'settled', received: JSON.parse(rawBody.toString('utf8')) }));
        return;
      }

      res.writeHead(404).end();
    } catch (err) {
      res.writeHead(400, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: 'invalid_proof', error_description: err.message }));
    }
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  const baseURL = `http://127.0.0.1:${port}`;

  try {
    const clientKey = await generateGNAPClientKeyPair({ kid: 'webcrypto-es256-1' });
    assert.equal(clientKey.publicJWK.kty, 'EC');
    assert.equal(clientKey.publicJWK.crv, 'P-256');

    // Step 1: Negotiate GNAP transaction
    const txOut = await requestGNAPGrant({
      txEndpoint: `${baseURL}/gnap/tx`,
      access: [
        {
          type: 'fx-settlement',
          actions: ['execute', 'read'],
          locations: [`${baseURL}/api/settlements`],
          datatypes: ['application/json'],
        },
      ],
      interact: {
        start: ['redirect', 'user_code'],
        finish: {
          method: 'redirect',
          uri: 'https://wallet.example/gnap/cb',
        },
      },
      clientKey,
    });
    assert.equal(txOut.data.interact.user_code, 'ABCD-2345');

    // Step 2: Verify RFC 9635 §4.2.3 interaction hash & callback verifier
    const expectedHash = await computeGNAPInteractHash({
      clientNonce: txOut.clientNonce,
      asNonce: txOut.data.interact.finish,
      interactRef,
      grantEndpointURI: txOut.grantEndpointURI,
    });
    const cbURL = `https://wallet.example/gnap/cb?interact_ref=${encodeURIComponent(interactRef)}&hash=${encodeURIComponent(expectedHash)}`;
    const verifiedCB = await verifyGNAPInteractCallback({
      callbackURL: cbURL,
      clientNonce: txOut.clientNonce,
      asNonce: txOut.data.interact.finish,
      grantEndpointURI: txOut.grantEndpointURI,
    });
    assert.equal(verifiedCB.interactRef, interactRef);

    await assert.rejects(
      () =>
        verifyGNAPInteractCallback({
          callbackURL: `${cbURL}tamper`,
          clientNonce: txOut.clientNonce,
          asNonce: txOut.data.interact.finish,
          grantEndpointURI: txOut.grantEndpointURI,
        }),
      /hash mismatch/
    );

    // Step 3: Continue grant with interact_ref
    const firstContToken = txOut.data.continue.access_token.value;
    const contRes = await continueGNAPGrant({
      continueURI: txOut.data.continue.uri,
      continueToken: firstContToken,
      interactRef: verifiedCB.interactRef,
      hash: verifiedCB.hash,
      clientKey,
    });
    assert.equal(contRes.access_token.value, 'gnap_at_bound_1');

    // Step 4: Call protected resource with fetchWithGNAPBoundToken
    const resCall = await fetchWithGNAPBoundToken(`${baseURL}/api/settlements`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ amount_minor: 250000, currency: 'USD' }),
      accessToken: contRes.access_token.value,
      clientKey,
    });
    assert.equal(resCall.status, 201);
    const resJSON = await resCall.json();
    assert.equal(resJSON.status, 'settled');

    // Step 5: Rotate GNAP access token
    const rotRes = await rotateGNAPToken({
      rotateURI: contRes.access_token.manage.uri,
      accessToken: contRes.access_token.value,
      clientKey,
    });
    assert.equal(rotRes.access_token.value, 'gnap_at_bound_2');

    // Step 6: Presenting the already-consumed first continuation token must fail & revoke the grant!
    await assert.rejects(
      () =>
        continueGNAPGrant({
          continueURI: txOut.data.continue.uri,
          continueToken: firstContToken,
          clientKey,
        }),
      /consumed/
    );

    const afterRevokeCall = await fetchWithGNAPBoundToken(`${baseURL}/api/settlements`, {
      method: 'POST',
      body: JSON.stringify({ amount_minor: 100 }),
      accessToken: rotRes.access_token.value,
      clientKey,
    });
    assert.equal(afterRevokeCall.status, 401);

    // Verify createGNAPDetachedJWS & revokeGNAPToken helper export surface
    const extraSig = await createGNAPDetachedJWS({
      privateKey: clientKey.privateKey,
      kid: clientKey.kid,
      method: 'GET',
      uri: `${baseURL}/api/settlements`,
    });
    assert.equal(extraSig.split('.').length, 3);
    const revOut = await revokeGNAPToken({
      revokeURI: `${baseURL}/gnap/token/revoke`,
      accessToken: 'gnap_at_bound_2',
      clientKey,
    });
    assert.equal(revOut.revoked, true);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}

// 2. Test Classical & Hybrid Post-Quantum Envelope WebCrypto Client Helper + Tamper Rejection
async function testHybridEnvelopeWebCrypto() {
  const fakeMLKEMEncapsKey = new Uint8Array(1184).fill(0x42);
  const fakeSharedPQ = new Uint8Array(32).fill(0xa5);
  const recipient = await generateClientEnvelopeKeyPair({
    kid: 'pqh-client-1',
    mlkemEncapsKeyBytes: fakeMLKEMEncapsKey,
  });

  const aad = encoder.encode('gnap-confidential-context-v1');
  const secretClaims = JSON.stringify({ sub: 'treasury:desk-1', access: [{ type: 'fx-pvp' }] });

  // Hybrid seal with pluggable KEM provider
  const env = await sealClientHybridEnvelope({
    recipientPublicKey: recipient.publicKey,
    recipientRawPublicBytes: recipient.rawPublicBytes,
    recipientKID: recipient.kid,
    mlkemEncapsKeyBytes: fakeMLKEMEncapsKey,
    kemEncapsulate: async (ek) => {
      assert.equal(ek.byteLength, 1184);
      const ct = new Uint8Array(1088);
      ct.fill(0x5c);
      return { sharedSecret: fakeSharedPQ, ciphertext: ct };
    },
    plaintext: secretClaims,
    aad,
  });
  assert.equal(env.suite, PQ_HYBRID_SUITE_X25519_MLKEM768);

  const opened = await openClientHybridEnvelope({
    recipientPrivateKey: recipient.privateKey,
    recipientRawPublicBytes: recipient.rawPublicBytes,
    recipientKID: recipient.kid,
    mlkemEncapsKeyBytes: fakeMLKEMEncapsKey,
    kemDecapsulate: async (ct) => {
      // Simulate ML-KEM implicit rejection if ciphertext is tampered!
      for (let i = 0; i < ct.length; i++) {
        if (ct[i] !== 0x5c) {
          return new Uint8Array(32).fill(0x11);
        }
      }
      return fakeSharedPQ;
    },
    envelope: env,
    aad,
    asText: true,
  });
  assert.equal(opened, secretClaims);

  // Bit-flip in KEM ciphertext must fail AES-GCM authentication!
  const tamperedKemBytes = base64URLToBytes(env.kemCiphertextB64);
  tamperedKemBytes[10] ^= 0x01;
  await assert.rejects(() =>
    openClientHybridEnvelope({
      recipientPrivateKey: recipient.privateKey,
      recipientRawPublicBytes: recipient.rawPublicBytes,
      recipientKID: recipient.kid,
      mlkemEncapsKeyBytes: fakeMLKEMEncapsKey,
      kemDecapsulate: async () => new Uint8Array(32).fill(0x11),
      envelope: { ...env, kemCiphertextB64: bytesToBase64URL(tamperedKemBytes) },
      aad,
    })
  );

  // Bit-flip in AAD must fail AES-GCM authentication!
  await assert.rejects(() =>
    openClientHybridEnvelope({
      recipientPrivateKey: recipient.privateKey,
      recipientRawPublicBytes: recipient.rawPublicBytes,
      recipientKID: recipient.kid,
      mlkemEncapsKeyBytes: fakeMLKEMEncapsKey,
      kemDecapsulate: async () => fakeSharedPQ,
      envelope: env,
      aad: encoder.encode('tampered-aad'),
    })
  );

  // Pure WebCrypto classical envelope mode (no KEM provider needed)
  const classicEnv = await sealClientHybridEnvelope({
    recipientPublicKey: recipient.publicKey,
    recipientRawPublicBytes: recipient.rawPublicBytes,
    recipientKID: recipient.kid,
    plaintext: 'classical-webcrypto-payload',
    aad,
  });
  const openedClassic = await openClientHybridEnvelope({
    recipientPrivateKey: recipient.privateKey,
    recipientRawPublicBytes: recipient.rawPublicBytes,
    recipientKID: recipient.kid,
    envelope: classicEnv,
    aad,
    asText: true,
  });
  assert.equal(openedClassic, 'classical-webcrypto-payload');
}

await testGNAPWebCryptoLifecycle();
await testHybridEnvelopeWebCrypto();
process.stdout.write('GNAP RFC 9635 & PQ-Hybrid WebCrypto ESM conformance tests: PASS\n');
