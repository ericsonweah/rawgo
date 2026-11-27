# Security Policy & Threat Mitigations — `rawgo-resilience`

## 1. Refusal of Unsafe Automatic Replay on Uncertain Outcomes

A classic failure mode in retry libraries is inferring "nothing happened" when a network read times out, the connection resets (`ECONNRESET` / `io.ErrUnexpectedEOF`), or a deadline expires after request bytes were written. Automatically replaying a non-idempotent operation (such as charging a payment method, issuing a transfer, or mutating non-idempotent state) can cause duplicate side effects.

### Mitigations
- **Three-Axis Separation**: `rawgo-resilience` evaluates (1) *Retry Eligibility*, (2) *Effect Knowledge* (`EffectNotStarted`, `EffectRejectedNoSideEffects`, `EffectCommitted`, `EffectUncertain`), and (3) *Replay Authorization* (`ReplayOnlyIfNotStarted`, `ReplayIdempotent`, `ReplayDeduplicated`, `ReplayAlwaysUnsafeOverride`) as distinct decisions.
- **Safe Default (`ReplayOnlyIfNotStarted`)**: Unless the caller explicitly authorizes replay (`ReplayIdempotent` or a verified `DeduplicationContract` with `VerifiedServerContract: true`), automatic replay is refused whenever an attempt fails with `EffectUncertain` or `EffectCommitted`.
- **Bare Idempotency Key Rejection**: Providing a `DeduplicationContract{Key: "..."}` with `VerifiedServerContract: false` is rejected for automatic replay on uncertain outcomes (`ErrUnsafeReplay` + `ErrUncertainOutcome`), preventing accidental reliance on unverified header strings.
- **Non-Retryable Security/Validation Errors**: Authentication/authorization failures (`401 Unauthorized`, `403 Forbidden`), validation errors (`400 Bad Request`, `422 Unprocessable Entity`), local admission rejections, caller cancellations, and panics are never retried.

## 2. Nested Retry Amplification Prevention

When an outer service retryer calls an inner client retryer (or when a retryer wraps a transport that already retries), multiplicative retry storms ($M \times N$ attempts) can overwhelm struggling dependencies and exhaust local file descriptors and goroutines.

### Mitigations
- **Context Ownership Propagation**: `Retryer.Execute` tags attempt contexts with retry ownership metadata (`HasRetryOwnership(ctx)`).
- **Default Suppression (`NestedRetrySingleAttempt`)**: By default, an inner `Retryer` detects active outer retry ownership and restricts itself to a single attempt (`MaxAttempts = 1`) so only the outer retryer schedules backoff and retries. Callers can also configure `NestedRetryReject` (`ErrNestedRetryForbidden`) or explicit `NestedRetryAllowSharedBudget` with a shared `*RetryBudget`.
- **Retry Budgets (`RetryBudget`)**: Bounds retry volume as a ratio of overall request volume (`RetryRatio`), preventing 100% retry amplification during total downstream outages.

## 3. Untrusted Key Cardinality & Active-Protection Preservation

When rate limiters, circuit breakers, or bulkheads are keyed by untrusted input (e.g., client IP, API key, or tenant header), an attacker can flood random keys to exhaust memory or evict their own rate-limited bucket so its burst resets.

### Mitigations
- **Hard `MaxKeys` Cap**: `KeyedRateLimiter`, `KeyedCircuitBreakers`, and `KeyedBulkheads` enforce a strict `MaxKeys` ceiling (`DefaultMaxKeys = 4096`).
- **Active-Protection-Preserving Eviction**: When `MaxKeys` is reached, the registry only evicts idle, *unconstrained* entries (e.g., rate limiters whose token buckets have replenished to `Burst` with zero waiters, closed circuit breakers with zero failures/in-flight calls, or idle bulkheads).
- **No Protection Bypass via Flood**: Entries that are actively enforcing a limit (depleted token buckets, open/half-open/failing breakers, or active bulkheads) are **never** evicted to make room for new keys. When all `MaxKeys` slots hold actively constrained keys, overflow requests are routed to a shared overflow limiter (`OverflowSharedPolicy`, default) or rejected (`OverflowRejectNewKeys`).

## 4. Bounded HTTP Response Draining & Request Safety

- **Bounded Discarded Body Drain**: Before retrying a failed HTTP response (`503`, `429`, etc.), `HTTPRoundTripper` drains at most `MaxDiscardDrainBytes` (default `8 KiB`) via `io.LimitReader` and closes `resp.Body`. A malicious or broken upstream returning gigabytes in a `503` response cannot stall the client or exhaust memory during cleanup.
- **No Unbounded Detached Goroutines**: `Bulkhead` in `BulkheadEarlyReturnOnCancel` mode retains the execution permit until the uncooperative callback actually exits and bounds total running + orphaned callbacks strictly to `MaxConcurrent`.
- **Zero Sensitive Payload Retention**: Snapshots and hook events record only policy names, status codes, attempt numbers, durations, and error classifications—never request bodies, headers, cookies, or credentials.
