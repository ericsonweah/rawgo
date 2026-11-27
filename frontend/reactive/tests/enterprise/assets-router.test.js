
'use strict';

import test from 'node:test';
import assert from 'node:assert/strict';
import {
  AssetGraph,
  AssetManager,
  AssetManifest,
  RadixRouteTable,
  route,
} from '../../index.js';

test('asset graph orders dependencies and rejects cycles', () => {
  const manifest = new AssetManifest([
    { id: 'foundation', type: 'style', url: '/foundation.css' },
    { id: 'page', type: 'style', url: '/page.css', dependencies: ['foundation'] },
  ]);
  const graph = new AssetGraph(manifest);
  assert.deepEqual(graph.plan('page').map((item) => item.id), ['foundation', 'page']);

  const cyclic = new AssetManifest([
    { id: 'a', type: 'fetch', url: '/a', dependencies: ['b'] },
    { id: 'b', type: 'fetch', url: '/b', dependencies: ['a'] },
  ]);
  assert.throws(() => new AssetGraph(cyclic).plan('a'), /Circular asset dependency/);
});

test('asset transactions acquire, activate, roll back and release owners', async () => {
  let activated = 0;
  let deactivated = 0;
  const manifest = new AssetManifest([
    {
      id: 'page-style',
      type: 'style',
      url: '/page.css',
      lifecycle: {
        activate() {
          activated++;
          return () => { deactivated++; };
        },
      },
    },
  ]);
  const manager = new AssetManager({ manifest, document: null });
  const transaction = manager.begin({ owner: 'page:one' });
  transaction.plan(['page-style']);
  await transaction.acquire();
  assert.equal(activated, 1);
  assert.equal(manager.snapshot().owners, 1);

  await transaction.rollback();
  assert.equal(deactivated, 1);
  assert.equal(manager.snapshot().owners, 0);
  assert.equal(manager.snapshot().transactions, 0);
  await manager.close();
});

test('radix route table honors constraints, names and query generation', () => {
  const users = route('/users/:id')
    .name('users.show')
    .where('id', /\d+/)
    .build();
  const optional = route('/docs/:slug?').name('docs.show').build();
  const table = new RadixRouteTable([users, optional]);

  const match = table.match('/users/42?tab=profile');
  assert.equal(match?.route.name, 'users.show');
  assert.deepEqual(match?.params, { id: '42' });
  assert.deepEqual(match?.query, { tab: 'profile' });
  assert.equal(table.match('/users/not-a-number'), null);
  assert.equal(table.url('users.show', { id: 7 }, { tab: 'activity' }), '/users/7?tab=activity');
  assert.equal(table.url('docs.show'), '/docs');
});
