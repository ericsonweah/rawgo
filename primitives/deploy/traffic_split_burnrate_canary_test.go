package deploy

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func newManualClock() *manualClock {
	return &manualClock{now: time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)}
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	t := c.now
	c.mu.Unlock()
	return t
}

func (c *manualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	return t
}

func TestMultiWindowBurnRateProgressivePromotionAndValidation(t *testing.T) {
	if Version != "0.7.0" {
		t.Fatalf("expected deploy.Version == 0.7.0, got %q", Version)
	}

	if _, err := NewTrafficSplitCanaryController(MultiWindowBurnRatePolicy{AvailabilitySLOBps: 10000}); !errors.Is(err, ErrInvalidBurnRatePolicy) {
		t.Fatalf("expected ErrInvalidBurnRatePolicy for SLO=10000, got %v", err)
	}
	if _, err := NewTrafficSplitCanaryController(MultiWindowBurnRatePolicy{
		AvailabilitySLOBps: 9990,
		TrafficStepsBps:    []int{500, 100},
	}); !errors.Is(err, ErrInvalidBurnRatePolicy) {
		t.Fatalf("expected ErrInvalidBurnRatePolicy for non-monotonic steps, got %v", err)
	}

	clk := newManualClock()
	pol := DefaultMultiWindowBurnRatePolicy()
	pol.MinSamplesPerStep = 25
	pol.MinBurnRateSamples = 10
	pol.MinBaselineSamples = 10

	ctrl, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController: %v", err)
	}
	if ctrl.CanaryWeightBps() != 100 || ctrl.BaselineWeightBps() != 9900 || ctrl.State() != CanarySplitStateRolling {
		t.Fatalf("unexpected initial state: weight=%d state=%s", ctrl.CanaryWeightBps(), ctrl.State())
	}

	// Insufficient samples (< 25) must hold at step 0 (100 bps).
	for i := 0; i < 15; i++ {
		ctrl.RecordOutcome(CohortBaseline, false, 8*time.Millisecond)
		ctrl.RecordOutcome(CohortCanary, false, 9*time.Millisecond)
	}
	dec, err := ctrl.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if dec.Promoted || ctrl.CanaryWeightBps() != 100 || ctrl.State() != CanarySplitStateRolling {
		t.Fatalf("expected hold before MinSamplesPerStep, got %+v", dec)
	}

	// Progress through [100 -> 500 -> 2500 -> 5000 -> 10000].
	expectedTargets := []int{500, 2500, 5000, 10000}
	for idx, expectedWeight := range expectedTargets {
		for i := 0; i < 25; i++ {
			clk.Advance(time.Second)
			ctrl.RecordOutcome(CohortBaseline, false, 8*time.Millisecond)
			ctrl.RecordOutcome(CohortCanary, false, 9*time.Millisecond)
		}
		dec, err = ctrl.Evaluate()
		if err != nil {
			t.Fatalf("Evaluate step %d: %v", idx, err)
		}
		if !dec.Promoted || dec.CanaryWeightBps != expectedWeight || ctrl.CanaryWeightBps() != expectedWeight {
			t.Fatalf("step %d expected weight %d bps, got dec=%+v", idx, expectedWeight, dec)
		}
	}
	if ctrl.State() != CanarySplitStatePromoted {
		t.Fatalf("expected PROMOTED at 10000 bps, got %s", ctrl.State())
	}
}

func TestMultiWindowFastBurnRollbackAndRecoveredShortWindowReset(t *testing.T) {
	clk := newManualClock()
	pol := DefaultMultiWindowBurnRatePolicy()
	pol.MinSamplesPerStep = 40
	pol.MinBurnRateSamples = 10
	pol.AvailabilitySLOBps = 9990 // 0.1% error budget (0.001)
	pol.FastBurnThreshold = 14.4  // >= 1.44% error rate in BOTH 1h and 5m

	// Part A: Recovered past spike (1h burn >= 14.4x, 5m burn == 0x) must NOT falsely rollback!
	ctrlRecovered, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController: %v", err)
	}
	// At t=0, record 2 errors out of 20 requests (10% error rate = 100x burn).
	for i := 0; i < 20; i++ {
		ctrlRecovered.RecordOutcome(CohortCanary, i < 2, 10*time.Millisecond)
		ctrlRecovered.RecordOutcome(CohortBaseline, false, 10*time.Millisecond)
	}
	// Advance 20 minutes: spike is still inside 1h FastLongWindow, but completely outside 5m FastShortWindow!
	clk.Advance(20 * time.Minute)
	for i := 0; i < 30; i++ {
		clk.Advance(time.Second)
		ctrlRecovered.RecordOutcome(CohortCanary, false, 10*time.Millisecond)
		ctrlRecovered.RecordOutcome(CohortBaseline, false, 10*time.Millisecond)
	}
	decRec, err := ctrlRecovered.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate recovered: %v", err)
	}
	if decRec.RolledBack || decRec.FastLong.BurnRate < 14.4 || decRec.FastShort.BurnRate != 0 {
		t.Fatalf("expected long burn >= 14.4 and short burn == 0 without rollback, got %+v", decRec)
	}

	// Part B: Active simultaneous Fast Burn (both 1h and 5m >= 14.4x) cuts canary to 0 bps immediately!
	ctrlFast, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController: %v", err)
	}
	// 2% error rate (2 errors in 100 requests) -> burn rate = 0.02 / 0.001 = 20.0x >= 14.4x!
	for i := 0; i < 20; i++ {
		clk.Advance(2 * time.Second)
		ctrlFast.RecordOutcome(CohortBaseline, false, 10*time.Millisecond)
		ctrlFast.RecordOutcome(CohortCanary, i == 0, 10*time.Millisecond) // 1/20 = 5% = 50x burn
	}
	decFast, err := ctrlFast.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate fast burn: %v", err)
	}
	if !decFast.RolledBack || decFast.State != CanarySplitStateRolledBackFastBurn || ctrlFast.CanaryWeightBps() != 0 {
		t.Fatalf("expected ROLLED_BACK_FAST_BURN at 0 bps, got %+v", decFast)
	}
	if decFast.FastLong.BurnRate < 14.4 || decFast.FastShort.BurnRate < 14.4 {
		t.Fatalf("expected forensic burn rates >= 14.4, got long=%.2f short=%.2f", decFast.FastLong.BurnRate, decFast.FastShort.BurnRate)
	}
}

func TestMultiWindowSlowBurnPauseAndRollbackPolicy(t *testing.T) {
	clk := newManualClock()
	pol := DefaultMultiWindowBurnRatePolicy()
	pol.AvailabilitySLOBps = 9900 // 1.0% error budget (0.01) so math is crystal clear
	pol.FastBurnThreshold = 14.4  // 14.4% error rate
	pol.SlowBurnThreshold = 6.0   // 6.0% error rate
	pol.MinSamplesPerStep = 20
	pol.MinBurnRateSamples = 20
	pol.SlowBurnAction = SlowBurnPause

	ctrl, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController: %v", err)
	}
	// Inject 10% error rate (2/20): burnRate = 0.10 / 0.01 = 10.0x (>= 6.0x SlowBurn, < 14.4x FastBurn)!
	for i := 0; i < 20; i++ {
		clk.Advance(time.Second)
		ctrl.RecordOutcome(CohortBaseline, false, 8*time.Millisecond)
		ctrl.RecordOutcome(CohortCanary, i < 2, 9*time.Millisecond)
	}
	dec, err := ctrl.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate slow burn pause: %v", err)
	}
	if !dec.Paused || dec.Promoted || dec.RolledBack || dec.State != CanarySplitStatePausedBudgetBurn || ctrl.CanaryWeightBps() != 100 {
		t.Fatalf("expected PAUSED_BUDGET_BURN holding 100 bps, got %+v", dec)
	}

	// Advance past SlowShortWindow (35m > 30m) with 0% errors -> resumes ROLLING and promotes to 500 bps!
	clk.Advance(35 * time.Minute)
	for i := 0; i < 20; i++ {
		clk.Advance(time.Second)
		ctrl.RecordOutcome(CohortBaseline, false, 8*time.Millisecond)
		ctrl.RecordOutcome(CohortCanary, false, 9*time.Millisecond)
	}
	decResume, err := ctrl.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate resume: %v", err)
	}
	if !decResume.Promoted || decResume.State != CanarySplitStateRolling || ctrl.CanaryWeightBps() != 500 {
		t.Fatalf("expected promotion to 500 bps once slow short window cleared, got %+v", decResume)
	}

	// Verify SlowBurnRollback policy rolls back immediately to 0 bps.
	pol.SlowBurnAction = SlowBurnRollback
	ctrlRB, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController rollback: %v", err)
	}
	for i := 0; i < 20; i++ {
		clk.Advance(time.Second)
		ctrlRB.RecordOutcome(CohortBaseline, false, 8*time.Millisecond)
		ctrlRB.RecordOutcome(CohortCanary, i < 2, 9*time.Millisecond)
	}
	decRB, err := ctrlRB.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate slow burn rollback: %v", err)
	}
	if !decRB.RolledBack || decRB.State != CanarySplitStateRolledBackSlowBurn || ctrlRB.CanaryWeightBps() != 0 {
		t.Fatalf("expected ROLLED_BACK_SLOW_BURN at 0 bps, got %+v", decRB)
	}
}

func TestControlVsCanaryLatencyRegressionAndGlobalBrownoutDistinction(t *testing.T) {
	clk := newManualClock()
	pol := DefaultMultiWindowBurnRatePolicy()
	pol.MinSamplesPerStep = 20
	pol.MinBurnRateSamples = 10
	pol.MinBaselineSamples = 10
	pol.MaxCanaryToBaselineP99Ratio = 2.0
	pol.MinAbsoluteLatencyDelta = 10 * time.Millisecond
	pol.MaxHealthyBaselineP99 = 100 * time.Millisecond

	// Scenario 1: Global Upstream Brownout (both baseline=180ms and canary=195ms degraded simultaneously).
	// Canary must NOT be blamed for a global upstream brownout!
	ctrlBrownout, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController: %v", err)
	}
	for i := 0; i < 25; i++ {
		clk.Advance(time.Second)
		ctrlBrownout.RecordOutcome(CohortBaseline, false, 180*time.Millisecond)
		ctrlBrownout.RecordOutcome(CohortCanary, false, 195*time.Millisecond)
	}
	decBrownout, err := ctrlBrownout.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate brownout: %v", err)
	}
	if decBrownout.RolledBack || decBrownout.State == CanarySplitStateRolledBackLatency {
		t.Fatalf("canary must NOT roll back during symmetric upstream brownout: %+v", decBrownout)
	}

	// Scenario 2: True Canary Tail-Latency Regression (Baseline P99=12ms healthy, Canary P99=55ms -> 4.58x > 2.0x).
	ctrlRegress, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController: %v", err)
	}
	for i := 0; i < 100; i++ {
		clk.Advance(500 * time.Millisecond)
		ctrlRegress.RecordOutcome(CohortBaseline, false, 12*time.Millisecond)
		canLat := 14 * time.Millisecond
		if i >= 95 {
			canLat = 55 * time.Millisecond // P99 tail spike on canary only!
		}
		ctrlRegress.RecordOutcome(CohortCanary, false, canLat)
	}
	decRegress, err := ctrlRegress.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate regression: %v", err)
	}
	if !decRegress.RolledBack || decRegress.State != CanarySplitStateRolledBackLatency || ctrlRegress.CanaryWeightBps() != 0 {
		t.Fatalf("expected ROLLED_BACK_LATENCY_REGRESSION at 0 bps, got %+v", decRegress)
	}
	if decRegress.CanaryP99 != 55*time.Millisecond || decRegress.BaselineP99 != 12*time.Millisecond {
		t.Fatalf("unexpected P99 percentiles: canary=%s baseline=%s", decRegress.CanaryP99, decRegress.BaselineP99)
	}
}

func TestTrafficSplitCanaryFencingLeaseFailClosed(t *testing.T) {
	clk := newManualClock()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	coord, err := NewFencingLeaseCoordinator(priv, 5*time.Minute)
	if err != nil {
		t.Fatalf("NewFencingLeaseCoordinator: %v", err)
	}
	coord.Now = clk.Now
	guard := NewFencedResourceGuard(pub)
	guard.Now = clk.Now

	lease1, err := coord.AcquireLease("svc:checkout-canary", "controller-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("AcquireLease 1: %v", err)
	}
	if _, err := coord.ForcePreemptExpiredOrRevoke("svc:checkout-canary", true); err != nil {
		t.Fatalf("ForcePreempt: %v", err)
	}
	lease2, err := coord.AcquireLease("svc:checkout-canary", "controller-2", 5*time.Minute)
	if err != nil {
		t.Fatalf("AcquireLease 2: %v", err)
	}

	pol := DefaultMultiWindowBurnRatePolicy()
	pol.MinSamplesPerStep = 5
	c1, _ := NewTrafficSplitCanaryController(pol, clk.Now)
	c2, _ := NewTrafficSplitCanaryController(pol, clk.Now)
	c1.WithFencingLease(guard, *lease1)
	c2.WithFencingLease(guard, *lease2)

	for i := 0; i < 6; i++ {
		c2.RecordOutcome(CohortBaseline, false, 5*time.Millisecond)
		c2.RecordOutcome(CohortCanary, false, 5*time.Millisecond)
		c1.RecordOutcome(CohortBaseline, false, 5*time.Millisecond)
		c1.RecordOutcome(CohortCanary, false, 5*time.Millisecond)
	}

	// Successor controller-2 advances high-water fencing token to epoch 2.
	if dec2, err := c2.Evaluate(); err != nil || !dec2.Promoted || c2.CanaryWeightBps() != 500 {
		t.Fatalf("expected c2 promotion with token 2, got dec=%+v err=%v", dec2, err)
	}

	// Superseded zombie controller-1 (token 1 < 2) MUST fail closed with ErrStaleFencingToken!
	_, err = c1.Evaluate()
	if !errors.Is(err, ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken on superseded controller, got %v", err)
	}
	if c1.CanaryWeightBps() != 100 {
		t.Fatalf("superseded controller must not advance weight, got %d", c1.CanaryWeightBps())
	}
}

func TestCanaryTrafficRouterStickinessOverridesHTTPAndZeroAllocs(t *testing.T) {
	clk := newManualClock()
	pol := DefaultMultiWindowBurnRatePolicy()
	pol.MinSamplesPerStep = 5
	pol.MinBurnRateSamples = 5
	ctrl, err := NewTrafficSplitCanaryController(pol, clk.Now)
	if err != nil {
		t.Fatalf("NewTrafficSplitCanaryController: %v", err)
	}
	router := NewCanaryTrafficRouter(ctrl, CanaryRouterConfig{
		AllowHeaderOverride: true,
	})

	// 1. Zero-allocation check on RouteKey and RecordOutcome.
	allocsRoute := testing.AllocsPerRun(100, func() {
		_ = router.RouteKey("tenant-enterprise-42")
	})
	if allocsRoute != 0 {
		t.Fatalf("expected 0 allocs/op on RouteKey, got %v", allocsRoute)
	}
	allocsRec := testing.AllocsPerRun(100, func() {
		ctrl.RecordOutcome(CohortBaseline, false, 5*time.Millisecond)
	})
	if allocsRec != 0 {
		t.Fatalf("expected 0 allocs/op on RecordOutcome, got %v", allocsRec)
	}

	// 2. Monotonic cohort stickiness across progressive steps [100 -> 500 -> 2500 -> 5000 -> 10000].
	const numTenants = 5000
	keys := make([]string, numTenants)
	inCanaryPrev := make([]bool, numTenants)
	for i := 0; i < numTenants; i++ {
		keys[i] = fmt.Sprintf("tenant-%05d", i)
		if router.RouteKey(keys[i]) == CohortCanary {
			inCanaryPrev[i] = true
		}
	}

	for step := 0; step < 4; step++ {
		for j := 0; j < 5; j++ {
			ctrl.RecordOutcome(CohortCanary, false, 5*time.Millisecond)
		}
		if _, err := ctrl.Evaluate(); err != nil {
			t.Fatalf("Evaluate step %d: %v", step, err)
		}
		canaryCount := 0
		for i := 0; i < numTenants; i++ {
			nowCanary := router.RouteKey(keys[i]) == CohortCanary
			if inCanaryPrev[i] && !nowCanary {
				t.Fatalf("tenant %s flapped from canary back to baseline on step promotion!", keys[i])
			}
			if nowCanary {
				inCanaryPrev[i] = true
				canaryCount++
			}
		}
		w := ctrl.CanaryWeightBps()
		expected := (numTenants * w) / 10000
		if diff := canaryCount - expected; diff < -150 || diff > 150 {
			t.Fatalf("weight %d bps: expected ~%d canary tenants, got %d", w, expected, canaryCount)
		}
	}

	// 3. HTTP Handler integration + Header cohort override + Automatic Fast-Burn Rollback!
	ctrlHTTP, _ := NewTrafficSplitCanaryController(pol, clk.Now)
	routerStrict := NewCanaryTrafficRouter(ctrlHTTP, CanaryRouterConfig{AllowHeaderOverride: false})
	routerOverride := NewCanaryTrafficRouter(ctrlHTTP, CanaryRouterConfig{AllowHeaderOverride: true})

	// Verify X-Canary-Cohort is ignored when AllowHeaderOverride is false.
	// Pick a key that hashes >= 100 bps so it routes to baseline naturally.
	baselineKey := ""
	for i := 0; i < 1000; i++ {
		cand := fmt.Sprintf("user-%d", i)
		if BasisPointBucket(cand) >= 5000 {
			baselineKey = cand
			break
		}
	}
	reqDisallowed := httptest.NewRequest(http.MethodGet, "/api/items", nil)
	reqDisallowed.Header.Set("X-Tenant-ID", baselineKey)
	reqDisallowed.Header.Set("X-Canary-Cohort", "canary")
	if got := routerStrict.RouteRequest(reqDisallowed); got != CohortBaseline {
		t.Fatalf("expected AllowHeaderOverride=false to ignore X-Canary-Cohort, got %s", got)
	}
	if got := routerOverride.RouteRequest(reqDisallowed); got != CohortCanary {
		t.Fatalf("expected AllowHeaderOverride=true to honor X-Canary-Cohort=canary, got %s", got)
	}

	baselineMux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clk.Advance(6 * time.Millisecond)
		w.Header().Set("X-Served-By", "baseline")
		w.WriteHeader(http.StatusOK)
	})
	canaryMux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clk.Advance(8 * time.Millisecond)
		w.Header().Set("X-Served-By", "canary")
		w.WriteHeader(http.StatusInternalServerError) // 500 error!
	})
	mux := routerOverride.Handler(baselineMux, canaryMux)

	for i := 0; i < 6; i++ {
		rBase := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		rBase.Header.Set("X-Canary-Cohort", "baseline")
		wBase := httptest.NewRecorder()
		mux.ServeHTTP(wBase, rBase)
		if wBase.Code != http.StatusOK {
			t.Fatalf("expected 200 from baseline, got %d", wBase.Code)
		}

		rCan := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		rCan.Header.Set("X-Canary-Cohort", "canary")
		wCan := httptest.NewRecorder()
		mux.ServeHTTP(wCan, rCan)
		if wCan.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 from canary, got %d", wCan.Code)
		}
	}

	decHTTP, err := ctrlHTTP.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate HTTP outcomes: %v", err)
	}
	if !decHTTP.RolledBack || decHTTP.State != CanarySplitStateRolledBackFastBurn || ctrlHTTP.CanaryWeightBps() != 0 {
		t.Fatalf("expected HTTP 500s on canary to trigger ROLLED_BACK_FAST_BURN, got %+v", decHTTP)
	}
}

func BenchmarkCanaryTrafficRouterRouteKey(b *testing.B) {
	ctrl, err := NewTrafficSplitCanaryController(DefaultMultiWindowBurnRatePolicy())
	if err != nil {
		b.Fatal(err)
	}
	router := NewCanaryTrafficRouter(ctrl)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = router.RouteKey("tenant:org-production-987654")
	}
}

func BenchmarkTrafficSplitCanaryRecordOutcome(b *testing.B) {
	clk := newManualClock()
	ctrl, err := NewTrafficSplitCanaryController(DefaultMultiWindowBurnRatePolicy(), clk.Now)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctrl.RecordOutcome(CohortBaseline, false, 8*time.Millisecond)
	}
}
