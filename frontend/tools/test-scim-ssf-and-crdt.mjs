#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';

import {
  RAWGO_FRONTEND_VERSION,
  Auth,
  CRDT,
} from '../index.js';

import {
  SCIM_MEDIA_TYPE,
  SCIM_SCHEMA_USER,
  SCIM_SCHEMA_PATCH_OP,
  SCIM_SCHEMA_BULK_REQUEST,
  SCIM_SCHEMA_BULK_RESPONSE,
  CAEP_EVENT_SESSION_REVOKED,
  RISC_EVENT_ACCOUNT_DISABLED,
  RISC_EVENT_ACCOUNT_PURGED,
  SCIMPreconditionError,
  SCIMFilterBuilder,
  SCIMPatchBuilder,
  SCIMDirectoryClient,
  signSecurityEventToken,
  verifySecurityEventToken,
  SSFReceiverClient,
} from '../auth/scim_ssf.js';

import {
  CAEPClientSessionGuard,
} from '../auth/openid4vci_tokenexchange_caep.js';

import {
  PeritextDoc,
  MoveTree,
  MOVETREE_ROOT_ID,
  MOVETREE_TRASH_ID,
} from '#crdt';

function generatePermutations(items) {
  if (items.length <= 1) return [items.slice()];
  const out = [];
  for (let i = 0; i < items.length; i++) {
    const head = items[i];
    const rest = items.slice(0, i).concat(items.slice(i + 1));
    for (const tailPerm of generatePermutations(rest)) {
      out.push([head, ...tailPerm]);
    }
  }
  return out;
}

function deterministicShuffle(items, seed) {
  const arr = items.slice();
  let s = seed >>> 0;
  for (let i = arr.length - 1; i > 0; i--) {
    s = (Math.imul(s, 1664525) + 1013904223) >>> 0;
    const j = s % (i + 1);
    const tmp = arr[i];
    arr[i] = arr[j];
    arr[j] = tmp;
  }
  return arr;
}

// ============================================================================
// Suite 1: SCIM 2.0 FilterBuilder, PatchBuilder & SCIMDirectoryClient
// ============================================================================
async function testSCIMClientSuite() {
  assert.equal(RAWGO_FRONTEND_VERSION, '1.11.0');
  assert.equal(typeof Auth.SCIMDirectoryClient, 'function');
  assert.equal(typeof CRDT.PeritextDoc, 'function');

  const filter = SCIMFilterBuilder.create()
    .eq('active', true)
    .valuePath('emails', (sub) => sub.eq('type', 'work').ew('value', '@rawgo.dev'))
    .or((sub) => sub.sw('userName', 'svc-').pr('externalId'))
    .not((sub) => sub.eq('title', 'Contractor'));

  assert.equal(
    filter.build(),
    'active eq true and emails[type eq "work" and value ew "@rawgo.dev"] or (userName sw "svc-" and externalId pr) and not (title eq "Contractor")',
  );

  assert.throws(() => SCIMFilterBuilder.create().eq('userName; DROP', 'alice'), /Invalid SCIM attribute path/);

  const patch = SCIMPatchBuilder.create()
    .deactivate()
    .replace('name.familyName', 'Lovelace-Byron')
    .add('emails', [{ value: 'ada@rawgo.dev', type: 'work', primary: true }])
    .remove('phoneNumbers[type eq "pager"]')
    .build();

  assert.deepEqual(patch.schemas, [SCIM_SCHEMA_PATCH_OP]);
  assert.equal(patch.Operations.length, 4);
  assert.deepEqual(patch.Operations[0], { op: 'replace', path: 'active', value: false });

  // Mock RFC 7644 SCIM 2.0 HTTP endpoint verifying headers, ETags, 412 Precondition Failed, and Bulk
  const usersDb = new Map();
  let versionSeq = 0;
  const recordedRequests = [];

  const mockScimFetch = async (urlStr, init = {}) => {
    const parsedUrl = new URL(urlStr);
    const headers = init.headers || {};
    recordedRequests.push({
      method: init.method,
      pathname: parsedUrl.pathname,
      search: parsedUrl.search,
      headers,
      body: init.body ? JSON.parse(init.body) : null,
    });

    assert.equal(headers.Accept, SCIM_MEDIA_TYPE);
    assert.equal(headers.Authorization, 'Bearer scim-secret-token');
    if (init.body) {
      assert.equal(headers['Content-Type'], SCIM_MEDIA_TYPE);
    }

    if (init.method === 'POST' && parsedUrl.pathname === '/scim/v2/Users') {
      const payload = JSON.parse(init.body);
      const id = 'usr-ada-1';
      versionSeq += 1;
      const etag = `W/"v${versionSeq}"`;
      const created = {
        schemas: [SCIM_SCHEMA_USER],
        id,
        userName: payload.userName,
        active: payload.active ?? true,
        name: payload.name || {},
        meta: {
          resourceType: 'User',
          location: `https://idp.rawgo.test/scim/v2/Users/${id}`,
          version: etag,
        },
      };
      usersDb.set(id, created);
      return new Response(JSON.stringify(created), {
        status: 201,
        headers: { 'Content-Type': SCIM_MEDIA_TYPE, ETag: etag },
      });
    }

    if (init.method === 'GET' && parsedUrl.pathname === '/scim/v2/Users') {
      const all = [...usersDb.values()];
      return new Response(
        JSON.stringify({
          schemas: ['urn:ietf:params:scim:api:messages:2.0:ListResponse'],
          totalResults: all.length,
          startIndex: Number(parsedUrl.searchParams.get('startIndex') || 1),
          itemsPerPage: all.length,
          Resources: all,
        }),
        { status: 200, headers: { 'Content-Type': SCIM_MEDIA_TYPE } },
      );
    }

    if (init.method === 'PATCH' && parsedUrl.pathname.startsWith('/scim/v2/Users/')) {
      const id = decodeURIComponent(parsedUrl.pathname.slice('/scim/v2/Users/'.length));
      const existing = usersDb.get(id);
      const ifMatch = headers['If-Match'];
      if (ifMatch && ifMatch !== existing.meta.version) {
        return new Response(
          JSON.stringify({
            schemas: ['urn:ietf:params:scim:api:messages:2.0:Error'],
            status: '412',
            scimType: 'versionMismatch',
            detail: 'Resource version mismatch',
          }),
          { status: 412, headers: { 'Content-Type': SCIM_MEDIA_TYPE } },
        );
      }
      const patchReq = JSON.parse(init.body);
      for (const op of patchReq.Operations) {
        if (op.op === 'replace' && op.path === 'active') {
          existing.active = Boolean(op.value);
        }
      }
      versionSeq += 1;
      existing.meta.version = `W/"v${versionSeq}"`;
      return new Response(JSON.stringify(existing), {
        status: 200,
        headers: { 'Content-Type': SCIM_MEDIA_TYPE, ETag: existing.meta.version },
      });
    }

    if (init.method === 'POST' && parsedUrl.pathname === '/scim/v2/Bulk') {
      const bulkBody = JSON.parse(init.body);
      assert.deepEqual(bulkBody.schemas, [SCIM_SCHEMA_BULK_REQUEST]);
      assert.equal(bulkBody.failOnErrors, 1);
      return new Response(
        JSON.stringify({
          schemas: [SCIM_SCHEMA_BULK_RESPONSE],
          Operations: [
            {
              method: 'POST',
              bulkId: 'u-grace',
              status: '201',
              location: 'https://idp.rawgo.test/scim/v2/Users/usr-grace-2',
              version: 'W/"bulk-v1"',
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': SCIM_MEDIA_TYPE } },
      );
    }

    return new Response(null, { status: 204 });
  };

  const scim = new SCIMDirectoryClient({
    baseUrl: 'https://idp.rawgo.test/scim/v2',
    accessToken: 'scim-secret-token',
    fetch: mockScimFetch,
  });

  const created = await scim.createUser({
    userName: 'ada@rawgo.dev',
    active: true,
    name: { givenName: 'Ada', familyName: 'Lovelace' },
  });
  assert.equal(created.id, 'usr-ada-1');
  assert.equal(scim.getCachedETag('Users', 'usr-ada-1'), 'W/"v1"');

  const listResp = await scim.listUsers({
    filter: SCIMFilterBuilder.create().eq('active', true),
    startIndex: 1,
    count: 25,
  });
  assert.equal(listResp.totalResults, 1);
  assert.match(recordedRequests[1].search, /filter=active\+eq\+true/);

  // Automatic If-Match header using cached ETag W/"v1" -> updates to W/"v2"
  const patched = await scim.patchUser('usr-ada-1', SCIMPatchBuilder.create().deactivate());
  assert.equal(patched.active, false);
  assert.equal(recordedRequests[2].headers['If-Match'], 'W/"v1"');
  assert.equal(scim.getCachedETag('Users', 'usr-ada-1'), 'W/"v2"');

  // Stale ETag triggers SCIMPreconditionError (412)
  await assert.rejects(
    () => scim.patchUser('usr-ada-1', SCIMPatchBuilder.create().activate(), { ifMatch: 'W/"stale"' }),
    (err) => err instanceof SCIMPreconditionError && err.status === 412,
  );

  // Bulk request records returned location + version ETag
  const bulkResp = await scim.bulk(
    [
      {
        method: 'POST',
        path: '/Users',
        bulkId: 'u-grace',
        data: { schemas: [SCIM_SCHEMA_USER], userName: 'grace@rawgo.dev' },
      },
    ],
    { failOnErrors: 1 },
  );
  assert.equal(bulkResp.Operations.length, 1);
  assert.equal(scim.getCachedETag('Users', 'usr-grace-2'), 'W/"bulk-v1"');
}

// ============================================================================
// Suite 2: SSF / RISC Receiver over WebCrypto Ed25519 & ECDSA P-256
// ============================================================================
async function testSSFReceiverSuite() {
  const edKeyPair = await globalThis.crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  const ecKeyPair = await globalThis.crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    true,
    ['sign', 'verify'],
  );
  const edPubJwk = {
    ...(await globalThis.crypto.subtle.exportKey('jwk', edKeyPair.publicKey)),
    kid: 'ed-ssf-1',
    alg: 'EdDSA',
  };
  const ecPubJwk = {
    ...(await globalThis.crypto.subtle.exportKey('jwk', ecKeyPair.publicKey)),
    kid: 'ec-ssf-2',
    alg: 'ES256',
  };

  const nowSec = Math.floor(Date.now() / 1000);

  // Sign one SET with Ed25519 and one SET with ECDSA P-256
  const setSessionRevoked = await signSecurityEventToken(
    {
      jti: 'set-jti-ed-001',
      iss: 'https://idp.rawgo.test',
      aud: ['https://app.rawgo.test'],
      iat: nowSec,
      toe: nowSec,
      sub_id: { format: 'scim', uri: '/scim/v2/Users/usr-ada-1' },
      events: {
        [CAEP_EVENT_SESSION_REVOKED]: {
          reason: 'scim_deprovisioned',
          event_timestamp: nowSec,
        },
      },
    },
    edKeyPair.privateKey,
    { kid: 'ed-ssf-1' },
  );

  const setAccountDisabled = await signSecurityEventToken(
    {
      jti: 'set-jti-ec-002',
      iss: 'https://idp.rawgo.test',
      aud: 'https://app.rawgo.test',
      iat: nowSec,
      toe: nowSec,
      sub_id: { format: 'email', email: 'ada@rawgo.dev' },
      events: {
        [RISC_EVENT_ACCOUNT_DISABLED]: {
          reason: 'hijacking',
          event_timestamp: nowSec,
        },
      },
    },
    ecKeyPair.privateKey,
    { kid: 'ec-ssf-2' },
  );

  // Reject exp claim in signSecurityEventToken AND verifySecurityEventToken (RFC 8417 §2.2)
  await assert.rejects(
    () =>
      signSecurityEventToken(
        {
          jti: 'bad-exp',
          iss: 'https://idp.rawgo.test',
          aud: 'https://app.rawgo.test',
          exp: nowSec + 3600,
          sub_id: { format: 'opaque', id: 'usr-ada-1' },
          events: { [CAEP_EVENT_SESSION_REVOKED]: {} },
        },
        edKeyPair.privateKey,
      ),
    /exp claim is disallowed/,
  );

  // Craft a manually signed JWT with `exp` to verify `verifySecurityEventToken` rejects it too
  const enc = new TextEncoder();
  const b64u = (obj) => Buffer.from(JSON.stringify(obj)).toString('base64url');
  const forgedHdr = b64u({ alg: 'EdDSA', typ: 'secevent+jwt', kid: 'ed-ssf-1' });
  const forgedPay = b64u({
    jti: 'forged-exp-jti',
    iss: 'https://idp.rawgo.test',
    aud: 'https://app.rawgo.test',
    iat: nowSec,
    exp: nowSec + 300,
    sub_id: { format: 'opaque', id: 'usr-ada-1' },
    events: { [CAEP_EVENT_SESSION_REVOKED]: {} },
  });
  const forgedSig = Buffer.from(
    await globalThis.crypto.subtle.sign(
      { name: 'Ed25519' },
      edKeyPair.privateKey,
      enc.encode(`${forgedHdr}.${forgedPay}`),
    ),
  ).toString('base64url');
  const forgedExpJwt = `${forgedHdr}.${forgedPay}.${forgedSig}`;

  await assert.rejects(
    () =>
      verifySecurityEventToken(forgedExpJwt, {
        jwks: { keys: [edPubJwk, ecPubJwk] },
        expectedIssuer: 'https://idp.rawgo.test',
        expectedAudience: 'https://app.rawgo.test',
      }),
    /exp claim is disallowed/,
  );

  // Active browser session guard wired into SSFReceiverClient
  const guard = new CAEPClientSessionGuard({
    activeToken: {
      iss: 'https://idp.rawgo.test',
      sub: 'usr-ada-1',
      email: 'ada@rawgo.dev',
      iat: nowSec - 30,
      auth_time: nowSec - 30,
    },
  });
  assert.equal(guard.evaluateSession().active, true);

  const pollBodies = [];
  let pollRound = 0;
  const mockSsfFetch = async (_url, init) => {
    const reqJson = JSON.parse(init.body);
    pollBodies.push(reqJson);
    pollRound += 1;
    if (pollRound === 1) {
      return new Response(
        JSON.stringify({
          sets: {
            'set-jti-ed-001': setSessionRevoked,
            'set-jti-ec-002': setAccountDisabled,
            'forged-exp-jti': forgedExpJwt,
          },
          moreAvailable: false,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    return new Response(JSON.stringify({ sets: {}, moreAvailable: false }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  };

  const receiver = new SSFReceiverClient({
    pollEndpoint: 'https://idp.rawgo.test/ssf/poll',
    streamId: 'stream-prod-1',
    accessToken: 'ssf-receiver-token',
    jwks: { keys: [edPubJwk, ecPubJwk] },
    expectedIssuer: 'https://idp.rawgo.test',
    expectedAudience: 'https://app.rawgo.test',
    sessionGuard: guard,
    fetch: mockSsfFetch,
  });

  const receivedEvents = [];
  const wildcardEvents = [];
  receiver.on('session-revoked', (evt) => receivedEvents.push(`revoked:${evt.jti}`));
  receiver.on('account-disabled', (evt) => receivedEvents.push(`disabled:${evt.jti}`));
  receiver.on('account-purged', (evt) => receivedEvents.push(`purged:${evt.jti}`));
  receiver.onAny((evt) => wildcardEvents.push(evt.eventType));

  // Poll #1: verifies both Ed25519 & P-256 SETs, flags forged-exp-jti in pendingSetErrs, queues acks
  const poll1 = await receiver.pollEvents({ maxEvents: 10 });
  assert.equal(poll1.verifiedSets.length, 2);
  assert.deepEqual(poll1.pendingAcks, ['set-jti-ed-001', 'set-jti-ec-002']);
  assert.ok('forged-exp-jti' in poll1.verificationErrors);
  assert.deepEqual(receivedEvents, ['revoked:set-jti-ed-001', 'disabled:set-jti-ec-002']);
  assert.deepEqual(wildcardEvents, ['session-revoked', 'account-disabled']);
  assert.equal(guard.evaluateSession().revoked, true);

  // Poll #2: automatically flushes `ack` and `setErrs` from Poll #1!
  const poll2 = await receiver.pollEvents();
  assert.deepEqual(pollBodies[1].ack, ['set-jti-ed-001', 'set-jti-ec-002']);
  assert.equal(pollBodies[1].setErrs['forged-exp-jti'].err, 'invalid_request');
  assert.deepEqual(poll2.pendingAcks, []);

  // Push delivery (RFC 8935) + replay idempotency
  const setPurged = await signSecurityEventToken(
    {
      jti: 'set-jti-push-003',
      iss: 'https://idp.rawgo.test',
      aud: 'https://app.rawgo.test',
      iat: nowSec,
      sub_id: { format: 'scim', uri: '/scim/v2/Users/usr-ada-1' },
      events: { [RISC_EVENT_ACCOUNT_PURGED]: { initiator: 'admin' } },
    },
    edKeyPair.privateKey,
    { kid: 'ed-ssf-1' },
  );
  const push1 = await receiver.receivePushEvent(setPurged);
  assert.equal(push1.status, 202);
  assert.equal(push1.duplicate, false);
  const push2 = await receiver.receivePushEvent(setPurged);
  assert.equal(push2.duplicate, true);
  assert.deepEqual(receivedEvents, [
    'revoked:set-jti-ed-001',
    'disabled:set-jti-ec-002',
    'purged:set-jti-push-003',
  ]);
}

// ============================================================================
// Suite 3: PeritextDoc (Fugue Character Tree + Peritext Inline Mark Spans)
// ============================================================================
function testPeritextSuite() {
  // 1. Maximal non-interleaving for concurrent forward & backward typing
  const peerA = new PeritextDoc('alice');
  const peerB = new PeritextDoc('bob');

  peerA.insertText(0, 'Hello ');
  peerB.insertText(0, 'World!');

  const mergedAB = new PeritextDoc('observer-1');
  mergedAB.mergeOps([...peerA.exportOps(), ...peerB.exportOps()]);
  const mergedBA = new PeritextDoc('observer-2');
  mergedBA.mergeOps([...peerB.exportOps(), ...peerA.exportOps()]);

  assert.equal(mergedAB.toPlainText(), mergedBA.toPlainText());
  assert.ok(
    mergedAB.toPlainText() === 'World!Hello ' || mergedAB.toPlainText() === 'Hello World!',
    `Expected non-interleaved words, got "${mergedAB.toPlainText()}"`,
  );

  // Concurrent reverse prepends before 'X'
  const prepBase = new PeritextDoc('seed');
  prepBase.insertText(0, 'X');
  const prepA = prepBase.fork('alice');
  const prepB = prepBase.fork('bob');
  // Alice types 'b' at 0, then 'a' at 0 -> "abX"
  prepA.insertText(0, 'b');
  prepA.insertText(0, 'a');
  // Bob types 'z' at 0, then 'y' at 0 -> "yzX"
  prepB.insertText(0, 'z');
  prepB.insertText(0, 'y');

  prepA.mergeOps(prepB.exportOps());
  prepB.mergeOps(prepA.exportOps());
  assert.equal(prepA.toPlainText(), prepB.toPlainText());
  assert.ok(
    prepA.toPlainText() === 'abyzX' || prepA.toPlainText() === 'yzabX',
    `Expected non-interleaved reverse prepends, got "${prepA.toPlainText()}"`,
  );

  // 2. Peritext `before` / `after` boundary anchor semantics + annotated runs
  const doc = new PeritextDoc('editor-1');
  doc.insertText(0, 'Hello world');

  // Bold on "Hello" [0, 5) with startAnchor='before', endAnchor='before' (expands right, not left!)
  doc.addMark(0, 5, 'bold', { startAnchor: 'before', endAnchor: 'before' });
  // Link on "world" [6, 11) with startAnchor='before', endAnchor='after' (does NOT expand right or left!)
  doc.addMark(6, 11, 'link', {
    startAnchor: 'before',
    endAnchor: 'after',
    attrs: { href: 'https://rawgo.dev' },
  });

  // Type '>' at index 0 (before "Hello") -> should NOT be bold
  doc.insertText(0, '>');
  // Type '!' right after ">Hello" (index 6) -> SHOULD expand bold!
  doc.insertText(6, '!');
  // Type '?' at very end right after "world" -> should NOT expand link!
  doc.insertText(doc.length, '?');

  assert.equal(doc.toPlainText(), '>Hello! world?');
  assert.deepEqual(doc.toAnnotatedRuns(), [
    { text: '>', marks: {} },
    { text: 'Hello!', marks: { bold: true } },
    { text: ' ', marks: {} },
    { text: 'world', marks: { link: { href: 'https://rawgo.dev' } } },
    { text: '?', marks: {} },
  ]);

  // Partial removeMark inside "Hello!" (unbold "ll" at indices 3..5)
  doc.removeMark(3, 5, 'bold');
  assert.deepEqual(doc.toAnnotatedRuns(), [
    { text: '>', marks: {} },
    { text: 'He', marks: { bold: true } },
    { text: 'll', marks: {} },
    { text: 'o!', marks: { bold: true } },
    { text: ' ', marks: {} },
    { text: 'world', marks: { link: { href: 'https://rawgo.dev' } } },
    { text: '?', marks: {} },
  ]);

  // 3. Multi-peer concurrent rich-text edits + 40 arbitrary shuffled op arrival orders
  const baseDoc = new PeritextDoc('origin');
  baseDoc.insertText(0, 'RawGo Unification');
  const p1 = baseDoc.fork('peer-a');
  const p2 = baseDoc.fork('peer-b');
  const p3 = baseDoc.fork('peer-c');

  p1.addMark(0, 5, 'bold', { startAnchor: 'before', endAnchor: 'before' });
  p1.insertText(5, ' v1.6');

  p2.addMark(6, 17, 'italic', { startAnchor: 'before', endAnchor: 'after' });
  p2.deleteText(0, 3); // delete "Raw" -> leaves "Go"

  p3.insertText(baseDoc.length, ' II');
  p3.addMark(0, baseDoc.length, 'underline', { startAnchor: 'after', endAnchor: 'before' });
  p3.removeMark(0, 5, 'underline');

  const allOps = [
    ...p1.exportOps(),
    ...p2.exportOps(),
    ...p3.exportOps(),
  ];

  // Deduplicate by op.id into unique op set, then feed in 40 completely random arrival orders
  // (including out-of-causal-order deletes before inserts and children before parents!)
  const uniqueOpsMap = new Map(allOps.map((o) => [o.id, o]));
  const uniqueOps = [...uniqueOpsMap.values()];

  const canonicalDoc = new PeritextDoc('canonical');
  canonicalDoc.mergeOps(uniqueOps);
  const expectedText = canonicalDoc.toPlainText();
  const expectedRuns = canonicalDoc.toAnnotatedRuns();

  for (let seed = 1; seed <= 40; seed++) {
    const shuffled = deterministicShuffle(uniqueOps, seed * 7919);
    const replica = new PeritextDoc(`replica-${seed}`);
    replica.mergeOps(shuffled);
    assert.equal(replica.toPlainText(), expectedText, `PlainText mismatch at seed ${seed}`);
    assert.deepEqual(replica.toAnnotatedRuns(), expectedRuns, `AnnotatedRuns mismatch at seed ${seed}`);
  }
}

// ============================================================================
// Suite 4: Kleppmann MoveTree (Cycle-Free Concurrent Moves Across All N! Orders)
// ============================================================================
function testMoveTreeSuite() {
  // 1. Classic 2-peer conflicting cycle test (`A` moved under `B` || `B` moved under `A`)
  const seedTree = new MoveTree('init');
  seedTree.createNode('A', MOVETREE_ROOT_ID, { title: 'Folder A' });
  seedTree.createNode('B', MOVETREE_ROOT_ID, { title: 'Folder B' });
  seedTree.createNode('C', 'A', { title: 'Doc C' });

  const replica1 = seedTree.fork('peer-1');
  const replica2 = seedTree.fork('peer-2');

  // Concurrently: peer-1 moves A under B, while peer-2 moves B under A!
  const moveAUnderB = replica1.moveNode('A', 'B', { title: 'Folder A (moved)' });
  const moveBUnderA = replica2.moveNode('B', 'A', { title: 'Folder B (moved)' });

  replica1.applyOp(moveBUnderA);
  replica2.applyOp(moveAUnderB);

  assert.equal(replica1.hasCycle(), false);
  assert.equal(replica2.hasCycle(), false);
  assert.deepEqual(replica1.toHierarchy(), replica2.toHierarchy());

  // Higher Lamport tie-breaker (`peer-2` > `peer-1` at same counter):
  // `moveAUnderB` executes first (A becomes child of B), then `moveBUnderA` sees A is child of B
  // (`isAncestor('B', 'A') === true`) and cleanly rejects the cycle-forming move!
  assert.equal(replica1.getParent('B'), MOVETREE_ROOT_ID);
  assert.equal(replica1.getParent('A'), 'B');
  assert.equal(replica1.getParent('C'), 'A');

  // 2. Exhaustive ALL 6! = 720 arrival-order permutations of 3-way concurrent cycle + trash/restore!
  const t0 = new MoveTree('bootstrap');
  const opCreateX = t0.createNode('X', MOVETREE_ROOT_ID, { name: 'X' });
  const opCreateY = t0.createNode('Y', MOVETREE_ROOT_ID, { name: 'Y' });
  const opCreateZ = t0.createNode('Z', MOVETREE_ROOT_ID, { name: 'Z' });

  const peerAlpha = t0.fork('alpha');
  const peerBeta = t0.fork('beta');
  const peerGamma = t0.fork('gamma');

  // Concurrent 3-way cycle attempt: X -> Y, Y -> Z, Z -> X!
  const opXtoY = peerAlpha.moveNode('X', 'Y', { name: 'X->Y' });
  const opYtoZ = peerBeta.moveNode('Y', 'Z', { name: 'Y->Z' });
  const opZtoX = peerGamma.moveNode('Z', 'X', { name: 'Z->X' });

  const sixOps = [opCreateX, opCreateY, opCreateZ, opXtoY, opYtoZ, opZtoX];
  const all720Permutations = generatePermutations(sixOps);
  assert.equal(all720Permutations.length, 720);

  let referenceHierarchyJSON = null;
  for (let idx = 0; idx < all720Permutations.length; idx++) {
    const perm = all720Permutations[idx];
    const r = new MoveTree(`perm-${idx}`);
    for (const op of perm) {
      r.applyOp(op);
      assert.equal(r.hasCycle(), false, `Cycle detected mid-flight in permutation ${idx}`);
    }
    const snap = JSON.stringify(r.toHierarchy());
    if (referenceHierarchyJSON === null) {
      referenceHierarchyJSON = snap;
    } else {
      assert.equal(snap, referenceHierarchyJSON, `Diverged hierarchy in permutation ${idx}`);
    }
  }

  // Verify deleteNode moves subtree to TRASH without losing descendants
  peerAlpha.mergeOps([opYtoZ, opZtoX]);
  peerAlpha.deleteNode('Z');
  assert.equal(peerAlpha.getParent('Z'), MOVETREE_TRASH_ID);
  assert.equal(peerAlpha.hasCycle(), false);
}

await testSCIMClientSuite();
await testSSFReceiverSuite();
testPeritextSuite();
testMoveTreeSuite();

process.stdout.write(
  'SCIM 2.0 client, SSF/RISC WebCrypto receiver, Peritext rich-text CRDT, and MoveTree (720/720 cycle-free permutations): PASS\n',
);
