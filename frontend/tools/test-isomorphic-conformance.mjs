import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  IsomorphicBladeEngine,
  validateBladeTemplate,
  normalizeViewHtml,
  BladeDiagnosticError,
  RAWGO_VIEW_CONTRACT_VERSION,
  PortableMoney,
  revivePortableState,
  encodePortableValue,
  StatePrecedenceCoordinator,
} from '../reactive/isomorphic/IsomorphicBladeEngine.js';
import { ReactiveSecurityPolicy } from '../reactive/security/ReactiveSecurityPolicy.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, '..', '..');
const corpusPath = path.join(repoRoot, 'primitives', 'view', 'testdata', 'isomorphic_corpus_v1.json');

const corpus = JSON.parse(fs.readFileSync(corpusPath, 'utf8'));
assert.equal(corpus.contract_version, RAWGO_VIEW_CONTRACT_VERSION, 'contract version parity');
assert.ok(
  corpus.render_cases.length + corpus.diagnostic_cases.length >= 20,
  'corpus must contain >= 20 fixtures'
);

// 1. Verify zero dynamic code generation (no eval / new Function) in isomorphic modules
for (const relFile of [
  'reactive/isomorphic/IsomorphicBladeEngine.js',
  'reactive/isomorphic/PortableValues.js',
  'reactive/isomorphic/MarkdownRenderer.js',
  'reactive/isomorphic/StatePrecedence.js',
]) {
  const src = fs.readFileSync(path.join(repoRoot, 'frontend', relFile), 'utf8');
  assert.ok(!/\beval\s*\(/.test(src), `${relFile} must not invoke eval()`);
  assert.ok(!/\bnew\s+Function\s*\(/.test(src), `${relFile} must not invoke new Function()`);
}

// 2. Shared corpus render parity
const engine = new IsomorphicBladeEngine();
for (const [name, tpl] of Object.entries(corpus.shared_templates || {})) {
  if (name.startsWith('layouts/')) {
    engine.registerLayout(name, tpl);
  } else if (name.startsWith('components/')) {
    engine.registerComponent(name, tpl);
  } else {
    engine.registerPartial(name, tpl);
  }
}

for (const tc of corpus.render_cases) {
  const revived = revivePortableState(tc.state);
  const html = engine.renderString(tc.template, revived, {
    viewName: tc.id,
    target: 'browser',
  });
  const gotNorm = normalizeViewHtml(html);
  assert.equal(
    gotNorm,
    tc.expected_normalized,
    `Isomorphic render mismatch for ${tc.id}:\ngot:  ${gotNorm}\nwant: ${tc.expected_normalized}\nraw:  ${html}`
  );
}

// 3. Shared corpus diagnostic parity
for (const dc of corpus.diagnostic_cases) {
  let caught = null;
  try {
    if (dc.view.includes('..')) {
      engine.lookupView(dc.view);
    }
    validateBladeTemplate(dc.view, dc.template, dc.target || 'browser');
  } catch (err) {
    caught = err;
  }
  assert.ok(caught instanceof BladeDiagnosticError, `Expected BladeDiagnosticError for ${dc.id}, got ${caught}`);
  assert.equal(caught.code, dc.expected_code, `Diagnostic code mismatch for ${dc.id}`);
}

// 4. Lossless PortableMoney & 64-bit integer round-trip check
const bigSeq = 9007199254740993n;
const encodedSeq = encodePortableValue(bigSeq);
assert.deepEqual(encodedSeq, { $rawgo_type: 'int64', value: '9007199254740993' });
assert.equal(revivePortableState(encodedSeq), 9007199254740993n);

const usd = PortableMoney.parse('1250.99', 'USD', 2);
assert.equal(usd.amountMinor, 125099n);
assert.equal(usd.format(), 'USD 1250.99');
const revivedUsd = revivePortableState(usd.toJSON());
assert.ok(revivedUsd instanceof PortableMoney);
assert.equal(revivedUsd.format(), 'USD 1250.99');

// 5. 5-Tier State Precedence Contract (A–E) verification
const coord = new StatePrecedenceCoordinator({
  initialServerState: {
    status: 'draft',
    note: 'Server note v1',
    amount: { $rawgo_type: 'money', amount_minor: '10000', currency: 'USD', scale: 2, decimal: '100.00' },
  },
  revision: 1,
  derivations: {
    badgeLabel: (s) => `${String(s.status).toUpperCase()} (${s.amount})`,
  },
});

// Tier D ephemeral UI + Tier C local draft + Tier B optimistic mutation
coord.setEphemeralUI('drawerOpen', true);
coord.setLocalDraft('note', 'User typing local draft...');
coord.stageOptimisticMutation('mut-1', { status: 'submitting' });

let eff = coord.resolveEffectiveState();
assert.equal(eff.status, 'submitting', 'Tier B optimistic overlays Tier A');
assert.equal(eff.note, 'User typing local draft...', 'Tier C local draft overlays Tier A');
assert.equal(eff.drawerOpen, true, 'Tier D ephemeral UI preserved');
assert.equal(eff.badgeLabel, 'SUBMITTING (USD 100.00)', 'Tier E derived recomputes from effective state');

// Stale server revision rejected
const staleRes = coord.applyServerState({ status: 'stale' }, { revision: 0 });
assert.equal(staleRes.applied, false);

// Background server push at revision 2 commits Tier A, clears subsumed Tier B, preserves Tier C draft & Tier D UI!
const commitRes = coord.applyServerState(
  {
    status: 'approved',
    note: 'Server note v2',
    amount: { $rawgo_type: 'money', amount_minor: '25050', currency: 'USD', scale: 2, decimal: '250.50' },
  },
  { revision: 2, ackMutationId: 'mut-1' }
);
assert.equal(commitRes.applied, true);

eff = coord.resolveEffectiveState();
assert.equal(eff.status, 'approved', 'Tier A committed state replaces subsumed Tier B optimistic state');
assert.equal(eff.note, 'User typing local draft...', 'Tier C dirty input draft survives background push');
assert.equal(eff.drawerOpen, true, 'Tier D ephemeral UI survives background push');
assert.equal(eff.badgeLabel, 'APPROVED (USD 250.50)', 'Tier E derived recomputed after Tier A update');

// Clearing local draft reveals Tier A server value
coord.clearLocalDraft('note');
eff = coord.resolveEffectiveState();
assert.equal(eff.note, 'Server note v2');

// 6. Manifest fetch helper check
const mockManifest = {
  contract_version: '1.0.0',
  views: [{ name: 'dashboard', revision: 'sha256:abc123', target: 'shared' }],
};
const loadedManifest = await engine.fetchManifest('/_view/manifest', async () => ({
  ok: true,
  status: 200,
  json: async () => mockManifest,
}));
assert.equal(loadedManifest.views[0].name, 'dashboard');

// 7. Regression checks: @foreach with quoted 'as' key, per-iteration @php local scope isolation, and loadArtifact template refresh
const foreachEdgeTpl = `@foreach($groups['as'] as $idx => $label)@if($idx === 0)@php($badge = 'featured')@endif[{{ $label }}:{{ $badge ?? 'none' }}]@endforeach`;
const foreachEdgeHtml = engine.renderString(foreachEdgeTpl, { groups: { as: ['alpha', 'beta'] } }, { target: 'server' });
assert.equal(foreachEdgeHtml, '[alpha:featured][beta:none]', 'foreach must parse quoted as-key and clear iteration-local @php vars');

engine.loadArtifact({ view: 'art-edge', revision: 'rev-1', template: '<span>v1</span>' });
assert.equal(engine.render('art-edge', {}), '<span>v1</span>');
engine.loadArtifact({ view: 'art-edge', revision: 'rev-1', template: '<span>v2</span>' });
assert.equal(engine.render('art-edge', {}), '<span>v2</span>', 'loadArtifact must update template even if static revision repeats');

// 8. Multi-hop @extends, @scope/@starting-style CSS at-rules, <style @themeStyle> stripping, URL scheme guard & CSS escape policy
engine.registerLayout(
  'layouts/themes/BaseShell',
  `<style @themeStyle>@scope (.shell) { :scope { color: red; } }</style><div class="shell">@section('sidebar')<span>Base</span>@show<main>@yield('content')</main></div>`
);
engine.registerLayout(
  'layouts/themes/ChildShell',
  `@extends('layouts.themes.BaseShell')@section('sidebar')@parent<span>Child</span>@endsection@section('content')<section>@yield('body')</section>@endsection`
);
const multiHopHtml = engine.renderString(
  `@extends('layouts.themes.ChildShell')@section('body')<a href="{{ $badUrl }}">Link</a>@endsection`,
  { badUrl: 'javascript:alert(1)' },
  { target: 'browser' }
);
assert.equal(multiHopHtml, `<div class="shell"><span>Base</span><span>Child</span><main><section><a href="#">Link</a></section></main></div>`);

const secPolicy = new ReactiveSecurityPolicy({ profile: 'strict' });
assert.throws(() => secPolicy.style('@\\69mport "https://evil.example/a.css";'), /Style rejected/);
assert.throws(() => secPolicy.style('width: exp\\72 ession(alert(1));'), /Style rejected/);

console.log(
  `PASSED: Isomorphic Blade Conformance (${corpus.render_cases.length} render + ${corpus.diagnostic_cases.length} diagnostic cases, lossless int64/money, and Tiers A-E precedence)`
);
