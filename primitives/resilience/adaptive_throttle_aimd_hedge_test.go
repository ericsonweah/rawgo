package resilience_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/resilience"
)

func TestVersionV020(t *testing.T) {
	if resilience.Version != "0.2.0" {
		t.Fatalf("Version = %q, want %q", resilience.Version, "0.2.0")
	}
}

func TestAdaptiveThrottle_GoogleSREFormulaWindowAndNotStartedContract(t *testing.T) {
	clk := resilience.NewFakeClock(time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC))
	cfg := resilience.DefaultAdaptiveThrottleConfig("sre-ch21")
	cfg.Clock = clk
	cfg.Multiplier = 2.0
	cfg.MinRequests = 10
	cfg.Window = 120 * time.Second
	cfg.BucketCount = 120
	cfg.Seed = 42

	at, err := resilience.NewAdaptiveThrottle(cfg)
	if err != nil {
		t.Fatalf("NewAdaptiveThrottle failed: %v", err)
	}

	// 1. Below MinRequests floor (9 backend rejections): P_reject MUST remain 0.0!
	for i := 0; i < 9; i++ {
		at.RecordReject()
	}
	snap := at.Snapshot()
	if snap.RejectProbability != 0 {
		t.Fatalf("expected P_reject=0 below MinRequests=10 (have %d reqs), got %v",
			snap.WindowRequests, snap.RejectProbability)
	}

	// 2. Reach 100 requests with 10 accepts (spread across 10 x 1s buckets):
	// We already recorded 9 rejects in bucket 0; add 81 rejects + 10 accepts = 100 requests, 10 accepts.
	for i := 0; i < 81; i++ {
		if i%9 == 0 {
			clk.Advance(time.Second)
		}
		at.RecordReject()
	}
	for i := 0; i < 10; i++ {
		at.RecordAccept()
	}

	snap = at.Snapshot()
	wantProb := (100.0 - 2.0*10.0) / (100.0 + 1.0) // 80 / 101 = 0.792079...
	if math.Abs(snap.RejectProbability-wantProb) > 1e-9 {
		t.Fatalf("RejectProbability = %.9f, want %.9f (reqs=%d accepts=%d)",
			snap.RejectProbability, wantProb, snap.WindowRequests, snap.WindowAccepts)
	}

	// 3. Execute / ExecuteAdaptiveThrottleValue returns MarkNotStarted(ErrAdaptiveThrottled) on local shed,
	// while still allowing probe traffic through!
	var localRejects, dispatched int
	for i := 0; i < 200; i++ {
		val, callErr := resilience.ExecuteAdaptiveThrottleValue(at, context.Background(), func(_ context.Context) (string, error) {
			dispatched++
			return "", errors.New("backend overloaded 503")
		})
		if val != "" {
			t.Fatalf("unexpected value: %q", val)
		}
		if errors.Is(callErr, resilience.ErrAdaptiveThrottled) {
			localRejects++
			cls := resilience.DefaultClassifier(callErr)
			if cls.Effect != resilience.EffectNotStarted {
				t.Fatalf("locally throttled error must have EffectNotStarted, got %s", cls.Effect)
			}
			if !cls.LocalRejection || cls.AffectsBreaker {
				t.Fatalf("expected LocalRejection=true and AffectsBreaker=false, got %+v", cls)
			}
			if !resilience.EvaluateReplaySafety(cls.Effect, resilience.ReplayOnlyIfNotStarted, resilience.DeduplicationContract{}) {
				t.Fatalf("MarkNotStarted(ErrAdaptiveThrottled) must be safe for outer failover policies")
			}
		}
	}
	if localRejects == 0 || dispatched == 0 {
		t.Fatalf("expected heavy local shedding PLUS non-zero probe traffic: localRejects=%d dispatched=%d",
			localRejects, dispatched)
	}

	// 4. Advance sliding window past 120s and send healthy traffic -> P_reject returns to 0.0!
	clk.Advance(125 * time.Second)
	snapAfterExpiry := at.Snapshot()
	if snapAfterExpiry.WindowRequests != 0 || snapAfterExpiry.WindowAccepts != 0 || snapAfterExpiry.RejectProbability != 0 {
		t.Fatalf("expected clean window after 125s rotation, got %+v", snapAfterExpiry)
	}
	for i := 0; i < 50; i++ {
		if err := at.Execute(context.Background(), func(_ context.Context) error { return nil }); err != nil {
			t.Fatalf("healthy request unexpectedly throttled: %v", err)
		}
	}
	if at.Snapshot().RejectProbability != 0 {
		t.Fatalf("expected 0 reject probability on 100%% healthy traffic, got %v", at.Snapshot().RejectProbability)
	}
}

func TestAIMDBulkhead_CongestionControlAndHTTPMiddleware(t *testing.T) {
	clk := resilience.NewFakeClock(time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC))
	cfg := resilience.DefaultAIMDBulkheadConfig("aimd-db")
	cfg.Clock = clk
	cfg.MinLimit = 2
	cfg.InitialLimit = 4
	cfg.MaxLimit = 10
	cfg.TargetRTT = 20 * time.Millisecond
	cfg.StepUp = 2
	cfg.BackoffFactor = 0.5

	bh, err := resilience.NewAIMDBulkhead(cfg)
	if err != nil {
		t.Fatalf("NewAIMDBulkhead failed: %v", err)
	}
	if bh.CurrentLimit() != 4 {
		t.Fatalf("initial limit = %d, want 4", bh.CurrentLimit())
	}

	// 1. Low utilization (< 0.5: 1 in flight out of limit 4 = 0.25) must NOT inflate CurrentLimit!
	pLow, err := bh.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(5 * time.Millisecond)
	pLow.Release()
	if bh.CurrentLimit() != 4 {
		t.Fatalf("expected no additive increase when utilization < 0.5, got limit=%d", bh.CurrentLimit())
	}

	// 2. Utilization >= 0.5 (2 concurrent permits out of limit 4 = 0.5) and sampleRTT <= TargetRTT (10ms <= 20ms):
	// First completion increases limit by +StepUp (4 -> 6); second completion in the SAME RTT window is gated!
	p1, err := bh.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p2, err := bh.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(10 * time.Millisecond)
	p1.Release()
	if bh.CurrentLimit() != 6 {
		t.Fatalf("expected Additive-Increase 4 -> 6, got %d", bh.CurrentLimit())
	}
	p2.Release() // Still within the same 20ms TargetRTT window -> must NOT step up again yet!
	if bh.CurrentLimit() != 6 {
		t.Fatalf("expected once-per-RTT-window gate to hold limit at 6, got %d", bh.CurrentLimit())
	}

	// Advance past TargetRTT window (20ms) and run 3 concurrent fast calls (3/6 = 0.5) -> steps up 6 -> 8!
	clk.Advance(25 * time.Millisecond)
	permits := make([]*resilience.AIMDPermit, 3)
	for i := range permits {
		permits[i], err = bh.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(8 * time.Millisecond)
	for _, p := range permits {
		p.Release()
	}
	if bh.CurrentLimit() != 8 {
		t.Fatalf("expected second RTT window Additive-Increase 6 -> 8, got %d", bh.CurrentLimit())
	}

	// 3. Multiplicative-Decrease on sampleRTT > 2 * TargetRTT (50ms > 40ms): 8 * 0.5 -> 4!
	pSlow, err := bh.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(50 * time.Millisecond)
	pSlow.Release()
	if bh.CurrentLimit() != 4 {
		t.Fatalf("expected Multiplicative-Decrease 8 -> 4 on high RTT, got %d", bh.CurrentLimit())
	}

	// 4. Multiplicative-Decrease on explicit overload error (context.DeadlineExceeded): 4 * 0.5 -> 2 (MinLimit),
	// and subsequent overload clamps at MinLimit=2!
	_ = bh.Execute(context.Background(), func(_ context.Context) error {
		return context.DeadlineExceeded
	})
	if bh.CurrentLimit() != 2 {
		t.Fatalf("expected Multiplicative-Decrease 4 -> 2 on timeout, got %d", bh.CurrentLimit())
	}
	_ = bh.Execute(context.Background(), func(_ context.Context) error {
		return context.DeadlineExceeded
	})
	if bh.CurrentLimit() != 2 {
		t.Fatalf("expected CurrentLimit clamped at MinLimit=2, got %d", bh.CurrentLimit())
	}

	// 5. HTTP Middleware integration: enforces live concurrency limit (503 when full) and reacts to 503 overload!
	httpCfg := resilience.DefaultAIMDBulkheadConfig("aimd-http")
	httpCfg.Clock = clk
	httpCfg.MinLimit = 1
	httpCfg.InitialLimit = 2
	httpCfg.MaxLimit = 4
	httpCfg.BackoffFactor = 0.5
	httpBH, err := resilience.NewAIMDBulkhead(httpCfg)
	if err != nil {
		t.Fatal(err)
	}

	blockCh := make(chan struct{})
	inHandler := make(chan struct{}, 2)
	var return503 atomic.Bool

	mw := resilience.HTTPAdmissionMiddleware(resilience.HTTPAdmissionConfig{
		AIMDBulkhead:      httpBH,
		RetryAfterSeconds: 3,
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if return503.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		inHandler <- struct{}{}
		<-blockCh
		w.WriteHeader(http.StatusOK)
	}))

	// Occupy both slots (InitialLimit = 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "http://example.test/work", nil)
			handler.ServeHTTP(rec, req)
		}()
	}
	<-inHandler
	<-inHandler

	// 3rd concurrent request is rejected immediately with 503 + Retry-After: 3
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "http://example.test/work", nil))
	if rec3.Code != http.StatusServiceUnavailable || rec3.Header().Get("Retry-After") != "3" {
		t.Fatalf("expected 503 with Retry-After=3, got status=%d header=%q", rec3.Code, rec3.Header().Get("Retry-After"))
	}

	close(blockCh)
	wg.Wait()

	// Downstream 503 response triggers Multiplicative-Decrease 2 -> 1!
	return503.Store(true)
	recOverload := httptest.NewRecorder()
	handler.ServeHTTP(recOverload, httptest.NewRequest(http.MethodGet, "http://example.test/work", nil))
	if recOverload.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 from handler, got %d", recOverload.Code)
	}
	if httpBH.CurrentLimit() != 1 {
		t.Fatalf("expected HTTP 503 response to decrease AIMD limit 2 -> 1, got %d", httpBH.CurrentLimit())
	}
}

func TestExecuteHedged_ReplaySafetyRollingP95CancelAndBudget(t *testing.T) {
	// 1. Replay-safety enforcement: non-idempotent / unverified deduplication MUST run single-leg ONLY!
	for _, tc := range []struct {
		name     string
		mode     resilience.ReplayMode
		contract resilience.DeduplicationContract
	}{
		{name: "default_only_if_not_started", mode: resilience.ReplayOnlyIfNotStarted},
		{name: "replay_never", mode: resilience.ReplayNever},
		{
			name: "unverified_dedup_contract",
			mode: resilience.ReplayDeduplicated,
			contract: resilience.DeduplicationContract{
				Key:                    "idem-123",
				Scope:                  "orders",
				VerifiedServerContract: false,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clk := resilience.NewFakeClock(time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC))
			clk.SetAutoAdvance(true)
			var legsCalled atomic.Int32
			var suppressedReason string

			val, err := resilience.ExecuteHedged(context.Background(), resilience.HedgedCallConfig{
				Operation:     "unsafe-post",
				ReplayMode:    tc.mode,
				DedupContract: tc.contract,
				HedgeDelay:    5 * time.Millisecond,
				Clock:         clk,
				OnHedgeSuppressed: func(reason string) {
					suppressedReason = reason
				},
			}, func(legCtx context.Context, leg int) (string, error) {
				legsCalled.Add(1)
				_ = clk.Sleep(legCtx, 50*time.Millisecond)
				return "single", nil
			})
			if err != nil || val != "single" {
				t.Fatalf("unexpected error/val: val=%q err=%v", val, err)
			}
			if legsCalled.Load() != 1 {
				t.Fatalf("unsafe replay mode %q MUST NOT hedge: legsCalled=%d", tc.mode, legsCalled.Load())
			}
			if suppressedReason == "" {
				t.Fatalf("expected OnHedgeSuppressed callback for %s", tc.name)
			}
		})
	}

	// 2. Rolling P95 LatencyQuantileTracker + speculative Leg 2 winning + immediate Leg 1 cancellation!
	tracker := resilience.NewLatencyQuantileTracker(100, 0.95)
	for i := 1; i <= 20; i++ {
		// 19 samples at 10ms, 1 sample at 20ms -> P95 = 10ms (19th of 20), 20th = 20ms
		if i == 20 {
			tracker.Record(40 * time.Millisecond)
		} else {
			tracker.Record(15 * time.Millisecond)
		}
	}
	p95, ok := tracker.Estimate()
	if !ok || p95 != 15*time.Millisecond {
		t.Fatalf("expected P95 = 15ms, got %v (ok=%v)", p95, ok)
	}

	budget, err := resilience.NewHedgeBudget(resilience.HedgeBudgetConfig{
		MaxHedgeRatio: 0.10,
		BurstHedges:   2,
	})
	if err != nil {
		t.Fatalf("NewHedgeBudget failed: %v", err)
	}

	// Fast primary call (< 15ms P95): completes on Leg 1 without spawning Leg 2 or spending hedge token!
	var fastLegs atomic.Int32
	fastVal, err := resilience.ExecuteHedged(context.Background(), resilience.HedgedCallConfig{
		Operation:      "read-profile",
		ReplayMode:     resilience.ReplayIdempotent,
		LatencyTracker: tracker,
		Budget:         budget,
	}, func(_ context.Context, leg int) (string, error) {
		fastLegs.Add(1)
		return "leg1-fast", nil
	})
	if err != nil || fastVal != "leg1-fast" || fastLegs.Load() != 1 {
		t.Fatalf("expected fast leg 1 win with 1 leg total, got val=%q legs=%d err=%v", fastVal, fastLegs.Load(), err)
	}
	if budget.Snapshot().HedgesAllowedTotal != 0 {
		t.Fatalf("fast primary call must not consume hedge token, got %+v", budget.Snapshot())
	}

	// Slow Leg 1 tail spike with deterministic FakeClock:
	// Leg 1 stalls for 500ms; after P95 (15ms), Leg 2 launches, completes in 5ms, returns "leg2-rescued",
	// and IMMEDIATELY cancels Leg 1's context!
	clk := resilience.NewFakeClock(time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC))
	leg1Started := make(chan struct{})
	leg1Canceled := make(chan struct{})
	leg2Started := make(chan struct{})

	type hedgeRes struct {
		val string
		err error
	}
	doneCh := make(chan hedgeRes, 1)

	go func() {
		v, e := resilience.ExecuteHedged(context.Background(), resilience.HedgedCallConfig{
			Operation:  "dedup-mutation",
			ReplayMode: resilience.ReplayDeduplicated,
			DedupContract: resilience.DeduplicationContract{
				Key:                    "idem-ord-555",
				Scope:                  "orders",
				VerifiedServerContract: true,
			},
			HedgeDelay: 20 * time.Millisecond,
			Budget:     budget,
			Clock:      clk,
		}, func(legCtx context.Context, leg int) (string, error) {
			if leg == 1 {
				close(leg1Started)
				if sErr := clk.Sleep(legCtx, 500*time.Millisecond); sErr != nil {
					close(leg1Canceled)
					return "", sErr
				}
				return "leg1-slow", nil
			}
			close(leg2Started)
			if sErr := clk.Sleep(legCtx, 5*time.Millisecond); sErr != nil {
				return "", sErr
			}
			return "leg2-rescued", nil
		})
		doneCh <- hedgeRes{val: v, err: e}
	}()

	<-leg1Started
	// Wait briefly for ExecuteHedged's timer sleeper & leg1 sleeper to register on FakeClock
	deadline := time.Now().Add(time.Second)
	for clk.PendingSleepers() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	// Advance virtual clock by 20ms -> triggers HedgeDelay and launches Leg 2!
	clk.Advance(20 * time.Millisecond)
	<-leg2Started

	for clk.PendingSleepers() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	// Advance virtual clock by 5ms -> Leg 2 wins at t=25ms and cancels Leg 1!
	clk.Advance(5 * time.Millisecond)

	res := <-doneCh
	if res.err != nil || res.val != "leg2-rescued" {
		t.Fatalf("expected leg2-rescued winner, got val=%q err=%v", res.val, res.err)
	}
	select {
	case <-leg1Canceled:
	case <-time.After(time.Second):
		t.Fatalf("slower Leg 1 context was NOT immediately canceled when Leg 2 won")
	}

	// 3. HedgeBudget enforcement: BurstHedges=2; 1 token already spent above (~1.2 remaining).
	// Spend the remaining token on one more slow call, then prove the next slow call is denied hedging!
	tightBudget, err := resilience.NewHedgeBudget(resilience.HedgeBudgetConfig{
		MaxHedgeRatio: 0.10,
		BurstHedges:   1,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Call 1 (slow): spends the 1 burst token -> Leg 2 launches!
	var call1Legs, call2Legs atomic.Int32
	_, _ = resilience.ExecuteHedged(context.Background(), resilience.HedgedCallConfig{
		ReplayMode: resilience.ReplayIdempotent,
		HedgeDelay: 2 * time.Millisecond,
		Budget:     tightBudget,
	}, func(legCtx context.Context, leg int) (int, error) {
		call1Legs.Add(1)
		if leg == 1 {
			time.Sleep(12 * time.Millisecond)
		}
		return leg, nil
	})
	if call1Legs.Load() != 2 {
		t.Fatalf("expected 2 legs when HedgeBudget has 1.0 token, got %d", call1Legs.Load())
	}

	// Call 2 (slow): tokens = 0.1 + 0.1 = 0.2 < 1.0 -> HedgeBudget denies Leg 2!
	val2, err := resilience.ExecuteHedged(context.Background(), resilience.HedgedCallConfig{
		ReplayMode: resilience.ReplayIdempotent,
		HedgeDelay: 2 * time.Millisecond,
		Budget:     tightBudget,
	}, func(_ context.Context, leg int) (int, error) {
		call2Legs.Add(1)
		time.Sleep(8 * time.Millisecond)
		return leg, nil
	})
	if err != nil || val2 != 1 || call2Legs.Load() != 1 {
		t.Fatalf("expected HedgeBudget to suppress Leg 2 (legs=1, val=1), got legs=%d val=%d err=%v",
			call2Legs.Load(), val2, err)
	}
	if tightBudget.Snapshot().HedgesDeniedTotal != 1 {
		t.Fatalf("expected HedgesDeniedTotal=1, got %+v", tightBudget.Snapshot())
	}
}

// ============================================================================
// Benchmarks
// ============================================================================

func BenchmarkAdaptiveThrottleAllowHealthy(b *testing.B) {
	at, err := resilience.NewAdaptiveThrottle(resilience.DefaultAdaptiveThrottleConfig("bench-at-ok"))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if at.Allow() {
			at.RecordAccept()
		}
	}
}

func BenchmarkAdaptiveThrottleAllowOverloaded(b *testing.B) {
	cfg := resilience.DefaultAdaptiveThrottleConfig("bench-at-overload")
	cfg.Seed = 99
	at, err := resilience.NewAdaptiveThrottle(cfg)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		at.RecordReject()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if at.Allow() {
			at.RecordReject()
		}
	}
}

func BenchmarkAIMDBulkheadExecute(b *testing.B) {
	cfg := resilience.DefaultAIMDBulkheadConfig("bench-aimd")
	cfg.MinLimit = 8
	cfg.InitialLimit = 32
	cfg.MaxLimit = 128
	bh, err := resilience.NewAIMDBulkhead(cfg)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	fn := func(_ context.Context) error { return nil }

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := bh.Execute(ctx, fn); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExecuteHedged_FastPrimary(b *testing.B) {
	tracker := resilience.NewLatencyQuantileTracker(256, 0.95)
	for i := 0; i < 64; i++ {
		tracker.Record(25 * time.Millisecond)
	}
	budget, _ := resilience.NewHedgeBudget(resilience.HedgeBudgetConfig{
		MaxHedgeRatio: 0.10,
		BurstHedges:   16,
	})
	cfg := resilience.HedgedCallConfig{
		Operation:      "bench-hedge-fast",
		ReplayMode:     resilience.ReplayIdempotent,
		MinHedgeDelay:  5 * time.Millisecond,
		LatencyTracker: tracker,
		Budget:         budget,
	}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, err := resilience.ExecuteHedged(ctx, cfg, func(_ context.Context, leg int) (int, error) {
			return leg, nil
		})
		if err != nil || v != 1 {
			b.Fatalf("unexpected v=%d err=%v", v, err)
		}
	}
}
