package resilience

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHostChaosGameDayRegistrySafetyBudgetAndKillSwitch(t *testing.T) {
	reg := NewHostChaosGameDayRegistry()
	reg.StartGameDay(HostChaosGameDayPolicy{
		Host:              "gameday.app.local",
		GameDayID:         "gd_01",
		Name:              "Upstream 503 Resilience Drill",
		Enabled:           true,
		Seed:              42,
		FaultType:         FaultHTTPStatus,
		Probability:       1.0,
		HTTPStatus:        http.StatusServiceUnavailable,
		DurationSeconds:   120,
		MaxInjectedFaults: 2,
	})

	h := reg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// First 2 requests inject 503; 3rd trips MaxInjectedFaults safety stop and passes 200!
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://gameday.app.local/api/orders", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("X-RawGo-Chaos-GameDay") != "gd_01" {
			t.Fatalf("req #%d expected 503 chaos fault, got %d", i+1, rec.Code)
		}
	}

	recSafe := httptest.NewRecorder()
	reqSafe := httptest.NewRequest(http.MethodGet, "http://gameday.app.local/api/orders", nil)
	h.ServeHTTP(recSafe, reqSafe)
	if recSafe.Code != http.StatusOK || recSafe.Header().Get("X-RawGo-Chaos-Safety") != "budget_exhausted" {
		t.Fatalf("expected safety circuit breaker to pass 200 after budget exhausted, got code=%d hdr=%q", recSafe.Code, recSafe.Header().Get("X-RawGo-Chaos-Safety"))
	}

	m := reg.HostMetrics("gameday.app.local")
	if !m.AutoAbortedSafety || m.InjectedFaults != 2 || m.ErrorFaults != 2 {
		t.Fatalf("unexpected chaos metrics: %+v", m)
	}

	// Start latency experiment and test instant AbortGameDay kill-switch
	reg.StartGameDay(HostChaosGameDayPolicy{
		Host:              "gameday.app.local",
		GameDayID:         "gd_02",
		Enabled:           true,
		Seed:              99,
		FaultType:         FaultLatency,
		Probability:       1.0,
		LatencyMS:         5,
		DurationSeconds:   120,
		MaxInjectedFaults: 10,
	})
	recLat := httptest.NewRecorder()
	h.ServeHTTP(recLat, httptest.NewRequest(http.MethodGet, "http://gameday.app.local/checkout", nil))
	if recLat.Code != http.StatusOK || recLat.Header().Get("X-RawGo-Chaos-Fault") != "latency" {
		t.Fatalf("expected 200 with latency chaos header, got code=%d hdr=%q", recLat.Code, recLat.Header().Get("X-RawGo-Chaos-Fault"))
	}

	reg.AbortGameDay("gameday.app.local")
	recAfter := httptest.NewRecorder()
	h.ServeHTTP(recAfter, httptest.NewRequest(http.MethodGet, "http://gameday.app.local/checkout", nil))
	if recAfter.Header().Get("X-RawGo-Chaos-GameDay") != "" {
		t.Fatal("expected zero chaos headers after AbortGameDay")
	}
}
