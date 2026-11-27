#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';

import {
  RAWGO_FRONTEND_VERSION,
  FRONTEND_VERSION,
  Auth,
  Security,
  Admin,
  Storage,
  hashToCurveP256SSWU,
  voprfBlind,
  verifyVOPRFDLEQProof,
  voprfFinalize,
  PrivacyPassWallet,
  DBSCClient,
  computeContentDigestHeader,
  verifyContentDigestHeader,
  buildCanonicalHTTPMessageSignatureBase,
  derivePQCompositeHTTPSigner,
  generatePQCompositeHTTPSigner,
  signHTTPMessage,
  verifyHTTPMessage,
  signPQCompositeHTTPMessage,
  verifyPQCompositeHTTPMessage,
  HTTPSignatureReplayWindowCache,
  CSPNonceGuard,
  installRawGoTrustedTypesPolicy,
} from '../index.js';

import * as ppAliasMod from '#auth/privacy-pass-dbsc';
import * as secAliasMod from '#security/http-sig-content-digest';

const textEncoder = new TextEncoder();

function hexToBytes(hex) {
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < out.length; i++) {
    out[i] = Number.parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

function bytesToHex(u8) {
  return Array.from(u8, (b) => b.toString(16).padStart(2, '0')).join('');
}

function base64URLToBytes(s) {
  const b64 = s.replace(/-/g, '+').replace(/_/g, '/');
  const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
  return new Uint8Array(Buffer.from(b64 + pad, 'base64'));
}

async function sha256Hex(str) {
  const digest = await globalThis.crypto.subtle.digest('SHA-256', textEncoder.encode(str));
  return bytesToHex(new Uint8Array(digest));
}

// ============================================================================
// 1. RFC 9380 J.1.1, RFC 9497 VOPRF & Go v0.15.0 Privacy Pass Parity
// ============================================================================
async function testVOPRFAndPrivacyPassWallet() {
  assert.equal(RAWGO_FRONTEND_VERSION, '1.15.0');
  assert.equal(FRONTEND_VERSION, '1.15.0');
  assert.equal(Auth.PrivacyPassWallet, PrivacyPassWallet);
  assert.equal(Auth.DBSCClient, DBSCClient);
  assert.equal(ppAliasMod.PrivacyPassWallet, PrivacyPassWallet);
  assert.equal(secAliasMod.computeContentDigestHeader, computeContentDigestHeader);
  assert.equal(Security.installRawGoTrustedTypesPolicy, installRawGoTrustedTypesPolicy);
  assert.ok(Admin && Storage, 'Preserved Admin & Storage root namespaces');

  // Official RFC 9380 Appendix J.1.1 Test Vectors (P256_XMD:SHA-256_SSWU_RO_)
  const rfc9380DST = 'QUUX-V01-CS02-with-P256_XMD:SHA-256_SSWU_RO_';
  assert.equal(
    bytesToHex(await hashToCurveP256SSWU('', rfc9380DST)),
    '032c15230b26dbc6fc9a37051158c95b79656e17a1a920b11394ca91c44247d3e4',
  );
  assert.equal(
    bytesToHex(await hashToCurveP256SSWU('abc', rfc9380DST)),
    '020bb8b87485551aa43ed54f009230450b492fead5f1cc91658775dac4a3388a0f',
  );

  // Exact Go v0.15.0 Golden Vector (`TestCrossLanguageGoldenVectorsV0150`)
  const goIssuerPub = hexToBytes('02515c3d6eb9e396b904d3feca7f54fdcd0cc1e997bf375dca515ad0a6c3b4035f');
  const goChallengeBytes = base64URLToBytes('AAEAEGlzc3Vlci5yYXdnby5kZXYAAA1hcGkucmF3Z28uZGV2');
  const goEvalElem = hexToBytes('02ee03fa4949464a1ec93e83c69ba41060f7841bf54117eace544fcb66ef24aa4c');
  const goProof = hexToBytes(
    '159d4f5dfb6172a55f4aabfc60569fd2076c4efd1441ecc4f2b30a2274b165c4f957286e52f402511ba5a7133bbff7ec925c0b466ac172a1bec7d9da29d51b97',
  );
  const expectedTokenB64U =
    'AAGRkpOUlZaXmJmam5ydnp-goaKjpKWmp6ipqqusra6vsJYg2LJUATVZjs5z4q4Irc2sB69ox3tSuCTXfQIxH08d0oTwYm_Qg2zksXMXk_ppBZ4CZoYAUZNlszxVvZRRJzXSMbPda9GUG1xtR7gjSFAGfSFjw87MKGbgrJbLf7AULA';

  const blindScalar = new Uint8Array(32);
  const tokNonce = new Uint8Array(32);
  for (let i = 0; i < 32; i++) {
    blindScalar[i] = 0x31 + i;
    tokNonce[i] = 0x91 + i;
  }

  const wallet = new PrivacyPassWallet({ issueEndpoint: 'https://issuer.rawgo.dev/token-request' });
  const { state, tokenRequest } = await wallet.prepareTokenRequest(goChallengeBytes, goIssuerPub, {
    nonce: tokNonce,
    blindScalar,
  });
  assert.equal(
    bytesToHex(tokenRequest.subarray(3, 36)),
    '03762dd36b224cd6d241c650c42b382c96cf43679243d951595a35ddf611b82318',
    'Blinded element M must match Go v0.15.0 bit-for-bit',
  );

  // Corrupting DLEQ proof must fail closed before unblinding
  const badProof = goProof.slice();
  badProof[10] ^= 0x01;
  await assert.rejects(() =>
    verifyVOPRFDLEQProof({
      issuerPublicKey: goIssuerPub,
      blindedElement: tokenRequest.subarray(3, 36),
      evaluatedElement: goEvalElem,
      proof: badProof,
    }),
  );

  const tokenResp = new Uint8Array(97);
  tokenResp.set(goEvalElem, 0);
  tokenResp.set(goProof, 33);
  const finalized = await wallet.finalizeTokenResponse(state, tokenResp);
  assert.equal(finalized.encoded, expectedTokenB64U, '130-byte Privacy Pass token must match Go v0.15.0 bit-for-bit');
  assert.deepEqual(state.blind.blindScalar, new Uint8Array(32), 'Blinding scalar must be zeroized after finalize');

  // Auto-redemption via fetchWithPrivacyPass (401 WWW-Authenticate -> mint -> Authorization: PrivateToken token=...)
  let calls = 0;
  const wwwAuthHdr =
    'PrivateToken challenge="AAEAEGlzc3Vlci5yYXdnby5kZXYAAA1hcGkucmF3Z28uZGV2", token-key="AlFcPW6545a5BNP-yn9U_c0MwelXvzddylFa0KbDtANf"';
  const mockFetch = async (url, init = {}) => {
    calls++;
    if (String(url) === 'https://issuer.rawgo.dev/token-request') {
      // Return deterministic Go tokenResp by pre-stocking on next line or testing mint flow
      return new Response(tokenResp, { status: 200, headers: { 'Content-Type': 'application/private-token-response' } });
    }
    const authHdr = init.headers?.Authorization || '';
    if (!authHdr.startsWith('PrivateToken token=')) {
      return new Response('rate limit challenge', {
        status: 401,
        headers: { 'WWW-Authenticate': wwwAuthHdr },
      });
    }
    return new Response(JSON.stringify({ ok: true, authHdr }), { status: 200 });
  };

  // Stockpile finalized unlinkable token and verify single-use auto-redemption
  wallet.storeToken('api.rawgo.dev', finalized);
  assert.equal(wallet.remainingTokens('api.rawgo.dev'), 1);

  const redeemedResp = await wallet.fetchWithPrivacyPass('https://api.rawgo.dev/v1/search', {
    scopeKey: 'not-prestocked', // triggers 401 -> parses origin_info "api.rawgo.dev" -> consumes stockpiled token!
    fetchImpl: mockFetch,
  });
  assert.equal(redeemedResp.status, 200);
  const redeemedBody = await redeemedResp.json();
  assert.equal(redeemedBody.authHdr, `PrivateToken token=${expectedTokenB64U}`);
  assert.equal(wallet.remainingTokens('api.rawgo.dev'), 0, 'Consumed token must be popped from wallet');
  assert.equal(calls, 2);
}

// ============================================================================
// 2. W3C DBSCClient Non-Extractable WebCrypto ES256 & EdDSA Session Rotation
// ============================================================================
async function testW3CDBSCClient() {
  for (const alg of ['ES256', 'EdDSA']) {
    const client = await DBSCClient.generate({ alg });
    assert.equal(client.isPrivateKeyExtractable, false, `${alg} DBSC private key must be non-extractable`);
    assert.ok(client.jkt.length === 43);

    let rotatedCount = 0;
    const mockServerFetch = async (url, init = {}) => {
      const u = String(url);
      if (u.endsWith('/login')) {
        return new Response('logged in', {
          status: 200,
          headers: {
            'Sec-Session-Registration': `(ES256 EdDSA);path="/auth/dbsc/register";challenge="reg_chal_${alg}";authorization="bind_01"`,
          },
        });
      }
      if (u.endsWith('/auth/dbsc/register')) {
        const proof = init.headers?.['Sec-Session-Response'];
        assert.ok(proof && proof.split('.').length === 3, 'Registration must attach 3-part dbsc+jwt');
        const hdr = JSON.parse(Buffer.from(proof.split('.')[0], 'base64url').toString('utf8'));
        const claims = JSON.parse(Buffer.from(proof.split('.')[1], 'base64url').toString('utf8'));
        assert.equal(hdr.typ, 'dbsc+jwt');
        assert.equal(hdr.alg, alg);
        assert.deepEqual(hdr.jwk, client.publicJWK);
        assert.equal(claims.jti, `reg_chal_${alg}`);
        assert.equal(claims.authorization, 'bind_01');
        return new Response(
          JSON.stringify({
            session_identifier: `sid_${alg}`,
            refresh_url: '/auth/dbsc/refresh',
            scope: { origin: 'https://console.rawgo.dev', include_site: false },
            credentials: [{ type: 'cookie', name: '__Host-rawgo_dbsc' }],
          }),
          {
            status: 200,
            headers: { 'set-cookie': '__Host-rawgo_dbsc=epoch1; Secure; HttpOnly' },
          },
        );
      }
      if (u.endsWith('/auth/dbsc/refresh')) {
        const proof = init.headers?.['Sec-Session-Response'];
        assert.equal(init.headers?.['Sec-Session-Id'], `sid_${alg}`);
        assert.ok(proof && proof.split('.').length === 3);
        const claims = JSON.parse(Buffer.from(proof.split('.')[1], 'base64url').toString('utf8'));
        assert.equal(claims.jti, `rot_chal_${alg}`);
        assert.equal(claims.sub, `sid_${alg}`);
        rotatedCount++;
        return new Response('', {
          status: 200,
          headers: { 'set-cookie': '__Host-rawgo_dbsc=epoch2; Secure; HttpOnly' },
        });
      }
      // Protected API endpoint: challenge on epoch1, succeed on epoch2!
      if (init.headers?.Cookie === '__Host-rawgo_dbsc=epoch1') {
        return new Response('expired cookie', {
          status: 401,
          headers: { 'Sec-Session-Challenge': `"rot_chal_${alg}";id="sid_${alg}"` },
        });
      }
      return new Response(JSON.stringify({ ok: true, cookie: init.headers?.Cookie }), { status: 200 });
    };

    const loginResp = await client.fetchWithDBSC('https://console.rawgo.dev/login', {
      method: 'POST',
      fetchImpl: mockServerFetch,
    });
    assert.equal(loginResp.status, 200);
    assert.ok(client.getSession(`sid_${alg}`));

    const apiResp = await client.fetchWithDBSC('https://console.rawgo.dev/api/vault', {
      headers: { Cookie: '__Host-rawgo_dbsc=epoch1' },
      fetchImpl: mockServerFetch,
    });
    assert.equal(apiResp.status, 200);
    assert.equal(rotatedCount, 1);
    const data = await apiResp.json();
    assert.equal(data.cookie, '__Host-rawgo_dbsc=epoch2');
  }
}

// ============================================================================
// 3. Post-Quantum Composite RFC 9421 (`mldsa65-ed25519`) + RFC 9530 + Go Parity
// ============================================================================
async function testPQCompositeHTTPSignaturesAndGoParity() {
  const seed64 = new Uint8Array(64);
  for (let i = 0; i < 64; i++) seed64[i] = i + 1;

  const signer = await derivePQCompositeHTTPSigner(seed64);
  assert.equal(signer.jkt, 'arusTRrXMSFKIWZmQC3rapzgkdXl1lc-JP7FWbRVJF4');

  const body = '{"action":"transfer","amount":4200}';
  const url = 'https://api.rawgo.dev/v1/ledger?dry_run=false';
  const signed = await signPQCompositeHTTPMessage(
    { method: 'POST', url, body },
    signer,
    {
      label: 'sig1',
      nonce: 'golden-nonce-v0150',
      created: 1763259000,
      ttlSeconds: 300,
    },
  );

  // Exact byte-for-byte parity with Go 1.27 `SignPQCompositeHTTPMessage` (`TestCrossLanguageGoldenVectorsV0150`)!
  assert.equal(signed.contentDigest, 'sha-256=:jbixFHJPCV5t44pREMOyTCqaa3HSxo1d5Zff7klddkE=:');
  assert.equal(
    signed.signatureInput,
    'sig1=("@method" "@target-uri" "@authority" "content-digest");created=1763259000;expires=1763259300;keyid="arusTRrXMSFKIWZmQC3rapzgkdXl1lc-JP7FWbRVJF4";alg="mldsa65-ed25519";nonce="golden-nonce-v0150"',
  );
  assert.equal(
    await sha256Hex(signed.signature),
    '80a51ac089d807b258acc1ef1cf091076c7bd3e6060da9559065c2831cc72807',
    '3373-byte composite ML-DSA-65 + Ed25519 RFC 9421 Signature must match Go v0.15.0 bit-for-bit',
  );

  const replayCache = new HTTPSignatureReplayWindowCache();
  const verified = await verifyPQCompositeHTTPMessage(
    { method: 'POST', url, headers: signed.headers, body },
    signer.publicJWK,
    { nowSeconds: 1763259010, replayCache },
  );
  assert.equal(verified.valid, true);
  assert.equal(verified.contentDigestVerified, true);
  assert.equal(verified.alg, 'mldsa65-ed25519');

  // Nonce replay within window must be rejected!
  await assert.rejects(
    () =>
      verifyPQCompositeHTTPMessage(
        { method: 'POST', url, headers: signed.headers, body },
        signer.publicJWK,
        { nowSeconds: 1763259020, replayCache },
      ),
    /Replayed RFC 9421/,
  );

  // Corrupting 1 bit inside ML-DSA-65 half OR 1 bit inside Ed25519 half must fail closed!
  const freshSigned = await signPQCompositeHTTPMessage(
    { method: 'POST', url, body },
    await generatePQCompositeHTTPSigner(),
    { created: 1763259000, nonce: 'dual-check-01' },
  );
  const rawB64 = freshSigned.signature.slice('sig1=:'.length, -1);
  const rawSig = new Uint8Array(Buffer.from(rawB64, 'base64'));
  assert.equal(rawSig.length, 3373);

  const flipSigByte = (idx) => {
    const copy = rawSig.slice();
    copy[idx] ^= 0x04;
    return `sig1=:${Buffer.from(copy).toString('base64')}:`;
  };
  const freshSigner = await generatePQCompositeHTTPSigner();
  const signed2 = await signPQCompositeHTTPMessage(
    { method: 'POST', url, body },
    freshSigner,
    { created: 1763259000, nonce: 'dual-check-02' },
  );
  const rawSig2 = new Uint8Array(Buffer.from(signed2.signature.slice('sig1=:'.length, -1), 'base64'));
  const makeMutatedSig = (idx) => {
    const cp = rawSig2.slice();
    cp[idx] ^= 0x02;
    return `sig1=:${Buffer.from(cp).toString('base64')}:`;
  };

  await assert.rejects(() =>
    verifyPQCompositeHTTPMessage(
      { method: 'POST', url, headers: { ...signed2.headers, Signature: makeMutatedSig(900) }, body },
      freshSigner.publicJWK,
      { nowSeconds: 1763259010 },
    ),
  );
  await assert.rejects(() =>
    verifyPQCompositeHTTPMessage(
      { method: 'POST', url, headers: { ...signed2.headers, Signature: makeMutatedSig(3320) }, body },
      freshSigner.publicJWK,
      { nowSeconds: 1763259010 },
    ),
  );
  assert.ok(flipSigByte(0));

  // Classical WebCrypto Ed25519 RFC 9421 signing & verification also supported
  const edKP = await globalThis.crypto.subtle.generateKey({ name: 'Ed25519' }, false, ['sign', 'verify']);
  const edSigned = await signHTTPMessage(
    { method: 'GET', url: 'https://api.rawgo.dev/v1/health' },
    { alg: 'ed25519', privateKey: edKP.privateKey, keyid: 'ed-k1', created: 1763259000 },
  );
  const edVerified = await verifyHTTPMessage(
    { method: 'GET', url: 'https://api.rawgo.dev/v1/health', headers: edSigned.headers },
    { publicKey: edKP.publicKey, nowSeconds: 1763259005 },
  );
  assert.equal(edVerified.valid, true);
  assert.equal(edVerified.alg, 'ed25519');
  await verifyContentDigestHeader(await computeContentDigestHeader('hello'), 'hello');
  assert.ok(buildCanonicalHTTPMessageSignatureBase({ method: 'GET', url: 'https://api.rawgo.dev/' }, { components: ['@method'] }));
}

// ============================================================================
// 4. W3C Trusted Types Policy & CSP Nonce Guard
// ============================================================================
async function testTrustedTypesAndCSPNonceGuard() {
  const mockTarget = {
    document: {
      querySelector(sel) {
        if (sel.includes('csp-nonce')) {
          return { getAttribute: () => 'rGo9530TrustedNonce_2026_AbCdEf' };
        }
        return null;
      },
    },
  };

  const installed = installRawGoTrustedTypesPolicy({
    target: mockTarget,
    baseOrigin: 'https://console.rawgo.dev',
    allowedPathPrefixes: ['/assets/', '/modules/'],
  });

  assert.equal(installed.policyName, 'rawgo#security');
  assert.ok(installed.nonceGuard instanceof CSPNonceGuard);
  assert.equal(installed.nonceGuard.nonce, 'rGo9530TrustedNonce_2026_AbCdEf');

  // Strips <script>...</script> blocks, inline event handlers, and javascript: URIs
  const sanitized = String(
    installed.policy.createHTML(
      '<div onclick="alert(1)"><p>Safe</p><script>steal()</script><a href="javascript:bad()">x</a></div>',
    ),
  );
  assert.equal(sanitized, '<div><p>Safe</p><a>x</a></div>');

  // TrustedScriptURL permits same-origin /assets/* and blocks cross-origin or javascript:
  assert.equal(
    String(installed.policy.createScriptURL('/assets/app.mjs')),
    'https://console.rawgo.dev/assets/app.mjs',
  );
  assert.throws(() => installed.policy.createScriptURL('https://evil.example/payload.js'), TypeError);
  assert.throws(() => installed.policy.createScriptURL('javascript:alert(1)'), TypeError);
  assert.throws(() => installed.policy.createScriptURL('/untrusted/plugin.js'), TypeError);

  // TrustedScript blocks arbitrary dynamic string-to-script execution
  assert.throws(() => installed.policy.createScript('alert(1)'), TypeError);

  // CSPNonceGuard stamps & verifies DOM script elements in constant time
  const fakeScriptEl = {
    attrs: new Map(),
    setAttribute(k, v) { this.attrs.set(k, v); },
    getAttribute(k) { return this.attrs.get(k); },
  };
  installed.nonceGuard.applyToElement(fakeScriptEl);
  assert.equal(installed.nonceGuard.verifyElement(fakeScriptEl), true);
  assert.equal(installed.nonceGuard.verifyElement({ nonce: 'forged_nonce_value_123456' }), false);
  assert.match(installed.nonceGuard.buildCSPHeaderDirective(), /require-trusted-types-for 'script'/);
}

export async function runPrivacyPassDBSCAndHTTPSigTests() {
  await testVOPRFAndPrivacyPassWallet();
  await testW3CDBSCClient();
  await testPQCompositeHTTPSignaturesAndGoParity();
  await testTrustedTypesAndCSPNonceGuard();
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await runPrivacyPassDBSCAndHTTPSigTests();
  process.stdout.write(
    'Verified @rawgo/frontend v1.14.0 RFC 9497 VOPRF + PrivacyPassWallet, W3C DBSCClient, PQ RFC 9421 mldsa65-ed25519 + RFC 9530 & Trusted Types: OK\n',
  );
}
