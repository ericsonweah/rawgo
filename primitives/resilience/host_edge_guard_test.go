package resilience

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHostResilienceRegistryBulkheadCircuitBreakerAndOutlierEjection(t *testing.T) {
	reg := NewHostResilienceRegistry()
	if err := reg.SetPolicy(HostResiliencePolicy{
		Host:                  "edge.example.test",
		Enabled:               true,
		MaxInFlight:           1,
		MaxWaiters:            0,
		ConsecutiveFailures:   2,
		OpenCooldownMS:        60,
		HalfOpenMaxProbes:     1,
		OutlierConsecutive5xx: 2,
		OutlierEjectMS:        500,
		RetryAfterSeconds:     7,
	}); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}

	var return502 atomic.Bool
	gate := make(chan struct{})
	entered := make(chan struct{}, 2)

	h := reg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			entered <- struct{}{}
			<-gate
		}
		if return502.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Bulkhead concurrency shedding (MaxInFlight=1, MaxWaiters=0)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodGet, "http://edge.example.test/slow", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}()
	<-entered

	shedReq := httptest.NewRequest(http.MethodGet, "http://edge.example.test/fast", nil)
	shedRec := httptest.NewRecorder()
	h.ServeHTTP(shedRec, shedReq)
	if shedRec.Code != http.StatusServiceUnavailable || shedRec.Header().Get("X-RawGo-Resilience-Shed") != "bulkhead_full" || shedRec.Header().Get("Retry-After") != "7" {
		t.Fatalf("expected 503 bulkhead_full with Retry-After=7, got code=%d shed=%s retry=%s", shedRec.Code, shedRec.Header().Get("X-RawGo-Resilience-Shed"), shedRec.Header().Get("Retry-After"))
	}
	close(gate)
	wg.Wait()

	// 2. Two consecutive 502s trip the circuit breaker Open; 3rd call fast-fails with circuit_open.
	return502.Store(true)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://edge.example.test/api", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("attempt %d: expected 502, got %d", i, rec.Code)
		}
	}
	fastFailReq := httptest.NewRequest(http.MethodGet, "http://edge.example.test/api", nil)
	fastFailRec := httptest.NewRecorder()
	h.ServeHTTP(fastFailRec, fastFailReq)
	if fastFailRec.Code != http.StatusServiceUnavailable || fastFailRec.Header().Get("X-RawGo-Resilience-Shed") != "circuit_open" {
		t.Fatalf("expected 503 circuit_open fast-fail, got code=%d shed=%s", fastFailRec.Code, fastFailRec.Header().Get("X-RawGo-Resilience-Shed"))
	}

	// 3. After OpenCooldownMS, healthy HalfOpen probe recovers breaker to Closed.
	time.Sleep(75 * time.Millisecond)
	return502.Store(false)
	probeReq := httptest.NewRequest(http.MethodGet, "http://edge.example.test/api", nil)
	probeRec := httptest.NewRecorder()
	h.ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 recovery probe, got %d", probeRec.Code)
	}

	// 4. Passive outlier ejection tracks unhealthy upstream endpoints.
	now := time.Now().UTC()
	reg.RecordUpstreamOutcome("edge.example.test", "http://10.0.0.2:8080", 503, nil, now)
	if reg.IsUpstreamEjected("edge.example.test", "http://10.0.0.2:8080", now) {
		t.Fatal("expected upstream not yet ejected after 1st 503")
	}
	reg.RecordUpstreamOutcome("edge.example.test", "http://10.0.0.2:8080", 503, nil, now)
	if !reg.IsUpstreamEjected("edge.example.test", "http://10.0.0.2:8080", now) {
		t.Fatal("expected upstream ejected after 2nd consecutive 503")
	}

	m := reg.HostMetrics("edge.example.test")
	if m.BreakerState != "closed" || m.BulkheadRejected != 1 || m.CircuitRejected != 1 || m.BreakerTrips != 1 || m.OutlierEjections != 1 {
		t.Fatalf("unexpected resilience metrics: %+v", m)
	}
}
