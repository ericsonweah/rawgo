package unified

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTenantFairQueueNoisyNeighborVsQuietTenantIsolation(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	sched := NewTenantFairQueueScheduler(TenantFairQueueConfig{
		MaxGlobalInFlight:    2,
		MaxTotalQueued:       64,
		MaxQueuedPerTenant:   8,
		MaxInFlightPerTenant: 2,
		MaxTrackedTenants:    128,
		DefaultTenantWeight:  1,
		QueueTimeout:         2 * time.Second,
		EstimatedServiceCost: 1.0,
	})
	if after := runtime.NumGoroutine(); after > baseGoroutines+1 {
		t.Fatalf("NewTenantFairQueueScheduler spawned background goroutines: before=%d after=%d", baseGoroutines, after)
	}

	ctx := context.Background()
	// Occupy both global slots initially with noisy tenant.
	relHold1, err := sched.Acquire(ctx, "noisy")
	if err != nil {
		t.Fatalf("initial Acquire 1: %v", err)
	}
	relHold2, err := sched.Acquire(ctx, "noisy")
	if err != nil {
		t.Fatalf("initial Acquire 2: %v", err)
	}

	// Flood 500 concurrent requests from "noisy" tenant.
	// Exactly MaxQueuedPerTenant (8) will queue; the remaining 492 must shed immediately with tenant_cap!
	const noisyFlood = 500
	var (
		noisyShedTenantCap atomic.Int64
		noisyAdmitted      atomic.Int64
		noisyWG            sync.WaitGroup
		noisyReleasesMu    sync.Mutex
		noisyReleases      []func()
	)
	for i := 0; i < noisyFlood; i++ {
		noisyWG.Add(1)
		go func() {
			defer noisyWG.Done()
			rel, reason, aErr := sched.AcquireWithReason(ctx, "noisy")
			if aErr != nil {
				if errors.Is(aErr, ErrTenantFairQueueOverloaded) && errors.Is(aErr, ErrOverloaded) && reason == FairQueueRejectTenantCap {
					noisyShedTenantCap.Add(1)
				}
				return
			}
			noisyAdmitted.Add(1)
			noisyReleasesMu.Lock()
			noisyReleases = append(noisyReleases, rel)
			noisyReleasesMu.Unlock()
		}()
	}

	// Wait until noisy queue hits its per-tenant cap of 8 and sheds the excess 492 requests.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := sched.Snapshot()
		if snap.TotalQueued == 8 && snap.RejectedNoisyTenantTotal == noisyFlood-8 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	snapMid := sched.Snapshot()
	if snapMid.TotalQueued != 8 {
		t.Fatalf("expected TotalQueued == 8 from noisy backlog, got %d", snapMid.TotalQueued)
	}
	if snapMid.RejectedNoisyTenantTotal != noisyFlood-8 {
		t.Fatalf("expected RejectedNoisyTenantTotal == %d, got %d", noisyFlood-8, snapMid.RejectedNoisyTenantTotal)
	}

	// Now enqueue a single "quiet" tenant request while all 8 "noisy" requests are sitting in the queue!
	// Because noisy already advanced its per-tenant finish tag, quiet's virtual finish tag F_quiet = V(t) + 1
	// is strictly smaller than noisy's queued tags, so quiet MUST wake on the VERY NEXT release!
	quietAdmittedCh := make(chan time.Duration, 1)
	quietQueuedReady := make(chan struct{})
	go func() {
		start := time.Now()
		close(quietQueuedReady)
		relQ, qErr := sched.Acquire(ctx, "quiet")
		if qErr != nil {
			t.Errorf("quiet tenant Acquire failed unexpectedly: %v", qErr)
			return
		}
		quietAdmittedCh <- time.Since(start)
		relQ()
	}()
	<-quietQueuedReady
	for time.Now().Before(deadline) {
		if sched.Snapshot().TotalQueued == 9 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	// Release ONE global slot: quiet MUST win admission ahead of all 8 queued noisy waiters!
	relHold1()

	select {
	case waitDur := <-quietAdmittedCh:
		if waitDur > 100*time.Millisecond {
			t.Fatalf("expected tiny wait for quiet tenant, got %v", waitDur)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("quiet tenant was starved behind noisy tenant backlog")
	}

	// Drain remaining held & queued noisy requests cleanly.
	relHold2()
	for time.Now().Before(deadline) {
		noisyReleasesMu.Lock()
		nRel := len(noisyReleases)
		toCall := append(([]func())(nil), noisyReleases...)
		noisyReleases = nil
		noisyReleasesMu.Unlock()
		for _, fn := range toCall {
			fn()
		}
		if noisyAdmitted.Load() == 8 && sched.Snapshot().GlobalInFlight == 0 && sched.Snapshot().TotalQueued == 0 {
			_ = nRel
			break
		}
		time.Sleep(time.Millisecond)
	}
	noisyWG.Wait()

	finalSnap := sched.Snapshot()
	if finalSnap.GlobalInFlight != 0 || finalSnap.TotalQueued != 0 || finalSnap.ActiveTenants != 0 {
		t.Fatalf("expected clean drained snapshot, got %+v", finalSnap)
	}
	if noisyShedTenantCap.Load() != noisyFlood-8 {
		t.Fatalf("expected %d noisy tenant_cap sheds, got %d", noisyFlood-8, noisyShedTenantCap.Load())
	}
}

func TestTenantFairQueueWeightedVirtualFinishTimeRatio(t *testing.T) {
	sched := NewTenantFairQueueScheduler(TenantFairQueueConfig{
		MaxGlobalInFlight:    1,
		MaxTotalQueued:       64,
		MaxQueuedPerTenant:   32,
		MaxInFlightPerTenant: 1,
		DefaultTenantWeight:  1,
		QueueTimeout:         2 * time.Second,
		EstimatedServiceCost: 1.0,
		TenantWeights: map[string]int{
			"gold":   4,
			"bronze": 1,
		},
	})

	ctx := context.Background()
	holdRel, err := sched.Acquire(ctx, "seed")
	if err != nil {
		t.Fatalf("seed Acquire: %v", err)
	}

	type admittedEvent struct {
		tenant string
		rel    func()
	}
	admittedCh := make(chan admittedEvent, 16)

	enqueue := func(tenant string, n int) {
		for i := 0; i < n; i++ {
			prevQueued := sched.Snapshot().TotalQueued
			go func() {
				rel, aErr := sched.Acquire(ctx, tenant)
				if aErr != nil {
					t.Errorf("%s Acquire error: %v", tenant, aErr)
					return
				}
				admittedCh <- admittedEvent{tenant: tenant, rel: rel}
			}()
			for sched.Snapshot().TotalQueued != prevQueued+1 {
				time.Sleep(200 * time.Microsecond)
			}
		}
	}

	// Queue 8 bronze (weight 1 -> tags +1.0, +2.0, ..., +8.0) and 8 gold (weight 4 -> tags +0.25, +0.50, ..., +2.00).
	enqueue("bronze", 8)
	enqueue("gold", 8)

	var order []string
	// Release initial holder and step through the first 10 admissions one-by-one.
	nextRel := holdRel
	for step := 0; step < 16; step++ {
		nextRel()
		ev := <-admittedCh
		order = append(order, ev.tenant)
		nextRel = ev.rel
	}
	nextRel()

	// Among the first 10 admissions, gold (tags 0.25..2.00 = 8 requests) vs bronze (tags 1.00, 2.00 = 2 requests)
	// must achieve exact 8:2 = 4:1 weighted share!
	goldFirst10 := 0
	bronzeFirst10 := 0
	for _, id := range order[:10] {
		if id == "gold" {
			goldFirst10++
		} else if id == "bronze" {
			bronzeFirst10++
		}
	}
	if goldFirst10 != 8 || bronzeFirst10 != 2 {
		t.Fatalf("expected 8 gold and 2 bronze in first 10 weighted admissions (4:1 ratio), got gold=%d bronze=%d order=%v",
			goldFirst10, bronzeFirst10, order)
	}
}

func TestTenantFairQueueMaxInFlightPerTenantAndIdleEviction(t *testing.T) {
	sched := NewTenantFairQueueScheduler(TenantFairQueueConfig{
		MaxGlobalInFlight:    4,
		MaxTotalQueued:       32,
		MaxQueuedPerTenant:   8,
		MaxInFlightPerTenant: 1,
		MaxTrackedTenants:    32,
		QueueTimeout:         time.Second,
	})
	ctx := context.Background()

	// Tenant A takes 1 slot (reaching MaxInFlightPerTenant=1), even though 3 global slots remain free!
	relA1, err := sched.Acquire(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("tenant-a first Acquire: %v", err)
	}

	// Second request from tenant-a must queue (since tenant-a is at MaxInFlightPerTenant=1).
	a2Done := make(chan func(), 1)
	go func() {
		r2, err2 := sched.Acquire(ctx, "tenant-a")
		if err2 != nil {
			t.Errorf("tenant-a second Acquire: %v", err2)
			return
		}
		a2Done <- r2
	}()
	for sched.Snapshot().TotalQueued != 1 {
		time.Sleep(500 * time.Microsecond)
	}

	// Meanwhile, tenant-b arrives and MUST be admitted immediately despite tenant-a having a queued waiter!
	relB1, err := sched.Acquire(ctx, "tenant-b")
	if err != nil {
		t.Fatalf("tenant-b Acquire while tenant-a capped: %v", err)
	}
	relB1()

	// Releasing relA1 must immediately wake tenant-a's queued second request!
	relA1()
	select {
	case relA2 := <-a2Done:
		// Verify double-release idempotence on Acquire's release func.
		relA2()
		relA2()
	case <-time.After(500 * time.Millisecond):
		t.Fatal("tenant-a second request was not woken after relA1 released")
	}

	// Flood 1,000 random one-off tenant IDs to verify MaxTrackedTenants (32) LRU idle eviction.
	for i := 0; i < 1000; i++ {
		rel, aErr := sched.Acquire(ctx, fmt.Sprintf("ephemeral-tenant-%04d", i))
		if aErr != nil {
			t.Fatalf("ephemeral Acquire %d: %v", i, aErr)
		}
		rel()
	}

	snap := sched.Snapshot()
	if snap.TrackedTenants > 32 {
		t.Fatalf("TrackedTenants (%d) exceeded MaxTrackedTenants (32)", snap.TrackedTenants)
	}
	if snap.ActiveTenants != 0 {
		t.Fatalf("expected ActiveTenants == 0, got %d", snap.ActiveTenants)
	}
	if snap.EvictedIdleTenantsTotal < 968 {
		t.Fatalf("expected >= 968 evicted idle tenants, got %d", snap.EvictedIdleTenantsTotal)
	}
}

func TestTenantFairQueueWrapHTTPRejectionReasonsAndServerWiring(t *testing.T) {
	// 1. Verify global_queue_full and queue_timeout headers via WrapHTTP.
	sched := NewTenantFairQueueScheduler(TenantFairQueueConfig{
		MaxGlobalInFlight:    1,
		MaxTotalQueued:       1,
		MaxQueuedPerTenant:   4,
		MaxInFlightPerTenant: 1,
		QueueTimeout:         25 * time.Millisecond,
	})

	blockCh := make(chan struct{})
	enteredFirst := make(chan struct{})
	var firstOnce sync.Once
	h := sched.WrapHTTP(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstOnce.Do(func() { close(enteredFirst) })
		<-blockCh
		w.WriteHeader(http.StatusOK)
	}))

	var wg sync.WaitGroup
	// Request 1: occupies the 1 in-flight slot.
	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodGet, "/work", nil)
		req.Header.Set(DefaultTenantHeader, "t1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}()
	<-enteredFirst

	// Request 2: occupies the 1 global queue slot and times out after 25ms -> queue_timeout!
	timeoutResCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/work", nil)
		req.Header.Set(DefaultTenantHeader, "t2")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		timeoutResCh <- rec
	}()
	for sched.Snapshot().TotalQueued != 1 {
		time.Sleep(500 * time.Microsecond)
	}

	// Request 3: arrives while TotalQueued == MaxTotalQueued (1) -> immediate global_queue_full!
	reqFull := httptest.NewRequest(http.MethodGet, "/work", nil)
	reqFull.Header.Set(DefaultTenantHeader, "t3")
	recFull := httptest.NewRecorder()
	h.ServeHTTP(recFull, reqFull)
	if recFull.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on global_queue_full, got %d", recFull.Code)
	}
	if got := recFull.Header().Get(FairQueueRejectedHeader); got != FairQueueRejectGlobalQueueFull {
		t.Fatalf("expected %s=%q, got %q", FairQueueRejectedHeader, FairQueueRejectGlobalQueueFull, got)
	}
	if got := recFull.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("expected Retry-After=1, got %q", got)
	}

	// Wait for Request 2 to expire with queue_timeout.
	recTimeout := <-timeoutResCh
	if recTimeout.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on queue_timeout, got %d", recTimeout.Code)
	}
	if got := recTimeout.Header().Get(FairQueueRejectedHeader); got != FairQueueRejectQueueTimeout {
		t.Fatalf("expected %s=%q, got %q", FairQueueRejectedHeader, FairQueueRejectQueueTimeout, got)
	}
	if sched.Snapshot().RejectedQueueTimeoutTotal != 1 {
		t.Fatalf("expected RejectedQueueTimeoutTotal == 1, got %d", sched.Snapshot().RejectedQueueTimeoutTotal)
	}

	close(blockCh)
	wg.Wait()

	// 2. Verify *unified.Server helper methods EnableTenantFairQueue, TenantFairQueueSnapshot, and EnableDeadlineBudget.
	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		t.Fatalf("unified.New: %v", err)
	}
	if _, ok := srv.TenantFairQueueSnapshot(); ok {
		t.Fatal("expected TenantFairQueueSnapshot ok=false before EnableTenantFairQueue")
	}

	srv.EnableTenantFairQueue(DefaultTenantFairQueueConfig())
	srv.EnableDeadlineBudget(DeadlineBudgetPolicy{
		DefaultTimeout:         2 * time.Second,
		MaxTimeout:             5 * time.Second,
		MinRemainingBudget:     10 * time.Millisecond,
		NetworkOverheadReserve: 2 * time.Millisecond,
	})
	srv.HTTP().Get("/ping", func(w http.ResponseWriter, r *http.Request) {
		ms, hasDL := DeadlineRemainingMillis(r.Context())
		if !hasDL || ms <= 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("X-Observed-Budget-Ms", strconv.FormatInt(ms, 10))
		w.WriteHeader(http.StatusOK)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	client := &http.Client{Timeout: 2 * time.Second}
	// Valid request over live TCP/HTTP socket.
	reqOK, _ := http.NewRequest(http.MethodGet, "http://"+srv.Addr()+"/ping", nil)
	reqOK.Header.Set(DefaultTenantHeader, "acme-corp")
	reqOK.Header.Set(HeaderTimeoutMs, "300")
	respOK, err := client.Do(reqOK)
	if err != nil {
		t.Fatalf("HTTP GET /ping: %v", err)
	}
	_ = respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", respOK.StatusCode)
	}

	// Insufficient budget request shed at outer middleware before FairQueue or router!
	reqShed, _ := http.NewRequest(http.MethodGet, "http://"+srv.Addr()+"/ping", nil)
	reqShed.Header.Set(DefaultTenantHeader, "acme-corp")
	reqShed.Header.Set(HeaderTimeoutMs, "5") // 5ms - 2ms reserve = 3ms < 10ms MinRemainingBudget
	respShed, err := client.Do(reqShed)
	if err != nil {
		t.Fatalf("HTTP GET /ping shed: %v", err)
	}
	_ = respShed.Body.Close()
	if respShed.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 Gateway Timeout, got %d", respShed.StatusCode)
	}
	if got := respShed.Header.Get(HeaderDeadlineShed); got != DeadlineShedInsufficientBudget {
		t.Fatalf("expected %s=%q, got %q", HeaderDeadlineShed, DeadlineShedInsufficientBudget, got)
	}

	fqSnap, ok := srv.TenantFairQueueSnapshot()
	if !ok || fqSnap.AdmittedTotal != 1 {
		t.Fatalf("expected TenantFairQueueSnapshot ok=true with AdmittedTotal=1 (expired request shed pre-queue), got ok=%v snap=%+v", ok, fqSnap)
	}
	dbSnap, dbOK := srv.DeadlineBudgetSnapshot()
	if !dbOK || dbSnap.ExpiredOnArrivalTotal != 1 || dbSnap.AdmittedTotal != 1 {
		t.Fatalf("unexpected DeadlineBudgetSnapshot: ok=%v snap=%+v", dbOK, dbSnap)
	}
}

func TestDeadlineBudgetInboundParsingClampingAndPreExecutionGuard(t *testing.T) {
	fixedNow := time.Date(2026, 11, 15, 2, 30, 0, 0, time.UTC)

	// Verify all Grpc-Timeout units + overflow safety.
	grpcCases := []struct {
		in   string
		want time.Duration
	}{
		{"2H", 2 * time.Hour},
		{"3M", 3 * time.Minute},
		{"4S", 4 * time.Second},
		{"250m", 250 * time.Millisecond},
		{"8000u", 8 * time.Millisecond},
		{"5000000n", 5 * time.Millisecond},
	}
	for _, tc := range grpcCases {
		got, ok := ParseGrpcTimeout(tc.in)
		if !ok || got != tc.want {
			t.Fatalf("ParseGrpcTimeout(%q) = (%v, %v), want (%v, true)", tc.in, got, ok, tc.want)
		}
	}
	if huge, ok := ParseGrpcTimeout("99999999H"); !ok || huge <= 0 {
		t.Fatalf("expected positive clamped overflow duration for 99999999H, got (%v, %v)", huge, ok)
	}

	ctrl := NewDeadlineBudgetController(DeadlineBudgetPolicy{
		DefaultTimeout:         1500 * time.Millisecond,
		MaxTimeout:             4 * time.Second,
		MinRemainingBudget:     5 * time.Millisecond,
		NetworkOverheadReserve: 2 * time.Millisecond,
		Clock:                  func() time.Time { return fixedNow },
	})

	var downstreamInvocations atomic.Int64
	var lastRemaining time.Duration
	mw := ctrl.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downstreamInvocations.Add(1)
		dl, ok := r.Context().Deadline()
		if !ok {
			t.Error("expected r.Context() to carry a deadline")
			return
		}
		lastRemaining = time.Until(dl)
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Pre-execution budget guard: already-expired RFC 3339 X-Request-Deadline, negative ms, and < MinRemainingBudget.
	shedHeaders := []http.Header{
		{canonHeaderTimeoutMs: []string{"0"}},
		{canonHeaderTimeoutMs: []string{"-25"}},
		{canonHeaderTimeoutMs: []string{"6"}}, // 6ms - 2ms reserve = 4ms < 5ms
		{canonHeaderGrpcTimeout: []string{"4m"}},
		{canonHeaderRequestDeadline: []string{fixedNow.Add(-50 * time.Millisecond).Format(time.RFC3339Nano)}},
		{canonHeaderRequestDeadline: []string{strconv.FormatInt(fixedNow.Add(3*time.Millisecond).UnixMilli(), 10)}},
	}
	for i, hdr := range shedHeaders {
		req := httptest.NewRequest(http.MethodGet, "/sql-query", nil)
		req.Header = hdr
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("case %d: expected 504 Gateway Timeout, got %d", i, rec.Code)
		}
		if got := rec.Header().Get(HeaderDeadlineShed); got != DeadlineShedInsufficientBudget {
			t.Fatalf("case %d: expected %s=%q, got %q", i, HeaderDeadlineShed, DeadlineShedInsufficientBudget, got)
		}
	}
	if downstreamInvocations.Load() != 0 {
		t.Fatalf("downstream handler MUST NOT execute on insufficient budget, got %d calls", downstreamInvocations.Load())
	}
	if ctrl.Snapshot().ExpiredOnArrivalTotal != uint64(len(shedHeaders)) {
		t.Fatalf("expected ExpiredOnArrivalTotal == %d, got %d", len(shedHeaders), ctrl.Snapshot().ExpiredOnArrivalTotal)
	}

	// 2. Untrusted client requesting 10 hours -> clamped to MaxTimeout (4s).
	reqClamp := httptest.NewRequest(http.MethodGet, "/sql-query", nil)
	reqClamp.Header.Set(HeaderGrpcTimeout, "10H")
	recClamp := httptest.NewRecorder()
	mw.ServeHTTP(recClamp, reqClamp)
	if recClamp.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on clamped timeout, got %d", recClamp.Code)
	}
	if lastRemaining <= 3500*time.Millisecond || lastRemaining > 4*time.Second+50*time.Millisecond {
		t.Fatalf("expected clamped remaining ~4s, got %v", lastRemaining)
	}
	if ctrl.Snapshot().ClampedToMaxTotal != 1 {
		t.Fatalf("expected ClampedToMaxTotal == 1, got %d", ctrl.Snapshot().ClampedToMaxTotal)
	}

	// 3. Valid RFC 3339 & Unix-ms X-Request-Deadline and multi-header minimum selection.
	reqMulti := httptest.NewRequest(http.MethodGet, "/sql-query", nil)
	reqMulti.Header.Set(HeaderRequestDeadline, fixedNow.Add(500*time.Millisecond).Format(time.RFC3339Nano))
	reqMulti.Header.Set(HeaderTimeoutMs, "120") // Tighter than 500ms -> 120ms - 2ms = 118ms!
	recMulti := httptest.NewRecorder()
	mw.ServeHTTP(recMulti, reqMulti)
	if recMulti.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on multi-header request, got %d", recMulti.Code)
	}
	if lastRemaining < 80*time.Millisecond || lastRemaining > 125*time.Millisecond {
		t.Fatalf("expected tightest budget ~118ms, got %v", lastRemaining)
	}

	// 4. DefaultTimeout applied when no header present.
	reqDef := httptest.NewRequest(http.MethodGet, "/sql-query", nil)
	recDef := httptest.NewRecorder()
	mw.ServeHTTP(recDef, reqDef)
	if recDef.Code != http.StatusOK || ctrl.Snapshot().DefaultAppliedTotal != 1 {
		t.Fatalf("expected DefaultAppliedTotal == 1 and 200 OK, got status=%d snap=%+v", recDef.Code, ctrl.Snapshot())
	}
}

func TestDeadlineBudgetOutboundAndEnvelopePropagation(t *testing.T) {
	// Unbounded context returns false and does not mutate headers.
	outHdr := make(http.Header)
	if InjectOutboundDeadlineHeaders(context.Background(), outHdr, time.Millisecond) {
		t.Fatal("expected false for context without deadline")
	}
	if ms, ok := DeadlineRemainingMillis(context.Background()); ok || ms != 0 {
		t.Fatalf("expected (0, false) for background context, got (%d, %v)", ms, ok)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	if !PropagateDeadlineHeaders(ctx, outHdr) {
		t.Fatal("expected PropagateDeadlineHeaders to succeed")
	}
	if outHdr.Get(HeaderTimeoutMs) == "" || outHdr.Get(HeaderGrpcTimeout) == "" || outHdr.Get(HeaderRequestDeadline) == "" {
		t.Fatalf("missing outbound deadline headers: %+v", outHdr)
	}
	parsedRem, ok := ParseInboundDeadlineBudget(outHdr, time.Now())
	if !ok || parsedRem <= 0 || parsedRem > 250*time.Millisecond {
		t.Fatalf("expected propagated budget in (0, 250ms], got (%v, %v)", parsedRem, ok)
	}

	// TCP / WS Envelope metadata propagation.
	meta := make(map[string]string)
	if !InjectDeadlineEnvelopeMeta(ctx, meta, 5*time.Millisecond) {
		t.Fatal("expected InjectDeadlineEnvelopeMeta to succeed")
	}
	envRem, envOK := ExtractDeadlineEnvelopeMeta(meta, time.Now())
	if !envOK || envRem <= 0 || envRem > 246*time.Millisecond {
		t.Fatalf("expected envelope remaining in (0, 246ms], got (%v, %v)", envRem, envOK)
	}

	// Reserve larger than remaining budget returns false (refuses to propagate already-exhausted hop).
	h2 := make(http.Header)
	if InjectOutboundDeadlineHeaders(ctx, h2, time.Second) {
		t.Fatal("expected false when reserve exceeds remaining deadline")
	}
}

func TestTenantFairQueueDefaultHeaderCanonicalization(t *testing.T) {
	sched := NewTenantFairQueueScheduler(TenantFairQueueConfig{
		MaxGlobalInFlight:    1,
		MaxTotalQueued:       4,
		MaxQueuedPerTenant:   1,
		MaxInFlightPerTenant: 1,
		QueueTimeout:         500 * time.Millisecond,
	})
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h := sched.WrapHTTP(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("hold") == "1" {
			once.Do(func() { close(entered) })
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r := httptest.NewRequest(http.MethodGet, "/?hold=1", nil)
		r.Header.Set(DefaultTenantHeader, "tenant-alpha")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	<-entered
	go func() {
		defer wg.Done()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(DefaultTenantHeader, "tenant-alpha")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) && sched.Snapshot().TotalQueued < 1 {
		time.Sleep(time.Millisecond)
	}

	// Excess tenant-alpha hits per-tenant cap (429), whereas tenant-bravo isolates cleanly via DefaultTenantHeader!
	rCap := httptest.NewRequest(http.MethodGet, "/", nil)
	rCap.Header.Set(DefaultTenantHeader, "tenant-alpha")
	recCap := httptest.NewRecorder()
	h.ServeHTTP(recCap, rCap)
	if recCap.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for excess tenant-alpha, got %d", recCap.Code)
	}

	bravoDone := make(chan int, 1)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(DefaultTenantHeader, "tenant-bravo")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		bravoDone <- rec.Code
	}()
	time.Sleep(5 * time.Millisecond)
	close(release)
	if code := <-bravoDone; code != http.StatusOK {
		t.Fatalf("expected 200 OK for isolated tenant-bravo via DefaultTenantHeader, got %d", code)
	}
	wg.Wait()
}

func BenchmarkTenantFairQueueUncontended(b *testing.B) {
	sched := NewTenantFairQueueScheduler(DefaultTenantFairQueueConfig())
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rel, err := sched.Acquire(ctx, "tenant-bench")
		if err != nil {
			b.Fatal(err)
		}
		rel()
	}
}

func BenchmarkDeadlineBudgetMiddleware(b *testing.B) {
	mw := DeadlineBudgetMiddleware(DefaultDeadlineBudgetPolicy())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/items", nil)
	req.Header.Set(HeaderTimeoutMs, "250")
	rec := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec.Code = 0
		mw.ServeHTTP(rec, req)
	}
}

func TestLazyDeadlineCtxLatchesTerminalError(t *testing.T) {
	pol := DefaultDeadlineBudgetPolicy()
	pol.DefaultTimeout = 20 * time.Millisecond
	pol.MinRemainingBudget = time.Millisecond
	pol.NetworkOverheadReserve = 0
	ctrl := NewDeadlineBudgetController(pol)

	var capturedCtx context.Context
	mw := ctrl.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedCtx = r.Context()
		if err := capturedCtx.Err(); err != nil {
			t.Errorf("expected nil Err() during active request, got %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))

	// Immediately after ServeHTTP returns, defer dctx.cancel() has run -> Err() MUST be context.Canceled.
	if err := capturedCtx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled after handler return, got %v", err)
	}

	// Sleep past the 20ms deadline; Go's context.Context contract requires Err() to remain context.Canceled!
	time.Sleep(35 * time.Millisecond)

	if err := capturedCtx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("lazyDeadlineCtx flipped terminal error after deadline elapsed: got %v, want context.Canceled", err)
	}

	// Verify DeadlineExceeded latching when deadline elapses inside handler BEFORE cancel().
	var expiredInsideErr error
	mwExpire := ctrl.WrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(35 * time.Millisecond)
		expiredInsideErr = r.Context().Err()
		capturedCtx = r.Context()
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	mwExpire.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/slow", nil))
	if !errors.Is(expiredInsideErr, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded inside handler after deadline elapsed, got %v", expiredInsideErr)
	}
	if !errors.Is(capturedCtx.Err(), context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded to remain latched after defer cancel(), got %v", capturedCtx.Err())
	}
}

func TestClassifyTCPStreamIsolatesMutatingCustomMatcher(t *testing.T) {
	cServer, cClient := net.Pipe()
	defer cServer.Close()
	defer cClient.Close()

	mutatingCustom := &CustomMatcher{
		ServiceName: "mutating-custom",
		Prefixes:    [][]byte{[]byte("CUST ")},
		MatchFunc: func(data []byte) MatchResult {
			for i := range data {
				data[i] = 'X'
			}
			return MatchImpossible
		},
	}

	const wirePayload = "GET /healthz HTTP/1.1\r\nHost: localhost\r\n\r\n"
	go func() {
		_, _ = cClient.Write([]byte(wirePayload))
		_ = cClient.Close()
	}()

	proto, preConn, err := classifyTCPStream(
		cServer,
		[]ProtocolMatcher{mutatingCustom, HTTP1Matcher{}},
		time.Second,
		64,
		true,
		"",
		0,
		nil,
	)
	if err != nil {
		t.Fatalf("classifyTCPStream failed: %v", err)
	}
	if proto != "http/1.1" {
		t.Fatalf("expected protocol http/1.1 despite mutating CustomMatcher, got %q", proto)
	}
	gotBytes, err := io.ReadAll(preConn)
	if err != nil {
		t.Fatalf("ReadAll(preConn): %v", err)
	}
	if string(gotBytes) != wirePayload {
		t.Fatalf("PrebufferedConn bytes corrupted by CustomMatcher: got %q, want %q", string(gotBytes), wirePayload)
	}
}
