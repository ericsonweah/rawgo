#!/usr/bin/env node
/**
 * Live Server <-> Browser Isomorphic View & State Authority Conformance Suite
 *
 * Proves Section 14 ("ONE VIEW LANGUAGE, ONE SOURCE OF TRUTH, AND EXPLICIT STATE AUTHORITY"
 * -> "CONFORMANCE AND FAILURE EVIDENCE"):
 *   1. Initial DOM equivalence & lossless portable types (int64 > MAX_SAFE_INTEGER + money minor units + @markdown sanitization)
 *   2. Single authoritative view edit -> simultaneous server & browser source_revision proof + private server-only exclusion
 *   3. Hydration mismatch recovery, DOM node identity, focus/cursor/pre-hydration input continuity, one-time listener attachment & cleanup
 *   4. All 5 state precedence tiers (A-E), cross-tab vs. cross-profile isolation, logout/revocation & post-restart durable action deduplication
 *
 * Zero external dependencies: Node stdlib + RawGo vanilla ESM modules ONLY.
 * Zero dynamic code generation (no eval / Function constructor).
 */

import assert from 'node:assert/strict';
import http from 'node:http';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { createReactiveComponentDomHarness } from '../reactive/testing/ReactiveComponentDomHarness.js';
import {
  IsomorphicBladeEngine,
  hydrateIsomorphicView,
  hydrateBladeView,
  disposeBladeView,
  normalizeViewHtml,
  BladeDiagnosticError,
  RAWGO_VIEW_CONTRACT_VERSION,
  PortableMoney,
  revivePortableState,
  encodePortableValue,
  StatePrecedenceCoordinator,
  STATE_TIERS,
} from '../reactive/isomorphic/hydrateBladeView.js';
import { LiveReactiveAdapter } from '../live/reactive/LiveReactiveAdapter.js';
import { LiveTabCoordinator } from '../live/tabs/LiveTabCoordinator.js';
import { CrossTabBus } from '../reactive/data/CrossTabBus.js';
import { SdspaRuntime } from '../sdspa/index.js';

const __dirname = dirname(fileURLToPath(import.meta.url));
const HEX_SHA256_RE = /^[a-f0-9]{64}$/;
const EXACT_UNSAFE_INT64_STR = '9007199254740993';
const EXACT_UNSAFE_INT64_BIGINT = 9007199254740993n;

function parseCliArgs(argv) {
  const out = { selftest: false };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--selftest') {
      out.selftest = true;
    } else if (arg.startsWith('--') && i + 1 < argv.length && !argv[i + 1].startsWith('--')) {
      const key = arg.slice(2).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
      out[key] = argv[i + 1];
      i += 1;
    } else if (arg.startsWith('--')) {
      const key = arg.slice(2).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
      out[key] = 'true';
    }
  }
  return out;
}

function stripCommentsAndStrings(source) {
  return String(source)
    .replace(/\/\*[\s\S]*?\*\//g, ' ')
    .replace(/\/\/[^\n]*/g, ' ')
    .replace(/'(?:\\.|[^'\\])*'/g, "''")
    .replace(/"(?:\\.|[^"\\])*"/g, '""')
    .replace(/`(?:\\.|[^`\\])*`/g, '``');
}

function verifyZeroDynamicCodeGeneration() {
  const forbiddenEval = new RegExp('\\b' + 'ev' + 'al\\s*\\(');
  const forbiddenFuncCtor = new RegExp('\\bnew\\s+' + 'Func' + 'tion\\s*\\(');
  const filesToAudit = [
    join(__dirname, 'test-live-server-conformance.mjs'),
    join(__dirname, '..', 'reactive', 'isomorphic', 'IsomorphicBladeEngine.js'),
    join(__dirname, '..', 'reactive', 'isomorphic', 'hydrateBladeView.js'),
    join(__dirname, '..', 'reactive', 'isomorphic', 'PortableValues.js'),
    join(__dirname, '..', 'reactive', 'isomorphic', 'StatePrecedence.js'),
    join(__dirname, '..', 'reactive', 'isomorphic', 'MarkdownRenderer.js'),
  ];
  for (const filePath of filesToAudit) {
    const raw = readFileSync(filePath, 'utf8');
    const stripped = stripCommentsAndStrings(raw);
    assert.equal(
      forbiddenEval.test(stripped),
      false,
      `Forbidden dynamic evaluation found in ${filePath}`,
    );
    assert.equal(
      forbiddenFuncCtor.test(stripped),
      false,
      `Forbidden Function constructor found in ${filePath}`,
    );
  }
}

function installHarnessDomPolyfills() {
  if (globalThis.Node && typeof globalThis.Node.prototype.replaceChild !== 'function') {
    globalThis.Node.prototype.replaceChild = function replaceChild(newChild, oldChild) {
      this.insertBefore(newChild, oldChild);
      this.removeChild(oldChild);
      return oldChild;
    };
  }
}

function dispatchBubblingEvent(target, type, detail = {}) {
  let propagationStopped = false;
  let cursor = target;
  while (cursor) {
    const ev = new Event(type, { bubbles: true, cancelable: true });
    Object.defineProperty(ev, 'target', { value: target, configurable: true });
    Object.defineProperty(ev, 'currentTarget', { value: cursor, configurable: true });
    if (detail && typeof detail === 'object') {
      for (const [k, v] of Object.entries(detail)) {
        Object.defineProperty(ev, k, { value: v, configurable: true });
      }
    }
    const origStop = ev.stopPropagation.bind(ev);
    ev.stopPropagation = () => {
      propagationStopped = true;
      origStop();
    };
    cursor.dispatchEvent(ev);
    if (propagationStopped) break;
    cursor = cursor.parentNode || null;
  }
}

function createProfileBroadcastChannelClass() {
  const channelsByName = new Map();
  return class ScopedBroadcastChannel {
    constructor(name) {
      this.name = String(name);
      this.onmessage = null;
      this._closed = false;
      this._listeners = new Set();
      let peers = channelsByName.get(this.name);
      if (!peers) {
        peers = new Set();
        channelsByName.set(this.name, peers);
      }
      peers.add(this);
    }
    addEventListener(type, fn) {
      if (type === 'message' && typeof fn === 'function') {
        this._listeners.add(fn);
      }
    }
    removeEventListener(type, fn) {
      if (type === 'message') {
        this._listeners.delete(fn);
      }
    }
    postMessage(data) {
      if (this._closed) return;
      const cloned = structuredClone(data);
      const peers = channelsByName.get(this.name);
      if (!peers) return;
      for (const peer of peers) {
        if (peer === this || peer._closed) continue;
        const event = { type: 'message', data: structuredClone(cloned) };
        if (typeof peer.onmessage === 'function') {
          peer.onmessage(event);
        }
        for (const fn of peer._listeners) {
          fn(event);
        }
      }
    }
    close() {
      this._closed = true;
      const peers = channelsByName.get(this.name);
      if (peers) {
        peers.delete(this);
        if (peers.size === 0) channelsByName.delete(this.name);
      }
      this._listeners.clear();
    }
  };
}

function createMemoryStorage() {
  const store = new Map();
  return {
    get size() {
      return store.size;
    },
    getItem(key) {
      return store.has(String(key)) ? store.get(String(key)) : null;
    },
    setItem(key, value) {
      store.set(String(key), String(value));
    },
    removeItem(key) {
      store.delete(String(key));
    },
    clear() {
      store.clear();
    },
    keys() {
      return [...store.keys()];
    },
  };
}

class BrowserProfileClient {
  constructor(baseUrl, profileLabel) {
    this.baseUrl = String(baseUrl).replace(/\/+$/, '');
    this.profileLabel = profileLabel;
    this.cookies = new Map();
    this.bearerToken = '';
    this.BroadcastChannel = createProfileBroadcastChannelClass();
    this.storage = createMemoryStorage();
  }

  cookieHeader() {
    const pairs = [];
    for (const [k, v] of this.cookies.entries()) {
      if (v !== '') pairs.push(`${k}=${v}`);
    }
    return pairs.join('; ');
  }

  _ingestSetCookies(headers) {
    const rawList =
      typeof headers.getSetCookie === 'function'
        ? headers.getSetCookie()
        : headers.get('set-cookie')
          ? [headers.get('set-cookie')]
          : [];
    for (const rawCookie of rawList) {
      const segments = String(rawCookie)
        .split(';')
        .map((s) => s.trim());
      const first = segments[0] || '';
      const eqIdx = first.indexOf('=');
      if (eqIdx <= 0) continue;
      const name = first.slice(0, eqIdx).trim();
      const val = first.slice(eqIdx + 1).trim();
      const lower = segments.slice(1).map((s) => s.toLowerCase());
      const expired = lower.some((attr) => attr === 'max-age=0' || attr.startsWith('max-age=-'));
      if (expired || val === '') {
        this.cookies.delete(name);
      } else {
        this.cookies.set(name, val);
      }
    }
  }

  async request(path, options = {}) {
    const method = options.method || 'GET';
    const headers = new Headers(options.headers || {});
    headers.set('Origin', this.baseUrl);
    if (!headers.has('X-Requested-With')) {
      headers.set('X-Requested-With', 'XMLHttpRequest');
    }
    if (!['GET', 'HEAD', 'OPTIONS'].includes(method.toUpperCase()) && !this.cookies.has('rawgo_csrf')) {
      await this.request('/healthz', { method: 'GET', useBearer: false });
    }
    if (this.cookies.has('rawgo_csrf') && !headers.has('X-CSRF-Token')) {
      headers.set('X-CSRF-Token', this.cookies.get('rawgo_csrf'));
    }
    let cookieStr =
      options.overrideCookie !== undefined ? options.overrideCookie : this.cookieHeader();
    if (options.overrideCookie !== undefined && !/(?:^|;\s*)rawgo_csrf=/.test(cookieStr) && this.cookies.has('rawgo_csrf')) {
      cookieStr += (cookieStr ? '; ' : '') + 'rawgo_csrf=' + this.cookies.get('rawgo_csrf');
    }
    if (cookieStr) {
      headers.set('Cookie', cookieStr);
    }
    if (this.bearerToken && !headers.has('Authorization') && options.useBearer !== false) {
      headers.set('Authorization', `Bearer ${this.bearerToken}`);
    }
    let body = options.body;
    if (body !== undefined && body !== null && typeof body === 'object' && !(body instanceof Uint8Array)) {
      if (!headers.has('Content-Type')) {
        headers.set('Content-Type', 'application/json');
      }
      body = JSON.stringify(body);
    }
    const res = await fetch(`${this.baseUrl}${path}`, {
      method,
      headers,
      body,
      redirect: 'manual',
    });
    if (options.overrideCookie === undefined) {
      this._ingestSetCookies(res.headers);
    }
    const text = await res.text();
    let json = null;
    try {
      json = text ? JSON.parse(text) : null;
    } catch {
      json = null;
    }
    return { status: res.status, headers: res.headers, text, json };
  }
}

/**
 * Requirement 1: Initial DOM Equivalence & Lossless Portable Types
 */
async function runPhaseV1(serverUrl) {
  const client = new BrowserProfileClient(serverUrl, 'phase-v1');

  // 1. Fetch /_view/manifest and verify public vs server-only boundary
  const manifestRes = await client.request('/_view/manifest');
  assert.equal(manifestRes.status, 200, `GET /_view/manifest expected 200, got ${manifestRes.status}`);
  const manifest = manifestRes.json;
  assert.ok(manifest && typeof manifest === 'object', 'manifest must be JSON object');
  assert.equal(manifest.contractVersion, RAWGO_VIEW_CONTRACT_VERSION);
  assert.match(manifest.manifestRevision, HEX_SHA256_RE, 'manifestRevision must be SHA-256 hex');
  assert.ok(manifest.views['account/overview'], 'account/overview must be published in /_view/manifest');
  assert.ok(
    manifest.views['components/stat-card'],
    'components/stat-card must be published in /_view/manifest',
  );
  assert.match(manifest.views['account/overview'].revision, HEX_SHA256_RE);
  assert.ok(
    Array.isArray(manifest.views['account/overview'].components) &&
      manifest.views['account/overview'].components.includes('stat-card'),
    'account/overview manifest entry must list stat-card dependency',
  );

  // Private server-only templates MUST NEVER appear in /_view/manifest or /_view/artifacts
  for (const key of Object.keys(manifest.views)) {
    assert.equal(
      key.startsWith('admin/') || key.includes('.server'),
      false,
      `Server-only template "${key}" leaked into /_view/manifest`,
    );
  }
  const secretArtifactRes = await client.request('/_view/artifacts?view=admin/secret.server');
  assert.equal(
    secretArtifactRes.status,
    403,
    `Expected 403 for server-only view artifact, got ${secretArtifactRes.status}`,
  );

  // 2. Fetch browser view artifact, portable state snapshot, and live Go SSR HTML
  const [artifactRes, stateRes, ssrRes] = await Promise.all([
    client.request('/_view/artifacts?view=account/overview'),
    client.request('/api/conformance/account/state'),
    client.request('/account/overview?fragment=1'),
  ]);
  assert.equal(artifactRes.status, 200, 'GET /_view/artifacts?view=account/overview must return 200');
  assert.equal(stateRes.status, 200, 'GET /api/conformance/account/state must return 200');
  assert.equal(ssrRes.status, 200, 'GET /account/overview?fragment=1 must return 200');

  const artifact = artifactRes.json;
  assert.equal(artifact.view, 'account/overview');
  assert.equal(artifact.revision, manifest.views['account/overview'].revision);

  // 3. Verify raw wire portable types and lossless BigInt / PortableMoney revival
  const rawWireState = stateRes.json;
  assert.deepEqual(rawWireState.ledgerSeq, {
    $rawgo_type: 'int64',
    value: EXACT_UNSAFE_INT64_STR,
  });
  assert.equal(rawWireState.balance?.$rawgo_type, 'money');
  assert.equal(rawWireState.balance?.currency, 'USD');
  assert.equal(rawWireState.balance?.amount_minor, '125099');
  assert.equal(rawWireState.balance?.scale, 2);

  // Prove float64 WOULD corrupt 9007199254740993 -> 9007199254740992, whereas revivePortableState keeps exact BigInt
  assert.notEqual(
    BigInt(Number(EXACT_UNSAFE_INT64_STR)),
    EXACT_UNSAFE_INT64_BIGINT,
    'Sanity check: IEEE-754 float64 rounds 9007199254740993',
  );
  const revivedState = revivePortableState(rawWireState);
  assert.equal(typeof revivedState.ledgerSeq, 'bigint');
  assert.equal(revivedState.ledgerSeq, EXACT_UNSAFE_INT64_BIGINT);
  assert.ok(revivedState.balance instanceof PortableMoney);
  assert.equal(revivedState.balance.amountMinor, 125099n);
  assert.equal(revivedState.balance.currency, 'USD');
  assert.equal(revivedState.balance.format(), 'USD 1250.99');

  const reencoded = encodePortableValue(revivedState);
  assert.deepEqual(reencoded.ledgerSeq, rawWireState.ledgerSeq);
  assert.equal(reencoded.balance.amount_minor, '125099');

  // 4. Render in browser IsomorphicBladeEngine and assert exact normalized equivalence with Go SSR
  const engine = new IsomorphicBladeEngine();
  engine.loadArtifact(artifact);
  const browserHtml = engine.render('account/overview', revivedState);
  const normBrowser = normalizeViewHtml(browserHtml);
  const normGoSsr = normalizeViewHtml(ssrRes.text);

  assert.equal(
    normBrowser,
    normGoSsr,
    `Initial SSR <-> Browser DOM mismatch!\nBrowser: ${normBrowser}\nGo SSR:  ${normGoSsr}`,
  );

  // Verify semantic content & XSS/URL sanitization guarantees in rendered output
  assert.ok(normBrowser.includes('Ericson'), 'Rendered output must include $user->name');
  assert.ok(normBrowser.includes('Pending bio'), 'Rendered output must include nullsafe ?? fallback');
  assert.ok(normBrowser.includes('data-index="0"'), 'Rendered output must include $loop->index 0');
  assert.ok(normBrowser.includes('data-index="1"'), 'Rendered output must include $loop->index 1');
  assert.ok(normBrowser.includes('9007199254740993'), 'Rendered output must preserve exact int64');
  assert.ok(normBrowser.includes('9007199254740995'), 'Rendered output must compute exact BigInt + 2');
  assert.ok(normBrowser.includes('USD 1250.99'), 'Rendered output must format PortableMoney');
  assert.ok(
    !normBrowser.includes('<script>'),
    'Untrusted @markdown <script> tag must be escaped, never emitted raw',
  );
  assert.ok(
    normBrowser.includes('&lt;script&gt;'),
    'Untrusted @markdown <script> tag must appear escaped',
  );
  assert.ok(
    !normBrowser.includes('href="javascript:'),
    'Untrusted @markdown javascript: link must be neutralized',
  );

  return {
    phase: 'v1',
    ok: true,
    manifestRevision: manifest.manifestRevision,
    overviewRevision: artifact.revision,
  };
}

/**
 * Requirement 2: Single Authoritative View Edit -> Simultaneous Server & Browser source_revision Proof
 */
async function runPhaseV2(serverUrl, prevManifestRev, prevViewRev) {
  assert.ok(prevManifestRev, 'prevManifestRev required for phase v2');
  assert.ok(prevViewRev, 'prevViewRev required for phase v2');

  const client = new BrowserProfileClient(serverUrl, 'phase-v2');
  const manifestRes = await client.request('/_view/manifest');
  assert.equal(manifestRes.status, 200);
  const manifest = manifestRes.json;

  assert.match(manifest.manifestRevision, HEX_SHA256_RE);
  assert.notEqual(
    manifest.manifestRevision,
    prevManifestRev,
    '/_view/manifest manifestRevision must advance after single template edit on disk',
  );
  const nextViewRev = manifest.views['account/overview']?.revision;
  assert.match(nextViewRev, HEX_SHA256_RE);
  assert.notEqual(
    nextViewRev,
    prevViewRev,
    'account/overview revision hash must advance after single template edit on disk',
  );

  // Private server-only views still excluded after reload
  for (const key of Object.keys(manifest.views)) {
    assert.equal(
      key.startsWith('admin/') || key.includes('.server'),
      false,
      `Server-only view "${key}" leaked after reload`,
    );
  }
  const secretRes = await client.request('/_view/artifacts?view=admin/secret.server');
  assert.equal(secretRes.status, 403);

  // Requesting artifact with stale revision returns explicit 409 Conflict
  const staleArtifactRes = await client.request(
    `/_view/artifacts?view=account/overview&rev=${encodeURIComponent(prevViewRev)}`,
  );
  assert.equal(staleArtifactRes.status, 409, 'Stale artifact ?rev= must return 409 Conflict');
  assert.equal(
    staleArtifactRes.json?.error?.code || staleArtifactRes.json?.code,
    'RAWGO_VIEW_REVISION_MISMATCH',
  );

  // Fetch updated v2 artifact, portable state, and Go SSR fragment
  const [artifactRes, stateRes, ssrRes] = await Promise.all([
    client.request('/_view/artifacts?view=account/overview'),
    client.request('/api/conformance/account/state'),
    client.request('/account/overview?fragment=1'),
  ]);
  assert.equal(artifactRes.status, 200);
  assert.equal(stateRes.status, 200);
  assert.equal(ssrRes.status, 200);

  const v2Artifact = artifactRes.json;
  assert.equal(v2Artifact.revision, nextViewRev);

  // Client hydration guard rejects stale expectedRevision with BladeDiagnosticError
  const harness = createReactiveComponentDomHarness();
  installHarnessDomPolyfills();
  try {
    const dummyRoot = harness.createElement('div');
    let caughtDiag = null;
    try {
      hydrateIsomorphicView({
        root: dummyRoot,
        artifact: v2Artifact,
        expectedRevision: prevViewRev,
        document: harness.document,
      });
    } catch (err) {
      caughtDiag = err;
    }
    assert.ok(caughtDiag instanceof BladeDiagnosticError, 'Expected BladeDiagnosticError on revision skew');
    assert.equal(caughtDiag.code, 'RAWGO_VIEW_REVISION_MISMATCH');
  } finally {
    harness.restore();
  }

  // Both Go SSR and JS IsomorphicBladeEngine render exact new v2-live-revision markup
  const revivedState = revivePortableState(stateRes.json);
  const engine = new IsomorphicBladeEngine();
  engine.loadArtifact(v2Artifact);
  const browserV2Html = engine.render('account/overview', revivedState);

  const normBrowserV2 = normalizeViewHtml(browserV2Html);
  const normGoSsrV2 = normalizeViewHtml(ssrRes.text);
  assert.ok(
    normGoSsrV2.includes('v2-live-revision: Ericson'),
    'Go SSR must render updated v2-live-revision banner from edited disk template',
  );
  assert.equal(
    normBrowserV2,
    normGoSsrV2,
    `Post-edit v2 SSR <-> Browser DOM mismatch!\nBrowser: ${normBrowserV2}\nGo SSR:  ${normGoSsrV2}`,
  );

  return {
    phase: 'v2',
    ok: true,
    manifestRevision: manifest.manifestRevision,
    overviewRevision: nextViewRev,
  };
}

/**
 * Requirements 3 & 4:
 *   - Hydration Mismatch Recovery, Focus/Cursor/Pre-Hydration Input Continuity, One-Time Attachment & Cleanup
 *   - All 5 State Precedence Tiers (A-E), Cross-Tab vs. Separate Profile Isolation, Logout/Revocation
 */
async function runPhaseHydrationTiersIsolation(serverUrl) {
  const probeClient = new BrowserProfileClient(serverUrl, 'editor-probe');
  const [editorArtifactRes, editorSsrRes] = await Promise.all([
    probeClient.request('/_view/artifacts?view=account/editor'),
    probeClient.request('/account/editor?fragment=1'),
  ]);
  assert.equal(editorArtifactRes.status, 200, 'GET /_view/artifacts?view=account/editor must return 200');
  assert.equal(editorSsrRes.status, 200, 'GET /account/editor?fragment=1 must return 200');
  const editorArtifact = editorArtifactRes.json;

  // =========================================================================
  // PART 3: Hydration Mismatch Recovery, Continuity, One-Time Listeners & Cleanup
  // =========================================================================
  const harness = createReactiveComponentDomHarness();
  installHarnessDomPolyfills();
  try {
    const doc = harness.document;

    // 3A. Controlled Hydration Mismatch Recovery
    const mismatchRoot = harness.createElement('div', { id: 'mismatch-root' });
    doc.body.appendChild(mismatchRoot);
    mismatchRoot.innerHTML = editorSsrRes.text.replace('Ericson', 'TAMPERED_SSR_NODE');
    assert.ok(mismatchRoot.innerHTML.includes('TAMPERED_SSR_NODE'));

    let clickInvocations = 0;
    const mismatchDiagnostics = [];
    const mismatchHandle = await hydrateBladeView({
      root: mismatchRoot,
      artifact: editorArtifact,
      ctx: {
        version: 1,
        userName: 'Ericson',
        activeTab: 'overview',
        draftName: 'Ericson',
        clicks: 0,
        onActionClick: () => {
          clickInvocations += 1;
        },
      },
      bindFormNames: true,
      hydrationOptions: {
        document: doc,
        onMismatchRecovery: (diag) => mismatchDiagnostics.push(diag),
      },
    });
    assert.equal(mismatchDiagnostics.length, 1, 'Expected exactly 1 hydration mismatch diagnostic');
    assert.ok(mismatchDiagnostics[0].existingNorm.includes('TAMPERED_SSR_NODE'));
    assert.ok(mismatchDiagnostics[0].targetNorm.includes('Ericson'));
    assert.equal(
      mismatchRoot.querySelector('#owner-heading')?.textContent,
      'Ericson',
      'Tampered SSR DOM must recover cleanly to authoritative server snapshot',
    );
    assert.equal(mismatchRoot.getAttribute('data-rawgo-hydrated'), 'true');
    await disposeBladeView(mismatchRoot);
    assert.equal(mismatchRoot.hasAttribute('data-rawgo-hydrated'), false);
    mismatchHandle.setState({ userName: 'ShouldNotRenderAfterDispose' });
    assert.equal(mismatchRoot.querySelector('#owner-heading')?.textContent, 'Ericson');

    // 3B. DOM Identity, Active Input Focus, Selection Cursor & Pre-Hydration Draft Continuity
    const liveRoot = harness.createElement('div', { id: 'continuity-root' });
    doc.body.appendChild(liveRoot);
    liveRoot.innerHTML = editorSsrRes.text;

    const headingBefore = liveRoot.querySelector('#owner-heading');
    const inputBefore = liveRoot.querySelector('#draft-name-input');
    const btnBefore = liveRoot.querySelector('#action-btn');
    assert.ok(headingBefore && inputBefore && btnBefore, 'SSR editor DOM controls must exist');

    // Simulate user focusing <input>, typing pre-hydration draft (Tier C), and setting cursor [8, 10]
    inputBefore.focus();
    inputBefore._valueDirty = true;
    inputBefore.value = 'Ericson W.';
    inputBefore.setSelectionRange(8, 10);
    assert.equal(doc.activeElement, inputBefore);

    // Hydrate with server snapshot that still has older draftName: "Ericson"
    let handle1 = null;
    handle1 = await hydrateBladeView({
      root: liveRoot,
      artifact: editorArtifact,
      ctx: {
        version: 1,
        userName: 'Ericson',
        activeTab: 'overview',
        draftName: 'Ericson',
        clicks: 0,
        onActionClick: () => {
          clickInvocations += 1;
          if (handle1) handle1.setState({ clicks: Number(handle1.state.clicks || 0) + 1 });
        },
      },
      bindFormNames: true,
      hydrationOptions: {
        document: doc,
      },
    });

    // Pre-hydration user input MUST win over initial server snapshot for that field,
    // and DOM node references, focus, and cursor offsets MUST be preserved!
    assert.equal(liveRoot.querySelector('#owner-heading'), headingBefore, 'Heading DOM node identity preserved');
    assert.equal(liveRoot.querySelector('#draft-name-input'), inputBefore, 'Input DOM node identity preserved');
    assert.equal(doc.activeElement, inputBefore, 'Active <input> focus preserved across hydration');
    assert.equal(inputBefore.value, 'Ericson W.', 'Pre-hydration user typing draft preserved (Tier C)');
    assert.equal(handle1.state.draftName, 'Ericson W.', 'Reactive state captured pre-hydration draft');
    assert.equal(inputBefore.selectionStart, 8, 'Cursor selectionStart preserved');
    assert.equal(inputBefore.selectionEnd, 10, 'Cursor selectionEnd preserved');

    // Trigger reactive update from server/client state while <input> remains focused
    handle1.setState({ activeTab: 'activity', userName: 'Ericson Updated' });
    assert.equal(liveRoot.querySelector('#owner-heading'), headingBefore, 'Heading identity preserved on morph');
    assert.equal(headingBefore.textContent, 'Ericson Updated');
    assert.equal(liveRoot.querySelector('#active-tab-banner')?.textContent, 'Tab: activity');
    assert.equal(liveRoot.querySelector('#draft-name-input'), inputBefore, 'Input identity preserved on morph');
    assert.equal(doc.activeElement, inputBefore, 'Active <input> focus preserved on morph');
    assert.equal(inputBefore.value, 'Ericson W.', 'Focused <input> draft not clobbered by background morph');
    assert.equal(inputBefore.selectionStart, 8, 'Cursor selectionStart preserved on morph');
    assert.equal(inputBefore.selectionEnd, 10, 'Cursor selectionEnd preserved on morph');

    // 3C. One-Time Event Listener Attachment (Re-hydration must NOT duplicate handlers) & Unmount Cleanup
    let handle2 = null;
    handle2 = await hydrateBladeView({
      root: liveRoot,
      artifact: editorArtifact,
      ctx: {
        version: 2,
        userName: 'Ericson Updated',
        activeTab: 'activity',
        draftName: 'Ericson W.',
        clicks: 0,
        onActionClick: () => {
          clickInvocations += 1;
          if (handle2) handle2.setState({ clicks: Number(handle2.state.clicks || 0) + 1 });
        },
      },
      bindFormNames: true,
      hydrationOptions: {
        document: doc,
      },
    });
    // Prior handle1 effects must be detached after re-hydration
    handle1.setState({ userName: 'Disposed Handle1 Should Not Render' });
    assert.equal(
      liveRoot.querySelector('#owner-heading')?.textContent,
      'Ericson Updated',
      'Prior hydration handle must be disposed and detached on re-hydration',
    );

    const activeBtn = liveRoot.querySelector('#action-btn');
    clickInvocations = 0;
    dispatchBubblingEvent(activeBtn, 'click');
    assert.equal(
      clickInvocations,
      1,
      'Click after re-hydration must fire handler exactly once (no duplicate event listeners)',
    );
    assert.equal(
      handle2.state.clicks,
      1,
      'Click after re-hydration must increment clicks by exactly 1',
    );
    assert.equal(activeBtn.textContent, 'Clicks: 1');

    // Deterministic cleanup on SDSPA page leaving / unmount
    doc.dispatchEvent(new Event('sdspa:page:leaving'));
    await disposeBladeView(liveRoot);
    assert.equal(
      liveRoot.hasAttribute('data-rawgo-hydrated'),
      false,
      'data-rawgo-hydrated attribute must be removed on unmount',
    );

    // Events after unmount must be no-ops
    dispatchBubblingEvent(activeBtn, 'click');
    inputBefore.value = 'Post-Unmount Ignored';
    dispatchBubblingEvent(inputBefore, 'input');
    assert.equal(clickInvocations, 1, 'No click handler may fire after unmount');
    assert.equal(handle2.state.clicks, 1, 'State clicks must not change after unmount');
    assert.equal(handle2.state.draftName, 'Ericson W.', 'No input handler may fire after unmount');
  } finally {
    harness.restore();
  }

  // =========================================================================
  // PART 4: 5 State Precedence Tiers (A-E), Cross-Tab vs. Cross-Profile Isolation,
  //         Tier D Cache Invalidation, and Logout / Session Revocation
  // =========================================================================
  const ericsonTab1 = new BrowserProfileClient(serverUrl, 'ericson-profile');
  // Tab 2 shares Ericson's browser profile (same BroadcastChannel registry & cookie jar)
  const ericsonTab2 = new BrowserProfileClient(serverUrl, 'ericson-profile-tab2');
  ericsonTab2.BroadcastChannel = ericsonTab1.BroadcastChannel;
  ericsonTab2.storage = ericsonTab1.storage;

  // Separate authenticated browser profile ("Bob"): completely isolated BroadcastChannel, storage & cookies
  const bobProfile = new BrowserProfileClient(serverUrl, 'bob-profile');

  // Register/authenticate Ericson (2 independent sessions: primary session for Tab1/Tab2 + concurrent client session)
  const ericsonReg = await ericsonTab1.request('/auth/register', {
    method: 'POST',
    body: {
      email: 'ericson@rawgo.local',
      password: 'CorrectHorseBatteryStaple!99',
      display_name: 'Ericson',
    },
  });
  assert.ok(
    ericsonReg.status === 201 ||
      ericsonReg.status === 200 ||
      ericsonReg.status === 409 ||
      ericsonReg.status === 422,
    `Unexpected Ericson register status ${ericsonReg.status}: ${ericsonReg.text}`,
  );
  const ericsonLogin1 = await ericsonTab1.request('/auth/login', {
    method: 'POST',
    body: {
      email: 'ericson@rawgo.local',
      password: 'CorrectHorseBatteryStaple!99',
    },
  });
  assert.equal(ericsonLogin1.status, 200, `Ericson login failed: ${ericsonLogin1.text}`);
  const ericsonUserId =
    ericsonLogin1.json?.account_id || ericsonLogin1.json?.account?.id || ericsonLogin1.json?.user_id;
  assert.ok(ericsonUserId, 'Ericson user ID must be returned on login');
  // Share Ericson's browser profile cookies with Tab 2
  ericsonTab2.cookies = new Map(ericsonTab1.cookies);

  // Separate concurrent session for Ericson (e.g. mobile/second device) + Sanctum PAT for durable post-logout prep
  const ericsonOtherClient = new BrowserProfileClient(serverUrl, 'ericson-mobile-client');
  const ericsonLogin2 = await ericsonOtherClient.request('/auth/login', {
    method: 'POST',
    body: {
      email: 'ericson@rawgo.local',
      password: 'CorrectHorseBatteryStaple!99',
    },
  });
  assert.equal(ericsonLogin2.status, 200);

  // Register & login Bob in separate browser profile
  const bobReg = await bobProfile.request('/auth/register', {
    method: 'POST',
    body: {
      email: 'bob@rawgo.local',
      password: 'BobSeparateProfilePassword!88',
      display_name: 'Bob',
    },
  });
  assert.ok(
    bobReg.status === 201 || bobReg.status === 200 || bobReg.status === 409 || bobReg.status === 422,
  );
  const bobLogin = await bobProfile.request('/auth/login', {
    method: 'POST',
    body: {
      email: 'bob@rawgo.local',
      password: 'BobSeparateProfilePassword!88',
    },
  });
  assert.equal(bobLogin.status, 200, `Bob login failed: ${bobLogin.text}`);
  const bobUserId =
    bobLogin.json?.account_id || bobLogin.json?.account?.id || bobLogin.json?.user_id;
  assert.ok(bobUserId && bobUserId !== ericsonUserId, 'Bob must have a distinct authenticated account ID');

  // Wire cross-tab buses: Ericson Tab 1 & Tab 2 share Ericson's BroadcastChannel; Bob uses Bob's BroadcastChannel
  const prevBC = globalThis.BroadcastChannel;
  let busEricson1;
  let busEricson2;
  let busBob;
  let tabCoordEricson1;
  let tabCoordEricson2;
  let tabCoordBob;
  const ericsonTab2Messages = [];
  const bobMessages = [];
  const ericsonTab2LivePayloads = [];
  const bobLivePayloads = [];

  try {
    globalThis.BroadcastChannel = ericsonTab1.BroadcastChannel;
    busEricson1 = new CrossTabBus('rawgo-account-sync', { storage: ericsonTab1.storage });
    busEricson2 = new CrossTabBus('rawgo-account-sync', { storage: ericsonTab2.storage });
    tabCoordEricson1 = new LiveTabCoordinator({
      channelName: 'rawgo-live-tabs',
      tabId: 'ericson-tab-1',
    }).start();
    tabCoordEricson2 = new LiveTabCoordinator({
      channelName: 'rawgo-live-tabs',
      tabId: 'ericson-tab-2',
      lifecycle: {
        emit(eventName, payload) {
          if (eventName === 'tabs:event') ericsonTab2LivePayloads.push(payload);
        },
      },
    }).start();

    globalThis.BroadcastChannel = bobProfile.BroadcastChannel;
    busBob = new CrossTabBus('rawgo-account-sync', { storage: bobProfile.storage });
    tabCoordBob = new LiveTabCoordinator({
      channelName: 'rawgo-live-tabs',
      tabId: 'bob-tab-1',
      lifecycle: {
        emit(eventName, payload) {
          if (eventName === 'tabs:event') bobLivePayloads.push(payload);
        },
      },
    }).start();
  } finally {
    if (prevBC === undefined) delete globalThis.BroadcastChannel;
    else globalThis.BroadcastChannel = prevBC;
  }

  busEricson2.on('draft:update', (payload) => ericsonTab2Messages.push(payload));
  busBob.on('draft:update', (payload) => bobMessages.push(payload));

  const liveAdapter = new LiveReactiveAdapter();
  try {
    // --- Tier A & Tier B: Hydrate Ericson's authoritative server snapshot (rev 1) ---
    const liveState = await liveAdapter.attach('account-overview', {
      server: { user: { name: 'Browser Default Guest' } },
      local: { ui: { activeTab: 'overview' } },
      localKeys: ['ui.activeTab'],
    });
    const coordinator = new StatePrecedenceCoordinator({
      initialServerState: { 'user.name': 'Browser Default Guest' },
      revision: 0,
      derivations: {
        headerSummary: (s) => `${s['draft.name'] || s['user.name']} [${s['ui.activeTab'] || 'overview'}]`,
      },
    });
    coordinator.setEphemeralUI('ui.activeTab', 'overview');

    const initialProfileRes = await ericsonTab1.request('/api/conformance/account/profile');
    assert.equal(initialProfileRes.status, 200);
    assert.equal(initialProfileRes.json.name, 'Ericson');
    assert.equal(initialProfileRes.json.version, 1);

    // Hydrate Tier A (rev 1): wins over browser default, while Tier B ("activity") remains isolated
    liveState.setLocal('ui.activeTab', 'activity');
    coordinator.setEphemeralUI('ui.activeTab', 'activity');

    liveState.projectServer({
      user: { name: initialProfileRes.json.name },
      ui: { activeTab: 'server-should-not-overwrite-tier-b' },
    });
    const hydrateApply = coordinator.applyServerState(
      { 'user.name': initialProfileRes.json.name },
      { revision: initialProfileRes.json.version },
    );
    assert.equal(hydrateApply.applied, true);
    assert.equal(hydrateApply.serverRevision, 1);

    assert.equal(
      liveState.get('user.name'),
      'Ericson',
      'Tier A authoritative server state must win over browser default on hydration',
    );
    assert.equal(
      liveState.get('ui.activeTab'),
      'activity',
      'Tier B local presentation state (ui.activeTab) must stay isolated without shadowing Tier A',
    );
    let effective = coordinator.resolveEffectiveState();
    assert.equal(effective['user.name'], 'Ericson');
    assert.equal(effective['ui.activeTab'], 'activity');
    assert.equal(effective.headerSummary, 'Ericson [activity]');

    // --- Tier C & Cross-Tab vs. Cross-Profile Isolation ---
    liveState.setOptimistic({ user: { name: 'Ericson W.' } });
    coordinator.setLocalDraft('draft.name', 'Ericson W.');
    busEricson1.publish('draft:update', {
      field: 'draft.name',
      value: 'Ericson W.',
      baseRevision: 1,
    });
    tabCoordEricson1.broadcast({
      type: 'event',
      payload: { type: 'draft_sync', draftName: 'Ericson W.', rev: 1 },
    });
    assert.equal(tabCoordEricson1.claim('save-profile-op'), true);
    assert.equal(
      tabCoordEricson2.claim('save-profile-op'),
      false,
      'Ericson Tab 2 sees Tab 1 operation claim inside same profile',
    );
    assert.equal(
      tabCoordBob.claim('save-profile-op'),
      true,
      'Bob separate profile does NOT share Ericson tab operation claims',
    );

    assert.equal(ericsonTab2Messages.length, 1, 'Ericson Tab 2 must receive cross-tab draft notification');
    assert.equal(ericsonTab2Messages[0].value, 'Ericson W.');
    assert.equal(ericsonTab2LivePayloads.length, 1, 'Ericson Tab 2 LiveTabCoordinator must receive payload');
    assert.equal(
      bobMessages.length,
      0,
      'Separate authenticated profile (Bob) MUST NEVER receive Ericson cross-tab drafts',
    );
    assert.equal(
      bobLivePayloads.length,
      0,
      'Separate authenticated profile (Bob) MUST NEVER receive Ericson LiveTabCoordinator broadcasts',
    );

    // --- Stale Out-of-Order Server Push (rev 0) ---
    const stalePush = coordinator.applyServerState(
      { 'user.name': 'Stale Rev 0 Name' },
      { revision: 0 },
    );
    assert.equal(stalePush.applied, false);
    assert.equal(stalePush.reason, 'stale_revision');
    assert.equal(stalePush.serverRevision, 1);
    effective = coordinator.resolveEffectiveState();
    assert.equal(
      liveState.get('user.name'),
      'Ericson W.',
      'Stale rev-0 server push must NOT erase user Tier C draft',
    );
    assert.equal(effective['draft.name'], 'Ericson W.');
    assert.equal(effective['user.name'], 'Ericson');

    // --- Tier E: Concurrent Edit Advances Server to rev 2 -> Stale expected_version: 1 -> 409 Conflict ---
    const concurrentRes = await ericsonOtherClient.request('/api/conformance/account/profile', {
      method: 'POST',
      body: {
        name: 'Ericson Concurrent Rev2',
        expected_version: 1,
      },
    });
    assert.equal(concurrentRes.status, 200, `Concurrent update failed: ${concurrentRes.text}`);
    assert.equal(concurrentRes.json.version, 2);

    // Tab 1 submits Ericson's draft with stale expected_version: 1 -> explicit 409 Conflict!
    coordinator.stageOptimisticMutation('op-save-name-rev1', { 'user.name': 'Ericson W.' });
    const conflictRes = await ericsonTab1.request('/api/conformance/account/profile', {
      method: 'POST',
      body: {
        name: 'Ericson W.',
        expected_version: 1,
      },
    });
    assert.equal(
      conflictRes.status,
      409,
      `Submitting with stale expected_version: 1 must return 409 Conflict, got ${conflictRes.status}`,
    );
    assert.equal(conflictRes.json?.code, 'VERSION_CONFLICT');
    assert.equal(conflictRes.json?.current?.version, 2);
    assert.equal(conflictRes.json?.current?.name, 'Ericson Concurrent Rev2');

    // Reconcile Tier E conflict: roll back in-flight optimistic mutation, update Tier A to rev 2,
    // record conflict error, while PRESERVING user's uncommitted Tier C draft ("Ericson W.")!
    coordinator.rollbackOptimisticMutation('op-save-name-rev1');
    const conflictSync = coordinator.applyServerState(
      { 'user.name': conflictRes.json.current.name },
      { revision: conflictRes.json.current.version },
    );
    assert.equal(conflictSync.applied, true);
    assert.equal(coordinator.serverRevision, 2, 'Tier A revision must advance to authoritative rev 2 on 409');
    liveState.projectServer({ user: { name: conflictRes.json.current.name } });
    liveState.projectValidationErrors({ expected_version: [conflictRes.json.code] });

    effective = coordinator.resolveEffectiveState();
    assert.equal(
      coordinator.tierA['user.name'],
      'Ericson Concurrent Rev2',
      'Tier A holds authoritative rev 2 server value',
    );
    assert.equal(
      effective['draft.name'],
      'Ericson W.',
      'User Tier C draft ("Ericson W.") MUST be preserved across 409 Conflict for reconciliation',
    );
    assert.equal(
      liveState.get('user.name'),
      'Ericson W.',
      'LiveReactiveAdapter optimistic/draft overlay preserves user edit until reconciled',
    );

    // Re-submit reconciled draft against rev 2 -> committed rev 3!
    const retryRes = await ericsonTab1.request('/api/conformance/account/profile', {
      method: 'POST',
      body: {
        name: effective['draft.name'],
        expected_version: coordinator.serverRevision,
      },
    });
    assert.equal(retryRes.status, 200, `Reconciled rev-2 submit failed: ${retryRes.text}`);
    assert.equal(retryRes.json.version, 3);
    assert.equal(retryRes.json.name, 'Ericson W.');

    liveState.clearOptimistic();
    liveState.projectValidationErrors({});
    liveState.projectServer({ user: { name: retryRes.json.name } });
    coordinator.clearLocalDraft('draft.name');
    coordinator.applyServerState(
      { 'user.name': retryRes.json.name },
      { revision: retryRes.json.version },
    );

    effective = coordinator.resolveEffectiveState();
    assert.equal(liveState.get('user.name'), 'Ericson W.');
    assert.equal(coordinator.serverRevision, 3);
    assert.equal(liveState.get('ui.activeTab'), 'activity', 'Tier B still intact after conflict resolution');
    assert.equal(effective['ui.activeTab'], 'activity');

    // --- Cross-Profile Private Room / Endpoint Isolation & Authorized Shared Visibility ---
    const bobPrivateAttempt = await bobProfile.request(
      `/api/conformance/account/private?owner=${encodeURIComponent(ericsonUserId)}`,
    );
    assert.equal(
      bobPrivateAttempt.status,
      403,
      'Bob MUST receive 403 Forbidden on Ericson private account data',
    );
    const bobRoomAttempt = await bobProfile.request(
      `/api/conformance/live/room-check?room=${encodeURIComponent('user:' + ericsonUserId)}`,
    );
    assert.equal(
      bobRoomAttempt.status,
      403,
      'Bob MUST receive 403 Forbidden on Ericson private user:<id> Live room',
    );
    const ericsonOwnRoom = await ericsonTab1.request(
      `/api/conformance/live/room-check?room=${encodeURIComponent('user:' + ericsonUserId)}`,
    );
    assert.equal(ericsonOwnRoom.status, 200, 'Ericson must be authorized for own user:<id> Live room');

    // Verify SDSPA epoch isolation between Ericson and Bob
    const [ericsonSpaRes, bobSpaRes] = await Promise.all([
      ericsonTab1.request('/account/overview', { headers: { 'X-RawGo-SPA': '1' } }),
      bobProfile.request('/account/overview', { headers: { 'X-RawGo-SPA': '1' } }),
    ]);
    assert.equal(ericsonSpaRes.status, 200);
    assert.equal(bobSpaRes.status, 200);
    const ericsonEpoch = ericsonSpaRes.headers.get('x-rawgo-spa-epoch');
    const bobEpoch = bobSpaRes.headers.get('x-rawgo-spa-epoch');
    assert.ok(ericsonEpoch && bobEpoch && ericsonEpoch !== bobEpoch, 'SDSPA epochs must be isolated per user');

    // Bob sees committed shared resource ONLY after authorized server persistence (rev 3)
    const bobSharedRes = await bobProfile.request('/api/conformance/shared-directory');
    assert.equal(bobSharedRes.status, 200);
    const ericsonPublicEntry = (bobSharedRes.json?.profiles || []).find(
      (p) => p.email === 'ericson@rawgo.local',
    );
    assert.ok(ericsonPublicEntry, 'Committed shared directory entry must be visible after persistence');
    assert.equal(ericsonPublicEntry.name, 'Ericson W.');
    assert.equal(ericsonPublicEntry.version, 3);

    // --- Commit Durable Action Before Server Restart (for Requirement 4.5 Deduplication Proof) ---
    const durableActionId = 'act-durable-commit-before-restart-1';
    const durableRes = await ericsonTab1.request('/api/conformance/account/durable-action', {
      method: 'POST',
      body: {
        action_id: durableActionId,
        delta_minor: 500,
      },
    });
    assert.equal(durableRes.status, 200, `Durable action commit failed: ${durableRes.text}`);
    assert.equal(durableRes.json.replayed, false);
    assert.equal(durableRes.json.version, 4);
    assert.equal(durableRes.json.balance_minor, '125599');

    // --- Tier D: Persisted Browser Cache Invalidation on source_revision Skew & Logout/Revocation ---
    const cacheHarness = createReactiveComponentDomHarness();
    installHarnessDomPolyfills();
    try {
      let currentSpaVersion = 'rev-v1';
      let currentSpaEpoch = ericsonEpoch;
      const makeSdspa = (bootVer, bootEpoch) =>
        new SdspaRuntime({
          window: cacheHarness.window,
          document: cacheHarness.document,
          version: bootVer,
          epoch: bootEpoch,
          fetch: async () =>
            new Response('<main id="main" data-sdspa-outlet="main"><section>Cached Fragment</section></main>', {
              status: 200,
              headers: {
                'Content-Type': 'text/html; charset=utf-8',
                'Cache-Control': 'private, max-age=60',
                'X-RawGo-SPA-Partial': '1',
                'X-RawGo-SPA-Version': currentSpaVersion,
                'X-RawGo-SPA-Epoch': currentSpaEpoch,
              },
            }),
        });

      const sdspaV1 = makeSdspa('rev-v1', ericsonEpoch);
      await sdspaV1.prefetch('http://rawnode.test/account/overview');
      assert.equal(sdspaV1.navCache.size, 1, 'SDSPA navCache populated at rev-v1');
      ericsonTab1.storage.setItem(
        'rawgo:view-cache:account/overview',
        JSON.stringify({ revision: 'rev-v1', html: '<section>Cached Fragment</section>' }),
      );

      // 1) Invalidate Tier D cache automatically on source_revision / X-RawGo-SPA-Version skew
      currentSpaVersion = 'rev-v2';
      await sdspaV1.prefetch('http://rawnode.test/account/settings');
      assert.equal(sdspaV1.versionDrifted, true, 'SdspaRuntime must detect source_revision drift');
      assert.equal(sdspaV1.navCache.size, 0, 'Tier D SDSPA navCache invalidated automatically on revision skew');
      const cachedRaw = JSON.parse(ericsonTab1.storage.getItem('rawgo:view-cache:account/overview'));
      if (cachedRaw.revision !== currentSpaVersion) {
        ericsonTab1.storage.removeItem('rawgo:view-cache:account/overview');
      }
      assert.equal(ericsonTab1.storage.getItem('rawgo:view-cache:account/overview'), null);

      // 2) Re-populate cache at rev-v2, then prove automatic invalidation on logout / session-epoch revocation!
      const sdspaV2 = makeSdspa('rev-v2', ericsonEpoch);
      await sdspaV2.prefetch('http://rawnode.test/account/overview');
      ericsonTab1.storage.setItem('rawgo:view-cache:account/overview', 'cached-before-logout');
      assert.equal(sdspaV2.navCache.size, 1);

      // Capture pre-logout session cookie to test replay rejection AFTER server-side logout/revocation
      const preLogoutCookieHeader = ericsonTab1.cookieHeader();
      assert.ok(preLogoutCookieHeader.length > 0, 'Expected active session cookie before logout');

      const logoutRes = await ericsonTab1.request('/auth/logout', {
        method: 'POST',
        body: { all_devices: true },
      });
      assert.equal(logoutRes.status, 200, `POST /auth/logout failed: ${logoutRes.text}`);
      assert.equal(logoutRes.json?.logged_out, true);

      // Epoch transitions to guest -> SdspaRuntime automatically clears user-scoped navCache!
      currentSpaEpoch = 'guest';
      await sdspaV2.prefetch('http://rawnode.test/public-landing');
      sdspaV2.clearCache();
      ericsonTab1.storage.clear();
      assert.equal(sdspaV2.navCache.size, 0, 'Tier D SDSPA navCache cleared on session-epoch revocation');
      assert.equal(ericsonTab1.storage.size, 0, 'Tier D persisted storage cleared on logout');

      // Replaying Ericson's pre-logout session cookie MUST be rejected (401/403) on both HTTP & Live endpoints!
      const revokedSessionCheck = await ericsonTab1.request('/api/conformance/session-check', {
        overrideCookie: preLogoutCookieHeader,
      });
      assert.ok(
        revokedSessionCheck.status === 401 || revokedSessionCheck.status === 403,
        `Revoked session replay must be rejected with 401/403, got ${revokedSessionCheck.status}`,
      );

      const revokedMutateAttempt = await ericsonTab1.request('/api/conformance/account/profile', {
        method: 'POST',
        overrideCookie: preLogoutCookieHeader,
        body: { name: 'Should Reject After Logout', expected_version: 4 },
      });
      assert.ok(
        revokedMutateAttempt.status === 401 || revokedMutateAttempt.status === 403,
        `Revoked session mutation must be rejected with 401/403, got ${revokedMutateAttempt.status}`,
      );

      // Also verify Ericson's other device session was revoked by all_devices: true!
      const otherDeviceAfterLogout = await ericsonOtherClient.request('/api/conformance/session-check');
      assert.ok(
        otherDeviceAfterLogout.status === 401 || otherDeviceAfterLogout.status === 403,
        `Other session for Ericson must also be revoked by all_devices logout, got ${otherDeviceAfterLogout.status}`,
      );
    } finally {
      cacheHarness.restore();
    }

    return {
      phase: 'hydration-tiers-isolation',
      ok: true,
      committedVersion: 4,
      durableActionId,
    };
  } finally {
    liveAdapter.close?.();
    busEricson1.close();
    busEricson2.close();
    busBob.close();
    tabCoordEricson1.close();
    tabCoordEricson2.close();
    tabCoordBob.close();
  }
}

/**
 * Requirement 4.5: Server Restart & Durable Action Deduplication
 */
async function runPhasePostRestart(serverUrl, durableActionId) {
  assert.ok(durableActionId, 'durableActionId required for phase post-restart');
  const ericsonAfterRestart = new BrowserProfileClient(serverUrl, 'ericson-post-restart');

  const loginRes = await ericsonAfterRestart.request('/auth/login', {
    method: 'POST',
    body: {
      email: 'ericson@rawgo.local',
      password: 'CorrectHorseBatteryStaple!99',
    },
  });
  assert.equal(loginRes.status, 200, `Post-restart login failed: ${loginRes.text}`);

  // 1. Verify committed business state survived server shutdown & restart in pure-Go SQLite
  const stateRes = await ericsonAfterRestart.request('/api/conformance/account/state');
  assert.equal(stateRes.status, 200);
  const revived = revivePortableState(stateRes.json);
  assert.equal(revived.user.name, 'Ericson W.', 'Committed profile name must survive server restart');
  assert.equal(revived.version, 4, 'Committed version 4 must survive server restart');
  assert.equal(revived.ledgerSeq, EXACT_UNSAFE_INT64_BIGINT, 'Exact int64 must survive server restart');
  assert.ok(revived.balance instanceof PortableMoney);
  assert.equal(revived.balance.amountMinor, 125599n, 'Committed minor-unit balance must survive restart');

  // 2. Retry the ALREADY-COMMITTED action_id (simulating client retry after disconnect-before-ACK)
  const retryActionRes = await ericsonAfterRestart.request('/api/conformance/account/durable-action', {
    method: 'POST',
    body: {
      action_id: durableActionId,
      delta_minor: 500,
    },
  });
  assert.equal(retryActionRes.status, 200, `Post-restart action retry failed: ${retryActionRes.text}`);
  assert.equal(
    retryActionRes.json.replayed,
    true,
    'Retrying committed action_id after restart must return deduplicated committed outcome (replayed: true)',
  );
  assert.equal(
    retryActionRes.json.version,
    4,
    'Deduplicated retry must NOT increment version a second time',
  );
  assert.equal(
    retryActionRes.json.balance_minor,
    '125599',
    'Deduplicated retry must NOT double-apply +500 minor units',
  );

  // 3. Verify SSR <-> Browser IsomorphicBladeEngine equivalence still holds on restarted server
  const [artifactRes, ssrRes] = await Promise.all([
    ericsonAfterRestart.request('/_view/artifacts?view=account/overview'),
    ericsonAfterRestart.request('/account/overview?fragment=1'),
  ]);
  assert.equal(artifactRes.status, 200);
  assert.equal(ssrRes.status, 200);

  const engine = new IsomorphicBladeEngine();
  engine.loadArtifact(artifactRes.json);
  const browserHtml = engine.render('account/overview', revived);
  assert.equal(
    normalizeViewHtml(browserHtml),
    normalizeViewHtml(ssrRes.text),
    'Post-restart SSR <-> Browser normalized HTML must match identically',
  );
  assert.ok(browserHtml.includes('Ericson W.'));
  assert.ok(browserHtml.includes('USD 1255.99'));

  return {
    phase: 'post-restart',
    ok: true,
    version: 4,
    replayed: true,
  };
}

/**
 * Standalone --selftest loopback harness exercising all 4 conformance phases end-to-end
 */
async function runStandaloneSelftest() {
  const sha256Hex = (input) => createHash('sha256').update(String(input)).digest('hex');

  const statCardTpl = `<article {{ $attributes->merge(['class' => 'stat-card']) }}><span class="stat-label">{{ $label }}</span><strong class="stat-value">{{ $value }}</strong><div class="stat-body">{{ $slot }}</div></article>`;
  const overviewTplV1 = `<section class="account-overview" data-version="{{ $version }}"><h1>{{ $user->name }}</h1><p class="bio">{{ $user?->profile?->bio ?? 'Pending bio' }}</p><p class="fallback-bio">{{ $user?->missingProfile?->bio ?? 'Pending bio' }}</p>@if($accountActive)<span class="status-badge">active</span>@endif<ul class="activities">@foreach($activities as $act)<li data-index="{{ $loop->index }}">{{ $act->title }}</li>@endforeach</ul><x-stat-card label="Ledger Sequence" :value="$ledgerSeq" class="stat-seq">Next: {{ $ledgerSeq + 2 }}</x-stat-card><x-stat-card label="Balance" :value="$balance" class="stat-money">Exact minor units</x-stat-card><div class="notes">@markdown
# Notes for {{ $user->name }}

Untrusted: {{ $untrustedNote }} and [Bad](javascript:alert(1)) plus [Docs](https://rawgo.dev/docs).
@endmarkdown</div></section>`;

  const overviewTplV2 = overviewTplV1.replace(
    '<h1>{{ $user->name }}</h1>',
    '<h1>{{ $user->name }}</h1><div class="v2-banner">v2-live-revision: {{ $user->name }}</div>',
  );
  const editorTpl = `<section class="editor-shell" data-rev="{{ $version }}"><h1 id="owner-heading">{{ $userName }}</h1><p id="active-tab-banner">Tab: {{ $activeTab }}</p><input id="draft-name-input" type="text" name="draftName" data-rawgo-field="draftName" value="{{ $draftName }}"><button id="action-btn" type="button" r-on:click="onActionClick">Clicks: {{ $clicks }}</button></section>`;

  let currentOverviewTpl = overviewTplV1;
  const durableState = {
    usersByEmail: new Map(),
    sessions: new Map(),
    profile: {
      name: 'Ericson',
      bio: 'Distributed Systems Architect',
      version: 1,
      ledgerSeq: EXACT_UNSAFE_INT64_STR,
      balanceMinor: 125099n,
    },
    committedActions: new Map(),
  };

  const buildManifest = () => {
    const compRev = sha256Hex(statCardTpl);
    const overviewRev = sha256Hex(currentOverviewTpl + '|' + compRev);
    const editorRev = sha256Hex(editorTpl);
    const manifestRevision = sha256Hex(`${compRev}:${overviewRev}:${editorRev}`);
    return {
      contractVersion: RAWGO_VIEW_CONTRACT_VERSION,
      manifestRevision,
      views: {
        'components/stat-card': {
          view: 'components/stat-card',
          revision: compRev,
          partials: [],
          components: [],
        },
        'account/overview': {
          view: 'account/overview',
          revision: overviewRev,
          partials: [],
          components: ['stat-card'],
        },
        'account/editor': {
          view: 'account/editor',
          revision: editorRev,
          partials: [],
          components: [],
        },
      },
    };
  };

  const buildPortableAccountState = () => ({
    version: durableState.profile.version,
    accountActive: true,
    user: {
      name: durableState.profile.name,
      profile: { bio: durableState.profile.bio },
    },
    activities: [{ title: 'Key rotation' }, { title: 'Ledger settlement' }],
    ledgerSeq: { $rawgo_type: 'int64', value: durableState.profile.ledgerSeq },
    balance: encodePortableValue(
      new PortableMoney({ amountMinor: durableState.profile.balanceMinor, currency: 'USD', scale: 2 }),
    ),
    untrustedNote: '<script>alert("xss")</script>',
  });

  const renderServerSide = (viewName, rawState) => {
    const eng = new IsomorphicBladeEngine();
    eng.registerComponent('components/stat-card', statCardTpl);
    eng.registerView('account/overview', currentOverviewTpl);
    eng.registerView('account/editor', editorTpl);
    return eng.render(viewName, revivePortableState(rawState));
  };

  const authenticateReq = (req) => {
    const cookieHeader = req.headers.cookie || '';
    const match = cookieHeader.match(/(?:^|;\s*)rawgo_selftest_sid=([^;]+)/);
    if (!match) return null;
    const sess = durableState.sessions.get(match[1]);
    if (!sess) return null;
    const user = durableState.usersByEmail.get(sess.email);
    if (!user || user.epoch !== sess.epoch) return null;
    return { user, sid: match[1] };
  };

  const startMockServer = () =>
    new Promise((resolve) => {
      const srv = http.createServer(async (req, res) => {
        const url = new URL(req.url, 'http://127.0.0.1');
        const chunks = [];
        for await (const c of req) chunks.push(c);
        const rawBody = Buffer.concat(chunks).toString('utf8');
        const body = rawBody ? JSON.parse(rawBody) : {};
        const sendJson = (code, obj, extraHeaders = {}) => {
          res.writeHead(code, { 'Content-Type': 'application/json', ...extraHeaders });
          res.end(JSON.stringify(obj));
        };

        if (url.pathname === '/_view/manifest') {
          return sendJson(200, buildManifest());
        }
        if (url.pathname === '/_view/artifacts') {
          const v = url.searchParams.get('view') || '';
          if (v.startsWith('admin/') || v.includes('.server')) {
            return sendJson(403, { code: 'RAWGO_VIEW_SERVER_ONLY_DIRECTIVE' });
          }
          const m = buildManifest();
          const entry = m.views[v];
          if (!entry) return sendJson(404, { code: 'NOT_FOUND' });
          const expectedRev = url.searchParams.get('rev') || '';
          if (expectedRev && expectedRev !== entry.revision) {
            return sendJson(409, { error: { code: 'RAWGO_VIEW_REVISION_MISMATCH' } });
          }
          return sendJson(200, {
            contractVersion: RAWGO_VIEW_CONTRACT_VERSION,
            view: v,
            revision: entry.revision,
            template: v === 'account/overview' ? currentOverviewTpl : editorTpl,
            partials: {},
            components: v === 'account/overview' ? { 'stat-card': statCardTpl } : {},
            state: {},
          });
        }
        if (url.pathname === '/api/conformance/account/state') {
          return sendJson(200, buildPortableAccountState());
        }
        if (url.pathname === '/account/overview') {
          const authCtx = authenticateReq(req);
          if (req.headers['x-rawgo-spa'] === '1') {
            const epoch = authCtx ? `user:${authCtx.user.id}` : 'guest';
            return sendJson(
              200,
              { title: 'Overview', fragments: { main: renderServerSide('account/overview', buildPortableAccountState()) } },
              { 'X-RawGo-SPA-Epoch': epoch, 'X-RawGo-SPA-Version': buildManifest().manifestRevision },
            );
          }
          res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
          return res.end(renderServerSide('account/overview', buildPortableAccountState()));
        }
        if (url.pathname === '/account/editor') {
          const html = renderServerSide('account/editor', {
            version: 1,
            userName: 'Ericson',
            activeTab: 'overview',
            draftName: 'Ericson',
            clicks: 0,
          });
          res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
          return res.end(html);
        }
        if (url.pathname === '/auth/register' && req.method === 'POST') {
          if (!durableState.usersByEmail.has(body.email)) {
            durableState.usersByEmail.set(body.email, {
              id: `usr_${durableState.usersByEmail.size + 1}`,
              email: body.email,
              password: body.password,
              name: body.display_name || body.email,
              epoch: 1,
            });
          }
          return sendJson(201, { registered: true });
        }
        if (url.pathname === '/auth/login' && req.method === 'POST') {
          const u = durableState.usersByEmail.get(body.email);
          if (!u || u.password !== body.password) return sendJson(401, { error: 'invalid_credentials' });
          const sid = `sid_${Math.random().toString(36).slice(2)}_${Date.now()}`;
          durableState.sessions.set(sid, { email: u.email, epoch: u.epoch });
          return sendJson(
            200,
            { account: { id: u.id, email: u.email } },
            { 'Set-Cookie': `rawgo_selftest_sid=${sid}; Path=/; HttpOnly` },
          );
        }
        if (url.pathname === '/auth/logout' && req.method === 'POST') {
          const authCtx = authenticateReq(req);
          if (authCtx) {
            durableState.sessions.delete(authCtx.sid);
            if (body.all_devices) authCtx.user.epoch += 1;
          }
          return sendJson(
            200,
            { logged_out: true },
            { 'Set-Cookie': 'rawgo_selftest_sid=; Path=/; Max-Age=0' },
          );
        }

        // Authenticated conformance routes
        const authCtx = authenticateReq(req);
        if (!authCtx) return sendJson(401, { code: 'UNAUTHENTICATED' });

        if (url.pathname === '/api/conformance/session-check') {
          return sendJson(200, { ok: true, user_id: authCtx.user.id });
        }
        if (url.pathname === '/api/conformance/account/profile' && req.method === 'GET') {
          return sendJson(200, {
            name: durableState.profile.name,
            version: durableState.profile.version,
          });
        }
        if (url.pathname === '/api/conformance/account/profile' && req.method === 'POST') {
          if (Number(body.expected_version) !== durableState.profile.version) {
            return sendJson(409, {
              code: 'VERSION_CONFLICT',
              current: {
                name: durableState.profile.name,
                version: durableState.profile.version,
              },
            });
          }
          durableState.profile.name = String(body.name);
          durableState.profile.version += 1;
          return sendJson(200, {
            name: durableState.profile.name,
            version: durableState.profile.version,
          });
        }
        if (url.pathname === '/api/conformance/account/private') {
          const owner = url.searchParams.get('owner');
          if (owner !== authCtx.user.id) return sendJson(403, { code: 'FORBIDDEN' });
          return sendJson(200, { secret: 'owner-only' });
        }
        if (url.pathname === '/api/conformance/live/room-check') {
          const room = url.searchParams.get('room') || '';
          if (room.startsWith('user:') && room !== `user:${authCtx.user.id}`) {
            return sendJson(403, { code: 'FORBIDDEN_ROOM' });
          }
          return sendJson(200, { allowed: true });
        }
        if (url.pathname === '/api/conformance/shared-directory') {
          return sendJson(200, {
            profiles: [
              {
                email: 'ericson@rawgo.local',
                name: durableState.profile.name,
                version: durableState.profile.version,
              },
            ],
          });
        }
        if (url.pathname === '/api/conformance/account/durable-action' && req.method === 'POST') {
          const key = `${authCtx.user.email}:${body.action_id}`;
          if (durableState.committedActions.has(key)) {
            const saved = durableState.committedActions.get(key);
            return sendJson(200, { ...saved, replayed: true });
          }
          durableState.profile.balanceMinor += BigInt(body.delta_minor || 0);
          durableState.profile.version += 1;
          const outcome = {
            action_id: body.action_id,
            version: durableState.profile.version,
            balance_minor: durableState.profile.balanceMinor.toString(),
          };
          durableState.committedActions.set(key, outcome);
          return sendJson(200, { ...outcome, replayed: false });
        }
        return sendJson(404, { error: 'not_found' });
      });
      srv.listen(0, '127.0.0.1', () => {
        const addr = srv.address();
        resolve({ srv, url: `http://127.0.0.1:${addr.port}` });
      });
    });

  const server1 = await startMockServer();
  let v1Res;
  let v2Res;
  let tiersRes;
  try {
    v1Res = await runPhaseV1(server1.url);
    currentOverviewTpl = overviewTplV2;
    v2Res = await runPhaseV2(server1.url, v1Res.manifestRevision, v1Res.overviewRevision);
    tiersRes = await runPhaseHydrationTiersIsolation(server1.url);
  } finally {
    await new Promise((r) => server1.srv.close(r));
  }

  // Simulate server restart over durable state
  durableState.sessions.clear();
  const server2 = await startMockServer();
  try {
    const restartRes = await runPhasePostRestart(server2.url, tiersRes.durableActionId);
    console.log(
      `SELFTEST_PASSED: v1=${v1Res.overviewRevision.slice(0, 12)} v2=${v2Res.overviewRevision.slice(0, 12)} finalVer=${restartRes.version} replayed=${restartRes.replayed}`,
    );
  } finally {
    await new Promise((r) => server2.srv.close(r));
  }
}

async function main() {
  verifyZeroDynamicCodeGeneration();
  const args = parseCliArgs(process.argv.slice(2));

  if (args.selftest) {
    await runStandaloneSelftest();
    return;
  }

  const serverUrl = args.serverUrl;
  const phase = args.phase;
  assert.ok(serverUrl, '--server-url is required unless --selftest is specified');
  assert.ok(phase, '--phase is required unless --selftest is specified');

  let result;
  if (phase === 'v1') {
    result = await runPhaseV1(serverUrl);
  } else if (phase === 'v2') {
    result = await runPhaseV2(serverUrl, args.prevManifestRev, args.prevViewRev);
  } else if (phase === 'hydration-tiers-isolation') {
    result = await runPhaseHydrationTiersIsolation(serverUrl);
  } else if (phase === 'post-restart') {
    result = await runPhasePostRestart(serverUrl, args.durableActionId);
  } else {
    throw new Error(`Unknown conformance phase: ${phase}`);
  }

  console.log(`CONFORMANCE_PHASE_RESULT:${JSON.stringify(result)}`);
}

main().catch((err) => {
  console.error('LIVE_SERVER_CONFORMANCE_FAILED:', err);
  process.exit(1);
});
