'use strict';

import { SsrHighlightMismatchError } from '../core/errors.js';
import { byteLength, fnv1a64, stableStringify } from '../core/safe.js';
import { CODE_HIGHLIGHTER_TOKEN_SCHEMA, CODE_HIGHLIGHTER_VERSION } from '../core/HighlighterRuntime.js';

const ALLOWED_CLASSES = /^(?:rp-token-[a-z0-9_-]+|rp-line(?:--[a-z0-9_-]+)?)$/i;
const ALLOWED_ATTRIBUTES = new Set(['class', 'data-token', 'data-scope', 'data-line', 'data-annotation', 'title']);
const SAFE_TOKEN_VALUE = /^[a-z][a-z0-9_-]{0,63}$/i;
const SAFE_SCOPE_VALUE = /^[a-z0-9_. -]{0,1024}$/i;

export function createSsrMetadata(source, language, options = {}, result = null) {
  const sourceHash = result?.sourceHash || fnv1a64(source);
  const rendering = {
    language: result?.language || options.canonicalLanguage || language,
    wrapLines: options.wrapLines === true,
    startLine: Number(options.startLine) || 1,
    highlightLines: options.highlightLines?.toString?.() || options.highlightLines || null,
    lineStates: Object.fromEntries(Object.entries(options.lineStates || {}).map(([key, value]) => [key, value?.toString?.() || null])),
    lineAnnotations: normalizeLineAnnotationsForHash(options.lineAnnotations),
  };
  return Object.freeze({
    version: CODE_HIGHLIGHTER_VERSION,
    tokenSchema: CODE_HIGHLIGHTER_TOKEN_SCHEMA,
    sourceHash,
    sourceBytes: result?.sourceBytes ?? byteLength(source),
    optionsHash: fnv1a64(stableStringify(rendering)),
    language: rendering.language,
    grammarVersion: result?.metadata?.grammarVersion || result?.definition?.version || options.grammarVersion || null,
    trusted: options.ssrTrusted === true || options.trusted === true,
    signature: options.ssrSignature == null ? null : String(options.ssrSignature),
  });
}

export function ssrMetadataAttributes(metadata) {
  return Object.freeze(Object.fromEntries(Object.entries({
    'data-rn-highlight-version': metadata.version,
    'data-rn-highlight-token-schema': String(metadata.tokenSchema),
    'data-rn-highlight-source-hash': metadata.sourceHash,
    'data-rn-highlight-source-bytes': String(metadata.sourceBytes),
    'data-rn-highlight-options-hash': metadata.optionsHash,
    'data-rn-highlight-language': metadata.language,
    'data-rn-highlight-grammar-version': metadata.grammarVersion,
    'data-rn-highlight-trusted': metadata.trusted === true ? '1' : '0',
    'data-rn-highlight-signature': metadata.signature,
  }).filter(([, value]) => value !== null && value !== undefined && value !== '')));
}

export function verifySsrHighlight(codeElement, source, language, options = {}, policy = 'compat') {
  if (!codeElement) return Object.freeze({ ok: false, reusable: false, reason: 'missing-code-element' });
  const metadata = createSsrMetadata(source, language, options);
  const actual = {
    version: codeElement.getAttribute?.('data-rn-highlight-version') || codeElement.closest?.('[data-rn-highlight-version]')?.getAttribute?.('data-rn-highlight-version') || '',
    tokenSchema: codeElement.getAttribute?.('data-rn-highlight-token-schema') || codeElement.closest?.('[data-rn-highlight-token-schema]')?.getAttribute?.('data-rn-highlight-token-schema') || '',
    sourceHash: codeElement.getAttribute?.('data-rn-highlight-source-hash') || codeElement.closest?.('[data-rn-highlight-source-hash]')?.getAttribute?.('data-rn-highlight-source-hash') || '',
    sourceBytes: codeElement.getAttribute?.('data-rn-highlight-source-bytes') || codeElement.closest?.('[data-rn-highlight-source-bytes]')?.getAttribute?.('data-rn-highlight-source-bytes') || '',
    optionsHash: codeElement.getAttribute?.('data-rn-highlight-options-hash') || codeElement.closest?.('[data-rn-highlight-options-hash]')?.getAttribute?.('data-rn-highlight-options-hash') || '',
    language: codeElement.getAttribute?.('data-rn-highlight-language') || codeElement.closest?.('[data-rn-highlight-language]')?.getAttribute?.('data-rn-highlight-language') || '',
    grammarVersion: codeElement.getAttribute?.('data-rn-highlight-grammar-version') || codeElement.closest?.('[data-rn-highlight-grammar-version]')?.getAttribute?.('data-rn-highlight-grammar-version') || '',
    trusted: codeElement.getAttribute?.('data-rn-highlight-trusted') || codeElement.closest?.('[data-rn-highlight-trusted]')?.getAttribute?.('data-rn-highlight-trusted') || '',
    signature: codeElement.getAttribute?.('data-rn-highlight-signature') || codeElement.closest?.('[data-rn-highlight-signature]')?.getAttribute?.('data-rn-highlight-signature') || '',
  };
  const hasMetadata = !!(actual.version || actual.sourceHash || actual.optionsHash);
  const structural = validateSsrTree(codeElement, {
    maxNodes: options.maxSsrNodes,
    maxDepth: options.maxSsrDepth,
    maxAttributeBytes: options.maxSsrAttributeBytes,
    maxTextBytes: options.maxSsrTextBytes || Math.max(4_096, metadata.sourceBytes + 1_024),
  });
  if (!structural.ok) return Object.freeze({ ok: false, reusable: false, reason: structural.reason, details: structural });
  if (typeof codeElement.textContent === 'string' && codeElement.textContent !== String(source ?? '')) {
    return Object.freeze({ ok: false, reusable: false, reason: 'source-text-mismatch' });
  }
  if (!hasMetadata && policy === 'compat') return Object.freeze({ ok: true, reusable: true, verified: false, reason: 'legacy-compatible' });
  if (!hasMetadata && policy === 'verify-when-present') return Object.freeze({ ok: true, reusable: true, verified: false, reason: 'legacy-compatible' });
  if (!hasMetadata) return Object.freeze({ ok: false, reusable: false, reason: 'metadata-required' });
  const metadataMatches = actual.version === metadata.version
    && Number(actual.tokenSchema) === metadata.tokenSchema
    && actual.sourceHash === metadata.sourceHash
    && Number(actual.sourceBytes) === metadata.sourceBytes
    && actual.optionsHash === metadata.optionsHash
    && actual.language === metadata.language
    && (!metadata.grammarVersion || actual.grammarVersion === metadata.grammarVersion);
  const verifier = options.ssrVerifier
    || globalThis.RawNodeDocsCode?.verifySsrMetadata
    || globalThis.RawNode?.codeHighlighter?.verifySsrMetadata
    || null;
  let signatureVerified = actual.signature ? null : false;
  if (typeof verifier === 'function') {
    try { signatureVerified = verifier({ actual: Object.freeze({ ...actual }), expected: metadata, element: codeElement }) === true; }
    catch { signatureVerified = false; }
  }
  const requireSignature = options.requireSsrSignature === true
    || globalThis.RawNodeDocsCode?.requireSsrSignature === true;
  const trusted = actual.trusted === '1';
  const matches = metadataMatches
    && (policy !== 'verified' || trusted)
    && (!requireSignature || signatureVerified === true);
  return Object.freeze({
    ok: matches,
    reusable: matches,
    verified: matches,
    signatureVerified,
    reason: matches ? 'verified' : (!metadataMatches ? 'metadata-mismatch' : !trusted && policy === 'verified' ? 'trusted-marker-required' : 'signature-required'),
    expected: metadata,
    actual: Object.freeze(actual),
  });
}

export function assertSsrHighlight(codeElement, source, language, options = {}, policy = 'verified') {
  const report = verifySsrHighlight(codeElement, source, language, options, policy);
  if (!report.ok) throw new SsrHighlightMismatchError(`SSR code highlight is not reusable: ${report.reason}.`, { details: report });
  return report;
}

function validateSsrTree(root, options = {}) {
  const maxNodes = bounded(options.maxNodes, 1_000_000, 1, 10_000_000);
  const maxDepth = bounded(options.maxDepth, 32, 1, 256);
  const maxAttributeBytes = bounded(options.maxAttributeBytes, 8 * 1024, 64, 1024 * 1024);
  const maxTextBytes = bounded(options.maxTextBytes, 16 * 1024 * 1024, 1, 256 * 1024 * 1024);
  const stack = [];
  for (let index = (root.childNodes?.length || 0) - 1; index >= 0; index--) {
    stack.push({ node: root.childNodes[index], depth: 1 });
  }
  let nodes = 0;
  let textBytes = 0;

  while (stack.length) {
    const { node, depth } = stack.pop();
    nodes++;
    if (nodes > maxNodes) return { ok: false, reason: 'node-limit', nodes, maxNodes };
    if (depth > maxDepth) return { ok: false, reason: 'depth-limit', depth, maxDepth };

    if (node.nodeType === 3) {
      textBytes += byteLength(node.nodeValue ?? node.textContent ?? '');
      if (textBytes > maxTextBytes) return { ok: false, reason: 'text-limit', textBytes, maxTextBytes };
      continue;
    }
    if (node.nodeType !== 1 || String(node.tagName || '').toUpperCase() !== 'SPAN') {
      return { ok: false, reason: 'element-denied', tag: node.tagName || null };
    }

    let attributeBytes = 0;
    for (const attribute of node.attributes || []) {
      const name = String(attribute.name || '').toLowerCase();
      const value = String(attribute.value ?? '');
      attributeBytes += byteLength(name) + byteLength(value);
      if (attributeBytes > maxAttributeBytes) {
        return { ok: false, reason: 'attribute-limit', attributeBytes, maxAttributeBytes };
      }
      if (!ALLOWED_ATTRIBUTES.has(name)) return { ok: false, reason: 'attribute-denied', attribute: name };
      if (name === 'class' && value.split(/\s+/).filter(Boolean).some((item) => !ALLOWED_CLASSES.test(item))) {
        return { ok: false, reason: 'class-denied', value };
      }
      if (name === 'data-token' && !SAFE_TOKEN_VALUE.test(value)) {
        return { ok: false, reason: 'token-value-denied', value };
      }
      if (name === 'data-scope' && !SAFE_SCOPE_VALUE.test(value)) {
        return { ok: false, reason: 'scope-value-denied', value };
      }
      if (name === 'data-line' && (!/^\d{1,10}$/.test(value) || Number(value) < 1)) {
        return { ok: false, reason: 'line-value-denied', value };
      }
    }

    for (let index = (node.childNodes?.length || 0) - 1; index >= 0; index--) {
      stack.push({ node: node.childNodes[index], depth: depth + 1 });
    }
  }
  return { ok: true, reason: 'safe', nodes, textBytes };
}


function normalizeLineAnnotationsForHash(value) {
  if (!value) return null;
  const entries = value instanceof Map ? [...value.entries()] : Object.entries(value);
  return entries
    .map(([line, annotation]) => {
      const number = Number(line);
      if (!Number.isSafeInteger(number) || number < 1) return null;
      if (typeof annotation === 'string') return [number, { label: annotation }];
      if (!annotation || typeof annotation !== 'object') return null;
      return [number, {
        label: annotation.label == null ? null : String(annotation.label),
        title: annotation.title == null ? null : String(annotation.title),
        className: annotation.className == null ? null : String(annotation.className),
      }];
    })
    .filter(Boolean)
    .sort((left, right) => left[0] - right[0]);
}

function bounded(value, fallback, minimum, maximum) {
  const number = Number(value);
  return Number.isSafeInteger(number) && number >= minimum && number <= maximum ? number : fallback;
}

export default verifySsrHighlight;
