package unified

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type unifiedFakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newUnifiedFakeClock() *unifiedFakeClock {
	return &unifiedFakeClock{now: time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)}
}

func (c *unifiedFakeClock) Now() time.Time {
	c.mu.Lock()
	t := c.now
	c.mu.Unlock()
	return t
}

func (c *unifiedFakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	return t
}

func waitUntilQueued(t *testing.T, ctrl *CoDelLifoAdmissionController, want int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Snapshot().Queued == want {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("timed out waiting for Queued=%d (got %d)", want, ctrl.Snapshot().Queued)
}

func TestCoDelLifoNormalFIFOVsCongestedLIFOAndInverseSqrtShedding(t *testing.T) {
	if Version != "0.12.0" {
		t.Fatalf("expected unified.Version == 0.12.0, got %q", Version)
	}

	baseGoroutines := runtime.NumGoroutine()
	clk := newUnifiedFakeClock()
	ctrl := NewCoDelLifoAdmissionController(CoDelLifoConfig{
		MaxConcurrency:    1,
		MaxQueueDepth:     16,
		TargetDelay:       5 * time.Millisecond,
		Interval:          100 * time.Millisecond,
		RetryAfterSeconds: 2,
		Now:               clk.Now,
	})
	if after := runtime.NumGoroutine(); after > baseGoroutines+1 {
		t.Fatalf("expected zero background goroutines on construction (before=%d, after=%d)", baseGoroutines, after)
	}

	// =========================================================================
	// Phase 1: Normal Regime (sojourn < TargetDelay = 5ms) -> strict FIFO order!
	// =========================================================================
	relHolder, err := ctrl.Acquire(context.Background())
	if err != nil {
		t.Fatalf("initial Acquire: %v", err)
	}

	var fifoOrderMu sync.Mutex
	var fifoOrder []int
	var fifoWG sync.WaitGroup
	for idx := 0; idx < 4; idx++ {
		id := idx
		fifoWG.Add(1)
		beforeQ := int64(idx)
		go func() {
			defer fifoWG.Done()
			rel, aErr := ctrl.Acquire(context.Background())
			if aErr != nil {
				t.Errorf("unexpected FIFO error for waiter %d: %v", id, aErr)
				return
			}
			fifoOrderMu.Lock()
			fifoOrder = append(fifoOrder, id)
			fifoOrderMu.Unlock()
			rel()
		}()
		waitUntilQueued(t, ctrl, beforeQ+1)
		clk.Advance(time.Millisecond) // Total sojourn <= 4ms < 5ms TargetDelay
	}

	relHolder()
	fifoWG.Wait()

	if len(fifoOrder) != 4 || fifoOrder[0] != 0 || fifoOrder[1] != 1 || fifoOrder[2] != 2 || fifoOrder[3] != 3 {
		t.Fatalf("expected strict FIFO order [0 1 2 3] in normal regime, got %v", fifoOrder)
	}
	snap1 := ctrl.Snapshot()
	if snap1.Congested || snap1.Regime != CoDelRegimeFIFO || snap1.CoDelShedTotal != 0 || snap1.LIFOAdmittedTotal != 0 {
		t.Fatalf("expected pure FIFO snapshot in normal regime, got %+v", snap1)
	}

	// =========================================================================
	// Phase 2: Persistent Standing Queue (>= TargetDelay for >= Interval) ->
	// enters CoDel + Adaptive LIFO, sheds stale head waiters via Interval/sqrt(count),
	// and serves freshest tail waiter first!
	// =========================================================================
	relHold2, err := ctrl.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Phase 2 holder Acquire: %v", err)
	}

	// Enqueue w0 at t0: when released at t0+10ms (>= 5ms TargetDelay), sets firstAboveTime = t0 + 110ms.
	doneW0 := make(chan func(), 1)
	go func() {
		r, e := ctrl.Acquire(context.Background())
		if e != nil {
			t.Errorf("w0 unexpected err: %v", e)
			return
		}
		doneW0 <- r
	}()
	waitUntilQueued(t, ctrl, 1)

	// Enqueue stale waiters s1, s2, s3, s4 at t0+2ms so standing queue remains continuously >= 5ms!
	clk.Advance(2 * time.Millisecond)
	type waiterRes struct {
		id  int
		rel func()
		err error
	}
	resCh := make(chan waiterRes, 8)
	for i := 1; i <= 4; i++ {
		id := i
		prevQ := ctrl.Snapshot().Queued
		go func() {
			r, e := ctrl.Acquire(context.Background())
			resCh <- waiterRes{id: id, rel: r, err: e}
		}()
		waitUntilQueued(t, ctrl, prevQ+1)
	}

	// Advance to t0+10ms: w0 sojourn = 10ms >= 5ms -> sets firstAboveTime = t0+110ms, admits w0 in FIFO.
	clk.Advance(8 * time.Millisecond)
	relHold2()
	relW0 := <-doneW0

	// Advance 104ms -> now = t0+114ms >= firstAboveTime (t0+110ms)!
	// Enqueue fresh waiter f5 at t0+114ms: sweepArrivalQueueLocked enters CoDel dropping mode,
	// immediately sheds stale head s1 (-1) and enqueues f5 (+1) so Queued remains 4 (s2, s3, s4, f5)!
	clk.Advance(104 * time.Millisecond)
	go func() {
		r, e := ctrl.Acquire(context.Background())
		resCh <- waiterRes{id: 5, rel: r, err: e}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sn := ctrl.Snapshot()
		if sn.CoDelShedTotal >= 1 && sn.Queued == 4 {
			break
		}
		runtime.Gosched()
	}
	clk.Advance(time.Millisecond) // now = t0+115ms

	// Release w0 -> enters dropping/LIFO!
	// Wait: sweepArrivalQueueLocked at t0+114ms ALSO ran when f5 arrived (>= firstAboveTime t0+110ms),
	// shedding stale head s1 immediately with ErrCoDelQueueShed, and relW0() then hands the slot via LIFO to f5!
	relW0()

	var shedIDs []int
	var admittedID int
	var admittedRel func()
	for len(shedIDs) < 1 || admittedID == 0 {
		res := <-resCh
		if errors.Is(res.err, ErrCoDelQueueShed) {
			shedIDs = append(shedIDs, res.id)
		} else if res.err == nil {
			admittedID = res.id
			admittedRel = res.rel
		} else {
			t.Fatalf("unexpected error for waiter %d: %v", res.id, res.err)
		}
	}

	if shedIDs[0] != 1 {
		t.Fatalf("expected oldest stale head waiter 1 to be shed first by CoDel, got %v", shedIDs)
	}
	if admittedID != 5 {
		t.Fatalf("expected Adaptive LIFO to serve freshest tail waiter 5 first, got waiter %d", admittedID)
	}
	snap2 := ctrl.Snapshot()
	if !snap2.Congested || snap2.Regime != CoDelRegimeLIFO || snap2.LIFOAdmittedTotal == 0 || snap2.CoDelShedTotal == 0 {
		t.Fatalf("expected congested LIFO snapshot, got %+v", snap2)
	}

	// Advance past CoDel inverse-sqrt intervals (100ms + 71ms = 171ms) so remaining stale waiters s2, s3
	// are shed on schedule and s4 gets served, draining the queue back to normal FIFO!
	clk.Advance(180 * time.Millisecond)
	admittedRel()

	remaining := 3 // waiters 2, 3, 4
	for i := 0; i < remaining; i++ {
		res := <-resCh
		if res.err != nil {
			if !errors.Is(res.err, ErrCoDelQueueShed) {
				t.Fatalf("expected ErrCoDelQueueShed, got %v", res.err)
			}
			shedIDs = append(shedIDs, res.id)
		} else if res.rel != nil {
			res.rel()
		}
	}
	if len(shedIDs) < 3 {
		t.Fatalf("expected inverse-sqrt CoDel schedule to shed >= 3 stale head waiters, shed=%v", shedIDs)
	}

	// Once queue drains completely, controller returns cleanly to FIFO with InFlight=0, Queued=0!
	snap3 := ctrl.Snapshot()
	if snap3.InFlight != 0 || snap3.Queued != 0 || snap3.Congested || snap3.Regime != CoDelRegimeFIFO {
		t.Fatalf("expected clean recovery to idle FIFO after drain, got %+v", snap3)
	}
}

func TestCoDelLifoHTTPMiddleware503RetryAfterAndCancellationSafety(t *testing.T) {
	clk := newUnifiedFakeClock()
	ctrl := NewCoDelLifoAdmissionController(CoDelLifoConfig{
		MaxConcurrency:    1,
		MaxQueueDepth:     2,
		TargetDelay:       5 * time.Millisecond,
		Interval:          50 * time.Millisecond,
		RetryAfterSeconds: 3,
		Now:               clk.Now,
	})

	holdGate := make(chan struct{})
	inHandler := make(chan struct{}, 1)
	mux := ctrl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case inHandler <- struct{}{}:
		default:
		}
		<-holdGate
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Occupy the 1 concurrency slot.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/work", nil))
	}()
	<-inHandler

	// 2. Enqueue 2 queued HTTP requests (filling MaxQueueDepth=2).
	wQueued1 := httptest.NewRecorder()
	doneQ1 := make(chan struct{})
	go func() {
		defer close(doneQ1)
		mux.ServeHTTP(wQueued1, httptest.NewRequest(http.MethodGet, "/q1", nil))
	}()
	waitUntilQueued(t, ctrl, 1)

	clk.Advance(10 * time.Millisecond) // triggers firstAboveTime = t0 + 60ms on next check
	wQueued2 := httptest.NewRecorder()
	doneQ2 := make(chan struct{})
	go func() {
		defer close(doneQ2)
		mux.ServeHTTP(wQueued2, httptest.NewRequest(http.MethodGet, "/q2", nil))
	}()
	waitUntilQueued(t, ctrl, 2)

	// 3. Before CoDel drop interval elapses, 3rd queued arrival hits MaxQueueDepth -> 503 + Retry-After: 3!
	wFull := httptest.NewRecorder()
	mux.ServeHTTP(wFull, httptest.NewRequest(http.MethodGet, "/overflow", nil))
	if wFull.Code != http.StatusServiceUnavailable || wFull.Header().Get("Retry-After") != "3" {
		t.Fatalf("expected 503 + Retry-After=3 on queue full, got code=%d hdr=%v", wFull.Code, wFull.Header())
	}

	// 4. Advance past Interval (60ms) -> CoDel sheds head waiter q1 with 503 Service Unavailable!
	clk.Advance(65 * time.Millisecond)
	close(holdGate)
	<-doneQ1
	<-doneQ2
	wg.Wait()

	if wQueued1.Code != http.StatusServiceUnavailable || wQueued1.Header().Get("Retry-After") != "3" || wQueued1.Header().Get(HeaderCoDelShed) != "codel_shed" {
		t.Fatalf("expected stale head q1 to fail fast with 503 + Retry-After=3 + codel_shed, got code=%d hdr=%v", wQueued1.Code, wQueued1.Header())
	}
	if wQueued2.Code != http.StatusOK {
		t.Fatalf("expected fresher tail q2 to succeed via LIFO with 200 OK, got %d", wQueued2.Code)
	}

	// 5. Concurrent context-cancellation race stress: zero leaked slots!
	ctrlRace := NewCoDelLifoAdmissionController(CoDelLifoConfig{
		MaxConcurrency: 4,
		MaxQueueDepth:  32,
	})
	var raceWG sync.WaitGroup
	for g := 0; g < 64; g++ {
		raceWG.Add(1)
		go func(i int) {
			defer raceWG.Done()
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(1+(i%5))*time.Millisecond)
			defer cancel()
			rel, err := ctrlRace.Acquire(ctx)
			if err == nil {
				runtime.Gosched()
				rel()
			}
		}(g)
	}
	raceWG.Wait()
	if snap := ctrlRace.Snapshot(); snap.InFlight != 0 || snap.Queued != 0 {
		t.Fatalf("expected zero leaked InFlight/Queued slots after cancellation race, got %+v", snap)
	}
}

func TestCostWeightedTokenLimiterIsolationAndHTTPMiddleware(t *testing.T) {
	clk := newUnifiedFakeClock()
	limiter := NewCostWeightedTokenLimiter(CostWeightedLimiterConfig{
		TokensPerSecond:        50,
		BurstTokens:            60,
		MaxInFlightCost:        100,
		InteractiveReserveCost: 50, // Heavy requests (>1) capped at 100-50 = 50 global cost units!
		InteractiveMaxCost:     1,
		MaxTrackedTenants:      16,
		HonorCostHeader:        true,
		Now:                    clk.Now,
	})

	ctx := context.Background()
	if err := limiter.AcquireCost(ctx, "tenant-a", 0); !errors.Is(err, ErrInvalidCost) {
		t.Fatalf("expected ErrInvalidCost for cost=0, got %v", err)
	}

	// 1. Tenant "analytics-heavy" submits a cost=50 export request -> admitted!
	if err := limiter.AcquireCost(ctx, "analytics-heavy", 50); err != nil {
		t.Fatalf("expected first cost=50 request to succeed, got %v", err)
	}
	// A second cost=50 request from EVEN A DIFFERENT TENANT ("analytics-heavy-2") cannot consume
	// the 50 units reserved for interactive cost=1 traffic!
	if err := limiter.AcquireCost(ctx, "analytics-heavy-2", 50); !errors.Is(err, ErrCostLimitExceeded) {
		t.Fatalf("expected second concurrent cost=50 to be blocked by InteractiveReserveCost/MaxInFlightCost, got %v", err)
	}

	// Meanwhile, 50 concurrent interactive cost=1 requests succeed immediately with ZERO starvation!
	for i := 0; i < 50; i++ {
		tenant := fmt.Sprintf("interactive-user-%d", i%8)
		if err := limiter.AcquireCost(ctx, tenant, 1); err != nil {
			t.Fatalf("interactive request %d starved by heavy export: %v", i, err)
		}
	}
	if snap := limiter.Snapshot(); snap.InFlightCost != 100 {
		t.Fatalf("expected InFlightCost=100 (50 heavy + 50x1 interactive), got %d", snap.InFlightCost)
	}

	// Release all 50 interactive requests + the 50-unit heavy export.
	for i := 0; i < 50; i++ {
		limiter.ReleaseCost(1)
	}
	limiter.ReleaseCost(50)
	if snap := limiter.Snapshot(); snap.InFlightCost != 0 {
		t.Fatalf("expected InFlightCost=0 after ReleaseCost, got %d", snap.InFlightCost)
	}

	// "analytics-heavy" only has 60-50 = 10 tokens left in its per-tenant bucket, so another cost=50
	// immediately fails with ErrCostRateLimited until 800ms elapses (40 tokens @ 50 tokens/sec)!
	if err := limiter.AcquireCost(ctx, "analytics-heavy", 50); !errors.Is(err, ErrCostRateLimited) {
		t.Fatalf("expected ErrCostRateLimited with 10 tokens remaining, got %v", err)
	}
	clk.Advance(800 * time.Millisecond) // +40 tokens -> 50 tokens available!
	if err := limiter.AcquireCost(ctx, "analytics-heavy", 50); err != nil {
		t.Fatalf("expected cost=50 to succeed after 800ms virtual refill, got %v", err)
	}
	limiter.ReleaseCost(50)

	// 2. Verify HTTP Middleware honoring X-RawGo-Cost and costClassifier!
	var served atomic.Int32
	handler := limiter.Middleware(func(r *http.Request) int {
		if r.URL.Path == "/api/export" {
			return 50
		}
		return 1
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		w.WriteHeader(http.StatusOK)
	}))

	// Malformed X-RawGo-Cost header returns 400 Bad Request.
	rBad := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	rBad.Header.Set(HeaderRequestCost, "-5")
	wBad := httptest.NewRecorder()
	handler.ServeHTTP(wBad, rBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative X-RawGo-Cost, got %d", wBad.Code)
	}

	// Valid X-RawGo-Cost: 40 for fresh tenant "tenant-hdr" consumes 40/60 burst tokens; second X-RawGo-Cost: 40 gets 429 + Retry-After!
	r1 := httptest.NewRequest(http.MethodGet, "/api/query", nil)
	r1.Header.Set(DefaultTenantHeader, "tenant-hdr")
	r1.Header.Set(HeaderRequestCost, "40")
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected first cost=40 request 200 OK, got %d", w1.Code)
	}

	r2 := httptest.NewRequest(http.MethodGet, "/api/query", nil)
	r2.Header.Set(DefaultTenantHeader, "tenant-hdr")
	r2.Header.Set(HeaderRequestCost, "40")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusTooManyRequests || w2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected second cost=40 request 429 + Retry-After, got code=%d hdr=%v", w2.Code, w2.Header())
	}

	// Verify MaxTrackedTenants=16 LRU eviction bounds RAM across 100 ephemeral tenants.
	for i := 0; i < 100; i++ {
		tid := fmt.Sprintf("ephemeral-%d", i)
		if err := limiter.AcquireCost(ctx, tid, 1); err != nil {
			t.Fatalf("AcquireCost %s: %v", tid, err)
		}
		limiter.ReleaseCost(1)
	}
	if snap := limiter.Snapshot(); snap.TrackedTenants > 16 || snap.EvictedIdleTenantsTotal == 0 {
		t.Fatalf("expected TrackedTenants <= 16 with LRU eviction, got %+v", snap)
	}
}

func BenchmarkCoDelLifoAcquireReleaseUncontended(b *testing.B) {
	ctrl := NewCoDelLifoAdmissionController(DefaultCoDelLifoConfig())
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rel, err := ctrl.Acquire(ctx)
		if err != nil {
			b.Fatal(err)
		}
		rel()
	}
}

func BenchmarkCostWeightedTokenLimiterAcquireRelease(b *testing.B) {
	limiter := NewCostWeightedTokenLimiter(CostWeightedLimiterConfig{
		TokensPerSecond: 1e9,
		BurstTokens:     1e9,
		MaxInFlightCost: 1e9,
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := limiter.AcquireCost(ctx, "bench-tenant", 5); err != nil {
			b.Fatal(err)
		}
		limiter.ReleaseCost(5)
	}
}
