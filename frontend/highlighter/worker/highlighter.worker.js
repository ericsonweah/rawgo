'use strict';

import { highlightDetailed, parseHighlightLines } from '../engine.js';
import { serializeHighlighterError } from '../core/errors.js';

self.addEventListener('message', (event) => {
  const message = event.data || {};
  if (message.type !== 'highlight' || !message.id) return;
  try {
    const options = { ...(message.options || {}), includeTokens: false };
    if (typeof options.highlightLines === 'string') {
      options.highlightLines = parseHighlightLines(options.highlightLines, options.lineRangeOptions || {});
    }
    if (options.lineStates && typeof options.lineStates === 'object') {
      options.lineStates = Object.fromEntries(Object.entries(options.lineStates).map(([key, value]) => [key, typeof value === 'string' && value ? parseHighlightLines(value, options.lineRangeOptions || {}) : null]));
    }
    const result = highlightDetailed(message.source || '', message.language || 'rawpress', options);
    self.postMessage({ type: 'highlight:result', id: message.id, ok: true, result });
  } catch (error) {
    self.postMessage({ type: 'highlight:result', id: message.id, ok: false, error: serializeHighlighterError(error) });
  }
});
