package resilience_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/resilience"
)

// ============================================================================
// Fuzz Targets
// ============================================================================

func FuzzParseRetryAfter(f *testing.F) {
	seeds := []string{
		"",
		"0",
		"1",
		"120",
		"-5",
		"9999999999999999999999999",
		"Wed, 21 Oct 2026 07:28:00 GMT",
		"Thu, 01 Jan 1970 00:00:00 GMT",
		"not-a-valid-header",
		"   42   ",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	now := time.Date(2026, 10, 21, 7, 27, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, header string) {
		d, ok := resilience.ParseRetryAfter(header, now)
		if !ok && d != 0 {
			t.Fatalf("ParseRetryAfter(%q) returned ok=false with non-zero duration %v", header, d)
		}
		if d < 0 {
			t.Fatalf("ParseRetryAfter(%q) returned negative duration %v", header, d)
		}
	})
}

func FuzzCircuitBreakerTransitions(f *testing.F) {
	f.Add([]byte{0, 1, 1, 1, 2, 0, 1, 2, 0, 0})
	f.Add([]byte{1, 1, 1, 3, 2, 1, 2, 0, 0, 0})

	f.Fuzz(func(t *testing.T, ops []byte) {
		clock := resilience.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		cfg := resilience.DefaultCircuitBreakerConfig("fuzz-cb")
		cfg.Clock = clock
		cfg.ConsecutiveFailureThreshold = 3
		cfg.OpenTimeout = 5 * time.Second
		cfg.HalfOpenMaxProbes = 2
		cfg.HalfOpenSuccessThreshold = 2

		cb, err := resilience.NewCircuitBreaker(cfg)
		if err != nil {
			t.Fatal(err)
		}

		for _, op := range ops {
			switch op % 5 {
			case 0: // Success execution
				_ = cb.Execute(context.Background(), func(ctx context.Context) error {
					return nil
				})
			case 1: // Downstream failure
				_ = cb.Execute(context.Background(), func(ctx context.Context) error {
					return errors.New("downstream error")
				})
			case 2: // Advance time past cooldown
				clock.Advance(6 * time.Second)
			case 3: // Acquire and cancel lease without panic
				lease, err := cb.Acquire(context.Background())
				if err == nil {
					lease.Release(context.Canceled)
					// Double-release must be a safe no-op
					lease.Release(errors.New("late double complete"))
				}
			case 4: // Reset
				cb.Reset()
			}

			snap := cb.Snapshot()
			if snap.HalfOpenInFlightProbes < 0 || snap.HalfOpenInFlightProbes > cfg.HalfOpenMaxProbes {
				t.Fatalf("invariant violation: HalfOpenInFlightProbes=%d (max=%d)",
					snap.HalfOpenInFlightProbes, cfg.HalfOpenMaxProbes)
			}
		}
	})
}

func FuzzRateLimiterReservations(f *testing.F) {
	f.Add(uint16(100), uint8(10), uint8(3), uint16(50))
	f.Add(uint16(10), uint8(2), uint8(1), uint16(250))

	f.Fuzz(func(t *testing.T, rate uint16, burst uint8, tokens uint8, advanceMs uint16) {
		r := float64(rate%1000 + 1)
		b := int(burst%50 + 1)
		n := int(tokens%uint8(b) + 1)

		clock := resilience.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		cfg := resilience.DefaultRateLimiterConfig("fuzz-rl")
		cfg.Clock = clock
		cfg.Rate = r
		cfg.Burst = b
		cfg.MaxWaitDuration = 2 * time.Second

		rl, err := resilience.NewRateLimiter(cfg)
		if err != nil {
			t.Fatal(err)
		}

		res1 := rl.ReserveN(n, time.Second)
		if res1.OK() {
			clock.Advance(time.Duration(advanceMs%500) * time.Millisecond)
			res1.Cancel()
		}
		snap := rl.Snapshot()
		if snap.AvailableTokens < -float64(b)*100 || snap.AvailableTokens > float64(b)+1e-6 {
			t.Fatalf("token invariant violated: AvailableTokens=%v (Burst=%d)", snap.AvailableTokens, b)
		}
	})
}

func FuzzRetryBackoffBounds(f *testing.F) {
	f.Add(uint8(0), int64(42), uint8(5))
	f.Add(uint8(1), int64(999), uint8(6))
	f.Add(uint8(2), int64(12345), uint8(4))
	f.Add(uint8(3), int64(-7), uint8(5))

	f.Fuzz(func(t *testing.T, jitterIdx uint8, seed int64, attempts uint8) {
		maxAtt := int(attempts%6) + 1
		clock := resilience.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		clock.SetAutoAdvance(true)

		cfg := resilience.DefaultRetryConfig("fuzz-backoff")
		cfg.Clock = clock
		cfg.Rand = resilience.NewDeterministicRand(uint64(seed))
		cfg.MaxAttempts = maxAtt
		cfg.BaseDelay = 10 * time.Millisecond
		cfg.MaxDelay = 100 * time.Millisecond
		cfg.Multiplier = 2.0
		cfg.DefaultReplay = resilience.ReplayIdempotent

		switch jitterIdx % 4 {
		case 0:
			cfg.Jitter = resilience.JitterFull
		case 1:
			cfg.Jitter = resilience.JitterEqual
		case 2:
			cfg.Jitter = resilience.JitterDecorrelated
		case 3:
			cfg.Jitter = resilience.JitterNone
		}

		var recordedDelays []time.Duration
		cfg.Hooks.OnRetryDelay = func(e resilience.RetryDelayEvent) {
			recordedDelays = append(recordedDelays, e.Delay)
		}

		r, err := resilience.NewRetryer(cfg)
		if err != nil {
			t.Fatal(err)
		}

		_ = r.Execute(context.Background(), func(ctx context.Context) error {
			return resilience.MarkRetryable(errors.New("transient"), resilience.EffectNotStarted)
		})

		for _, d := range recordedDelays {
			if d < 0 || d > cfg.MaxDelay {
				t.Fatalf("backoff delay %v out of [0, %v] bounds", d, cfg.MaxDelay)
			}
		}
	})
}

// ============================================================================
// Benchmarks
// ============================================================================

func BenchmarkDirectExecution(b *testing.B) {
	ctx := context.Background()
	fn := func(ctx context.Context) error { return nil }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = fn(ctx)
	}
}

func BenchmarkRetryerHealthy(b *testing.B) {
	cfg := resilience.DefaultRetryConfig("bench-retry")
	r, err := resilience.NewRetryer(cfg)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	fn := func(ctx context.Context) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := r.Execute(ctx, fn); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCircuitBreakerHealthy(b *testing.B) {
	cfg := resilience.DefaultCircuitBreakerConfig("bench-cb")
	cb, err := resilience.NewCircuitBreaker(cfg)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	fn := func(ctx context.Context) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := cb.Execute(ctx, fn); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCircuitBreakerOpenReject(b *testing.B) {
	cfg := resilience.DefaultCircuitBreakerConfig("bench-cb-open")
	cfg.ConsecutiveFailureThreshold = 1
	cfg.OpenTimeout = time.Hour
	cb, err := resilience.NewCircuitBreaker(cfg)
	if err != nil {
		b.Fatal(err)
	}
	_ = cb.Execute(context.Background(), func(ctx context.Context) error {
		return errors.New("trip")
	})

	ctx := context.Background()
	fn := func(ctx context.Context) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cb.Execute(ctx, fn)
	}
}

func BenchmarkBulkheadHealthy(b *testing.B) {
	cfg := resilience.DefaultBulkheadConfig("bench-bh")
	cfg.MaxConcurrent = 64
	bh, err := resilience.NewBulkhead(cfg)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	fn := func(ctx context.Context) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := bh.Execute(ctx, fn); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBulkheadContended(b *testing.B) {
	cfg := resilience.DefaultBulkheadConfig("bench-bh-contended")
	cfg.MaxConcurrent = 8
	cfg.MaxWaiters = 1024
	cfg.MaxWaitDuration = time.Second
	bh, err := resilience.NewBulkhead(cfg)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	fn := func(ctx context.Context) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = bh.Execute(ctx, fn)
		}
	})
}

func BenchmarkRateLimiterAllow(b *testing.B) {
	cfg := resilience.DefaultRateLimiterConfig("bench-rl")
	cfg.Rate = 1e9
	cfg.Burst = 1_000_000
	rl, err := resilience.NewRateLimiter(cfg)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = rl.Allow()
	}
}

func BenchmarkPipelineComposedHealthy(b *testing.B) {
	r, _ := resilience.NewRetryer(resilience.DefaultRetryConfig("bench-pipe"))
	bhCfg := resilience.DefaultBulkheadConfig("bench-pipe")
	bhCfg.MaxConcurrent = 64
	bh, _ := resilience.NewBulkhead(bhCfg)
	rlCfg := resilience.DefaultRateLimiterConfig("bench-pipe")
	rlCfg.Rate = 1e9
	rlCfg.Burst = 1_000_000
	rl, _ := resilience.NewRateLimiter(rlCfg)
	cb, _ := resilience.NewCircuitBreaker(resilience.DefaultCircuitBreakerConfig("bench-pipe"))

	pipe, err := resilience.NewPipeline(resilience.PipelineConfig{
		Name:           "bench-pipe",
		Order:          resilience.OrderStandard,
		Retryer:        r,
		Bulkhead:       bh,
		RateLimiter:    rl,
		CircuitBreaker: cb,
	})
	if err != nil {
		b.Fatal(err)
	}

	ctx := context.Background()
	fn := func(ctx context.Context) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := pipe.Execute(ctx, fn); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPipelineComposedFailing(b *testing.B) {
	clock := resilience.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	clock.SetAutoAdvance(true)

	rCfg := resilience.DefaultRetryConfig("bench-pipe-fail")
	rCfg.Clock = clock
	rCfg.MaxAttempts = 2
	rCfg.DefaultReplay = resilience.ReplayIdempotent
	r, _ := resilience.NewRetryer(rCfg)

	bhCfg := resilience.DefaultBulkheadConfig("bench-pipe-fail")
	bhCfg.Clock = clock
	bhCfg.MaxConcurrent = 64
	bh, _ := resilience.NewBulkhead(bhCfg)

	cbCfg := resilience.DefaultCircuitBreakerConfig("bench-pipe-fail")
	cbCfg.Clock = clock
	cbCfg.ConsecutiveFailureThreshold = 1_000_000_000
	cbCfg.MinSamples = 1_000_000_000
	cb, _ := resilience.NewCircuitBreaker(cbCfg)

	pipe, err := resilience.NewPipeline(resilience.PipelineConfig{
		Name:           "bench-pipe-fail",
		Order:          resilience.OrderStandard,
		Retryer:        r,
		Bulkhead:       bh,
		CircuitBreaker: cb,
		Clock:          clock,
	})
	if err != nil {
		b.Fatal(err)
	}

	ctx := context.Background()
	transientErr := resilience.MarkRetryable(errors.New("transient"), resilience.EffectNotStarted)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		calls := 0
		if err := pipe.Execute(ctx, func(ctx context.Context) error {
			calls++
			if calls == 1 {
				return transientErr
			}
			return nil
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkKeyedRateLimiterFlood(b *testing.B) {
	cfg := resilience.DefaultRateLimiterConfig("bench-krl")
	cfg.Rate = 1000
	cfg.Burst = 10
	krl, err := resilience.NewKeyedRateLimiter(resilience.KeyedRateLimiterConfig{
		MaxKeys:        256,
		IdleTTL:        time.Minute,
		OverflowPolicy: resilience.OverflowSharedPolicy,
		Template:       cfg,
	})
	if err != nil {
		b.Fatal(err)
	}

	keys := make([]string, 1024)
	for i := range keys {
		keys[i] = fmt.Sprintf("tenant-%d", i)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = krl.Allow(keys[i&1023])
	}
}
