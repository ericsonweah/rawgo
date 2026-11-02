import test from 'node:test';
import assert from 'node:assert/strict';
import { signal, computed, effect, effectScope, nextTick, peek, untrack } from '../../libs/reactivity.js';
import { ReactiveRuntime } from '../../runtime/ReactiveRuntime.js';

const untrackedReaders = {
  peek: (value) => peek(value),
  untrack: (value) => untrack(() => value()),
};

for (const [name, read] of Object.entries(untrackedReaders)) {
  for (const previouslyRead of [false, true]) {
    test(`computed stays fresh after ${name} ${previouslyRead ? 'reevaluation' : 'first evaluation'}`, () => {
      const source = signal(1);
      const derived = computed(() => source() * 2);
      try {
        if (previouslyRead) {
          assert.equal(derived(), 2);
          source.set(2);
        }
        assert.equal(read(derived), previouslyRead ? 4 : 2);
        source.set(3);
        assert.equal(derived(), 6);
        source.set(4);
        assert.equal(derived(), 8);
      } finally { derived.stop(); }
    });
  }

  test(`${name} tracks nested computed sources without subscribing the outer effect`, { timeout: 2000 }, async () => {
    const selectLeft = signal(true), left = signal(1), right = signal(10), trigger = signal(0);
    const selected = computed(() => selectLeft() ? left() : right());
    const derived = computed(() => selected() * 2);
    const seen = [];
    const stop = effect(() => { trigger(); seen.push(read(derived)); }, null, { sync: true });
    try {
      left.set(2);
      await nextTick();
      assert.deepEqual(seen, [2]);
      assert.equal(derived(), 4);
      selectLeft.set(false);
      assert.equal(read(derived), 20);
      left.set(3);
      assert.equal(derived(), 20);
      right.set(11);
      assert.equal(derived(), 22);
      assert.deepEqual(seen, [2]);
      trigger.set(1);
      assert.deepEqual(seen, [2, 22]);
    } finally { stop(); derived.stop(); selected.stop(); }
  });
}

test('an explicit untrack inside a computed getter still excludes that source', () => {
  const sampled = signal(1), trigger = signal(0);
  const derived = computed(() => untrack(sampled) + trigger());
  try {
    assert.equal(peek(derived), 1);
    sampled.set(2);
    assert.equal(derived(), 1);
    trigger.set(1);
    assert.equal(derived(), 3);
  } finally { derived.stop(); }
});

test('computed evaluation restores untracking after successful and throwing getters', () => {
  const source = signal(1), ignored = signal(0), tracked = signal(0);
  let shouldThrow = true, runs = 0;
  const derived = computed(() => {
    const value = source();
    if (shouldThrow) throw new Error('synthetic computed failure');
    return value * 2;
  });
  const originalError = console.error;
  const reported = [];
  console.error = (...args) => reported.push(args);
  let stop;
  try {
    stop = effect(() => {
      runs++;
      untrack(() => { derived(); ignored(); });
      tracked();
    }, null, { sync: true });
    assert.equal(reported.length, 1);
    ignored.set(1);
    assert.equal(runs, 1);
    shouldThrow = false;
    tracked.set(1);
    assert.equal(runs, 2);
    ignored.set(2);
    source.set(2);
    assert.equal(runs, 2);
    assert.equal(derived(), 4);
    tracked.set(2);
    assert.equal(runs, 3);
  } finally { stop?.(); derived.stop(); console.error = originalError; }
});

const rejectedRegistrations = {
  'scheduled effect': (runtime, source, callback, scope) => runtime.effect(() => callback(source()), { scope }),
  'synchronous effect': (runtime, source, callback, scope) => runtime.effect(() => callback(source()), { scope, sync: true }),
  'watch': (runtime, source, callback, scope) => runtime.watch(source, callback, { scope }),
  'immediate watch': (runtime, source, callback, scope) => runtime.watch(source, callback, { scope, immediate: true }),
  'immediate synchronous watch': (runtime, source, callback, scope) => runtime.watch(source, callback, { scope, immediate: true, flush: 'sync' }),
  'immediate post watch': (runtime, source, callback, scope) => runtime.watch(source, callback, { scope, immediate: true, flush: 'post' }),
};

for (const state of ['closing', 'closed']) {
  for (const [name, register] of Object.entries(rejectedRegistrations)) {
    test(`${name} rejects a ${state} owner before activation and leaves no reactive work`, { timeout: 2000 }, async () => {
      const runtime = new ReactiveRuntime({ profile: 'test', assets: { document: null } });
      const owner = runtime.scope('rejected-work');
      const fallback = effectScope(true);
      const value = signal(0), seen = [];
      let release = () => {}, reads = 0;
      if (state === 'closing') owner.defer(() => new Promise((resolve) => { release = resolve; }));
      const closing = owner.close();
      if (state === 'closed') await closing;
      else await Promise.resolve();
      const source = () => { reads++; return value(); };
      try {
        fallback.run(() => assert.throws(() => register(runtime, source, (next) => seen.push(next), owner), /scope/));
        await nextTick();
        value.set(1);
        await nextTick();
        // Observe leaks before fallback teardown can hide a stranded stop handle.
        assert.deepEqual(seen, []);
        assert.equal(reads, 0);
      } finally {
        fallback.stop(); release(); await closing; await runtime.close();
      }
    });
  }
}

for (const kind of ['effect', 'watch']) {
  test(`synchronous ${kind} that closes its owner is retired when adoption rejects`, { timeout: 2000 }, async () => {
    const runtime = new ReactiveRuntime({ profile: 'test', assets: { document: null } });
    const owner = runtime.scope('reentrant-work');
    const fallback = effectScope(true);
    const value = signal(0), seen = [];
    let closing, cleanups = 0;
    try {
      fallback.run(() => assert.throws(() => {
        if (kind === 'effect') runtime.effect(() => {
          seen.push(value()); closing = owner.close(); return () => cleanups++;
        }, { scope: owner, sync: true });
        else runtime.watch(value, (next, _previous, onInvalidate) => {
          seen.push(next); onInvalidate(() => cleanups++); closing = owner.close();
        }, { scope: owner, immediate: true, flush: 'sync' });
      }, /scope/));
      assert.equal(cleanups, 1);
      value.set(1);
      await nextTick();
      assert.deepEqual(seen, [0]);
      assert.equal(cleanups, 1);
      assert.equal(value._node.subs.size, 0);
    } finally { fallback.stop(); await closing; await runtime.close(); }
  });
}

test('runtime captures the active owner before a synchronous effect changes it', { timeout: 2000 }, async () => {
  const runtime = new ReactiveRuntime({ profile: 'test', assets: { document: null } });
  const owner = runtime.scope('original-owner'), other = runtime.scope('other-owner');
  const value = signal(0), seen = [];
  runtime.activeScope = owner;
  try {
    runtime.effect(() => { seen.push(value()); runtime.activeScope = other; }, { sync: true });
    await owner.close();
    value.set(1);
    await nextTick();
    assert.deepEqual(seen, [0]);
    assert.equal(value._node.subs.size, 0);
  } finally { await runtime.close(); }
});

test('normal runtime effect and watch ownership survives child close and isolates siblings', { timeout: 2000 }, async () => {
  const runtime = new ReactiveRuntime({ profile: 'test', assets: { document: null } });
  const parent = runtime.scope('parent'), child = parent.child('child'), sibling = runtime.scope('sibling');
  const value = runtime.signal(0), effects = [], watched = [], siblingRuns = [];
  try {
    runtime.effect(() => effects.push(value()), { scope: child });
    runtime.watch(value, (next, previous) => watched.push([next, previous]), { scope: child });
    runtime.effect(() => siblingRuns.push(value()), { scope: sibling, sync: true });
    await nextTick();
    value.set(1);
    await nextTick();
    assert.deepEqual(effects, [0, 1]);
    assert.deepEqual(watched, [[1, 0]]);
    const first = parent.close(), second = parent.close();
    assert.equal(first, second);
    await first;
    value.set(2);
    await nextTick();
    assert.deepEqual(effects, [0, 1]);
    assert.deepEqual(watched, [[1, 0]]);
    assert.deepEqual(siblingRuns, [0, 1, 2]);
    assert.equal(child.state, 'closed');
  } finally { await runtime.close(); }
});
