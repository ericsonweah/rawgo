import test from 'node:test';
import assert from 'node:assert/strict';
import { RuntimeScope } from '../../lifecycle/RuntimeScope.js';

for (const failing of [false, true]) {
  test(`scope abort reentrancy shares ${failing ? 'failed' : 'successful'} cleanup settlement`, { timeout: 2000 }, async () => {
    const scope = new RuntimeScope(), child = scope.child('child');
    const childFailure = new Error('child cleanup failed'), parentFailure = new Error('parent cleanup failed');
    const cleaned = [];
    let release, entered, reentrant, reentrantOutcome;
    const gate = new Promise(resolve => { release = resolve; });
    const cleanupEntered = new Promise(resolve => { entered = resolve; });
    child.defer(async () => { entered(); await gate; cleaned.push('child'); if (failing) throw childFailure; });
    scope.defer(() => { cleaned.push('parent'); if (failing) throw parentFailure; });
    const observe = promise => promise.then(() => ({ status: 'fulfilled' }), reason => ({ status: 'rejected', reason }));
    scope.signal.addEventListener('abort', () => {
      reentrant = scope.close();
      reentrantOutcome = observe(reentrant);
    }, { once: true });
    const closing = scope.close(), outcome = observe(closing);
    let settled = false;
    const observed = outcome.then(() => { settled = true; });
    try {
      assert.equal(scope.signal.aborted, true);
      assert.equal(scope.state, 'closing');
      assert.equal(reentrant, closing, 'An abort listener must receive the original close outcome.');
      await cleanupEntered;
      assert.equal(settled, false);
      release();
      const [first, second] = await Promise.all([outcome, reentrantOutcome]);
      assert.deepEqual(cleaned, ['child', 'parent']);
      assert.equal(scope.state, 'closed');
      assert.equal(child.state, 'closed');
      assert.equal(scope.close(), closing);
      assert.equal(scope.children.size, 0);
      assert.equal(scope.resources.size, 0);
      if (failing) {
        assert.equal(first.status, 'rejected');
        assert.equal(second.reason, first.reason);
        assert.ok(first.reason instanceof AggregateError);
        assert.deepEqual(first.reason.errors, [childFailure, parentFailure]);
      } else {
        assert.deepEqual(first, { status: 'fulfilled' });
        assert.deepEqual(second, first);
      }
    } finally {
      release();
      await Promise.all([outcome, reentrantOutcome, observed]);
    }
  });
}
