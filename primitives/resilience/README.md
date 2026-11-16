# `rawgo-resilience` (`github.com/ericsonweah/rawgo/primitives/resilience`) — `v0.2.0`

`rawgo-resilience` (`resilience.Version == "0.2.0"`) is a zero-third-party-dependency Go resilience primitive providing **context-aware retries with explicit uncertain-outcome policies, Google SRE Chapter 21 client-side adaptive throttling, live congestion-aware AIMD bulkheads, speculative tail-latency hedging (`ExecuteHedged[T]`), generation-fenced circuit breakers, concurrency isolation (bulkheads), local/keyed token-bucket rate control, deliberate policy composition, and standard-library `net/http` integration**.

It is completely self-contained (`0` external dependencies, `0` sibling RawGo primitive dependencies, `0` background goroutines started on import) and works directly in any standard Go application or composed through RawGo MVC.

---

## 1. Quickstart (Standalone Go Application)

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/resilience"
)

func main() {
	// 1. Configure individual policies or compose them into a Pipeline.
	retryCfg := resilience.DefaultRetryConfig("inventory-fetch")
	retryCfg.MaxAttempts = 3 // Includes initial call (1 initial + up to 2 retries)
	retryCfg.TotalBudget = 2 * time.Second
	retryCfg.DefaultReplay = resilience.ReplayIdempotent
	retryer, _ := resilience.NewRetryer(retryCfg)

	cbCfg := resilience.DefaultCircuitBreakerConfig("inventory-fetch")
	cbCfg.ConsecutiveFailureThreshold = 5
	cbCfg.OpenTimeout = 10 * time.Second
	breaker, _ := resilience.NewCircuitBreaker(cbCfg)

	bhCfg := resilience.DefaultBulkheadConfig("inventory-fetch")
	bhCfg.MaxConcurrent = 32
	bhCfg.MaxWaiters = 16
	bhCfg.MaxWaitDuration = 250 * time.Millisecond
	bulkhead, _ := resilience.NewBulkhead(bhCfg)

	pipe, _ := resilience.NewPipeline(resilience.PipelineConfig{
		Name:           "inventory-pipeline",
		Order:          resilience.OrderStandard,
		Retryer:        retryer,
		CircuitBreaker: breaker,
		Bulkhead:       bulkhead,
	})

	// 2. Execute typed or untyped operations.
	qty, err := resilience.ExecutePipelineValue(pipe, context.Background(), func(ctx context.Context) (int, error) {
		return 42, nil
	})
	if err != nil {
		if errors.Is(err, resilience.ErrUncertainOutcome) {
			fmt.Println("Outcome is uncertain — reconcile remote state before replaying:", err)
		}
		return
	}
	fmt.Println("Available stock:", qty)
}
```

---

## 2. Conceptual Guide & Core Policies

### 2.1 Context-Aware Retries & Explicit Outcome Semantics (`Retryer`)

- **Attempt Counting**: `RetryConfig.MaxAttempts` **always includes the initial execution** (`MaxAttempts = 1` means 1 initial call and 0 retries; `MaxAttempts = 3` means 1 initial call and up to 2 retries).
- **Time Budgets**: `RetryConfig.TotalBudget` bounds the entire logical operation—including bulkhead admission waiting, rate-limiter waiting, attempt execution (`AttemptTimeout`), and backoff sleeps. If the next backoff delay or `Retry-After` minimum delay cannot fit within the remaining budget, the retryer stops immediately with `ErrTimeBudgetExhausted` (or `ErrRetryAfterExceedsBudget`) rather than sleeping pointlessly or retrying early.
- **Backoff & Jitter**: Exponential backoff (`BaseDelay * Multiplier^(attempt-1)` capped at `MaxDelay`) with four jitter modes:
  - `JitterFull` (default): uniform in `[0, cappedDelay]`
  - `JitterEqual`: `cappedDelay/2 + uniform(0, cappedDelay/2)`
  - `JitterDecorrelated`: `min(MaxDelay, uniform(BaseDelay, prevDelay * 3))`
  - `JitterNone`: exact deterministic exponential delay
- **Nested Retry Suppression**: `Retryer.Execute` attaches ownership metadata to the attempt `context.Context`. If an inner `Retryer` is invoked inside an outer `Retryer`, `NestedPolicy: NestedRetrySingleAttempt` (default) suppresses inner retries (`MaxAttempts = 1`) so retry counts never multiply ($M \times N \to M \times 1$).
- **Retry Budgets (`RetryBudget`)**: Tracks a token ratio (`RetryRatio`, e.g., `0.2` retries per request, plus `BurstRetries`). During a 100% downstream outage, once the retry budget drains, retries are denied with `ErrRetryBudgetExhausted`.

### 2.2 Outcome & Replay Safety Decision Table

`rawgo-resilience` separates three orthogonal questions after every failed attempt:
1. **Is the error eligible for retry?** (`Classification.Eligibility == RetryEligible`)
2. **What is known about whether the operation took effect?** (`EffectKnowledge`)
3. **Is repeating the operation safe under the configured `ReplayMode`?**

| `EffectKnowledge` | Meaning | `ReplayOnlyIfNotStarted` (Default) | `ReplayIdempotent` | `ReplayDeduplicated` (Requires `VerifiedServerContract: true`) | `ReplayAlwaysUnsafeOverride` |
|---|---|---|---|---|---|
| `EffectNotStarted` | Refused locally or before bytes left the client (`MarkNotStarted`, dial refusal, local rate/breaker/bulkhead reject before dispatch) | **ALLOW REPLAY** | **ALLOW REPLAY** | **ALLOW REPLAY** | **ALLOW REPLAY** |
| `EffectRejectedNoSideEffects` | Remote server explicitly rejected request before committing state (`MarkRejectedNoSideEffects`, HTTP `429`, `503`) | **ALLOW REPLAY** | **ALLOW REPLAY** | **ALLOW REPLAY** | **ALLOW REPLAY** |
| `EffectUncertain` | Timeout, connection reset (`ECONNRESET`, `io.ErrUnexpectedEOF`), or lost response after `RecordAttemptDispatched(ctx, hint)` | **REFUSE (`ErrUnsafeReplay` + `ErrUncertainOutcome`)** | **ALLOW REPLAY** | **ALLOW REPLAY** *(only if `Key != ""` and `VerifiedServerContract == true`)* | **ALLOW REPLAY** |
| `EffectCommitted` | Operation committed side effects (`MarkCommittedWithLostResponse`) | **REFUSE (`ErrUnsafeReplay` + `ErrUncertainOutcome`)** | **ALLOW REPLAY** | **ALLOW REPLAY** *(only if `Key != ""` and `VerifiedServerContract == true`)* | **ALLOW REPLAY** |

> **Important**: Passing a `DeduplicationContract` with `Key: "uuid"` but `VerifiedServerContract: false` does **not** authorize replay on `EffectUncertain` or `EffectCommitted`. An idempotency key string alone does not prove the downstream server enforces atomic deduplication.
>
> **Reconciling Uncertain Outcomes**: When `errors.Is(err, resilience.ErrUncertainOutcome)` is true, inspect `var outErr *resilience.OutcomeError` (`errors.As(err, &outErr)`) for `outErr.ReconciliationHint`, `outErr.Effect`, and `outErr.Attempts`, and query the downstream system's read/status endpoint before re-issuing a non-idempotent mutation.

### 2.3 Generation-Fenced Circuit Breakers (`CircuitBreaker`)

- **States**: `BreakerClosed` $\to$ `BreakerOpen` $\to$ `BreakerHalfOpen` $\to$ `BreakerClosed` (or back to `BreakerOpen`).
- **Dual Thresholds**: Trips from `Closed` to `Open` when either:
  - `ConsecutiveFailures >= ConsecutiveFailureThreshold`, or
  - Rolling window samples in `ObservationWindow` (divided into `BucketCount` pre-allocated ring buckets) reach `MinSamples` and `WindowFailureRate >= FailureRateThreshold`.
- **Failure Attribution**: Only downstream failures (`Classification.AffectsBreaker == true`) count toward breaker health. Caller cancellations (`context.Canceled`), local admission rejections (`ErrBulkheadFull`, `ErrRateLimited`, `ErrBreakerOpen`), and client validation/auth errors (`400`, `401`, `403`, `404`, `422`) are ignored for breaker health.
- **Monotonic Generation Fencing**: Every state transition increments a monotonic `uint64` generation counter. Each admitted call receives a `*BreakerLease` bound to the admission generation. If a slow call from Generation 1 finishes after the breaker has already tripped to `Open` (Gen 2) and entered `HalfOpen` (Gen 3), its late completion is recognized as stale (`StaleCompletionsIgnored++`) and never corrupts active recovery probes.
- **Half-Open Probe Protection**: Admits at most `HalfOpenMaxProbes` concurrent probes. Extra callers during `HalfOpen` fail fast with `ErrBreakerHalfOpenMaxProbes` (preventing recovery stampedes). If an admitted probe is canceled by its caller or panics (when `PanicTripsBreaker == false`), the probe slot is released cleanly so the breaker never deadlocks in `HalfOpen`.

### 2.4 Concurrency Isolation (`Bulkhead`)

- **Permits & Fairness**: Bounds concurrent executions to `MaxConcurrent` and queued waiters to `MaxWaiters` (`0` = fail-fast; `> 0` = strict `FairnessFIFO` queue with `MaxWaitDuration`).
- **Cooperative Cancellation & Uncooperative Callbacks**:
  - `BulkheadSynchronous` (default): `Execute` runs the callback on the caller's goroutine and releases the permit when the callback returns.
  - `BulkheadEarlyReturnOnCancel`: Runs the callback in a managed worker goroutine so `Execute` can return `ErrUncooperativeCallback` (wrapping `ctx.Err()`) as soon as `ctx` expires. **Crucially, the execution permit is NOT released while the uncooperative callback is still running** (`Snapshot().OrphanedInFlight` tracks it, and the permit is released only when the callback finally exits). Total running + orphaned callbacks never exceed `MaxConcurrent`.

### 2.5 Local & Keyed Rate Control (`RateLimiter`, `KeyedRateLimiter`)

- **Scope**: Local in-memory token bucket (`Rate` tokens/sec, maximum `Burst`). Does not claim cluster-wide distributed enforcement.
- **Admission & Reservations**:
  - `Allow()` / `AllowN(n)`: Non-blocking immediate check.
  - `Reserve()` / `ReserveN(n, maxWait)`: Returns a `*Reservation` with `.OK()`, `.Delay()`, and `.Cancel()` / `.CancelAt(now)`. Canceling an unacted reservation restores unused tokens to the bucket without exceeding `Burst`.
  - `Wait(ctx)` / `WaitN(ctx, n)`: Reserves a token, verifies the required delay fits within both `MaxWaitDuration` and `ctx.Done()` / deadline, sleeps deterministically via `Clock.Sleep`, and automatically cancels the reservation (restoring tokens) if `ctx` is canceled while waiting.
- **Untrusted Key Flood Protection (`KeyedRateLimiter`, `KeyedCircuitBreakers`, `KeyedBulkheads`)**:
  - Capped at `MaxKeys` (`DefaultMaxKeys = 4096`).
  - When `MaxKeys` is reached, eviction only removes expired or oldest **unconstrained** entries (e.g., full token buckets with zero waiters, or healthy closed breakers with zero failures). Actively rate-limited or open-breaker keys are **never** evicted by a flood of untrusted keys.

---

## 3. Policy Composition & Ordering (`Pipeline`)

Policies can be used independently or composed via `Pipeline`. Ordering matters:

### `OrderStandard` (Default & Recommended)

```text
Caller
  └── Retryer (TotalBudget, RetryBudget, NestedSuppression, Backoff + Jitter)
        └── Per-Attempt Pipeline:
              1. CircuitBreaker (fast-fails when downstream is Open; observes each attempt)
              2. RateLimiter    (consumes 1 token per attempt; bounds retry throughput)
              3. Bulkhead       (acquires permit ONLY during active attempt execution)
              4. Operation(attemptCtx)
```

- **Why `OrderStandard` is default**:
  1. **No Permit Holding During Backoff**: The `Bulkhead` permit is released as soon as Attempt 1 finishes—**before** `Retryer` sleeps for backoff. Waiting in backoff never starves concurrent callers of bulkhead execution slots.
  2. **Per-Attempt Circuit Breaker Accounting**: Each failed downstream attempt is recorded immediately on the `CircuitBreaker`, tripping the breaker mid-retry if the threshold is reached and fast-failing subsequent retries (`ErrBreakerOpen` is marked `EffectNotStarted` and non-retryable).
  3. **Per-Attempt Rate Control**: Retries consume rate-limiter capacity alongside initial calls.

### `OrderOuterIsolation` (Explicit Opt-In)

```text
Caller -> Bulkhead -> RateLimiter -> Retryer -> CircuitBreaker -> Operation
```

Use `OrderOuterIsolation` only when you intentionally want a caller to hold its bulkhead concurrency slot across all retry attempts and backoff delays.

---

## 4. Standard-Library HTTP Integration

### Outbound Client (`NewHTTPClient` / `HTTPRoundTripper`)

```go
httpCfg := resilience.DefaultHTTPConfig(pipe)
httpCfg.MaxDiscardDrainBytes = 8 * 1024 // Bounded 8 KiB drain before closing discarded responses
client, rt, err := resilience.NewHTTPClient(httpCfg)
```

- **Replay Safety for Outbound Requests**:
  - `GET`, `HEAD`, `OPTIONS`, and `TRACE` (plus `PUT`/`DELETE` when `AllowPutDeleteRetry: true`) are classified as idempotent.
  - Non-idempotent methods (`POST`, `PATCH`) refuse automatic retry unless authorized via `WithHTTPReplayMode(ctx, ReplayIdempotent)` or `WithHTTPDeduplicationContract(ctx, contract, reconciliationHint)` with `VerifiedServerContract: true`.
  - Requests with a non-nil `req.Body` require a non-nil `req.GetBody` factory so the body can be rewound before retry; otherwise replay fails safely with `ErrBodyNotReplayable`.
- **`Retry-After` Compliance**: Parses RFC 9110 `Retry-After` headers (both delta-seconds and `HTTP-date`) on `429 Too Many Requests` and `503 Service Unavailable`. Uses the server-requested delay as a floor for the next retry backoff, and aborts immediately with `ErrRetryAfterExceedsBudget` if the delay exceeds the caller's remaining budget.
- **Transport Retry Interaction**: Standard `http.Transport` may retry certain pre-write connection errors on idempotent requests internally. `HTTPRoundTripper` governs application-visible attempts above `Base` (`http.RoundTripper`); to avoid double retry layers, disable custom transport-level retry wrappers when using `HTTPRoundTripper`.

### Inbound Handler Protection (`HTTPAdmissionMiddleware`)

Wraps an inbound `http.Handler` with an optional `KeyedRateLimiter` / `RateLimiter` and `Bulkhead`. Inbound handlers are **never** automatically rerun or replayed. Rejected requests receive `429 Too Many Requests` or `503 Service Unavailable` with a `Retry-After` header.

---

## 5. Lifecycle, Shutdown & Operational Guidance

- **Explicit Shutdown**: Call `bulkhead.Shutdown(ctx)` or `pipeline.Shutdown(ctx)` during graceful service termination. New admissions immediately fail with `ErrPolicyClosed`, queued waiters are woken and aborted, and `Shutdown` waits until in-flight executions (including any `OrphanedInFlight` callbacks in `BulkheadEarlyReturnOnCancel` mode) drain or `ctx` expires.
- **Observability Without External Dependencies**:
  - Call `.Snapshot()` on any `Retryer`, `RetryBudget`, `CircuitBreaker`, `Bulkhead`, `RateLimiter`, `Keyed*`, `Pipeline`, or `HTTPRoundTripper` for JSON-serializable point-in-time counters.
  - Register `Hooks` (`OnAttemptStart`, `OnAttemptFinish`, `OnRetryDelay`, `OnRetryExhausted`, `OnUncertainOutcome`, `OnBreakerStateChange`, `OnAdmissionRejected`, `OnRateWait`)—all invoked **outside internal locks** with panic recovery.

---

## 6. v0.2.0 Adaptive Overload, AIMD Congestion & Speculative Hedging

### 6.1 Google SRE Chapter 21 Client-Side `AdaptiveThrottle`

`NewAdaptiveThrottle(cfg)` tracks client `requests` and backend `accepts` across a pre-allocated $O(1)$ sliding ring-buffer window (default 120 buckets $\times$ 1s = 120s, injectable `Clock`, deterministic seedable/atomic SplitMix64 jitter):

$$P_{\text{reject}} = \max\!\left(0, \frac{\text{requests} - K \cdot \text{accepts}}{\text{requests} + 1}\right)$$

- Default $K = 2.0$ (`Multiplier`) with configurable `MinRequests` floor before probabilistic shedding activates.
- `Allow() bool`, `RecordAccept()`, `RecordReject()`, `Execute`, `ExecuteAdaptiveThrottleValue[T]`, and `Snapshot()`.
- Locally shed calls fail immediately with `MarkNotStarted(ErrAdaptiveThrottled)` (`EffectNotStarted`, `LocalRejection: true`), guaranteeing outer policies know zero bytes left the client while preserving probe traffic ($P_{\text{reject}} < 1.0$) for automatic recovery.

### 6.2 Live Congestion-Aware `AIMDBulkhead`

`NewAIMDBulkhead(cfg)` dynamically adjusts `CurrentLimit` in `[MinLimit, MaxLimit]` based on observed RTT and overload signals:
- **Additive-Increase**: `+StepUp` at most once per `TargetRTT` window when `sampleRTT <= TargetRTT` and concurrency utilization `>= 0.5`.
- **Multiplicative-Decrease**: `floor(CurrentLimit * BackoffFactor)` immediately on overload error, timeout, or latency bloat (`sampleRTT > 2 * TargetRTT`).
- Usable standalone (`Acquire(ctx)` / `Release()`), inside `PipelineConfig.AIMDBulkhead`, or attached to inbound HTTP handlers via `AIMDBulkhead.HTTPMiddleware` / `HTTPAdmissionConfig.AIMDBulkhead`.

### 6.3 Speculative Tail-Latency Hedging (`ExecuteHedged[T]`, `LatencyQuantileTracker`, `HedgeBudget`)

`ExecuteHedged[T](ctx, HedgedCallConfig, fn func(ctx context.Context, leg int) (T, error))` bounds tail latency without violating mutation safety:
- **Replay-Safety Gate**: Launches a speculative second leg **only** when `ReplayMode == ReplayIdempotent` or `ReplayMode == ReplayDeduplicated` with `VerifiedServerContract: true`; otherwise runs single-leg (`leg == 1`) synchronously without speculative duplication.
- **Dynamic P95 & Budget Control**: Launches leg 1 immediately; if leg 1 has not finished within `HedgeDelay` (fixed or dynamically estimated by `LatencyQuantileTracker`) and `HedgeBudget` (`MaxHedgeRatio`, e.g. `0.10` + `BurstHedges`) permits, launches leg 2 concurrently, returns the first winning result, and immediately cancels the slower leg's `context.Context`.

---

## 7. Troubleshooting Guide

| Symptom / Error | Cause | Resolution |
|---|---|---|
| `ErrUnsafeReplay` + `ErrUncertainOutcome` on `POST` or RPC | Attempt failed after dispatch (`io.ErrUnexpectedEOF`, timeout) under `ReplayOnlyIfNotStarted` or with an unverified `DeduplicationContract`. | Reconcile remote state using `OutcomeError.ReconciliationHint`, or supply `WithDeduplicationContract(DeduplicationContract{Key: k, Scope: s, VerifiedServerContract: true})` once server-side idempotency is verified. |
| `ErrAdaptiveThrottled` | Client-side `AdaptiveThrottle` locally shed the request because backend acceptance rate fell below $1/K$. | Inspect downstream health via `throttle.Snapshot()`; because `ErrAdaptiveThrottled` carries `EffectNotStarted`, zero bytes left the client. |
| `ErrBodyNotReplayable` | Outbound HTTP retry attempted on a request with a non-nil `Body` and `GetBody == nil`. | Construct the request with `bytes.NewReader`, `strings.NewReader`, or set `req.GetBody` explicitly. |
| `ErrRetryAfterExceedsBudget` | Upstream returned `Retry-After` longer than the remaining `TotalBudget` or `ctx` deadline. | Increase `TotalBudget` if waiting is acceptable, or surface the rate-limit error to the upstream caller. |
| `ErrUncooperativeCallback` | A callback inside a `Bulkhead` configured with `BulkheadEarlyReturnOnCancel` ignored `ctx.Done()`. | Fix the callback to honor `ctx.Done()`; check `bulkhead.Snapshot().OrphanedInFlight` to monitor leaked callback duration. |

---

## 8. Verification Commands

```sh
cd primitives/resilience
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -count=3 -benchtime=100ms -benchmem ./...
```
