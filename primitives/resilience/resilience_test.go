package resilience

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ============================================================================
// 1. Configuration Validation Tests
// ============================================================================

func TestConfigValidation_AllPolicies(t *testing.T) {
	// RetryConfig validation
	badRetryConfigs := []RetryConfig{
		{MaxAttempts: 0},
		{MaxAttempts: MaxAllowedAttempts + 1},
		{MaxAttempts: 2, TotalBudget: -time.Second},
		{MaxAttempts: 2, AttemptTimeout: -time.Second},
		{MaxAttempts: 2, TotalBudget: 50 * time.Millisecond, AttemptTimeout: 100 * time.Millisecond},
		{MaxAttempts: 2, BaseDelay: -time.Millisecond},
		{MaxAttempts: 2, MaxDelay: -time.Millisecond},
		{MaxAttempts: 2, BaseDelay: 100 * time.Millisecond, MaxDelay: 50 * time.Millisecond},
		{MaxAttempts: 2, Multiplier: 0.5},
		{MaxAttempts: 2, Multiplier: math.NaN()},
		{MaxAttempts: 2, Jitter: "invalid-jitter"},
		{MaxAttempts: 2, DefaultReplay: "invalid-replay"},
		{MaxAttempts: 2, NestedPolicy: "invalid-nested"},
	}
	for i, cfg := range badRetryConfigs {
		if _, err := NewRetryer(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("case %d: expected ErrInvalidConfig, got %v", i, err)
		}
	}

	// RetryBudgetConfig validation
	badBudgets := []RetryBudgetConfig{
		{RetryRatio: 0, BurstRetries: 5},
		{RetryRatio: -0.1, BurstRetries: 5},
		{RetryRatio: 1.5, BurstRetries: 5},
		{RetryRatio: math.NaN(), BurstRetries: 5},
		{RetryRatio: 0.2, BurstRetries: 0},
		{RetryRatio: 0.2, BurstRetries: 5, MinRetriesPerSec: -1},
	}
	for i, cfg := range badBudgets {
		if _, err := NewRetryBudget(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("budget case %d: expected ErrInvalidConfig, got %v", i, err)
		}
	}

	// CircuitBreakerConfig validation
	badBreakers := []CircuitBreakerConfig{
		{ConsecutiveFailureThreshold: 0, FailureRateThreshold: 0, OpenTimeout: time.Second, HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 1},
		{ConsecutiveFailureThreshold: -1, OpenTimeout: time.Second, HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 1},
		{FailureRateThreshold: 1.5, MinSamples: 5, OpenTimeout: time.Second, HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 1},
		{ConsecutiveFailureThreshold: 3, ObservationWindow: 100 * time.Nanosecond, OpenTimeout: time.Second, HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 1},
		{ConsecutiveFailureThreshold: 3, BucketCount: 500, OpenTimeout: time.Second, HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 1},
		{ConsecutiveFailureThreshold: 3, OpenTimeout: 0, HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 1},
		{ConsecutiveFailureThreshold: 3, OpenTimeout: time.Second, HalfOpenMaxProbes: 0, HalfOpenSuccessThreshold: 1},
		{ConsecutiveFailureThreshold: 3, OpenTimeout: time.Second, HalfOpenMaxProbes: 1, HalfOpenSuccessThreshold: 0},
	}
	for i, cfg := range badBreakers {
		if _, err := NewCircuitBreaker(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("breaker case %d: expected ErrInvalidConfig, got %v", i, err)
		}
	}

	// BulkheadConfig validation
	badBulkheads := []BulkheadConfig{
		{MaxConcurrent: 0},
		{MaxConcurrent: 4, MaxWaiters: -1},
		{MaxConcurrent: 4, MaxWaitDuration: -time.Second},
		{MaxConcurrent: 4, Fairness: "lifo"},
		{MaxConcurrent: 4, ExecutionMode: "detached-unlimited"},
	}
	for i, cfg := range badBulkheads {
		if _, err := NewBulkhead(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("bulkhead case %d: expected ErrInvalidConfig, got %v", i, err)
		}
	}

	// RateLimiterConfig validation
	badRates := []RateLimiterConfig{
		{Rate: 0, Burst: 10},
		{Rate: -5, Burst: 10},
		{Rate: math.Inf(1), Burst: 10},
		{Rate: 10, Burst: 0},
		{Rate: 10, Burst: 5, MaxWaitDuration: -time.Second},
		{Rate: 10, Burst: 5, MaxWaiters: -1},
	}
	for i, cfg := range badRates {
		if _, err := NewRateLimiter(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("rate case %d: expected ErrInvalidConfig, got %v", i, err)
		}
	}
}

// ============================================================================
// 2. Outcome Semantics, Lost Response Uncertainty & Replay Authorization Tests
// ============================================================================

func TestRetrySemantics_LostResponseRefusesAutomaticReplayAndPreservesUncertainty(t *testing.T) {
	clk := NewFakeClock(time.Time{})
	clk.SetAutoAdvance(true)

	var uncertainHookCalls int
	var lastUncertainEv UncertainOutcomeEvent

	rCfg := DefaultRetryConfig("payment-capture")
	rCfg.MaxAttempts = 3
	rCfg.BaseDelay = 20 * time.Millisecond
	rCfg.MaxDelay = 100 * time.Millisecond
	rCfg.Clock = clk
	rCfg.Rand = NewDeterministicRand(101)
	rCfg.Hooks = Hooks{
		OnUncertainOutcome: func(ev UncertainOutcomeEvent) {
			uncertainHookCalls++
			lastUncertainEv = ev
		},
	}
	retryer, err := NewRetryer(rCfg)
	if err != nil {
		t.Fatalf("NewRetryer: %v", err)
	}

	// Simulate a non-idempotent operation (charging a customer card) that commits
	// its side effect on the remote server during Attempt 1, but then experiences a
	// connection reset / unexpected EOF before the response arrives.
	var remoteSideEffectCount int
	err = retryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		RecordAttemptDispatched(attemptCtx, "query GET /v1/charges?order_id=ord_991 before retrying")
		remoteSideEffectCount++ // Side effect committed on remote server!
		return io.ErrUnexpectedEOF
	}, WithOperationName("charge.create"))

	if err == nil {
		t.Fatal("expected error when response is lost")
	}
	// Crucial guarantee: unsafe automatic replay MUST be refused (only 1 attempt executed!).
	if remoteSideEffectCount != 1 {
		t.Fatalf("expected remote operation to execute exactly 1 time (no unsafe replay), got %d", remoteSideEffectCount)
	}
	if !errors.Is(err, ErrUncertainOutcome) {
		t.Fatalf("expected errors.Is(err, ErrUncertainOutcome) == true, got %v", err)
	}
	if !errors.Is(err, ErrUnsafeReplay) {
		t.Fatalf("expected errors.Is(err, ErrUnsafeReplay) == true, got %v", err)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected underlying io.ErrUnexpectedEOF to be preserved in error chain, got %v", err)
	}

	var outErr *OutcomeError
	if !errors.As(err, &outErr) {
		t.Fatalf("expected *OutcomeError, got %T", err)
	}
	if !outErr.Uncertain() || outErr.Effect != EffectUncertain || outErr.Attempts != 1 || outErr.StopReason != StopUnsafeReplay {
		t.Fatalf("unexpected OutcomeError fields: %+v", outErr)
	}
	if !strings.Contains(outErr.ReconciliationHint, "ord_991") {
		t.Fatalf("expected reconciliation hint to be preserved, got %q", outErr.ReconciliationHint)
	}
	if uncertainHookCalls != 1 || lastUncertainEv.Effect != EffectUncertain {
		t.Fatalf("expected OnUncertainOutcome hook to fire once, got %d (%+v)", uncertainHookCalls, lastUncertainEv)
	}

	// Verify that a bare idempotency key WITHOUT VerifiedServerContract: true STILL refuses replay!
	remoteSideEffectCount = 0
	errBareKey := retryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		RecordAttemptDispatched(attemptCtx, "reconcile ord_992")
		remoteSideEffectCount++
		return context.DeadlineExceeded
	}, WithDeduplicationContract(DeduplicationContract{
		Key:                    "idem-key-only",
		Scope:                  "payments",
		VerifiedServerContract: false, // Not verified!
	}))
	if remoteSideEffectCount != 1 || !errors.Is(errBareKey, ErrUnsafeReplay) || !errors.Is(errBareKey, ErrUncertainOutcome) {
		t.Fatalf("bare idempotency key without VerifiedServerContract must refuse replay: calls=%d err=%v",
			remoteSideEffectCount, errBareKey)
	}

	// Verify that when a verified external deduplication contract IS supplied,
	// the retryer replays safely and converges on Attempt 3.
	remoteSideEffectCount = 0
	errVerified := retryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		RecordAttemptDispatched(attemptCtx, "reconcile ord_993")
		remoteSideEffectCount++
		if remoteSideEffectCount < 3 {
			return io.ErrUnexpectedEOF
		}
		return nil
	}, WithDeduplicationContract(DeduplicationContract{
		Key:                    "idem-verified-993",
		Scope:                  "merchant:acct_1:charges",
		VerifiedServerContract: true,
	}))
	if errVerified != nil {
		t.Fatalf("expected verified deduplicated operation to succeed on retry, got %v", errVerified)
	}
	if remoteSideEffectCount != 3 {
		t.Fatalf("expected 3 attempts under verified deduplication contract, got %d", remoteSideEffectCount)
	}

	// Verify that under ReplayOnlyIfNotStarted (default), an error proven to be
	// EffectNotStarted (e.g. pre-dispatch dial refusal) IS safely retried!
	preDispatchCalls := 0
	errPreDispatch := retryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		preDispatchCalls++
		if preDispatchCalls < 2 {
			return MarkNotStarted(errors.New("dial tcp: connection refused before send"))
		}
		return nil
	})
	if errPreDispatch != nil || preDispatchCalls != 2 {
		t.Fatalf("expected EffectNotStarted error to be retried safely under default policy: calls=%d err=%v",
			preDispatchCalls, errPreDispatch)
	}
}

// ============================================================================
// 3. Time Budgets, Retry Budgets & Nested Retry Amplification Prevention
// ============================================================================

func TestRetry_TimeBudget_RetryBudget_And_NestedAmplification(t *testing.T) {
	clk := NewFakeClock(time.Time{})
	clk.SetAutoAdvance(true)

	// 1. Overall TotalBudget stops scheduling retries when next backoff exceeds remaining budget
	rCfg := DefaultRetryConfig("budgeted-op")
	rCfg.MaxAttempts = 5
	rCfg.TotalBudget = 60 * time.Millisecond
	rCfg.BaseDelay = 40 * time.Millisecond
	rCfg.MaxDelay = 100 * time.Millisecond
	rCfg.Jitter = JitterNone
	rCfg.DefaultReplay = ReplayIdempotent
	rCfg.Clock = clk

	retryer, err := NewRetryer(rCfg)
	if err != nil {
		t.Fatalf("NewRetryer: %v", err)
	}

	attempts := 0
	err = retryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		attempts++
		// Each attempt takes 15ms; after attempt 1 (15ms), backoff is 40ms (total 55ms <= 60ms).
		// Attempt 2 runs for 5ms and hits the 60ms budget deadline!
		_ = clk.Sleep(attemptCtx, 15*time.Millisecond)
		return errors.New("transient backend error")
	})
	if !errors.Is(err, ErrTimeBudgetExhausted) {
		t.Fatalf("expected ErrTimeBudgetExhausted, got %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts before TotalBudget exhaustion, got %d", attempts)
	}

	// 2. RetryBudget prevents retry storms during 100% outage
	rb, err := NewRetryBudget(RetryBudgetConfig{
		RetryRatio:   0.2, // 0.2 tokens deposited per initial call
		BurstRetries: 2,   // starts with 2 tokens
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("NewRetryBudget: %v", err)
	}

	stormCfg := DefaultRetryConfig("storm-op")
	stormCfg.MaxAttempts = 4
	stormCfg.BaseDelay = time.Millisecond
	stormCfg.MaxDelay = 2 * time.Millisecond
	stormCfg.Jitter = JitterNone
	stormCfg.DefaultReplay = ReplayIdempotent
	stormCfg.Budget = rb
	stormCfg.Clock = clk

	stormRetryer, err := NewRetryer(stormCfg)
	if err != nil {
		t.Fatalf("NewRetryer: %v", err)
	}

	// Call 1 deposits 0.2 (capped at 2.0) and uses 2 retries (tokens -> 0.0) before hitting budget limit on retry 3.
	err = stormRetryer.Execute(context.Background(), func(_ context.Context) error {
		return errors.New("total downstream outage")
	})
	if !errors.Is(err, ErrRetryBudgetExhausted) {
		t.Fatalf("expected ErrRetryBudgetExhausted once retry budget is depleted, got %v", err)
	}
	snap := stormRetryer.Snapshot()
	if snap.BudgetDeniedTotal != 1 || snap.Budget.RetriesAllowedTotal != 2 {
		t.Fatalf("unexpected retry budget snapshot: %+v", snap.Budget)
	}

	// 3. Nested retry amplification prevention (NestedRetrySingleAttempt default)
	outerCfg := DefaultRetryConfig("outer-service")
	outerCfg.MaxAttempts = 3
	outerCfg.BaseDelay = time.Millisecond
	outerCfg.Jitter = JitterNone
	outerCfg.DefaultReplay = ReplayIdempotent
	outerCfg.Clock = clk
	outer, _ := NewRetryer(outerCfg)

	innerCfg := DefaultRetryConfig("inner-client")
	innerCfg.MaxAttempts = 4
	innerCfg.BaseDelay = time.Millisecond
	innerCfg.Jitter = JitterNone
	innerCfg.DefaultReplay = ReplayIdempotent
	innerCfg.NestedPolicy = NestedRetrySingleAttempt
	innerCfg.Clock = clk
	inner, _ := NewRetryer(innerCfg)

	leafInvocations := 0
	_ = outer.Execute(context.Background(), func(outerAttemptCtx context.Context) error {
		return inner.Execute(outerAttemptCtx, func(_ context.Context) error {
			leafInvocations++
			return errors.New("transient leaf failure")
		})
	})
	// Without nested suppression, leafInvocations would be 3 * 4 = 12.
	// With NestedRetrySingleAttempt, leafInvocations is strictly 3 * 1 = 3!
	if leafInvocations != 3 {
		t.Fatalf("expected nested retry suppression to cap leaf invocations at 3 (not 12), got %d", leafInvocations)
	}
	if inner.Snapshot().NestedSuppressedTotal != 3 {
		t.Fatalf("expected NestedSuppressedTotal == 3, got %d", inner.Snapshot().NestedSuppressedTotal)
	}

	// 4. Panics, auth, and validation errors are never retried
	panicCalls := 0
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected PanicRePanic to re-panic")
			}
		}()
		_ = outer.Execute(context.Background(), func(_ context.Context) error {
			panicCalls++
			panic("unexpected nil deref")
		})
	}()
	if panicCalls != 1 {
		t.Fatalf("expected panic to execute only 1 attempt, got %d", panicCalls)
	}
}

// ============================================================================
// 4. CircuitBreaker Accounting, Stale Generations & Half-Open Probe Tests
// ============================================================================

func TestCircuitBreaker_Transitions_StaleCompletions_And_HalfOpenProbes(t *testing.T) {
	clk := NewFakeClock(time.Time{})

	var transitions []BreakerTransitionEvent
	cbCfg := DefaultCircuitBreakerConfig("orders-db")
	cbCfg.ConsecutiveFailureThreshold = 3
	cbCfg.FailureRateThreshold = 0.5
	cbCfg.MinSamples = 4
	cbCfg.ObservationWindow = 10 * time.Second
	cbCfg.OpenTimeout = 5 * time.Second
	cbCfg.HalfOpenMaxProbes = 1
	cbCfg.HalfOpenSuccessThreshold = 2
	cbCfg.Clock = clk
	cbCfg.Hooks = Hooks{
		OnBreakerStateChange: func(ev BreakerTransitionEvent) {
			transitions = append(transitions, ev)
		},
	}

	cb, err := NewCircuitBreaker(cbCfg)
	if err != nil {
		t.Fatalf("NewCircuitBreaker: %v", err)
	}

	// 1. Caller cancellations and local/validation rejections must NOT affect breaker health
	for i := 0; i < 5; i++ {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = cb.Execute(canceledCtx, func(_ context.Context) error {
			return context.Canceled
		})
		_ = cb.Execute(context.Background(), func(_ context.Context) error {
			return ErrValidation
		})
		_ = cb.Execute(context.Background(), func(_ context.Context) error {
			return ErrUnauthorized
		})
	}
	if cb.State() != BreakerClosed || cb.Snapshot().DownstreamFailureTotal != 0 {
		t.Fatalf("expected breaker to remain Closed with 0 downstream failures, got %+v", cb.Snapshot())
	}

	// 2. Admit a slow call in Generation 1 (Closed) before tripping the breaker
	slowLeaseGen1, err := cb.Acquire(context.Background())
	if err != nil || slowLeaseGen1.Generation() != 1 {
		t.Fatalf("Acquire slowLeaseGen1: err=%v gen=%v", err, slowLeaseGen1.Generation())
	}

	// 3. Trip Closed -> Open via 3 consecutive downstream failures
	for i := 0; i < 3; i++ {
		_ = cb.Execute(context.Background(), func(_ context.Context) error {
			return errors.New("connection reset by peer")
		})
	}
	if cb.State() != BreakerOpen {
		t.Fatalf("expected BreakerOpen after 3 consecutive failures, got %s", cb.State())
	}
	if err := cb.Execute(context.Background(), func(_ context.Context) error { return nil }); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen while Open, got %v", err)
	}

	// 4. Advance clock past OpenTimeout (5s) -> transitions to HalfOpen (Generation 3) on next Acquire
	clk.Advance(5*time.Second + time.Millisecond)

	probe1Lease, err := cb.Acquire(context.Background())
	if err != nil {
		t.Fatalf("expected first HalfOpen probe to be admitted, got %v", err)
	}
	if !probe1Lease.IsProbe() || cb.Snapshot().State != BreakerHalfOpen {
		t.Fatalf("expected HalfOpen probe lease, got state=%s", cb.Snapshot().State)
	}

	// 5. Stampede prevention: while probe1Lease is in flight, 20 concurrent callers must be rejected with ErrCircuitOpen
	var rejectedDuringProbe atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := cb.Execute(context.Background(), func(_ context.Context) error { return nil }); errors.Is(err, ErrCircuitOpen) {
				rejectedDuringProbe.Add(1)
			}
		}()
	}
	wg.Wait()
	if rejectedDuringProbe.Load() != 20 {
		t.Fatalf("expected all 20 concurrent callers during active HalfOpen probe to fast-fail with ErrCircuitOpen, got %d",
			rejectedDuringProbe.Load())
	}

	// 6. Now complete the stale slowLeaseGen1 from Generation 1 with an error!
	// It MUST be ignored and MUST NOT trip the HalfOpen breaker back to Open or free probe1Lease's slot!
	slowLeaseGen1.Release(errors.New("late failure from gen 1"))
	snapAfterStale := cb.Snapshot()
	if snapAfterStale.State != BreakerHalfOpen || snapAfterStale.StaleCompletionsIgnored != 1 || snapAfterStale.HalfOpenInFlightProbes != 1 {
		t.Fatalf("stale completion corrupted HalfOpen state: %+v", snapAfterStale)
	}

	// 7. Suppose probe1Lease is canceled by caller (context.Canceled):
	// It must release the probe slot WITHOUT tripping to Open or counting as a success!
	probe1Lease.Release(context.Canceled)
	if cb.Snapshot().State != BreakerHalfOpen || cb.Snapshot().HalfOpenInFlightProbes != 0 || cb.Snapshot().HalfOpenSuccesses != 0 {
		t.Fatalf("canceled probe should release probe slot cleanly in HalfOpen: %+v", cb.Snapshot())
	}

	// 8. Suppose the next HalfOpen probe panics: probe slot must be cleaned up without leaking capacity!
	func() {
		defer func() { _ = recover() }()
		_ = cb.Execute(context.Background(), func(_ context.Context) error {
			panic("probe callback panic")
		})
	}()
	if cb.Snapshot().State != BreakerHalfOpen || cb.Snapshot().HalfOpenInFlightProbes != 0 {
		t.Fatalf("panicked probe leaked HalfOpen probe slot: %+v", cb.Snapshot())
	}

	// 9. Complete 2 consecutive successful probes in HalfOpen -> transitions HalfOpen -> Closed!
	for i := 0; i < 2; i++ {
		if err := cb.Execute(context.Background(), func(_ context.Context) error { return nil }); err != nil {
			t.Fatalf("HalfOpen recovery probe %d failed: %v", i+1, err)
		}
	}
	if cb.State() != BreakerClosed {
		t.Fatalf("expected BreakerClosed after 2 successful probes, got %s", cb.State())
	}
	if len(transitions) != 3 {
		t.Fatalf("expected 3 transitions (Closed->Open, Open->HalfOpen, HalfOpen->Closed), got %d: %+v",
			len(transitions), transitions)
	}
}

func TestCircuitBreaker_SlidingWindowFailureRateThreshold(t *testing.T) {
	clk := NewFakeClock(time.Time{})
	cbCfg := DefaultCircuitBreakerConfig("rate-window-cb")
	cbCfg.ConsecutiveFailureThreshold = 0 // disable consecutive threshold; test pure window rate
	cbCfg.FailureRateThreshold = 0.5      // 50%
	cbCfg.MinSamples = 4
	cbCfg.ObservationWindow = 10 * time.Second
	cbCfg.BucketCount = 10
	cbCfg.Clock = clk

	cb, err := NewCircuitBreaker(cbCfg)
	if err != nil {
		t.Fatalf("NewCircuitBreaker: %v", err)
	}

	// 2 failures + 1 success = 3 samples (< MinSamples 4): breaker stays Closed
	_ = cb.Execute(context.Background(), func(_ context.Context) error { return errors.New("f1") })
	_ = cb.Execute(context.Background(), func(_ context.Context) error { return nil })
	_ = cb.Execute(context.Background(), func(_ context.Context) error { return errors.New("f2") })
	if cb.State() != BreakerClosed {
		t.Fatalf("expected BreakerClosed below MinSamples, got %s", cb.State())
	}

	// Advance 11s so those 3 samples age out of the 10s sliding window!
	clk.Advance(11 * time.Second)
	if cb.Snapshot().WindowSamples != 0 {
		t.Fatalf("expected WindowSamples == 0 after window expiry, got %d", cb.Snapshot().WindowSamples)
	}

	// Now record 2 successes and 2 failures within the window (4 samples, 50% failure rate >= 0.5) -> trips Open!
	_ = cb.Execute(context.Background(), func(_ context.Context) error { return nil })
	_ = cb.Execute(context.Background(), func(_ context.Context) error { return errors.New("f1") })
	_ = cb.Execute(context.Background(), func(_ context.Context) error { return nil })
	_ = cb.Execute(context.Background(), func(_ context.Context) error { return errors.New("f2") })
	if cb.State() != BreakerOpen {
		t.Fatalf("expected BreakerOpen at 50%% failure rate with 4 samples, got %s", cb.State())
	}
}

// ============================================================================
// 5. Bulkhead Concurrency Isolation, FIFO Fairness & Stubborn Callback Tests
// ============================================================================

func TestBulkhead_FIFOFairness_PermitRetentionOnUncooperativeCallback_And_Shutdown(t *testing.T) {
	// 1. Deterministic FIFO waiter ordering
	bh, err := NewBulkhead(BulkheadConfig{
		Name:          "fifo-bulkhead",
		MaxConcurrent: 1,
		MaxWaiters:    3,
	})
	if err != nil {
		t.Fatalf("NewBulkhead: %v", err)
	}

	p0, err := bh.Acquire(context.Background())
	if err != nil {
		t.Fatalf("initial Acquire: %v", err)
	}

	var mu sync.Mutex
	var order []int
	entered := make([]chan struct{}, 3)
	doneWg := sync.WaitGroup{}

	for i := 0; i < 3; i++ {
		idx := i + 1
		entered[i] = make(chan struct{})
		doneWg.Add(1)
		go func(id int, ch chan struct{}) {
			defer doneWg.Done()
			close(ch)
			p, aErr := bh.Acquire(context.Background())
			if aErr != nil {
				t.Errorf("waiter %d Acquire failed: %v", id, aErr)
				return
			}
			mu.Lock()
			order = append(order, id)
			mu.Unlock()
			p.Release()
		}(idx, entered[i])
		<-entered[i]
		// Wait until waiter idx is queued in bh.waiters before starting the next waiter
		for bh.Snapshot().Waiters < idx {
			time.Sleep(time.Millisecond)
		}
	}

	// 4th waiter when MaxWaiters=3 must fail immediately with ErrBulkheadFull
	if _, err := bh.Acquire(context.Background()); !errors.Is(err, ErrBulkheadFull) {
		t.Fatalf("expected 4th waiter to be rejected with ErrBulkheadFull, got %v", err)
	}

	// Release p0: waiters 1, 2, 3 must acquire and finish in strict FIFO order [1, 2, 3]
	p0.Release()
	doneWg.Wait()

	if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("expected strict FIFO order [1 2 3], got %v", order)
	}

	// 2. Cooperative cancellation & permit retention when callback ignores cancellation
	earlyBh, err := NewBulkhead(BulkheadConfig{
		Name:          "early-return-bulkhead",
		MaxConcurrent: 2,
		MaxWaiters:    0,
		ExecutionMode: BulkheadEarlyReturnOnCancel,
	})
	if err != nil {
		t.Fatalf("NewBulkhead early-return: %v", err)
	}

	releaseStubborn := make(chan struct{})
	stubbornStarted := make(chan struct{}, 2)

	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		err := earlyBh.Execute(ctx, func(_ context.Context) error {
			stubbornStarted <- struct{}{}
			// Deliberately ignore ctx.Done() and stay running until releaseStubborn closes!
			<-releaseStubborn
			return nil
		})
		cancel()
		if !errors.Is(err, ErrUncooperativeCallback) {
			t.Fatalf("expected ErrUncooperativeCallback on early return, got %v", err)
		}
	}
	<-stubbornStarted
	<-stubbornStarted

	// CRITICAL GUARANTEE: Even though both Execute calls timed out and returned to their
	// callers, the 2 uncooperative callbacks are still running, so their 2 permits MUST
	// still be held (InFlight == 2, OrphanedInFlight == 2) and a 3rd call MUST be rejected!
	snap := earlyBh.Snapshot()
	if snap.InFlight != 2 || snap.OrphanedInFlight != 2 || snap.AvailablePermits != 0 {
		t.Fatalf("expected 2 permits retained while uncooperative callbacks run, got %+v", snap)
	}
	if err := earlyBh.Execute(context.Background(), func(_ context.Context) error { return nil }); !errors.Is(err, ErrBulkheadFull) {
		t.Fatalf("expected 3rd call to be rejected with ErrBulkheadFull while stubborn callbacks hold permits, got %v", err)
	}

	// Release the stubborn callbacks and verify permits are returned and Shutdown succeeds cleanly.
	close(releaseStubborn)
	shCtx, shCancel := context.WithTimeout(context.Background(), time.Second)
	defer shCancel()
	rep, err := earlyBh.Shutdown(shCtx)
	if err != nil || rep.RemainingInFlight != 0 {
		t.Fatalf("expected clean Shutdown once stubborn callbacks exit: rep=%+v err=%v", rep, err)
	}
}

// ============================================================================
// 6. RateLimiter Reservations, Cancellation & Untrusted Key Flood Protection
// ============================================================================

func TestRateLimiter_ReservationCancel_And_KeyedUntrustedFloodProtection(t *testing.T) {
	clk := NewFakeClock(time.Time{})

	lim, err := NewRateLimiter(RateLimiterConfig{
		Name:            "api-limiter",
		Rate:            10.0, // 1 token per 100ms
		Burst:           2,
		MaxWaitDuration: 500 * time.Millisecond,
		Clock:           clk,
	})
	if err != nil {
		t.Fatalf("NewRateLimiter: %v", err)
	}

	// Impossible request > Burst
	if err := lim.WaitN(context.Background(), 3); !errors.Is(err, ErrRateBurstExceeded) {
		t.Fatalf("expected ErrRateBurstExceeded for n > Burst, got %v", err)
	}

	// Consume initial burst of 2 immediately
	if !lim.Allow() || !lim.Allow() {
		t.Fatal("expected initial burst of 2 tokens to be allowed immediately")
	}
	if lim.Allow() {
		t.Fatal("expected 3rd immediate token to be rejected")
	}

	// Reserve 2 tokens (needs 200ms wait), then cancel the reservation!
	res := lim.ReserveN(2, 500*time.Millisecond)
	if !res.OK() || res.Delay() != 200*time.Millisecond {
		t.Fatalf("expected 200ms reservation delay, got ok=%v delay=%v", res.OK(), res.Delay())
	}
	// Cancel reservation: unused tokens are restored so the next caller only waits 100ms for 1 token (not 300ms!)
	res.Cancel()
	resNext := lim.ReserveN(1, 500*time.Millisecond)
	if !resNext.OK() || resNext.Delay() != 100*time.Millisecond {
		t.Fatalf("expected canceled reservation to restore tokens (next delay 100ms), got ok=%v delay=%v",
			resNext.OK(), resNext.Delay())
	}
	resNext.Cancel()

	// KeyedRateLimiter under untrusted key flood: active protection MUST NOT be reset!
	keyed, err := NewKeyedRateLimiter(KeyedRateLimiterConfig{
		MaxKeys:        4,
		IdleTTL:        time.Minute,
		OverflowPolicy: OverflowSharedPolicy,
		Template: RateLimiterConfig{
			Name:            "tenant-rate",
			Rate:            1.0, // 1 token/sec
			Burst:           2,
			MaxWaitDuration: 0, // fail-fast
			Clock:           clk,
		},
	})
	if err != nil {
		t.Fatalf("NewKeyedRateLimiter: %v", err)
	}

	// "tenant-victim" exhausts its burst of 2 tokens and is now actively rate-limited.
	if !keyed.Allow("tenant-victim") || !keyed.Allow("tenant-victim") {
		t.Fatal("expected tenant-victim initial burst to succeed")
	}
	if keyed.Allow("tenant-victim") {
		t.Fatal("expected tenant-victim to be rate-limited after burst")
	}

	// Now flood 200 untrusted keys at the same timestamp!
	for i := 0; i < 200; i++ {
		_ = keyed.Allow(fmt.Sprintf("untrusted-key-%d", i))
	}

	// 1. Memory bound: ActiveKeys must never exceed MaxKeys (4).
	kSnap := keyed.Snapshot()
	if kSnap.ActiveKeys > 4 {
		t.Fatalf("expected ActiveKeys <= 4, got %d", kSnap.ActiveKeys)
	}
	// 2. Active protection preservation: "tenant-victim" MUST still be rate-limited!
	// If eviction had dropped "tenant-victim", calling Allow("tenant-victim") would
	// recreate a fresh bucket with Burst=2 and return true!
	if keyed.Allow("tenant-victim") {
		t.Fatal("SECURITY DEFECT: untrusted key flood evicted active rate-limited key and reset its burst!")
	}

	// 3. Advance clock by 5 seconds so all 4 tracked buckets replenish to full Burst=2 (unconstrained).
	clk.Advance(5 * time.Second)
	if !keyed.Allow("new-legitimate-key") {
		t.Fatal("expected new key to be admitted and evict an idle unconstrained key after replenishment")
	}
	if keyed.Snapshot().EvictionsTotal == 0 {
		t.Fatal("expected idle unconstrained key eviction after replenishment")
	}
}

// ============================================================================
// 7. Composed Pipeline & Standard-Library HTTP Integration Tests
// ============================================================================

func TestPipeline_DoesNotHoldBulkheadPermitDuringRetryBackoff(t *testing.T) {
	clk := NewFakeClock(time.Time{})

	bh, _ := NewBulkhead(BulkheadConfig{
		Name:          "single-slot-bh",
		MaxConcurrent: 1,
		MaxWaiters:    0,
		Clock:         clk,
	})
	var inFlightDuringBackoff int = -1
	rCfg := DefaultRetryConfig("pipeline-retry")
	rCfg.MaxAttempts = 2
	rCfg.BaseDelay = 50 * time.Millisecond
	rCfg.Jitter = JitterNone
	rCfg.DefaultReplay = ReplayIdempotent
	rCfg.Clock = clk
	rCfg.Hooks = Hooks{
		OnRetryDelay: func(_ RetryDelayEvent) {
			// Observe bulkhead in-flight count right as backoff sleep begins!
			inFlightDuringBackoff = bh.Snapshot().InFlight
		},
	}
	clk.SetAutoAdvance(true)
	retryer, _ := NewRetryer(rCfg)

	pipe, err := NewPipeline(PipelineConfig{
		Name:     "standard-pipe",
		Order:    OrderStandard,
		Retryer:  retryer,
		Bulkhead: bh,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	calls := 0
	err = pipe.Execute(context.Background(), func(_ context.Context) error {
		calls++
		if bh.Snapshot().InFlight != 1 {
			t.Errorf("expected Bulkhead.InFlight == 1 during callback execution, got %d", bh.Snapshot().InFlight)
		}
		if calls == 1 {
			return errors.New("attempt 1 transient error")
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("expected pipeline to succeed on attempt 2: calls=%d err=%v", calls, err)
	}
	if inFlightDuringBackoff != 0 {
		t.Fatalf("expected Bulkhead permit to be released BEFORE retry backoff sleep (InFlight == 0), got %d",
			inFlightDuringBackoff)
	}
}

func TestHTTPIntegration_BodyReplay_RetryAfter_BoundedDrain_And_InboundMiddleware(t *testing.T) {
	clk := NewFakeClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	clk.SetAutoAdvance(true)

	rCfg := DefaultRetryConfig("http-retry")
	rCfg.MaxAttempts = 3
	rCfg.TotalBudget = 5 * time.Second
	rCfg.BaseDelay = 10 * time.Millisecond
	rCfg.MaxDelay = 100 * time.Millisecond
	rCfg.Jitter = JitterNone
	rCfg.Clock = clk
	retryer, _ := NewRetryer(rCfg)

	cbCfg := DefaultCircuitBreakerConfig("http-cb")
	cbCfg.ConsecutiveFailureThreshold = 5
	cbCfg.Clock = clk
	cb, _ := NewCircuitBreaker(cbCfg)

	pipe, _ := NewPipeline(PipelineConfig{
		Name:           "http-pipeline",
		Retryer:        retryer,
		CircuitBreaker: cb,
		Clock:          clk,
	})

	var serverHits atomic.Int32
	largeErrorPayload := bytes.Repeat([]byte("X"), 32*1024) // 32 KiB error body

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := serverHits.Add(1)
		switch r.URL.Path {
		case "/flaky-get":
			if hit == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write(largeErrorPayload)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "ok-on-retry")

		case "/retry-after-too-long":
			w.Header().Set("Retry-After", "60") // 60s exceeds 5s TotalBudget!
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "slow down")

		case "/post-order":
			bodyBytes, _ := io.ReadAll(r.Body)
			if hit == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(bodyBytes)
		}
	}))
	defer srv.Close()

	httpCfg := DefaultHTTPConfig(pipe)
	httpCfg.MaxDiscardDrainBytes = 4096 // 4 KiB drain cap
	httpCfg.Clock = clk
	client, rt, err := NewHTTPClient(httpCfg)
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	// 1. GET /flaky-get honors Retry-After: 1s, bounded-drains at most 4096 bytes of the 32 KiB
	// discarded 503 response body, closes it, and succeeds on Attempt 2.
	serverHits.Store(0)
	resp, err := client.Get(srv.URL + "/flaky-get")
	if err != nil {
		t.Fatalf("GET /flaky-get failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok-on-retry" {
		t.Fatalf("unexpected GET response: status=%d body=%q", resp.StatusCode, string(body))
	}
	httpSnap := rt.Snapshot()
	if httpSnap.DiscardedResponsesClosed != 1 || httpSnap.DiscardedBytesDrained != 4096 || httpSnap.RetryAfterHonoredTotal != 1 {
		t.Fatalf("expected 1 discarded response closed with exactly 4096 bytes drained, got %+v", httpSnap)
	}

	// 2. GET /retry-after-too-long stops immediately when Retry-After (60s) > TotalBudget (5s)
	serverHits.Store(0)
	_, err = client.Get(srv.URL + "/retry-after-too-long")
	if !errors.Is(err, ErrRetryAfterExceedsBudget) {
		t.Fatalf("expected ErrRetryAfterExceedsBudget when Retry-After exceeds TotalBudget, got %v", err)
	}
	if serverHits.Load() != 1 {
		t.Fatalf("expected exactly 1 call before stopping on excessive Retry-After, got %d", serverHits.Load())
	}

	// 3. POST /post-order with non-replayable body (GetBody == nil) refuses replay
	serverHits.Store(0)
	nonReplayableReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/post-order", io.NopCloser(strings.NewReader(`{"item":"book"}`)))
	nonReplayableReq.GetBody = nil
	_, err = client.Do(nonReplayableReq)
	if !errors.Is(err, ErrBodyNotReplayable) {
		t.Fatalf("expected ErrBodyNotReplayable when POST body has nil GetBody, got %v", err)
	}
	if serverHits.Load() != 1 {
		t.Fatalf("expected 1 hit for non-replayable POST, got %d", serverHits.Load())
	}

	// 4. POST /post-order with replayable body (bytes.NewReader sets GetBody) WITHOUT deduplication
	// contract refuses automatic replay after 502 BadGateway (EffectUncertain)!
	serverHits.Store(0)
	unsafePostReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/post-order", bytes.NewReader([]byte(`{"item":"laptop"}`)))
	unsafePostReq.Header.Set("Idempotency-Key", "unverified-header-key")
	_, err = client.Do(unsafePostReq)
	if !errors.Is(err, ErrUnsafeReplay) || !errors.Is(err, ErrUncertainOutcome) {
		t.Fatalf("expected POST 502 without verified deduplication contract to refuse replay with ErrUnsafeReplay & ErrUncertainOutcome, got %v", err)
	}
	if serverHits.Load() != 1 {
		t.Fatalf("expected 1 hit when POST replay is unauthorized, got %d", serverHits.Load())
	}

	// 5. POST /post-order WITH verified deduplication contract replays body via GetBody and succeeds on Attempt 2!
	serverHits.Store(0)
	dedupCtx := WithHTTPDeduplicationContract(context.Background(), DeduplicationContract{
		Key:                    "idem-order-77",
		Scope:                  "orders-service",
		VerifiedServerContract: true,
	}, "GET /orders/by-idempotency-key/idem-order-77")
	safePostReq, _ := http.NewRequestWithContext(dedupCtx, http.MethodPost, srv.URL+"/post-order", bytes.NewReader([]byte(`{"item":"workstation"}`)))
	postResp, err := client.Do(safePostReq)
	if err != nil {
		t.Fatalf("expected deduplicated POST to succeed on Attempt 2, got %v", err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusCreated || string(postBody) != `{"item":"workstation"}` || serverHits.Load() != 2 {
		t.Fatalf("unexpected deduplicated POST result: status=%d body=%q hits=%d",
			postResp.StatusCode, string(postBody), serverHits.Load())
	}

	// 6. Inbound HTTPAdmissionMiddleware enforces rate limit & bulkhead without ever replaying handlers
	inLim, _ := NewRateLimiter(RateLimiterConfig{
		Name:  "inbound-rate",
		Rate:  1.0,
		Burst: 1,
		Clock: clk,
	})
	handlerCalls := 0
	mw := HTTPAdmissionMiddleware(HTTPAdmissionConfig{
		RateLimiter:       inLim,
		RetryAfterSeconds: 2,
	})
	protectedHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		handlerCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))

	rec1 := httptest.NewRecorder()
	protectedHandler.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/submit", nil))
	if rec1.Code != http.StatusInternalServerError || handlerCalls != 1 {
		t.Fatalf("expected inbound handler to run exactly once (never retried), calls=%d status=%d", handlerCalls, rec1.Code)
	}

	rec2 := httptest.NewRecorder()
	protectedHandler.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/submit", nil))
	if rec2.Code != http.StatusTooManyRequests || rec2.Header().Get("Retry-After") != "2" || handlerCalls != 1 {
		t.Fatalf("expected 2nd immediate inbound call to be rejected with 429 and Retry-After: 2, status=%d", rec2.Code)
	}
}

func TestJitterStrategies_RetryAfterHTTPDate_And_OuterIsolationOrder(t *testing.T) {
	baseNow := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

	// ParseRetryAfter with RFC 1123 HTTP-date
	d, ok := ParseRetryAfter("Fri, 06 Nov 2026 12:00:45 GMT", baseNow)
	if !ok || d != 45*time.Second {
		t.Fatalf("expected 45s from HTTP-date Retry-After, got ok=%v d=%v", ok, d)
	}
	if _, ok := ParseRetryAfter("-5", baseNow); ok {
		t.Fatal("expected negative Retry-After to be rejected")
	}
	if _, ok := ParseRetryAfter("not-a-date", baseNow); ok {
		t.Fatal("expected invalid Retry-After to be rejected")
	}

	// Test all 4 jitter strategies deterministically
	for _, j := range []JitterStrategy{JitterFull, JitterEqual, JitterDecorrelated, JitterNone} {
		clk := NewFakeClock(baseNow)
		clk.SetAutoAdvance(true)
		cfg := DefaultRetryConfig("jitter-" + string(j))
		cfg.MaxAttempts = 4
		cfg.BaseDelay = 10 * time.Millisecond
		cfg.MaxDelay = 100 * time.Millisecond
		cfg.Jitter = j
		cfg.DefaultReplay = ReplayIdempotent
		cfg.Clock = clk
		cfg.Rand = NewDeterministicRand(777)

		r, err := NewRetryer(cfg)
		if err != nil {
			t.Fatalf("NewRetryer(%s): %v", j, err)
		}
		_ = r.Execute(context.Background(), func(_ context.Context) error {
			return errors.New("fail")
		})
		sleeps := clk.Sleeps()
		if len(sleeps) != 3 {
			t.Fatalf("expected 3 backoff sleeps for %s, got %v", j, sleeps)
		}
		for _, s := range sleeps {
			if s < 0 || s > 100*time.Millisecond {
				t.Fatalf("sleep %v out of [0, 100ms] bounds for %s", s, j)
			}
		}
	}

	// Verify OrderOuterIsolation holds Bulkhead permit during retry backoff when explicitly requested
	clk := NewFakeClock(baseNow)
	bh, _ := NewBulkhead(BulkheadConfig{
		Name:          "outer-bh",
		MaxConcurrent: 1,
		Clock:         clk,
	})
	var inFlightDuringOuterBackoff int = -1
	rCfg := DefaultRetryConfig("outer-retry")
	rCfg.MaxAttempts = 2
	rCfg.BaseDelay = 25 * time.Millisecond
	rCfg.Jitter = JitterNone
	rCfg.DefaultReplay = ReplayIdempotent
	rCfg.Clock = clk
	rCfg.Hooks = Hooks{
		OnRetryDelay: func(_ RetryDelayEvent) {
			inFlightDuringOuterBackoff = bh.Snapshot().InFlight
		},
	}
	clk.SetAutoAdvance(true)
	retryer, _ := NewRetryer(rCfg)

	outerPipe, err := NewPipeline(PipelineConfig{
		Name:     "outer-pipe",
		Order:    OrderOuterIsolation,
		Retryer:  retryer,
		Bulkhead: bh,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewPipeline(OrderOuterIsolation): %v", err)
	}
	calls := 0
	_ = outerPipe.Execute(context.Background(), func(_ context.Context) error {
		calls++
		if calls == 1 {
			return errors.New("retryable")
		}
		return nil
	})
	if inFlightDuringOuterBackoff != 1 {
		t.Fatalf("expected OrderOuterIsolation to retain Bulkhead permit across backoff (InFlight == 1), got %d",
			inFlightDuringOuterBackoff)
	}
}

func TestConcurrentStress_AllPoliciesAndKeyedRegistries(t *testing.T) {
	rCfg := DefaultRetryConfig("stress-retry")
	rCfg.MaxAttempts = 3
	rCfg.BaseDelay = 100 * time.Microsecond
	rCfg.MaxDelay = 500 * time.Microsecond
	rCfg.DefaultReplay = ReplayIdempotent
	retryer, _ := NewRetryer(rCfg)

	cbCfg := DefaultCircuitBreakerConfig("stress-cb")
	cbCfg.ConsecutiveFailureThreshold = 8
	cbCfg.OpenTimeout = 2 * time.Millisecond
	cbCfg.HalfOpenMaxProbes = 2
	cbCfg.HalfOpenSuccessThreshold = 2
	cb, _ := NewCircuitBreaker(cbCfg)

	rlCfg := DefaultRateLimiterConfig("stress-rl")
	rlCfg.Rate = 50000
	rlCfg.Burst = 100
	rlCfg.MaxWaitDuration = 2 * time.Millisecond
	rl, _ := NewRateLimiter(rlCfg)

	bhCfg := DefaultBulkheadConfig("stress-bh")
	bhCfg.MaxConcurrent = 8
	bhCfg.MaxWaiters = 16
	bhCfg.MaxWaitDuration = 2 * time.Millisecond
	bh, _ := NewBulkhead(bhCfg)

	pipe, err := NewPipeline(PipelineConfig{
		Name:           "stress-pipeline",
		Order:          OrderStandard,
		Retryer:        retryer,
		CircuitBreaker: cb,
		RateLimiter:    rl,
		Bulkhead:       bh,
	})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}

	keyedCB, _ := NewKeyedCircuitBreakers(KeyedCircuitBreakersConfig{
		MaxKeys:  8,
		Template: cbCfg,
	})
	keyedBH, _ := NewKeyedBulkheads(KeyedBulkheadsConfig{
		MaxKeys:  8,
		Template: bhCfg,
	})
	keyedRL, _ := NewKeyedRateLimiter(KeyedRateLimiterConfig{
		MaxKeys:  8,
		Template: rlCfg,
	})

	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
				if i%7 == 0 {
					cancel() // exercise caller cancellation path
				}
				_ = pipe.Execute(ctx, func(_ context.Context) error {
					if (id+i)%4 == 0 {
						return errors.New("simulated downstream fault")
					}
					return nil
				})
				key := fmt.Sprintf("k-%d", (id+i)%16)
				_ = keyedCB.Execute(ctx, key, func(_ context.Context) error {
					if i%5 == 0 {
						return errors.New("keyed cb fault")
					}
					return nil
				})
				_ = keyedBH.Execute(ctx, key, func(_ context.Context) error {
					return nil
				})
				_ = keyedRL.Wait(ctx, key)
				cancel()
			}
		}(g)
	}
	wg.Wait()

	snap := pipe.Snapshot()
	if snap.Bulkhead.InFlight != 0 || snap.Bulkhead.Waiters != 0 {
		t.Fatalf("leaked bulkhead permits or waiters after stress test: %+v", snap.Bulkhead)
	}
	if snap.CircuitBreaker.InFlight != 0 || snap.CircuitBreaker.HalfOpenInFlightProbes != 0 {
		t.Fatalf("leaked circuit breaker in-flight or probe slots after stress test: %+v", snap.CircuitBreaker)
	}
	if snap.Retry.InFlight != 0 {
		t.Fatalf("leaked retryer in-flight count after stress test: %+v", snap.Retry)
	}

	shCtx, shCancel := context.WithTimeout(context.Background(), time.Second)
	defer shCancel()
	if err := pipe.Shutdown(shCtx); err != nil {
		t.Fatalf("pipe.Shutdown failed: %v", err)
	}
}

func TestWebhookFanOutMeshHMACSignatureCircuitBreakingRetriesAndDLQReplay(t *testing.T) {
	ctx := context.Background()

	// 1. Verify HMAC-SHA256 signing, dual-secret key rotation, tampering detection, and replay window.
	body := []byte(`{"id":"evt_01","topic":"orders.created","amount":12500}`)
	ts := time.Now().Unix()
	sigHeader := SignWebhookPayload(body, ts, "primary-secret-key", "previous-secret-key")
	if !strings.HasPrefix(sigHeader, fmt.Sprintf("t=%d,v1=", ts)) {
		t.Fatalf("unexpected signature header format: %s", sigHeader)
	}
	if err := VerifyWebhookSignature(body, sigHeader, "primary-secret-key", 5*time.Minute); err != nil {
		t.Fatalf("VerifyWebhookSignature with primary secret failed: %v", err)
	}
	if err := VerifyWebhookSignature(body, sigHeader, "previous-secret-key", 5*time.Minute); err != nil {
		t.Fatalf("VerifyWebhookSignature with secondary secret failed: %v", err)
	}
	if err := VerifyWebhookSignature([]byte(`{"id":"evt_01","tampered":true}`), sigHeader, "primary-secret-key", 5*time.Minute); !errors.Is(err, ErrInvalidWebhookSignature) {
		t.Fatalf("expected ErrInvalidWebhookSignature on tampered payload, got %v", err)
	}
	expiredSig := SignWebhookPayload(body, time.Now().Add(-10*time.Minute).Unix(), "primary-secret-key")
	if err := VerifyWebhookSignature(body, expiredSig, "primary-secret-key", 5*time.Minute); !errors.Is(err, ErrWebhookTimestampExpired) {
		t.Fatalf("expected ErrWebhookTimestampExpired on expired timestamp, got %v", err)
	}

	// 2. Stand up two HTTP receiver endpoints:
	//    - EpHealthy: always verifies HMAC-SHA256 and returns 200 OK
	//    - EpFlaky: fails while failMode==1 (returns 503), then succeeds when failMode==0
	var healthyHits atomic.Int32
	var flakyHits atomic.Int32
	var flakyFailMode atomic.Int32
	flakyFailMode.Store(1)

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sig := r.Header.Get(HeaderWebhookSignature)
		if err := VerifyWebhookSignature(raw, sig, "healthy-secret", 5*time.Minute); err != nil {
			http.Error(w, "bad signature: "+err.Error(), http.StatusUnauthorized)
			return
		}
		healthyHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer healthySrv.Close()

	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sig := r.Header.Get(HeaderWebhookSignature)
		if err := VerifyWebhookSignature(raw, sig, "flaky-secret", 5*time.Minute); err != nil {
			http.Error(w, "bad signature: "+err.Error(), http.StatusUnauthorized)
			return
		}
		flakyHits.Add(1)
		if flakyFailMode.Load() == 1 {
			http.Error(w, `{"error":"downstream outage"}`, http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"recovered":true}`))
	}))
	defer flakySrv.Close()

	store := NewMemoryWebhookDeliveryStore()
	mesh, err := NewWebhookFanOutMesh(WebhookMeshConfig{
		DeliveryStore:               store,
		DefaultMaxAttempts:          2,
		BaseRetryDelay:              2 * time.Millisecond,
		MaxRetryDelay:               10 * time.Millisecond,
		ConsecutiveFailureThreshold: 2,
		BreakerOpenTimeout:          250 * time.Millisecond,
		EnforceTenantIsolation:      true,
	})
	if err != nil {
		t.Fatalf("NewWebhookFanOutMesh: %v", err)
	}

	mesh.RegisterEndpoint(WebhookEndpoint{
		ID:       "ep_healthy",
		TenantID: "tenant_a",
		URL:      healthySrv.URL,
		Secret:   "healthy-secret",
		Patterns: []string{"orders.*"},
		Active:   true,
	})
	mesh.RegisterEndpoint(WebhookEndpoint{
		ID:       "ep_flaky",
		TenantID: "tenant_a",
		URL:      flakySrv.URL,
		Secret:   "flaky-secret",
		Patterns: []string{"orders.*"},
		Active:   true,
	})

	// 3. Fan out event #1: ep_healthy succeeds (1 attempt), ep_flaky retries twice (2 attempts), trips its circuit breaker, and enters dead_letter.
	ev1 := WebhookEvent{
		OutboxID:  "outbox_evt_1",
		Topic:     "orders.created",
		EventName: "orders.created",
		TenantID:  "tenant_a",
		Table:     "orders",
		Stage:     "created",
		ModelID:   "ord_101",
		Payload:   []byte(`{"id":"ord_101","status":"paid"}`),
	}
	res1, err := mesh.FanOut(ctx, ev1)
	if err == nil {
		t.Fatalf("expected FanOut ev1 to report partial failure from ep_flaky")
	}
	if len(res1) != 2 {
		t.Fatalf("expected 2 delivery results, got %d", len(res1))
	}
	if healthyHits.Load() != 1 {
		t.Fatalf("expected 1 hit on healthy endpoint, got %d", healthyHits.Load())
	}
	if flakyHits.Load() != 2 {
		t.Fatalf("expected 2 retry attempts on flaky endpoint, got %d", flakyHits.Load())
	}
	if state := mesh.BreakerState("ep_flaky"); state != BreakerOpen {
		t.Fatalf("expected ep_flaky circuit breaker to be BreakerOpen after 2 consecutive failures, got %v", state)
	}
	if state := mesh.BreakerState("ep_healthy"); state != BreakerClosed {
		t.Fatalf("expected ep_healthy circuit breaker to remain BreakerClosed, got %v", state)
	}

	// 4. Fan out event #2 while ep_flaky's circuit breaker is OPEN:
	//    ep_healthy still receives the event normally, while ep_flaky fails fast via circuit breaker without hitting flakySrv!
	ev2 := WebhookEvent{
		OutboxID:  "outbox_evt_2",
		Topic:     "orders.updated",
		EventName: "orders.updated",
		TenantID:  "tenant_a",
		Table:     "orders",
		Stage:     "updated",
		ModelID:   "ord_101",
		Payload:   []byte(`{"id":"ord_101","status":"shipped"}`),
	}
	_, _ = mesh.FanOut(ctx, ev2)
	if healthyHits.Load() != 2 {
		t.Fatalf("expected healthy endpoint to receive ev2 (total 2 hits), got %d", healthyHits.Load())
	}
	if flakyHits.Load() != 2 {
		t.Fatalf("expected open circuit breaker to short-circuit ep_flaky without network hits (still 2), got %d", flakyHits.Load())
	}

	// Verify 2 dead-letter records exist in store for ep_flaky.
	deadLetters, err := store.ListDeliveries(ctx, "ep_flaky", "dead_letter")
	if err != nil {
		t.Fatalf("ListDeliveries dead_letter: %v", err)
	}
	if len(deadLetters) != 2 {
		t.Fatalf("expected 2 dead_letter deliveries for ep_flaky, got %d", len(deadLetters))
	}

	// 5. Recover ep_flaky and replay all dead letters!
	flakyFailMode.Store(0)
	replayed, err := mesh.ReplayAllDeadLetters(ctx, "ep_flaky", true)
	if err != nil {
		t.Fatalf("ReplayAllDeadLetters: %v", err)
	}
	if len(replayed) != 2 {
		t.Fatalf("expected 2 replayed deliveries, got %d", len(replayed))
	}
	for _, r := range replayed {
		if r.Status != "delivered" {
			t.Fatalf("expected replayed delivery to be delivered, got %+v", r)
		}
	}
	remainingDLQ, _ := store.ListDeliveries(ctx, "ep_flaky", "dead_letter")
	if len(remainingDLQ) != 0 {
		t.Fatalf("expected 0 remaining dead letters after replay, got %d", len(remainingDLQ))
	}
	if state := mesh.BreakerState("ep_flaky"); state != BreakerClosed {
		t.Fatalf("expected ep_flaky circuit breaker to be BreakerClosed after replay, got %v", state)
	}
}

func TestChaosEngineNetworkPartitionsClockSkewPacketLossAndDeterministicScheduleReplay(t *testing.T) {
	ctx := context.Background()
	ce := NewChaosEngine(20261109)
	ce.SetSimulateDelayOnly(true)

	// 1. Asymmetric and symmetric network partitions
	ce.PartitionLink("node-a", "node-b", true) // asymmetric: node-a -> node-b blocked, node-b -> node-a open
	if !ce.IsPartitioned("node-a", "node-b") {
		t.Fatal("expected node-a -> node-b to be partitioned")
	}
	if ce.IsPartitioned("node-b", "node-a") {
		t.Fatal("expected node-b -> node-a to remain unpartitioned on asymmetric link")
	}
	_, _, err := ce.InterceptTransport(ctx, "tcp", "node-a", "node-b", "cluster.gossip", []byte("ping"))
	if !errors.Is(err, ErrChaosNetworkPartition) {
		t.Fatalf("expected ErrChaosNetworkPartition on node-a -> node-b, got %v", err)
	}
	ce.HealLink("node-a", "node-b")

	// 2. Node clock skew
	ce.SetNodeClockSkew("node-c", 45*time.Second)
	decSkew := ce.Evaluate(ctx, ChaosProbe{
		Protocol:   "ws",
		SourceNode: "node-c",
		Route:      "/ws/live",
	})
	if decSkew.ClockSkew != 45*time.Second {
		t.Fatalf("expected 45s clock skew on node-c, got %v", decSkew.ClockSkew)
	}

	// 3. Deterministic schedule replay with seeded PRNG (Probability = 0.5)
	ce.ClearRules()
	ce.AddRule(ChaosRule{
		ID:          "flaky_udp_loss",
		FaultType:   FaultPacketLoss,
		Protocol:    "udp",
		Probability: 0.5,
		Enabled:     true,
	})

	ce.Reseed(99999)
	run1 := make([]bool, 20)
	for i := 0; i < 20; i++ {
		d := ce.Evaluate(ctx, ChaosProbe{Protocol: "udp", Route: "telemetry.emit"})
		run1[i] = d.PacketDropped
	}

	ce.Reseed(99999)
	for i := 0; i < 20; i++ {
		d := ce.Evaluate(ctx, ChaosProbe{Protocol: "udp", Route: "telemetry.emit"})
		if d.PacketDropped != run1[i] {
			t.Fatalf("deterministic schedule replay diverged at step %d: got %v want %v", i, d.PacketDropped, run1[i])
		}
	}
}


