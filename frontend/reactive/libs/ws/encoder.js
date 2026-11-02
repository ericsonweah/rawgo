

'use strict';

// resources/assets/js/reactive/libs/ws/encoder.js
/**
 * encode
 * ------
 * Encodes a JavaScript object into a raw WebSocket packet string.
 *
 * @param {Object} packet - The packet object to encode.
 * @returns {string} The encoded packet string.
 */
export function encode(packet) {
  return JSON.stringify(packet);
}
