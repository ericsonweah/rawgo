/**
 * @rawgo/frontend/feature — Zero-dependency isomorphic feature flag client,
 * deterministic Web Crypto SHA-256 bucketing, and reactive flag store.
 */

export async function computeBucketSHA256(flagKey, salt = 'default', subjectKey = '') {
  const effectiveSalt = salt || 'default';
  const input = `${flagKey}:${effectiveSalt}:${subjectKey}`;
  const bytes = new TextEncoder().encode(input);
  const digest = await globalThis.crypto.subtle.digest('SHA-256', bytes);
  const view = new DataView(digest);
  const hi = BigInt(view.getUint32(0, false));
  const lo = BigInt(view.getUint32(4, false));
  const u64 = (hi << 32n) | lo;
  return Number(u64 % 10000n);
}

export class FeatureClient {
  constructor(bootstrap = {}, options = {}) {
    this.subjectKey = bootstrap.subject_key || '';
    this.evaluations = { ...(bootstrap.evaluations || {}) };
    this.endpoint = options.endpoint || '/api/features/bootstrap';
    this.fetchImpl = options.fetchImpl || globalThis.fetch?.bind(globalThis);
    this.listeners = new Set();
  }

  isEnabled(flagKey, fallback = false) {
    const entry = this.evaluations[flagKey];
    if (!entry) return Boolean(fallback);
    return Boolean(entry.enabled);
  }

  getVariant(flagKey, defaultVariant = 'control') {
    const entry = this.evaluations[flagKey];
    if (!entry || !entry.variant) return defaultVariant;
    return entry.variant;
  }

  getPayload(flagKey, defaultPayload = null) {
    const entry = this.evaluations[flagKey];
    if (!entry || entry.payload === undefined) return defaultPayload;
    return entry.payload;
  }

  getEvaluation(flagKey) {
    return this.evaluations[flagKey] || {
      flag_key: flagKey,
      enabled: false,
      reason: 'NOT_FOUND',
    };
  }

  applyBootstrap(nextBootstrap = {}) {
    if (nextBootstrap.subject_key !== undefined) {
      this.subjectKey = nextBootstrap.subject_key;
    }
    if (nextBootstrap.evaluations) {
      this.evaluations = { ...nextBootstrap.evaluations };
    }
    for (const fn of this.listeners) {
      fn(this.evaluations);
    }
  }

  onChange(listener) {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  async refresh(queryParams = {}) {
    if (!this.fetchImpl) {
      throw new Error('ERR_FETCH_UNAVAILABLE');
    }
    const qs = new URLSearchParams(queryParams).toString();
    const url = qs ? `${this.endpoint}?${qs}` : this.endpoint;
    const res = await this.fetchImpl(url, {
      method: 'GET',
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
    });
    if (!res.ok) {
      throw new Error(`ERR_FEATURE_REFRESH_${res.status}`);
    }
    const data = await res.json();
    this.applyBootstrap(data);
    return data;
  }
}

export default {
  FeatureClient,
  computeBucketSHA256,
};
