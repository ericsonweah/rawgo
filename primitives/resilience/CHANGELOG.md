# Changelog — `rawgo-resilience`

All notable changes to `github.com/ericsonweah/rawgo/primitives/resilience` are documented in this file.

## [v0.2.0] - 2026-11-16

### Added
- **Bumped Module Version**: `const Version = "0.2.0"`.
- **Google SRE Chapter 21 Client-Side `AdaptiveThrottle` (`adaptive_throttle_aimd_hedge.go`)**:
  - Pre-allocated $O(1)$ sliding ring-buffer window (default 120 buckets x 1s = 120s) with injectable `Clock` and deterministic seedable/atomic SplitMix64 jitter evaluating $P_{\text{reject}} = \max(0, (\text{requests} - K \cdot \text{accepts}) / (\text{requests} + 1))$ (default $K = 2.0$, configurable `MinRequests` floor).
  - `Allow() bool`, `RecordAccept()`, `RecordReject()`, `Execute`, `ExecuteAdaptiveThrottleValue[T]`, and `Snapshot()`, failing locally shed calls with `MarkNotStarted(ErrAdaptiveThrottled)` so outer policies know zero bytes left the client.
- **Live Congestion-Aware `AIMDBulkhead` (`adaptive_throttle_aimd_hedge.go`)**:
  - Dynamic concurrency limiter adjusting `CurrentLimit` in `[MinLimit, MaxLimit]` via Additive-Increase (`+StepUp` once per `TargetRTT` window when `sampleRTT <= TargetRTT` and utilization `>= 0.5`) and Multiplicative-Decrease (`floor(limit * BackoffFactor)` on overload error, timeout, or `sampleRTT > 2 * TargetRTT`).
  - Standalone `Acquire(ctx)` / `Release()`, `PipelineConfig.AIMDBulkhead`, and inbound HTTP integration via `AIMDBulkhead.HTTPMiddleware` and `HTTPAdmissionConfig.AIMDBulkhead`.
- **Speculative Tail-Latency Hedging (`ExecuteHedged[T]`, `LatencyQuantileTracker`, `HedgeBudget`)**:
  - Enforces RawGo's replay-safety contract (`ReplayIdempotent` or `ReplayDeduplicated` with `VerifiedServerContract: true`), falling back to single-leg execution without speculative duplication for non-idempotent calls.
  - Supports fixed `HedgeDelay` or rolling P95 `LatencyQuantileTracker` gated by token-bucket `HedgeBudget`, returning the first winning leg and immediately canceling the slower leg's `context.Context`.

## [v0.1.0] - 2026-11-06

### Added
- **Context-Aware Retries & Explicit Outcome Semantics (`retry.go`, `clock_and_errors.go`)**:
  - `Retryer`, `RetryConfig`, `RetryBudget`, `Execute`, and `ExecuteValue[T]`.
  - Explicit 3-axis classification separating `RetryEligibility`, `EffectKnowledge` (`EffectNotStarted`, `EffectRejectedNoSideEffects`, `EffectCommitted`, `EffectUncertain`), and `ReplayMode` (`ReplayOnlyIfNotStarted`, `ReplayIdempotent`, `ReplayDeduplicated`, `ReplayAlwaysUnsafeOverride`).
  - Safe defaults (`ReplayOnlyIfNotStarted`) that refuse automatic replay when an attempt's side effects are uncertain or committed (`ErrUncertainOutcome`, `ErrUnsafeReplay`, `*OutcomeError` with `ReconciliationHint`).
  - Verified external deduplication contract authorization (`DeduplicationContract{Key, Scope, VerifiedServerContract: true}`) that rejects bare unverified idempotency keys on uncertain outcomes.
  - Bounded exponential backoff with `JitterFull`, `JitterEqual`, `JitterDecorrelated`, and `JitterNone`.
  - Context-propagated nested retry amplification prevention (`NestedRetrySingleAttempt`, `NestedRetryReject`, `NestedRetryAllowSharedBudget`).
- **Generation-Fenced Circuit Breakers (`circuit_breaker.go`)**:
  - `CircuitBreaker`, `CircuitBreakerConfig`, `BreakerLease`, and `KeyedCircuitBreakers`.
  - `closed`, `open`, and `half_open` transitions with consecutive failure thresholds and rolling time-bucketed failure-rate windows (`MinSamples`, `ObservationWindow`, `BucketCount`).
  - Monotonic `generation` fencing so late completions from earlier generations cannot corrupt `half_open` or recovered `closed` state.
  - Bounded `HalfOpenMaxProbes` with panic/cancellation probe slot cleanup that prevents probe leaks and recovery stampedes.
- **Concurrency Isolation (`bulkhead.go`)**:
  - `Bulkhead`, `BulkheadConfig`, `BulkheadPermit`, and `KeyedBulkheads`.
  - Strict `FairnessFIFO` waiter queue with bounded `MaxWaiters` and `MaxWaitDuration`.
  - Cooperative `BulkheadSynchronous` mode and bounded `BulkheadEarlyReturnOnCancel` mode that retains permits (`OrphanedInFlight`) while uncooperative callbacks continue running and never spawns unbounded detached goroutines.
  - Explicit `Shutdown(ctx)` draining and reporting.
- **Local & Keyed Rate Control (`rate_limiter.go`)**:
  - `RateLimiter`, `RateLimiterConfig`, `Reservation` (`Cancel` / `CancelAt` token restoration), and `KeyedRateLimiter`.
  - Cardinality-bounded keyed registries (`MaxKeys`) with active-protection-preserving eviction (`isUnconstrained`) and `OverflowSharedPolicy` / `OverflowRejectNewKeys`.
- **Policy Composition & Native HTTP Integration (`pipeline_and_http.go`)**:
  - `Pipeline` supporting `OrderStandard` (releases bulkhead permits before retry backoff sleeps) and `OrderOuterIsolation`.
  - `HTTPRoundTripper`, `NewHTTPClient`, `DoHTTP`, `ParseRetryAfter` (RFC 9110 delta-seconds and `HTTP-date`), bounded discarded response draining (`MaxDiscardDrainBytes`), replayable body verification (`req.GetBody`), and inbound `HTTPAdmissionMiddleware`.
  - Deterministic virtual clock (`FakeClock`) and seedable `RandSource` (`NewDeterministicRand`).
