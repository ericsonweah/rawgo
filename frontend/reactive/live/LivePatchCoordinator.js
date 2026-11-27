
'use strict';

import { MorphCoordinator } from '../rendering/MorphCoordinator.js';

export class LivePatchCoordinator {
  constructor(options = {}) { this.security = options.security || null; this.morpher = options.morpher || new MorphCoordinator({ security: this.security, maxHtmlBytes: options.maxHtmlBytes, maxOperations: options.maxOperations }); this.generations = new Map(); this.sequences = new Map(); }
  async apply(packet, options = {}) {
    const id = packet.componentId || packet.payload?.componentId; if (!id) throw new Error('Live patch is missing componentId.');
    const generation = packet.generation ?? packet.payload?.generation ?? 0; const currentGeneration = this.generations.get(id) ?? generation; if (generation < currentGeneration) return { applied: false, reason: 'stale-generation' }; this.generations.set(id, generation);
    const sequence = packet.sequence ?? packet.payload?.sequence; const previous = this.sequences.get(id) ?? -1; if (sequence != null && sequence <= previous) return { applied: false, reason: 'stale-sequence' }; if (sequence != null) this.sequences.set(id, sequence);
    const target = options.target || document.querySelector(`[data-rn-component-id="${escapeSelector(id)}"],[rn-id="${escapeSelector(id)}"]`); if (!target) return { applied: false, reason: 'target-missing' };
    const html = this.security?.dom ? this.security.dom.sanitize(packet.payload?.html ?? packet.html ?? '') : (packet.payload?.html ?? packet.html ?? '');
    const result = await this.morpher.morph(target, html, { signal: options.signal, preserveScroll: true, preserveDirty: true }); return { applied: true, result };
  }
}
function escapeSelector(value) { return globalThis.CSS?.escape ? CSS.escape(String(value)) : String(value).replace(/["\\]/g, '\\$&'); }
