import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  RAWGO_VIEW_CONTRACT_VERSION,
  BladeDiagnosticError,
  IsomorphicBladeEngine,
  validateBladeTemplate,
  normalizeViewHtml,
  hydrateIsomorphicView,
} from '../../index.js';
import { createReactiveComponentDomHarness } from '../../testing/ReactiveComponentDomHarness.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const corpusPath = path.join(__dirname, 'fixtures', 'view_conformance_v1.json');
const corpus = JSON.parse(fs.readFileSync(corpusPath, 'utf8'));

test('Isomorphic View Conformance Corpus v1.0.0 — contract version and render parity', () => {
  assert.equal(corpus.contractVersion, RAWGO_VIEW_CONTRACT_VERSION);

  for (const rc of corpus.renderCases) {
    const engine = new IsomorphicBladeEngine({
      layouts: corpus.layouts,
      partials: corpus.partials,
      components: corpus.components,
    });
    const out = engine.renderToString(rc.template, rc.data, {
      logicalView: rc.view,
      target: 'browser',
    });
    const gotNorm = normalizeViewHtml(out);
    const wantNorm = normalizeViewHtml(rc.expectedNormalizedHtml);
    assert.equal(
      gotNorm,
      wantNorm,
      `[${rc.id}] normalized HTML mismatch:\n got: ${gotNorm}\nwant: ${wantNorm}\n raw: ${out}`,
    );
  }
});

test('Isomorphic View Conformance Corpus v1.0.0 — deterministic diagnostics & server-only boundaries', () => {
  for (const dc of corpus.diagnosticCases) {
    let caught = null;
    try {
      validateBladeTemplate(dc.view, dc.template, dc.target || 'browser');
    } catch (err) {
      caught = err;
    }
    assert.ok(caught instanceof BladeDiagnosticError, `[${dc.id}] expected BladeDiagnosticError, got ${caught}`);
    assert.equal(caught.code, dc.expectedCode, `[${dc.id}] unexpected diagnostic code`);
    assert.equal(caught.view, dc.view, `[${dc.id}] unexpected diagnostic view`);
    if (dc.expectedLine) {
      assert.equal(caught.line, dc.expectedLine, `[${dc.id}] unexpected diagnostic line`);
    }
    if (dc.expectedDirective) {
      assert.equal(caught.directive, dc.expectedDirective, `[${dc.id}] unexpected directive name`);
    }
  }
});

test('hydrateIsomorphicView preserves SSR DOM node identity, reconciles dirty pre-hydration input, updates reactively, and cleans up on dispose', () => {
  const dom = createReactiveComponentDomHarness();
  try {
    const doc = dom.document;
    const tmpl = `<article class="incident-preview-card" data-preview-severity="{{ $severity }}" data-preview-status="{{ $status }}"><header><strong data-preview-title>{{ $title }}</strong>@if($severity == 'critical')<span class="preview-badge critical" data-preview-tier>Tier-1 Immediate Pager</span>@else<span class="preview-badge standard" data-preview-tier>Standard Triage Queue</span>@endif</header><p data-preview-summary>{{ $summary }}</p></article>`;

    const initialState = {
      title: 'Initial SSR Title',
      summary: 'Initial SSR Summary',
      severity: 'medium',
      status: 'open',
    };

    const engine = new IsomorphicBladeEngine();
    const ssrHtml = engine.renderToString(tmpl, initialState);

    const root = doc.createElement('div');
    root.id = 'preview-root';
    root.innerHTML = ssrHtml;
    doc.body.appendChild(root);

    const form = doc.createElement('form');
    form.innerHTML = `<input id="title" name="title" value="Initial SSR Title"><textarea id="summary" name="summary">Initial SSR Summary</textarea><select id="status" name="status"><option value="open" selected>Open</option><option value="resolved">Resolved</option></select>`;
    doc.body.appendChild(form);

    const originalArticle = root.querySelector('article');
    const originalTitleEl = root.querySelector('[data-preview-title]');
    assert.ok(originalArticle, 'expected SSR article element');

    const handle = hydrateIsomorphicView({
      root,
      template: tmpl,
      state: initialState,
      formRoot: form,
      engine,
    });

    // 1. Matching SSR hydration preserves exact DOM node identity
    assert.equal(root.querySelector('article'), originalArticle);
    assert.equal(root.querySelector('[data-preview-title]'), originalTitleEl);
    assert.equal(root.dataset.rawgoHydrated, 'true');

    // 2. Reactive state update morphs affected DOM in place while preserving root article node identity
    handle.setState({
      title: 'Escalated Edge Outage',
      severity: 'critical',
    });
    assert.equal(root.querySelector('article'), originalArticle);
    assert.equal(root.querySelector('[data-preview-title]').textContent, 'Escalated Edge Outage');
    assert.equal(root.querySelector('[data-preview-tier]').textContent, 'Tier-1 Immediate Pager');
    assert.equal(root.querySelector('article').getAttribute('data-preview-severity'), 'critical');

    // 3. Cleanup on dispose detaches reactive updates cleanly across repeated mounts
    handle.dispose();
    assert.equal(root.dataset.rawgoHydrated, undefined);
    handle.setState({ title: 'Should Not Update After Dispose' });
    assert.equal(root.querySelector('[data-preview-title]').textContent, 'Escalated Edge Outage');

    // 4. Pre-hydration dirty form input reconciliation on remount
    const titleInput = form.querySelector('#title');
    titleInput.value = 'User Typed Before Hydration';
    titleInput.focus();
    const handle2 = hydrateIsomorphicView({
      root,
      template: tmpl,
      state: initialState,
      formRoot: form,
      engine,
    });
    assert.equal(handle2.state.title, 'User Typed Before Hydration');
    assert.equal(root.querySelector('[data-preview-title]').textContent, 'User Typed Before Hydration');
    assert.equal(doc.activeElement, titleInput, 'active input focus must be preserved');
    handle2.dispose();

    // 5. Revision mismatch throws deterministic RAWGO_VIEW_REVISION_MISMATCH
    let skewError = null;
    try {
      hydrateIsomorphicView({
        root,
        artifact: {
          contractVersion: '1.0.0',
          view: 'partials/incident-preview-card',
          revision: 'sha256-stale',
          template: tmpl,
          state: initialState,
        },
        expectedRevision: 'sha256-fresh',
      });
    } catch (err) {
      skewError = err;
    }
    assert.ok(skewError instanceof BladeDiagnosticError);
    assert.equal(skewError.code, 'RAWGO_VIEW_REVISION_MISMATCH');
  } finally {
    dom.restore();
  }
});
