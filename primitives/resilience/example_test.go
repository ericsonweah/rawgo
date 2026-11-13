package resilience_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/resilience"
)

func ExampleRetryer_safeDefaultsRefuseUncertainReplay() {
	clock := resilience.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	clock.SetAutoAdvance(true)

	cfg := resilience.DefaultRetryConfig("charge-customer")
	cfg.Clock = clock
	cfg.MaxAttempts = 3
	cfg.DefaultReplay = resilience.ReplayOnlyIfNotStarted // Safe default: refuses replay when EffectUncertain

	retryer, err := resilience.NewRetryer(cfg)
	if err != nil {
		panic(err)
	}

	err = retryer.Execute(context.Background(), func(ctx context.Context) error {
		resilience.RecordAttemptDispatched(ctx, "query GET /v1/charges?order_id=ord_991 before retrying")
		// Simulate socket EOF after request bytes were written to wire.
		return resilience.MarkCommittedWithLostResponse(
			errors.New("unexpected EOF after request write"),
			"query GET /v1/charges?order_id=ord_991 before retrying",
		)
	})

	fmt.Printf("Uncertain outcome: %v\n", errors.Is(err, resilience.ErrUncertainOutcome))
	var outErr *resilience.OutcomeError
	if errors.As(err, &outErr) {
		fmt.Printf("Attempts executed: %d, StopReason: %s, Effect: %s\n",
			outErr.Attempts, outErr.StopReason, outErr.Effect)
	}
	// Output:
	// Uncertain outcome: true
	// Attempts executed: 1, StopReason: unsafe_replay, Effect: committed
}

func ExampleCircuitBreaker() {
	clock := resilience.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cfg := resilience.DefaultCircuitBreakerConfig("catalog-backend")
	cfg.Clock = clock
	cfg.ConsecutiveFailureThreshold = 2
	cfg.OpenTimeout = 10 * time.Second
	cfg.HalfOpenMaxProbes = 1
	cfg.HalfOpenSuccessThreshold = 1

	breaker, err := resilience.NewCircuitBreaker(cfg)
	if err != nil {
		panic(err)
	}

	// Trip breaker after 2 consecutive downstream failures.
	_ = breaker.Execute(context.Background(), func(ctx context.Context) error { return errors.New("503 down") })
	_ = breaker.Execute(context.Background(), func(ctx context.Context) error { return errors.New("503 down") })
	fmt.Printf("State after 2 failures: %s\n", breaker.State())

	// Advance past cooldown and succeed on probe.
	clock.Advance(11 * time.Second)
	_ = breaker.Execute(context.Background(), func(ctx context.Context) error { return nil })
	fmt.Printf("State after probe recovery: %s\n", breaker.State())
	// Output:
	// State after 2 failures: open
	// State after probe recovery: closed
}

func ExamplePipeline() {
	clock := resilience.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	clock.SetAutoAdvance(true)

	retryCfg := resilience.DefaultRetryConfig("catalog-get")
	retryCfg.Clock = clock
	retryCfg.MaxAttempts = 2
	retryCfg.DefaultReplay = resilience.ReplayIdempotent
	retryer, _ := resilience.NewRetryer(retryCfg)

	bhCfg := resilience.DefaultBulkheadConfig("catalog-get")
	bhCfg.Clock = clock
	bhCfg.MaxConcurrent = 4
	bulkhead, _ := resilience.NewBulkhead(bhCfg)

	rlCfg := resilience.DefaultRateLimiterConfig("catalog-get")
	rlCfg.Clock = clock
	rlCfg.Rate = 100
	rlCfg.Burst = 10
	limiter, _ := resilience.NewRateLimiter(rlCfg)

	cbCfg := resilience.DefaultCircuitBreakerConfig("catalog-get")
	cbCfg.Clock = clock
	breaker, _ := resilience.NewCircuitBreaker(cbCfg)

	pipe, err := resilience.NewPipeline(resilience.PipelineConfig{
		Name:           "catalog-get-pipeline",
		Order:          resilience.OrderStandard,
		Retryer:        retryer,
		Bulkhead:       bulkhead,
		RateLimiter:    limiter,
		CircuitBreaker: breaker,
		Clock:          clock,
	})
	if err != nil {
		panic(err)
	}

	calls := 0
	val, err := resilience.ExecutePipelineValue(pipe, context.Background(), func(ctx context.Context) (string, error) {
		calls++
		if calls == 1 {
			return "", resilience.MarkRetryable(errors.New("temporary dial timeout"), resilience.EffectNotStarted)
		}
		return "sku-1001", nil
	})
	fmt.Printf("Result: %s, err: %v, calls: %d\n", val, err, calls)
	// Output:
	// Result: sku-1001, err: <nil>, calls: 2
}
