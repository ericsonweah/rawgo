// resources/assets/js/live/protocol/LiveProtocolClient.js
'use strict';

export const LIVE_CLIENT_PROTOCOL_VERSION = 3;
export const LIVE_CLIENT_SUPPORTED_VERSIONS = Object.freeze([3, 2, 1]);
export const LIVE_CLIENT_CAPABILITIES = Object.freeze([
  'version-negotiation',
  'capability-negotiation',
  'delivery-states',
  'idempotent-actions',
  'action-status',
  'ordered-actions',
  'stale-revision-detection',
  'resume',
  'cancellation',
  'legacy-tuples',
  'signed-snapshots',
  'browser-control-plane',
  'ownership-aware-patches',
  'reactive-local-state',
  'safe-browser-commands',
  'action-batching',
  'streaming-collections',
  'optimistic-transactions',
  'offline-reconciliation',
  'multi-tab-coordination',
  'live-forms',
  'schema-forms',
  'live-streams',
  'http-action-fallback',
  'live-uploads',
]);

export const LIVE_CLIENT_PACKET = Object.freeze({
  HELLO: 'live:hello',
  HELLO_ACK: 'live:hello_ack',
  RESUME: 'live:resume',
  RESUME_RESULT: 'live:resume_result',
  ACTION: 'live_action',
  BATCH: 'live_batch',
  STREAM: 'live:stream',
  ACK: 'ack',
  LIVE_RESPONSE: 'live_response',
});

export const LIVE_CLIENT_DELIVERY_STATE = Object.freeze({
  NOT_ADMITTED: 'notAdmitted',
  QUEUED: 'queued',
  SENT: 'sent',
  WRITTEN: 'written',
  POSSIBLY_EXECUTED: 'possiblyExecuted',
  ACCEPTED: 'accepted',
  ACKNOWLEDGED: 'acknowledged',
  REJECTED: 'rejected',
  SUPERSEDED: 'superseded',
  CANCELLED: 'cancelled',
  OUTCOME_UNKNOWN: 'outcomeUnknown',
});

export function createOperationId(prefix = 'op') {
  const uuid = globalThis.crypto?.randomUUID?.();
  if (uuid) return `${prefix}:${tabIdentity()}:${uuid}`;
  const bytes = new Uint8Array(16);
  globalThis.crypto?.getRandomValues?.(bytes);
  const random = bytes.some(Boolean)
    ? Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('')
    : `${Date.now().toString(36)}${Math.random().toString(36).slice(2)}`;
  return `${prefix}:${tabIdentity()}:${random}`;
}

export function helloPayload(options = {}) {
  return {
    protocolVersion: LIVE_CLIENT_PROTOCOL_VERSION,
    supportedVersions: LIVE_CLIENT_SUPPORTED_VERSIONS,
    capabilities: LIVE_CLIENT_CAPABILITIES,
    client: 'rawnode-live-browser',
    clientVersion: options.clientVersion || '4.0.0',
    resumeToken: options.resumeToken || null,
    lastClientSequence: Number(options.lastClientSequence || 0),
    pendingOperationIds: Array.isArray(options.pendingOperationIds)
      ? options.pendingOperationIds.slice(0, 512).map(String)
      : [],
  };
}

export function normalizeLiveInbound(packet) {
  if (Array.isArray(packet)) {
    if (typeof packet[0] !== 'string') return null;
    return { name: packet[0], data: packet[1], protocolVersion: 1 };
  }
  if (!packet || typeof packet !== 'object') return null;
  const name = String(packet.type || packet.event || packet.name || packet.n || '');
  if (!name) return null;
  return {
    name,
    data: Object.prototype.hasOwnProperty.call(packet, 'payload') ? packet.payload : packet.data ?? packet.d ?? null,
    protocolVersion: Number(packet.protocolVersion || packet.v || 3),
    id: packet.id || null,
    meta: packet.meta || null,
  };
}

export function tabIdentity() {
  const key = 'rawnode.live.tabId';
  try {
    let value = sessionStorage.getItem(key);
    if (!value) {
      value = globalThis.crypto?.randomUUID?.() || `tab-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
      sessionStorage.setItem(key, value);
    }
    return value.replace(/[^A-Za-z0-9_-]/g, '').slice(0, 64) || 'tab';
  } catch {
    return 'tab';
  }
}
