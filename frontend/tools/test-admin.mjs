#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';
import {
  ACFFlexibleContentState,
  ACFRelationshipState,
  ACFRepeaterState,
  AdminAutosaveController,
  AdminBackupMerkleInspector,
  AdminBlockComposerState,
  AdminBulkSelectionModel,
  AdminCollaborativeStudioSession,
  AdminCommandPaletteController,
  AdminDeliveryClient,
  AdminDocumentLibraryState,
  AdminEdgeCacheInspector,
  AdminEditLockCoordinator,
  AdminFieldGroupStudioModel,
  AdminGutenbergState,
  AdminPrivacyBeaconClient,
  AdminRealtimeEventBus,
  AdminResumableUploader,
  AdminSchemaGraphNavigator,
  AdminSDSPARouterState,
  AdminSiteEditorState,
  AdminStagingDiffPlanner,
  AdminStorageTopologyState,
  AdminVirtualFolderTree,
  clampFocalPoint,
  computeBlockReadingStats,
  computeWCAGContrastRatio,
  evaluateACFComputedFormula,
  evaluateACFConditionalGroups,
  evaluateACFConditionalLogic,
  evaluateACFLocationGroups,
  isSafeAdminURL,
  mountRawGoAdminEnhancements,
} from '../admin/index.js';
import * as AdminViaAlias from '#admin';
import { computeRFC9162MerkleTreeHash } from '#storage/opfs-wal-sync';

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
assert.equal(gb.inserterTab, 'blocks');
gb.setInserterTab('patterns');
assert.equal(gb.inserterTab, 'patterns');
assert.equal(gb.toggleFullscreen(), false);

// 11. V6 Multi-Block Pattern Insertion & Full-Site Editor (theme.json v3) State
const patInserted = composer.insertPattern([
  { id: 'pat_h', type: 'heading', level: 2, text: 'Pattern Headline' },
  { id: 'pat_b', type: 'button', text: 'Explore', url: '/archive' },
]);
assert.equal(patInserted.length, 2);
assert.notEqual(patInserted[0].id, 'pat_h');
assert.equal(patInserted[0].text, 'Pattern Headline');

const siteEd = new AdminSiteEditorState({
  themeId: 'warm-paper',
  template: 'single',
  styles: { primary_color: '#9a3412', content_size: '680px' },
});
assert.equal(siteEd.themeId, 'warm-paper');
assert.equal(siteEd.template, 'single');
assert.throws(() => {
  siteEd.updateStyles({ primary_color: 'url(javascript:alert(1))' });
}, /Unsafe CSS token/);
siteEd.setInspectorTab('json');
assert.equal(siteEd.inspectorTab, 'json');
const exportedThemeJSON = siteEd.toThemeJSON();
assert.equal(exportedThemeJSON.version, 3);
assert.equal(exportedThemeJSON.settings.layout.contentSize, '680px');
const importedSiteEd = AdminSiteEditorState.fromThemeJSON(exportedThemeJSON);
assert.equal(importedSiteEd.stylesSnapshot().primary_color, '#9a3412');
assert.equal(importedSiteEd.stylesSnapshot().content_size, '680px');

// 12. V7 Enterprise CPT Pro + ACF Pro Conditional Logic, Location Rules, Repeater, Flexible Content & Relationships
const condRules = [
  [
    { field: 'has_sla', operator: '==', value: '1' },
    { field: 'arr_usd', operator: '>', value: '50000' },
  ],
  [{ field: 'tier', operator: '==', value: 'sovereign' }],
];
assert.equal(evaluateACFConditionalGroups(condRules, { has_sla: true, arr_usd: 120000 }), true);
assert.equal(evaluateACFConditionalGroups(condRules, { has_sla: true, arr_usd: 10000, tier: 'starter' }), false);
assert.equal(evaluateACFConditionalGroups(condRules, { has_sla: false, arr_usd: 0, tier: 'sovereign' }), true);

const locRules = [
  [{ param: 'post_type', operator: '==', value: 'case-study' }],
  [{ param: 'options_page', operator: '==', value: 'brand-settings' }],
];
assert.equal(evaluateACFLocationGroups(locRules, { postType: 'case-study' }), true);
assert.equal(evaluateACFLocationGroups(locRules, { optionsPage: 'brand-settings' }), true);
assert.equal(evaluateACFLocationGroups(locRules, { postType: 'page' }), false);

const rep = new ACFRepeaterState({
  subFields: [
    { name: 'metric', default_value: 'Latency' },
    { name: 'delta', default_value: '-42%' },
  ],
  minRows: 1,
  maxRows: 2,
});
rep.addRow({ metric: 'Throughput', delta: '3.4x' });
rep.addRow();
assert.equal(rep.length, 2);
assert.throws(() => rep.addRow(), /allows at most 2/);
rep.moveRow(0, 1);
assert.equal(rep.snapshot()[0].metric, 'Latency');
rep.removeRow(1);
assert.throws(() => rep.removeRow(0), /requires at least 1/);

const flex = new ACFFlexibleContentState({
  layouts: [
    { name: 'hero_stat', max: 1, sub_fields: [{ name: 'headline', default_value: 'Zero Dependencies' }] },
    { name: 'quote_callout', sub_fields: [{ name: 'speaker' }] },
  ],
});
flex.addLayout('hero_stat');
flex.addLayout('quote_callout', { speaker: 'CTO' });
assert.throws(() => flex.addLayout('hero_stat'), /allows at most 1/);
flex.moveBlock(1, 0);
assert.equal(flex.snapshot()[0].acf_fc_layout, 'quote_callout');

const rel = new ACFRelationshipState({
  candidates: [
    { id: 'cust_1', title: 'Apex Financial', type: 'customer' },
    { id: 'cust_2', title: 'Orbital Cloud', type: 'customer' },
  ],
  selectedIds: ['cust_1'],
  maxItems: 2,
});
assert.equal(rel.filterCandidates('orbital').length, 1);
rel.toggle('cust_2');
rel.moveSelected(1, 0);
assert.deepEqual(rel.selectedIds(), ['cust_2', 'cust_1']);

// 13. V8 SDSPA Router State, Multi-Operator Edit Locks & Real-Time Event Bus
assert.equal(AdminViaAlias.AdminSDSPARouterState, AdminSDSPARouterState);
assert.equal(AdminViaAlias.AdminEditLockCoordinator, AdminEditLockCoordinator);
assert.equal(AdminViaAlias.AdminRealtimeEventBus, AdminRealtimeEventBus);

const sdspaState = new AdminSDSPARouterState({ prefix: '/admin', layout: 'wp-admin', epoch: 2, maxCacheEntries: 2, ttlMs: 5000 });
assert.equal(sdspaState.isEligiblePath('/admin/cms/post'), true);
assert.equal(sdspaState.isEligiblePath('/admin/api/events'), false);
assert.equal(sdspaState.isEligiblePath('https://evil.example/admin'), false);

sdspaState.putPrefetch('/admin/cms/post', { htmlText: '<div>posts</div>' }, 1000);
sdspaState.putPrefetch('/admin/comments', { htmlText: '<div>comments</div>' }, 1010);
sdspaState.putPrefetch('/admin/users', { htmlText: '<div>users</div>' }, 1020);
assert.equal(sdspaState.cacheSize, 2); // LRU evicted oldest (/admin/cms/post)
assert.equal(sdspaState.takePrefetch('/admin/cms/post', 1030), null);
assert.equal(sdspaState.takePrefetch('/admin/comments', 1030)?.htmlText, '<div>comments</div>');
assert.equal(sdspaState.takePrefetch('/admin/users', 9000), null); // Expired TTL

const epCheck = sdspaState.checkEpoch(3);
assert.equal(epCheck.revoked, true);
assert.equal(sdspaState.epoch, 3);

const lockCoord = new AdminEditLockCoordinator({ currentUserId: 'usr_editor' });
const lkRes = lockCoord.applyLockEvent({
  contentType: 'case-study',
  contentId: 'cs_1',
  lock: { user_id: 'usr_admin', user_name: 'Ada Operator' },
});
assert.equal(lkRes.lockedByOther, true);
assert.equal(lockCoord.isLockedByOther('case-study', 'cs_1'), true);
lockCoord.applyLockEvent({ contentType: 'case-study', contentId: 'cs_1', lock: null });
assert.equal(lockCoord.isLockedByOther('case-study', 'cs_1'), false);

const rtBus = new AdminRealtimeEventBus();
const seenEvents = [];
const unsubOOB = rtBus.on('oob', (ev) => seenEvents.push(ev.target));
rtBus.dispatch({ type: 'oob', target: '#wp-admin-bar-comments' });
unsubOOB();
rtBus.dispatch({ type: 'oob', target: '#ignored' });
assert.deepEqual(seenEvents, ['#wp-admin-bar-comments']);

// 14. V9 Enterprise Storage Topology, Virtual Folder Tree, Document Library State & document_library Block
assert.equal(AdminViaAlias.AdminStorageTopologyState, AdminStorageTopologyState);
assert.equal(AdminViaAlias.AdminVirtualFolderTree, AdminVirtualFolderTree);
assert.equal(AdminViaAlias.AdminDocumentLibraryState, AdminDocumentLibraryState);
assert.equal(AdminViaAlias.clampFocalPoint, clampFocalPoint);

const v9BlockComposer = new AdminBlockComposerState([
  { id: 'dl_blk_1', type: 'document_library', attrs: { library_slug: 'press-kit' } },
]);
assert.equal(v9BlockComposer.length, 1);
assert.equal(v9BlockComposer.snapshot()[0].attrs.library_slug, 'press-kit');
v9BlockComposer.updateBlock('dl_blk_1', { attrs: { library_slug: 'research-vault' } });
assert.equal(v9BlockComposer.snapshot()[0].attrs.library_slug, 'research-vault');
const dlDup = v9BlockComposer.duplicateBlock('dl_blk_1');
assert.equal(dlDup.attrs.library_slug, 'research-vault');
const dlRoundTrip = AdminBlockComposerState.fromStudioBlocks(v9BlockComposer.toStudioBlocks());
assert.equal(dlRoundTrip.snapshot()[0].type, 'document_library');
assert.equal(dlRoundTrip.snapshot()[0].attrs.library_slug, 'research-vault');

// SDSPA router must never intercept or prefetch binary file/zip endpoints
assert.equal(sdspaState.isEligiblePath('/admin/dl/press-kit'), true);
assert.equal(sdspaState.isEligiblePath('/admin/dl/file/med_101'), false);
assert.equal(sdspaState.isEligiblePath('/admin/dl/press-kit/zip'), false);

// AdminStorageTopologyState: profile validation, routing priority, quota, and CDN vs gated URL resolution
assert.equal(
  AdminStorageTopologyState.validateProfile({ name: 'Broken S3', driver: 's3' }).valid,
  false,
);
assert.equal(
  AdminStorageTopologyState.validateProfile({
    name: 'Bad Key',
    driver: 'local',
    encrypted: true,
    encryptionKeyHex: 'xyz',
  }).valid,
  false,
);
assert.equal(
  AdminStorageTopologyState.validateProfile({
    id: 'self_rep',
    name: 'Self Replica',
    driver: 'local',
    topology: 'replicated_failover',
    replicaProfileId: 'self_rep',
  }).valid,
  false,
);

const storageTopo = new AdminStorageTopologyState({
  prefix: '/admin',
  profiles: [
    {
      id: 'local_primary',
      name: 'Local Primary',
      driver: 'local',
      topology: 'local',
      maxBytesQuota: 10000,
      maxFilesQuota: 5,
      isDefault: true,
    },
    {
      id: 's3_cdn',
      name: 'Cloud S3 + CDN',
      driver: 's3',
      topology: 'tiered_offload',
      bucket: 'rawgo-media',
      region: 'us-east-1',
      pathPrefix: 'uploads',
      cdnBaseUrl: 'https://cdn.rawgo.example',
      hotCacheMaxBytes: 64 * 1024 * 1024,
    },
    {
      id: 'cas_vault',
      name: 'Encrypted CAS Legal Vault',
      driver: 'cas',
      topology: 'local',
      encrypted: true,
      encryptionKeyHex: '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef',
    },
  ],
  rules: [
    {
      id: 'rule_legal_private',
      name: 'Private Legal Docs -> Encrypted Vault',
      priority: 10,
      mimeGroup: 'document',
      visibility: 'private',
      folderId: 'fld_legal',
      targetProfileId: 'cas_vault',
      forceEncrypted: true,
    },
    {
      id: 'rule_large_media',
      name: 'Public Images/Videos >= 1MB -> S3 CDN',
      priority: 20,
      mimeGroup: 'image',
      minSizeBytes: 1024 * 1024,
      visibility: 'public',
      contentType: 'case-study',
      targetProfileId: 's3_cdn',
    },
  ],
});

const legalRoute = storageTopo.evaluateRoute({
  mimeType: 'application/pdf',
  sizeBytes: 4096,
  visibility: 'private',
  folderId: 'fld_legal',
});
assert.equal(legalRoute.matched, true);
assert.equal(legalRoute.profileId, 'cas_vault');
assert.equal(legalRoute.encrypted, true);

const cdnRoute = storageTopo.evaluateRoute({
  mimeType: 'image/webp',
  sizeBytes: 2 * 1024 * 1024,
  visibility: 'public',
  contentType: 'case-study',
});
assert.equal(cdnRoute.matched, true);
assert.equal(cdnRoute.profileId, 's3_cdn');
assert.equal(cdnRoute.encrypted, false);

const defaultRoute = storageTopo.evaluateRoute({
  mimeType: 'image/png',
  sizeBytes: 12000,
  visibility: 'public',
});
assert.equal(defaultRoute.matched, false);
assert.equal(defaultRoute.profileId, 'local_primary');

storageTopo.recordUsage('local_primary', { bytesDelta: 8000, filesDelta: 2 });
assert.equal(storageTopo.usageSummary('local_primary').tone, 'warning');
assert.equal(storageTopo.checkQuota('local_primary', 1500, 1).allowed, true);
assert.equal(storageTopo.checkQuota('local_primary', 2500, 1).allowed, false);
assert.equal(storageTopo.checkQuota('local_primary', 100, 4).reason, 'MAX_FILES_QUOTA_EXCEEDED');

assert.equal(
  storageTopo.resolveMediaUrl({
    id: 'med_pub',
    storageProfileId: 's3_cdn',
    storageKey: '2026/hero.webp',
    visibility: 'public',
    encrypted: false,
  }),
  'https://cdn.rawgo.example/uploads/2026/hero.webp',
);
assert.equal(
  storageTopo.resolveMediaUrl({
    id: 'med_enc',
    storageProfileId: 's3_cdn',
    storageKey: '2026/secret.pdf',
    visibility: 'public',
    encrypted: true,
  }),
  '/admin/dl/file/med_enc',
);
assert.equal(
  storageTopo.resolveMediaUrl({
    id: 'med_priv',
    storageProfileId: 's3_cdn',
    storageKey: '2026/member.pdf',
    visibility: 'authenticated',
    encrypted: false,
  }),
  '/admin/dl/file/med_priv',
);

// AdminVirtualFolderTree: cycle-safe hierarchy, breadcrumbs, descendants, delete & smart filters
const folderTree = new AdminVirtualFolderTree([
  { id: 'fld_brand', name: 'Brand Assets' },
  { id: 'fld_logos', name: 'Logos', parentId: 'fld_brand' },
  { id: 'fld_svg', name: 'Vector SVG', parentId: 'fld_logos' },
  { id: 'fld_press', name: 'Press Kits' },
]);
assert.deepEqual(
  folderTree.breadcrumb('fld_svg').map((n) => n.id),
  ['fld_brand', 'fld_logos', 'fld_svg'],
);
assert.deepEqual(folderTree.descendantIds('fld_brand'), ['fld_logos', 'fld_svg']);
assert.throws(() => folderTree.moveFolder('fld_brand', 'fld_svg'), /cycle/);
assert.throws(() => folderTree.upsertFolder({ id: 'fld_self', name: 'Self', parentId: 'fld_self' }), /cycle/);

folderTree.moveFolder('fld_svg', 'fld_press');
assert.deepEqual(
  folderTree.breadcrumb('fld_svg').map((n) => n.id),
  ['fld_press', 'fld_svg'],
);
folderTree.deleteFolder('fld_press', { cascade: false });
assert.equal(folderTree.getFolder('fld_svg').parentId, '');

const sampleMedia = [
  { id: 'm1', folderId: '', offloaded: false, encrypted: false, deduplicated: false, sizeBytes: 1024 },
  { id: 'm2', folderId: 'fld_brand', offloaded: true, encrypted: false, deduplicated: true, sizeBytes: 8 * 1024 * 1024 },
  { id: 'm3', folderId: 'fld_brand', offloaded: true, encrypted: true, deduplicated: false, sizeBytes: 512 * 1024 },
];
assert.deepEqual(folderTree.evaluateSmartFilter('unattached', sampleMedia).map((m) => m.id), ['m1']);
assert.deepEqual(folderTree.evaluateSmartFilter('offloaded', sampleMedia).map((m) => m.id), ['m2', 'm3']);
assert.deepEqual(folderTree.evaluateSmartFilter('encrypted', sampleMedia).map((m) => m.id), ['m3']);
assert.deepEqual(folderTree.evaluateSmartFilter('large', sampleMedia).map((m) => m.id), ['m2']);
assert.deepEqual(folderTree.evaluateSmartFilter('deduplicated', sampleMedia).map((m) => m.id), ['m2']);

// AdminDocumentLibraryState: search, sort, bulk .zip selection, focal-point clamping & signed links
const docLib = new AdminDocumentLibraryState({
  layout: 'table',
  sortBy: 'title',
  sortDir: 'asc',
  items: [
    {
      id: 'doc_2',
      title: 'Architecture Spec v10',
      filename: 'arch-v10.pdf',
      size_bytes: 420000,
      created_at: '2026-11-10T10:00:00Z',
      download_count: 19,
      tags: ['architecture', 'v9'],
    },
    {
      id: 'doc_1',
      title: 'Architecture Spec v2',
      filename: 'arch-v2.pdf',
      size_bytes: 980000,
      created_at: '2026-11-18T10:00:00Z',
      download_count: 54,
      tags: ['architecture'],
    },
    {
      id: 'doc_3',
      title: 'Brand Guidelines',
      filename: 'brand.zip',
      size_bytes: 120000,
      created_at: '2026-11-01T10:00:00Z',
      download_count: 7,
      tags: ['design'],
    },
  ],
});

// Natural numeric title sort: v2 comes before v10
assert.deepEqual(docLib.visibleItems().map((d) => d.id), ['doc_1', 'doc_2', 'doc_3']);
docLib.setSort('size_bytes', 'desc');
assert.deepEqual(docLib.visibleItems().map((d) => d.id), ['doc_1', 'doc_2', 'doc_3']);
docLib.setSort('created_at', 'asc');
assert.deepEqual(docLib.visibleItems().map((d) => d.id), ['doc_3', 'doc_2', 'doc_1']);
docLib.setSort('download_count', 'desc');
assert.deepEqual(docLib.visibleItems().map((d) => d.id), ['doc_1', 'doc_2', 'doc_3']);

docLib.setQuery('architecture');
assert.equal(docLib.visibleItems().length, 2);
assert.equal(docLib.canDownloadZip, false);
docLib.selectAllVisible();
assert.equal(docLib.selectedCount, 2);
assert.equal(docLib.canDownloadZip, true);
assert.deepEqual(docLib.buildZipPayload('csrf_v9'), {
  media_ids: ['doc_1', 'doc_2'],
  csrf_token: 'csrf_v9',
});

assert.deepEqual(docLib.clampFocalPoint(-15, 108.44), { x: 0, y: 100 });
assert.deepEqual(AdminDocumentLibraryState.clampFocalPoint(33.36, 66.64), { x: 33.4, y: 66.6 });
assert.deepEqual(clampFocalPoint('bad', undefined), { x: 50, y: 50 });

docLib.recordSignedLink({
  token: 'sgl_1',
  url: '/admin/dl/file/doc_1?token=sgl_1',
  mediaId: 'doc_1',
  expiresAt: '2026-12-01T00:00:00Z',
  maxDownloads: 2,
});
const tNow = Date.parse('2026-11-28T12:00:00Z');
assert.equal(docLib.isSignedLinkActive('sgl_1', tNow), true);
assert.equal(docLib.consumeSignedLink('sgl_1', tNow).allowed, true);
assert.equal(docLib.consumeSignedLink('sgl_1', tNow).allowed, true);
assert.equal(docLib.consumeSignedLink('sgl_1', tNow).reason, 'MAX_DOWNLOADS_REACHED');
assert.equal(docLib.isSignedLinkActive('sgl_1', tNow), false);

docLib.recordSignedLink({
  token: 'sgl_exp',
  url: '/admin/dl/file/doc_2?token=sgl_exp',
  mediaId: 'doc_2',
  expiresAt: '2026-11-20T00:00:00Z',
  maxDownloads: 5,
});
assert.equal(docLib.consumeSignedLink('sgl_exp', tNow).reason, 'EXPIRED');

// 15. V10 Enterprise Backups (AdminBackupMerkleInspector), 3-Way CoW Staging (AdminStagingDiffPlanner),
//     & Surrogate-Key Edge Performance OS (AdminEdgeCacheInspector)
assert.equal(AdminViaAlias.AdminBackupMerkleInspector, AdminBackupMerkleInspector);
assert.equal(AdminViaAlias.AdminStagingDiffPlanner, AdminStagingDiffPlanner);
assert.equal(AdminViaAlias.AdminEdgeCacheInspector, AdminEdgeCacheInspector);

// SDSPA router eligibility on V10 screens vs binary clone-export & public staging preview
assert.equal(sdspaState.isEligiblePath('/admin/tools-backups'), true);
assert.equal(sdspaState.isEligiblePath('/admin/tools-staging'), true);
assert.equal(sdspaState.isEligiblePath('/admin/settings-performance'), true);
assert.equal(sdspaState.isEligiblePath('/admin/api/staging/clone-export'), false);
assert.equal(sdspaState.isEligiblePath('/admin/tools-staging/clone-export'), false);
assert.equal(sdspaState.isEligiblePath('/admin/staging/q4-launch-sandbox/preview'), false);

// 15a. AdminBackupMerkleInspector: RFC 9162 domain-separated (0x00 / 0x01) Merkle verification,
//      incremental deduplication savings, and GFS retention policy evaluation
const merkle = new AdminBackupMerkleInspector();

// Bit-for-bit parity with WebCrypto RFC 9162 Merkle Tree Hash across 0, 1, 3, and 5 leaves
for (const rawLeafSet of [
  [],
  ['post:1'],
  ['post:1', 'post:2', 'theme:active'],
  ['a', 'b', 'c', 'd', 'e'],
]) {
  const expectedWebCryptoHex = await computeRFC9162MerkleTreeHash(rawLeafSet, { encoding: 'hex' });
  const gotSyncHex = merkle.computeMerkleRoot(rawLeafSet).merkleRoot;
  assert.equal(gotSyncHex, expectedWebCryptoHex);
}

// Structured BackupLeafDigest sorting, tamper detection & verification
const leafA = {
  key: 'content/post/launch.json',
  payload: '{"title":"Launch V10","status":"published"}',
  sizeBytes: 4096,
  reusedFromParent: true,
};
leafA.sha256 = merkle.sha256Hex(leafA.payload);

const leafB = {
  key: 'media/med_1.bin',
  payload: 'binary-hero-webp-bytes',
  sizeBytes: 16384,
  reusedFromParent: true,
};
leafB.sha256 = merkle.sha256Hex(leafB.payload);

const leafC = {
  key: 'content/page/pricing.json',
  payload: '{"title":"Enterprise Pricing","status":"published"}',
  sizeBytes: 2048,
  reusedFromParent: false,
};
leafC.sha256 = merkle.sha256Hex(leafC.payload);

// Order-independent sorted leaf Merkle root
const rootOut1 = merkle.computeMerkleRoot([leafB, leafA, leafC]);
const rootOut2 = merkle.computeMerkleRoot([leafC, leafB, leafA]);
assert.equal(rootOut1.merkleRoot, rootOut2.merkleRoot);
assert.deepEqual(rootOut1.sortedKeys, [
  'content/page/pricing.json',
  'content/post/launch.json',
  'media/med_1.bin',
]);

const snapManifest = {
  id: 'snap_inc_2',
  merkleRoot: rootOut1.merkleRoot,
  totalLeaves: 3,
  newLeaves: 1,
  reusedLeaves: 2,
  logicalBytes: 4096 + 16384 + 2048,
  transferredBytes: 2048,
};

const verifyClean = merkle.verifySnapshot(snapManifest, [leafA, leafB, leafC]);
assert.equal(verifyClean.ok, true);
assert.equal(verifyClean.verifiedLeaves, 3);
assert.deepEqual(verifyClean.missingOrCorruptKeys, []);

// Corrupt payload byte -> detected immediately
const verifyTampered = merkle.verifySnapshot(snapManifest, [
  leafA,
  { ...leafB, payload: 'tampered-bytes' },
  leafC,
]);
assert.equal(verifyTampered.ok, false);
assert.deepEqual(verifyTampered.missingOrCorruptKeys, ['media/med_1.bin']);

// Incremental deduplication savings
const dedupFromManifest = merkle.calculateDedupSavings(snapManifest);
assert.equal(dedupFromManifest.savedBytes, 20480);
assert.equal(dedupFromManifest.transferredBytes, 2048);
assert.equal(dedupFromManifest.reusedLeaves, 2);
assert.equal(dedupFromManifest.dedupPercent, 90.9);

const dedupFromLeaves = merkle.calculateDedupSavings([leafA, leafB, leafC]);
assert.equal(dedupFromLeaves.savedBytes, 20480);
assert.equal(dedupFromLeaves.newLeaves, 1);

// GFS Retention Policy (keepHourly: 2, keepDaily: 2, keepWeekly: 2, maxTotalSnapshots: 4)
const retentionRes = merkle.evaluateRetentionPolicy(
  [
    { id: 's_h1', createdAt: '2026-11-28T18:30:00Z' }, // newest hour 18
    { id: 's_h1_dup', createdAt: '2026-11-28T18:05:00Z' }, // older in same hour 18 -> pruned
    { id: 's_h2', createdAt: '2026-11-28T17:15:00Z' }, // hour 17
    { id: 's_d2', createdAt: '2026-11-27T12:00:00Z' }, // previous day
    { id: 's_w2', createdAt: '2026-11-18T09:00:00Z' }, // previous ISO week
    { id: 's_ancient', createdAt: '2026-10-01T09:00:00Z' }, // exceeds maxTotalSnapshots: 4
  ],
  { keepHourly: 2, keepDaily: 2, keepWeekly: 2, maxTotalSnapshots: 4 },
);
assert.deepEqual(retentionRes.keepIds, ['s_h1', 's_h2', 's_d2', 's_w2']);
assert.deepEqual(retentionRes.pruneIds, ['s_h1_dup', 's_ancient']);

// 15b. AdminStagingDiffPlanner: 3-way structural entity diff, true conflict detection,
//      and selective promotion preserving live operational domains
const diffPlanner = new AdminStagingDiffPlanner();

const baseEnv = {
  'content:post:hero': {
    domain: 'content',
    title: 'Hero Announcement',
    body: 'Line 1\nOld Headline\nLine 3',
  },
  'content:post:conflict_post': {
    domain: 'content',
    title: 'Pricing FAQ',
    body: 'Tier: Starter\nPrice: $29',
  },
  'content:post:convergent': {
    domain: 'content',
    title: 'Convergent Hotfix',
    body: 'v1',
  },
  'menu:footer': {
    domain: 'menu',
    title: 'Footer Menu',
    body: 'About | Privacy',
  },
  'comments:cmt_live_1': {
    domain: 'comments',
    title: 'Reader Comment',
    body: 'Original comment',
  },
};

const stagingEnv = {
  'content:post:hero': {
    domain: 'content',
    title: 'Hero Announcement',
    body: 'Line 1\nNew Q4 Headline\nLine 3',
  },
  'content:post:conflict_post': {
    domain: 'content',
    title: 'Pricing FAQ',
    body: 'Tier: Enterprise\nPrice: $99',
  },
  'content:post:convergent': {
    domain: 'content',
    title: 'Convergent Hotfix',
    body: 'v2-identical',
  },
  'content:page:q4_landing': {
    domain: 'content',
    title: 'Q4 Launch Landing',
    body: 'Welcome to Q4 Launch',
  },
  'comments:cmt_live_1': {
    domain: 'comments',
    title: 'Reader Comment',
    body: 'Stale staged comment edit',
  },
  // Note: 'menu:footer' deleted in Staging!
};

const liveEnv = {
  'content:post:hero': {
    domain: 'content',
    title: 'Hero Announcement',
    body: 'Line 1\nOld Headline\nLine 3', // unchanged in Live -> clean modify, NO conflict
  },
  'content:post:conflict_post': {
    domain: 'content',
    title: 'Pricing FAQ',
    body: 'Tier: Pro\nPrice: $49', // diverged in Live AND Staging -> TRUE 3-way conflict!
  },
  'content:post:convergent': {
    domain: 'content',
    title: 'Convergent Hotfix',
    body: 'v2-identical', // both Staging and Live made the exact same change -> NO conflict!
  },
  'menu:footer': {
    domain: 'menu',
    title: 'Footer Menu',
    body: 'About | Privacy', // unchanged in Live -> clean delete
  },
  'comments:cmt_live_1': {
    domain: 'comments',
    title: 'Reader Comment',
    body: 'Original comment',
  },
};

const diffReport = diffPlanner.diff({
  envId: 'env_q4',
  envSlug: 'q4-launch-sandbox',
  base: baseEnv,
  staging: stagingEnv,
  live: liveEnv,
  preservedLiveCounts: { comments: 18, users: 6, form_submissions: 42 },
});

assert.equal(diffReport.addedCount, 1); // content:page:q4_landing
assert.equal(diffReport.deletedCount, 1); // menu:footer
assert.equal(diffReport.modifiedCount, 4); // hero, conflict_post, convergent, comments:cmt_live_1
assert.equal(diffReport.conflictCount, 1); // ONLY content:post:conflict_post!

const conflictItem = diffReport.changes.find((c) => c.entityKey === 'content:post:conflict_post');
assert.equal(conflictItem.conflict, true);
const convergentItem = diffReport.changes.find((c) => c.entityKey === 'content:post:convergent');
assert.equal(convergentItem.conflict, false);
const heroItem = diffReport.changes.find((c) => c.entityKey === 'content:post:hero');
assert.equal(heroItem.conflict, false);
assert.ok(heroItem.hunks.some((h) => h.op === 'delete' && h.line === 'Old Headline'));
assert.ok(heroItem.hunks.some((h) => h.op === 'insert' && h.line === 'New Q4 Headline'));

// Default promotion plan skips conflicts and strictly preserves live operational domains (`comments`, `users`, `form_submissions`, `analytics`)
const defaultPlan = diffPlanner.buildPromotionPlan(diffReport, {
  allowOverwriteConflicts: false,
  preserveLiveOperationalData: true,
});
assert.equal(defaultPlan.canPromote, true);
assert.equal(defaultPlan.blockedByConflicts, false);
assert.deepEqual(defaultPlan.skippedConflicts, ['content:post:conflict_post']);
assert.deepEqual(defaultPlan.skippedOperationalKeys, ['comments:cmt_live_1']);
assert.deepEqual(defaultPlan.promoteKeys, [
  'content:page:q4_landing',
  'content:post:convergent',
  'content:post:hero',
  'menu:footer',
]);

// Selecting a conflicted key explicitly without allowOverwriteConflicts blocks promotion
const blockedPlan = diffPlanner.buildPromotionPlan(diffReport, {
  entityKeys: ['content:post:hero', 'content:post:conflict_post'],
  allowOverwriteConflicts: false,
});
assert.equal(blockedPlan.blockedByConflicts, true);
assert.equal(blockedPlan.canPromote, false);

// Allowing conflict overwrite unblocks promotion while still preserving operational domains
const forcedPlan = diffPlanner.buildPromotionPlan(diffReport, {
  entityKeys: ['content:post:hero', 'content:post:conflict_post', 'comments:cmt_live_1'],
  allowOverwriteConflicts: true,
  preserveLiveOperationalData: true,
});
assert.equal(forcedPlan.blockedByConflicts, false);
assert.equal(forcedPlan.canPromote, true);
assert.deepEqual(forcedPlan.promoteKeys, ['content:post:conflict_post', 'content:post:hero']);
assert.deepEqual(forcedPlan.skippedOperationalKeys, ['comments:cmt_live_1']);

// 15c. AdminEdgeCacheInspector: Surrogate-Key graph, Web-Cache-Deception classifier & telemetry formatter
const edgeInspector = new AdminEdgeCacheInspector({ adminPrefix: '/admin' });
edgeInspector.recordRouteTags('/', ['archive:home', 'theme:active', 'menu:primary']);
edgeInspector.recordRouteTags('/posts/v10-launch', ['post:101', 'type:post', 'theme:active']);
edgeInspector.recordRouteTags('/pages/pricing', ['post:202', 'type:page', 'theme:active']);

assert.equal(edgeInspector.cachedRouteCount, 3);
assert.deepEqual(edgeInspector.affectedRoutesForTags(['post:101']), ['/posts/v10-launch']);
assert.deepEqual(edgeInspector.affectedRoutesForTags(['theme:active']), [
  '/',
  '/pages/pricing',
  '/posts/v10-launch',
]);

const purgePost = edgeInspector.invalidateTags(['post:101']);
assert.equal(purgePost.invalidatedCount, 1);
assert.deepEqual(purgePost.affectedRoutes, ['/posts/v10-launch']);
assert.equal(edgeInspector.cachedRouteCount, 2);
assert.deepEqual(edgeInspector.affectedRoutesForTags(['post:202']), ['/pages/pricing']);

// Web-Cache-Deception Guard checks
assert.equal(
  edgeInspector.shouldBypassEdgeCache({ method: 'GET', path: '/posts/v10-launch' }).bypass,
  false,
);
assert.equal(
  edgeInspector.shouldBypassEdgeCache({ method: 'POST', path: '/posts/v10-launch' }).reason,
  'UNSAFE_METHOD',
);
assert.equal(
  edgeInspector.shouldBypassEdgeCache({
    method: 'GET',
    path: '/posts/v10-launch',
    hasAuthHeader: true,
  }).reason,
  'AUTHORIZATION_HEADER',
);
assert.equal(
  edgeInspector.shouldBypassEdgeCache({
    method: 'GET',
    path: '/posts/v10-launch',
    hasSessionCookie: true,
  }).reason,
  'SESSION_COOKIE',
);
assert.equal(
  edgeInspector.shouldBypassEdgeCache({
    method: 'GET',
    path: '/posts/v10-launch',
    cookie: 'theme=light; rawgo_admin_session=abc123',
  }).reason,
  'SESSION_COOKIE',
);
assert.equal(
  edgeInspector.shouldBypassEdgeCache({
    method: 'GET',
    path: '/posts/v10-launch',
    query: 'preview=1',
  }).reason,
  'BYPASS_QUERY_PARAM',
);
assert.equal(
  edgeInspector.shouldBypassEdgeCache({
    method: 'GET',
    path: '/admin/settings-performance',
  }).reason,
  'PROTECTED_PATH',
);
assert.equal(
  edgeInspector.shouldBypassEdgeCache({
    method: 'GET',
    path: '/dl/file/med_99',
  }).reason,
  'PROTECTED_PATH',
);

const formattedPerf = edgeInspector.formatTelemetry({
  hits: 920,
  staleHits: 30,
  misses: 50,
  coalescedWaiters: 14,
  p50LatencyMicros: 185,
  p95LatencyMicros: 1420,
  p99LatencyMicros: 1_250_000,
});
assert.equal(formattedPerf.hitRatioLabel, '95.0%');
assert.equal(formattedPerf.p50Label, '185 µs');
assert.equal(formattedPerf.p95Label, '1.42 ms');
assert.equal(formattedPerf.p99Label, '1.25 s');
assert.equal(formattedPerf.coalescedWaiters, 14);

// 16. V11 Visual Modeling Studio, Computed Formulas, WCAG 2.2 Contrast, Schema Graph Navigator
//     & Embedded Admin JS/HTML/CSS Strict CSP Audit (zero inline style=... / on*=)
assert.equal(AdminViaAlias.AdminFieldGroupStudioModel, AdminFieldGroupStudioModel);
assert.equal(AdminViaAlias.AdminSchemaGraphNavigator, AdminSchemaGraphNavigator);
assert.equal(AdminViaAlias.evaluateACFComputedFormula, evaluateACFComputedFormula);
assert.equal(AdminViaAlias.evaluateACFConditionalLogic, evaluateACFConditionalLogic);
assert.equal(AdminViaAlias.computeWCAGContrastRatio, computeWCAGContrastRatio);

// 16a. Extended Conditional Logic (`in`, `>=`, `<=`, `matches_regex`) & Universal Object Meta Location Rules
assert.equal(
  evaluateACFConditionalLogic(
    [[{ field: 'tier', operator: 'in', value: 'enterprise, sovereign' }]],
    { tier: 'sovereign' },
  ),
  true,
);
assert.equal(
  evaluateACFConditionalLogic(
    [[{ field: 'sku', operator: 'matches_regex', value: '^RG-[0-9]{4}$' }]],
    { sku: 'RG-2026' },
  ),
  true,
);
assert.equal(
  evaluateACFConditionalLogic(
    [[{ field: 'seats', operator: '>=', value: '25' }]],
    { seats: 25 },
  ),
  true,
);
assert.equal(
  evaluateACFLocationGroups(
    [
      [{ param: 'taxonomy_term', operator: '==', value: 'category' }],
      [{ param: 'user_form', operator: '==', value: 'all' }],
      [{ param: 'resource', operator: '==', value: 'orders' }],
    ],
    { resourceSlug: 'orders' },
  ),
  true,
);

// 16b. Safe Deterministic Computed Formula Evaluator & WCAG 2.2 Contrast Ratio
assert.equal(
  evaluateACFComputedFormula('round(price * qty * (1 - discount), 2)', {
    price: 19.99,
    qty: 3,
    discount: 0.1,
  }),
  53.97,
);
assert.equal(
  evaluateACFComputedFormula('concat(upper(prefix), "-", coalesce(code, "000"))', {
    prefix: 'rg',
    code: '',
  }),
  'RG-000',
);
assert.equal(
  evaluateACFComputedFormula('if(seats, max(10, seats), 5)', { seats: 42 }),
  42,
);
assert.ok(computeWCAGContrastRatio('#1d2327', '#ffffff') >= 15);
assert.ok(computeWCAGContrastRatio('#ffffff', '#ffffff') === 1);

// 16c. AdminFieldGroupStudioModel: recursive compound authoring, choices parser & clone cycle guard
const bulkChoices = AdminFieldGroupStudioModel.parseBulkChoices(
  'draft : Draft : neutral\npublished : Published : success\nArchived',
);
assert.deepEqual(bulkChoices, [
  { value: 'draft', label: 'Draft', tone: 'neutral' },
  { value: 'published', label: 'Published', tone: 'success' },
  { value: 'archived', label: 'Archived' },
]);

const studioModel = new AdminFieldGroupStudioModel({
  groupKey: 'group_product_specs',
  knownGroups: {
    group_seo: [{ key: 'field_meta_title', name: 'meta_title', type: 'text' }],
    group_cycle_a: [{ key: 'field_c', name: 'c', type: 'clone', clone_targets: ['group_product_specs'] }],
  },
});
studioModel.addField({ label: 'Unit Price', type: 'money', currency: 'USD', required: true });
studioModel.addField({ label: 'Sections', type: 'flexible_content' });
studioModel.addLayout(1, { label: 'Feature Grid', icon: 'grid', max: 4 });
studioModel.addField({ label: 'Headline', type: 'text' }, [1, { kind: 'layout', index: 0 }]);
studioModel.addField({ label: 'Related Products', type: 'relationship' });
studioModel.addField({ label: 'Role Badge', type: 'text' }, [2, 'pivot_sub_fields']);
studioModel.duplicateField(0);
assert.equal(studioModel.fields.length, 4);
assert.equal(studioModel.fields[1].name, 'unit_price_copy');
studioModel.moveField(1, 0);
assert.equal(studioModel.fields[0].name, 'unit_price_copy');
assert.equal(studioModel.fields[2].layouts[0].sub_fields[0].name, 'headline');
assert.equal(studioModel.fields[3].pivot_sub_fields[0].name, 'role_badge');
assert.equal(studioModel.filterFields('money').length, 2);

// Self-clone and transitive cycle rejection
assert.throws(() => {
  studioModel.addField({ label: 'Self Clone', type: 'clone', clone_targets: ['group_product_specs'] });
}, /cannot clone itself/);
assert.throws(() => {
  studioModel.addField({ label: 'Indirect Cycle', type: 'clone', clone_targets: ['group_cycle_a'] });
}, /Circular clone reference/);
// Safe clone succeeds
studioModel.addField({ label: 'SEO Meta', type: 'clone', clone_targets: ['group_seo'] });

// 16d. AdminSchemaGraphNavigator: search, neighborhood & 1-click actions
const graphNav = new AdminSchemaGraphNavigator({
  nodes: [
    { id: 'cpt:case-study', kind: 'content_type', slug: 'case-study', label: 'Case Studies' },
    { id: 'fg:group_roi', kind: 'field_group', slug: 'group_roi', label: 'ROI Metrics' },
    { id: 'tax:industry', kind: 'taxonomy', slug: 'industry', label: 'Industries' },
  ],
  edges: [
    { from: 'fg:group_roi', to: 'cpt:case-study', kind: 'location', cardinality: '1:N' },
    { from: 'cpt:case-study', to: 'tax:industry', kind: 'taxonomy', cardinality: 'M:N' },
  ],
});
assert.equal(graphNav.nodeCount, 3);
assert.equal(graphNav.edgeCount, 2);
assert.equal(graphNav.searchNodes('roi').length, 1);
const hood = graphNav.neighborhood('cpt:case-study');
assert.equal(hood.incoming.length, 1);
assert.equal(hood.outgoing.length, 1);
assert.equal(hood.neighborNodes.length, 2);
assert.equal(graphNav.quickActionsForNode('cpt:case-study').length, 3);

// 16e. Parse & audit embedded primitives/admin/assets/admin.js + Go SSR templates for strict CSP
const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, '../..');
const embeddedAdminJSPath = path.join(repoRoot, 'primitives/admin/assets/admin.js');
if (fs.existsSync(embeddedAdminJSPath)) {
  const embeddedAdminJS = fs.readFileSync(embeddedAdminJSPath, 'utf8');

  // Syntax verification of primitives/admin/assets/admin.js via V8 vm.Script
  new vm.Script(embeddedAdminJS, { filename: 'primitives/admin/assets/admin.js' });

  // Strict CSP audit: zero inline style="..." or on*= attributes in JS template strings or Go UI files
  assert.equal(/\bstyle\s*=\s*["']/.test(embeddedAdminJS), false, 'admin.js must contain zero inline style="..." attributes');
  assert.equal(/\bon[a-z]+\s*=\s*["']/.test(embeddedAdminJS), false, 'admin.js must contain zero inline on*= attributes');
  assert.equal(/\.style\./.test(embeddedAdminJS), false, 'admin.js must not mutate element.style.* under strict style-src CSP');

  // Also syntax-check & CSP-audit embedded public interactivity.js
  const interactivityJSPath = path.join(repoRoot, 'primitives/admin/assets/interactivity.js');
  if (fs.existsSync(interactivityJSPath)) {
    const interactivityJS = fs.readFileSync(interactivityJSPath, 'utf8');
    new vm.Script(interactivityJS, { filename: 'primitives/admin/assets/interactivity.js' });
    assert.equal(/\bstyle\s*=\s*["']/.test(interactivityJS), false, 'interactivity.js must contain zero inline style="..." attributes');
    assert.equal(/\bon[a-z]+\s*=\s*["']/.test(interactivityJS), false, 'interactivity.js must contain zero inline on*= attributes');
    assert.equal(/\.style\./.test(interactivityJS), false, 'interactivity.js must not mutate element.style.* under strict style-src CSP');
  }

  for (const goFile of [
    'primitives/admin/v11_studio_and_meta_ui.go',
    'primitives/admin/v11_public_forms_and_openapi.go',
    'primitives/admin/v7_cpt_acf_ui_and_routes.go',
    'primitives/admin/v17_quick_bulk_media_users_ui.go',
    'primitives/admin/v18_revisions_comments_settings_ui.go',
    'primitives/admin/v19_general_taxonomies_dashboard_ui.go',
    'primitives/admin/v20_editor_widgets_users_ui.go',
    'primitives/admin/v21_login_media_archives_ui.go',
    'primitives/admin/v22_comments_wxr_feeds_ui.go',
    'primitives/admin/v23_customizer_formats_network_ui.go',
    'primitives/admin/v24_rest_heartbeat_oembed_ui.go',
    'primitives/admin/v25_cron_permalinks_media_ui.go',
    'primitives/admin/v26_synced_sitemaps_recovery_ui.go',
    'primitives/admin/v27_fonts_bindings_moderation_ui.go',
    'primitives/admin/v28_interactivity_navigation_cli_ui.go',
    'primitives/admin/v29_styles_updates_dataviews_ui.go',
    'primitives/admin/v30_overrides_exif_revisions_ui.go',
    'primitives/admin/v31_speculation_plugindeps_restbatch_ui.go',
    'primitives/admin/v32_auth_redirects_menusrest_ui.go',
    'primitives/admin/v33_passkeys_patterns_objcache_ui.go',
    'primitives/admin/v34_sitehealth_restrevs_multisite_ui.go',
    'primitives/admin/v35_blocktypes_spam_wxr_ui.go',
    'primitives/admin/v36_restcrud_mentions_starter_ui.go',
    'primitives/admin/v37_resttypes_blocklock_multisite_ui.go',
    'primitives/admin/v38_mediasizes_metaschema_cronlock_ui.go',
    'primitives/admin/v39_blockhooks_restbatch_netsearch_ui.go',
    'primitives/admin/v40_interactivity_ratelimit_abilities_ui.go',
  ]) {
    const fullGoPath = path.join(repoRoot, goFile);
    if (fs.existsSync(fullGoPath)) {
      const src = fs.readFileSync(fullGoPath, 'utf8');
      assert.equal(/\bstyle=\\"/.test(src), false, `${goFile} must contain zero inline style="..." attributes`);
      assert.equal(/\bon(?:click|change|input|submit|keydown|keyup|load|error)=\\"/.test(src), false, `${goFile} must contain zero inline event handlers`);
    }
  }
}

// Verify V12 Booking & Events Block Studio types
const bookingBlockComposer = new AdminBlockComposerState();
for (const bType of ['booking_wizard', 'scheduling_card', 'events_calendar', 'event_tickets', 'meeting_poll']) {
  const inserted = bookingBlockComposer.insertBlock({ type: bType, attrs: { slug: 'demo' } });
  assert.equal(inserted.type, bType);
}

// Verify OKLCH WCAG 2.2 contrast & $rawgo round-trip preservation in AdminSiteEditorState
assert.ok(computeWCAGContrastRatio('oklch(0.98 0.01 250)', 'oklch(0.18 0.03 250)') >= 12.0);
const fseRoundTrip = AdminSiteEditorState.fromThemeJSON({
  version: 3,
  title: 'Sovereign Studio',
  settings: {
    color: { palette: [{ slug: 'primary', color: 'oklch(0.45 0.18 260)' }] },
  },
  $rawgo: {
    id: 'sovereign-studio',
    parent: 'default-editorial',
    tokens: { dark: { '--raw-bg': '#0b0f19' } },
  },
});
const exportedRawGoThemeJSON = fseRoundTrip.toThemeJSON();
assert.equal(exportedRawGoThemeJSON.$rawgo?.id, 'sovereign-studio');
assert.equal(exportedRawGoThemeJSON.$rawgo?.parent, 'default-editorial');
assert.equal(exportedRawGoThemeJSON.$rawgo?.tokens?.dark?.['--raw-bg'], '#0b0f19');
assert.equal(exportedRawGoThemeJSON.$rawgo?.tokens?.light?.['--raw-primary'], 'oklch(0.45 0.18 260)');

process.stdout.write('@rawgo/frontend/admin (#admin) contracts verified: OK\n');
