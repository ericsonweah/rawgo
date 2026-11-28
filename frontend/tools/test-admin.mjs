#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  AdminAutosaveController,
  AdminBlockComposerState,
  AdminBulkSelectionModel,
  AdminCollaborativeStudioSession,
  AdminCommandPaletteController,
  AdminDeliveryClient,
  AdminGutenbergState,
  AdminPrivacyBeaconClient,
  AdminResumableUploader,
  computeBlockReadingStats,
  isSafeAdminURL,
  mountRawGoAdminEnhancements,
} from '../admin/index.js';
import * as AdminViaAlias from '#admin';

assert.equal(AdminViaAlias.AdminBlockComposerState, AdminBlockComposerState);
assert.equal(AdminViaAlias.AdminAutosaveController, AdminAutosaveController);
assert.equal(AdminViaAlias.AdminResumableUploader, AdminResumableUploader);
assert.equal(AdminViaAlias.AdminGutenbergState, AdminGutenbergState);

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

// 7. V5 WordPress Parity Blocks (table, button, columns, markdown)
const v5Composer = new AdminBlockComposerState([
  {
    id: 'tbl_1',
    type: 'table',
    headers: ['Feature', 'Status'],
    rows: [
      ['Autosave Recovery', 'Verified'],
      ['Chunked Media', 'Verified'],
    ],
  },
  { id: 'btn_1', type: 'button', text: 'Read Docs', url: '/docs/admin', tone: 'primary' },
  { id: 'col_1', type: 'columns', items: ['Left column text', 'Right column text'] },
  { id: 'md_1', type: 'markdown', text: '## Native Go Publishing' },
]);
assert.equal(v5Composer.length, 4);
const dupTbl = v5Composer.duplicateBlock('tbl_1');
assert.deepEqual(dupTbl.headers, ['Feature', 'Status']);
assert.equal(dupTbl.rows.length, 2);
const v5Stats = computeBlockReadingStats(v5Composer.snapshot());
assert.ok(v5Stats.words >= 16);

// 8. V5 AdminAutosaveController (server autosave, offline backup, 409 conflict & overwrite)
const memStorageMap = new Map();
const memStorage = {
  getItem: (k) => (memStorageMap.has(k) ? memStorageMap.get(k) : null),
  setItem: (k, v) => memStorageMap.set(k, String(v)),
  removeItem: (k) => memStorageMap.delete(k),
};
let conflictEvents = 0;
let networkOffline = false;
let serverRev = 3;
const autosaver = new AdminAutosaveController({
  prefix: '/admin',
  contentType: 'post',
  contentId: 'cnt_42',
  baseRevision: 2,
  csrfToken: 'csrf_v5',
  storage: memStorage,
  onConflict: () => {
    conflictEvents += 1;
  },
  fetchImpl: async (url, init) => {
    assert.equal(init.headers['X-CSRF-Token'], 'csrf_v5');
    if (networkOffline) {
      throw new Error('network unreachable');
    }
    const parsed = init.body ? JSON.parse(init.body) : {};
    if (url.endsWith('/autosave')) {
      return {
        status: 200,
        ok: true,
        json: async () => ({
          autosave: {
            content_id: 'cnt_42',
            title: parsed.title,
            base_revision: parsed.base_revision,
            updated_at: '2026-11-16T18:00:00Z',
          },
        }),
      };
    }
    if (parsed.base_revision > 0 && parsed.base_revision !== serverRev) {
      return {
        status: 409,
        ok: false,
        json: async () => ({
          code: 'EDIT_CONFLICT',
          conflict: { current_revision: serverRev, base_revision: parsed.base_revision, autosaved: true },
        }),
      };
    }
    serverRev += 1;
    return {
      status: 200,
      ok: true,
      json: async () => ({
        item: { id: 'cnt_42', title: parsed.title, current_revision: serverRev },
      }),
    };
  },
});

networkOffline = true;
const offlineRes = await autosaver.autosave({ title: 'Offline Draft' });
assert.equal(offlineRes.offline, true);
assert.equal(autosaver.status, 'offline-backup');
assert.equal(autosaver.readLocalBackup().payload.title, 'Offline Draft');

networkOffline = false;
const onlineAutosave = await autosaver.autosave({ title: 'Synced Autosave' });
assert.equal(onlineAutosave.ok, true);
assert.equal(autosaver.status, 'autosaved');
assert.equal(autosaver.readLocalBackup(), null);

const conflictSave = await autosaver.save({ title: 'Stale Edit' });
assert.equal(conflictSave.conflict, true);
assert.equal(conflictEvents, 1);
assert.equal(autosaver.status, 'conflict');

const overwriteSave = await autosaver.save({ title: 'Resolved Overwrite' }, { forceOverwrite: true });
assert.equal(overwriteSave.ok, true);
assert.equal(autosaver.baseRevision, 4);
assert.equal(autosaver.status, 'saved');

// 9. V5 AdminResumableUploader (interrupted stream, byte-offset resume, and abort)
const serverUploadBuf = [];
let failAtOffset = 1024;
let abortedServerSession = false;
const progressEvents = [];
const uploader = new AdminResumableUploader({
  prefix: '/admin',
  chunkSize: 1024,
  csrfToken: 'csrf_up',
  onProgress: (ev) => progressEvents.push(ev),
  fetchImpl: async (url, init) => {
    if (init.method === 'POST' && url.endsWith('/api/media/uploads')) {
      const meta = JSON.parse(init.body);
      return {
        status: 201,
        ok: true,
        json: async () => ({
          session: { id: 'ups_1', received_bytes: 0, total_bytes: meta.total_bytes },
        }),
      };
    }
    if (init.method === 'GET' && url.endsWith('/api/media/uploads/ups_1')) {
      return {
        status: 200,
        ok: true,
        json: async () => ({
          session: { id: 'ups_1', received_bytes: serverUploadBuf.length, total_bytes: 2500 },
        }),
      };
    }
    if (init.method === 'PATCH' && url.includes('/api/media/uploads/ups_1/chunk')) {
      const u = new URL(url, 'http://localhost');
      const offset = Number(u.searchParams.get('offset'));
      if (failAtOffset >= 0 && offset >= failAtOffset) {
        failAtOffset = -1; // fail once to simulate transient connection drop
        throw new Error('simulated connection reset');
      }
      assert.equal(offset, serverUploadBuf.length);
      for (const b of init.body) serverUploadBuf.push(b);
      return {
        status: 200,
        ok: true,
        json: async () => ({
          session: { id: 'ups_1', received_bytes: serverUploadBuf.length, total_bytes: 2500 },
        }),
      };
    }
    if (init.method === 'POST' && url.endsWith('/api/media/uploads/ups_1/complete')) {
      return {
        status: 201,
        ok: true,
        json: async () => ({
          item: { id: 'med_99', size_bytes: serverUploadBuf.length, filename: 'hero.png' },
        }),
      };
    }
    if (init.method === 'DELETE' && url.endsWith('/api/media/uploads/ups_1')) {
      abortedServerSession = true;
      return { status: 200, ok: true, json: async () => ({ aborted: true }) };
    }
    throw new Error(`Unexpected upload fetch: ${init.method} ${url}`);
  },
});

const rawPayload = new Uint8Array(2500);
for (let i = 0; i < rawPayload.length; i += 1) rawPayload[i] = i % 251;

await assert.rejects(() => uploader.upload(rawPayload, { filename: 'hero.png', altText: 'Hero' }), /simulated connection reset/);
assert.equal(uploader.state, 'interrupted');
assert.equal(uploader.receivedBytes, 1024);

const completedMedia = await uploader.resume();
assert.equal(uploader.state, 'completed');
assert.equal(completedMedia.id, 'med_99');
assert.equal(completedMedia.size_bytes, 2500);
assert.deepEqual(Uint8Array.from(serverUploadBuf), rawPayload);
assert.ok(progressEvents.some((p) => p.percent === 100));

await uploader.abort();
assert.equal(uploader.state, 'aborted');
assert.equal(abortedServerSession, true);

// 10. Gutenberg UI state controller (fullscreen, secondary sidebar, inspector tabs, pre-publish, viewport)
const gb = new AdminGutenbergState();
assert.equal(gb.fullscreen, true);
assert.equal(gb.inspectorOpen, true);
assert.equal(gb.inspectorTab, 'document');
assert.equal(gb.leftPane, '');
gb.toggleLeftPane('inserter');
assert.equal(gb.leftPane, 'inserter');
gb.toggleLeftPane('overview');
assert.equal(gb.leftPane, 'overview');
gb.setOverviewTab('outline');
assert.equal(gb.overviewTab, 'outline');
gb.toggleLeftPane('overview');
assert.equal(gb.leftPane, '');
gb.selectBlock(1);
assert.equal(gb.selectedBlockIndex, 1);
gb.setInspectorTab('block');
assert.equal(gb.inspectorTab, 'block');
gb.openPrePublish();
assert.equal(gb.prePublishOpen, true);
gb.closePrePublish();
assert.equal(gb.prePublishOpen, false);
gb.setViewport('tablet');
assert.equal(gb.viewport, 'tablet');
gb.setViewport('watch');
assert.equal(gb.viewport, 'tablet');
assert.equal(gb.toggleFullscreen(), false);

process.stdout.write('@rawgo/frontend/admin (#admin) contracts verified: OK\n');
