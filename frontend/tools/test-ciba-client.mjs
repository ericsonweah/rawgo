#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  CIBA_GRANT_TYPE,
  CIBADeliveryMode,
  CIBAError,
  CIBAClient,
  DPoPClient,
  generateCIBANotificationToken,
} from '../auth/index.js';

// 1. High-entropy notification token via WebCrypto
const notifTok1 = generateCIBANotificationToken(32);
const notifTok2 = generateCIBANotificationToken(32);
assert.notEqual(notifTok1, notifTok2);
assert.ok(notifTok1.length >= 42, '256-bit base64url token must be >= 42 chars');
assert.ok(!/[+/=\s]/.test(notifTok1), 'base64url must not contain +, /, =, or whitespace');

// 2. Hint validation: must require exactly one hint
{
  const c = new CIBAClient({
    backchannelEndpoint: 'https://auth.rawgo.test/oauth/bc-authorize',
    tokenEndpoint: 'https://auth.rawgo.test/oauth/token',
    clientId: 'pos-terminal-1',
    fetchImpl: async () => {
      throw new Error('must not call fetch when hints are invalid');
    },
  });
  await assert.rejects(() => c.initiate({ scope: 'openid' }), (err) => {
    assert.ok(err instanceof CIBAError);
    assert.equal(err.code, 'invalid_request');
    return true;
  });
  await assert.rejects(
    () => c.initiate({ scope: 'openid', loginHint: 'a@b.co', idTokenHint: 'eyJ...' }),
    (err) => err instanceof CIBAError && err.code === 'invalid_request',
  );
}

// 3. Full Poll lifecycle: initiate -> authorization_pending -> slow_down (+5s) -> DPoP-bound token issuance
{
  const sleepIntervalsMs = [];
  let tokenCallCount = 0;
  let capturedDPoPHeader = '';
  const dpop = new DPoPClient();

  const mockFetch = async (url, init) => {
    if (url.endsWith('/oauth/bc-authorize')) {
      assert.equal(init.method, 'POST');
      assert.match(init.headers.Authorization, /^Basic /);
      const params = new URLSearchParams(init.body);
      assert.equal(params.get('login_hint'), 'cfo@rawgo.bank');
      assert.equal(params.get('binding_message'), 'WIRE $250,000');
      return new Response(
        JSON.stringify({ auth_req_id: 'req_abc_123', expires_in: 120, interval: 2 }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.endsWith('/oauth/token')) {
      tokenCallCount += 1;
      capturedDPoPHeader = init.headers.DPoP || '';
      const params = new URLSearchParams(init.body);
      assert.equal(params.get('grant_type'), CIBA_GRANT_TYPE);
      assert.equal(params.get('auth_req_id'), 'req_abc_123');

      if (tokenCallCount === 1) {
        return new Response(JSON.stringify({ error: 'authorization_pending' }), { status: 400 });
      }
      if (tokenCallCount === 2) {
        return new Response(JSON.stringify({ error: 'slow_down' }), { status: 400 });
      }
      return new Response(
        JSON.stringify({
          access_token: 'at_ciba_dpop_bound',
          id_token: 'id_ciba_jwt',
          token_type: 'DPoP',
          expires_in: 900,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    throw new Error(`unexpected URL: ${url}`);
  };

  const client = new CIBAClient({
    backchannelEndpoint: 'https://auth.rawgo.test/oauth/bc-authorize',
    tokenEndpoint: 'https://auth.rawgo.test/oauth/token',
    clientId: 'treasury-desk',
    clientSecret: 's3cr3t-key',
    dpopClient: dpop,
    fetchImpl: mockFetch,
    sleepImpl: async (ms) => {
      sleepIntervalsMs.push(ms);
    },
  });

  const initRes = await client.initiate({
    scope: 'openid payments:instant',
    loginHint: 'cfo@rawgo.bank',
    bindingMessage: 'WIRE $250,000',
  });
  assert.equal(initRes.authReqId, 'req_abc_123');
  assert.equal(initRes.interval, 2);
  assert.equal(CIBADeliveryMode.POLL, 'poll');

  const pendingLog = [];
  const tokens = await client.pollForTokens({
    authReqId: initRes.authReqId,
    intervalSeconds: initRes.interval,
    expiresInSeconds: initRes.expiresIn,
    onPending: (ev) => pendingLog.push(ev),
  });

  assert.equal(tokens.access_token, 'at_ciba_dpop_bound');
  assert.equal(tokens.token_type, 'DPoP');
  assert.ok(capturedDPoPHeader.split('.').length === 3, 'DPoP JWT proof must be attached');
  // Attempt 1 slept 2000ms -> authorization_pending (still 2000ms) -> Attempt 2 slept 2000ms -> slow_down (+5s => 7000ms) -> Attempt 3 slept 7000ms -> approved!
  assert.deepEqual(sleepIntervalsMs, [2000, 2000, 7000]);
  assert.equal(pendingLog.length, 2);
  assert.equal(pendingLog[1].code, 'slow_down');
  assert.equal(pendingLog[1].intervalSeconds, 7);
}

// 4. Terminal access_denied immediately halts polling
{
  const client = new CIBAClient({
    backchannelEndpoint: 'https://auth.rawgo.test/oauth/bc-authorize',
    tokenEndpoint: 'https://auth.rawgo.test/oauth/token',
    clientId: 'pos-1',
    fetchImpl: async () =>
      new Response(
        JSON.stringify({ error: 'access_denied', error_description: 'user rejected push prompt' }),
        { status: 400 },
      ),
    sleepImpl: async () => {},
  });
  await assert.rejects(
    () => client.pollForTokens({ authReqId: 'req_denied', intervalSeconds: 1, expiresInSeconds: 60 }),
    (err) => err instanceof CIBAError && err.code === 'access_denied',
  );
}

process.stdout.write('CIBA WebCrypto & Poll/SlowDown/DPoP Conformance Suite: PASS\n');
