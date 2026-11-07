#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  bytesToBase64URL,
  base64URLToBytes,
  parseCreationOptions,
  parseRequestOptions,
  detectPasskeyCapabilities,
  PasskeyClient,
} from '../auth/index.js';

// 1. Base64URL <-> Uint8Array fallback roundtrip
const sample = new Uint8Array([0, 1, 2, 250, 251, 252, 253, 254, 255]);
const encoded = bytesToBase64URL(sample);
assert.ok(!encoded.includes('=') && !encoded.includes('+') && !encoded.includes('/'));
assert.deepEqual(Array.from(base64URLToBytes(encoded)), Array.from(sample));

// 2. Options conversion fallback when PublicKeyCredential.parse*FromJSON is absent
const created = parseCreationOptions({
  challenge: encoded,
  user: { id: bytesToBase64URL(new TextEncoder().encode('user-1')), name: 'ada', displayName: 'Ada' },
  excludeCredentials: [{ type: 'public-key', id: encoded }],
});
assert.ok(created.challenge instanceof Uint8Array);
assert.ok(created.user.id instanceof Uint8Array);
assert.ok(created.excludeCredentials[0].id instanceof Uint8Array);

const reqOpts = parseRequestOptions({
  challenge: encoded,
  rpId: 'localhost',
  allowCredentials: [{ type: 'public-key', id: encoded }],
});
assert.ok(reqOpts.challenge instanceof Uint8Array);
assert.ok(reqOpts.allowCredentials[0].id instanceof Uint8Array);

// 3. Capability detection + Signal API + Conditional mediation re-arming + HTTP 404 signalUnknownCredential
const signals = { unknown: [], accepted: [] };
const mockPKC = {
  async getClientCapabilities() {
    return { conditionalGet: true, passkeyPlatformAuthenticator: true, hybridTransport: true };
  },
  async signalUnknownCredential(args) {
    signals.unknown.push(args);
  },
  async signalAllAcceptedCredentials(args) {
    signals.accepted.push(args);
  },
};

const caps = await detectPasskeyCapabilities(mockPKC);
assert.equal(caps.conditionalGet, true);
assert.equal(caps.passkeyPlatformAuthenticator, true);
assert.equal(caps.signalUnknownCredential, true);

let conditionalAborted = false;
let conditionalStarts = 0;
let nextGetBehavior = 'cancel';

const mockCredentials = {
  async get(opts) {
    if (opts.mediation === 'conditional') {
      conditionalStarts++;
      return new Promise((_, reject) => {
        opts.signal.addEventListener('abort', () => {
          conditionalAborted = true;
          const err = new Error('aborted');
          err.name = 'AbortError';
          reject(err);
        });
      });
    }
    if (nextGetBehavior === 'cancel') {
      const err = new Error('User cancelled');
      err.name = 'NotAllowedError';
      throw err;
    }
    return {
      id: 'deleted-cred-b64url',
      rawId: base64URLToBytes('deleted-cred-b64url'),
      type: 'public-key',
      response: {
        clientDataJSON: new TextEncoder().encode('{"type":"webauthn.get"}'),
        authenticatorData: new Uint8Array(37),
        signature: new Uint8Array([1, 2, 3]),
      },
    };
  },
};

const mockFetch = async (url) => {
  if (url.endsWith('/passkeys/login/options')) {
    return {
      ok: true,
      status: 200,
      async json() {
        return { challenge: encoded, rpId: 'localhost', userVerification: 'preferred' };
      },
    };
  }
  if (url.endsWith('/passkeys/login/verify')) {
    return {
      ok: false,
      status: 404,
      async json() {
        return {
          error: 'auth: unknown or deleted passkey credential',
          unknown_credential_id: 'deleted-cred-b64url',
          rp_id: 'localhost',
        };
      },
    };
  }
  if (url.endsWith('/passkeys')) {
    return {
      ok: true,
      status: 200,
      async json() {
        return {
          passkeys: [],
          accepted_credential_ids: ['cred-a', 'cred-b'],
          rp_id: 'localhost',
          user_id: 'dXNlci0x',
        };
      },
    };
  }
  throw new Error(`unexpected URL ${url}`);
};

const client = new PasskeyClient({
  basePath: '/auth',
  fetch: mockFetch,
  credentials: mockCredentials,
  PublicKeyCredential: mockPKC,
});

const armed = await client.startConditionalLogin({ tenantId: 'default' });
assert.equal(armed, true);
assert.equal(conditionalStarts, 1);

// Explicit button sign-in aborts conditional get, and on NotAllowedError re-arms conditional login!
await assert.rejects(() => client.signInWithPasskey(), (err) => err.cancelled === true);
assert.equal(conditionalAborted, true);
await new Promise((r) => setTimeout(r, 20));
assert.equal(conditionalStarts, 2, 'conditional login must re-arm after explicit modal dismissal');

// HTTP 404 on assertion verify triggers signalUnknownCredential with Base64URL ID
nextGetBehavior = 'unknown404';
await assert.rejects(() => client.signInWithPasskey(), (err) => err.code === 'PASSKEY_UNKNOWN_CREDENTIAL');
assert.deepEqual(signals.unknown, [{ rpId: 'localhost', credentialId: 'deleted-cred-b64url' }]);

// Management sync triggers signalAllAcceptedCredentials with Base64URL string IDs
await client.listAndSyncPasskeys();
assert.deepEqual(signals.accepted, [
  { rpId: 'localhost', userId: 'dXNlci0x', allAcceptedCredentialIds: ['cred-a', 'cred-b'] },
]);

client.abortConditionalLogin();
process.stdout.write('Verified @rawgo/frontend/auth PasskeyClient ceremonies, conditional abort/re-arm, and Signal API: OK\n');
