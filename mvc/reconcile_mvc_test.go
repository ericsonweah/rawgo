package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func newReconcileTestApp(t *testing.T, customCfg *reconcile.Config) *App {
	t.Helper()
	cfg := config.New()
	cfg.Set("APP_NAME", "ReconcileTestApp")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{
		Config:          cfg,
		ReconcileConfig: customCfg,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	return app
}

func TestMVCReconcileIntegrationLifecycleOperationsAndHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	app := newReconcileTestApp(t, nil)

	// Verify reconcile is listed in IntegratedPrimitives()
	foundPrimitive := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "reconcile" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/reconcile" {
			foundPrimitive = true
			break
		}
	}
	if !foundPrimitive {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/reconcile in IntegratedPrimitives()")
	}

	if app.Reconcile == nil || app.ReconcileLedger == nil || app.ReconcileRouter == nil {
		t.Fatalf("expected app.Reconcile, app.ReconcileLedger, and app.ReconcileRouter to be initialized")
	}

	// Verify engine is not started before app.Start(ctx)
	if app.Reconcile.Stats().Running {
		t.Fatalf("expected app.Reconcile not to be running before app.Start(ctx)")
	}

	var eventCount atomic.Int32
	app.Events.Subscribe("reconcile.attempt.completed", func(_ context.Context, _ event.Event) error {
		eventCount.Add(1)
		return nil
	})

	var mu sync.Mutex
	desiredMap := map[reconcile.Key]string{}
	observedMap := map[reconcile.Key]string{}
	failPermanentKeys := map[reconcile.Key]bool{}
	uncertainKeys := map[reconcile.Key]bool{}

	app.RegisterReconciler("DatabaseCluster", func(ctx context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		mu.Lock()
		dRev := desiredMap[attempt.Key]
		oRev := observedMap[attempt.Key]
		failPerm := failPermanentKeys[attempt.Key]
		makeUncertain := uncertainKeys[attempt.Key]
		mu.Unlock()

		if dRev == "" {
			dRev = attempt.KnownDesiredRevision
		}
		if failPerm {
			return reconcile.PermanentError(
				errors.New("invalid database storage class"),
				reconcile.WithDesiredRevision(dRev),
			), nil
		}
		if makeUncertain {
			guard, err := attempt.BeginEffect(reconcile.EffectIntent{
				Step:            "provision_storage",
				Description:     "allocate primary volume",
				DesiredRevision: dRev,
			})
			if err != nil {
				return reconcile.Result{}, err
			}
			_ = guard.FailUncertain(errors.New("storage rpc timeout"))
			return reconcile.Result{}, errors.New("storage rpc timeout")
		}

		if oRev == dRev && oRev != "" {
			return reconcile.Converged(oRev,
				reconcile.WithDesiredRevision(dRev),
				reconcile.WithNote("database cluster converged via MVC"),
			), nil
		}

		mu.Lock()
		observedMap[attempt.Key] = dRev
		mu.Unlock()
		return reconcile.Progressed(0, "applied database cluster spec",
			reconcile.WithDesiredRevision(dRev),
		), nil
	})

	app.MountReconcileEndpoints("/api/reconcile")

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start failed: %v", err)
	}
	defer func() {
		if err := app.Shutdown(ctx); err != nil {
			t.Errorf("app.Shutdown failed: %v", err)
		}
	}()

	if !app.Reconcile.Stats().Running {
		t.Fatalf("expected app.Reconcile to be running after app.Start(ctx)")
	}

	// 1. Execute reusable business operation "reconcile.sync"
	dbKey := reconcile.NewKey("prod", "DatabaseCluster", "orders-db")
	mu.Lock()
	desiredMap[dbKey] = "rev-10"
	mu.Unlock()

	rawSum, err := app.ExecuteOperation(ctx, "reconcile.sync", map[string]any{
		"key":              dbKey.String(),
		"desired_revision": "rev-10",
		"incarnation":      "uid-orders-1",
		"reason":           "mvc_test_sync",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(reconcile.sync) failed: %v", err)
	}
	// First attempt returns Progressed(0), which immediately schedules the verification attempt;
	// wait for PhaseConverged via InspectKey.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, ok := app.Reconcile.InspectKey(dbKey)
		if ok && st.Phase == reconcile.PhaseConverged && st.ObservedRevision == "rev-10" {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	_ = rawSum

	st, ok := app.Reconcile.InspectKey(dbKey)
	if !ok || st.Phase != reconcile.PhaseConverged || st.ObservedRevision != "rev-10" {
		t.Fatalf("expected dbKey to converge to rev-10, got ok=%v status=%+v", ok, st)
	}

	if app.Metrics.Counter("rawgo_reconcile_triggers_total").Value() == 0 {
		t.Fatalf("expected rawgo_reconcile_triggers_total > 0")
	}
	if app.Metrics.Counter("rawgo_reconcile_converged_total").Value() == 0 {
		t.Fatalf("expected rawgo_reconcile_converged_total > 0")
	}
	if eventCount.Load() == 0 {
		t.Fatalf("expected reconcile.attempt.completed event on app.Events")
	}

	// 2. Test HTTP endpoints: GET /api/reconcile/inspect and GET /api/reconcile/stats
	reqInspect := httptest.NewRequest(http.MethodGet, "/api/reconcile/inspect?key="+dbKey.String(), nil)
	recInspect := httptest.NewRecorder()
	app.ServeHTTP(recInspect, reqInspect)
	if recInspect.Code != http.StatusOK {
		t.Fatalf("GET /api/reconcile/inspect status=%d body=%s", recInspect.Code, recInspect.Body.String())
	}
	var inspected KeyStatusResponse
	if err := json.Unmarshal(recInspect.Body.Bytes(), &inspected); err != nil {
		t.Fatalf("unmarshal inspect response: %v", err)
	}
	if inspected.Phase != string(reconcile.PhaseConverged) || inspected.ObservedRevision != "rev-10" {
		t.Fatalf("unexpected HTTP inspect response: %+v", inspected)
	}

	// 3. Test permanent failure + POST /api/reconcile/reset-failure recovery
	failKey := reconcile.NewKey("prod", "DatabaseCluster", "broken-db")
	mu.Lock()
	desiredMap[failKey] = "rev-bad"
	failPermanentKeys[failKey] = true
	mu.Unlock()

	_, err = app.ExecuteOperation(ctx, "reconcile.sync", map[string]any{
		"key":              failKey.String(),
		"desired_revision": "rev-bad",
	})
	if err != nil {
		t.Fatalf("reconcile.sync on failKey failed: %v", err)
	}
	failSt, _ := app.Reconcile.InspectKey(failKey)
	if failSt.Phase != reconcile.PhaseFailedPermanent {
		t.Fatalf("expected PhaseFailedPermanent, got %s", failSt.Phase)
	}

	mu.Lock()
	failPermanentKeys[failKey] = false
	desiredMap[failKey] = "rev-fixed"
	mu.Unlock()

	resetBody, _ := json.Marshal(map[string]any{
		"key":              failKey.String(),
		"desired_revision": "rev-fixed",
	})
	reqReset := httptest.NewRequest(http.MethodPost, "/api/reconcile/reset-failure", bytes.NewReader(resetBody))
	requesttest.AddCSRF(t, app.CSRF, reqReset)
	recReset := httptest.NewRecorder()
	app.ServeHTTP(recReset, reqReset)
	if recReset.Code != http.StatusOK {
		t.Fatalf("POST /api/reconcile/reset-failure status=%d body=%s", recReset.Code, recReset.Body.String())
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fst, ok := app.Reconcile.InspectKey(failKey); ok && fst.Phase == reconcile.PhaseConverged {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	failSt, _ = app.Reconcile.InspectKey(failKey)
	if failSt.Phase != reconcile.PhaseConverged || failSt.ObservedRevision != "rev-fixed" {
		t.Fatalf("expected failKey to converge to rev-fixed after reset-failure, got %+v", failSt)
	}

	// 4. Test uncertain external effect + POST /api/reconcile/resolve-uncertain
	uncKey := reconcile.NewKey("prod", "DatabaseCluster", "uncertain-db")
	mu.Lock()
	desiredMap[uncKey] = "rev-u1"
	uncertainKeys[uncKey] = true
	mu.Unlock()

	_, err = app.ExecuteOperation(ctx, "reconcile.sync", map[string]any{
		"key":              uncKey.String(),
		"desired_revision": "rev-u1",
	})
	if err != nil {
		t.Fatalf("reconcile.sync on uncKey failed: %v", err)
	}
	uncSt, _ := app.Reconcile.InspectKey(uncKey)
	if uncSt.Phase != reconcile.PhaseUncertain || uncSt.UncertainEffect == nil {
		t.Fatalf("expected PhaseUncertain with UncertainEffect, got %+v", uncSt)
	}

	mu.Lock()
	uncertainKeys[uncKey] = false
	observedMap[uncKey] = "rev-u1"
	mu.Unlock()

	resolveBody, _ := json.Marshal(map[string]any{
		"key":          uncKey.String(),
		"resolution":   string(reconcile.ResolutionConfirmedApplied),
		"external_ref": "vol-12345",
		"note":         "operator verified volume exists",
	})
	reqResolve := httptest.NewRequest(http.MethodPost, "/api/reconcile/resolve-uncertain", bytes.NewReader(resolveBody))
	requesttest.AddCSRF(t, app.CSRF, reqResolve)
	recResolve := httptest.NewRecorder()
	app.ServeHTTP(recResolve, reqResolve)
	if recResolve.Code != http.StatusOK {
		t.Fatalf("POST /api/reconcile/resolve-uncertain status=%d body=%s", recResolve.Code, recResolve.Body.String())
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ust, ok := app.Reconcile.InspectKey(uncKey); ok && ust.Phase == reconcile.PhaseConverged {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	uncSt, _ = app.Reconcile.InspectKey(uncKey)
	if uncSt.Phase != reconcile.PhaseConverged {
		t.Fatalf("expected uncKey to converge after resolve-uncertain, got %+v", uncSt)
	}

	// 5. Verify health check reports healthy
	_, healthy := app.Health.Run(ctx)
	if !healthy {
		t.Fatalf("expected healthy MVC app")
	}
}

type KeyStatusResponse struct {
	Phase            string `json:"phase"`
	DesiredRevision  string `json:"desired_revision"`
	ObservedRevision string `json:"observed_revision"`
}

type SagaTestOrder struct {
	ID       string    `db:"id,primary" json:"id"`
	TenantID string    `db:"tenant_id,rls" json:"tenant_id"`
	SKU      string    `db:"sku,required" json:"sku"`
	Status   string    `db:"status,required" json:"status"`
	Amount   int       `db:"amount,required" json:"amount"`
	Updated  time.Time `db:"updated_at" json:"updated_at"`
}

func (SagaTestOrder) TableName() string { return "saga_test_orders" }

func TestMVCDistributedSagaCompensatingTransactionsPivotSemanticsIdempotentKeysAndMultiprotocolReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg := config.New()
	cfg.Set("APP_NAME", "MVCSagaOrchestratorTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	if err := AutoMigrate[SagaTestOrder](ctx, app); err != nil {
		t.Fatalf("AutoMigrate SagaTestOrder: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	var (
		createOrderCalls    atomic.Int32
		reserveStockCalls   atomic.Int32
		capturePaymentCalls atomic.Int32
		shipOrderCalls      atomic.Int32

		failReserveStock atomic.Bool
		failShipOrder    atomic.Bool
	)

	sagaDef := reconcile.NewSaga("order_fulfillment_saga").
		WithDescription("Durable Eloquent order saga with compensating rollback, pivot payment capture, and post-pivot shipping").
		AddStep(reconcile.SagaStep{
			Name: "create_order",
			Forward: func(stepCtx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				createOrderCalls.Add(1)
				orderID := "ord_" + sc.GetString("ref")
				ord := &SagaTestOrder{
					ID:       orderID,
					TenantID: sc.TenantID,
					SKU:      sc.GetString("sku"),
					Status:   "pending",
					Amount:   sc.GetInt("amount"),
				}
				if err := Model[SagaTestOrder](app).ForTenant(sc.TenantID).Create(stepCtx, ord); err != nil {
					return nil, err
				}
				return map[string]any{"order_id": orderID}, nil
			},
			Compensate: func(stepCtx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				orderID := sc.GetString("order_id")
				if _, err := Model[SagaTestOrder](app).ForTenant(sc.TenantID).Update(stepCtx, orderID, map[string]any{
					"status": "canceled_by_saga",
				}); err != nil {
					return nil, err
				}
				return map[string]any{"order_status": "canceled_by_saga"}, nil
			},
		}).
		AddStep(reconcile.SagaStep{
			Name: "reserve_stock",
			Forward: func(stepCtx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				reserveStockCalls.Add(1)
				if failReserveStock.Load() {
					return nil, errors.New("warehouse out of stock")
				}
				orderID := sc.GetString("order_id")
				if _, err := Model[SagaTestOrder](app).ForTenant(sc.TenantID).Update(stepCtx, orderID, map[string]any{
					"status": "stock_reserved",
				}); err != nil {
					return nil, err
				}
				return map[string]any{"reservation_id": "rsv_" + orderID}, nil
			},
			Compensate: func(stepCtx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				orderID := sc.GetString("order_id")
				if _, err := Model[SagaTestOrder](app).ForTenant(sc.TenantID).Update(stepCtx, orderID, map[string]any{
					"status": "stock_released",
				}); err != nil {
					return nil, err
				}
				return map[string]any{"released": true}, nil
			},
		}).
		PivotStep("capture_payment", func(stepCtx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			capturePaymentCalls.Add(1)
			orderID := sc.GetString("order_id")
			if _, err := Model[SagaTestOrder](app).ForTenant(sc.TenantID).Update(stepCtx, orderID, map[string]any{
				"status": "paid_pivot_passed",
			}); err != nil {
				return nil, err
			}
			return map[string]any{"payment_capture_id": "cap_" + orderID}, nil
		}).
		PostPivotStep("ship_order", func(stepCtx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			shipOrderCalls.Add(1)
			if failShipOrder.Load() {
				return nil, errors.New("carrier API transient error")
			}
			orderID := sc.GetString("order_id")
			if _, err := Model[SagaTestOrder](app).ForTenant(sc.TenantID).Update(stepCtx, orderID, map[string]any{
				"status": "shipped",
			}); err != nil {
				return nil, err
			}
			return map[string]any{"tracking_code": "trk_" + orderID}, nil
		}, 1)

	if err := app.RegisterSaga(sagaDef); err != nil {
		t.Fatalf("RegisterSaga: %v", err)
	}

	addr := app.UnifiedServer.Addr()

	// 1. Execute happy-path saga over HTTP (`POST /api/sagas/execute`) under tenant-alpha
	execBody, _ := json.Marshal(map[string]any{
		"saga_id":   "saga_http_1",
		"saga_name": "order_fulfillment_saga",
		"input": map[string]any{
			"ref":    "1",
			"sku":    "GPU-H200",
			"amount": 4200,
		},
	})
	reqExec := httptest.NewRequest(http.MethodPost, "/api/sagas/execute", bytes.NewReader(execBody))
	reqExec.Header.Set("Content-Type", "application/json")
	reqExec.Header.Set("X-Tenant-ID", "tenant-alpha")
	// Simulate a tenant already authorized by the application boundary.
	reqExec = reqExec.WithContext(store.WithTenant(reqExec.Context(), "tenant-alpha"))
	recExec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, recExec, reqExec)
	if recExec.Code != http.StatusOK {
		t.Fatalf("POST /api/sagas/execute failed: code=%d body=%s", recExec.Code, recExec.Body.String())
	}
	var httpExec reconcile.SagaExecution
	if err := json.Unmarshal(recExec.Body.Bytes(), &httpExec); err != nil {
		t.Fatalf("unmarshal httpExec: %v", err)
	}
	if httpExec.Status != reconcile.SagaStatusCompleted || !httpExec.PivotPassed || httpExec.State["tracking_code"] != "trk_ord_1" {
		t.Fatalf("unexpected happy-path saga execution: %+v", httpExec)
	}

	// Verify cross-tenant RLS isolation on `GET /api/sagas/inspect`
	reqInspectBeta := httptest.NewRequest(http.MethodGet, "/api/sagas/inspect?saga_id=saga_http_1", nil)
	reqInspectBeta.Header.Set("X-Tenant-ID", "tenant-beta")
	// Simulate a tenant already authorized by the application boundary.
	reqInspectBeta = reqInspectBeta.WithContext(store.WithTenant(reqInspectBeta.Context(), "tenant-beta"))
	recInspectBeta := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, recInspectBeta, reqInspectBeta)
	if recInspectBeta.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when tenant-beta inspects tenant-alpha's saga, got %d (%s)", recInspectBeta.Code, recInspectBeta.Body.String())
	}

	// 2. Pre-pivot failure over WebSocket (`saga.execute`) -> automatic reverse-order compensation rolls back Eloquent order to "canceled_by_saga"
	failReserveStock.Store(true)
	wsCfg := rawunified.DefaultWSClientConfig()
	wsCli, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", wsCfg)
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer func() { _ = wsCli.Close(1000, "done") }()

	wsEnv, err := wsCli.Call(ctx, "saga.execute", map[string]any{
		"saga_id":   "saga_ws_rollback_2",
		"saga_name": "order_fulfillment_saga",
		"tenant_id": "tenant-alpha",
		"input": map[string]any{
			"ref":    "2",
			"sku":    "GPU-B200",
			"amount": 9500,
		},
	})
	if err != nil {
		t.Fatalf("wsCli.Call saga.execute: %v", err)
	}
	var wsExec reconcile.SagaExecution
	if err := json.Unmarshal(wsEnv.Payload, &wsExec); err != nil {
		t.Fatalf("unmarshal wsExec: %v", err)
	}
	if wsExec.Status != reconcile.SagaStatusCompensated {
		t.Fatalf("expected SagaStatusCompensated on pre-pivot failure, got %+v", wsExec)
	}
	// Verify Eloquent order `ord_2` was compensated in database to "canceled_by_saga"
	ord2, err := Model[SagaTestOrder](app).ForTenant("tenant-alpha").Find(ctx, "ord_2")
	if err != nil || ord2.Status != "canceled_by_saga" {
		t.Fatalf("expected ord_2 status=canceled_by_saga after reverse-order compensation, got %+v (err=%v)", ord2, err)
	}

	// 3. Post-pivot failure over TCP (`SAGA.EXECUTE`) -> refuses backward compensation (`ErrSagaPivotPassed`) -> Replay over UDP (`SAGA.REPLAY`) completes without re-running pre-pivot/pivot steps!
	failReserveStock.Store(false)
	failShipOrder.Store(true)
	beforeCreateCalls := createOrderCalls.Load()
	beforeCaptureCalls := capturePaymentCalls.Load()

	tcpCli, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient: %v", err)
	}
	defer func() { _ = tcpCli.Close() }()

	var tcpExec reconcile.SagaExecution
	if _, err := tcpCli.CallJSON(ctx, "SAGA.EXECUTE", map[string]any{
		"saga_id":   "saga_tcp_postpivot_3",
		"saga_name": "order_fulfillment_saga",
		"tenant_id": "tenant-alpha",
		"input": map[string]any{
			"ref":    "3",
			"sku":    "SERVER-RACK-1",
			"amount": 18000,
		},
	}, &tcpExec); err != nil {
		t.Fatalf("TCP SAGA.EXECUTE failed: %v", err)
	}
	if tcpExec.Status != reconcile.SagaStatusFailedPostPivot || !tcpExec.PivotPassed {
		t.Fatalf("expected SagaStatusFailedPostPivot with PivotPassed=true, got %+v", tcpExec)
	}

	// Verify backward compensation is rejected with 409 Conflict after pivot passed
	compBody, _ := json.Marshal(map[string]any{
		"saga_id":   "saga_tcp_postpivot_3",
		"tenant_id": "tenant-alpha",
		"reason":    "attempt illegal post-pivot rollback",
	})
	reqComp := httptest.NewRequest(http.MethodPost, "/api/sagas/compensate", bytes.NewReader(compBody))
	reqComp.Header.Set("Content-Type", "application/json")
	recComp := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, recComp, reqComp)
	if recComp.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when compensating post-pivot saga, got %d (%s)", recComp.Code, recComp.Body.String())
	}

	// Now recover shipping service and replay over UDP (`SAGA.REPLAY`)
	failShipOrder.Store(false)
	udpCli, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient: %v", err)
	}
	defer func() { _ = udpCli.Close() }()

	var udpReplayed reconcile.SagaExecution
	if _, err := udpCli.CallJSON(ctx, "SAGA.REPLAY", map[string]any{
		"saga_id":   "saga_tcp_postpivot_3",
		"tenant_id": "tenant-alpha",
	}, &udpReplayed); err != nil {
		t.Fatalf("UDP SAGA.REPLAY failed: %v", err)
	}
	if udpReplayed.Status != reconcile.SagaStatusCompleted || udpReplayed.State["tracking_code"] != "trk_ord_3" {
		t.Fatalf("expected SagaStatusCompleted with tracking_code=trk_ord_3 after UDP replay, got %+v", udpReplayed)
	}
	// Verify pre-pivot and pivot steps were NOT re-executed during post-pivot replay!
	if createOrderCalls.Load() != beforeCreateCalls+1 || capturePaymentCalls.Load() != beforeCaptureCalls+1 {
		t.Fatalf("expected pre-pivot and pivot steps to run only once across post-pivot replay, got createOrderDelta=%d capturePaymentDelta=%d",
			createOrderCalls.Load()-beforeCreateCalls, capturePaymentCalls.Load()-beforeCaptureCalls)
	}

	// Verify Eloquent order `ord_3` is now "shipped"
	ord3, err := Model[SagaTestOrder](app).ForTenant("tenant-alpha").Find(ctx, "ord_3")
	if err != nil || ord3.Status != "shipped" {
		t.Fatalf("expected ord_3 status=shipped after post-pivot replay, got %+v (err=%v)", ord3, err)
	}
}
