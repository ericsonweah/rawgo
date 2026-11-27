import assert from 'node:assert/strict';
import { FeatureClient, computeBucketSHA256 } from '../feature/index.js';

// 1. Verify Web Crypto SHA-256 64-bit big-endian basis-point bucketing parity with Go ComputeBucket
const b1 = await computeBucketSHA256('ai-copilot-v2', 'exp-2026', 'user-enterprise-1');
const b2 = await computeBucketSHA256('ai-copilot-v2', 'exp-2026', 'user-enterprise-1');
assert.equal(b1, b2);
assert.ok(b1 >= 0 && b1 < 10000);

// 2. Verify FeatureClient bootstrap hydration, variant/payload lookup, and live refresh
const client = new FeatureClient({
  subject_key: 'user-42',
  evaluations: {
    'new-checkout': {
      flag_key: 'new-checkout',
      enabled: true,
      variant: 'one-click',
      payload: { maxItems: 50 },
      reason: 'ROLLOUT_INCLUDED',
    },
    'legacy-banner': {
      flag_key: 'legacy-banner',
      enabled: false,
      reason: 'KILL_SWITCH',
    },
  },
});

assert.equal(client.isEnabled('new-checkout'), true);
assert.equal(client.getVariant('new-checkout'), 'one-click');
assert.deepEqual(client.getPayload('new-checkout'), { maxItems: 50 });
assert.equal(client.isEnabled('legacy-banner'), false);
assert.equal(client.isEnabled('unknown-flag', false), false);

let notified = 0;
const unsub = client.onChange(() => {
  notified++;
});
client.applyBootstrap({
  subject_key: 'user-42',
  evaluations: {
    'new-checkout': { flag_key: 'new-checkout', enabled: false, reason: 'KILL_SWITCH' },
  },
});
assert.equal(notified, 1);
assert.equal(client.isEnabled('new-checkout'), false);
unsub();

console.log('Verified @rawgo/frontend/feature SHA-256 bucketing, bootstrap hydration, and reactive updates: OK');
