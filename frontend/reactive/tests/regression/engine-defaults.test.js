import test from 'node:test';
import assert from 'node:assert/strict';
import { VanillaBlade } from '../../core/Engine.js';

test('native Blade SSR renders error directives without a populated errors bag', async () => {
  const engine = new VanillaBlade({ profile: 'strict' });
  assert.equal(await engine.renderToString('<p>@error("name")bad@enderror</p>'), '<p></p>');
  engine.store.cache.set('errors', null);
  assert.equal(await engine.renderToString('<p>@error("name")bad@enderror</p>'), '<p></p>');
  engine.store.cache.set('errors', { name: ['A name is required'] });
  assert.equal(await engine.renderToString('<p>@error("name"){{ message }}@enderror</p>'), '<p>A name is required</p>');
});

test('native Blade SSR old values preserve false, zero and empty strings', async () => {
  const engine = new VanillaBlade({ profile: 'strict' });
  engine.store.cache.set('old', { count: 0, ready: false, name: '', nested: { score: 0 }, unset: null });
  assert.equal(await engine.renderToString('<p>{{ old("count", "fallback") }}|{{ old("ready", "fallback") }}|{{ old("name", "fallback") }}|{{ old("nested.score", "fallback") }}|{{ old("unset", "fallback") }}|{{ old("absent", "fallback") }}</p>'), '<p>0|false||0|fallback|fallback</p>');
});
