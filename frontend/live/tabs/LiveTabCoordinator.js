'use strict';

import { boundedInteger, randomId } from '../shared/safe.js';
import { CrossTabBus } from '../../reactive/data/CrossTabBus.js';
import { signal } from '../../reactive/libs/reactivity.js';

export class LiveTabCoordinator {
  constructor(options = {}) {
    this.channelName = options.channelName || 'rawnode.live.v4';
    this.broadcastOption = options.broadcast;
    this.tabId = options.tabId || readOrCreateTabId();
    this.heartbeatMs = boundedInteger(options.heartbeatMs, 2_000, 250, 60_000);
    this.leaseMs = boundedInteger(options.leaseMs, 7_000, this.heartbeatMs * 2, 5 * 60_000);
    this.claimTtlMs = boundedInteger(options.claimTtlMs, 60_000, 1_000, 24 * 60 * 60_000);
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.peers = new Map();
    this.claims = new Map();
    this.bus = null;
    this.busOff = null;
    this.timer = null;
    this.leaderSignal = signal(true, { global: false });
    this.peerCountSignal = signal(1, { global: false });
    this.started = false;
    this.closed = false;
  }

  start() {
    if (this.started || this.closed) return this;
    this.started = true;
    this.bus = new CrossTabBus(this.channelName, {
      ...(this.broadcastOption !== undefined ? { broadcast: this.broadcastOption } : {}),
    });
    this.busOff = this.bus.on('live-tab', (envelope) => this.receive(envelope));
    this.beat();
    this.timer = setInterval(() => this.beat(), this.heartbeatMs);
    this.timer?.unref?.();
    return this;
  }

  _syncSignals() {
    this.leaderSignal.set(this.leaderId() === this.tabId);
    this.peerCountSignal.set(Math.max(1, this.peers.size));
  }

  beat() {
    const now = Date.now();
    this.peers.set(this.tabId, now + this.leaseMs);
    this.broadcast({ type: 'heartbeat', tabId: this.tabId, expiresAt: now + this.leaseMs });
    this.prune(now);
    this._syncSignals();
    this.diagnostics?.gauge?.('tab_peers', this.peers.size);
    return this.leaderId();
  }

  receive(message) {
    if (!message || message.tabId === this.tabId) return;
    const now = Date.now();
    if (message.type === 'heartbeat') this.peers.set(String(message.tabId), Number(message.expiresAt) || now + this.leaseMs);
    if (message.type === 'claim' && message.operationId) this.claims.set(String(message.operationId), { tabId: String(message.tabId), expiresAt: Number(message.expiresAt) || now + this.claimTtlMs });
    if (message.type === 'release' && message.operationId) this.claims.delete(String(message.operationId));
    if (message.type === 'event') void this.lifecycle?.emit?.('tabs:event', message.payload || {});
    this.prune(now);
    this._syncSignals();
  }

  broadcast(message) {
    const envelope = { ...message, tabId: this.tabId, at: Date.now(), nonce: randomId('tab-message') };
    if (this.bus) {
      this.bus.publish('live-tab', envelope);
    }
    return envelope;
  }

  leaderId() {
    this.prune();
    const ids = Array.from(new Set([this.tabId, ...this.peers.keys()])).sort();
    return ids[0] || this.tabId;
  }

  isLeader() {
    return this.leaderId() === this.tabId;
  }

  claim(operationId, options = {}) {
    const id = String(operationId);
    this.prune();
    const existing = this.claims.get(id);
    if (existing && existing.tabId !== this.tabId && existing.expiresAt > Date.now()) return false;
    const record = { tabId: this.tabId, expiresAt: Date.now() + boundedInteger(options.ttlMs, this.claimTtlMs, 1_000, 24 * 60 * 60_000) };
    this.claims.set(id, record);
    this.broadcast({ type: 'claim', operationId: id, expiresAt: record.expiresAt });
    return true;
  }

  release(operationId) {
    const id = String(operationId);
    const record = this.claims.get(id);
    if (record?.tabId !== this.tabId) return false;
    this.claims.delete(id);
    this.broadcast({ type: 'release', operationId: id });
    return true;
  }

  prune(now = Date.now()) {
    for (const [id, expiresAt] of this.peers) if (expiresAt <= now) this.peers.delete(id);
    for (const [id, claim] of this.claims) if (claim.expiresAt <= now) this.claims.delete(id);
  }

  snapshot() {
    return {
      tabId: this.tabId,
      leaderId: this.leaderId(),
      leader: this.isLeader(),
      peers: Object.fromEntries(this.peers),
      claims: Object.fromEntries(this.claims),
      transport: this.bus?.channel ? 'broadcast-channel' : 'storage',
    };
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    clearInterval(this.timer);
    this.timer = null;
    try { this.busOff?.(); } catch {}
    this.busOff = null;
    try { this.bus?.close?.(); } catch {}
    this.bus = null;
    this.peers.clear();
    this.claims.clear();
    try { this.leaderSignal.dispose?.(); } catch {}
    try { this.peerCountSignal.dispose?.(); } catch {}
  }
}

function readOrCreateTabId() {
  try {
    const key = 'rawnode.live.tabId';
    const existing = sessionStorage.getItem(key);
    if (existing) return existing;
    const value = randomId('tab');
    sessionStorage.setItem(key, value);
    return value;
  } catch {
    return randomId('tab');
  }
}

export default LiveTabCoordinator;
