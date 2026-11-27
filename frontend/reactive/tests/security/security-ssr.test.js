
'use strict';

import test from 'node:test';
import assert from 'node:assert/strict';
import {
  ExpressionInterpreter,
  StateSerializer,
  ReactiveSecurityPolicy,
} from '../../index.js';
import { VanillaBlade } from '../../core/Engine.js';

test('safe expression interpreter evaluates fluent expressions without eval', () => {
  const interpreter = new ExpressionInterpreter({ helpers: { max: Math.max } });
  assert.equal(interpreter.evaluate('user.age >= 18 ? max(score, 10) : 0', { user: { age: 21 }, score: 7 }), 10);
  assert.equal(interpreter.evaluate('profile?.name ?? "Guest"', { profile: null }), 'Guest');
  assert.throws(() => interpreter.evaluate('globalThis.process', {}), /Forbidden/);
  assert.throws(() => interpreter.evaluate('user.constructor', { user: {} }), /Forbidden/);
});

test('SSR state serialization rejects dangerous keys and escapes script-breaking text', () => {
  const serializer = new StateSerializer({ buildId: 'build-1', maxBytes: 4096 });
  const json = serializer.serialize({ content: '</script><script>alert(1)</script>' });
  assert.doesNotMatch(json, /<\/script>/i);
  const decoded = serializer.deserialize(json);
  assert.equal(decoded.buildId, 'build-1');
  assert.throws(() => serializer.serialize(JSON.parse('{"__proto__":{"polluted":true}}')), /blocked|prototype|forbidden/i);
});

test('security policy rejects dangerous URLs and supports explicit trusted values', () => {
  const policy = new ReactiveSecurityPolicy({ profile: 'strict' });
  assert.equal(policy.urls.sanitize('javascript:alert(1)', { fallback: null }), null);
  assert.equal(policy.urls.sanitize('/safe/path'), '/safe/path');
  assert.equal(policy.trustedHtml('<strong>safe</strong>').toString(), '&lt;strong&gt;safe&lt;/strong&gt;');
});

test('Blade compatibility remains raw while strict profile escapes interpolation', async () => {
  const compatibility = new VanillaBlade({ profile: 'compat' });
  const strict = new VanillaBlade({ profile: 'strict' });
  assert.equal(await compatibility.renderToString('{{ html }}', { html: '<b>Raw</b>' }), '<b>Raw</b>');
  assert.equal(await strict.renderToString('{{ html }}', { html: '<b>Raw</b>' }), '&lt;b&gt;Raw&lt;/b&gt;');
});
