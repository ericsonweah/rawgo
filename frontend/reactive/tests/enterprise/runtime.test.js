
'use strict';

import test from 'node:test';
import assert from 'node:assert/strict';
import {
  createReactiveRuntime,
  RuntimeScope,
  Scheduler,
  SchedulerLane,
  signal,
  effect,
  nextTick,
} from '../../index.js';

test('disposed queued effects cannot execute or resubscribe', async () => {
  const value = signal(0);
  let runs = 0;
  const stop = effect(() => {
    value();
    runs++;
  });

  stop();
  value.set(1);
  await nextTick();
  await nextTick();
  assert.equal(runs, 0);
});

test('runtime scopes dispose children and resources exactly once', async () => {
  const parent = new RuntimeScope({ type: 'page' });
  const child = parent.child('component');
  let parentCleanups = 0;
  let childCleanups = 0;

  parent.defer(() => { parentCleanups++; });
  child.defer(() => { childCleanups++; });

  await parent.close('navigation');
  await parent.close('duplicate-close');

  assert.equal(parent.state, 'closed');
  assert.equal(child.state, 'closed');
  assert.equal(parentCleanups, 1);
  assert.equal(childCleanups, 1);
});

test('injected scheduler remains owned and usable without configuration freezing it', async () => {
  const scheduler = new Scheduler({ budgetMs: 1, maxTasksPerSlice: 2 });
  const runtime = createReactiveRuntime({ profile: 'test', scheduler, assets: { document: null } });
  assert.equal(runtime.scheduler, scheduler);

  const order = [];
  const normal = scheduler.schedule(() => order.push('normal'), { lane: SchedulerLane.NORMAL });
  const urgent = scheduler.schedule(() => order.push('urgent'), { lane: SchedulerLane.USER_BLOCKING });
  await scheduler.flushAll();
  await Promise.all([normal.promise, urgent.promise]);
  assert.deepEqual(order, ['urgent', 'normal']);

  await runtime.close();
  assert.equal(runtime.state, 'closed');
});

test('named runtime signals serialize and restore request-locally', async () => {
  const runtime = createReactiveRuntime({ profile: 'test', assets: { document: null } });
  const count = runtime.signal(1, { name: 'count' });
  count.set(4);
  assert.deepEqual(runtime.snapshotSignals(), { count: 4 });
  runtime.restoreSignals({ count: 8, status: 'ready' });
  assert.equal(count(), 8);
  assert.equal(runtime.resolve('runtime'), runtime);
  assert.equal(runtime.snapshotSignals().status, 'ready');
  await runtime.close();
});
