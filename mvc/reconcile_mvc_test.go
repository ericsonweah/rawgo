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

	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/reconcile"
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
		if p.Name == "reconcile" && p.ModulePath == "rawgo.local/primitives/reconcile" {
			foundPrimitive = true
			break
		}
	}
	if !foundPrimitive {
		t.Fatalf("expected rawgo.local/primitives/reconcile in IntegratedPrimitives()")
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
	reqReset.Header.Set("Authorization", "Bearer test-bypass")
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
	reqResolve.Header.Set("Authorization", "Bearer test-bypass")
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
