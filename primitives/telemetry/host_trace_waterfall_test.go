package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHostTraceRegistryW3CPropagationAndTailSampling(t *testing.T) {
	reg := NewHostTraceRegistry()
	reg.SetPolicy(HostTracePolicy{
		Host:               "trace.example.test",
		Enabled:            true,
		SampleRatePct:      1, // 1% head rate so tail sampling of 5xx & slow requests is exercised
		AlwaysSampleErrors: true,
		SlowThresholdMS:    25.0,
	})

	var gotDownstreamTP string
	h := reg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotDownstreamTP = r.Header.Get("traceparent")
		switch r.URL.Path {
		case "/slow":
			time.Sleep(35 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		case "/boom":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))

	// 1. Incoming W3C traceparent with sampled=01 is preserved across child propagation.
	inTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	req1 := httptest.NewRequest(http.MethodGet, "http://trace.example.test/orders", nil)
	req1.Header.Set("traceparent", inTP)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Header().Get("X-RawGo-Trace-Id") != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("expected preserved W3C trace ID, got %q", rec1.Header().Get("X-RawGo-Trace-Id"))
	}
	if !strings.HasPrefix(gotDownstreamTP, "00-4bf92f3577b34da6a3ce929d0e0e4736-") || strings.Contains(gotDownstreamTP, "00f067aa0ba902b7") {
		t.Fatalf("expected child span ID under incoming trace ID, got %q", gotDownstreamTP)
	}

	// 2. Unsampled slow request & 502 error request are tail-sampled automatically.
	reqSlow := httptest.NewRequest(http.MethodGet, "http://trace.example.test/slow", nil)
	reqSlow.Header.Set("traceparent", "00-11111111111111111111111111111111-2222222222222222-00")
	recSlow := httptest.NewRecorder()
	h.ServeHTTP(recSlow, reqSlow)

	reqErr := httptest.NewRequest(http.MethodPost, "http://trace.example.test/boom", nil)
	reqErr.Header.Set("traceparent", "00-33333333333333333333333333333333-4444444444444444-00")
	recErr := httptest.NewRecorder()
	h.ServeHTTP(recErr, reqErr)

	m := reg.HostMetrics("trace.example.test")
	if m.TotalRequests != 3 || m.SampledTraces != 3 || m.SlowTraces < 1 || m.ErrorTraces != 1 || len(m.RecentTraces) != 3 {
		t.Fatalf("unexpected trace metrics: %+v", m)
	}
	if len(m.RecentTraces[0].Stages) != 3 {
		t.Fatalf("expected 3 waterfall stages, got %+v", m.RecentTraces[0].Stages)
	}
}
