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
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/observe"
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

func TestInspectorHubLiveQueriesTimeTravelOutboxAgentsFlamegraphAndConsole(t *testing.T) {
	hub := observe.NewInspectorHub(observe.InspectorConfig{
		ServiceName:          "billing-service",
		SlowQueryThresholdMs: 10.0,
	})

	cancel, ch := hub.Subscribe(32)
	defer cancel()

	// 1. Record Eloquent Query (with RLS + AsOfTx)
	qRec := hub.RecordQuery(observe.QueryInspectorRecord{
		Table:          "invoices",
		Operation:      "SELECT",
		TenantID:       "tenant-acme",
		RLSEnforced:    true,
		BlindIndexUsed: true,
		AsOfTx:         42,
		OrderBy:        "amount_cents DESC",
		Limit:          25,
		RowCount:       3,
		DurationMs:     14.5,
		TraceID:        "4bf92f3577b34da6a3ce929d0e0e4736",
	})
	if !qRec.SlowQuery || !qRec.RLSEnforced || !strings.Contains(qRec.QuerySummary, "AS OF TX 42") {
		t.Fatalf("unexpected query record: %+v", qRec)
	}

	// 2. Record MVCC Time-Travel Diff
	ttRec := hub.RecordTimeTravelDiff(observe.TimeTravelInspectorRecord{
		TxID:      42,
		Table:     "invoices",
		Operation: "UPDATE",
		ModelID:   "inv-101",
		Before:    map[string]any{"id": "inv-101", "tenant_id": "tenant-acme", "status": "draft", "amount_cents": 1500},
		After:     map[string]any{"id": "inv-101", "tenant_id": "tenant-acme", "status": "paid", "amount_cents": 2500},
	})
	if ttRec.ChangedCount != 2 || ttRec.TenantID != "tenant-acme" || !ttRec.CanRecoverToTx {
		t.Fatalf("unexpected time-travel diff record: %+v", ttRec)
	}

	// 3. Record CDC Outbox & Webhook Delivery
	obRec := hub.RecordOutboxEvent(observe.OutboxInspectorRecord{
		OutboxID:        "obx-1",
		DeliveryID:      "dlv-1",
		Topic:           "invoices.updated",
		EventName:       "InvoicePaid",
		Table:           "invoices",
		Stage:           "dead_letter",
		ModelID:         "inv-101",
		TenantID:        "tenant-acme",
		EndpointID:      "ep-1",
		EndpointURL:     "https://hooks.acme.internal/events",
		Status:          "dead_letter",
		Attempts:        3,
		MaxAttempts:     3,
		StatusCode:      502,
		BreakerState:    "open",
		SignatureHeader: "t=1700000000,v1=deadbeef",
	})
	if obRec.ID == "" {
		t.Fatal("expected generated outbox inspector ID")
	}

	// 4. Record AI Agent Execution Graph & Steps
	hub.RecordAgentRun(observe.AgentInspectorRecord{
		RunID:       "run-77",
		GraphName:   "invoice-reconciler",
		TenantID:    "tenant-acme",
		Goal:        "Audit and approve invoice inv-101",
		Status:      "waiting_approval",
		CurrentNode: "approval_gate",
		Nodes: []observe.InspectorAgentNode{
			{Name: "lookup_invoice", Kind: "tool", Next: "approval_gate", Status: "completed"},
			{Name: "approval_gate", Kind: "approval", Next: "finalize", RequiresApproval: true, Status: "waiting_approval"},
		},
	})
	agRec := hub.RecordAgentStep("run-77", "invoice-reconciler", "tenant-acme", "waiting_approval", observe.InspectorAgentStep{
		Node:           "lookup_invoice",
		Kind:           "tool",
		Thought:        "Querying invoice inv-101 via Eloquent tool",
		ToolName:       "eloquent.invoices.find",
		ToolInput:      map[string]any{"id": "inv-101"},
		ToolOutput:     map[string]any{"status": "paid", "amount_cents": 2500},
		ApprovalStatus: "pending",
		DurationMs:     4.2,
	})
	if len(agRec.Steps) != 1 || agRec.Status != "waiting_approval" {
		t.Fatalf("unexpected agent record: %+v", agRec)
	}

	// 5. Record W3C Distributed Trace Spans & Flamegraph
	t0 := time.Now().UTC().Add(-20 * time.Millisecond)
	hub.RecordSpan(observe.InspectorSpan{
		TraceID:    "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:     "rootspan00000001",
		Name:       "HTTP POST /api/invoices/pay",
		Transport:  "http",
		StartTime:  t0,
		EndTime:    t0.Add(18 * time.Millisecond),
		DurationMs: 18.0,
		Status:     "OK",
	})
	trRec := hub.RecordSpan(observe.InspectorSpan{
		TraceID:      "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:       "childspan0000002",
		ParentSpanID: "rootspan00000001",
		Name:         "store.eloquent.update invoices",
		Transport:    "store",
		StartTime:    t0.Add(2 * time.Millisecond),
		EndTime:      t0.Add(12 * time.Millisecond),
		DurationMs:   10.0,
		Status:       "OK",
	})
	if trRec.SpanCount != 2 || !strings.Contains(trRec.FlamegraphSVG, "<svg") || !strings.Contains(trRec.FoldedStacks, "HTTP POST /api/invoices/pay;store.eloquent.update invoices") {
		t.Fatalf("unexpected trace flamegraph output: spans=%d folded=%q", trRec.SpanCount, trRec.FoldedStacks)
	}

	// 6. Trigger Hot-Reload
	hr := hub.TriggerHotReload("template", "views/invoices/show.blade.html", "invoices.show", "")
	if hr.Revision != 1 {
		t.Fatalf("HotReload Revision = %d, want 1", hr.Revision)
	}

	// Verify real-time subscriber received all events
	receivedCategories := make(map[string]int)
drainLoop:
	for {
		select {
		case ev := <-ch:
			receivedCategories[ev.Category]++
		default:
			break drainLoop
		}
	}
	for _, cat := range []string{"query", "timetravel", "outbox", "agent", "trace", "hot_reload"} {
		if receivedCategories[cat] == 0 {
			t.Errorf("expected real-time event for category %q, got counts=%v", cat, receivedCategories)
		}
	}

	// 7. Wire Interactive Action Providers and test HTTP Console & Subroutes
	hub.SetTimeTravelRecoverProvider(func(ctx context.Context, table, modelID string, targetTx uint64) (map[string]any, error) {
		return map[string]any{"id": modelID, "table": table, "restored_tx": targetTx, "status": "draft"}, nil
	})
	hub.SetOutboxReplayProvider(func(ctx context.Context, deliveryID string) (observe.OutboxInspectorRecord, error) {
		return observe.OutboxInspectorRecord{
			OutboxID:   "obx-1",
			DeliveryID: deliveryID,
			Topic:      "invoices.updated",
			Stage:      "replayed",
			Status:     "delivered",
			StatusCode: 200,
			Attempts:   4,
		}, nil
	})
	hub.SetAgentApprovalProvider(func(ctx context.Context, runID string, approved bool, reviewer, reason string) (observe.AgentInspectorRecord, error) {
		return observe.AgentInspectorRecord{
			RunID:       runID,
			GraphName:   "invoice-reconciler",
			Status:      "completed",
			FinalAnswer: "Approved by " + reviewer + ": " + reason,
		}, nil
	})

	handler := hub.Handler()

	// Console HTML
	consoleRec := httptest.NewRecorder()
	handler.ServeHTTP(consoleRec, httptest.NewRequest(http.MethodGet, "/_rawgo/inspector", nil))
	if consoleRec.Code != http.StatusOK || !strings.Contains(consoleRec.Body.String(), "RawGo Developer Inspector Console") || !strings.Contains(consoleRec.Body.String(), `id="rawgo-dev-toolbar"`) {
		t.Fatalf("unexpected console HTML response: status=%d", consoleRec.Code)
	}

	// Flamegraph SVG endpoint
	fgRec := httptest.NewRecorder()
	handler.ServeHTTP(fgRec, httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/flamegraph?trace_id=4bf92f3577b34da6a3ce929d0e0e4736", nil))
	if fgRec.Code != http.StatusOK || !strings.Contains(fgRec.Body.String(), "store.eloquent.update invoices") {
		t.Fatalf("unexpected flamegraph SVG response: status=%d body=%s", fgRec.Code, fgRec.Body.String())
	}

	// Interactive Time-Travel Recover endpoint
	recReq := httptest.NewRequest(http.MethodPost, "/_rawgo/inspector/timetravel/recover", strings.NewReader(`{"table":"invoices","model_id":"inv-101","target_tx":41}`))
	recRes := httptest.NewRecorder()
	handler.ServeHTTP(recRes, recReq)
	if recRes.Code != http.StatusOK || !strings.Contains(recRes.Body.String(), `"status":"draft"`) {
		t.Fatalf("unexpected timetravel recover response: status=%d body=%s", recRes.Code, recRes.Body.String())
	}

	// Interactive Outbox Replay endpoint
	repReq := httptest.NewRequest(http.MethodPost, "/_rawgo/inspector/outbox/replay", strings.NewReader(`{"delivery_id":"dlv-1"}`))
	repRes := httptest.NewRecorder()
	handler.ServeHTTP(repRes, repReq)
	if repRes.Code != http.StatusOK || !strings.Contains(repRes.Body.String(), `"status":"delivered"`) {
		t.Fatalf("unexpected outbox replay response: status=%d body=%s", repRes.Code, repRes.Body.String())
	}

	// Interactive Agent Approval endpoint
	appReq := httptest.NewRequest(http.MethodPost, "/_rawgo/inspector/agents/approve", strings.NewReader(`{"run_id":"run-77","approved":true,"reviewer":"alice","reason":"verified invoice"}`))
	appRes := httptest.NewRecorder()
	handler.ServeHTTP(appRes, appReq)
	if appRes.Code != http.StatusOK || !strings.Contains(appRes.Body.String(), "Approved by alice") {
		t.Fatalf("unexpected agent approval response: status=%d body=%s", appRes.Code, appRes.Body.String())
	}

	// ToolbarInjectionMiddleware
	pageHandler := hub.ToolbarInjectionMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><h1>Dashboard</h1></body></html>"))
	}))
	pageRes := httptest.NewRecorder()
	pageHandler.ServeHTTP(pageRes, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if !strings.Contains(pageRes.Body.String(), `id="rawgo-dev-toolbar"`) || !strings.HasSuffix(strings.TrimSpace(pageRes.Body.String()), "</body></html>") {
		t.Fatalf("expected ToolbarInjectionMiddleware to inject toolbar before </body>, got: %s", pageRes.Body.String())
	}

	// 8. Verify Automated Root-Cause Correlation (/rca), Runtime Probes (/probes), and Profiler Diffs (/profiler)
	hub.RecordProbeEvent(observe.InspectorProbeRecord{
		Probe:     "lock_contention",
		Point:     "tracepoint:sync.lock_contention",
		Symbol:    "store.(*DB).WithTx",
		TraceID:   "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:    "00f067aa0ba902b7",
		LatencyMs: 65.2,
		Error:     "lock contention threshold exceeded",
	})
	hub.RecordOTLPLog(observe.InspectorOTLPLogRecord{
		SeverityText: "ERROR",
		Body:         "invoice webhook delivery timeout",
		TraceID:      "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:       "00f067aa0ba902b7",
		ServiceName:  "billing-svc",
	})
	hub.RecordProfileDiff(observe.InspectorProfileDiffRecord{
		ProfileType:       "cpu",
		BaselineID:        "prof-cpu-1",
		CurrentID:         "prof-cpu-2",
		TotalDelta:        340,
		TopRegressedStack: "main;InvoiceController.Update;store.Update",
		TopRegressedDelta: 340,
		DiffFlamegraphSVG: "<svg><text>Differential Flamegraph</text></svg>",
	})

	rcaRec := httptest.NewRecorder()
	handler.ServeHTTP(rcaRec, httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/rca?trace_id=4bf92f3577b34da6a3ce929d0e0e4736", nil))
	if rcaRec.Code != http.StatusOK || !strings.Contains(rcaRec.Body.String(), `"top_suspect"`) || !strings.Contains(rcaRec.Body.String(), `"runtime_probe"`) {
		t.Fatalf("unexpected RCA response: status=%d body=%s", rcaRec.Code, rcaRec.Body.String())
	}
}

type failingAfterNWriter struct {
	limit int
	calls int
	buf   bytes.Buffer
}

func (w *failingAfterNWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls > w.limit {
		return 0, errors.New("simulated ENOSPC sink error")
	}
	return w.buf.Write(p)
}

func TestCircularLogRingWraparoundTruncationAndSinkFailureAccounting(t *testing.T) {
	fw := &failingAfterNWriter{limit: 4}
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:         fw,
		JSONFormat:     true,
		RingCapacity:   4,
		MaxRecordBytes: 120,
	})
	ctx := observe.WithCorrelationID(context.Background(), "corr-ring-test")
	bigPayload := strings.Repeat("A", 512)
	for i := 0; i < 10; i++ {
		logger.InfoContext(ctx, "msg-"+string(rune('0'+i)), slog.String("payload", bigPayload))
	}

	// Verify chronological wraparound order of last 4 entries (msg-6, msg-7, msg-8, msg-9)
	recent := logger.RecentEntries(4)
	if len(recent) != 4 {
		t.Fatalf("len(recent) = %d, want 4", len(recent))
	}
	wantMsgs := []string{"msg-6", "msg-7", "msg-8", "msg-9"}
	for i, want := range wantMsgs {
		if recent[i].Message != want {
			t.Fatalf("recent[%d].Message = %q, want %q", i, recent[i].Message, want)
		}
	}
	lastTwo := logger.RecentEntries(2)
	if len(lastTwo) != 2 || lastTwo[0].Message != "msg-8" || lastTwo[1].Message != "msg-9" {
		t.Fatalf("unexpected RecentEntries(2): %+v", lastTwo)
	}

	stats := logger.Stats()
	if stats.EmittedTotal != 10 {
		t.Errorf("EmittedTotal = %d, want 10", stats.EmittedTotal)
	}
	if stats.RingEvictedTotal != 6 {
		t.Errorf("RingEvictedTotal = %d, want 6", stats.RingEvictedTotal)
	}
	if stats.TruncatedRecordsTotal != 10 {
		t.Errorf("TruncatedRecordsTotal = %d, want 10", stats.TruncatedRecordsTotal)
	}
	if stats.WriteErrorsTotal != 6 {
		t.Errorf("WriteErrorsTotal = %d, want 6", stats.WriteErrorsTotal)
	}
	if !strings.Contains(fw.buf.String(), "...[truncated]") {
		t.Errorf("expected truncated marker in output: %s", fw.buf.String())
	}
}

func TestBoundedMetricsCardinalityAndHistogramPercentiles(t *testing.T) {
	reg := observe.NewBoundedMetricsRegistry(observe.MetricsOptions{MaxSeries: 5})
	reg.Counter("requests_a").Inc()
	reg.Counter("requests_b").Add(3)
	reg.Gauge("inflight").Set(7)
	h := reg.Histogram("latency_ms", 1, 5, 10, 50, 100)
	reg.Counter("requests_c").Inc()

	if reg.SeriesCount() != 5 {
		t.Fatalf("SeriesCount() = %d, want 5", reg.SeriesCount())
	}

	// Exceed MaxSeries with untrusted dynamic keys: must not panic and must cap SeriesCount at 5.
	for i := 0; i < 200; i++ {
		reg.Counter("untrusted_series_" + string(rune(i))).Inc()
		reg.Gauge("untrusted_gauge_" + string(rune(i))).Set(1)
		reg.Histogram("untrusted_hist_" + string(rune(i))).Observe(12.3)
	}
	if reg.SeriesCount() != 5 {
		t.Fatalf("SeriesCount() grew past MaxSeries=5: got %d", reg.SeriesCount())
	}
	if reg.OverflowSeriesTotal() != 600 {
		t.Fatalf("OverflowSeriesTotal() = %d, want 600", reg.OverflowSeriesTotal())
	}

	// Populate 1..100 into latency_ms and verify P50, P95, P99
	for v := 1; v <= 100; v++ {
		h.Observe(float64(v))
	}
	snap := reg.Snapshot()
	hs := snap.Histograms["latency_ms"]
	if hs.Count != 100 || hs.Min != 1 || hs.Max != 100 {
		t.Fatalf("unexpected histogram snapshot: %+v", hs)
	}
	if hs.P50 < 49.5 || hs.P50 > 51.5 {
		t.Errorf("P50 = %v, want ~50.5", hs.P50)
	}
	if hs.P95 < 94.0 || hs.P95 > 96.5 {
		t.Errorf("P95 = %v, want ~95.05", hs.P95)
	}
	if hs.P99 < 98.5 || hs.P99 > 100.0 {
		t.Errorf("P99 = %v, want ~99.01", hs.P99)
	}
	if snap.OverflowSeriesTotal != 600 {
		t.Errorf("Snapshot OverflowSeriesTotal = %d, want 600", snap.OverflowSeriesTotal)
	}

	prom := reg.PrometheusText()
	for _, want := range []string{
		"observe_metrics_overflow_series_total 600",
		`latency_ms_quantile{quantile="0.95"}`,
		`latency_ms_quantile{quantile="0.99"}`,
	} {
		if !strings.Contains(prom, want) {
			t.Errorf("PrometheusText missing %q:\n%s", want, prom)
		}
	}
}

func TestConcurrentHealthProbesLivenessReadinessAndGracefulDrain(t *testing.T) {
	hc := observe.NewHealthChecker(250 * time.Millisecond)
	hc.RegisterLiveness("watchdog", func(ctx context.Context) error {
		return nil
	})
	for i := 0; i < 6; i++ {
		name := "dep-" + string(rune('a'+i))
		hc.RegisterReadiness(name, func(ctx context.Context) error {
			time.Sleep(25 * time.Millisecond)
			return nil
		})
	}

	t0 := time.Now()
	rep, ok := hc.RunReadiness(context.Background())
	elapsed := time.Since(t0)
	if !ok || rep.Status != "ok" {
		t.Fatalf("expected healthy readiness, got ok=%v rep=%+v", ok, rep)
	}
	// Serial execution of 6 x 25ms would take >= 150ms; concurrent fan-out completes well under 120ms.
	if elapsed >= 125*time.Millisecond {
		t.Errorf("expected concurrent health execution < 125ms, took %v", elapsed)
	}

	// Activate draining: /readyz must return 503 "draining" while /livez stays 200 "ok".
	hc.SetDraining(true)
	if !hc.IsDraining() {
		t.Fatal("expected IsDraining() == true")
	}

	liveRec := httptest.NewRecorder()
	hc.LivenessHandler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("livez during drain returned %d, want 200: %s", liveRec.Code, liveRec.Body.String())
	}

	readyRec := httptest.NewRecorder()
	hc.ReadinessHandler().ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz during drain returned %d, want 503: %s", readyRec.Code, readyRec.Body.String())
	}
	var drainReport observe.HealthReport
	if err := json.Unmarshal(readyRec.Body.Bytes(), &drainReport); err != nil {
		t.Fatalf("decode drain report: %v", err)
	}
	if drainReport.Status != "draining" || !drainReport.Draining || drainReport.Components["lifecycle"] != "draining" {
		t.Fatalf("unexpected drain report: %+v", drainReport)
	}

	// Panicking probe must be isolated cleanly as "unhealthy" without crashing caller.
	hc.SetDraining(false)
	hc.RegisterReadiness("buggy-probe", func(ctx context.Context) error {
		panic("boom with secret://pass")
	})
	panicRec := httptest.NewRecorder()
	hc.ReadinessHandler().ServeHTTP(panicRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if panicRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("panicking probe status = %d, want 503", panicRec.Code)
	}
	if strings.Contains(panicRec.Body.String(), "secret://pass") {
		t.Fatalf("panicking probe leaked secret in body: %s", panicRec.Body.String())
	}
}

func BenchmarkObserveLoggerFullRing4096(b *testing.B) {
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:       bytes.NewBuffer(nil),
		JSONFormat:   true,
		RingCapacity: 4096,
	})
	// Discard sink for pure ring + redaction cost
	logger = observe.NewLogger(observe.LoggerOptions{
		JSONFormat:   true,
		RingCapacity: 4096,
	})
	ctx := observe.WithCorrelationID(context.Background(), "4bf92f3577b34da6a3ce929d0e0e4736")
	for i := 0; i < 4096; i++ {
		logger.InfoContext(ctx, "warmup", slog.String("user", "alice"), slog.String("api_token", "secret-123"))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		logger.InfoContext(ctx, "request handled", slog.String("user", "alice"), slog.String("api_token", "secret-123"))
	}
}

func TestInspectorHubRecordSpanLazyAndCycleSafety(t *testing.T) {
	hub := observe.NewInspectorHub(observe.InspectorConfig{
		ServiceName: "lazy-test",
		MaxTraces:   3,
	})
	now := time.Now().UTC()
	lazyRec := hub.RecordSpanLazy(observe.InspectorSpan{
		TraceID:      "lazy-trace-1",
		SpanID:       "span-root",
		Name:         "GET /health",
		StartTime:    now,
		DurationMs:   2.5,
		ParentSpanID: "span-root", // self-cycle safety check
	})
	if lazyRec.FlamegraphSVG != "" {
		t.Fatalf("expected lazy span without subscribers to defer SVG generation")
	}
	resolved, ok := hub.TraceByID("lazy-trace-1")
	if !ok || !strings.Contains(resolved.FlamegraphSVG, "<svg") || resolved.SpanCount != 1 {
		t.Fatalf("expected TraceByID to materialize SVG lazily, got ok=%v svgLen=%d spans=%d", ok, len(resolved.FlamegraphSVG), resolved.SpanCount)
	}

	// Verify ring eviction under RecordSpanLazy preserves MaxTraces=3.
	for i := 2; i <= 5; i++ {
		hub.RecordSpanLazy(observe.InspectorSpan{
			TraceID:    "lazy-trace-" + string(rune('0'+i)),
			SpanID:     "s1",
			Name:       "work",
			StartTime:  now,
			DurationMs: 1.0,
		})
	}
	snap := hub.Snapshot()
	if len(snap.Traces) != 3 {
		t.Fatalf("expected 3 bounded traces after eviction, got %d", len(snap.Traces))
	}
	for _, tr := range snap.Traces {
		if !strings.Contains(tr.FlamegraphSVG, "<svg") {
			t.Fatalf("expected Snapshot trace %q to contain rendered SVG", tr.TraceID)
		}
	}

	// Verify active subscribers receive rendered SVG immediately on RecordSpanLazy.
	cancel, ch := hub.Subscribe(4)
	defer cancel()
	subRec := hub.RecordSpanLazy(observe.InspectorSpan{
		TraceID:    "lazy-trace-sub",
		SpanID:     "sub-1",
		Name:       "POST /orders",
		StartTime:  now,
		DurationMs: 3.0,
	})
	if !strings.Contains(subRec.FlamegraphSVG, "<svg") {
		t.Fatalf("expected RecordSpanLazy with active subscriber to render SVG")
	}
	select {
	case ev := <-ch:
		if ev.Trace == nil || !strings.Contains(ev.Trace.FlamegraphSVG, "<svg") {
			t.Fatalf("expected broadcast trace event with SVG, got %+v", ev.Trace)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for subscriber trace event")
	}
}

func TestInspectorHubStoreOnlyUpdateConcurrentSnapshotNoRace(t *testing.T) {
	hub := observe.NewInspectorHub(observe.InspectorConfig{
		ServiceName: "race-check",
		MaxTraces:   16,
	})
	now := time.Now().UTC()
	hub.RecordSpanStoreOnly(observe.InspectorSpan{
		TraceID:    "trace-concurrent-1",
		SpanID:     "span-1",
		Name:       "GET /v1/items",
		StartTime:  now,
		DurationMs: 1.0,
	})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 250; i++ {
			hub.RecordSpanStoreOnly(observe.InspectorSpan{
				TraceID:    "trace-concurrent-1",
				SpanID:     "span-1",
				Name:       "GET /v1/items",
				StartTime:  now,
				DurationMs: float64(i + 1),
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 250; i++ {
			snap := hub.Snapshot()
			for _, tr := range snap.Traces {
				for _, sp := range tr.Spans {
					if sp.Name == "" || sp.DurationMs < 0 {
						t.Errorf("invalid span in concurrent snapshot: %+v", sp)
					}
				}
			}
		}
	}()
	wg.Wait()
}

func TestObserveHTTPMiddlewareRejectsMalformedContextCorrelationID(t *testing.T) {
	mw := observe.HTTPMiddleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cid := observe.CorrelationIDFromContext(r.Context())
		if strings.ContainsAny(cid, "\r\n\t ") || len(cid) > 64 {
			t.Errorf("malformed correlation ID propagated in context: %q", cid)
		}
		w.WriteHeader(http.StatusOK)
	}))

	for _, bad := range []string{"evil\r\nX-Injected: 1", strings.Repeat("x", 90), "has space"} {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req = req.WithContext(observe.WithCorrelationID(req.Context(), bad))
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		got := rec.Header().Get("X-Request-ID")
		if got == "" || got == bad || strings.ContainsAny(got, "\r\n\t ") || len(got) > 64 {
			t.Fatalf("expected sanitized generated X-Request-ID for malformed context input %q, got %q", bad, got)
		}
	}
}
