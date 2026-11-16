#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import {
  AdminBlockComposerState,
  AdminBulkSelectionModel,
  AdminCommandPaletteController,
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

process.stdout.write('@rawgo/frontend/admin (#admin) contracts verified: OK\n');
