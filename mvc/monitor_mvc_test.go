package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestMVCMonitorIntegrationEndToEnd(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "MonitorMVCTest",
		"APP_ENV":    "testing",
		"APP_SECRET": "test-secret-for-monitor-mvc-integration-12345",
		"DATA_DIR":   t.TempDir(),
	}))

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(ctx context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Username: "admin-user", Roles: []string{"admin"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Register a parameterized MVC route and verify APM tracing + route normalization
	app.Router.Get("/api/projects/:id", func(w http.ResponseWriter, r *http.Request) {
		_ = app.TrackMonitoredOperation(r.Context(), "db", "SelectProject", func(opCtx context.Context) error {
			time.Sleep(1 * time.Millisecond)
			return nil
		})
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	req := httptest.NewRequest(http.MethodGet, "/api/projects/987654", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/projects/987654 status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") == "" || rec.Header().Get("traceparent") == "" {
		t.Fatalf("expected X-Request-ID and traceparent headers from Monitor APM middleware, got %v", rec.Header())
	}

	// 2. Verify /livez and /readyz probes
	for _, probePath := range []string{"/livez", "/readyz"} {
		pReq := httptest.NewRequest(http.MethodGet, probePath, nil)
		pRec := httptest.NewRecorder()
		app.Router.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (%s)", probePath, pRec.Code, pRec.Body.String())
		}
	}

	// 3. Verify /_monitor requires authentication, and succeeds with valid Bearer token
	unauthReq := httptest.NewRequest(http.MethodGet, "/_monitor", nil)
	unauthRec := httptest.NewRecorder()
	app.Router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusSeeOther && unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /_monitor status = %d, want redirect or 401", unauthRec.Code)
	}

	tok, err := app.TokenSigner.Sign("admin-1", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	dashReq := httptest.NewRequest(http.MethodGet, "/_monitor", nil)
	dashReq.Header.Set("Authorization", "Bearer "+tok)
	dashRec := httptest.NewRecorder()
	app.Router.ServeHTTP(dashRec, dashReq)
	if dashRec.Code != http.StatusOK || !strings.Contains(dashRec.Body.String(), "MonitorMVCTest") {
		t.Fatalf("authenticated /_monitor status = %d, body len = %d", dashRec.Code, dashRec.Body.Len())
	}

	// 4. Verify reusable operations ("monitor.snapshot", "monitor.health", "monitor.evaluate_alerts")
	snapAny, err := app.ExecuteOperation(ctx, "monitor.snapshot", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(monitor.snapshot): %v", err)
	}
	snap, ok := snapAny.(monitor.MonitorSnapshot)
	if !ok {
		t.Fatalf("expected MonitorSnapshot, got %T", snapAny)
	}
	if len(snap.RecentSpans) < 2 {
		t.Fatalf("expected at least 2 recorded spans (HTTP + db.SelectProject), got %d", len(snap.RecentSpans))
	}

	// 5. Verify Alert -> MVC Event Bus integration
	var alertEvents atomic.Int32
	app.Events.Subscribe("monitor.alert.firing", func(ctx context.Context, ev event.Event) error {
		alertEvents.Add(1)
		return nil
	})
	app.Monitor.Alerts.RegisterRule(monitor.AlertRule{
		Name:        "CustomThresholdAlert",
		Severity:    monitor.SeverityCritical,
		Description: "custom threshold breached",
		Condition: func(s monitor.MonitorSnapshot) (bool, float64, string) {
			return true, 99.9, "threshold 99.9 > 50"
		},
	})
	_, err = app.ExecuteOperation(ctx, "monitor.evaluate_alerts", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(monitor.evaluate_alerts): %v", err)
	}
	if alertEvents.Load() != 1 {
		t.Fatalf("expected 1 monitor.alert.firing event on MVC Event Bus, got %d", alertEvents.Load())
	}
}

func TestMVCGorillaTimeSeriesAnomalyDetectionDeclarativeSLOBurnRateAlertsAndAutoRoutingToNotifierAndOutbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "MonitorAnomalyAlertMesh",
		"APP_ENV":    "testing",
		"APP_SECRET": "test-secret-for-monitor-anomaly-alerts-12345",
		"DATA_DIR":   t.TempDir(),
	}))

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// Verify app.Notifier is wired and identical to app.Notifications
	if app.Notifier == nil || app.Notifier != app.Notifications {
		t.Fatalf("expected app.Notifier to be wired and alias app.Notifications")
	}

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(context.Background()) }()

	addr := app.UnifiedServer.Addr()
	baseURL := "http://" + addr
	wsLiveURL := "ws://" + addr + "/ws/live"
	wsUnifiedURL := "ws://" + addr + "/ws"

	// 1. Verify Telemetry Span -> TimeSeries ("telemetry.span.duration_ms") & SLO ("telemetry_span_slo") automatic bridge
	spanCtx, span := app.Telemetry.Start(ctx, "checkout.authorize",
		telemetry.WithTransport("http"),
		telemetry.WithOperation("POST /api/checkout"),
	)
	_ = spanCtx
	time.Sleep(1 * time.Millisecond)
	span.SetStatus(telemetry.StatusOK, "")
	span.End()

	tsStats, ok := app.Monitor.TimeSeries.Stats("telemetry.span.duration_ms")
	if !ok || tsStats.PointCount < 1 {
		t.Fatalf("expected telemetry.span.duration_ms series to be populated from app.Telemetry span completion, got ok=%v stats=%+v", ok, tsStats)
	}
	if app.Telemetry.SpanMetrics().TotalSpans < 1 {
		t.Fatalf("expected app.Telemetry.SpanMetrics().TotalSpans >= 1, got %d", app.Telemetry.SpanMetrics().TotalSpans)
	}

	// 2. Spin up HMAC-SHA256 webhook receiver to verify automatic Outbox routing from firing alerts
	var (
		webhookMu       sync.Mutex
		webhookPayloads []map[string]any
		webhookHeaders  []http.Header
	)
	webhookSecret := "whsec_monitor_alert_outbox_secret"
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		sig := r.Header.Get(resilience.HeaderWebhookSignature)
		if err := resilience.VerifyWebhookSignature(rawBody, sig, webhookSecret, 5*time.Minute); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.Unmarshal(rawBody, &body)
		webhookMu.Lock()
		webhookPayloads = append(webhookPayloads, body)
		webhookHeaders = append(webhookHeaders, r.Header.Clone())
		webhookMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"received":true}`))
	}))
	defer webhookSrv.Close()

	_, err = app.Outbox.RegisterEndpoint(ctx, resilience.WebhookEndpoint{
		ID:       "pagerduty-webhook",
		Name:     "PagerDuty Alert Receiver",
		URL:      webhookSrv.URL,
		Secret:   webhookSecret,
		Patterns: []string{"monitor.alert.*", "sre.alerts.*"},
		Active:   true,
	})
	if err != nil {
		t.Fatalf("Outbox.RegisterEndpoint: %v", err)
	}

	// 3. Connect a WebSocket client to /ws/live to receive real-time alert broadcasts
	liveWS, err := realtime.DialWebSocket(ctx, wsLiveURL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket /ws/live: %v", err)
	}
	defer func() { _ = liveWS.Close() }()

	liveAlertsCh := make(chan monitor.AlertEvent, 16)
	go func() {
		for {
			var env struct {
				Type    string `json:"type"`
				Payload struct {
					Event   string          `json:"event"`
					Payload json.RawMessage `json:"payload"`
				} `json:"payload"`
			}
			if rerr := liveWS.ReadJSON(&env); rerr != nil {
				return
			}
			if env.Type == "event" && strings.HasPrefix(env.Payload.Event, "monitor.alert.") {
				var alert monitor.AlertEvent
				if uerr := json.Unmarshal(env.Payload.Payload, &alert); uerr == nil {
					liveAlertsCh <- alert
				}
			}
		}
	}()

	// 4. Record seasonal time-series points over HTTP (/api/monitor/timeseries/record) with a spike at the end
	baseTS := time.Now().UTC().Add(-2 * time.Hour).UnixMilli()
	period := 12
	var pts []map[string]any
	for i := 0; i < 48; i++ {
		seasonal := 15.0 * math.Sin(2.0*math.Pi*float64(i)/float64(period))
		val := 100.0 + seasonal
		if i == 47 {
			val = 340.0 // extreme seasonal anomaly at latest point
		}
		pts = append(pts, map[string]any{
			"timestamp": baseTS + int64(i*60_000),
			"value":     val,
		})
	}
	recBody, _ := json.Marshal(map[string]any{
		"metric": "checkout.latency_ms",
		"labels": map[string]string{"service": "checkout"},
		"points": pts,
	})
	httpResp, err := http.Post(baseURL+"/api/monitor/timeseries/record", "application/json", bytes.NewReader(recBody))
	if err != nil {
		t.Fatalf("POST /api/monitor/timeseries/record: %v", err)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/monitor/timeseries/record status = %d", httpResp.StatusCode)
	}

	// 5. Run Holt-Winters, EWMA, and Z-Score anomaly detection over HTTP, WebSocket, and TCP
	for _, algo := range []string{"holt_winters", "ewma", "zscore"} {
		anomBody, _ := json.Marshal(map[string]any{
			"metric":        "checkout.latency_ms",
			"labels":        map[string]string{"service": "checkout"},
			"algorithm":     algo,
			"season_length": period,
			"threshold":     2.5,
		})
		aResp, err := http.Post(baseURL+"/api/monitor/anomaly/detect", "application/json", bytes.NewReader(anomBody))
		if err != nil {
			t.Fatalf("POST /api/monitor/anomaly/detect (%s): %v", algo, err)
		}
		var aOut map[string]any
		_ = json.NewDecoder(aResp.Body).Decode(&aOut)
		aResp.Body.Close()
		if int(aOut["anomaly_count"].(float64)) < 1 {
			t.Fatalf("expected anomaly_count >= 1 for algorithm %s, got %+v", algo, aOut)
		}
	}

	// Verify WebSocket monitor.timeseries.query
	wsClient, err := rawunified.DialWS(ctx, wsUnifiedURL, rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS /ws: %v", err)
	}
	defer func() { _ = wsClient.Close(rawunified.CloseNormalClosure, "done") }()

	wsEnv, err := wsClient.Call(ctx, "monitor.timeseries.query", map[string]any{
		"metric": "checkout.latency_ms",
		"labels": map[string]string{"service": "checkout"},
	})
	if err != nil {
		t.Fatalf("wsClient.Call monitor.timeseries.query: %v", err)
	}
	var wsQueryReply struct {
		Metric string            `json:"metric"`
		Points []monitor.TSPoint `json:"points"`
	}
	if err := json.Unmarshal(wsEnv.Payload, &wsQueryReply); err != nil || len(wsQueryReply.Points) != 48 {
		t.Fatalf("expected 48 Gorilla-decompressed points over WS, got len=%d err=%v", len(wsQueryReply.Points), err)
	}

	// Verify TCP MONITOR.TIMESERIES.QUERY
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer func() { _ = tcpClient.Close() }()

	var tcpQueryReply struct {
		Metric  string                  `json:"metric"`
		Points  []monitor.TSPoint       `json:"points"`
		Summary monitor.TSWindowSummary `json:"summary"`
	}
	if _, err := tcpClient.CallJSON(ctx, "MONITOR.TIMESERIES.QUERY", map[string]any{
		"metric": "checkout.latency_ms",
		"labels": map[string]string{"service": "checkout"},
	}, &tcpQueryReply); err != nil || len(tcpQueryReply.Points) != 48 {
		t.Fatalf("TCP MONITOR.TIMESERIES.QUERY failed: err=%v len=%d", err, len(tcpQueryReply.Points))
	}

	// 6. Register SLO and record multi-window burn-rate breach events
	app.Monitor.SLOs.Register(monitor.SLODefinition{
		Name:               "checkout_availability",
		TargetRatio:        0.99, // 1% error budget
		LatencyThresholdMs: 250,
	})
	now := time.Now().UTC()
	for i := 0; i < 80; i++ {
		app.Monitor.SLOs.RecordEventAt("checkout_availability", now.Add(-30*time.Minute), true, 40)
	}
	// Inject 20 errors in the last 2 minutes -> 20% error rate -> 20x burn rate (> 5x threshold)
	for i := 0; i < 20; i++ {
		app.Monitor.SLOs.RecordEventAt("checkout_availability", now.Add(-1*time.Minute), false, 900)
	}

	// Verify UDP MONITOR.SLO.STATUS
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = udpClient.Close() }()

	var udpSLOReply struct {
		Found    bool                      `json:"found"`
		SLO      monitor.SLOStatus         `json:"status"`
		BurnRate monitor.SLOBurnRateStatus `json:"burn_rate"`
	}
	if _, err := udpClient.CallJSON(ctx, "MONITOR.SLO.STATUS", map[string]any{
		"name": "checkout_availability",
	}, &udpSLOReply); err != nil || !udpSLOReply.Found {
		t.Fatalf("UDP MONITOR.SLO.STATUS failed: err=%v reply=%+v", err, udpSLOReply)
	}

	// 7. Register Declarative Rules (Holt-Winters Anomaly Rule + Multi-Window SLO Burn-Rate Rule)
	// with automatic routing into app.Notifier and app.Outbox webhooks
	err = app.Monitor.RegisterDeclarativeRule(monitor.AlertRuleSpec{
		Name:             "CheckoutSeasonalLatencyAnomaly",
		Kind:             "anomaly",
		Severity:         monitor.SeverityWarning,
		Description:      "Holt-Winters seasonal anomaly on checkout.latency_ms",
		Metric:           "checkout.latency_ms",
		Labels:           monitor.Labels{"service": "checkout"},
		Anomaly:          &monitor.AnomalyDetectorSpec{Algorithm: monitor.AnomalyHoltWinters, SeasonLength: period, ThresholdSigma: 2.5},
		RouteToNotifier:  true,
		NotifyRecipients: []string{"sre-oncall"},
		NotifyChannels:   []string{"in_app", "realtime"},
		RouteToOutbox:    true,
		OutboxTopic:      "sre.alerts.anomaly",
		Annotations:      map[string]string{"runbook": "https://runbooks.local/checkout-latency"},
	})
	if err != nil {
		t.Fatalf("RegisterDeclarativeRule(CheckoutSeasonalLatencyAnomaly): %v", err)
	}

	err = app.Monitor.RegisterDeclarativeRule(monitor.AlertRuleSpec{
		Name:              "CheckoutSLOFastBurn",
		Kind:              "slo_burn_rate",
		Severity:          monitor.SeverityCritical,
		Description:       "Multi-window fast burn rate on checkout_availability",
		SLOName:           "checkout_availability",
		BurnRateThreshold: 5.0,
		ShortWindow:       5 * time.Minute,
		LongWindow:        1 * time.Hour,
		RouteToNotifier:   true,
		NotifyRecipients:  []string{"sre-oncall"},
		NotifyChannels:    []string{"in_app", "realtime"},
		RouteToOutbox:     true,
		OutboxTopic:       "sre.alerts.slo_burn",
		Annotations:       map[string]string{"team": "checkout-sre"},
	})
	if err != nil {
		t.Fatalf("RegisterDeclarativeRule(CheckoutSLOFastBurn): %v", err)
	}

	// 8. Evaluate alerts via HTTP POST /api/monitor/alerts/evaluate
	evalResp, err := http.Post(baseURL+"/api/monitor/alerts/evaluate", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("POST /api/monitor/alerts/evaluate: %v", err)
	}
	evalResp.Body.Close()
	if evalResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/monitor/alerts/evaluate status = %d", evalResp.StatusCode)
	}

	// 9. Verify notifications were automatically routed into app.Notifier for recipient "sre-oncall"
	notifs := app.Notifier.ListForRecipient("sre-oncall", false)
	if len(notifs) < 2 {
		t.Fatalf("expected at least 2 notifications in app.Notifier for sre-oncall, got %d (%+v)", len(notifs), notifs)
	}

	// 10. Verify alerts were automatically routed into app.Outbox and delivered as signed HMAC-SHA256 webhooks with W3C traceparent
	webhookMu.Lock()
	whCount := len(webhookPayloads)
	whHdrs := append([]http.Header(nil), webhookHeaders...)
	webhookMu.Unlock()
	if whCount < 2 {
		t.Fatalf("expected at least 2 signed webhook deliveries from app.Outbox, got %d", whCount)
	}
	if whHdrs[0].Get("traceparent") == "" {
		t.Fatalf("expected W3C traceparent header on alert webhook delivery, got headers %v", whHdrs[0])
	}

	// Verify outbox events persisted in _rawgo_cdc_outbox
	outboxEvents, err := app.Outbox.OutboxEvents(ctx, "", "_rawgo_monitor_alerts", 10)
	if err != nil || len(outboxEvents) < 2 {
		t.Fatalf("expected >= 2 outbox events for _rawgo_monitor_alerts, got len=%d err=%v", len(outboxEvents), err)
	}

	// Verify live alert broadcast over /ws/live
	select {
	case liveEvt := <-liveAlertsCh:
		if !strings.HasPrefix(liveEvt.RuleName, "Checkout") {
			t.Fatalf("unexpected live alert RuleName over /ws/live: %+v", liveEvt)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for alert broadcast over /ws/live")
	}
}
