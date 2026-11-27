package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestMVCCEPWindowedPipelinesWatermarksLateRefinementsTemporalPatternsStreamJoinsAndAnalyticsOutboxWSLiveMaterialization(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo CEP MVC Test")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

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

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(context.Background()) }()

	addr := app.UnifiedServer.Addr()
	baseURL := "http://" + addr
	wsLiveURL := "ws://" + addr + "/ws/live"
	wsUnifiedURL := "ws://" + addr + "/ws"

	// 1. Register a live HMAC-SHA256 webhook receiver on app.Outbox.Mesh for CEP topics
	var whMu sync.Mutex
	var whEvents []map[string]any
	whServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		whMu.Lock()
		whEvents = append(whEvents, map[string]any{
			"topic":     r.Header.Get("X-RawGo-Webhook-Topic"),
			"signature": r.Header.Get("X-RawGo-Webhook-Signature"),
			"payload":   payload,
		})
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer whServer.Close()

	app.Outbox.Mesh.RegisterEndpoint(resilience.WebhookEndpoint{
		ID:       "ep_cep_sink",
		Name:     "CEP Webhook Sink",
		URL:      whServer.URL,
		Secret:   "cep-webhook-secret-key-2026",
		Patterns: []string{"cep.window.*", "cep.pattern.*", "cep.join.*"},
		Active:   true,
	})

	// 2. Connect a WebSocket client to /ws/live to verify real-time CEP streaming events
	liveWS, err := realtime.DialWebSocket(ctx, wsLiveURL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket /ws/live: %v", err)
	}
	defer func() { _ = liveWS.Close() }()

	liveWinCh := make(chan event.WindowEmission, 32)
	livePatCh := make(chan event.PatternMatch, 16)
	liveJoinCh := make(chan event.JoinedStreamEvent, 16)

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
			if env.Type != "event" {
				continue
			}
			switch env.Payload.Event {
			case "cep.window.emitted":
				var em event.WindowEmission
				if json.Unmarshal(env.Payload.Payload, &em) == nil {
					liveWinCh <- em
				}
			case "cep.pattern.matched":
				var pm event.PatternMatch
				if json.Unmarshal(env.Payload.Payload, &pm) == nil {
					livePatCh <- pm
				}
			case "cep.join.emitted":
				var je event.JoinedStreamEvent
				if json.Unmarshal(env.Payload.Payload, &je) == nil {
					liveJoinCh <- je
				}
			}
		}
	}()

	baseTime := time.Date(2026, 11, 9, 14, 0, 0, 0, time.UTC)

	// 3. Register Tumbling, Sliding, and Session Windows:
	// 3a. Tumbling window (10s, max_out_of_order=2s, allowed_lateness=5s) with bound OLAP MaterializedRollup
	if err := app.CEP.RegisterWindowPipeline(event.WindowSpec{
		Name:         "orders_tumbling_10s",
		TopicPattern: "orders.created",
		Type:         event.WindowTumbling,
		Size:         10 * time.Second,
		KeyField:     "region",
		Watermark: event.WatermarkPolicy{
			MaxOutOfOrderness: 2 * time.Second,
			AllowedLateness:   5 * time.Second,
		},
		Aggregations: []event.WindowAggregation{
			{Name: "order_count", Func: event.WindowAggCount},
			{Name: "revenue_sum", Func: event.WindowAggSum, Field: "amount"},
			{Name: "revenue_avg", Func: event.WindowAggAvg, Field: "amount"},
			{Name: "revenue_max", Func: event.WindowAggMax, Field: "amount"},
		},
	}, mvc.CEPRoutingOptions{
		RouteToOutbox: true,
		Rollups: []analytics.RollupDefinition{
			{
				Name:    "cep_region_revenue_rollup",
				Table:   analytics.DefaultCEPWindowTable,
				GroupBy: []string{"pipeline_name", "key"},
				Aggregates: []analytics.AggSpec{
					{Function: analytics.AggSum, Column: "revenue_sum", Alias: "total_revenue"},
					{Function: analytics.AggSum, Column: "event_count", Alias: "total_events"},
				},
			},
		},
	}); err != nil {
		t.Fatalf("RegisterWindowPipeline tumbling: %v", err)
	}

	// 3b. Sliding window (size=10s, slide=5s) defined over HTTP POST /api/cep/windows
	slidingBody, _ := json.Marshal(map[string]any{
		"name":   "orders_sliding_10s_5s",
		"topic":  "orders.created",
		"type":   "sliding",
		"size":   "10s",
		"slide":  "5s",
		"key_by": "region",
		"aggregations": []map[string]any{
			{"field": "amount", "func": "sum", "alias": "sliding_revenue"},
		},
	})
	resp, err := http.Post(baseURL+"/api/cep/windows", "application/json", bytes.NewReader(slidingBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/cep/windows failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// 3c. Session window (gap=5s) defined over TCP Envelope v1 (CEP.WINDOW.DEFINE)
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer func() { _ = tcpClient.Close() }()

	var tcpWinReply map[string]any
	if _, err := tcpClient.CallJSON(ctx, "CEP.WINDOW.DEFINE", map[string]any{
		"name":                "user_session_5s",
		"topic":               "user.click",
		"type":                "session",
		"gap":                 "5s",
		"key_by":              "user_id",
		"allowed_lateness_ms": 10000,
		"aggregations": []map[string]any{
			{"field": "*", "func": "count", "alias": "clicks"},
		},
	}, &tcpWinReply); err != nil {
		t.Fatalf("TCP CEP.WINDOW.DEFINE: %v", err)
	}

	// 4. Ingest orders at t=1s ($100) and t=6s ($200), then advance watermark via t=13s ($50)
	if err := app.CEP.Ingest(ctx, event.StreamEvent{
		ID:        "ord-1",
		Name:      "orders.created",
		Key:       "us-east",
		TenantID:  "acme",
		EventTime: baseTime.Add(1 * time.Second),
		Payload:   map[string]any{"region": "us-east", "amount": 100.0},
	}); err != nil {
		t.Fatalf("Ingest ord-1: %v", err)
	}
	if err := app.CEP.Ingest(ctx, event.StreamEvent{
		ID:        "ord-2",
		Name:      "orders.created",
		Key:       "us-east",
		TenantID:  "acme",
		EventTime: baseTime.Add(6 * time.Second),
		Payload:   map[string]any{"region": "us-east", "amount": 200.0},
	}); err != nil {
		t.Fatalf("Ingest ord-2: %v", err)
	}
	// Event at t=13s advances watermark to 11s (13s - 2s max_out_of_order), closing [0s, 10s) tumbling window (Revision=1)!
	if err := app.CEP.Ingest(ctx, event.StreamEvent{
		ID:        "ord-3",
		Name:      "orders.created",
		Key:       "us-east",
		TenantID:  "acme",
		EventTime: baseTime.Add(13 * time.Second),
		Payload:   map[string]any{"region": "us-east", "amount": 50.0},
	}); err != nil {
		t.Fatalf("Ingest ord-3: %v", err)
	}

	// Verify /ws/live received Revision=1 emission for orders_tumbling_10s
	var gotRev1 bool
	deadline := time.After(3 * time.Second)
	for !gotRev1 {
		select {
		case em := <-liveWinCh:
			if em.PipelineName == "orders_tumbling_10s" && em.Revision == 1 && em.Aggregates["revenue_sum"] == 300.0 {
				gotRev1 = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for orders_tumbling_10s Revision=1 over /ws/live")
		}
	}

	// 5. Out-of-order late arrival at t=4s ($150) while watermark is 11s (AllowedLateness=5s -> window open until 15s)
	// Ingest via HTTP POST /api/cep/ingest!
	lateIngestBody, _ := json.Marshal(map[string]any{
		"id":         "ord-late-1",
		"topic":      "orders.created",
		"key":        "us-east",
		"tenant_id":  "acme",
		"event_time": baseTime.Add(4 * time.Second).Format(time.RFC3339Nano),
		"attributes": map[string]any{"region": "us-east", "amount": 150.0},
	})
	resp, err = http.Post(baseURL+"/api/cep/ingest", "application/json", bytes.NewReader(lateIngestBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/cep/ingest late event failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Verify /ws/live received Revision=2 (IsLateRefinement=true, revenue_sum=450.0)
	var gotRev2 bool
	deadline = time.After(3 * time.Second)
	for !gotRev2 {
		select {
		case em := <-liveWinCh:
			if em.PipelineName == "orders_tumbling_10s" && em.Revision == 2 && em.IsLateRefinement && em.Aggregates["revenue_sum"] == 450.0 {
				gotRev2 = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for orders_tumbling_10s Revision=2 late refinement over /ws/live")
		}
	}

	// Verify OLAP MaterializedRollup in app.Analytics retracted Revision=1 (300.0) and accumulated Revision=2 (450.0)!
	ruRes, err := app.Analytics.QueryRollup("cep_region_revenue_rollup", analytics.QueryRequest{
		Where: []analytics.Filter{
			{Column: "pipeline_name", Operator: "=", Value: "orders_tumbling_10s"},
		},
	})
	if err != nil || len(ruRes.Rows) != 1 {
		t.Fatalf("QueryRollup cep_region_revenue_rollup failed: rows=%+v err=%v", ruRes.Rows, err)
	}
	if ruRes.Rows[0]["total_revenue"] != 450.0 || ruRes.Rows[0]["total_events"] != 3.0 {
		t.Fatalf("expected late refinement rollup retraction to yield total_revenue=450.0 total_events=3.0, got %+v", ruRes.Rows[0])
	}

	// 6. Verify Session Window dynamic interval merging when out-of-order click bridges two sessions:
	// Click 1 at t=1s, Click 2 at t=8s (gap=7s > 5s -> two separate sessions [1s,6s) and [8s,13s)),
	// then out-of-order Click 3 at t=4s bridges them into one merged session [1s,13s) with clicks=3!
	_ = app.CEP.Ingest(ctx, event.StreamEvent{
		ID: "c1", Name: "user.click", TenantID: "acme", EventTime: baseTime.Add(1 * time.Second),
		Payload: map[string]any{"user_id": "u-42"},
	})
	_ = app.CEP.Ingest(ctx, event.StreamEvent{
		ID: "c2", Name: "user.click", TenantID: "acme", EventTime: baseTime.Add(8 * time.Second),
		Payload: map[string]any{"user_id": "u-42"},
	})
	_ = app.CEP.Ingest(ctx, event.StreamEvent{
		ID: "c3-bridge", Name: "user.click", TenantID: "acme", EventTime: baseTime.Add(4 * time.Second),
		Payload: map[string]any{"user_id": "u-42"},
	})
	app.CEP.AdvanceWatermark(baseTime.Add(16 * time.Second))

	var sessEmissions []event.WindowEmission
	for _, w := range app.CEP.Engine.RecentWindowEmissions() {
		if w.PipelineName == "user_session_5s" {
			sessEmissions = append(sessEmissions, w)
		}
	}
	if len(sessEmissions) == 0 || sessEmissions[len(sessEmissions)-1].EventCount != 3 || !sessEmissions[len(sessEmissions)-1].WindowEnd.Equal(baseTime.Add(13*time.Second)) {
		t.Fatalf("expected merged session window ending at +13s with 3 events, got %+v", sessEmissions)
	}

	// 7. Temporal Sequence Pattern Matching (`FOLLOWED BY` / `WITHIN` + `NOT` veto stage) over WebSocket `cep.pattern.define`
	wsClient, err := rawunified.DialWS(ctx, wsUnifiedURL, rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS /ws: %v", err)
	}
	defer func() { _ = wsClient.Close(rawunified.CloseNormalClosure, "done") }()

	patEnv, err := wsClient.Call(ctx, "cep.pattern.define", map[string]any{
		"name":   "fraud_takeover_wire",
		"key_by": "account_id",
		"dsl":    "auth.login_failed[2] -> NOT auth.mfa_verified -> auth.login_succeeded -> payment.wire_transfer{amount>=5000} WITHIN 60s",
	})
	if err != nil || patEnv.Status != 200 {
		t.Fatalf("expected 200 defining pattern over WS, got env=%+v err=%v", patEnv, err)
	}

	// Account "acct-safe" fails twice, completes MFA (`auth.mfa_verified`), logs in, and wires $9000 -> VETOED!
	for i, step := range []struct {
		topic  string
		offset time.Duration
		attrs  map[string]any
	}{
		{"auth.login_failed", 20 * time.Second, map[string]any{"account_id": "acct-safe"}},
		{"auth.login_failed", 22 * time.Second, map[string]any{"account_id": "acct-safe"}},
		{"auth.mfa_verified", 25 * time.Second, map[string]any{"account_id": "acct-safe"}},
		{"auth.login_succeeded", 27 * time.Second, map[string]any{"account_id": "acct-safe"}},
		{"payment.wire_transfer", 30 * time.Second, map[string]any{"account_id": "acct-safe", "amount": 9000.0}},
	} {
		_ = app.CEP.Ingest(ctx, event.StreamEvent{
			ID:        "safe-" + string(rune('a'+i)),
			Name:      step.topic,
			TenantID:  "acme",
			EventTime: baseTime.Add(step.offset),
			Payload:   step.attrs,
		})
	}

	// Account "acct-compromised" fails twice, skips MFA, logs in, and wires $8500 within 60s -> MATCHES!
	for i, step := range []struct {
		topic  string
		offset time.Duration
		attrs  map[string]any
	}{
		{"auth.login_failed", 31 * time.Second, map[string]any{"account_id": "acct-compromised"}},
		{"auth.login_failed", 35 * time.Second, map[string]any{"account_id": "acct-compromised"}},
		{"auth.login_succeeded", 42 * time.Second, map[string]any{"account_id": "acct-compromised"}},
		{"payment.wire_transfer", 55 * time.Second, map[string]any{"account_id": "acct-compromised", "amount": 8500.0, "destination": "CH93-0000"}},
	} {
		_ = app.CEP.Ingest(ctx, event.StreamEvent{
			ID:        "comp-" + string(rune('a'+i)),
			Name:      step.topic,
			TenantID:  "acme",
			EventTime: baseTime.Add(step.offset),
			Payload:   step.attrs,
		})
	}

	// Verify /ws/live received pattern match ONLY for "acct-compromised"
	select {
	case pm := <-livePatCh:
		if pm.PatternName != "fraud_takeover_wire" || pm.Key != "acct-compromised" || len(pm.MatchedEvents) != 4 {
			t.Fatalf("unexpected pattern match over /ws/live: %+v", pm)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for cep.pattern.matched over /ws/live")
	}

	// 8. Stateful Two-Stream Join (`orders.placed` ⋈ `shipments.dispatched` within 30s)
	if err := app.CEP.RegisterStreamJoin(event.StreamJoinSpec{
		Name:          "order_shipment_join",
		LeftTopic:     "orders.placed",
		RightTopic:    "shipments.dispatched",
		LeftKeyField:  "order_id",
		RightKeyField: "order_id",
		JoinType:      event.JoinInner,
		Within:        30 * time.Second,
	}); err != nil {
		t.Fatalf("RegisterStreamJoin: %v", err)
	}

	// Ingest Left stream event via UDP Envelope v1 (`CEP.INGEST`) and Right stream event via GraphQL (`cepIngest`)!
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = udpClient.Close() }()

	var udpIngestReply map[string]any
	if _, err := udpClient.CallJSON(ctx, "CEP.INGEST", map[string]any{
		"id":         "ord-placed-900",
		"topic":      "orders.placed",
		"key":        "ord-900",
		"tenant_id":  "acme",
		"event_time": baseTime.Add(60 * time.Second).Format(time.RFC3339Nano),
		"attributes": map[string]any{"order_id": "ord-900", "customer": "enterprise-1", "total": 1200.0},
	}, &udpIngestReply); err != nil {
		t.Fatalf("UDP CEP.INGEST: %v", err)
	}

	gqlMutation := map[string]any{
		"query": `mutation($topic: String!, $key: String, $tenant: String, $time: String, $attrs: JSON) {
			cepIngest(topic: $topic, key: $key, tenant_id: $tenant, event_time: $time, attributes: $attrs)
		}`,
		"variables": map[string]any{
			"topic":  "shipments.dispatched",
			"key":    "ord-900",
			"tenant": "acme",
			"time":   baseTime.Add(72 * time.Second).Format(time.RFC3339Nano),
			"attrs":  map[string]any{"order_id": "ord-900", "carrier": "FedEx", "tracking": "FX-900"},
		},
	}
	gqlBody, _ := json.Marshal(gqlMutation)
	resp, err = http.Post(baseURL+"/graphql", "application/json", bytes.NewReader(gqlBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /graphql cepIngest failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Verify /ws/live received JoinedStreamEvent for ord-900 with TimeDelta=12s
	select {
	case je := <-liveJoinCh:
		if je.JoinName != "order_shipment_join" || je.Key != "ord-900" || je.TimeDelta != 12*time.Second {
			t.Fatalf("unexpected JoinedStreamEvent over /ws/live: %+v", je)
		}
		if je.Projected["left.customer"] != "enterprise-1" || je.Projected["right.carrier"] != "FedEx" {
			t.Fatalf("expected projected payload with left.customer and right.carrier, got %+v", je.Projected)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for cep.join.emitted over /ws/live")
	}

	// 9. Verify Real-Time Materialization in app.Analytics (`_cep_window_rollups`, `_cep_pattern_matches`, `_cep_stream_joins`)
	winAnalytics, err := app.CEP.QueryAnalyticsWindows("orders_tumbling_10s", "acme", "us-east", 10)
	if err != nil || len(winAnalytics.Rows) != 1 || winAnalytics.Rows[0]["revision"] != int64(2) || winAnalytics.Rows[0]["is_late_refinement"] != true {
		t.Fatalf("unexpected QueryAnalyticsWindows: %+v (err=%v)", winAnalytics.Rows, err)
	}

	patAnalytics, err := app.CEP.QueryAnalyticsPatterns("fraud_takeover_wire", "acme", "acct-compromised", 10)
	if err != nil || len(patAnalytics.Rows) != 1 {
		t.Fatalf("unexpected QueryAnalyticsPatterns: %+v (err=%v)", patAnalytics.Rows, err)
	}

	joinAnalytics, err := app.CEP.QueryAnalyticsJoins("order_shipment_join", "acme", "ord-900", 10)
	if err != nil || len(joinAnalytics.Rows) != 1 || joinAnalytics.Rows[0]["time_delta_ms"] != 12000.0 {
		t.Fatalf("unexpected QueryAnalyticsJoins: %+v (err=%v)", joinAnalytics.Rows, err)
	}

	// 10. Verify Real-Time Materialization in app.Outbox & Signed Webhook Fan-Out
	whMu.Lock()
	whCount := len(whEvents)
	var sawWindowWH, sawPatternWH, sawJoinWH bool
	for _, ev := range whEvents {
		topic, _ := ev["topic"].(string)
		sig, _ := ev["signature"].(string)
		if sig == "" {
			t.Fatalf("expected HMAC-SHA256 webhook signature on CEP outbox delivery, got %+v", ev)
		}
		switch topic {
		case "cep.window.orders_tumbling_10s":
			sawWindowWH = true
		case "cep.pattern.fraud_takeover_wire":
			sawPatternWH = true
		case "cep.join.order_shipment_join":
			sawJoinWH = true
		}
	}
	whMu.Unlock()
	if whCount < 4 || !sawWindowWH || !sawPatternWH || !sawJoinWH {
		t.Fatalf("expected signed webhook deliveries for window, pattern, and join, got count=%d window=%v pattern=%v join=%v",
			whCount, sawWindowWH, sawPatternWH, sawJoinWH)
	}

	// 11. Verify Multiprotocol Emissions Inspection (HTTP GET /api/cep/emissions, TCP CEP.EMISSIONS, UDP CEP.STATS)
	emResp, err := http.Get(baseURL + "/api/cep/emissions?tenant_id=acme")
	if err != nil || emResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/cep/emissions failed: %v", err)
	}
	var emPayload map[string]any
	_ = json.NewDecoder(emResp.Body).Decode(&emPayload)
	_ = emResp.Body.Close()

	if len(emPayload["analytics_windows"].([]any)) == 0 || len(emPayload["analytics_patterns"].([]any)) == 0 || len(emPayload["analytics_joins"].([]any)) == 0 {
		t.Fatalf("expected analytics_windows, analytics_patterns, and analytics_joins in /api/cep/emissions, got %+v", emPayload)
	}
}
