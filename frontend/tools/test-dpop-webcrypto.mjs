#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import http from 'node:http';
import {
  bytesToBase64URL,
  base64URLToBytes,
  computeJWKThumbprintSHA256,
  computeDPoPATH,
  normalizeDPoPHTU,
  generateDPoPKeyPair,
  DPoPClient,
} from '../auth/index.js';

function decodeJWSJsonPart(b64url) {
  return JSON.parse(new TextDecoder().decode(base64URLToBytes(b64url)));
}

function parseArgValue(args, flag) {
  const idx = args.indexOf(flag);
  if (idx !== -1 && idx + 1 < args.length) {
    return args[idx + 1];
  }
  return '';
}

async function runSelfTest() {
  // 1. Official RFC 7638 §3.1 RSA 2048 JWK Thumbprint test vector
  const rfc7638RsaJwk = {
    kty: 'RSA',
    n:
      '0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAt' +
      'VT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn6' +
      '4tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FD' +
      'W2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n9' +
      '1CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINH' +
      'aQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw',
    e: 'AQAB',
    alg: 'RS256',
    kid: '2011-04-29',
  };
  const rsaThumbprint = await computeJWKThumbprintSHA256(rfc7638RsaJwk);
  assert.equal(rsaThumbprint, 'NzbLsXh8uDCcd-6MNwXF4W_7noWXFZAfHkxZsRGC9Xs');

  // 2. Deterministic EC P-256 JWK vector (RFC 7517 Appendix A.1 public coordinates)
  const sampleEcJwk = {
    kty: 'EC',
    crv: 'P-256',
    x: 'MKBCTNIcKUSDii11ySs3526iDZ8AiTo7Tu6KPAqv7D4',
    y: '4Etl6SRW2YiLUrN5vfvVHuhp7x8PxltmWWlbbM4IFyM',
    use: 'sig',
    kid: 'ec-1',
  };
  const ecThumbprint = await computeJWKThumbprintSHA256(sampleEcJwk);
  // Compute reference directly over exact canonical JSON {"crv":"P-256","kty":"EC","x":"...","y":"..."}
  const expectedCanonical =
    '{"crv":"P-256","kty":"EC","x":"MKBCTNIcKUSDii11ySs3526iDZ8AiTo7Tu6KPAqv7D4","y":"4Etl6SRW2YiLUrN5vfvVHuhp7x8PxltmWWlbbM4IFyM"}';
  const expectedDigest = await globalThis.crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(expectedCanonical)
  );
  assert.equal(ecThumbprint, bytesToBase64URL(new Uint8Array(expectedDigest)));

  // 3. Reject private or symmetric key members in JWK
  for (const forbidden of ['d', 'p', 'q', 'dp', 'dq', 'qi', 'oth', 'k']) {
    await assert.rejects(
      () => computeJWKThumbprintSHA256({ ...sampleEcJwk, [forbidden]: 'secret' }),
      /private or symmetric/
    );
  }

  // 4. Non-extractable P-256 keypair generation + ES256 proof + cryptographic verification
  const kp = await generateDPoPKeyPair({ extractable: false });
  assert.equal(kp.privateKey.extractable, false, 'private key must default to non-extractable');
  assert.deepEqual(Object.keys(kp.publicJwk).sort(), ['crv', 'kty', 'x', 'y']);
  assert.equal(kp.jkt, await computeJWKThumbprintSHA256(kp.publicJwk));

  assert.equal(
    normalizeDPoPHTU('https://API.Example.com:443/v1/orders?limit=10#top'),
    'https://api.example.com/v1/orders'
  );

  const dpop = new DPoPClient({ keyPair: kp });
  const sampleToken = 'sample.at.jwt';
  const proof = await dpop.createProof({
    method: 'post',
    url: 'https://api.example.com:443/v1/orders?foo=bar#frag',
    accessToken: sampleToken,
    nonce: 'srv-nonce-1',
  });
  const parts = proof.split('.');
  assert.equal(parts.length, 3);
  const hdr = decodeJWSJsonPart(parts[0]);
  const claims = decodeJWSJsonPart(parts[1]);
  const sigBytes = base64URLToBytes(parts[2]);

  assert.equal(hdr.typ, 'dpop+jwt');
  assert.equal(hdr.alg, 'ES256');
  assert.deepEqual(hdr.jwk, kp.publicJwk);
  assert.equal(sigBytes.byteLength, 64, 'ES256 JWS signature must be 64-byte IEEE P1363');
  assert.equal(claims.htm, 'POST');
  assert.equal(claims.htu, 'https://api.example.com/v1/orders');
  assert.equal(claims.ath, await computeDPoPATH(sampleToken));
  assert.equal(claims.nonce, 'srv-nonce-1');

  const verified = await globalThis.crypto.subtle.verify(
    { name: 'ECDSA', hash: { name: 'SHA-256' } },
    kp.publicKey,
    sigBytes,
    new TextEncoder().encode(`${parts[0]}.${parts[1]}`)
  );
  assert.equal(verified, true, 'WebCrypto ECDSA P-256 signature must verify');

  // 5. Local HTTP server testing 401 DPoP-Nonce challenge + automatic single retry
  let requestsSeen = 0;
  const requiredNonce = 'fresh-nonce-98765';
  const server = http.createServer(async (req, res) => {
    requestsSeen++;
    const authHeader = req.headers['authorization'] || '';
    const dpopHeader = req.headers['dpop'] || '';
    assert.equal(authHeader, `DPoP ${sampleToken}`);
    assert.ok(typeof dpopHeader === 'string' && dpopHeader.split('.').length === 3);

    const [, payloadPart, sigPart] = dpopHeader.split('.');
    const pl = decodeJWSJsonPart(payloadPart);
    const okSig = await globalThis.crypto.subtle.verify(
      { name: 'ECDSA', hash: { name: 'SHA-256' } },
      kp.publicKey,
      base64URLToBytes(sigPart),
      new TextEncoder().encode(`${dpopHeader.split('.')[0]}.${payloadPart}`)
    );
    assert.equal(okSig, true);

    if (pl.nonce !== requiredNonce) {
      res.writeHead(401, {
        'Content-Type': 'application/json',
        'DPoP-Nonce': requiredNonce,
        'WWW-Authenticate': 'DPoP error="use_dpop_nonce", algs="ES256 RS256"',
      });
      res.end(JSON.stringify({ error: 'use_dpop_nonce' }));
      return;
    }

    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ ok: true, htu: pl.htu, ath: pl.ath }));
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  try {
    const addr = server.address();
    const baseUrl = `http://127.0.0.1:${addr.port}`;
    const httpClient = new DPoPClient({ keyPair: kp, accessToken: sampleToken });
    const res = await httpClient.fetch(`${baseUrl}/protected/items?page=1#top`);
    assert.equal(res.status, 200);
    assert.equal(requestsSeen, 2, 'DPoPClient.fetch must challenge-retry once on 401 + DPoP-Nonce');
    const body = await res.json();
    assert.equal(body.ok, true);
    assert.equal(body.htu, `${baseUrl}/protected/items`);
    assert.equal(httpClient.getNonce(baseUrl), requiredNonce);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}

async function runLiveGoInterop(baseUrl, clientId, redirectUri) {
  // 1. Discover endpoints from Go OAuth2Server /.well-known/openid-configuration
  const discRes = await fetch(`${baseUrl}/.well-known/openid-configuration`);
  assert.equal(discRes.status, 200, 'discovery endpoint must return 200');
  const disc = await discRes.json();
  assert.deepEqual(disc.dpop_signing_alg_values_supported, ['ES256', 'RS256']);
  assert.ok(disc.pushed_authorization_request_endpoint.endsWith('/oauth/par'));
  assert.ok(disc.device_authorization_endpoint.endsWith('/oauth/device_authorization'));

  // 2. Initialize WebCrypto DPoPClient + PKCE S256
  const dpopClient = new DPoPClient({ extractable: false });
  const jkt = await dpopClient.getThumbprint();

  const verifierBytes = new Uint8Array(32);
  globalThis.crypto.getRandomValues(verifierBytes);
  const codeVerifier = bytesToBase64URL(verifierBytes) + '_pkce_verifier_interop';
  const challengeDigest = await globalThis.crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(codeVerifier)
  );
  const codeChallenge = bytesToBase64URL(new Uint8Array(challengeDigest));

  // 3. Push Authorization Request (PAR) with DPoP proof (automatically retries on Go's DPoP-Nonce challenge!)
  const parParams = new URLSearchParams({
    client_id: clientId,
    redirect_uri: redirectUri,
    response_type: 'code',
    scope: 'openid profile orders:read offline_access',
    state: 'webcrypto-par-state-1',
    code_challenge: codeChallenge,
    code_challenge_method: 'S256',
    dpop_jkt: jkt,
  });
  const parRes = await dpopClient.fetch(`${baseUrl}/oauth/par`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: parParams.toString(),
    accessToken: '',
  });
  assert.equal(parRes.status, 201, `PAR expected 201 Created, got ${parRes.status}`);
  const parJson = await parRes.json();
  assert.ok(parJson.request_uri.startsWith('urn:ietf:params:oauth:request_uri:'));

  // 4. Redeem single-use PAR request_uri at /oauth/authorize
  const authzUrl = new URL(`${baseUrl}/oauth/authorize`);
  authzUrl.searchParams.set('client_id', clientId);
  authzUrl.searchParams.set('request_uri', parJson.request_uri);
  const authzRes = await fetch(authzUrl, { redirect: 'manual' });
  assert.equal(authzRes.status, 302, `Authorize expected 302 redirect, got ${authzRes.status}`);
  const loc = new URL(authzRes.headers.get('location'));
  const code = loc.searchParams.get('code');
  assert.ok(code && code.startsWith('rgo_ac_'));
  assert.equal(loc.searchParams.get('state'), 'webcrypto-par-state-1');

  // 5. Exchange code + PKCE verifier + DPoP proof at /oauth/token
  const tokParams = new URLSearchParams({
    grant_type: 'authorization_code',
    client_id: clientId,
    code,
    redirect_uri: redirectUri,
    code_verifier: codeVerifier,
  });
  const tokRes = await dpopClient.fetch(`${baseUrl}/oauth/token`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: tokParams.toString(),
    accessToken: '',
  });
  assert.equal(tokRes.status, 200, `Token exchange expected 200, got ${tokRes.status}`);
  const tokJson = await tokRes.json();
  assert.equal(tokJson.token_type, 'DPoP');
  assert.ok(tokJson.access_token);
  assert.ok(tokJson.refresh_token);
  assert.ok(tokJson.id_token);

  const atClaims = decodeJWSJsonPart(tokJson.access_token.split('.')[1]);
  assert.equal(atClaims.cnf?.jkt, jkt, 'Go access_token cnf.jkt must match WebCrypto JWK thumbprint bit-for-bit');

  // 6. Verify Bearer downgrade is strictly rejected on cnf.jkt token
  const downgradeRes = await fetch(`${baseUrl}/api/orders`, {
    headers: { Authorization: `Bearer ${tokJson.access_token}` },
  });
  assert.equal(downgradeRes.status, 401, 'Bearer scheme downgrade on DPoP-bound token must be rejected 401');

  // 7. Call Go DPoPResourceMiddleware-protected endpoint using DPoPClient.fetch()
  dpopClient.setAccessToken(tokJson.access_token);
  const apiRes = await dpopClient.fetch(`${baseUrl}/api/orders?status=open#recent`);
  assert.equal(apiRes.status, 200, `Protected resource expected 200, got ${apiRes.status}`);
  const apiBody = await apiRes.json();
  assert.equal(apiBody.jkt, jkt);
  assert.equal(apiBody.method, 'dpop');

  // 8. Refresh DPoP-bound token (must preserve sender-constraint jkt binding)
  const refreshParams = new URLSearchParams({
    grant_type: 'refresh_token',
    client_id: clientId,
    refresh_token: tokJson.refresh_token,
  });
  const refreshRes = await dpopClient.fetch(`${baseUrl}/oauth/token`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: refreshParams.toString(),
    accessToken: '',
  });
  assert.equal(refreshRes.status, 200, `Refresh token exchange expected 200, got ${refreshRes.status}`);
  const refreshJson = await refreshRes.json();
  assert.equal(refreshJson.token_type, 'DPoP');
  dpopClient.setAccessToken(refreshJson.access_token);

  const apiRes2 = await dpopClient.fetch(`${baseUrl}/api/orders`);
  assert.equal(apiRes2.status, 200);
}

const args = process.argv.slice(2);
const goServerUrl = parseArgValue(args, '--go-server');

if (goServerUrl) {
  const clientId = parseArgValue(args, '--client-id') || 'spa-fapi2';
  const redirectUri = parseArgValue(args, '--redirect-uri') || 'http://127.0.0.1:5173/callback';
  await runLiveGoInterop(goServerUrl.replace(/\/+$/, ''), clientId, redirectUri);
  process.stdout.write('Verified live WebCrypto DPoPClient <-> Go OAuth2Server (PAR + PKCE + DPoP-Nonce + Resource Middleware + Refresh): OK\n');
} else {
  await runSelfTest();
  process.stdout.write('Verified @rawgo/frontend/auth WebCrypto DPoPClient, RFC 7638 thumbprints, ES256 proofs, and DPoP-Nonce retry: OK\n');
}
