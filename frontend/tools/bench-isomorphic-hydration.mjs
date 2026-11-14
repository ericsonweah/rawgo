#!/usr/bin/env node
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { performance } from 'node:perf_hooks';
import { fileURLToPath } from 'node:url';
import { gzipSync } from 'node:zlib';

import {
  IsomorphicBladeEngine,
  hydrateIsomorphicView,
  normalizeViewHtml,
  PortableMoney,
  revivePortableState,
  encodePortableValue,
  renderMarkdownHtml,
  StatePrecedenceCoordinator,
} from '../reactive/isomorphic/IsomorphicBladeEngine.js';
import { hydrateBladeView, disposeBladeView } from '../reactive/isomorphic/hydrateBladeView.js';
import { SdspaRuntime } from '../sdspa/index.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const frontendDir = path.resolve(__dirname, '..');

// Ensure SdspaRuntime symbol is live and verified without side effects.
assert.equal(typeof SdspaRuntime, 'function');

// ---------------------------------------------------------------------------
// 1. Raw & Gzipped Bundle Size Measurements (node:zlib gzipSync)
// ---------------------------------------------------------------------------

const TARGET_FILES = [
  { label: 'IsomorphicBladeEngine.js', relPath: 'reactive/isomorphic/IsomorphicBladeEngine.js' },
  { label: 'MarkdownRenderer.js', relPath: 'reactive/isomorphic/MarkdownRenderer.js' },
  { label: 'PortableValues.js', relPath: 'reactive/isomorphic/PortableValues.js' },
  { label: 'StatePrecedence.js', relPath: 'reactive/isomorphic/StatePrecedence.js' },
  { label: 'hydrateBladeView.js', relPath: 'reactive/isomorphic/hydrateBladeView.js' },
  { label: 'frontend/sdspa/index.js', relPath: 'sdspa/index.js' },
];

const sizeRows = [];
let totalRawBytes = 0;
let totalGzipBytes = 0;

for (const entry of TARGET_FILES) {
  const fullPath = path.join(frontendDir, entry.relPath);
  const rawBuf = fs.readFileSync(fullPath);
  const gzBuf = gzipSync(rawBuf, { level: 9 });
  totalRawBytes += rawBuf.byteLength;
  totalGzipBytes += gzBuf.byteLength;
  sizeRows.push({
    module: entry.label,
    rawBytes: rawBuf.byteLength,
    rawKiB: Number((rawBuf.byteLength / 1024).toFixed(2)),
    gzipBytes: gzBuf.byteLength,
    gzipKiB: Number((gzBuf.byteLength / 1024).toFixed(2)),
  });
}

// ---------------------------------------------------------------------------
// 2. Minimal Zero-Dependency DOM Harness for Hydration & In-Place Morphing
// ---------------------------------------------------------------------------

const VOID_TAGS = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'param', 'source', 'track', 'wbr']);

function escapeAttr(s) {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/"/g, '&quot;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
}

function unescapeAttr(s) {
  return String(s ?? '')
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&amp;/g, '&');
}

class BenchText {
  constructor(text = '') {
    this.nodeType = 3;
    this.nodeValue = String(text);
    this.parentNode = null;
  }
  get textContent() {
    return this.nodeValue;
  }
  set textContent(v) {
    this.nodeValue = String(v ?? '');
  }
  cloneNode() {
    return new BenchText(this.nodeValue);
  }
  serializeHtml() {
    return String(this.nodeValue ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;');
  }
}

class BenchFragment {
  constructor(ownerDocument) {
    this.nodeType = 11;
    this.ownerDocument = ownerDocument;
    this.childNodes = [];
  }
  appendChild(node) {
    if (!node) return node;
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }
  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) {
      this.childNodes.splice(idx, 1);
      node.parentNode = null;
    }
    return node;
  }
}

class BenchElement {
  constructor(tagName, ownerDocument) {
    this.nodeType = 1;
    this.tagName = String(tagName || 'div').toUpperCase();
    this.ownerDocument = ownerDocument;
    this.parentNode = null;
    this.childNodes = [];
    this._attrs = new Map();
    this._listeners = new Map();
    this.value = '';
    this.checked = false;
    this.type = '';
    this.content = this.tagName === 'TEMPLATE' ? new BenchFragment(ownerDocument) : null;
  }

  get attributes() {
    const out = [];
    for (const [name, value] of this._attrs.entries()) {
      out.push({ name, value });
    }
    return out;
  }

  getAttribute(name) {
    const k = String(name).toLowerCase();
    return this._attrs.has(k) ? this._attrs.get(k) : null;
  }

  setAttribute(name, val) {
    const k = String(name).toLowerCase();
    const s = String(val ?? '');
    this._attrs.set(k, s);
    if (k === 'value') this.value = s;
    if (k === 'type') this.type = s;
    if (k === 'checked') this.checked = true;
  }

  removeAttribute(name) {
    const k = String(name).toLowerCase();
    this._attrs.delete(k);
    if (k === 'checked') this.checked = false;
  }

  hasAttribute(name) {
    return this._attrs.has(String(name).toLowerCase());
  }

  appendChild(node) {
    if (!node) return node;
    if (node.nodeType === 11) {
      for (const ch of [...node.childNodes]) {
        this.appendChild(ch);
      }
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }

  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) {
      this.childNodes.splice(idx, 1);
      node.parentNode = null;
    }
    return node;
  }

  replaceChild(newNode, oldNode) {
    const idx = this.childNodes.indexOf(oldNode);
    if (idx < 0) return oldNode;
    if (newNode.parentNode) newNode.parentNode.removeChild(newNode);
    newNode.parentNode = this;
    oldNode.parentNode = null;
    this.childNodes[idx] = newNode;
    return oldNode;
  }

  cloneNode(deep = true) {
    const copy = new BenchElement(this.tagName, this.ownerDocument);
    for (const [k, v] of this._attrs.entries()) {
      copy.setAttribute(k, v);
    }
    if (deep) {
      for (const ch of this.childNodes) {
        copy.appendChild(ch.cloneNode(true));
      }
    }
    return copy;
  }

  get textContent() {
    return this.childNodes.map((c) => c.textContent ?? '').join('');
  }

  set textContent(v) {
    for (const ch of this.childNodes) ch.parentNode = null;
    const s = String(v ?? '');
    this.childNodes = s ? [new BenchText(s)] : [];
    for (const ch of this.childNodes) ch.parentNode = this;
  }

  get innerHTML() {
    const container = this.tagName === 'TEMPLATE' ? this.content : this;
    return container.childNodes.map((c) => c.serializeHtml()).join('');
  }

  set innerHTML(html) {
    const target = this.tagName === 'TEMPLATE' ? this.content : this;
    for (const ch of target.childNodes) ch.parentNode = null;
    target.childNodes = [];
    parseHtmlInto(String(html ?? ''), target, this.ownerDocument);
  }

  serializeHtml() {
    const lower = this.tagName.toLowerCase();
    let open = `<${lower}`;
    for (const [k, v] of this._attrs.entries()) {
      open += ` ${k}="${escapeAttr(v)}"`;
    }
    open += '>';
    if (VOID_TAGS.has(lower)) return open;
    return `${open}${this.innerHTML}</${lower}>`;
  }

  querySelectorAll(selector) {
    const tags = new Set(
      String(selector || '')
        .split(',')
        .map((s) => s.trim().toUpperCase())
        .filter(Boolean)
    );
    const matches = [];
    const walk = (node) => {
      for (const ch of node.childNodes || []) {
        if (ch.nodeType === 1) {
          if (tags.has('*') || tags.has(ch.tagName)) {
            matches.push(ch);
          }
          walk(ch);
        }
      }
    };
    walk(this);
    return matches;
  }

  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, new Set());
    this._listeners.get(type).add(fn);
  }

  removeEventListener(type, fn) {
    this._listeners.get(type)?.delete(fn);
  }
}

class BenchDocument {
  constructor() {
    this.activeElement = null;
    this._listeners = new Map();
  }
  createElement(tag) {
    return new BenchElement(tag, this);
  }
  createTextNode(text) {
    return new BenchText(text);
  }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, new Set());
    this._listeners.get(type).add(fn);
  }
  removeEventListener(type, fn) {
    this._listeners.get(type)?.delete(fn);
  }
}

function parseHtmlInto(html, rootContainer, doc) {
  const stack = [rootContainer];
  let i = 0;
  const n = html.length;

  while (i < n) {
    if (html.startsWith('<!--', i)) {
      const end = html.indexOf('-->', i + 4);
      i = end === -1 ? n : end + 3;
      continue;
    }
    if (html[i] === '<') {
      let quote = '';
      let end = -1;
      for (let j = i + 1; j < n; j++) {
        const ch = html[j];
        if (quote) {
          if (ch === quote) quote = '';
          continue;
        }
        if (ch === '"' || ch === "'") {
          quote = ch;
          continue;
        }
        if (ch === '>') {
          end = j;
          break;
        }
      }
      if (end === -1) {
        stack[stack.length - 1].appendChild(new BenchText(html.slice(i)));
        break;
      }
      let inner = html.slice(i + 1, end).trim();
      i = end + 1;

      if (inner.startsWith('/')) {
        const closeTag = inner.slice(1).trim().toUpperCase();
        for (let s = stack.length - 1; s >= 1; s--) {
          if (stack[s].tagName === closeTag) {
            stack.length = s;
            break;
          }
        }
        continue;
      }

      let selfClose = false;
      if (inner.endsWith('/')) {
        selfClose = true;
        inner = inner.slice(0, -1).trim();
      }
      let ws = 0;
      while (ws < inner.length && !/\s/.test(inner[ws])) ws++;
      const tagName = inner.slice(0, ws);
      const attrStr = inner.slice(ws).trim();

      const el = doc.createElement(tagName);
      let pos = 0;
      while (pos < attrStr.length) {
        while (pos < attrStr.length && /\s/.test(attrStr[pos])) pos++;
        if (pos >= attrStr.length) break;
        const kStart = pos;
        while (pos < attrStr.length && !/[\s=]/.test(attrStr[pos])) pos++;
        const attrName = attrStr.slice(kStart, pos);
        while (pos < attrStr.length && /\s/.test(attrStr[pos])) pos++;
        let attrVal = '';
        if (pos < attrStr.length && attrStr[pos] === '=') {
          pos++;
          while (pos < attrStr.length && /\s/.test(attrStr[pos])) pos++;
          if (pos < attrStr.length && (attrStr[pos] === '"' || attrStr[pos] === "'")) {
            const q = attrStr[pos++];
            const vStart = pos;
            while (pos < attrStr.length && attrStr[pos] !== q) pos++;
            attrVal = unescapeAttr(attrStr.slice(vStart, pos));
            if (pos < attrStr.length) pos++;
          } else {
            const vStart = pos;
            while (pos < attrStr.length && !/\s/.test(attrStr[pos])) pos++;
            attrVal = unescapeAttr(attrStr.slice(vStart, pos));
          }
        }
        if (attrName) el.setAttribute(attrName, attrVal);
      }

      stack[stack.length - 1].appendChild(el);
      if (!selfClose && !VOID_TAGS.has(tagName.toLowerCase())) {
        stack.push(el);
      }
      continue;
    }

    const tStart = i;
    while (i < n && html[i] !== '<') i++;
    const rawText = unescapeAttr(html.slice(tStart, i));
    if (rawText) {
      stack[stack.length - 1].appendChild(new BenchText(rawText));
    }
  }
}

// ---------------------------------------------------------------------------
// 3. Benchmark Payloads & Harness
// ---------------------------------------------------------------------------

const CARD_COMPONENT_TPL = `<section class="card" data-badge="{{ $badge ?? 'standard' }}">
  <header class="card-header">{{ $title }}</header>
  <div class="card-body">{{ $slot }}</div>
</section>`;

const PAGE_TPL = `<x-card title="Operator Overview" :badge="$user->tier">
  <h2>{{ $user->name }}</h2>
  <p class="bio">{{ $user?->profile?->bio ?? 'No profile biography available.' }}</p>
  <p class="seq" data-seq="{{ $ledgerSeq }}">Balance: {{ $balance }}</p>
  <ul class="ledger">
    @foreach($items as $idx => $item)
      <li data-idx="{{ $idx }}">{{ $item->sku }} — {{ $item->price }}</li>
    @endforeach
  </ul>
  @markdown
### Notes for {{ $user->name }}
- Verified exact decimal money & 64-bit sequence IDs
  @endmarkdown
</x-card>`;

const PORTABLE_WIRE_STATE = {
  user: {
    name: 'Ada Lovelace',
    tier: 'enterprise',
    profile: { bio: 'Analytical Engine architect & distributed systems lead.' },
  },
  ledgerSeq: { $rawgo_type: 'int64', value: '9007199254740993' },
  balance: { $rawgo_type: 'money', amount_minor: '125099', currency: 'USD', scale: 2, decimal: '1250.99' },
  items: [
    {
      sku: 'COMPUTE-64',
      price: { $rawgo_type: 'money', amount_minor: '49900', currency: 'USD', scale: 2, decimal: '499.00' },
    },
    {
      sku: 'STORAGE-NVME',
      price: { $rawgo_type: 'money', amount_minor: '25199', currency: 'USD', scale: 2, decimal: '251.99' },
    },
    {
      sku: 'TRANSIT-EDGE',
      price: { $rawgo_type: 'money', amount_minor: '50000', currency: 'USD', scale: 2, decimal: '500.00' },
    },
  ],
};

const MARKDOWN_SAMPLE = `# Security & Sanitization Benchmark

- [x] Safe link: [RawGo](https://rawgo.dev/docs)
- [ ] Blocked XSS: [Exploit](javascript:alert(1))
- [ ] Blocked image: ![Data](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)

| Metric | Value |
| :--- | ---: |
| Precision | Lossless |

<div class="box" onclick="evil()">Trusted container</div>
<script>alert('stripped')</script>`;

function percentile(sortedAsc, p) {
  if (sortedAsc.length === 0) return 0;
  const idx = Math.min(sortedAsc.length - 1, Math.max(0, Math.ceil((p / 100) * sortedAsc.length) - 1));
  return sortedAsc[idx];
}

async function runBenchmark(name, iterations, warmup, fn) {
  for (let i = 0; i < warmup; i++) {
    await fn(i);
  }
  const samplesUs = new Float64Array(iterations);
  const tStart = performance.now();
  for (let i = 0; i < iterations; i++) {
    const s0 = performance.now();
    await fn(i);
    samplesUs[i] = (performance.now() - s0) * 1000.0;
  }
  const totalMs = performance.now() - tStart;
  const sorted = Array.from(samplesUs).sort((a, b) => a - b);
  const opsPerSec = (iterations / (totalMs / 1000.0));
  return {
    benchmark: name,
    iterations,
    opsPerSec: Math.round(opsPerSec),
    p50Us: Number(percentile(sorted, 50).toFixed(2)),
    p95Us: Number(percentile(sorted, 95).toFixed(2)),
    p99Us: Number(percentile(sorted, 99).toFixed(2)),
  };
}

// Pre-warm shared engine & artifact for warm/hydration/re-render benchmarks.
const warmEngine = new IsomorphicBladeEngine();
warmEngine.registerComponent('card', CARD_COMPONENT_TPL);
warmEngine.registerPage('dashboard', PAGE_TPL);
const revivedBenchState = revivePortableState(PORTABLE_WIRE_STATE);
const ssrHtml = warmEngine.render('dashboard', revivedBenchState, { target: 'browser' });
assert.ok(ssrHtml.includes('Ada Lovelace') && ssrHtml.includes('USD 1250.99'));

const benchArtifact = {
  contractVersion: '1.0.0',
  view: 'dashboard',
  revision: 'sha256:bench-rev-v1',
  template: PAGE_TPL,
  components: { card: CARD_COMPONENT_TPL },
  state: PORTABLE_WIRE_STATE,
};

const benchResults = [];

// 1. Cold IsomorphicBladeEngine instantiation + component registration + strict validation + render
benchResults.push(
  await runBenchmark('cold_blade_compile_and_render', 400, 40, () => {
    const eng = new IsomorphicBladeEngine();
    eng.registerComponent('card', CARD_COMPONENT_TPL);
    const state = revivePortableState(PORTABLE_WIRE_STATE);
    const html = eng.renderString(PAGE_TPL, state, { viewName: 'dashboard', target: 'browser', validate: true });
    assert.ok(html.length > 100);
  })
);

// 2. Warm IsomorphicBladeEngine cached view lookup + render (validation pre-verified)
benchResults.push(
  await runBenchmark('warm_blade_cached_render', 1200, 100, () => {
    const html = warmEngine.render('dashboard', revivedBenchState, { target: 'browser', validate: false });
    assert.ok(html.length > 100);
  })
);

// 3. CommonMark + GFM sanitized HTML render
benchResults.push(
  await runBenchmark('markdown_commonmark_sanitized_render', 1200, 100, () => {
    const html = renderMarkdownHtml(MARKDOWN_SAMPLE, { trusted: true });
    assert.ok(!html.includes('javascript:') && !html.includes('<script'));
  })
);

// 4. Lossless PortableMoney & 64-bit BigInt encode + revive + 5-Tier StatePrecedence resolve
benchResults.push(
  await runBenchmark('portable_values_and_state_precedence', 2000, 150, (i) => {
    const encoded = encodePortableValue({
      seq: 9007199254740993n + BigInt(i & 7),
      total: new PortableMoney({ amountMinor: 125099n + BigInt(i & 15), currency: 'USD', scale: 2 }),
    });
    const revived = revivePortableState(encoded);
    const coord = new StatePrecedenceCoordinator({
      initialServerState: revived,
      revision: 1,
    });
    coord.setLocalDraft('note', 'draft');
    const eff = coord.resolveEffectiveState();
    assert.equal(typeof eff.seq, 'bigint');
  })
);

// 5. Isomorphic SSR DOM Hydration (hydrateBladeView -> hydrateIsomorphicView with SSR parity check)
const hydrateDoc = new BenchDocument();
benchResults.push(
  await runBenchmark('isomorphic_dom_hydration', 500, 50, async () => {
    const root = hydrateDoc.createElement('div');
    root.innerHTML = ssrHtml;
    let mismatches = 0;
    const handle = await hydrateBladeView({
      root,
      artifact: benchArtifact,
      expectedRevision: 'sha256:bench-rev-v1',
      hydrationOptions: {
        engine: warmEngine,
        document: hydrateDoc,
        onMismatchRecovery: () => {
          mismatches += 1;
        },
      },
    });
    assert.equal(mismatches, 0);
    assert.equal(root.getAttribute('data-rawgo-hydrated'), 'true');
    await disposeBladeView(root);
  })
);

// 6. Reactive Signal Mutation + In-Place DOM Morph Re-Render
const morphDoc = new BenchDocument();
const morphRoot = morphDoc.createElement('div');
morphRoot.innerHTML = ssrHtml;
const liveHandle = hydrateIsomorphicView({
  root: morphRoot,
  artifact: benchArtifact,
  engine: warmEngine,
  document: morphDoc,
});

benchResults.push(
  await runBenchmark('reactive_signal_morph_rerender', 800, 80, (i) => {
    const cents = 125099n + BigInt((i % 50) * 100);
    liveHandle.setState({
      balance: new PortableMoney({ amountMinor: cents, currency: 'USD', scale: 2 }),
      ledgerSeq: 9007199254740993n + BigInt(i),
    });
    assert.ok(morphRoot.textContent.includes('Ada Lovelace'));
  })
);
liveHandle.dispose();

// Sanity check normalized HTML parity
assert.equal(normalizeViewHtml(ssrHtml).includes('<h2>Ada Lovelace</h2>'), true);

// ---------------------------------------------------------------------------
// 4. Deterministic Report Output
// ---------------------------------------------------------------------------

console.log('=== RawGo Upgrade 4 & 15 Frontend Isomorphic Bundle Sizes (gzipSync level=9) ===');
for (const row of sizeRows) {
  console.log(
    `  ${row.module.padEnd(28)} raw=${String(row.rawBytes).padStart(7)} B (${String(row.rawKiB).padStart(6)} KiB) | gzip=${String(row.gzipBytes).padStart(6)} B (${String(row.gzipKiB).padStart(5)} KiB)`
  );
}
console.log(
  `  ${'TOTAL'.padEnd(28)} raw=${String(totalRawBytes).padStart(7)} B (${(totalRawBytes / 1024).toFixed(2).padStart(6)} KiB) | gzip=${String(totalGzipBytes).padStart(6)} B (${(totalGzipBytes / 1024).toFixed(2).padStart(5)} KiB)`
);

console.log('\n=== RawGo Isomorphic Blade Compilation, Hydration & Reactive Morph Benchmarks ===');
for (const r of benchResults) {
  console.log(
    `  ${r.benchmark.padEnd(38)} ops/sec=${String(r.opsPerSec).padStart(8)} | p50=${String(r.p50Us).padStart(7)} us | p95=${String(r.p95Us).padStart(7)} us | p99=${String(r.p99Us).padStart(8)} us (n=${r.iterations})`
  );
}

console.log(
  '\nJSON_SUMMARY=' +
    JSON.stringify({
      bundleSizes: sizeRows,
      totals: { rawBytes: totalRawBytes, gzipBytes: totalGzipBytes },
      benchmarks: benchResults,
    })
);
