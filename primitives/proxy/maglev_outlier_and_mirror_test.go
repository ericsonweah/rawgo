package proxy_test

import (
	"bytes"
	"context"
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

	"github.com/ericsonweah/rawgo/primitives/proxy"
)

func TestProxyVersionV020(t *testing.T) {
	if proxy.Version != "0.2.0" {
		t.Fatalf("expected proxy.Version == \"0.2.0\", got %q", proxy.Version)
	}
}

func TestMaglevUniformSkewAndMinimalDisruption(t *testing.T) {
	const numBackends = 10
	backends := make([]proxy.MaglevBackend, numBackends)
	for i := 0; i < numBackends; i++ {
		backends[i] = proxy.MaglevBackend{
			ID:     fmt.Sprintf("backend-%02d", i),
			Weight: 1,
		}
	}

	tbl, err := proxy.BuildMaglevTable(backends, proxy.DefaultMaglevTableSize)
	if err != nil {
		t.Fatalf("BuildMaglevTable failed: %v", err)
	}
	if tbl.TableSize() != proxy.DefaultMaglevTableSize {
		t.Fatalf("expected table size %d, got %d", proxy.DefaultMaglevTableSize, tbl.TableSize())
	}

	// Verify 0 allocs/op on Lookup
	allocs := testing.AllocsPerRun(1000, func() {
		id, ok := tbl.Lookup("session-key-1234567890")
		if !ok || id == "" {
			t.Fatal("unexpected empty lookup")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on MaglevTable.Lookup, got %v", allocs)
	}

	// 1. Verify <= 2% load skew across 200,000 distinct keys
	const numKeys = 200_000
	counts := make(map[string]int, numBackends)
	beforeAssignment := make([]string, numKeys)
	for i := 0; i < numKeys; i++ {
		k := fmt.Sprintf("client-flow-%08d:10.24.%d.%d", i, (i>>8)&0xff, i&0xff)
		id, ok := tbl.Lookup(k)
		if !ok {
			t.Fatalf("lookup failed at key %d", i)
		}
		counts[id]++
		beforeAssignment[i] = id
	}

	ideal := float64(numKeys) / float64(numBackends)
	for _, b := range backends {
		got := float64(counts[b.ID])
		skew := math.Abs(got-ideal) / ideal
		if skew > 0.02 {
			t.Fatalf("backend %s skew %.4f exceeds 2%% bound (got=%v ideal=%v)", b.ID, skew, got, ideal)
		}
	}

	// 2. Remove 1 of N backends (backend-04) and verify minimal disruption (< 1/N + epsilon)
	reduced := make([]proxy.MaglevBackend, 0, numBackends-1)
	removedID := "backend-04"
	for _, b := range backends {
		if b.ID != removedID {
			reduced = append(reduced, b)
		}
	}
	tblAfter, err := proxy.BuildMaglevTable(reduced, proxy.DefaultMaglevTableSize)
	if err != nil {
		t.Fatalf("BuildMaglevTable after removal failed: %v", err)
	}

	remapped := 0
	for i := 0; i < numKeys; i++ {
		k := fmt.Sprintf("client-flow-%08d:10.24.%d.%d", i, (i>>8)&0xff, i&0xff)
		afterID, ok := tblAfter.Lookup(k)
		if !ok {
			t.Fatalf("lookup after removal failed at key %d", i)
		}
		if afterID == removedID {
			t.Fatalf("removed backend %s still returned", removedID)
		}
		if afterID != beforeAssignment[i] {
			remapped++
		}
	}

	remappedRatio := float64(remapped) / float64(numKeys)
	// Ideal is 1/N = 0.10; Maglev theoretical overhead on M=65537 is < 0.5%, allow epsilon = 0.015 (11.5%)
	maxAllowed := (1.0 / float64(numBackends)) + 0.015
	if remappedRatio > maxAllowed {
		t.Fatalf("Maglev disruption %.4f exceeded 1/N + epsilon bound %.4f", remappedRatio, maxAllowed)
	}
}

func TestMaglevWeightedAndValidation(t *testing.T) {
	if _, err := proxy.BuildMaglevTable([]proxy.MaglevBackend{{ID: "b1", Weight: 1}}, 4100); err == nil {
		t.Fatal("expected non-prime table size 4100 to fail validation")
	}
	emptyTbl, err := proxy.BuildMaglevTable(nil, 4099)
	if err != nil {
		t.Fatalf("unexpected error on empty backends: %v", err)
	}
	if _, ok := emptyTbl.Lookup("any"); ok {
		t.Fatal("expected Lookup on empty MaglevTable to return ok=false")
	}

	tbl, err := proxy.BuildMaglevTable([]proxy.MaglevBackend{
		{ID: "heavy", Weight: 3},
		{ID: "light", Weight: 1},
	}, 4099)
	if err != nil {
		t.Fatalf("BuildMaglevTable weighted failed: %v", err)
	}
	dist := tbl.SlotDistribution()
	heavyRatio := float64(dist["heavy"]) / 4099.0
	if math.Abs(heavyRatio-0.75) > 0.01 {
		t.Fatalf("expected heavy slot share ~0.75, got %.4f (dist=%v)", heavyRatio, dist)
	}
}

func TestProxyPoolBalanceMaglevHeaderCookieAndIPFallback(t *testing.T) {
	var hits [3]atomic.Int64
	servers := make([]*httptest.Server, 3)
	backends := make([]proxy.BackendConfig, 3)
	for i := 0; i < 3; i++ {
		idx := i
		servers[i] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits[idx].Add(1)
			w.Header().Set("X-Backend", fmt.Sprintf("b%d", idx))
			w.WriteHeader(http.StatusOK)
		}))
		defer servers[i].Close()
		backends[i] = proxy.BackendConfig{
			ID:     fmt.Sprintf("b%d", i),
			URL:    servers[i].URL,
			Weight: 1,
		}
	}

	cfg := proxy.DefaultConfig()
	cfg.DestinationPolicy.AllowLoopback = true
	cfg.DestinationPolicy.AllowPrivateNetworks = true
	cfg.DestinationPolicy.AllowAnyPort = true
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:            "maglev-pool",
			Balancer:        proxy.BalanceMaglev,
			MaglevTableSize: 4099,
			HashKeyHeader:   "X-Tenant-ID",
			HashKeyCookie:   "sid",
			Backends:        backends,
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{ID: "r1", PathPrefix: "/", Pool: "maglev-pool"},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New failed: %v", err)
	}
	defer px.Close()

	// 1. Header affinity pins deterministically
	var firstHeaderBackend string
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://example.com/items", nil)
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:5000", i+1)
		req.Header.Set("X-Tenant-ID", "tenant-alpha")
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("unexpected status %d", rec.Code)
		}
		got := rec.Header().Get("X-Backend")
		if i == 0 {
			firstHeaderBackend = got
		} else if got != firstHeaderBackend {
			t.Fatalf("expected header key to stick to %s, got %s", firstHeaderBackend, got)
		}
	}

	// 2. Cookie affinity when header is absent
	var firstCookieBackend string
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://example.com/items", nil)
		req.RemoteAddr = fmt.Sprintf("203.0.113.%d:6000", i+1)
		req.AddCookie(&http.Cookie{Name: "sid", Value: "cookie-user-99"})
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
		got := rec.Header().Get("X-Backend")
		if i == 0 {
			firstCookieBackend = got
		} else if got != firstCookieBackend {
			t.Fatalf("expected cookie key to stick to %s, got %s", firstCookieBackend, got)
		}
	}

	// 3. Client IP fallback when neither header nor cookie is present
	var firstIPBackend string
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://example.com/items", nil)
		req.RemoteAddr = "192.0.2.77:54321"
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
		got := rec.Header().Get("X-Backend")
		if i == 0 {
			firstIPBackend = got
		} else if got != firstIPBackend {
			t.Fatalf("expected client IP fallback to stick to %s, got %s", firstIPBackend, got)
		}
	}

	// 4. Draining the pinned backend cleanly remaps traffic to remaining healthy backends
	if err := px.DrainBackend("maglev-pool", firstHeaderBackend); err != nil {
		t.Fatalf("DrainBackend failed: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://example.com/items", nil)
	req.Header.Set("X-Tenant-ID", "tenant-alpha")
	rec := httptest.NewRecorder()
	px.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Backend") == firstHeaderBackend {
		t.Fatalf("expected traffic to remap off drained backend %s, got status=%d backend=%q",
			firstHeaderBackend, rec.Code, rec.Header().Get("X-Backend"))
	}
}

func TestOutlierDetectorConsecutive5xxEscalationAndAutoUneject(t *testing.T) {
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	od := proxy.NewOutlierDetector(proxy.OutlierDetectionConfig{
		Consecutive5xxThreshold:  3,
		SuccessRateMinHosts:      5,
		SuccessRateRequestVolume: 20,
		SuccessRateStdevFactor:   1.9,
		BaseEjectionTime:         10 * time.Second,
		MaxEjectionTime:          25 * time.Second,
		MaxEjectionPercent:       50,
		Now:                      clock,
	}, "b1", "b2", "b3", "b4")

	// First 2 5xx errors do not eject; 3rd consecutive 5xx ejects b1 for 1 * 10s = 10s
	if od.RecordOutcome("b1", 502) || od.RecordOutcome("b1", 503) {
		t.Fatal("b1 should not eject before reaching threshold 3")
	}
	if !od.RecordOutcome("b1", 500) {
		t.Fatal("expected b1 to eject on 3rd consecutive 5xx")
	}
	st1, _ := od.BackendStatus("b1")
	if !st1.Ejected || st1.EjectionCount != 1 || !st1.EjectedUntil.Equal(clock().Add(10*time.Second)) {
		t.Fatalf("unexpected 1st ejection status: %+v", st1)
	}

	// At +9s still ejected; at +10s automatically unejected!
	advance(9 * time.Second)
	if !od.IsEjected("b1") {
		t.Fatal("expected b1 to still be ejected at +9s")
	}
	advance(1 * time.Second)
	if od.IsEjected("b1") {
		t.Fatal("expected b1 to automatically uneject at +10s")
	}

	// Second failure streak -> 2 * 10s = 20s penalty
	od.RecordOutcome("b1", 503)
	od.RecordOutcome("b1", 503)
	if !od.RecordOutcome("b1", 503) {
		t.Fatal("expected 2nd ejection")
	}
	st2, _ := od.BackendStatus("b1")
	if st2.EjectionCount != 2 || !st2.EjectedUntil.Equal(clock().Add(20*time.Second)) {
		t.Fatalf("expected 20s penalty on 2nd ejection, got %+v", st2)
	}

	// Third failure streak -> 3 * 10s = 30s capped at MaxEjectionTime = 25s!
	advance(20 * time.Second)
	if od.IsEjected("b1") {
		t.Fatal("expected b1 unejected after 20s")
	}
	od.RecordOutcome("b1", 500)
	od.RecordOutcome("b1", 500)
	od.RecordOutcome("b1", 500)
	st3, _ := od.BackendStatus("b1")
	if st3.EjectionCount != 3 || !st3.EjectedUntil.Equal(clock().Add(25*time.Second)) {
		t.Fatalf("expected 3rd ejection capped at MaxEjectionTime=25s, got %+v", st3)
	}
}

func TestOutlierDetectorStatisticalZScoreAndPanicProtection(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	od := proxy.NewOutlierDetector(proxy.OutlierDetectionConfig{
		Consecutive5xxThreshold:  10, // high so consecutive-5xx does NOT fire on alternating errors
		SuccessRateMinHosts:      5,
		SuccessRateRequestVolume: 20,
		SuccessRateStdevFactor:   1.9,
		BaseEjectionTime:         30 * time.Second,
		MaxEjectionTime:          300 * time.Second,
		MaxEjectionPercent:       50,
		Now:                      func() time.Time { return now },
	}, "h1", "h2", "h3", "h4", "h5", "h6")

	// Feed 20 healthy requests (100% success) to h1..h5
	for _, id := range []string{"h1", "h2", "h3", "h4", "h5"} {
		for i := 0; i < 20; i++ {
			od.RecordOutcome(id, 200)
		}
	}
	// Feed alternating 200 / 500 to h6 (50% success rate, consecutive 5xx never > 1!)
	for i := 0; i < 20; i++ {
		if i%2 == 0 {
			od.RecordOutcome("h6", 200)
		} else {
			od.RecordOutcome("h6", 500)
		}
	}

	if !od.IsEjected("h6") {
		t.Fatalf("expected statistical Z-score outlier h6 to be ejected; snapshot=%+v", od.Snapshot())
	}
	for _, id := range []string{"h1", "h2", "h3", "h4", "h5"} {
		if od.IsEjected(id) {
			t.Fatalf("healthy host %s should not be ejected", id)
		}
	}

	// Cascading upstream failure across ALL remaining hosts: MaxEjectionPercent = 50%
	// means out of 6 total hosts, NEVER more than 3 hosts (50%) can be ejected!
	for _, id := range []string{"h1", "h2", "h3", "h4", "h5"} {
		for i := 0; i < 12; i++ {
			od.RecordOutcome(id, 503)
		}
	}

	ejected := od.EjectedBackends()
	if len(ejected) != 3 {
		t.Fatalf("expected panic protection to cap ejected hosts at 3/6 (50%%), got %d (%v)", len(ejected), ejected)
	}
	snap := od.Snapshot()
	if snap.PanicProtectedSkips == 0 {
		t.Fatal("expected PanicProtectedSkips > 0 during cascading failure")
	}
}

func TestShadowMirrorSamplingBodyPreservationRedactionAndDrop(t *testing.T) {
	var shadowCount atomic.Int64
	var receivedAuth atomic.Value
	var receivedCookie atomic.Value
	var receivedBody atomic.Value
	var receivedTruncHdr atomic.Value

	shadowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		receivedAuth.Store(r.Header.Get("Authorization"))
		receivedCookie.Store(r.Header.Get("Cookie"))
		receivedBody.Store(string(b))
		receivedTruncHdr.Store(r.Header.Get("X-Shadow-Body-Truncated"))
		shadowCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer shadowSrv.Close()

	destPol := proxy.DefaultDestinationPolicy()
	destPol.AllowLoopback = true
	destPol.AllowPrivateNetworks = true
	destPol.AllowAnyPort = true

	sm, err := proxy.NewShadowMirror(proxy.ShadowMirrorConfig{
		TargetURL:         shadowSrv.URL,
		SampleRateBps:     10000, // 100%
		MaxBodyBytes:      32,    // bound shadow buffer to 32 bytes
		RedactCredentials: true,
		QueueSize:         64,
		Workers:           2,
		MirrorTimeout:     time.Second,
		DestinationPolicy: &destPol,
	})
	if err != nil {
		t.Fatalf("NewShadowMirror failed: %v", err)
	}

	fullPayload := strings.Repeat("0123456789ABCDEF", 8) // 128 bytes (> 32 MaxBodyBytes)
	var primarySawBody string

	primaryHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("primary read body failed: %v", err)
		}
		primarySawBody = string(raw)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("primary-ok"))
	})

	wrapped := sm.WrapHandler(primaryHandler)
	req := httptest.NewRequest(http.MethodPost, "http://api.example.com/v1/orders?mode=live", bytes.NewBufferString(fullPayload))
	req.Header.Set("Authorization", "Bearer super-secret-jwt")
	req.Header.Set("Cookie", "sid=secret-cookie")
	req.Header.Set("X-Request-Id", "req-77")
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated || rec.Body.String() != "primary-ok" {
		t.Fatalf("unexpected primary response: %d %q", rec.Code, rec.Body.String())
	}
	if primarySawBody != fullPayload {
		t.Fatalf("primary handler body corrupted: len=%d expected=%d", len(primarySawBody), len(fullPayload))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := sm.Shutdown(ctx); err != nil {
		t.Fatalf("ShadowMirror.Shutdown failed: %v", err)
	}

	if shadowCount.Load() != 1 {
		t.Fatalf("expected 1 shadow request delivered after Shutdown drain, got %d", shadowCount.Load())
	}
	if gotAuth, _ := receivedAuth.Load().(string); gotAuth != "" {
		t.Fatalf("expected Authorization stripped on shadow request, got %q", gotAuth)
	}
	if gotCookie, _ := receivedCookie.Load().(string); gotCookie != "" {
		t.Fatalf("expected Cookie stripped on shadow request, got %q", gotCookie)
	}
	if gotBody, _ := receivedBody.Load().(string); gotBody != fullPayload[:32] {
		t.Fatalf("expected shadow body bounded to 32 bytes %q, got %q", fullPayload[:32], gotBody)
	}
	if gotTrunc, _ := receivedTruncHdr.Load().(string); gotTrunc != "true" {
		t.Fatalf("expected X-Shadow-Body-Truncated=true, got %q", gotTrunc)
	}
}

func TestShadowMirrorNonBlockingDropAndBasisPointSampling(t *testing.T) {
	// 1. Slow shadow server + tiny queue proves non-blocking primary latency and DroppedFullCount
	unblockCh := make(chan struct{})
	slowShadow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-unblockCh:
		case <-time.After(500 * time.Millisecond):
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer slowShadow.Close()
	defer close(unblockCh)

	smSlow, err := proxy.NewShadowMirror(proxy.ShadowMirrorConfig{
		TargetURL:     slowShadow.URL,
		SampleRateBps: 10000,
		QueueSize:     2,
		Workers:       1,
		MirrorTimeout: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewShadowMirror failed: %v", err)
	}

	primary := smSlow.WrapHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	start := time.Now()
	for i := 0; i < 30; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://api.example.com/ping", nil)
		rec := httptest.NewRecorder()
		primary.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("primary failed on iter %d: %d", i, rec.Code)
		}
	}
	elapsed := time.Since(start)
	if elapsed > 50*time.Millisecond {
		t.Fatalf("shadow slowness blocked primary requests (elapsed=%v)", elapsed)
	}
	if smSlow.DroppedFullCount() == 0 {
		t.Fatal("expected DroppedFullCount > 0 when shadow queue saturated")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = smSlow.Shutdown(ctx)

	// 2. Basis-point sampling accuracy (2500 bps = 25%) via Proxy route hook
	var routeShadowHits atomic.Int64
	fastShadow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		routeShadowHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer fastShadow.Close()

	primaryUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer primaryUpstream.Close()

	sm25, err := proxy.NewShadowMirror(proxy.ShadowMirrorConfig{
		TargetURL:     fastShadow.URL,
		SampleRateBps: 2500, // 25%
		QueueSize:     512,
		Workers:       4,
		MirrorTimeout: time.Second,
	})
	if err != nil {
		t.Fatalf("NewShadowMirror 25%% failed: %v", err)
	}

	cfg, err := proxy.SingleTargetConfig(primaryUpstream.URL)
	if err != nil {
		t.Fatalf("SingleTargetConfig failed: %v", err)
	}
	cfg.Routes[0].ShadowMirror = sm25
	px, err := proxy.New(cfg)
	if err != nil {
		t.Fatalf("proxy.New failed: %v", err)
	}
	defer px.Close()

	for i := 0; i < 200; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://example.com/test", nil)
		rec := httptest.NewRecorder()
		px.ServeHTTP(rec, req)
	}
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer drainCancel()
	if err := sm25.Shutdown(drainCtx); err != nil {
		t.Fatalf("sm25.Shutdown failed: %v", err)
	}

	snap := sm25.Snapshot()
	if snap.SampledCount != 50 || routeShadowHits.Load() != 50 {
		t.Fatalf("expected exact 50/200 (2500 bps) sampled & delivered, got sampled=%d hits=%d",
			snap.SampledCount, routeShadowHits.Load())
	}
}

func BenchmarkMaglevLookup(b *testing.B) {
	backends := make([]proxy.MaglevBackend, 16)
	for i := range backends {
		backends[i] = proxy.MaglevBackend{
			ID:     fmt.Sprintf("backend-%02d", i),
			Weight: 1,
		}
	}
	tbl, err := proxy.BuildMaglevTable(backends, proxy.DefaultMaglevTableSize)
	if err != nil {
		b.Fatal(err)
	}
	keys := [16]string{
		"tenant-0001-flow-a", "tenant-0002-flow-b", "tenant-0003-flow-c", "tenant-0004-flow-d",
		"tenant-0005-flow-e", "tenant-0006-flow-f", "tenant-0007-flow-g", "tenant-0008-flow-h",
		"tenant-0009-flow-i", "tenant-0010-flow-j", "tenant-0011-flow-k", "tenant-0012-flow-l",
		"tenant-0013-flow-m", "tenant-0014-flow-n", "tenant-0015-flow-o", "tenant-0016-flow-p",
	}

	b.ReportAllocs()
	b.ResetTimer()
	var sink string
	for i := 0; i < b.N; i++ {
		sink, _ = tbl.Lookup(keys[i&15])
	}
	_ = sink
}

func BenchmarkBuildMaglevTable4099(b *testing.B) {
	backends := make([]proxy.MaglevBackend, 16)
	for i := range backends {
		backends[i] = proxy.MaglevBackend{ID: fmt.Sprintf("backend-%02d", i), Weight: 1}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := proxy.BuildMaglevTable(backends, 4099)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOutlierDetectorRecordOutcome(b *testing.B) {
	od := proxy.NewOutlierDetector(proxy.OutlierDetectionConfig{
		Consecutive5xxThreshold:  5,
		SuccessRateMinHosts:      5,
		SuccessRateRequestVolume: 50,
		SuccessRateStdevFactor:   1.9,
		MaxEjectionPercent:       50,
	}, "b0", "b1", "b2", "b3", "b4", "b5", "b6", "b7")
	ids := [8]string{"b0", "b1", "b2", "b3", "b4", "b5", "b6", "b7"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		od.RecordOutcome(ids[i&7], 200)
	}
}

type noopShadowRoundTripper struct{}

func (noopShadowRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       http.NoBody,
		Header:     make(http.Header),
		Request:    r,
	}, nil
}

func BenchmarkShadowMirrorUnsampled(b *testing.B) {
	sm, err := proxy.NewShadowMirror(proxy.ShadowMirrorConfig{
		TargetURL:     "http://127.0.0.1:18080",
		SampleRateBps: 0,
		Transport:     noopShadowRoundTripper{},
	})
	if err != nil {
		b.Fatal(err)
	}
	defer sm.Shutdown(context.Background())

	req := httptest.NewRequest(http.MethodGet, "http://api.example.com/v1/items", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sm.MirrorRequest(req)
	}
}
