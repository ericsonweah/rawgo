#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';

import {
  RAWGO_FRONTEND_VERSION,
  FRONTEND_VERSION,
  Auth,
} from '../index.js';

import {
  GRANT_TYPE_PRE_AUTHORIZED_CODE,
  OPENID4VCI_PROOF_JWT_TYP,
  CREDENTIAL_FORMAT_SD_JWT_VC,
  CREDENTIAL_FORMAT_MSO_MDOC,
  GRANT_TYPE_TOKEN_EXCHANGE,
  TOKEN_TYPE_ACCESS_TOKEN,
  TOKEN_TYPE_ID_TOKEN,
  TOKEN_TYPE_JWT,
  SECURITY_EVENT_TOKEN_TYP,
  CAEP_EVENT_SESSION_REVOKED,
  CAEP_EVENT_TOKEN_CLAIMS_CHANGE,
  CAEP_EVENT_CREDENTIAL_CHANGE,
  CAEP_EVENT_ASSURANCE_LEVEL_CHANGE,
  CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE,
  parseCredentialOffer,
  createOpenID4VCIKeyProof,
  exchangePreAuthorizedCode,
  requestVerifiableCredential,
  requestBatchVerifiableCredentials,
  pollDeferredCredential,
  exchangeTokenRFC8693,
  extractDelegationChain,
  verifySecurityEventToken,
  pollCAEPStream,
  CAEPClientSessionGuard,
} from '../auth/openid4vci_tokenexchange_caep.js';

import {
  bytesToBase64URL,
  base64URLToBytes,
} from '../auth/passkeys.js';

const encoder = new TextEncoder();
const decoder = new TextDecoder();

function decodeB64Json(seg) {
  return JSON.parse(decoder.decode(base64URLToBytes(seg)));
}

async function signCompactJWS(header, payload, privateKey, alg = 'ES256') {
  const h = bytesToBase64URL(encoder.encode(JSON.stringify(header)));
  const p = bytesToBase64URL(encoder.encode(JSON.stringify(payload)));
  const input = `${h}.${p}`;
  const sigAlg = alg === 'EdDSA' ? { name: 'Ed25519' } : { name: 'ECDSA', hash: 'SHA-256' };
  const sig = await globalThis.crypto.subtle.sign(sigAlg, privateKey, encoder.encode(input));
  return `${input}.${bytesToBase64URL(new Uint8Array(sig))}`;
}

assert.equal(RAWGO_FRONTEND_VERSION, '1.12.0', '@rawgo/frontend RAWGO_FRONTEND_VERSION must be 1.12.0');
assert.equal(FRONTEND_VERSION, '1.12.0', '@rawgo/frontend FRONTEND_VERSION must be 1.12.0');
assert.equal(Auth.parseCredentialOffer, parseCredentialOffer);
assert.equal(Auth.CAEPClientSessionGuard, CAEPClientSessionGuard);
assert.equal(CREDENTIAL_FORMAT_SD_JWT_VC, 'dc+sd-jwt');
assert.equal(CREDENTIAL_FORMAT_MSO_MDOC, 'mso_mdoc');

// ============================================================================
// 1. OpenID4VCI 1.0 Credential Offer, Key Proofs, Single/Batch & Deferred Flows
// ============================================================================
{
  const rawOffer = {
    credential_issuer: 'https://issuer.rawgo.example',
    credential_configuration_ids: ['IdentityCredential', 'MobileDrivingLicense'],
    grants: {
      [GRANT_TYPE_PRE_AUTHORIZED_CODE]: {
        'pre-authorized_code': 'preauth_code_xyz_987',
        tx_code: {
          input_mode: 'numeric',
          length: 6,
          description: 'Enter your 6-digit citizen PIN',
        },
      },
      authorization_code: {
        issuer_state: 'state_abc_123',
      },
    },
  };

  const offerUri = `openid-credential-offer://?credential_offer=${encodeURIComponent(JSON.stringify(rawOffer))}`;
  const parsed = parseCredentialOffer(offerUri);
  assert.equal(parsed.credentialIssuer, 'https://issuer.rawgo.example');
  assert.deepEqual(parsed.credentialConfigurationIds, ['IdentityCredential', 'MobileDrivingLicense']);
  assert.equal(parsed.preAuthorized.preAuthorizedCode, 'preauth_code_xyz_987');
  assert.equal(parsed.preAuthorized.txCode.inputMode, 'numeric');
  assert.equal(parsed.preAuthorized.txCode.length, 6);
  assert.equal(parsed.authorizationCode.issuerState, 'state_abc_123');

  assert.throws(() => parseCredentialOffer('openid-credential-offer://?foo=bar'), /missing credential_offer/);
  assert.throws(
    () => parseCredentialOffer({ credential_issuer: 'javascript:alert(1)', credential_configuration_ids: ['x'] }),
    /https or http scheme/,
  );

  // ES256 & EdDSA OpenID4VCI key proofs
  const holderES256 = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const esProof = await createOpenID4VCIKeyProof({
    privateKey: holderES256.privateKey,
    publicKey: holderES256.publicKey,
    alg: 'ES256',
    credentialIssuer: 'https://issuer.rawgo.example',
    cNonce: 'cnonce_fresh_001',
    clientId: 'wallet-app',
    iat: 1730000000,
  });
  const esParts = esProof.split('.');
  assert.equal(esParts.length, 3);
  const esHeader = decodeB64Json(esParts[0]);
  const esPayload = decodeB64Json(esParts[1]);
  assert.equal(esHeader.typ, OPENID4VCI_PROOF_JWT_TYP);
  assert.equal(esHeader.alg, 'ES256');
  assert.equal(esHeader.jwk.kty, 'EC');
  assert.equal('d' in esHeader.jwk, false);
  assert.equal(esPayload.aud, 'https://issuer.rawgo.example');
  assert.equal(esPayload.nonce, 'cnonce_fresh_001');
  assert.equal(esPayload.iss, 'wallet-app');
  const esSigOk = await globalThis.crypto.subtle.verify(
    { name: 'ECDSA', hash: 'SHA-256' },
    holderES256.publicKey,
    base64URLToBytes(esParts[2]),
    encoder.encode(`${esParts[0]}.${esParts[1]}`),
  );
  assert.equal(esSigOk, true, 'ES256 OpenID4VCI key proof signature must verify');

  const holderEd = await globalThis.crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  const edProof = await createOpenID4VCIKeyProof({
    privateKey: holderEd.privateKey,
    publicKey: holderEd.publicKey,
    alg: 'EdDSA',
    audience: 'https://issuer.rawgo.example',
    nonce: 'cnonce_fresh_002',
    useDidJwk: true,
  });
  const edHeader = decodeB64Json(edProof.split('.')[0]);
  assert.equal(edHeader.typ, OPENID4VCI_PROOF_JWT_TYP);
  assert.equal(edHeader.alg, 'EdDSA');
  assert.ok(edHeader.kid.startsWith('did:jwk:'), 'useDidJwk must encode holder key as did:jwk');

  // Negative proof creation guards
  await assert.rejects(
    () =>
      createOpenID4VCIKeyProof({
        privateKey: holderES256.privateKey,
        publicKey: holderES256.publicKey,
        alg: 'HS256',
        audience: 'https://issuer.rawgo.example',
        nonce: 'n1',
      }),
    /ES256 or EdDSA/,
  );
  const leakedPrivJwk = await globalThis.crypto.subtle.exportKey('jwk', holderES256.privateKey);
  await assert.rejects(
    () =>
      createOpenID4VCIKeyProof({
        privateKey: holderES256.privateKey,
        publicJwk: leakedPrivJwk,
        alg: 'ES256',
        audience: 'https://issuer.rawgo.example',
        nonce: 'n1',
      }),
    /Private JWK parameter "d" is forbidden/,
  );

  // Pre-authorized code exchange + single + batch + deferred credential endpoints
  const tokenResult = await exchangePreAuthorizedCode({
    tokenEndpoint: 'https://issuer.rawgo.example/oauth/token',
    preAuthorizedCode: parsed.preAuthorized.preAuthorizedCode,
    txCode: '482910',
    clientId: 'wallet-app',
    fetch: async (url, init) => {
      assert.equal(url, 'https://issuer.rawgo.example/oauth/token');
      const form = new URLSearchParams(init.body);
      assert.equal(form.get('grant_type'), GRANT_TYPE_PRE_AUTHORIZED_CODE);
      assert.equal(form.get('pre-authorized_code'), 'preauth_code_xyz_987');
      assert.equal(form.get('tx_code'), '482910');
      return new Response(
        JSON.stringify({
          access_token: 'vci_at_001',
          token_type: 'Bearer',
          expires_in: 300,
          c_nonce: 'cnonce_issued_1',
          c_nonce_expires_in: 300,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    },
  });
  assert.equal(tokenResult.accessToken, 'vci_at_001');
  assert.equal(tokenResult.cNonce, 'cnonce_issued_1');

  const singleCred = await requestVerifiableCredential({
    credentialEndpoint: 'https://issuer.rawgo.example/oauth/vci/credential',
    accessToken: tokenResult.accessToken,
    credentialConfigurationId: 'IdentityCredential',
    proofJwt: esProof,
    fetch: async (url, init) => {
      assert.equal(init.headers.Authorization, 'Bearer vci_at_001');
      const body = JSON.parse(init.body);
      assert.equal(body.credential_configuration_id, 'IdentityCredential');
      assert.equal(body.proof.proof_type, 'jwt');
      assert.equal(body.proof.jwt, esProof);
      return new Response(
        JSON.stringify({
          format: CREDENTIAL_FORMAT_SD_JWT_VC,
          credential: 'eyJhbGciOiJFUzI1NiJ9.eyJ2Y3QiOiJ1cm46cmF3Z286aWQifQ.sig~disc1~',
          c_nonce: 'cnonce_next_2',
          c_nonce_expires_in: 300,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    },
  });
  assert.equal(singleCred.deferred, false);
  assert.equal(singleCred.format, 'dc+sd-jwt');
  assert.equal(singleCred.cNonce, 'cnonce_next_2');

  const batchCred = await requestBatchVerifiableCredentials({
    batchCredentialEndpoint: 'https://issuer.rawgo.example/oauth/vci/batch_credential',
    accessToken: tokenResult.accessToken,
    credentialRequests: [
      { credentialConfigurationId: 'IdentityCredential', proofJwt: esProof },
      { credentialConfigurationId: 'MobileDrivingLicense', proofJwt: edProof },
    ],
    fetch: async (_url, init) => {
      const body = JSON.parse(init.body);
      assert.equal(body.credential_requests.length, 2);
      return new Response(
        JSON.stringify({
          credential_responses: [
            { format: 'dc+sd-jwt', credential: 'sdjwt_cred_1' },
            { format: 'mso_mdoc', credential: 'mdoc_b64u_cred_2' },
          ],
          c_nonce: 'cnonce_batch_3',
          c_nonce_expires_in: 300,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    },
  });
  assert.equal(batchCred.credentialResponses.length, 2);
  assert.equal(batchCred.credentialResponses[1].format, 'mso_mdoc');

  // Deferred issuance (202 Accepted -> issuance_pending -> 200 OK)
  const deferredInit = await requestVerifiableCredential({
    credentialEndpoint: 'https://issuer.rawgo.example/oauth/vci/credential',
    accessToken: tokenResult.accessToken,
    credentialConfigurationId: 'IdentityCredential',
    proofJwt: esProof,
    deferred: true,
    fetch: async () =>
      new Response(JSON.stringify({ transaction_id: 'tx_def_001', interval: 1 }), {
        status: 202,
        headers: { 'Content-Type': 'application/json' },
      }),
  });
  assert.equal(deferredInit.deferred, true);
  assert.equal(deferredInit.transactionId, 'tx_def_001');

  let pollCalls = 0;
  const deferredResolved = await pollDeferredCredential({
    deferredCredentialEndpoint: 'https://issuer.rawgo.example/oauth/vci/deferred_credential',
    accessToken: tokenResult.accessToken,
    transactionId: deferredInit.transactionId,
    maxAttempts: 2,
    intervalMs: 1,
    fetch: async () => {
      pollCalls++;
      if (pollCalls === 1) {
        return new Response(JSON.stringify({ error: 'issuance_pending', interval: 1 }), {
          status: 400,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(
        JSON.stringify({ format: 'dc+sd-jwt', credential: 'deferred_sdjwt_ready' }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    },
  });
  assert.equal(pollCalls, 2);
  assert.equal(deferredResolved.pending, false);
  assert.equal(deferredResolved.credential, 'deferred_sdjwt_ready');
}

// ============================================================================
// 2. RFC 8693 Token Exchange & Multi-Hop Nested `act` Delegation Chain
// ============================================================================
{
  const hop2Claims = {
    iss: 'https://auth.rawgo.example',
    sub: 'user:alice',
    aud: ['https://ledger.rawgo.example'],
    scope: 'ledger:read',
    act: {
      sub: 'svc:risk-engine',
      client_id: 'risk-service',
      act: {
        sub: 'svc:edge-gateway',
        client_id: 'edge-gateway',
      },
    },
  };
  const mockJwt = `${bytesToBase64URL(encoder.encode('{"alg":"ES256","typ":"at+jwt"}'))}.${bytesToBase64URL(encoder.encode(JSON.stringify(hop2Claims)))}.sig`;

  const exchanged = await exchangeTokenRFC8693({
    tokenEndpoint: 'https://auth.rawgo.example/oauth/token',
    subjectToken: 'upstream_user_jwt',
    subjectTokenType: TOKEN_TYPE_ACCESS_TOKEN,
    actorToken: 'risk_actor_jwt',
    actorTokenType: TOKEN_TYPE_JWT,
    requestedTokenType: TOKEN_TYPE_ACCESS_TOKEN,
    audience: 'https://ledger.rawgo.example',
    scope: ['ledger:read'],
    clientId: 'risk-service',
    clientSecret: 's3cr3t',
    fetch: async (_url, init) => {
      assert.ok(init.headers.Authorization.startsWith('Basic '));
      const form = new URLSearchParams(init.body);
      assert.equal(form.get('grant_type'), GRANT_TYPE_TOKEN_EXCHANGE);
      assert.equal(form.get('subject_token'), 'upstream_user_jwt');
      assert.equal(form.get('actor_token'), 'risk_actor_jwt');
      assert.equal(form.get('actor_token_type'), TOKEN_TYPE_JWT);
      assert.equal(form.get('audience'), 'https://ledger.rawgo.example');
      assert.equal(form.get('scope'), 'ledger:read');
      return new Response(
        JSON.stringify({
          access_token: mockJwt,
          issued_token_type: TOKEN_TYPE_ACCESS_TOKEN,
          token_type: 'Bearer',
          expires_in: 300,
          scope: 'ledger:read',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    },
  });
  assert.equal(exchanged.issuedTokenType, TOKEN_TYPE_ACCESS_TOKEN);
  assert.equal(TOKEN_TYPE_ID_TOKEN, 'urn:ietf:params:oauth:token-type:id_token');

  const chain = extractDelegationChain(exchanged.accessToken);
  assert.deepEqual(chain, [
    { sub: 'svc:risk-engine', client_id: 'risk-service' },
    { sub: 'svc:edge-gateway', client_id: 'edge-gateway' },
  ]);
  assert.deepEqual(extractDelegationChain({ sub: 'user:alice', iss: 'https://auth.rawgo.example' }), []);

  // Cyclic act protection
  const cyclic = { sub: 'svc:a', client_id: 'a' };
  cyclic.act = cyclic;
  assert.throws(() => extractDelegationChain({ sub: 'u1', iss: 'https://iss', act: cyclic }), /Cyclic act/);
}

// ============================================================================
// 3. RFC 8417 Security Event Token (SET), SSF Poll & CAEP 1.0 Session Guard
// ============================================================================
{
  const transmitterKey = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const transmitterPubJwk = await globalThis.crypto.subtle.exportKey('jwk', transmitterKey.publicKey);
  transmitterPubJwk.kid = 'ssf-key-1';
  const jwks = { keys: [transmitterPubJwk] };

  const nowSec = 1730001000;
  const validDowngradeSet = await signCompactJWS(
    { typ: SECURITY_EVENT_TOKEN_TYP, alg: 'ES256', kid: 'ssf-key-1' },
    {
      iss: 'https://issuer.rawgo.example',
      aud: ['https://app.rawgo.example'],
      iat: nowSec,
      jti: 'set_jti_downgrade_1',
      txn: 'txn_001',
      sub_id: {
        format: 'iss_sub',
        iss: 'https://issuer.rawgo.example',
        sub: 'user:alice',
      },
      events: {
        [CAEP_EVENT_ASSURANCE_LEVEL_CHANGE]: {
          current_level: 'urn:rawgo:acr:password',
          previous_level: 'urn:rawgo:acr:phishing-resistant-hardware',
          change_direction: 'decrease',
          event_timestamp: nowSec,
        },
      },
    },
    transmitterKey.privateKey,
    'ES256',
  );

  const verifiedSet = await verifySecurityEventToken(validDowngradeSet, {
    jwks,
    expectedIssuer: 'https://issuer.rawgo.example',
    expectedAudience: 'https://app.rawgo.example',
    nowSeconds: nowSec,
  });
  assert.equal(verifiedSet.jti, 'set_jti_downgrade_1');
  assert.equal(verifiedSet.sub_id.sub, 'user:alice');

  // Strict RFC 8417 negative tests: reject access token, ID token, exp claim, alg:none
  const forgedAccessTokenAsSet = await signCompactJWS(
    { typ: 'at+jwt', alg: 'ES256', kid: 'ssf-key-1' },
    {
      iss: 'https://issuer.rawgo.example',
      aud: 'https://app.rawgo.example',
      iat: nowSec,
      jti: 'at_1',
      sub: 'user:alice',
      events: { [CAEP_EVENT_SESSION_REVOKED]: {} },
    },
    transmitterKey.privateKey,
  );
  await assert.rejects(
    () => verifySecurityEventToken(forgedAccessTokenAsSet, { jwks, nowSeconds: nowSec }),
    /expected secevent\+jwt/,
  );

  const setWithExp = await signCompactJWS(
    { typ: SECURITY_EVENT_TOKEN_TYP, alg: 'ES256', kid: 'ssf-key-1' },
    {
      iss: 'https://issuer.rawgo.example',
      aud: 'https://app.rawgo.example',
      iat: nowSec,
      exp: nowSec + 300,
      jti: 'set_with_exp',
      sub_id: { format: 'opaque', id: 'user:alice' },
      events: { [CAEP_EVENT_SESSION_REVOKED]: {} },
    },
    transmitterKey.privateKey,
  );
  await assert.rejects(
    () => verifySecurityEventToken(setWithExp, { jwks, nowSeconds: nowSec }),
    /exp claim is disallowed/,
  );

  const algNoneToken = `${bytesToBase64URL(encoder.encode('{"typ":"secevent+jwt","alg":"none"}'))}.${bytesToBase64URL(encoder.encode('{"jti":"1"}'))}.sig`;
  await assert.rejects(() => verifySecurityEventToken(algNoneToken, { jwks, nowSeconds: nowSec }), /forbidden SET algorithm/);

  // CAEP Poll + CAEPClientSessionGuard lifecycle
  const revokeSet = await signCompactJWS(
    { typ: SECURITY_EVENT_TOKEN_TYP, alg: 'ES256', kid: 'ssf-key-1' },
    {
      iss: 'https://issuer.rawgo.example',
      aud: 'https://app.rawgo.example',
      iat: nowSec + 10,
      jti: 'set_jti_revoke_2',
      sub_id: {
        format: 'iss_sub',
        iss: 'https://issuer.rawgo.example',
        sub: 'user:alice',
      },
      events: {
        [CAEP_EVENT_SESSION_REVOKED]: {
          initiating_entity: 'admin',
          reason_admin: 'incident-response',
          event_timestamp: nowSec + 10,
        },
      },
    },
    transmitterKey.privateKey,
  );

  const claimsChangeSet = await signCompactJWS(
    { typ: SECURITY_EVENT_TOKEN_TYP, alg: 'ES256', kid: 'ssf-key-1' },
    {
      iss: 'https://issuer.rawgo.example',
      aud: 'https://app.rawgo.example',
      iat: nowSec + 5,
      jti: 'set_jti_claims_3',
      sub_id: {
        format: 'iss_sub',
        iss: 'https://issuer.rawgo.example',
        sub: 'user:alice',
      },
      events: {
        [CAEP_EVENT_TOKEN_CLAIMS_CHANGE]: {
          claims: { role: 'auditor' },
          event_timestamp: nowSec + 5,
        },
      },
    },
    transmitterKey.privateKey,
  );

  const pollResp = await pollCAEPStream({
    pollEndpoint: 'https://issuer.rawgo.example/oauth/ssf/poll',
    streamId: 'stream_main',
    ack: ['set_prev_0'],
    maxEvents: 10,
    returnImmediately: true,
    jwks,
    expectedIssuer: 'https://issuer.rawgo.example',
    expectedAudience: 'https://app.rawgo.example',
    nowSeconds: nowSec + 15,
    fetch: async (_url, init) => {
      const body = JSON.parse(init.body);
      assert.deepEqual(body.ack, ['set_prev_0']);
      assert.equal(body.returnImmediately, true);
      return new Response(
        JSON.stringify({
          sets: {
            set_jti_downgrade_1: validDowngradeSet,
            set_jti_claims_3: claimsChangeSet,
            set_jti_revoke_2: revokeSet,
          },
          moreAvailable: false,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    },
  });
  assert.equal(pollResp.verifiedSets.length, 3);
  assert.equal(pollResp.moreAvailable, false);

  let stepUpEvents = 0;
  let revokedEvents = 0;
  let claimsEvents = 0;
  const guard = new CAEPClientSessionGuard({
    requiredAcrs: ['urn:rawgo:acr:phishing-resistant-hardware'],
    activeToken: {
      iss: 'https://issuer.rawgo.example',
      sub: 'user:alice',
      sid: 'sess_alice_1',
      iat: nowSec - 60,
      auth_time: nowSec - 60,
      exp: nowSec + 3600,
      acr: 'urn:rawgo:acr:phishing-resistant-hardware',
    },
    onStepUpRequired: () => {
      stepUpEvents++;
    },
    onClaimsChanged: () => {
      claimsEvents++;
    },
    onSessionRevoked: () => {
      revokedEvents++;
    },
  });

  assert.equal(guard.evaluateSession().action, 'allow');

  // 1. Assurance level downgrade -> step_up required
  const afterDowngrade = guard.ingestVerifiedSET(pollResp.verifiedSets[0]);
  assert.equal(afterDowngrade.action, 'step_up');
  assert.equal(afterDowngrade.stepUpRequired, true);
  assert.equal(stepUpEvents, 1);

  // Duplicate JTI is ignored idempotently
  const dupResult = guard.ingestVerifiedSET(pollResp.verifiedSets[0]);
  assert.equal(dupResult.duplicate, true);
  assert.equal(stepUpEvents, 1);

  // 2. Token claims change -> merges updated claims
  const afterClaims = guard.ingestVerifiedSET(pollResp.verifiedSets[1]);
  assert.equal(afterClaims.updatedClaims.role, 'auditor');
  assert.equal(claimsEvents, 1);

  // 3. Session revoked -> immediate revoke even though exp > now
  const afterRevoke = guard.ingestVerifiedSET(pollResp.verifiedSets[2]);
  assert.equal(afterRevoke.action, 'revoke');
  assert.equal(afterRevoke.revoked, true);
  assert.equal(afterRevoke.reason, 'caep_session_revoked');
  assert.equal(revokedEvents, 1);

  // Also verify credential-change & device-compliance-change event constants + enforcement
  assert.equal(CAEP_EVENT_CREDENTIAL_CHANGE, 'https://schemas.openid.net/secevent/caep/event-type/credential-change');
  assert.equal(
    CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE,
    'https://schemas.openid.net/secevent/caep/event-type/device-compliance-change',
  );
  const deviceGuard = new CAEPClientSessionGuard({
    activeToken: { sub: 'user:bob', sid: 'sess_bob', iat: nowSec - 30, exp: nowSec + 3600 },
  });
  const afterNonCompliant = deviceGuard.ingestVerifiedSET({
    jti: 'set_dev_1',
    iat: nowSec,
    sub_id: { format: 'session_id', session_id: 'sess_bob' },
    events: {
      [CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE]: {
        current_status: 'not-compliant',
        previous_status: 'compliant',
        event_timestamp: nowSec,
      },
    },
  });
  assert.equal(afterNonCompliant.revoked, true);
  assert.equal(afterNonCompliant.deviceCompliant, false);
}

process.stdout.write(
  '@rawgo/frontend v1.9.0 OpenID4VCI 1.0, RFC 8693 Token Exchange, and OpenID SSF / CAEP 1.0 tests: OK\n',
);
