'use strict';

import { HighlighterInputLimitError } from './errors.js';
import { positiveInteger } from './safe.js';

/** Compact, immutable line-range representation with a Set-compatible surface. */
export class LineRangeSet {
  constructor(intervals = [], options = {}) {
    this.maxRanges = positiveInteger(options.maxRanges, 2_048, 1_000_000, 'maxRanges');
    this.maxSpan = positiveInteger(options.maxSpan, 250_000, 100_000_000, 'maxSpan');
    this.intervals = Object.freeze(normalizeIntervals(intervals, this.maxRanges, this.maxSpan));
    this.size = this.intervals.reduce((sum, [start, end]) => sum + (end - start + 1), 0);
    Object.freeze(this);
  }

  static parse(spec, options = {}) {
    const text = String(spec ?? '').trim();
    if (!text) return null;
    const intervals = [];
    const parts = text.split(',').map((part) => part.trim()).filter(Boolean);
    const maxRanges = positiveInteger(options.maxRanges, 2_048, 1_000_000, 'maxRanges');
    if (parts.length > maxRanges) {
      throw new HighlighterInputLimitError(`Highlight range count exceeds ${maxRanges}.`, {
        code: 'HIGHLIGHTER_LINE_RANGE_COUNT_LIMIT',
        details: { count: parts.length, maxRanges },
      });
    }
    for (const part of parts) {
      const match = /^(\d+)(?:-(\d+))?$/.exec(part);
      if (!match) {
        if (options.strict === true) throw new TypeError(`Invalid line range '${part}'.`);
        continue;
      }
      const left = Number(match[1]);
      const right = match[2] ? Number(match[2]) : left;
      if (!Number.isSafeInteger(left) || !Number.isSafeInteger(right) || left < 1 || right < 1) continue;
      intervals.push([Math.min(left, right), Math.max(left, right)]);
    }
    if (!intervals.length) return new LineRangeSet([], options);
    return new LineRangeSet(intervals, options);
  }

  has(line) {
    const target = Number(line);
    if (!Number.isSafeInteger(target)) return false;
    let low = 0;
    let high = this.intervals.length - 1;
    while (low <= high) {
      const middle = (low + high) >> 1;
      const [start, end] = this.intervals[middle];
      if (target < start) high = middle - 1;
      else if (target > end) low = middle + 1;
      else return true;
    }
    return false;
  }

  shift(offset) {
    const amount = Number(offset) || 0;
    if (!amount) return this;
    return new LineRangeSet(this.intervals.map(([start, end]) => [start + amount, end + amount]), {
      maxRanges: this.maxRanges,
      maxSpan: this.maxSpan,
    });
  }

  toJSON() { return this.intervals.map(([start, end]) => Object.freeze({ start, end })); }
  toString() { return this.intervals.map(([start, end]) => start === end ? `${start}` : `${start}-${end}`).join(','); }

  *[Symbol.iterator]() {
    for (const [start, end] of this.intervals) for (let line = start; line <= end; line++) yield line;
  }
}

function normalizeIntervals(input, maxRanges, maxSpan) {
  const intervals = [];
  for (const value of input || []) {
    const start = Number(Array.isArray(value) ? value[0] : value?.start);
    const end = Number(Array.isArray(value) ? value[1] : value?.end ?? start);
    if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < 1 || end < 1) continue;
    intervals.push([Math.min(start, end), Math.max(start, end)]);
  }
  intervals.sort((left, right) => left[0] - right[0] || left[1] - right[1]);
  const merged = [];
  for (const current of intervals) {
    const previous = merged[merged.length - 1];
    if (previous && current[0] <= previous[1] + 1) previous[1] = Math.max(previous[1], current[1]);
    else merged.push([...current]);
    if (merged.length > maxRanges) {
      throw new HighlighterInputLimitError(`Highlight range count exceeds ${maxRanges}.`, {
        code: 'HIGHLIGHTER_LINE_RANGE_COUNT_LIMIT', details: { maxRanges },
      });
    }
  }
  const span = merged.reduce((sum, [start, end]) => sum + (end - start + 1), 0);
  if (span > maxSpan) {
    throw new HighlighterInputLimitError(`Highlighted line span exceeds ${maxSpan}.`, {
      code: 'HIGHLIGHTER_LINE_RANGE_SPAN_LIMIT', details: { span, maxSpan },
    });
  }
  return merged.map((range) => Object.freeze(range));
}

export default LineRangeSet;
