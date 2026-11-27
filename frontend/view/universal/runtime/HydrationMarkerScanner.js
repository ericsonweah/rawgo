'use strict';

import { UniversalViewHydrationError } from '../errors/UniversalViewBrowserError.js';
import { deepFreeze } from '../support/safe.js';

function marker(data) {
  const source = String(data || '').trim();
  const match = source.match(/^(\/)?rv:([th]):(\d+)$/);
  if (!match) return null;
  return { close: !!match[1], kind: match[2], id: Number(match[3]) };
}

export class HydrationMarkerScanner {
  constructor(options = {}) {
    this.maxMarkers = Math.max(1, Number(options.maxMarkers) || 100_000);
    this.strict = options.strict === true;
    this.canMutate = typeof options.canMutate === 'function'
      ? options.canMutate
      : () => true;
  }

  scan(root) {
    if (!root) throw new UniversalViewHydrationError('Hydration root is required.', { code: 'UNIVERSAL_VIEW_HYDRATION_ROOT_REQUIRED' });
    const document = root.ownerDocument || (root.nodeType === 9 ? root : globalThis.document);
    if (!document?.createTreeWalker) throw new UniversalViewHydrationError('DOM TreeWalker is unavailable.', { code: 'UNIVERSAL_VIEW_TREE_WALKER_UNAVAILABLE' });
    const textParts = new Map();
    const htmlParts = new Map();
    const stack = [];
    const mismatches = [];
    let count = 0;
    const walker = document.createTreeWalker(root, globalThis.NodeFilter?.SHOW_COMMENT ?? 128, null);

    while (walker.nextNode()) {
      const node = walker.currentNode;
      const info = marker(node.data);
      if (!info) continue;
      count++;
      if (count > this.maxMarkers) throw new UniversalViewHydrationError(`Hydration marker count exceeds ${this.maxMarkers}.`, { code: 'UNIVERSAL_VIEW_HYDRATION_MARKER_LIMIT' });
      if (!info.close) {
        stack.push({ ...info, node });
        continue;
      }
      let index = -1;
      for (let cursor = stack.length - 1; cursor >= 0; cursor--) {
        if (stack[cursor].kind === info.kind && stack[cursor].id === info.id) { index = cursor; break; }
      }
      if (index === -1) {
        mismatches.push({ code: 'UNIVERSAL_VIEW_MARKER_CLOSE_WITHOUT_OPEN', kind: info.kind, id: info.id });
        continue;
      }
      const open = stack[index];
      if (index !== stack.length - 1) mismatches.push({ code: 'UNIVERSAL_VIEW_MARKER_CROSSING_RANGE', kind: info.kind, id: info.id });
      stack.splice(index);
      if (info.kind === 't') {
        if (textParts.has(info.id)) mismatches.push({ code: 'UNIVERSAL_VIEW_MARKER_DUPLICATE', kind: info.kind, id: info.id });
        const text = this.ensureText(open.node, node, document);
        if (text) textParts.set(info.id, text);
        else mismatches.push({ code: 'UNIVERSAL_VIEW_MARKER_TEXT_NODE_MISSING', kind: info.kind, id: info.id });
      } else {
        if (htmlParts.has(info.id)) mismatches.push({ code: 'UNIVERSAL_VIEW_MARKER_DUPLICATE', kind: info.kind, id: info.id });
        htmlParts.set(info.id, { start: open.node, end: node });
      }
    }
    for (const open of stack) mismatches.push({ code: 'UNIVERSAL_VIEW_MARKER_OPEN_WITHOUT_CLOSE', kind: open.kind, id: open.id });
    if (this.strict && mismatches.length) throw new UniversalViewHydrationError('Hydration marker mismatch detected.', { code: 'UNIVERSAL_VIEW_MARKER_MISMATCH', details: { mismatches } });
    return deepFreeze({ textParts, htmlParts, mismatches, markers: count });
  }

  ensureText(start, end, document) {
    let node = start.nextSibling;
    while (node && node !== end) {
      if (node.nodeType === 3) return node;
      node = node.nextSibling;
    }
    if (!this.canMutate(start, end)) return null;
    const text = document.createTextNode('');
    end.parentNode?.insertBefore(text, end);
    return text;
  }
}

export default HydrationMarkerScanner;
