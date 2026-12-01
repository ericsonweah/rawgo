package monitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDimensionalMetricsCardinalityGuardAndRedaction(t *testing.T) {
	reg := NewMetricsRegistry(MetricsConfig{
		MaxSeriesPerMetric: 3,
		MaxTotalSeries:     10,
	})
	reg.RegisterHelp("http_requests_total", "Total HTTP requests processed")

	// 1. Sensitive label redaction
	c1 := reg.Counter("http_requests_total", Labels{
		"method":        "POST",
		"route":         "/login",
		"authorization": "Bearer secret-jwt-token",
	})
	c1.Add(5)
	if got := c1.Labels()["authorization"]; got != RedactedMask {
		t.Fatalf("expected authorization label to be redacted, got %q", got)
	}

	// 2. Cardinality protection: create 5 distinct label combinations when MaxSeriesPerMetric=3
	for i := 0; i < 5; i++ {
		reg.Counter("api_calls_total", Labels{"tenant": string(rune('a' + i))}).Inc()
	}
	if overflows := reg.CardinalityOverflowCount(); overflows < 2 {
		t.Fatalf("expected at least 2 cardinality overflows, got %d", overflows)
	}

	// 3. Histogram percentiles and Prometheus exposition
	h := reg.Histogram("db_query_duration_ms", Labels{"op": "select"}, 5, 10, 25, 50, 100)
	for _, sample := range []float64{2, 4, 6, 8, 10, 12, 18, 22, 45, 90} {
		h.Observe(sample)
	}
	hSnap := h.Snapshot()
	if hSnap.Count != 10 || hSnap.Min != 2 || hSnap.Max != 90 {
		t.Fatalf("unexpected histogram snapshot: %+v", hSnap)
	}
	if hSnap.P50 <= 0 || hSnap.P90 < hSnap.P50 || hSnap.P99 < hSnap.P90 {
		t.Fatalf("monotonic percentiles violated: P50=%v P90=%v P99=%v", hSnap.P50, hSnap.P90, hSnap.P99)
	}

	promText := reg.PrometheusText()
	if !strings.Contains(promText, "# HELP http_requests_total Total HTTP requests processed") ||
		!strings.Contains(promText, `authorization="[REDACTED]"`) ||
		!strings.Contains(promText, `__overflow__="true"`) ||
		!strings.Contains(promText, `db_query_duration_ms_bucket{op="select",le="25"}`) {
		t.Fatalf("unexpected Prometheus exposition:\n%s", promText)
	}
}

func TestTracingSamplingW3CPropagationAndSlogCorrelation(t *testing.T) {
	tracer := NewTracer(TracerConfig{
		Sampler:                AlwaysSample(),
		SlowOperationThreshold: 5 * time.Millisecond,
	})

	// Parse incoming W3C traceparent
	incomingHeader := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	parentTC, ok := ParseTraceparent(incomingHeader)
	if !ok || parentTC.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || parentTC.ParentSpanID != "00f067aa0ba902b7" {
		t.Fatalf("ParseTraceparent failed: %+v, ok=%v", parentTC, ok)
	}

	ctx := WithTraceContext(context.Background(), parentTC)
	ctx, span := tracer.StartSpan(ctx, "checkout.charge", SpanKindInternal, map[string]string{
		"api_key": "sk_live_secret_123",
		"vendor":  "stripe",
	})
	span.AddEvent("card.authorized", map[string]string{"token": "tok_secret"})
	time.Sleep(8 * time.Millisecond)
	snap := span.End()

	if snap.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || !snap.Slow {
		t.Fatalf("expected slow child span with preserved TraceID, got %+v", snap)
	}
	if snap.Attributes["api_key"] != RedactedMask || snap.Events[0].Attributes["token"] != RedactedMask {
		t.Fatalf("expected span attributes and events to redact secrets: %+v", snap)
	}
	if len(tracer.SlowSpans(10)) != 1 {
		t.Fatalf("expected 1 slow span recorded, got %d", len(tracer.SlowSpans(10)))
	}

	// Verify CorrelateSlogHandler injects trace_id and span_id and redacts secrets
	var logBuf bytes.Buffer
	logger := slog.New(CorrelateSlogHandler(slog.NewJSONHandler(&logBuf, nil)))
	logger.InfoContext(ctx, "payment processed", slog.String("password", "hunter2"))
	logOut := logBuf.String()
	if !strings.Contains(logOut, `"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"`) || !strings.Contains(logOut, RedactedMask) || strings.Contains(logOut, "hunter2") {
		t.Fatalf("unexpected correlated log output: %s", logOut)
	}
}

func TestRouteNormalizationAndAPMMiddleware(t *testing.T) {
	gotRoute := NormalizeRoutePath("/api/v1/users/987654/orders/550e8400-e29b-41d4-a716-446655440000/items/0123456789abcdef0123")
	wantRoute := "/api/v1/users/:id/orders/:uuid/items/:token"
	if gotRoute != wantRoute {
		t.Fatalf("NormalizeRoutePath = %q, want %q", gotRoute, wantRoute)
	}

	mon := New(Config{
		ServiceName: "orders-api",
		Environment: "test",
	})
	mon.SLOs.Register(SLODefinition{
		Name:               "orders_availability",
		TargetRatio:        0.99,
		LatencyThresholdMs: 1000,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/orders/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/fail") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	wrapped := mon.HTTPMiddleware(HTTPMiddlewareOptions{SLOName: "orders_availability"})(mux)

	// Send 2 successful requests with different numeric IDs and 1 failing 500 request
	for _, path := range []string{"/orders/101", "/orders/202", "/orders/303/fail"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, req)
		if rec.Header().Get("X-Request-ID") == "" || rec.Header().Get("traceparent") == "" {
			t.Fatalf("expected X-Request-ID and traceparent response headers")
		}
	}

	// Track a custom operation and a background job
	_ = mon.TrackOperation(context.Background(), "db", "insert_order", func(_ context.Context) error {
		return nil
	})
	_ = mon.TrackJob(context.Background(), "critical", "send_receipt", func(_ context.Context) error {
		return context.DeadlineExceeded
	})

	snap := mon.Snapshot(context.Background())
	if snap.Metrics.Counters["http_requests_total"] != 3 {
		t.Fatalf("expected http_requests_total=3, got %v", snap.Metrics.Counters["http_requests_total"])
	}
	if snap.Metrics.Counters["operations_total"] != 1 || snap.Metrics.Counters["jobs_processed_total"] != 1 {
		t.Fatalf("unexpected operation/job counters: %+v", snap.Metrics.Counters)
	}

	sloStatus, ok := mon.SLOs.Status("orders_availability")
	if !ok || sloStatus.TotalEvents != 3 || sloStatus.GoodEvents != 2 || sloStatus.BadEvents != 1 || !sloStatus.Breached {
		t.Fatalf("unexpected SLO status: %+v", sloStatus)
	}
}

func TestMultiTierHealthProbesDegradedAndSanitization(t *testing.T) {
	hm := NewHealthManager(50 * time.Millisecond)

	hm.RegisterProbe(ProbeConfig{
		Name:        "primary_db",
		Kind:        ProbeKindReadiness,
		Criticality: CriticalityRequired,
		Check: func(_ context.Context) error {
			return nil
		},
	})
	hm.RegisterProbe(ProbeConfig{
		Name:        "search_cache",
		Kind:        ProbeKindReadiness,
		Criticality: CriticalityDegraded,
		Check: func(_ context.Context) error {
			return errors.New("dial redis://:supersecret@10.0.0.5:6379: connection refused")
		},
	})

	// 1. Degraded optional dependency keeps service traffic-ready (ok=true, HTTP 200) while reporting StatusDegraded
	rep, ready := hm.Evaluate(context.Background(), ProbeKindReadiness, true)
	if !ready || rep.Status != StatusDegraded {
		t.Fatalf("expected ready=true and StatusDegraded, got ready=%v status=%s", ready, rep.Status)
	}
	if strings.Contains(rep.Components["search_cache"].Message, "supersecret") {
		t.Fatalf("expected probe error message to redact embedded URL credentials, got %q", rep.Components["search_cache"].Message)
	}

	// 2. Failing a required dependency transitions overall status to StatusUnhealthy (HTTP 503)
	hm.RegisterProbe(ProbeConfig{
		Name:        "primary_db",
		Kind:        ProbeKindReadiness,
		Criticality: CriticalityRequired,
		Check: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	})
	rec := httptest.NewRecorder()
	hm.Handler(ProbeKindReadiness, false).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected HTTP 503 when required probe times out, got %d", rec.Code)
	}
}

func TestAlertEngineForDurationCooldownAndResolution(t *testing.T) {
	ae := NewAlertEngine(64)
	now := time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)
	ae.nowFn = func() time.Time { return now }

	var highErrActive bool
	var firedCount, resolvedCount atomic.Int32

	ae.OnAlert(func(evt AlertEvent) {
		switch evt.State {
		case StateFiring:
			firedCount.Add(1)
		case StateResolved:
			resolvedCount.Add(1)
		}
	})

	ae.RegisterRule(AlertRule{
		Name:        "high_5xx_rate",
		Severity:    SeverityCritical,
		ForDuration: 10 * time.Second,
		Cooldown:    60 * time.Second,
		Condition: func(_ MonitorSnapshot) (bool, float64, string) {
			if highErrActive {
				return true, 0.15, "5xx error rate is 15%"
			}
			return false, 0.0, "5xx error rate normal"
		},
	})

	// Step 1: Condition triggers -> enters StatePending (does not fire yet because ForDuration=10s)
	highErrActive = true
	evts := ae.Evaluate(MonitorSnapshot{})
	if len(evts) != 0 || firedCount.Load() != 0 {
		t.Fatalf("expected rule to stay pending at t=0, got %+v", evts)
	}
	if active := ae.ActiveAlerts(); len(active) != 1 || active[0].State != StatePending {
		t.Fatalf("expected 1 pending alert, got %+v", active)
	}

	// Step 2: Advance 12s (>= ForDuration) -> transitions to StateFiring and emits 1 notification
	now = now.Add(12 * time.Second)
	evts = ae.Evaluate(MonitorSnapshot{})
	if len(evts) != 1 || evts[0].State != StateFiring || firedCount.Load() != 1 {
		t.Fatalf("expected alert to fire at t=12s, got %+v", evts)
	}

	// Step 3: Evaluate again 5s later (within 60s Cooldown) -> suppressed (no duplicate notification storm)
	now = now.Add(5 * time.Second)
	evts = ae.Evaluate(MonitorSnapshot{})
	if len(evts) != 0 || firedCount.Load() != 1 {
		t.Fatalf("expected cooldown suppression at t=17s, got %+v", evts)
	}

	// Step 4: Condition clears -> transitions to StateResolved and emits recovery event
	highErrActive = false
	now = now.Add(5 * time.Second)
	evts = ae.Evaluate(MonitorSnapshot{})
	if len(evts) != 1 || evts[0].State != StateResolved || resolvedCount.Load() != 1 {
		t.Fatalf("expected resolved event when condition clears, got %+v", evts)
	}
}

func TestExportersBackpressureProfilerAndDashboard(t *testing.T) {
	ctx := context.Background()
	secret := []byte("monitor-webhook-hmac-secret")
	var gotSig string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-RawGo-Monitor-Signature-256")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	webhookExp := &HTTPWebhookExporter{
		EndpointURL:   srv.URL,
		BearerToken:   "tok_monitor_1",
		SigningSecret: secret,
		Client:        srv.Client(),
	}

	mon := New(Config{
		ServiceName:     "billing-svc",
		Environment:     "staging",
		EnableProfiling: true,
		ProfilerAuthorizer: func(r *http.Request) bool {
			return r.Header.Get("X-Admin-Token") == "allow"
		},
		Exporter:        webhookExp,
		ExportQueueSize: 2,
	})

	// Test backpressure when ExportQueueSize=2 and background worker hasn't drained yet
	snap := mon.Snapshot(ctx)
	b1 := mon.EnqueueExport(TelemetryBatch{Service: "billing-svc", Timestamp: snap.Timestamp, Snapshot: snap})
	b2 := mon.EnqueueExport(TelemetryBatch{Service: "billing-svc", Timestamp: snap.Timestamp, Snapshot: snap})
	b3 := mon.EnqueueExport(TelemetryBatch{Service: "billing-svc", Timestamp: snap.Timestamp, Snapshot: snap})
	if !b1 || !b2 || b3 {
		t.Fatalf("expected queue size 2 to accept first 2 batches and drop 3rd: b1=%v b2=%v b3=%v", b1, b2, b3)
	}

	if err := mon.FlushExports(ctx); err != nil {
		t.Fatalf("FlushExports failed: %v", err)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(gotBody)
	if gotSig != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("webhook signature mismatch: got %q", gotSig)
	}

	// Test Profiler authorization & heap/goroutine capture
	unauthRec := httptest.NewRecorder()
	mon.Profiler.Handler().ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/debug/profile?type=goroutine", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthorized profiler request, got %d", unauthRec.Code)
	}

	authReq := httptest.NewRequest(http.MethodGet, "/debug/profile?type=goroutine", nil)
	authReq.Header.Set("X-Admin-Token", "allow")
	authRec := httptest.NewRecorder()
	mon.Profiler.Handler().ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK || !strings.Contains(authRec.Body.String(), "goroutine") {
		t.Fatalf("expected goroutine dump on authorized request, got code=%d", authRec.Code)
	}

	// Test Dashboard HTML & JSON endpoints
	dashHandler := mon.DashboardHandler(DashboardConfig{Title: "Billing Monitor"})
	htmlRec := httptest.NewRecorder()
	dashHandler.ServeHTTP(htmlRec, httptest.NewRequest(http.MethodGet, "/monitor", nil))
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "Billing Monitor") {
		t.Fatalf("unexpected dashboard HTML response: code=%d", htmlRec.Code)
	}

	jsonRec := httptest.NewRecorder()
	dashHandler.ServeHTTP(jsonRec, httptest.NewRequest(http.MethodGet, "/monitor?format=json", nil))
	if jsonRec.Code != http.StatusOK || !strings.Contains(jsonRec.Body.String(), `"service":"billing-svc"`) {
		t.Fatalf("unexpected dashboard JSON response: %s", jsonRec.Body.String())
	}

	// Verify explicit Start and Shutdown lifecycle
	if err := mon.Start(ctx); err != nil {
		t.Fatalf("mon.Start failed: %v", err)
	}
	if err := mon.Shutdown(ctx); err != nil {
		t.Fatalf("mon.Shutdown failed: %v", err)
	}
}

func TestGorillaTimeSeriesRingBufferEWMAZScoreHoltWintersAnomalyAndDeclarativeSLOBurnRateAlerts(t *testing.T) {
	// 1. Gorilla Bitstream Compression & Ring Buffer Round-Trip
	baseTS := int64(1700000000000)
	inputPts := make([]TSPoint, 200)
	for i := 0; i < len(inputPts); i++ {
		// Regular 10s interval with small jitter on some points and realistic float values
		jitter := int64(0)
		if i%17 == 0 {
			jitter = 25
		} else if i%31 == 0 {
			jitter = -300
		}
		val := 42.5
		if i%5 == 0 {
			val = 42.5 + float64(i%7)*0.125
		}
		inputPts[i] = TSPoint{
			Timestamp: baseTS + int64(i)*10000 + jitter,
			Value:     val,
		}
	}

	compressed, stats := CompressPoints(inputPts)
	if stats.PointCount != 200 {
		t.Fatalf("expected 200 points, got %d", stats.PointCount)
	}
	if stats.CompressionRatio <= 2.5 {
		t.Fatalf("expected Gorilla compression ratio > 2.5x, got %.2fx (uncomp=%d, comp=%d, bpp=%.2f)",
			stats.CompressionRatio, stats.UncompressedBytes, stats.CompressedBytes, stats.BitsPerPoint)
	}
	decoded, err := DecompressPoints(compressed)
	if err != nil {
		t.Fatalf("DecompressPoints failed: %v", err)
	}
	if len(decoded) != len(inputPts) {
		t.Fatalf("decoded length mismatch: got %d, want %d", len(decoded), len(inputPts))
	}
	for i := range inputPts {
		if decoded[i].Timestamp != inputPts[i].Timestamp || math.Float64bits(decoded[i].Value) != math.Float64bits(inputPts[i].Value) {
			t.Fatalf("point[%d] mismatch: got (%d, %v), want (%d, %v)",
				i, decoded[i].Timestamp, decoded[i].Value, inputPts[i].Timestamp, inputPts[i].Value)
		}
	}

	// Verify GorillaRingBuffer chunk rotation & eviction (maxChunks=3, chunkCapacity=10 -> max 30 points)
	rb := NewGorillaRingBuffer("cpu.usage", map[string]string{"host": "node-1"}, 3, 10)
	for i := 0; i < 45; i++ {
		rb.Append(baseTS+int64(i)*1000, float64(i))
	}
	rbPts := rb.AllPoints()
	if len(rbPts) != 25 { // 2 sealed chunks of 10 + 5 in head
		t.Fatalf("expected 25 retained points after ring rotation, got %d", len(rbPts))
	}
	if rbPts[0].Value != 20 || rbPts[len(rbPts)-1].Value != 44 {
		t.Fatalf("unexpected ring buffer range: first=%v last=%v", rbPts[0].Value, rbPts[len(rbPts)-1].Value)
	}

	// 2. Anomaly Detection: EWMA, Z-Score & Seasonal Holt-Winters
	mon := New(Config{ServiceName: "anomaly-svc", Environment: "production"})

	// Build a 48-point series with baseline ~50 and a sharp spike at index 47 (value = 280)
	for i := 0; i < 47; i++ {
		v := 50.0 + math.Sin(float64(i))*1.5
		mon.TimeSeries.Record("db.query_latency_ms", baseTS+int64(i)*1000, v, Labels{"shard": "primary"})
	}
	mon.TimeSeries.Record("db.query_latency_ms", baseTS+47*1000, 280.0, Labels{"shard": "primary"})

	ewmaRes := mon.TimeSeries.DetectSeriesAnomalies("db.query_latency_ms", AnomalyDetectorSpec{
		Algorithm:      AnomalyEWMA,
		Alpha:          0.2,
		ThresholdSigma: 3.5,
	}, Labels{"shard": "primary"})
	if len(ewmaRes) != 48 || !ewmaRes[47].IsAnomaly || ewmaRes[47].Direction != "spike" {
		t.Fatalf("expected EWMA spike anomaly at index 47, got %+v", ewmaRes[len(ewmaRes)-1])
	}

	zscoreRes := mon.TimeSeries.DetectSeriesAnomalies("db.query_latency_ms", AnomalyDetectorSpec{
		Algorithm:      AnomalyZScore,
		WindowSize:     20,
		ThresholdSigma: 3.5,
	}, Labels{"shard": "primary"})
	if len(zscoreRes) != 48 || !zscoreRes[47].IsAnomaly || zscoreRes[47].Direction != "spike" {
		t.Fatalf("expected Z-Score spike anomaly at index 47, got %+v", zscoreRes[len(zscoreRes)-1])
	}

	// Seasonal Holt-Winters: period L=12 with strong seasonal wave (amplitude 30) + linear trend
	seasonLen := 12
	for i := 0; i < 48; i++ {
		seasonal := 30.0 * math.Sin(2.0*math.Pi*float64(i%seasonLen)/float64(seasonLen))
		trend := 0.5 * float64(i)
		val := 100.0 + trend + seasonal
		if i == 47 {
			// Inject severe drop anomaly relative to seasonal expectation
			val -= 95.0
		}
		mon.TimeSeries.Record("traffic.rps", baseTS+int64(i)*60000, val)
	}
	hwRes := mon.TimeSeries.DetectSeriesAnomalies("traffic.rps", AnomalyDetectorSpec{
		Algorithm:      AnomalyHoltWinters,
		Alpha:          0.25,
		Beta:           0.05,
		Gamma:          0.25,
		SeasonLength:   seasonLen,
		ThresholdSigma: 3.0,
	})
	if len(hwRes) != 48 || !hwRes[47].IsAnomaly || hwRes[47].Direction != "drop" {
		t.Fatalf("expected seasonal Holt-Winters drop anomaly at index 47, got %+v", hwRes[len(hwRes)-1])
	}

	// 3. Declarative Threshold, Anomaly & Multi-Window SLO Burn-Rate Alert Rules
	mon.SLOs.Register(SLODefinition{
		Name:               "checkout_slo",
		TargetRatio:        0.99, // 1% error budget
		LatencyThresholdMs: 250.0,
	})
	now := time.Now().UTC()
	// Record 90 good events and 10 bad events within the last 5 minutes -> 10% bad ratio -> 10x burn rate
	for i := 0; i < 90; i++ {
		mon.SLOs.RecordEventAt("checkout_slo", now.Add(-2*time.Minute), true, 40.0)
	}
	for i := 0; i < 10; i++ {
		mon.SLOs.RecordEventAt("checkout_slo", now.Add(-1*time.Minute), false, 600.0)
	}

	if err := mon.RegisterDeclarativeRule(AlertRuleSpec{
		Name:              "CheckoutSLOFastBurn",
		Kind:              "slo_burn_rate",
		Severity:          SeverityCritical,
		SLOName:           "checkout_slo",
		BurnRateThreshold: 5.0,
		ShortWindow:       5 * time.Minute,
		LongWindow:        1 * time.Hour,
		RouteToNotifier:   true,
		NotifyChannels:    []string{"in_app", "realtime"},
		NotifyRecipients:  []string{"sre-oncall"},
		RouteToOutbox:     true,
		OutboxTopic:       "monitor.alert.slo_burn",
	}); err != nil {
		t.Fatalf("RegisterDeclarativeRule(CheckoutSLOFastBurn): %v", err)
	}

	if err := mon.RegisterDeclarativeRule(AlertRuleSpec{
		Name:            "TrafficSeasonalDrop",
		Kind:            "holt_winters",
		Severity:        SeverityWarning,
		Metric:          "traffic.rps",
		Anomaly:         &AnomalyDetectorSpec{Algorithm: AnomalyHoltWinters, SeasonLength: 12, ThresholdSigma: 3.0},
		RouteToNotifier: true,
		RouteToOutbox:   true,
	}); err != nil {
		t.Fatalf("RegisterDeclarativeRule(TrafficSeasonalDrop): %v", err)
	}

	if err := mon.RegisterDeclarativeRule(AlertRuleSpec{
		Name:            "DBLatencyThreshold",
		Kind:            "threshold",
		Severity:        SeverityCritical,
		Metric:          "db.query_latency_ms",
		Labels:          map[string]string{"shard": "primary"},
		Operator:        ">",
		Threshold:       200.0,
		RouteToNotifier: true,
		RouteToOutbox:   true,
	}); err != nil {
		t.Fatalf("RegisterDeclarativeRule(DBLatencyThreshold): %v", err)
	}

	snap := mon.Snapshot(context.Background())
	emitted := mon.Alerts.Evaluate(snap)
	if len(emitted) != 3 {
		t.Fatalf("expected all 3 declarative rules (threshold, holt_winters, slo_burn_rate) to fire, got %d: %+v", len(emitted), emitted)
	}
}

func TestMonitorHTTPMiddlewareSharedHeaderSliceNoRace(t *testing.T) {
	mon := New(Config{ServiceName: "mon-race"})
	mw := mon.HTTPMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	sharedTP := []string{"00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01"}[:1:1]
	sharedReqID := []string{"preset-req-id"}[:1:1]

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				rec := httptest.NewRecorder()
				rec.Header()["Traceparent"] = sharedTP
				rec.Header()["X-Request-Id"] = sharedReqID
				req := httptest.NewRequest(http.MethodGet, "/items/42", nil)
				mw.ServeHTTP(rec, req)
			}
		}()
	}
	wg.Wait()
	if sharedTP[0] != "00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01" {
		t.Fatalf("shared Traceparent header slice was mutated in place: %q", sharedTP[0])
	}
	if sharedReqID[0] != "preset-req-id" {
		t.Fatalf("shared X-Request-Id header slice was mutated in place: %q", sharedReqID[0])
	}
}
