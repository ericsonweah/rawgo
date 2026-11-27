
'use strict';

// resources/assets/js/reactive/libs/ws/decoder.js
/**
 * decode
 * ------
 * Decodes a raw WebSocket packet string into a JavaScript object.
 *
 * @param {string} raw - The raw packet string.
 * @returns {Object|null} The decoded packet object, or null if decoding fails.
 */
export function decode(raw) {
  try { return JSON.parse(raw); } catch { return null; }
}
