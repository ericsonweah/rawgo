#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  BookingWizardState,
  VenueSeatSelectionModel,
  computeCollisionLanes,
  coordinateZonedEvent,
  describeRRULEHuman,
  detectVisitorTimeZone,
  formatInstantInZone,
  searchTimeZones,
} from '../booking/index.js';

const tz = detectVisitorTimeZone();
assert.ok(tz && tz.toLowerCase() !== 'local');
assert.ok(searchTimeZones('auckland').includes('Pacific/Auckland'));

// Cross-timezone coordination
const coord = coordinateZonedEvent('2026-06-15', '16:00', 'America/Los_Angeles', 'Pacific/Auckland');
assert.equal(coord.visitorDate, '2026-06-16');
assert.ok(coord.utcISO.startsWith('2026-06-15T23:00:00'));
assert.throws(() => coordinateZonedEvent('2026-06-15', '16:00', 'Local', 'UTC'), RangeError);
assert.ok(formatInstantInZone('2026-12-01T15:00:00Z', 'America/New_York').length > 0);

// Collision lane geometry for overlapping Week Time-Grid items
const laned = computeCollisionLanes([
  { id: 'a', startUTC: '2026-12-01T09:00:00Z', endUTC: '2026-12-01T10:00:00Z' },
  { id: 'b', startUTC: '2026-12-01T09:30:00Z', endUTC: '2026-12-01T10:30:00Z' },
  { id: 'c', startUTC: '2026-12-01T11:00:00Z', endUTC: '2026-12-01T12:00:00Z' },
]);
assert.equal(laned.length, 3);
assert.equal(laned[0].laneIndex, 0);
assert.equal(laned[0].laneCount, 2);
assert.equal(laned[1].laneIndex, 1);
assert.equal(laned[1].laneCount, 2);
assert.equal(laned[2].laneIndex, 0);
assert.equal(laned[2].laneCount, 1);

// RRULE human-readable summary
const rruleDesc = describeRRULEHuman('FREQ=MONTHLY;BYDAY=2TU;UNTIL=20271231T235959Z', ['2026-11-26']);
assert.ok(rruleDesc.includes('2nd Tuesday'));
assert.ok(rruleDesc.includes('Dec 2027'));
assert.ok(rruleDesc.includes('except Nov 26'));

// 3-Step Booking Wizard + Real-Time SSE slot-taken morph
const wiz = new BookingWizardState({
  visitorTimeZone: 'America/New_York',
  slots: [
    { start_utc: '2026-12-01T14:00:00Z', visitor_date: '2026-12-01' },
    { start_utc: '2026-12-01T15:00:00Z', visitor_date: '2026-12-01' },
  ],
});
assert.equal(wiz.step, 1);
wiz.selectService('svc_consult');
assert.equal(wiz.step, 2);
wiz.toggleExtra('ext_scan');
assert.deepEqual(wiz.extraIds, ['ext_scan']);
assert.equal(wiz.selectSlot('2026-12-01T14:00:00Z'), true);
assert.equal(wiz.step, 3);
assert.equal(wiz.applyRealtimeSlotTaken('2026-12-01T14:00:00Z'), true);
assert.equal(wiz.step, 2);
assert.equal(wiz.visibleSlots().length, 1);

// Venue SVG Reserved Seating state
const seatModel = new VenueSeatSelectionModel(
  [
    { id: 'A-1', state: 'available' },
    { id: 'A-2', state: 'sold' },
    { id: 'A-3', state: 'available', accessible: true },
  ],
  { maxSeats: 1 },
);
assert.equal(seatModel.toggleSeat('A-2').ok, false);
assert.equal(seatModel.toggleSeat('A-1').ok, true);
assert.equal(seatModel.toggleSeat('A-3').reason, 'max_exceeded');
assert.equal(seatModel.applyRealtimeSeatStates({ held: ['A-1'] }), true);
assert.deepEqual(seatModel.selectedIds, []);

// Strict CSP source audit on frontend/booking/index.js
const __dirname = path.dirname(fileURLToPath(import.meta.url));
const bookingSrc = fs.readFileSync(path.join(__dirname, '../booking/index.js'), 'utf8');
assert.equal(/\bstyle\s*=\s*["']/.test(bookingSrc), false);
assert.equal(/\.style\./.test(bookingSrc), false);

process.stdout.write('@rawgo/frontend/booking (#booking) contracts verified: OK\n');
