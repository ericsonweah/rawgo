'use strict';

/**
 * RawGo Booking, Appointments, Calendars & Events OS Isomorphic & Browser Runtime (`@rawgo/frontend/booking`)
 * Zero external dependencies. Strict CSP compliant (class/data/aria transitions only, zero inline CSS or event attributes).
 * Progressive enhancement for 3-step Booking Wizards, Multi-View Calendars,
 * Pure-SVG Venue Seating Pickers, Meeting Polls, and Door Check-In Desks.
 */

export const COMMON_IANA_TIMEZONES = Object.freeze([
  'UTC',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'America/Phoenix',
  'America/Toronto',
  'America/Vancouver',
  'America/Sao_Paulo',
  'Europe/London',
  'Europe/Dublin',
  'Europe/Paris',
  'Europe/Berlin',
  'Europe/Madrid',
  'Europe/Rome',
  'Europe/Amsterdam',
  'Europe/Zurich',
  'Europe/Stockholm',
  'Africa/Lagos',
  'Africa/Nairobi',
  'Africa/Johannesburg',
  'Africa/Cairo',
  'Asia/Dubai',
  'Asia/Kolkata',
  'Asia/Singapore',
  'Asia/Hong_Kong',
  'Asia/Tokyo',
  'Asia/Seoul',
  'Australia/Sydney',
  'Australia/Melbourne',
  'Pacific/Auckland',
  'Pacific/Honolulu',
]);

/**
 * Detects the visitor's authoritative IANA timezone, falling back safely to "UTC" (never "Local").
 */
export function detectVisitorTimeZone() {
  try {
    const resolved = Intl.DateTimeFormat().resolvedOptions()?.timeZone;
    if (resolved && String(resolved).toLowerCase() !== 'local') {
      return String(resolved);
    }
  } catch {
    // Ignore environments without Intl
  }
  return 'UTC';
}

/**
 * Searches supported IANA timezones (using Intl.supportedValuesOf('timeZone') when available).
 */
export function searchTimeZones(query = '') {
  let pool = COMMON_IANA_TIMEZONES;
  if (typeof Intl !== 'undefined' && typeof Intl.supportedValuesOf === 'function') {
    try {
      const sup = Intl.supportedValuesOf('timeZone');
      if (Array.isArray(sup) && sup.length > 0) {
        pool = sup;
      }
    } catch {
      // Fallback to curated list
    }
  }
  const q = String(query || '').trim().toLowerCase();
  if (!q) return [...pool];
  return pool.filter((tz) => tz.toLowerCase().includes(q));
}

/**
 * Coordinates a global event across IANA timezones.
 * Uses native Temporal.ZonedDateTime when available (supporting 'compatible' | 'reject' DST disambiguation)
 * and falls back cleanly to pure-JS Date + Intl.DateTimeFormat without loading external polyfills.
 */
export function coordinateZonedEvent(
  dateStr,
  timeStr,
  hostTimeZone,
  visitorTimeZone,
  { locale = 'en-US', disambiguation = 'compatible' } = {},
) {
  const hostTZ = String(hostTimeZone || '').trim();
  const visTZ = String(visitorTimeZone || 'UTC').trim();
  if (!hostTZ || hostTZ.toLowerCase() === 'local' || !visTZ || visTZ.toLowerCase() === 'local') {
    throw new RangeError('Authoritative IANA timeZone required ("Local" is forbidden)');
  }

  if (typeof globalThis.Temporal !== 'undefined' && globalThis.Temporal?.ZonedDateTime) {
    const inputStr = `${dateStr}T${timeStr}[${hostTZ}]`;
    let hasDSTConflict = false;
    if (disambiguation !== 'reject') {
      try {
        globalThis.Temporal.ZonedDateTime.from(inputStr, { disambiguation: 'reject' });
      } catch (err) {
        if (err instanceof RangeError) {
          hasDSTConflict = true;
        }
      }
    }
    const hostZDT = globalThis.Temporal.ZonedDateTime.from(inputStr, { disambiguation });
    const visitorZDT = hostZDT.withTimeZone(visTZ);
    return {
      epochMilliseconds: hostZDT.epochMilliseconds,
      utcISO: hostZDT.toInstant().toString(),
      hostFormatted: hostZDT.toLocaleString(locale, { hour: 'numeric', minute: '2-digit' }),
      visitorFormatted: visitorZDT.toLocaleString(locale, { hour: 'numeric', minute: '2-digit' }),
      visitorDate: visitorZDT.toPlainDate().toString(),
      hasDSTConflict,
    };
  }

  // Pure-JS Intl.DateTimeFormat fallback for environments without native Temporal
  const [y, m, d] = String(dateStr).split('-').map(Number);
  const [hh, mm] = String(timeStr).split(':').map(Number);
  const approxUTC = Date.UTC(y, (m || 1) - 1, d || 1, hh || 0, mm || 0, 0);
  const getPartsInZone = (ms, tz) => {
    const dtf = new Intl.DateTimeFormat('en-CA', {
      timeZone: tz,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    });
    const map = {};
    for (const p of dtf.formatToParts(new Date(ms))) {
      map[p.type] = p.value;
    }
    return Date.UTC(
      Number(map.year),
      Number(map.month) - 1,
      Number(map.day),
      Number(map.hour),
      Number(map.minute),
      0,
    );
  };
  const offset1 = getPartsInZone(approxUTC, hostTZ) - approxUTC;
  let candidateUTC = approxUTC - offset1;
  const offset2 = getPartsInZone(candidateUTC, hostTZ) - candidateUTC;
  if (offset2 !== offset1) {
    if (disambiguation === 'reject') {
      throw new RangeError('Wall-clock time falls in a DST transition gap or fold');
    }
    candidateUTC = approxUTC - offset1;
  }

  const inst = new Date(candidateUTC);
  const timeFmtHost = new Intl.DateTimeFormat(locale, {
    timeZone: hostTZ,
    hour: 'numeric',
    minute: '2-digit',
  });
  const timeFmtVis = new Intl.DateTimeFormat(locale, {
    timeZone: visTZ,
    hour: 'numeric',
    minute: '2-digit',
  });
  const dateFmtVis = new Intl.DateTimeFormat('en-CA', {
    timeZone: visTZ,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  });

  return {
    epochMilliseconds: candidateUTC,
    utcISO: inst.toISOString(),
    hostFormatted: timeFmtHost.format(inst),
    visitorFormatted: timeFmtVis.format(inst),
    visitorDate: dateFmtVis.format(inst),
    hasDSTConflict: offset1 !== offset2,
  };
}

/**
 * Formats an authoritative UTC ISO-8601 instant into a target IANA timezone.
 */
export function formatInstantInZone(utcISO, timeZone = 'UTC', locale = 'en-US') {
  const inst = new Date(utcISO);
  if (Number.isNaN(inst.getTime())) return '';
  const tz = !timeZone || String(timeZone).toLowerCase() === 'local' ? 'UTC' : timeZone;
  return new Intl.DateTimeFormat(locale, {
    timeZone: tz,
    weekday: 'short',
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  }).format(inst);
}

/**
 * Computes crisp non-overlapping collision lanes for overlapping Week/Day Time-Grid calendar items.
 * Returns cloned items annotated with `laneIndex` (0..k-1) and `laneCount` (k).
 */
export function computeCollisionLanes(items = []) {
  const sorted = (Array.isArray(items) ? items : [])
    .map((it) => ({
      ...it,
      _startMs: new Date(it.startUTC || it.start_utc || 0).getTime(),
      _endMs: new Date(it.endUTC || it.end_utc || 0).getTime(),
    }))
    .filter((it) => Number.isFinite(it._startMs) && Number.isFinite(it._endMs) && it._endMs > it._startMs)
    .sort((a, b) => a._startMs - b._startMs || b._endMs - a._endMs);

  const out = [];
  let cluster = [];
  let clusterMaxEnd = -Infinity;

  const flushCluster = () => {
    if (cluster.length === 0) return;
    const laneEnds = [];
    for (const ev of cluster) {
      let placed = -1;
      for (let l = 0; l < laneEnds.length; l++) {
        if (laneEnds[l] <= ev._startMs) {
          placed = l;
          laneEnds[l] = ev._endMs;
          break;
        }
      }
      if (placed < 0) {
        placed = laneEnds.length;
        laneEnds.push(ev._endMs);
      }
      ev.laneIndex = placed;
    }
    const totalLanes = Math.max(1, laneEnds.length);
    for (const ev of cluster) {
      ev.laneCount = totalLanes;
      delete ev._startMs;
      delete ev._endMs;
      out.push(ev);
    }
    cluster = [];
    clusterMaxEnd = -Infinity;
  };

  for (const ev of sorted) {
    if (cluster.length > 0 && ev._startMs >= clusterMaxEnd) {
      flushCluster();
    }
    cluster.push(ev);
    if (ev._endMs > clusterMaxEnd) {
      clusterMaxEnd = ev._endMs;
    }
  }
  flushCluster();
  return out;
}

const WEEKDAY_LABELS = {
  SU: 'Sunday',
  MO: 'Monday',
  TU: 'Tuesday',
  WE: 'Wednesday',
  TH: 'Thursday',
  FR: 'Friday',
  SA: 'Saturday',
};

function ordinalWord(n) {
  const num = Number(n);
  if (num === -1) return 'last';
  if (num < 0) return `${Math.abs(num)}th-to-last`;
  const rem100 = num % 100;
  if (rem100 >= 11 && rem100 <= 13) return `${num}th`;
  switch (num % 10) {
    case 1:
      return `${num}st`;
    case 2:
      return `${num}nd`;
    case 3:
      return `${num}rd`;
    default:
      return `${num}th`;
  }
}

/**
 * Generates a human-readable summary of an RFC 5545 RRULE + EXDATE list,
 * e.g. "Every 2nd Tuesday until Dec 2027, except Nov 26".
 */
export function describeRRULEHuman(rruleStr = '', exDates = []) {
  const clean = String(rruleStr || '').trim().replace(/^RRULE:/i, '');
  if (!clean) return 'Single occurrence (does not repeat)';
  const kv = {};
  for (const part of clean.split(';')) {
    const [k, v] = part.split('=');
    if (k && v) kv[k.trim().toUpperCase()] = v.trim();
  }
  const freq = (kv.FREQ || '').toUpperCase();
  const interval = Math.max(1, Number(kv.INTERVAL || 1));
  const byDay = kv.BYDAY ? kv.BYDAY.split(',').map((s) => s.trim().toUpperCase()) : [];

  let desc = 'Every ';
  if (freq === 'DAILY') {
    desc += interval > 1 ? `${interval} days` : 'day';
  } else if (freq === 'WEEKLY') {
    if (interval > 1) desc += `${interval} weeks`;
    else if (byDay.length === 0) desc += 'week';
    if (byDay.length > 0) {
      if (interval > 1) desc += ' on ';
      desc += byDay.map((tok) => WEEKDAY_LABELS[tok.slice(-2)] || tok).join(', ');
    }
  } else if (freq === 'MONTHLY') {
    if (interval > 1) desc += `${interval} months on `;
    if (byDay.length > 0) {
      desc += byDay
        .map((tok) => {
          const day = WEEKDAY_LABELS[tok.slice(-2)] || tok;
          const ord = tok.slice(0, -2) || kv.BYSETPOS || '';
          return ord ? `${ordinalWord(ord)} ${day}` : day;
        })
        .join(', ');
    } else if (kv.BYMONTHDAY) {
      desc += `month on the ${kv.BYMONTHDAY
        .split(',')
        .map((d) => ordinalWord(d))
        .join(', ')}`;
    } else if (interval === 1) {
      desc += 'month';
    }
  } else if (freq === 'YEARLY') {
    desc += interval > 1 ? `${interval} years` : 'year';
  } else {
    return clean;
  }

  if (kv.UNTIL) {
    const m = /^(\d{4})(\d{2})(\d{2})/.exec(kv.UNTIL);
    if (m) {
      const dt = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])));
      desc += ` until ${new Intl.DateTimeFormat('en-US', { month: 'short', year: 'numeric', timeZone: 'UTC' }).format(dt)}`;
    }
  } else if (kv.COUNT) {
    desc += ` (${kv.COUNT} occurrences)`;
  }

  if (Array.isArray(exDates) && exDates.length > 0) {
    const formatted = exDates
      .map((ex) => {
        const d = new Date(String(ex).includes('T') ? ex : `${ex}T00:00:00Z`);
        if (Number.isNaN(d.getTime())) return String(ex);
        return new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', timeZone: 'UTC' }).format(d);
      })
      .filter(Boolean);
    if (formatted.length > 0) {
      desc += `, except ${formatted.join(', ')}`;
    }
  }
  return desc;
}

/**
 * 3-Step Progressive Calendly++ Booking Wizard State Machine.
 */
export class BookingWizardState {
  #step = 1;
  #serviceId = '';
  #extraIds = new Set();
  #visitorTimeZone;
  #selectedDate = '';
  #selectedSlotUTC = '';
  #availableSlots = [];
  #takenSlots = new Set();
  #presentationMode = 'inline';

  constructor({
    serviceId = '',
    visitorTimeZone = detectVisitorTimeZone(),
    slots = [],
    presentationMode = 'inline',
  } = {}) {
    this.#serviceId = String(serviceId || '');
    this.#visitorTimeZone = String(visitorTimeZone || 'UTC');
    this.#availableSlots = Array.isArray(slots) ? structuredClone(slots) : [];
    this.#presentationMode = ['inline', 'modal', 'fab'].includes(presentationMode)
      ? presentationMode
      : 'inline';
    if (this.#serviceId) {
      this.#step = 2;
    }
  }

  get step() {
    return this.#step;
  }
  get serviceId() {
    return this.#serviceId;
  }
  get extraIds() {
    return [...this.#extraIds];
  }
  get visitorTimeZone() {
    return this.#visitorTimeZone;
  }
  get selectedDate() {
    return this.#selectedDate;
  }
  get selectedSlotUTC() {
    return this.#selectedSlotUTC;
  }
  get presentationMode() {
    return this.#presentationMode;
  }

  selectService(serviceId) {
    this.#serviceId = String(serviceId || '').trim();
    if (this.#serviceId) this.#step = 2;
    return this.#step;
  }

  toggleExtra(extraId) {
    const key = String(extraId || '').trim();
    if (!key) return false;
    if (this.#extraIds.has(key)) {
      this.#extraIds.delete(key);
      return false;
    }
    this.#extraIds.add(key);
    return true;
  }

  setVisitorTimeZone(tz) {
    const clean = String(tz || '').trim();
    if (!clean || clean.toLowerCase() === 'local') {
      throw new RangeError('Authoritative IANA timezone required');
    }
    this.#visitorTimeZone = clean;
  }

  setSlots(slots = []) {
    this.#availableSlots = Array.isArray(slots) ? structuredClone(slots) : [];
  }

  visibleSlots() {
    return this.#availableSlots.filter((s) => {
      const utc = s.start_utc || s.startUTC;
      if (this.#takenSlots.has(utc)) return false;
      if (this.#selectedDate && s.visitor_date && s.visitor_date !== this.#selectedDate) return false;
      return true;
    });
  }

  selectDate(dateYMD) {
    this.#selectedDate = String(dateYMD || '').trim();
  }

  selectSlot(startUTC) {
    const key = String(startUTC || '').trim();
    if (!key || this.#takenSlots.has(key)) return false;
    this.#selectedSlotUTC = key;
    this.#step = 3;
    return true;
  }

  goToStep(stepNum) {
    const n = Number(stepNum);
    if (n >= 1 && n <= 3) {
      this.#step = n;
    }
    return this.#step;
  }

  applyRealtimeSlotTaken(startUTC) {
    const key = String(startUTC || '').trim();
    if (!key) return false;
    this.#takenSlots.add(key);
    if (this.#selectedSlotUTC === key) {
      this.#selectedSlotUTC = '';
      if (this.#step === 3) this.#step = 2;
      return true;
    }
    return false;
  }
}

/**
 * Interactive SVG Venue Reserved Seating & Accessible List Selector State.
 */
export class VenueSeatSelectionModel {
  #seats = new Map();
  #selected = new Set();
  #maxSeats;

  constructor(seats = [], { maxSeats = 8 } = {}) {
    this.#maxSeats = Math.max(1, Number(maxSeats) || 8);
    for (const s of Array.isArray(seats) ? seats : []) {
      if (s && s.id) {
        this.#seats.set(String(s.id), {
          id: String(s.id),
          state: String(s.state || 'available'),
          accessible: Boolean(s.accessible),
          tierId: String(s.tierId || s.tier_id || ''),
          label: String(s.label || s.id),
        });
      }
    }
  }

  get selectedIds() {
    return [...this.#selected];
  }

  toggleSeat(seatId) {
    const id = String(seatId || '').trim();
    const seat = this.#seats.get(id);
    if (!seat || seat.state === 'sold' || seat.state === 'held') {
      return { ok: false, reason: 'unavailable', selected: this.selectedIds };
    }
    if (this.#selected.has(id)) {
      this.#selected.delete(id);
      return { ok: true, checked: false, selected: this.selectedIds };
    }
    if (this.#selected.size >= this.#maxSeats) {
      return { ok: false, reason: 'max_exceeded', selected: this.selectedIds };
    }
    this.#selected.add(id);
    return { ok: true, checked: true, selected: this.selectedIds };
  }

  applyRealtimeSeatStates({ held = [], sold = [] } = {}) {
    const heldSet = new Set(held.map(String));
    const soldSet = new Set(sold.map(String));
    let evicted = false;
    for (const [id, seat] of this.#seats.entries()) {
      if (soldSet.has(id)) {
        seat.state = 'sold';
        if (this.#selected.delete(id)) evicted = true;
      } else if (heldSet.has(id)) {
        seat.state = 'held';
        if (this.#selected.delete(id)) evicted = true;
      } else {
        seat.state = 'available';
      }
    }
    return evicted;
  }
}

/**
 * Edge-based 2D Roving Tabindex Spatial Navigation for composite calendar grids, slot matrices, and SVG seating maps.
 * Preserves native boundary viewport scrolling when no candidate exists in the pressed direction.
 */
export function bindSpatialRovingFocus(container, itemSelector) {
  if (!container || container.dataset?.rgSpatialBound === '1') return;
  if (container.dataset) container.dataset.rgSpatialBound = '1';

  container.addEventListener('keydown', (ev) => {
    if (ev.defaultPrevented || ev.altKey || ev.ctrlKey || ev.metaKey || ev.shiftKey) return;
    const dirMap = {
      ArrowRight: 'right',
      ArrowLeft: 'left',
      ArrowDown: 'down',
      ArrowUp: 'up',
    };
    const dir = dirMap[ev.key];
    if (!dir) return;

    const target = ev.composedPath ? ev.composedPath()[0] : ev.target;
    if (!target || typeof target.matches !== 'function') return;
    if (target.matches(':read-write, select, input[type="range"], [role="slider"]')) return;
    if (!target.matches(itemSelector)) return;

    const candidates = Array.from(container.querySelectorAll(itemSelector)).filter((el) => {
      if (el.disabled || el.getAttribute('aria-disabled') === 'true') return false;
      if (typeof el.checkVisibility === 'function') return el.checkVisibility();
      return !el.hidden;
    });
    if (!candidates.includes(target)) return;

    const curRect = target.getBoundingClientRect();
    const curCx = (curRect.left + curRect.right) / 2;
    const curCy = (curRect.top + curRect.bottom) / 2;
    const tol = 2;

    const overlapping = [];
    const fallback = [];

    for (const cand of candidates) {
      if (cand === target) continue;
      const r = cand.getBoundingClientRect();
      if (r.width === 0 && r.height === 0) continue;

      let gap = -1;
      let perpOverlap = false;
      let perpOffset = 0;

      if (dir === 'right' && r.left >= curRect.right - tol) {
        gap = Math.max(0, r.left - curRect.right);
        perpOverlap = r.bottom > curRect.top && r.top < curRect.bottom;
        perpOffset = Math.abs((r.top + r.bottom) / 2 - curCy);
      } else if (dir === 'left' && r.right <= curRect.left + tol) {
        gap = Math.max(0, curRect.left - r.right);
        perpOverlap = r.bottom > curRect.top && r.top < curRect.bottom;
        perpOffset = Math.abs((r.top + r.bottom) / 2 - curCy);
      } else if (dir === 'down' && r.top >= curRect.bottom - tol) {
        gap = Math.max(0, r.top - curRect.bottom);
        perpOverlap = r.right > curRect.left && r.left < curRect.right;
        perpOffset = Math.abs((r.left + r.right) / 2 - curCx);
      } else if (dir === 'up' && r.bottom <= curRect.top + tol) {
        gap = Math.max(0, curRect.top - r.bottom);
        perpOverlap = r.right > curRect.left && r.left < curRect.right;
        perpOffset = Math.abs((r.left + r.right) / 2 - curCx);
      } else {
        continue;
      }

      if (perpOverlap) {
        overlapping.push({ cand, gap, perpOffset });
      } else {
        fallback.push({ cand, score: gap + 2.5 * perpOffset });
      }
    }

    let nextEl = null;
    if (overlapping.length > 0) {
      overlapping.sort((a, b) => a.gap - b.gap || a.perpOffset - b.perpOffset);
      nextEl = overlapping[0].cand;
    } else if (fallback.length > 0) {
      fallback.sort((a, b) => a.score - b.score);
      nextEl = fallback[0].cand;
    }

    // Do NOT call preventDefault() when no candidate exists so native boundary viewport scrolling works!
    if (!nextEl) return;

    ev.preventDefault();
    for (const c of candidates) {
      c.setAttribute('tabindex', c === nextEl ? '0' : '-1');
    }
    nextEl.focus();
    if (typeof nextEl.scrollIntoView === 'function') {
      nextEl.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }
  });
}

/**
 * Progressive DOM enhancement for public Booking Wizards, `<dialog>` Modals, SVG Venue Seating Maps,
 * Accessible Tablists, and Live SSE capacity updates.
 */
export function mountRawGoBookingWidgets(root = typeof document !== 'undefined' ? document : null) {
  if (!root || typeof root.querySelectorAll !== 'function') return;

  const supportsClosedBy =
    typeof HTMLDialogElement !== 'undefined' && 'closedBy' in HTMLDialogElement.prototype;

  for (const dlg of root.querySelectorAll('dialog[data-rg-booking-dialog]')) {
    if (dlg.dataset.rgBound === '1') continue;
    dlg.dataset.rgBound = '1';
    dlg.addEventListener('close', () => {
      dlg.returnValue = '';
    });
    if (!supportsClosedBy && dlg.getAttribute('closedby') === 'any') {
      let pressedOutside = false;
      const isOutside = (e) => {
        const r = dlg.getBoundingClientRect();
        return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
      };
      dlg.addEventListener('pointerdown', (e) => {
        pressedOutside = isOutside(e);
      });
      dlg.addEventListener('pointerup', (e) => {
        if (pressedOutside && isOutside(e)) dlg.close();
        pressedOutside = false;
      });
    }
  }

  for (const opener of root.querySelectorAll('[data-rg-open-booking-modal]')) {
    if (opener.dataset.rgBound === '1') continue;
    opener.dataset.rgBound = '1';
    opener.addEventListener('click', () => {
      const dlg = root.getElementById
        ? root.getElementById(opener.dataset.rgOpenBookingModal)
        : document.getElementById(opener.dataset.rgOpenBookingModal);
      if (dlg && typeof dlg.showModal === 'function' && !dlg.open) {
        dlg.showModal();
      }
    });
  }

  // Auto-populate visitor timezone inputs when marked with data-rg-auto-tz
  const detectedTZ = detectVisitorTimeZone();
  for (const tzInput of root.querySelectorAll('[data-rg-auto-tz="true"]')) {
    if (!tzInput.value || tzInput.value === 'UTC') {
      tzInput.value = detectedTZ;
    }
  }

  // Spatial arrow-key navigation on slot grids and SVG seat maps
  for (const grid of root.querySelectorAll('[data-rg-slot-grid]')) {
    bindSpatialRovingFocus(grid, '[data-rg-slot-pill]');
  }
  for (const seatSvg of root.querySelectorAll('.rg-seating-svg')) {
    bindSpatialRovingFocus(seatSvg, '.rg-seat-node');
    if (seatSvg.dataset.rgSeatClickBound !== '1') {
      seatSvg.dataset.rgSeatClickBound = '1';
      const hiddenCsv = seatSvg.closest('form')?.querySelector('input[name="seat_ids"]');
      const syncSelected = () => {
        const chosen = Array.from(seatSvg.querySelectorAll('.rg-seat-node[aria-checked="true"]'))
          .map((n) => n.dataset.rgSeatId)
          .filter(Boolean);
        if (hiddenCsv) hiddenCsv.value = chosen.join(',');
      };
      const toggleNode = (node) => {
        if (!node || node.getAttribute('aria-disabled') === 'true') return;
        const next = node.getAttribute('aria-checked') !== 'true';
        node.setAttribute('aria-checked', String(next));
        node.classList.toggle('is-selected', next);
        syncSelected();
      };
      seatSvg.addEventListener('click', (ev) => {
        const node = ev.target.closest?.('.rg-seat-node');
        if (node) toggleNode(node);
      });
      seatSvg.addEventListener('keydown', (ev) => {
        if (ev.key === ' ' || ev.key === 'Enter') {
          const node = ev.target.closest?.('.rg-seat-node');
          if (node) {
            ev.preventDefault();
            toggleNode(node);
          }
        }
      });
    }
  }
}
