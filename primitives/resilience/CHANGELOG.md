# Changelog — `rawgo-resilience`

All notable changes to `github.com/ericsonweah/rawgo/primitives/resilience` are documented in this file.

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
