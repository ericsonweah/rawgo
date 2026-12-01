'use strict';

import { revivePortableState } from './PortableValues.js';

/**
 * RawGo 5-Tier State Precedence Contract (A–E):
 *
 *   Tier A (server_authoritative): Committed server state with monotonic revision.
 *     Always wins over stale optimistic mutations and derived caches once revision >= mutation baseRevision.
 *   Tier B (optimistic_pending): In-flight client mutation awaiting server acknowledgement or rejection.
 *     Temporarily overlays Tier A for display until committed (ack) or rolled back (nack/error).
 *   Tier C (local_draft): Uncommitted user form/input draft on a focused or dirty field.
 *     Preserved across background Tier A realtime pushes unless explicitly reset or submitted!
 *   Tier D (ephemeral_ui): Purely client-local UI state (dropdown open, active tab, modal visibility).
 *     Never overwritten by server state snapshots unless key is explicitly server-controlled.
 *   Tier E (derived_cache): Computed/memoized projections derived deterministically from effective state.
 *     Recomputed whenever Tier A, B, C, or D changes.
 */
export const STATE_TIERS = Object.freeze({
  SERVER_AUTHORITATIVE: 'A_SERVER_AUTHORITATIVE',
  OPTIMISTIC_PENDING: 'B_OPTIMISTIC_PENDING',
  LOCAL_DRAFT: 'C_LOCAL_DRAFT',
  EPHEMERAL_UI: 'D_EPHEMERAL_UI',
  DERIVED_CACHE: 'E_DERIVED_CACHE',
});

export class StatePrecedenceCoordinator {
  constructor({ initialServerState = {}, revision = 0, derivations = null } = {}) {
    this.serverRevision = Number(revision) || 0;
    const rev = revivePortableState(initialServerState);
    this.tierA = rev && typeof rev === 'object' ? rev : {};
    this.tierB = new Map(); // mutationId -> { baseRevision, patch }
    this.tierC = new Map(); // fieldKey -> draftValue
    this.tierD = new Map(); // uiKey -> ephemeralValue
    this.derivations = new Map();
    if (derivations && typeof derivations === 'object') {
      for (const k in derivations) {
        if (Object.prototype.hasOwnProperty.call(derivations, k)) {
          this.derivations.set(k, derivations[k]);
        }
      }
    }
    this.tierECache = new Map();
    this._dirty = true;
    this._cachedEffective = null;
  }

  /**
   * Applies an authoritative server snapshot/patch at `revision`.
   * Rejects stale out-of-order snapshots (`revision < this.serverRevision`).
   * Clears any Tier B optimistic mutations subsumed by `ackMutationId` or `baseRevision < revision`,
   * while preserving uncommitted Tier C local input drafts and Tier D ephemeral UI state!
   */
  applyServerState(patchOrSnapshot, { revision, ackMutationId = null, replace = false } = {}) {
    const rev = Number(revision);
    if (Number.isFinite(rev) && rev < this.serverRevision) {
      return { applied: false, reason: 'stale_revision', serverRevision: this.serverRevision };
    }
    if (Number.isFinite(rev)) {
      this.serverRevision = rev;
    }
    const revived = revivePortableState(patchOrSnapshot) || {};
    if (replace) {
      this.tierA = revived;
    } else {
      Object.assign(this.tierA, revived);
    }
    if (this.tierB.size > 0) {
      if (ackMutationId && this.tierB.has(ackMutationId)) {
        this.tierB.delete(ackMutationId);
      }
      if (Number.isFinite(rev)) {
        for (const [mutId, entry] of this.tierB.entries()) {
          if (entry.baseRevision < rev) {
            this.tierB.delete(mutId);
          }
        }
      }
    }
    this._dirty = true;
    return { applied: true, serverRevision: this.serverRevision };
  }

  stageOptimisticMutation(mutationId, patch) {
    const id = String(mutationId || '').trim();
    if (!id) throw new Error('StatePrecedenceCoordinator: mutationId is required');
    this.tierB.set(id, {
      baseRevision: this.serverRevision,
      patch: revivePortableState(patch) || {},
    });
    this._dirty = true;
  }

  rollbackOptimisticMutation(mutationId) {
    const deleted = this.tierB.delete(String(mutationId || '').trim());
    if (deleted) this._dirty = true;
    return deleted;
  }

  setLocalDraft(fieldKey, value) {
    const k = typeof fieldKey === 'string' ? fieldKey : String(fieldKey);
    this.tierC.set(k, typeof value === 'object' && value !== null ? revivePortableState(value) : value);
    this._dirty = true;
  }

  clearLocalDraft(fieldKey) {
    if (fieldKey === undefined) {
      this.tierC.clear();
    } else {
      this.tierC.delete(typeof fieldKey === 'string' ? fieldKey : String(fieldKey));
    }
    this._dirty = true;
  }

  setEphemeralUI(uiKey, value) {
    this.tierD.set(typeof uiKey === 'string' ? uiKey : String(uiKey), value);
    this._dirty = true;
  }

  registerDerivation(key, computeFn) {
    this.derivations.set(typeof key === 'string' ? key : String(key), computeFn);
    this._dirty = true;
  }

  resolveEffectiveState() {
    if (!this._dirty && this._cachedEffective) {
      return { ...this._cachedEffective };
    }
    // Base: Tier A (Committed Server State)
    const effective = { ...this.tierA };

    // Overlay Tier B: In-flight Optimistic Mutations (in insertion order)
    if (this.tierB.size > 0) {
      for (const { patch } of this.tierB.values()) {
        Object.assign(effective, patch);
      }
    }

    // Overlay Tier C: Uncommitted Local Drafts (focused/dirty form inputs survive background pushes)
    if (this.tierC.size > 0) {
      for (const [k, v] of this.tierC.entries()) {
        effective[k] = v;
      }
    }

    // Overlay Tier D: Ephemeral Client UI State (only for keys not owned by Tier A unless explicitly UI)
    if (this.tierD.size > 0) {
      for (const [k, v] of this.tierD.entries()) {
        if (!Object.prototype.hasOwnProperty.call(this.tierA, k)) {
          effective[k] = v;
        } else {
          effective[`$ui_${k}`] = v;
        }
      }
    }

    // Compute Tier E: Derived / Cached Projections
    if (this.derivations.size > 0) {
      this.tierECache.clear();
      for (const [k, fn] of this.derivations.entries()) {
        if (typeof fn === 'function') {
          const val = fn(effective);
          this.tierECache.set(k, val);
          if (!Object.prototype.hasOwnProperty.call(this.tierA, k)) {
            effective[k] = val;
          }
        }
      }
    } else if (this.tierECache.size > 0) {
      this.tierECache.clear();
    }

    this._cachedEffective = effective;
    this._dirty = false;
    return { ...effective };
  }
}
