#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  AdminBlockComposerState,
  AdminBulkSelectionModel,
  AdminCollaborativeStudioSession,
  AdminCommandPaletteController,
  AdminDeliveryClient,
  AdminPrivacyBeaconClient,
  computeBlockReadingStats,
  isSafeAdminURL,
  mountRawGoAdminEnhancements,
} from '../admin/index.js';
import * as AdminViaAlias from '#admin';

assert.equal(AdminViaAlias.AdminBlockComposerState, AdminBlockComposerState);

// 1. Block Studio state & StudioBlock round-trip + XSS URL guard
const composer = new AdminBlockComposerState([
  { id: 'b1', type: 'heading', level: 2, text: 'Architecture' },
  { id: 'b2', type: 'code', language: 'go', text: 'fmt.Println("RawGo")' },
]);
assert.equal(composer.length, 2);
assert.throws(() => {
  composer.insertBlock({ type: 'image', url: 'javascript:alert(1)' });
}, /Unsafe URL scheme/);
assert.equal(isSafeAdminURL('https://rawgo.example/img.png'), true);
assert.equal(isSafeAdminURL('javascript:void(0)'), false);

composer.moveBlock(0, 1);
assert.equal(composer.snapshot()[0].id, 'b2');

const studioBlocks = composer.toStudioBlocks();
const roundTripped = AdminBlockComposerState.fromStudioBlocks(studioBlocks);
assert.equal(roundTripped.snapshot()[0].text, 'fmt.Println("RawGo")');
assert.equal(roundTripped.snapshot()[1].level, 2);

const listBlk = composer.insertBlock({
  id: 'b_list',
  type: 'list',
  ordered: true,
  items: ['Zero dependencies', 'Strict CSP', 'Linearizable Raft'],
});
assert.equal(listBlk.ordered, true);
const dupBlk = composer.duplicateBlock('b_list');
assert.ok(dupBlk && dupBlk.id !== 'b_list');
assert.deepEqual(dupBlk.items, ['Zero dependencies', 'Strict CSP', 'Linearizable Raft']);

const stats = computeBlockReadingStats(composer.snapshot());
assert.equal(stats.words, 14);
assert.equal(stats.readingMinutes, 1);

// 2. Bulk Selection & destructive confirmation guard
const sel = new AdminBulkSelectionModel();
assert.equal(sel.canSubmitAction(), false);
sel.selectAll(['rec_2', 'rec_1']);
assert.deepEqual(sel.selectedIds(), ['rec_1', 'rec_2']);
assert.equal(sel.canSubmitAction({ confirmDestructive: true, confirmed: false }), false);
assert.equal(sel.canSubmitAction({ confirmDestructive: true, confirmed: true }), true);

// 3. Command Palette ranking & wrap-around navigation
const palette = new AdminCommandPaletteController();
palette.rankClientSide(
  [
    { id: '1', title: 'Audit Trail', subtitle: 'Governance' },
    { id: '2', title: 'Orders', subtitle: 'Back-Office' },
    { id: '3', title: 'Order Refunds', subtitle: 'Finance' },
  ],
  'order',
);
assert.equal(palette.results().length, 2);
assert.equal(palette.activeItem.id, '2');
palette.moveSelection(-1);
assert.equal(palette.activeItem.id, '3');

assert.equal(mountRawGoAdminEnhancements(null).mounted, false);

// 4. V2 Collaborative CRDT Studio Session (Peritext rich-text + Kleppmann cycle-free MoveTree)
const alice = new AdminCollaborativeStudioSession('alice');
const bob = new AdminCollaborativeStudioSession('bob');

alice.createOrMoveBlock('sec_intro', 'ROOT', { type: 'heading' });
alice.insertBlockText('sec_intro', 0, 'RawGo Admin');
bob.mergeBundle(alice.exportBundle());

// Concurrent rich-text edit + conflicting parent moves that would form a cycle without MoveTree!
alice.createOrMoveBlock('sec_sub', 'sec_intro', { type: 'paragraph' });
alice.markBlockRange('sec_intro', 0, 5, 'bold');
bob.createOrMoveBlock('sec_sub', 'ROOT', { type: 'paragraph' });
bob.createOrMoveBlock('sec_intro', 'sec_sub', { type: 'heading' });
bob.insertBlockText('sec_intro', 11, ' V2');

const bundleA = alice.exportBundle();
const bundleB = bob.exportBundle();
alice.mergeBundle(bundleB);
bob.mergeBundle(bundleA);

assert.equal(alice.blockPlainText('sec_intro'), 'RawGo Admin V2');
assert.equal(bob.blockPlainText('sec_intro'), 'RawGo Admin V2');
assert.deepEqual(alice.blockAnnotatedRuns('sec_intro'), bob.blockAnnotatedRuns('sec_intro'));
assert.deepEqual(alice.hierarchy(), bob.hierarchy());

// 5. V3 Headless Delivery Client with ETag / 304 Not Modified cache coherence
let fetchCalls = 0;
const dlv = new AdminDeliveryClient({
  baseUrl: 'https://studio.rawgo.example/admin/delivery',
  token: 'rgdlv_test',
  fetchImpl: async (_url, init) => {
    fetchCalls += 1;
    assert.equal(init.headers.Authorization, 'Bearer rgdlv_test');
    if (init.headers['If-None-Match'] === '"v3-etag-1"') {
      return { status: 304, ok: false, headers: new Map([['ETag', '"v3-etag-1"']]) };
    }
    return {
      status: 200,
      ok: true,
      headers: { get: (k) => (k.toLowerCase() === 'etag' ? '"v3-etag-1"' : '') },
      json: async () => ({ items: [{ slug: 'headless-v3' }], total: 1 }),
    };
  },
});
const firstFetch = await dlv.listPublished('post');
assert.equal(firstFetch.fromCache, false);
assert.equal(firstFetch.data.total, 1);
const secondFetch = await dlv.listPublished('post');
assert.equal(secondFetch.fromCache, true);
assert.equal(secondFetch.data.items[0].slug, 'headless-v3');
assert.equal(fetchCalls, 2);

// 6. V4 Zero-Cookie Privacy Beacon Client
const capturedBeacons = [];
const beacon = new AdminPrivacyBeaconClient({
  beaconUrl: '/admin/beacon',
  sendBeaconImpl: null,
  fetchImpl: async (url, init) => {
    capturedBeacons.push({ url, body: JSON.parse(init.body) });
    return { status: 204 };
  },
});
const bView = await beacon.trackView({ contentId: 'cnt_1', path: '/posts/v4' });
const bDone = await beacon.trackReadComplete({ contentId: 'cnt_1', path: '/posts/v4', readSeconds: 82 });
assert.equal(bView.sent, true);
assert.equal(bDone.sent, true);
assert.equal(capturedBeacons.length, 2);
assert.equal(capturedBeacons[1].body.event, 'complete');
assert.equal(capturedBeacons[1].body.read_seconds, 82);

process.stdout.write('@rawgo/frontend/admin (#admin) contracts verified: OK\n');
