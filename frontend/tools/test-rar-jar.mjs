#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  DPoPClient,
  JAR_JWT_TYP,
  JARClient,
  JARError,
  RARBuilder,
  RARError,
  base64URLToBytes,
  generateJARKeyPair,
  isAuthorizationDetailsSubset,
  parseAuthorizationDetails,
  serializeAuthorizationDetails,
  validateAuthorizationDetails,
} from '../auth/index.js';

function decodeJWTPart(part) {
  return JSON.parse(new TextDecoder().decode(base64URLToBytes(part)));
}

// 1. RARBuilder: FAPI 2.0 payment_initiation + multi-currency FX PvP settlement validation & serialization
{
  const builder = new RARBuilder()
    .addPaymentInitiation({
      instructedAmount: { currency: 'USD', amount: '250000.00' },
      creditorName: 'CLS Settlement Bank NY',
      creditorBIC: 'CLSBUS33XXX',
      locations: ['https://treasury.rawgo.bank/api/ledger/settlement'],
      actions: ['initiate', 'status', 'cancel'],
    })
    .addFXPvPSettlement({
      sellCurrency: 'eur',
      buyCurrency: 'usd',
      maxSellAmountMinor: 500_000_000,
      counterpartyBIC: 'chasus33xxx',
      locations: ['https://treasury.rawgo.bank/api/ledger/fx-treasury/pvp/settle'],
    });

  const details = builder.build();
  assert.equal(details.length, 2);
  assert.equal(details[0].type, 'payment_initiation');
  assert.equal(details[1].type, 'fx_pvp_settlement');
  assert.equal(details[1].sellCurrency, 'EUR');
  assert.equal(details[1].buyCurrency, 'USD');
  assert.equal(details[1].counterpartyBIC, 'CHASUS33XXX');

  const json = builder.toJSON();
  const roundtrip = parseAuthorizationDetails(json);
  assert.deepEqual(roundtrip, details);

  // Subset narrowing checks (RFC 9396 §6)
  const narrowed = validateAuthorizationDetails([
    {
      type: 'payment_initiation',
      instructedAmount: { currency: 'USD', amount: '250000.00' },
      creditorName: 'CLS Settlement Bank NY',
      creditorBIC: 'CLSBUS33XXX',
      locations: ['https://treasury.rawgo.bank/api/ledger/settlement'],
      actions: ['status'],
    },
  ]);
  assert.equal(isAuthorizationDetailsSubset(narrowed, details), true);

  // Escalating action ('refund' not in granted actions) must fail subset check
  const escalatedAction = [
    {
      ...narrowed[0],
      actions: ['status', 'refund'],
    },
  ];
  assert.equal(isAuthorizationDetailsSubset(escalatedAction, details), false);

  // Changing custom domain field (instructedAmount.amount) must fail subset check
  const escalatedAmount = [
    {
      ...narrowed[0],
      instructedAmount: { currency: 'USD', amount: '999999.00' },
    },
  ];
  assert.equal(isAuthorizationDetailsSubset(escalatedAmount, details), false);

  // Invalid empty type must throw RARError
  assert.throws(() => validateAuthorizationDetails([]), RARError);
  assert.throws(() => validateAuthorizationDetails([{ type: '   ' }]), RARError);
  assert.throws(
    () => serializeAuthorizationDetails([{ type: 'fx_pvp_settlement', actions: [''] }]),
    RARError,
  );
}

// 2. WebCrypto ES256 JAR Request Object generation & cryptographic verification
{
  const jar = new JARClient({
    clientId: 'fx-desk-client',
    audience: 'https://auth.rawgo.bank',
    alg: 'ES256',
    lifetimeSeconds: 180,
  });

  const jwks = await jar.getPublicJWKS();
  assert.equal(jwks.keys.length, 1);
  const pubJwk = jwks.keys[0];
  assert.equal(pubJwk.kty, 'EC');
  assert.equal(pubJwk.crv, 'P-256');
  assert.equal(pubJwk.alg, 'ES256');
  assert.equal(pubJwk.use, 'sig');
  assert.equal(pubJwk.d, undefined, 'public JWK must never expose private scalar d');

  const rar = new RARBuilder().addFXPvPSettlement({
    sellCurrency: 'EUR',
    buyCurrency: 'USD',
    maxSellAmountMinor: 100_000_00,
    counterpartyBIC: 'DEUTDEFFXXX',
  });

  const requestJwt = await jar.createRequestObject({
    response_type: 'code',
    redirect_uri: 'https://desk.rawgo.bank/callback',
    scope: 'openid treasury:pvp',
    code_challenge: 'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM',
    code_challenge_method: 'S256',
    authorization_details: rar,
  });

  const parts = requestJwt.split('.');
  assert.equal(parts.length, 3);
  const header = decodeJWTPart(parts[0]);
  const payload = decodeJWTPart(parts[1]);
  const sigBytes = base64URLToBytes(parts[2]);

  assert.equal(header.typ, JAR_JWT_TYP);
  assert.equal(header.alg, 'ES256');
  assert.equal(header.kid, pubJwk.kid);
  assert.equal(sigBytes.byteLength, 64, 'ES256 IEEE P1363 signature must be 64 bytes');

  assert.equal(payload.iss, 'fx-desk-client');
  assert.equal(payload.aud, 'https://auth.rawgo.bank');
  assert.equal(payload.client_id, 'fx-desk-client');
  assert.equal(payload.exp - payload.iat, 180);
  assert.equal(payload.authorization_details.length, 1);
  assert.equal(payload.authorization_details[0].type, 'fx_pvp_settlement');

  // Verify signature independently via WebCrypto importKey
  const importedPub = await globalThis.crypto.subtle.importKey(
    'jwk',
    { kty: 'EC', crv: 'P-256', x: pubJwk.x, y: pubJwk.y },
    { name: 'ECDSA', namedCurve: 'P-256' },
    false,
    ['verify'],
  );
  const valid = await globalThis.crypto.subtle.verify(
    { name: 'ECDSA', hash: { name: 'SHA-256' } },
    importedPub,
    sigBytes,
    new TextEncoder().encode(`${parts[0]}.${parts[1]}`),
  );
  assert.equal(valid, true, 'WebCrypto ECDSA P-256 verification of JAR Request Object must succeed');

  // RFC 9101 §4: request / request_uri inside JAR claims must be rejected
  await assert.rejects(
    () => jar.createRequestObject({ response_type: 'code', request: 'nested' }),
    (err) => err instanceof JARError && err.code === 'invalid_request_object',
  );
  await assert.rejects(
    () => jar.createRequestObject({ response_type: 'code', request_uri: 'urn:ietf:params:oauth:request_uri:1' }),
    (err) => err instanceof JARError && err.code === 'invalid_request_object',
  );
}

// 3. WebCrypto RS256 JAR Request Object generation & verification
{
  const kp = await generateJARKeyPair({ alg: 'RS256', kid: 'rsa-jar-key-1' });
  assert.equal(kp.publicJwk.kty, 'RSA');
  assert.equal(kp.publicJwk.alg, 'RS256');
  assert.equal(kp.publicJwk.kid, 'rsa-jar-key-1');
  assert.equal(kp.publicJwk.d, undefined);

  const jar = new JARClient({
    clientId: 'institutional-custodian',
    audience: 'https://auth.rawgo.bank',
    alg: 'RS256',
    keyPair: kp,
  });
  const jwt = await jar.createRequestObject({ response_type: 'code', scope: 'openid' });
  const parts = jwt.split('.');
  const importedRsa = await globalThis.crypto.subtle.importKey(
    'jwk',
    { kty: 'RSA', n: kp.publicJwk.n, e: kp.publicJwk.e, alg: 'RS256', ext: true },
    { name: 'RSASSA-PKCS1-v1_5', hash: { name: 'SHA-256' } },
    false,
    ['verify'],
  );
  const rsaValid = await globalThis.crypto.subtle.verify(
    { name: 'RSASSA-PKCS1-v1_5' },
    importedRsa,
    base64URLToBytes(parts[2]),
    new TextEncoder().encode(`${parts[0]}.${parts[1]}`),
  );
  assert.equal(rsaValid, true, 'WebCrypto RS256 verification of JAR Request Object must succeed');
}

// 4. JAR + PAR + DPoP Nonce Challenge Integration
{
  const dpop = new DPoPClient();
  let parAttempts = 0;

  const jar = new JARClient({
    clientId: 'fx-desk-par',
    audience: 'https://auth.rawgo.bank',
    fetchImpl: async (url, init) => {
      parAttempts += 1;
      assert.equal(url, 'https://auth.rawgo.bank/oauth/par');
      assert.equal(init.method, 'POST');
      assert.match(init.headers.Authorization, /^Basic /);
      assert.ok(init.headers.DPoP, 'DPoP proof must accompany PAR request');

      const dpopPayload = decodeJWTPart(init.headers.DPoP.split('.')[1]);
      const form = new URLSearchParams(init.body);
      assert.equal(form.get('client_id'), 'fx-desk-par');
      assert.ok(form.get('request').split('.').length === 3);

      if (parAttempts === 1) {
        assert.equal(dpopPayload.nonce, undefined);
        return new Response(JSON.stringify({ error: 'use_dpop_nonce' }), {
          status: 400,
          headers: { 'Content-Type': 'application/json', 'DPoP-Nonce': 'srv-nonce-par-1' },
        });
      }
      assert.equal(dpopPayload.nonce, 'srv-nonce-par-1');
      return new Response(
        JSON.stringify({
          request_uri: 'urn:ietf:params:oauth:request_uri:jar_par_ok_99',
          expires_in: 60,
        }),
        { status: 201, headers: { 'Content-Type': 'application/json' } },
      );
    },
  });

  const parRes = await jar.pushAuthorizationRequest(
    'https://auth.rawgo.bank/oauth/par',
    {
      response_type: 'code',
      redirect_uri: 'https://desk.rawgo.bank/cb',
      code_challenge: 'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM',
      code_challenge_method: 'S256',
      authorization_details: [
        {
          type: 'fx_pvp_settlement',
          sellCurrency: 'GBP',
          buyCurrency: 'JPY',
          maxSellAmountMinor: 50_000_00,
          actions: ['settle'],
        },
      ],
    },
    { clientSecret: 'par-secret', dpopClient: dpop },
  );

  assert.equal(parAttempts, 2);
  assert.equal(parRes.requestUri, 'urn:ietf:params:oauth:request_uri:jar_par_ok_99');
  assert.equal(parRes.expiresIn, 60);
}

process.stdout.write('RFC 9101 JAR + RFC 9396 RAR WebCrypto Conformance Suite: PASS\n');
