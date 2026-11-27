
'use strict';

import { stableStringify } from '../internal/utils.js';

function headKey(record) {
  if (record.key) return String(record.key);
  if (record.tag === 'meta') return `meta:${record.name || record.property || record.charset || stableStringify(record)}`;
  if (record.tag === 'link') return `link:${record.rel || ''}:${record.href || ''}:${record.hreflang || ''}`;
  if (record.tag === 'script') return `script:${record.type || ''}:${record.src || stableStringify(record.content || '')}`;
  return `${record.tag || 'meta'}:${stableStringify(record)}`;
}

export class HeadManager {
  constructor(options = {}) { this.document = Object.hasOwn(options, 'document') ? options.document : (globalThis.document || null); this.owners = new Map(); this.records = new Map(); this.appKeys = new Set(options.applicationKeys || []); }
  apply(metadata = {}, owner = 'page') {
    const nextKeys = new Set();
    if (metadata.title != null && this.document) this.document.title = String(metadata.title);
    for (const record of normalizeMetadata(metadata)) {
      const key = headKey(record); nextKeys.add(key); this._upsert(key, record, owner);
    }
    const previous = this.owners.get(owner) || new Set();
    for (const key of previous) if (!nextKeys.has(key) && !this.appKeys.has(key)) this._release(key, owner);
    this.owners.set(owner, nextKeys);
    return () => this.release(owner);
  }
  _upsert(key, record, owner) {
    let managed = this.records.get(key);
    if (!managed) {
      const node = this.document ? createHeadNode(this.document, record) : null;
      if (node) { node.setAttribute('data-rn-head-key', key); this.document.head.appendChild(node); }
      managed = { key, record, node, owners: new Set() }; this.records.set(key, managed);
    } else updateHeadNode(managed.node, record);
    managed.record = record; managed.owners.add(owner);
  }
  _release(key, owner) {
    const managed = this.records.get(key);
    if (!managed) return;
    managed.owners.delete(owner);
    if (!managed.owners.size && !this.appKeys.has(key)) {
      this.records.delete(key);
      managed.node?.remove?.();
    }
  }
  release(owner) {
    const keys = this.owners.get(owner);
    if (!keys) return;
    this.owners.delete(owner);
    const errors = [];
    for (const key of [...keys]) {
      try { this._release(key, owner); }
      catch (error) { errors.push(error); }
    }
    if (errors.length === 1) throw errors[0];
    if (errors.length > 1) throw new AggregateError(errors, `Head release failed for owner ${owner}.`);
  }
  snapshot() { return { records: [...this.records.values()].map((record) => ({ key: record.key, owners: [...record.owners], record: { ...record.record } })) }; }
}

function normalizeMetadata(metadata) {
  const records = [];
  for (const item of metadata.meta || []) records.push({ tag: 'meta', ...item });
  for (const item of metadata.links || metadata.link || []) records.push({ tag: 'link', ...item });
  for (const item of metadata.scripts || []) records.push({ tag: 'script', ...item });
  if (metadata.description) records.push({ tag: 'meta', name: 'description', content: metadata.description });
  if (metadata.canonical) records.push({ tag: 'link', rel: 'canonical', href: metadata.canonical });
  if (metadata.robots) records.push({ tag: 'meta', name: 'robots', content: metadata.robots });
  if (metadata.jsonLd) records.push({ tag: 'script', type: 'application/ld+json', content: JSON.stringify(metadata.jsonLd) });
  return records;
}
function createHeadNode(document, record) { const node = document.createElement(record.tag || 'meta'); updateHeadNode(node, record); return node; }
function updateHeadNode(node, record) { if (!node) return; for (const attribute of [...node.attributes]) if (attribute.name !== 'data-rn-head-key') node.removeAttribute(attribute.name); for (const [key, value] of Object.entries(record)) { if (['tag', 'key'].includes(key) || (key === 'content' && node.tagName === 'SCRIPT') || value == null || value === false) continue; node.setAttribute(key === 'crossOrigin' ? 'crossorigin' : key, value === true ? '' : String(value)); } if ('content' in record && node.tagName === 'SCRIPT') node.textContent = String(record.content ?? ''); }
