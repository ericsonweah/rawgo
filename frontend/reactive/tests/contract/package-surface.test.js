
'use strict';

import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile, stat } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as Reactive from '../../index.js';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');

test('root preserves legacy APIs and exposes enterprise APIs', () => {
  for (const name of [
    'signal', 'effect', 'computed', 'component', 'createRouter', 'applyDirectivesTree',
    'createReactiveRuntime', 'RuntimeScope', 'Scheduler', 'AssetManager',
    'createEnterpriseRouter', 'defineComponent', 'ReactiveSecurityPolicy',
    'HttpClient', 'LiveConnection', 'HydrationManifest', 'SsrRuntime',
  ]) {
    assert.ok(name in Reactive, `missing root export: ${name}`);
  }
  assert.equal(typeof Reactive.default, 'function');
  assert.equal(typeof Reactive.component, 'function');
  assert.equal(typeof Reactive.componentBuilder, 'function');
});

test('package remains zero dependency and declaration targets exist', async () => {
  const pkg = JSON.parse(await readFile(path.join(root, 'package.json'), 'utf8'));
  assert.deepEqual(pkg.dependencies || {}, {});
  assert.deepEqual(pkg.optionalDependencies || {}, {});
  assert.deepEqual(pkg.peerDependencies || {}, {});
  for (const definition of Object.values(pkg.exports || {})) {
    if (!definition || typeof definition !== 'object' || !definition.types) continue;
    assert.equal((await stat(path.resolve(root, definition.types))).isFile(), true, `missing ${definition.types}`);
  }
});
