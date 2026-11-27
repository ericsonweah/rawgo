
'use strict';

import { byteLength, createId } from '../internal/utils.js';

export const LIVE_PROTOCOL_VERSION = 2;
export function createLiveEnvelope(type, payload = null, options = {}) {
  const envelope = { version: options.version || LIVE_PROTOCOL_VERSION, id: options.id || createId('live'), type: String(type), componentId: options.componentId || null, generation: options.generation ?? null, sequence: options.sequence ?? null, ackId: options.ackId || null, timestamp: Date.now(), traceId: options.traceId || null, payload };
  if (options.maxBytes && byteLength(envelope) > options.maxBytes) throw new Error('Live envelope exceeds configured byte limit.');
  return envelope;
}
export function validateLiveEnvelope(value, options = {}) {
  if (!value || typeof value !== 'object' || typeof value.type !== 'string') return false;
  if (value.version != null && options.versions && !options.versions.includes(value.version)) return false;
  if (options.maxBytes && byteLength(value) > options.maxBytes) return false;
  return true;
}
export function encodeLiveEnvelope(value) { return JSON.stringify(value); }
export function decodeLiveEnvelope(value, options = {}) { const parsed = typeof value === 'string' ? JSON.parse(value) : value instanceof ArrayBuffer || ArrayBuffer.isView(value) ? JSON.parse(new TextDecoder().decode(value)) : value; if (!validateLiveEnvelope(parsed, options)) throw new Error('Invalid Live protocol envelope.'); return parsed; }
