package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func TestMVCResilienceIntegrationLifecycleOperationsAndHTTP(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "ResilienceMVCTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "resilience-mvc-test-secret-key-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	clk := resilience.NewFakeClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	clk.SetAutoAdvance(true)

	rCfg := resilience.DefaultRetryConfig("mvc-test-retry")
	rCfg.MaxAttempts = 3
	rCfg.BaseDelay = 10 * time.Millisecond
	rCfg.Jitter = resilience.JitterNone
	rCfg.Clock = clk

	cbCfg := resilience.DefaultCircuitBreakerConfig("mvc-test-cb")
	cbCfg.ConsecutiveFailureThreshold = 4
	cbCfg.Clock = clk

	bhCfg := resilience.DefaultBulkheadConfig("mvc-test-bh")
	bhCfg.MaxConcurrent = 8
	bhCfg.Clock = clk

	rlCfg := resilience.DefaultRateLimiterConfig("mvc-test-rl")
	rlCfg.Rate = 100
	rlCfg.Burst = 20
	rlCfg.Clock = clk

	app, err := New(Options{
		Config: cfg,
		ResilienceConfig: &ResilienceIntegrationConfig{
			RetryConfig:       &rCfg,
			BreakerConfig:     &cbCfg,
			BulkheadConfig:    &bhCfg,
			RateLimiterConfig: &rlCfg,
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Verify IntegratedPrimitives includes github.com/ericsonweah/rawgo/primitives/resilience
	found := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "resilience" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/resilience" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/resilience in IntegratedPrimitives()")
	}

	// 2. Subscribe to resilience telemetry events on app.Events
	var retryEvents atomic.Int32
	var uncertainEvents atomic.Int32
	app.Events.Subscribe("resilience.retry.scheduled", func(_ context.Context, _ event.Event) error {
		retryEvents.Add(1)
		return nil
	})
	app.Events.Subscribe("resilience.outcome.uncertain", func(_ context.Context, _ event.Event) error {
		uncertainEvents.Add(1)
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	// 3. Register and execute a reusable MVC operation through ExecuteResilientOperation
	var opCalls atomic.Int32
	app.RegisterOperation("catalog.sync", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		c := opCalls.Add(1)
		if c == 1 {
			return nil, resilience.MarkRetryable(errors.New("temporary dial error"), resilience.EffectNotStarted)
		}
		return map[string]any{"synced": input["sku"], "attempt": c}, nil
	})

	res, err := app.ExecuteResilientOperation(ctx, "catalog.sync", map[string]any{"sku": "SKU-77"}, resilience.WithReplayMode(resilience.ReplayIdempotent))
	if err != nil {
		t.Fatalf("ExecuteResilientOperation failed: %v", err)
	}
	resMap, ok := res.(map[string]any)
	if !ok || resMap["synced"] != "SKU-77" || opCalls.Load() != 2 {
		t.Fatalf("unexpected operation result: %+v (calls=%d)", res, opCalls.Load())
	}

	// 4. Verify uncertain outcome refusal through MVC ExecuteResilient
	errUncertain := app.ExecuteResilient(ctx, func(attemptCtx context.Context) error {
		resilience.RecordAttemptDispatched(attemptCtx, "reconcile order ord_505")
		return io.ErrUnexpectedEOF
	}, resilience.WithOperationName("order.charge"))
	if !errors.Is(errUncertain, resilience.ErrUncertainOutcome) || !errors.Is(errUncertain, resilience.ErrUnsafeReplay) {
		t.Fatalf("expected ErrUncertainOutcome and ErrUnsafeReplay, got %v", errUncertain)
	}

	// 5. Mount inspector endpoint and verify JSON snapshot
	app.MountResilienceInspector("/_resilience")
	req := httptest.NewRequest(http.MethodGet, "/_resilience/snapshot", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_resilience/snapshot, got %d", rec.Code)
	}
	var snap ResilienceInspectionReport
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal ResilienceInspectionReport: %v", err)
	}
	if snap.Pipeline.Retry == nil || snap.Pipeline.Retry.ExecutionsTotal < 2 || snap.Pipeline.Retry.UncertainOutcomesTotal != 1 {
		t.Fatalf("unexpected pipeline retry snapshot: %+v", snap.Pipeline.Retry)
	}
	if retryEvents.Load() < 1 || uncertainEvents.Load() != 1 {
		t.Fatalf("expected resilience events on app.Events: retry=%d uncertain=%d", retryEvents.Load(), uncertainEvents.Load())
	}
}

type mvcCDCOrder struct {
	ID           string    `json:"id" db:"primary,outbox=commerce.orders"`
	TenantID     string    `json:"tenant_id" db:"tenant_id,rls"`
	CustomerName string    `json:"customer_name" db:"required"`
	Status       string    `json:"status"`
	TotalCents   int       `json:"total_cents"`
	InternalNote string    `json:"internal_note,omitempty" db:"hidden"`
	CreatedAt    time.Time `json:"created_at" db:"auto_now_add"`
	UpdatedAt    time.Time `json:"updated_at" db:"auto_now"`
}

func (mvcCDCOrder) TableName() string {
	return "cdc_orders"
}

func TestMVCDeclarativeCDCOutboxWebhookFanOutCircuitBreakerAndDLQReplay(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "CDCOutboxMeshTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "cdc-outbox-webhook-mesh-secret-key-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := store.AutoMigrate[mvcCDCOrder](ctx, app.DB); err != nil {
		t.Fatalf("AutoMigrate mvcCDCOrder: %v", err)
	}

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	addr := app.UnifiedServer.Addr()

	// Stand up two webhook receiver servers:
	// 1. healthySrv: verifies HMAC-SHA256 + W3C traceparent and returns 200 OK
	// 2. flakySrv: returns 503 while failMode==1, then 200 OK when failMode==0
	var healthyHits atomic.Int32
	var flakyHits atomic.Int32
	var flakyFailMode atomic.Int32
	flakyFailMode.Store(1)

	var traceHeadersMu sync.Mutex
	var receivedTraceparents []string
	var receivedPayloads []map[string]any

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sig := r.Header.Get(resilience.HeaderWebhookSignature)
		if err := resilience.VerifyWebhookSignature(raw, sig, "healthy-hmac-secret", 5*time.Minute); err != nil {
			http.Error(w, "invalid signature: "+err.Error(), http.StatusUnauthorized)
			return
		}
		var bodyMap map[string]any
		_ = json.Unmarshal(raw, &bodyMap)
		traceHeadersMu.Lock()
		if tp := strings.TrimSpace(r.Header.Get("traceparent")); tp != "" {
			receivedTraceparents = append(receivedTraceparents, tp)
		}
		receivedPayloads = append(receivedPayloads, bodyMap)
		traceHeadersMu.Unlock()
		healthyHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"received":true}`))
	}))
	defer healthySrv.Close()

	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sig := r.Header.Get(resilience.HeaderWebhookSignature)
		if err := resilience.VerifyWebhookSignature(raw, sig, "flaky-hmac-secret", 5*time.Minute); err != nil {
			http.Error(w, "invalid signature: "+err.Error(), http.StatusUnauthorized)
			return
		}
		flakyHits.Add(1)
		if flakyFailMode.Load() == 1 {
			http.Error(w, `{"error":"partner gateway down"}`, http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"replayed_ok":true}`))
	}))
	defer flakySrv.Close()

	// 1. Register ep_healthy over HTTP POST /api/cdc/endpoints
	regHealthyBody, _ := json.Marshal(map[string]any{
		"id":           "ep_healthy",
		"name":         "Healthy Fulfillment Webhook",
		"url":          healthySrv.URL,
		"secret":       "healthy-hmac-secret",
		"patterns":     []string{"commerce.orders.*", "eloquent.cdc_orders.*"},
		"tenant_id":    "acme",
		"max_attempts": 2,
	})
	regReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/api/cdc/endpoints", bytes.NewReader(regHealthyBody))
	regReq.Header.Set("Content-Type", "application/json")
	regResp, err := http.DefaultClient.Do(regReq)
	if err != nil {
		t.Fatalf("POST /api/cdc/endpoints: %v", err)
	}
	_ = regResp.Body.Close()
	if regResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created from /api/cdc/endpoints, got %d", regResp.StatusCode)
	}

	// 2. Register ep_flaky over TCP Envelope v1 CDC.ENDPOINT.REGISTER
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer func() { _ = tcpClient.Close() }()

	var tcpRegRes map[string]any
	if _, err := tcpClient.CallJSON(ctx, "CDC.ENDPOINT.REGISTER", map[string]any{
		"id":           "ep_flaky",
		"name":         "Flaky ERP Webhook",
		"url":          flakySrv.URL,
		"secret":       "flaky-hmac-secret",
		"patterns":     []string{"commerce.orders.*"},
		"tenant_id":    "acme",
		"max_attempts": 2,
	}, &tcpRegRes); err != nil {
		t.Fatalf("TCP CDC.ENDPOINT.REGISTER failed: %v", err)
	}

	acmeCtx := store.WithTenant(ctx, "acme")

	// 3. Verify rolled-back Eloquent transaction does NOT persist outbox rows or fire webhooks!
	_ = app.DB.WithTx(acmeCtx, func(tx *store.Tx) error {
		aborted := mvcCDCOrder{
			ID:           "ord_aborted_99",
			CustomerName: "Rollback Buyer",
			Status:       "pending",
			TotalCents:   5000,
			InternalNote: "secret-note",
		}
		if err := store.ModelTx[mvcCDCOrder](tx).Create(acmeCtx, &aborted); err != nil {
			t.Fatalf("ModelTx Create in rollback tx: %v", err)
		}
		return errors.New("payment declined, abort tx")
	})
	if healthyHits.Load() != 0 || flakyHits.Load() != 0 {
		t.Fatalf("expected 0 webhook hits on rolled-back transaction, got healthy=%d flaky=%d", healthyHits.Load(), flakyHits.Load())
	}

	// 4. Commit Order #1 creation and Order #1 update:
	//    - Order #1 Create: ep_healthy succeeds (1 hit), ep_flaky retries twice (2 hits), trips its circuit breaker to BreakerOpen, and enters dead_letter.
	//    - Order #1 Update: ep_healthy succeeds (2nd hit), ep_flaky is immediately short-circuited by its open circuit breaker (still 2 hits) and enters dead_letter.
	ord1 := mvcCDCOrder{
		ID:           "ord_acme_101",
		CustomerName: "Ada Lovelace",
		Status:       "paid",
		TotalCents:   18500,
		InternalNote: "internal-audit-only",
	}
	if err := store.Model[mvcCDCOrder](app.DB).Create(acmeCtx, &ord1); err != nil {
		t.Fatalf("Create ord_acme_101: %v", err)
	}
	if state := app.Outbox.Mesh.BreakerState("ep_flaky"); state != resilience.BreakerOpen {
		t.Fatalf("expected ep_flaky circuit breaker to trip to BreakerOpen after 2 consecutive failures, got %s", state)
	}

	if _, err := store.Model[mvcCDCOrder](app.DB).Update(acmeCtx, "ord_acme_101", map[string]any{
		"status": "shipped",
	}); err != nil {
		t.Fatalf("Update ord_acme_101: %v", err)
	}

	if healthyHits.Load() != 2 {
		t.Fatalf("expected 2 webhook deliveries on ep_healthy, got %d", healthyHits.Load())
	}
	if flakyHits.Load() != 2 {
		t.Fatalf("expected ep_flaky open circuit breaker to short-circuit 2nd event (total 2 network hits), got %d", flakyHits.Load())
	}

	traceHeadersMu.Lock()
	if len(receivedTraceparents) != 2 || !strings.HasPrefix(receivedTraceparents[0], "00-") {
		t.Fatalf("expected W3C traceparent headers on outbound webhooks, got %+v", receivedTraceparents)
	}
	if modelMap, ok := receivedPayloads[0]["model"].(map[string]any); ok {
		if _, leaked := modelMap["internal_note"]; leaked {
			t.Fatalf("expected db:\"hidden\" field internal_note to be redacted from webhook payload, got %+v", modelMap)
		}
	}
	traceHeadersMu.Unlock()

	// 5. Inspect dead-letter queue over WebSocket (`cdc.dlq.list`)
	wsCli, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer func() { _ = wsCli.Close(rawunified.CloseNormalClosure, "bye") }()

	wsEnv, err := wsCli.Call(ctx, "cdc.dlq.list", map[string]any{
		"endpoint_id": "ep_flaky",
		"tenant_id":   "acme",
	})
	if err != nil {
		t.Fatalf("wsCli.Call cdc.dlq.list: %v", err)
	}
	var wsDLQPayload struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(wsEnv.Payload, &wsDLQPayload); err != nil {
		t.Fatalf("unmarshal ws cdc.dlq.list payload: %v", err)
	}
	if wsDLQPayload.Count != 2 {
		t.Fatalf("expected 2 dead-letter deliveries over WebSocket, got %+v", wsDLQPayload)
	}

	// 6. Recover flakySrv and replay all dead letters over TCP (`CDC.DLQ.REPLAY`)
	flakyFailMode.Store(0)
	var replayData struct {
		Replayed   int                                `json:"replayed"`
		Total      int                                `json:"total,omitempty"`
		Deliveries []resilience.WebhookDeliveryResult `json:"deliveries,omitempty"`
		Delivery   *resilience.WebhookDeliveryResult  `json:"delivery,omitempty"`
	}
	if _, err := tcpClient.CallJSON(ctx, "CDC.DLQ.REPLAY", map[string]any{
		"endpoint_id":   "ep_flaky",
		"reset_breaker": true,
	}, &replayData); err != nil {
		t.Fatalf("TCP CDC.DLQ.REPLAY failed: %v", err)
	}
	if replayData.Replayed != 2 {
		t.Fatalf("expected 2 replayed dead-letter deliveries, got %d", replayData.Replayed)
	}
	if flakyHits.Load() != 4 {
		t.Fatalf("expected 4 total hits on flakySrv after replaying 2 dead letters, got %d", flakyHits.Load())
	}

	// 7. Verify over UDP (`CDC.STATUS`) and HTTP (`GET /api/cdc/outbox?status=delivered`) that all outbox events are now delivered and DLQ is empty!
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = udpClient.Close() }()

	var statusStats struct {
		Enabled            bool          `json:"enabled"`
		OutboxCaptured     uint64        `json:"outbox_captured"`
		OutboxPending      int           `json:"outbox_pending"`
		OutboxDelivered    int           `json:"outbox_delivered"`
		OutboxDeadLetter   int           `json:"outbox_dead_letter"`
		WebhooksDelivered  uint64        `json:"webhooks_delivered"`
		WebhooksFailed     uint64        `json:"webhooks_failed"`
		DLQDeliveriesCount int           `json:"dlq_deliveries_count"`
		DLQReplayedTotal   uint64        `json:"dlq_replayed_total"`
		Endpoints          []interface{} `json:"endpoints"`
	}
	if _, err := udpClient.CallJSON(ctx, "CDC.STATUS", map[string]any{}, &statusStats); err != nil {
		t.Fatalf("UDP CDC.STATUS failed: %v", err)
	}
	if statusStats.OutboxDelivered != 2 || statusStats.OutboxDeadLetter != 0 || statusStats.DLQDeliveriesCount != 0 || statusStats.DLQReplayedTotal != 2 {
		t.Fatalf("unexpected CDC status after DLQ replay: %+v", statusStats)
	}
}
