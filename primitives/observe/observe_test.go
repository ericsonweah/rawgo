package observe_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"rawgo.local/primitives/observe"
)

func TestLoggerRedactsSensitiveAttrsAndMaintainsRingBuffer(t *testing.T) {
	var buf bytes.Buffer
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:          &buf,
		JSONFormat:      true,
		RingCapacity:    5,
		ExtraRedactKeys: []string{"custom_pin"},
	})

	ctx := observe.WithCorrelationID(context.Background(), "corr-12345")
	logger.InfoContext(ctx, "user login attempt",
		slog.String("username", "alice"),
		slog.String("password", "super-secret-pass"),
		slog.String("session_token", "tok-999"),
		slog.String("custom_pin", "4321"),
		slog.Group("headers",
			slog.String("Authorization", "Bearer secret-jwt"),
			slog.String("Cookie", "rawgo_sid=secret-cookie"),
			slog.String("User-Agent", "TestClient/1.0"),
		),
	)

	out := buf.String()
	for _, secret := range []string{"super-secret-pass", "tok-999", "4321", "secret-jwt", "secret-cookie"} {
		if strings.Contains(out, secret) {
			t.Fatalf("log output leaked sensitive value %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, "corr-12345") || !strings.Contains(out, "alice") {
		t.Fatalf("log output missing expected correlation ID or safe field: %s", out)
	}

	entries := logger.RecentEntries(10)
	if len(entries) != 1 {
		t.Fatalf("len(entries) = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.CorrelationID != "corr-12345" {
		t.Errorf("CorrelationID = %q, want corr-12345", e.CorrelationID)
	}
	if e.Attrs["password"] != observe.RedactedMask {
		t.Errorf("Attrs[password] = %q, want %q", e.Attrs["password"], observe.RedactedMask)
	}
	if e.Attrs["headers.Authorization"] != observe.RedactedMask {
		t.Errorf("Attrs[headers.Authorization] = %q, want %q", e.Attrs["headers.Authorization"], observe.RedactedMask)
	}
}

func TestHTTPMiddlewareMetricsAndHealthChecker(t *testing.T) {
	var logBuf bytes.Buffer
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:     &logBuf,
		JSONFormat: true,
	})
	reg := observe.NewMetricsRegistry()

	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		corr := observe.CorrelationIDFromContext(r.Context())
		if corr == "" {
			t.Error("expected correlation ID in request context")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	})
	mux.HandleFunc("/fail", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal failure", http.StatusInternalServerError)
	})

	handler := observe.HTTPMiddleware(logger, reg)(mux)

	req1 := httptest.NewRequest(http.MethodGet, "/ok?token=secret-query-token", nil)
	req1.Header.Set("Authorization", "Bearer do-not-log-me")
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec1.Code)
	}
	if rec1.Header().Get("X-Request-ID") == "" {
		t.Error("missing X-Request-ID header on response")
	}

	req2 := httptest.NewRequest(http.MethodPost, "/fail", nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)

	snap := reg.Snapshot()
	if snap.Counters["http_requests_total"] != 2 {
		t.Errorf("http_requests_total = %d, want 2", snap.Counters["http_requests_total"])
	}
	if snap.Counters["http_requests_5xx_total"] != 1 {
		t.Errorf("http_requests_5xx_total = %d, want 1", snap.Counters["http_requests_5xx_total"])
	}
	if snap.Histograms["http_request_duration_ms"].Count != 2 {
		t.Errorf("histogram count = %d, want 2", snap.Histograms["http_request_duration_ms"].Count)
	}

	if strings.Contains(logBuf.String(), "secret-query-token") || strings.Contains(logBuf.String(), "do-not-log-me") {
		t.Fatalf("middleware leaked query token or auth header: %s", logBuf.String())
	}

	// Test HealthChecker
	hc := observe.NewHealthChecker(100 * time.Millisecond)
	hc.Register("store", func(ctx context.Context) error { return nil })

	hRec := httptest.NewRecorder()
	hc.Handler().ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK {
		t.Errorf("healthz status = %d, want 200", hRec.Code)
	}

	hc.Register("mail", func(ctx context.Context) error { return errors.New("smtp://user:secretpass@mail.internal failed") })
	hRec2 := httptest.NewRecorder()
	hc.Handler().ServeHTTP(hRec2, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec2.Code != http.StatusServiceUnavailable {
		t.Errorf("unhealthy status = %d, want 503", hRec2.Code)
	}
	if strings.Contains(hRec2.Body.String(), "secretpass") {
		t.Fatalf("healthz response leaked raw error credentials: %s", hRec2.Body.String())
	}
	var report observe.HealthReport
	if err := json.Unmarshal(hRec2.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode health report: %v", err)
	}
	if report.Components["mail"] != "unhealthy" || report.Components["store"] != "ok" {
		t.Errorf("unexpected components report: %+v", report.Components)
	}
}

func TestW3CTraceparentPropagationAndPrometheusTextExposition(t *testing.T) {
	var logBuf bytes.Buffer
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:     &logBuf,
		JSONFormat: true,
	})
	reg := observe.NewMetricsRegistry()

	upstreamTraceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	upstreamParentSpan := "00f067aa0ba902b7"
	incomingHeader := "00-" + upstreamTraceID + "-" + upstreamParentSpan + "-01"

	var capturedTC observe.TraceContext
	h := observe.HTTPMiddleware(logger, reg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ok bool
		capturedTC, ok = observe.TraceContextFromContext(r.Context())
		if !ok {
			t.Error("expected TraceContext in request context")
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/traced", nil)
	req.Header.Set("traceparent", incomingHeader)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if capturedTC.TraceID != upstreamTraceID || capturedTC.ParentSpanID != upstreamParentSpan {
		t.Fatalf("captured TraceContext = %+v, want TraceID=%s ParentSpanID=%s", capturedTC, upstreamTraceID, upstreamParentSpan)
	}
	if capturedTC.SpanID == "" || capturedTC.SpanID == upstreamParentSpan {
		t.Errorf("expected new child SpanID, got %q", capturedTC.SpanID)
	}
	respTraceparent := rec.Header().Get("traceparent")
	if !strings.HasPrefix(respTraceparent, "00-"+upstreamTraceID+"-") {
		t.Errorf("response traceparent = %q, want prefix 00-%s-", respTraceparent, upstreamTraceID)
	}
	if !strings.Contains(logBuf.String(), upstreamTraceID) {
		t.Errorf("structured log missing trace_id %s: %s", upstreamTraceID, logBuf.String())
	}

	// Verify Prometheus text exposition endpoint and Go runtime telemetry
	promReq := httptest.NewRequest(http.MethodGet, "/metrics?format=prometheus", nil)
	promRec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(promRec, promReq)
	if promRec.Code != http.StatusOK {
		t.Fatalf("prometheus metrics status = %d, want 200", promRec.Code)
	}
	body := promRec.Body.String()
	for _, expected := range []string{
		"# TYPE http_requests_total counter",
		"http_requests_total 1",
		"# TYPE go_goroutines gauge",
		"# TYPE go_memory_heap_alloc_bytes gauge",
		"# TYPE http_request_duration_ms histogram",
		`http_request_duration_ms_bucket{le="+Inf"} 1`,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("Prometheus output missing %q:\n%s", expected, body)
		}
	}
}
