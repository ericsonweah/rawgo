package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func newIncrement15Config() *config.Config {
	cfg := config.New()
	cfg.Set("APP_NAME", "Increment15SystemsE2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "increment15-systems-secret-key-0123456789abcdef")
	return cfg
}

func TestIncrement15ManifestAndCoreVersions(t *testing.T) {
	all := IntegratedPrimitives()
	if len(all) != 616 {
		t.Fatalf("len(IntegratedPrimitives()) = %d, want 616", len(all))
	}
	wantV020 := map[string]string{
		"reconcile":  "v0.3.2",
		"resilience": "v0.2.1",
		"proxy":      "v0.2.1",
		"session":    "v0.2.0",
		"cache":      "v0.3.0",
		"scheduler":  "v0.2.1",
	}
	got := make(map[string]string, len(all))
	pastV010 := 0
	for _, p := range all {
		got[p.Name] = p.Version
		if p.Version != "v0.1.0" {
			pastV010++
		}
	}
	for name, want := range wantV020 {
		if got[name] != want {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", name, got[name], want)
		}
	}
	if pastV010 != 214 {
		t.Fatalf("pastV010 = %d, want 214", pastV010)
	}
}

func TestIncrement15WorkflowA_DurableSagaMerkleAndResilience(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	app, err := New(Options{Config: newIncrement15Config(), DataDir: dataDir})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := app.Reconcile.Start(ctx); err != nil {
		t.Fatalf("Reconcile.Start: %v", err)
	}
	defer func() { _, _ = app.Reconcile.Shutdown(context.Background()) }()

	var reconciledDrifted atomic.Int32
	app.RegisterReconciler("EndpointSlice", func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		reconciledDrifted.Add(1)
		return reconcile.Converged(attempt.KnownDesiredRevision), nil
	})

	desired := app.NewMerkleDriftTree(128)
	observed := app.NewMerkleDriftTree(128)
	for i := 0; i < 500; i++ {
		k := reconcile.NewKey("edge", "EndpointSlice", fmt.Sprintf("ep-%03d", i))
		spec := []byte(fmt.Sprintf(`{"port":8443,"i":%d}`, i))
		desired.Upsert(k, spec)
		if i == 19 || i == 204 || i == 499 {
			observed.Upsert(k, []byte(`{"port":80,"drifted":true}`))
		} else {
			observed.Upsert(k, spec)
		}
	}

	diff, triggered, err := app.TriggerReconcileMerkleDiff(ctx, desired, observed)
	if err != nil {
		t.Fatalf("TriggerReconcileMerkleDiff: %v", err)
	}
	if len(diff.DriftedKeys) != 3 || triggered != 3 {
		t.Fatalf("expected 3 drifted keys & 3 triggers, got diff=%d triggered=%d", len(diff.DriftedKeys), triggered)
	}
	deadline := time.Now().Add(2 * time.Second)
	for reconciledDrifted.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := reconciledDrifted.Load(); got != 3 {
		t.Fatalf("reconciledDrifted = %d, want 3", got)
	}

	// Durable WAL Saga + OracleInspector recovery
	walFile := filepath.Join(dataDir, "reconcile", "workflow_a.wal")
	coord, err := app.OpenDurableSagaCoordinator(reconcile.DurableSagaConfig{
		StoragePath: walFile,
	})
	if err != nil {
		t.Fatalf("OpenDurableSagaCoordinator: %v", err)
	}
	var ledgerHoldCompensated atomic.Int32
	var oracleConfirmedApplied atomic.Bool
	def := reconcile.DurableSagaDef{
		Name: "order.checkout",
		Steps: []reconcile.DurableSagaStep{
			{
				Name: "reserve_inventory",
				Action: func(_ context.Context, sc *reconcile.DurableStepContext) (map[string]any, error) {
					sc.Set("sku", "SKU-77")
					return map[string]any{"reserved": 1}, nil
				},
				Compensate: func(_ context.Context, _ *reconcile.DurableStepContext) (map[string]any, error) {
					ledgerHoldCompensated.Add(1)
					return map[string]any{"restocked": 1}, nil
				},
			},
			{
				Name: "capture_card",
				Action: func(_ context.Context, _ *reconcile.DurableStepContext) (map[string]any, error) {
					return nil, reconcile.ErrEffectUncertain
				},
				InspectExternal: func(_ context.Context, sc *reconcile.DurableStepContext) (reconcile.EffectResolution, error) {
					if oracleConfirmedApplied.Load() {
						sc.SetExternalRef("PSP-CAPTURE-881")
						return reconcile.ResolutionConfirmedApplied, nil
					}
					return reconcile.ResolutionConfirmedAbsent, nil
				},
			},
			{
				Name:       "emit_receipt",
				Idempotent: true,
				Action: func(_ context.Context, _ *reconcile.DurableStepContext) (map[string]any, error) {
					return map[string]any{"receipt": "RCP-881"}, nil
				},
			},
		},
	}
	if err := coord.RegisterSaga(def); err != nil {
		t.Fatalf("RegisterSaga: %v", err)
	}
	runQuarantined, _ := coord.Execute(ctx, "saga-uncertain-apply", "order.checkout", nil)
	if runQuarantined.Status != reconcile.SagaStatusQuarantinedUncertain {
		t.Fatalf("expected quarantined_uncertain, got %s", runQuarantined.Status)
	}
	_ = coord.Close()

	// Reopen WAL, have Oracle confirm capture applied -> saga resumes forward to emit_receipt!
	oracleConfirmedApplied.Store(true)
	coordReopened, err := app.OpenDurableSagaCoordinator(reconcile.DurableSagaConfig{
		StoragePath: walFile,
	})
	if err != nil {
		t.Fatalf("reopen OpenDurableSagaCoordinator: %v", err)
	}
	defer func() { _ = coordReopened.Close() }()
	_ = coordReopened.RegisterSaga(def)
	rep, err := coordReopened.SweepUncertainSagas(ctx)
	if err != nil {
		t.Fatalf("SweepUncertainSagas: %v", err)
	}
	if len(rep.CompletedSagas) != 1 || ledgerHoldCompensated.Load() != 0 {
		t.Fatalf("unexpected sweep report: %+v compensated=%d", rep, ledgerHoldCompensated.Load())
	}

	// Resilience v0.2.0: AdaptiveThrottle + AIMDBulkhead + ExecuteHedged[T]
	atCfg := resilience.DefaultAdaptiveThrottleConfig("mvc-e2e-throttle")
	atCfg.MinRequests = 8
	atCfg.Seed = 7
	throttle, err := app.NewAdaptiveThrottle(atCfg)
	if err != nil {
		t.Fatalf("NewAdaptiveThrottle: %v", err)
	}
	for i := 0; i < 32; i++ {
		_ = throttle.Execute(ctx, func(context.Context) error {
			return context.DeadlineExceeded
		})
	}
	if throttle.Snapshot().TotalLocalRejects == 0 {
		t.Fatalf("expected AdaptiveThrottle local rejects > 0: %+v", throttle.Snapshot())
	}

	aimdCfg := resilience.DefaultAIMDBulkheadConfig("mvc-e2e-aimd")
	aimdCfg.InitialLimit = 8
	aimdCfg.MinLimit = 2
	aimdCfg.MaxLimit = 16
	aimd, err := app.NewAIMDBulkhead(aimdCfg)
	if err != nil {
		t.Fatalf("NewAIMDBulkhead: %v", err)
	}
	_ = aimd.Execute(ctx, func(context.Context) error { return context.DeadlineExceeded })
	if aimd.CurrentLimit() >= 8 {
		t.Fatalf("expected AIMDBulkhead limit decrease on timeout, got %d", aimd.CurrentLimit())
	}

	// Non-idempotent ReplayNever must NEVER launch speculative leg 2
	var mutatingCalls atomic.Int32
	resVal, err := ExecuteHedged(app, ctx, resilience.HedgedCallConfig{
		Operation:  "payment.charge",
		ReplayMode: resilience.ReplayNever,
		HedgeDelay: 2 * time.Millisecond,
	}, func(_ context.Context, leg int) (string, error) {
		mutatingCalls.Add(1)
		time.Sleep(10 * time.Millisecond)
		return fmt.Sprintf("leg-%d", leg), nil
	})
	if err != nil || resVal != "leg-1" || mutatingCalls.Load() != 1 {
		t.Fatalf("ReplayNever hedged call violated safety: res=%q calls=%d err=%v", resVal, mutatingCalls.Load(), err)
	}
}

func TestIncrement15WorkflowB_ProxyMaglevShadowAndSessionEpochFleet(t *testing.T) {
	ctx := context.Background()
	app, err := New(Options{Config: newIncrement15Config(), DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Maglev O(1) minimal disruption check
	fullTable, err := app.BuildMaglevTable([]proxy.MaglevBackend{
		{ID: "up-1", Weight: 1},
		{ID: "up-2", Weight: 1},
		{ID: "up-3", Weight: 1},
		{ID: "up-4", Weight: 1},
	}, 4099)
	if err != nil {
		t.Fatalf("BuildMaglevTable: %v", err)
	}
	reducedTable, err := app.BuildMaglevTable([]proxy.MaglevBackend{
		{ID: "up-1", Weight: 1},
		{ID: "up-2", Weight: 1},
		{ID: "up-3", Weight: 1},
	}, 4099)
	if err != nil {
		t.Fatalf("BuildMaglevTable reduced: %v", err)
	}
	remapped := 0
	for i := 0; i < 1000; i++ {
		key := fmt.Sprintf("session-key-%d", i)
		b1, _ := fullTable.Lookup(key)
		b2, _ := reducedTable.Lookup(key)
		if b1 != "up-4" && b1 != b2 {
			remapped++
		}
	}
	if remapped > 80 {
		t.Fatalf("Maglev disrupted %d/1000 surviving keys (want <= 80)", remapped)
	}

	// 2. ShadowMirror non-blocking fire-and-forget + credential redaction
	shadowReceived := make(chan string, 4)
	shadowAuthHdr := make(chan string, 4)
	shadowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		shadowAuthHdr <- r.Header.Get("Authorization")
		shadowReceived <- string(raw)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer shadowSrv.Close()

	pol := proxy.DefaultDestinationPolicy()
	pol.AllowLoopback = true
	pol.AllowPrivateNetworks = true
	pol.AllowAnyPort = true
	pol.AllowedHosts = []string{"127.0.0.1", "localhost"}

	sm, err := app.NewProxyShadowMirror(proxy.ShadowMirrorConfig{
		TargetURL:         shadowSrv.URL,
		SampleRateBps:     10000,
		RedactCredentials: true,
		QueueSize:         16,
		Workers:           2,
		DestinationPolicy: &pol,
	})
	if err != nil {
		t.Fatalf("NewProxyShadowMirror: %v", err)
	}
	sm.Start()
	defer func() { _ = sm.Shutdown(ctx) }()

	primaryHandler := sm.WrapHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("PRIMARY:" + string(body)))
	}))
	req := httptest.NewRequest(http.MethodPost, "http://example.local/orders", strings.NewReader(`{"sku":"ABC"}`))
	req.Header.Set("Authorization", "Bearer top-secret-token")
	rec := httptest.NewRecorder()
	primaryHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != `PRIMARY:{"sku":"ABC"}` {
		t.Fatalf("primary response corrupted: code=%d body=%q", rec.Code, rec.Body.String())
	}
	select {
	case gotBody := <-shadowReceived:
		if gotBody != `{"sku":"ABC"}` {
			t.Fatalf("shadow body = %q, want {\"sku\":\"ABC\"}", gotBody)
		}
		if gotAuth := <-shadowAuthHdr; gotAuth != "" {
			t.Fatalf("expected redacted Authorization header on shadow request, got %q", gotAuth)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async ShadowMirror request")
	}

	// 3. Session v0.2.0: SecurityEpoch O(1) fleet invalidation preserving current session on password rotation
	app.Router.Post("/auth/login-test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dev := r.URL.Query().Get("device")
		sess, err := app.LoginSession(r, "alice-42", dev)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sid": sess.ID(), "epoch": sess.SecurityEpoch()})
	}))
	app.Router.Post("/auth/rotate-password", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ep, err := app.RotatePasswordAndPreserveSession(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"epoch": ep})
	}))
	app.Router.Get("/auth/whoami", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess := app.Session(r)
		if sess == nil || sess.UserID() == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(sess.UserID()))
	}))

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	loginDevice := func(devName, ua string) []*http.Cookie {
		r, _ := http.NewRequest(http.MethodPost, ts.URL+"/auth/login-test?device="+devName, nil)
		r.Header.Set("User-Agent", ua)
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		requesttest.AddCSRF(t, app.CSRF, r)
		resp, err := ts.Client().Do(r)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("login %s: status=%v err=%v", devName, resp, err)
		}
		_ = resp.Body.Close()
		return resp.Cookies()
	}

	laptopCookies := loginDevice("MacBookPro", "Mozilla/5.0 (Macintosh; Intel Mac OS X) Chrome/130.0")
	phoneCookies := loginDevice("iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0) Safari/605.1")

	// Rotate password on laptop -> bumps epoch to 1, preserves laptop, revokes phone in O(1)!
	rotReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/auth/rotate-password", nil)
	rotReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, rotReq)
	for _, c := range laptopCookies {
		rotReq.AddCookie(c)
	}
	rotResp, err := ts.Client().Do(rotReq)
	if err != nil || rotResp.StatusCode != http.StatusOK {
		t.Fatalf("rotate-password status=%v err=%v", rotResp, err)
	}
	rotatedLaptopCookies := rotResp.Cookies()
	_ = rotResp.Body.Close()
	if len(rotatedLaptopCookies) == 0 {
		rotatedLaptopCookies = laptopCookies
	}

	// Phone session must now be unauthenticated because its SecurityEpoch (0) < user epoch (1)
	phoneCheck, _ := http.NewRequest(http.MethodGet, ts.URL+"/auth/whoami", nil)
	for _, c := range phoneCookies {
		phoneCheck.AddCookie(c)
	}
	phoneResp, err := ts.Client().Do(phoneCheck)
	if err != nil {
		t.Fatalf("phone whoami: %v", err)
	}
	_ = phoneResp.Body.Close()
	if phoneResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected phone session revoked (401), got %d", phoneResp.StatusCode)
	}

	// Rotated laptop session remains authenticated!
	laptopCheck, _ := http.NewRequest(http.MethodGet, ts.URL+"/auth/whoami", nil)
	for _, c := range rotatedLaptopCookies {
		laptopCheck.AddCookie(c)
	}
	laptopResp, err := ts.Client().Do(laptopCheck)
	if err != nil {
		t.Fatalf("laptop whoami: %v", err)
	}
	whoBody, _ := io.ReadAll(laptopResp.Body)
	_ = laptopResp.Body.Close()
	if laptopResp.StatusCode != http.StatusOK || string(whoBody) != "alice-42" {
		t.Fatalf("expected preserved laptop session 200 alice-42, got %d %q", laptopResp.StatusCode, string(whoBody))
	}

	// Verify SessionAnomalyGuardMiddleware wires cleanly via session.SessionAnomalyPolicy
	guardMW := app.SessionAnomalyGuardMiddleware(session.SessionAnomalyPolicy{
		StepUpOnIPDrift: true,
	})
	if guardMW == nil {
		t.Fatal("expected non-nil SessionAnomalyGuardMiddleware")
	}
}

func TestIncrement15WorkflowC_CacheWTinyLFUXFetchCuckooAndSchedulerDAG(t *testing.T) {
	ctx := context.Background()
	app, err := New(Options{
		Config:  newIncrement15Config(),
		DataDir: t.TempDir(),
		CacheOptions: &cache.Options{
			MaxCapacity: 256,
			Policy:      cache.PolicyWTinyLFU,
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. CuckooFilter + RememberCacheXFetch via MVC App
	// Note: CheckNegativeCuckoo returns true when key is DEFINITELY ABSENT (short-circuiting slow L2),
	// and false when key is present in the filter.
	cf := app.NewCacheCuckooFilter(2048, true)
	cf.InsertString("user:known-1")
	if app.Cache.CheckNegativeCuckoo("user:known-1") {
		t.Fatal("expected known key NOT to trigger negative cuckoo short-circuit")
	}
	if !app.Cache.CheckNegativeCuckoo("user:nonexistent-999999") {
		t.Fatal("expected nonexistent key to trigger negative cuckoo short-circuit")
	}

	var loads atomic.Int32
	val1, err := app.RememberCacheXFetch(ctx, "fx:EURUSD", 5*time.Second, 1.0, func(context.Context) (any, error) {
		loads.Add(1)
		return "1.0845", nil
	})
	if err != nil || val1 != "1.0845" {
		t.Fatalf("RememberCacheXFetch initial: val=%v err=%v", val1, err)
	}
	val2, err := app.RememberCacheXFetch(ctx, "fx:EURUSD", 5*time.Second, 1.0, func(context.Context) (any, error) {
		loads.Add(1)
		return "1.0900", nil
	})
	if err != nil || val2 != "1.0845" || loads.Load() != 1 {
		t.Fatalf("RememberCacheXFetch cached hit: val=%v loads=%d err=%v", val2, loads.Load(), err)
	}

	// 2. Scheduler v0.2.0: HolidayCalendar + Monotonic FencedTaskGuard + Dependent Schedule DAG
	nyseCal := scheduler.NewHolidayCalendar(scheduler.HolidayNextBusinessDay).
		ExcludeWeekends().
		WithAnnualHoliday(time.January, 1)
	if err := app.RegisterSchedulerCalendar("nyse", nyseCal); err != nil {
		t.Fatalf("RegisterSchedulerCalendar: %v", err)
	}

	leasePath := filepath.Join(t.TempDir(), "leader.lease")
	flc1, err := scheduler.NewFileLeaseCoordinator(scheduler.FileLeaseOptions{
		Path:    leasePath,
		OwnerID: "node-alpha",
	})
	if err != nil {
		t.Fatalf("NewFileLeaseCoordinator: %v", err)
	}
	flc2, err := scheduler.NewFileLeaseCoordinator(scheduler.FileLeaseOptions{
		Path:    leasePath,
		OwnerID: "node-beta",
	})
	if err != nil {
		t.Fatalf("NewFileLeaseCoordinator beta: %v", err)
	}
	tokAlpha, okA, err := flc1.Acquire(ctx, "eod-close", "occ-1", time.Minute)
	if err != nil || !okA || tokAlpha.FencingToken != 1 {
		t.Fatalf("flc1.Acquire: tok=%+v ok=%v err=%v", tokAlpha, okA, err)
	}
	tokBeta, err := flc2.ForcePreempt(ctx, "eod-close", "occ-2", time.Minute)
	if err != nil || tokBeta.FencingToken != 2 {
		t.Fatalf("flc2.ForcePreempt: tok=%+v err=%v", tokBeta, err)
	}

	guard := app.NewSchedulerFencedTaskGuard()
	if err := guard.ValidateAndAdvance("eod-close", tokBeta.FencingToken); err != nil {
		t.Fatalf("guard.ValidateAndAdvance(2): %v", err)
	}
	if err := guard.ValidateAndAdvance("eod-close", tokAlpha.FencingToken); !errors.Is(err, scheduler.ErrStaleFencingToken) {
		t.Fatalf("expected ErrStaleFencingToken for zombie epoch 1, got %v", err)
	}

	// Dependent schedule chain: parent -> child triggered automatically upon parent success!
	childDone := make(chan scheduler.ExecutionContext, 2)
	_, err = app.Scheduler.Register(scheduler.Definition{
		ID:           "etl.extract",
		Name:         "etl.extract",
		Kind:         scheduler.KindCron,
		CronExpr:     "0 9 * * *",
		TimeZone:     "America/New_York",
		CalendarName: "nyse",
		Handler: func(_ context.Context, _ scheduler.ExecutionContext) error {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register etl.extract: %v", err)
	}
	_, err = app.Scheduler.Register(scheduler.Definition{
		ID:                    "etl.transform",
		Name:                  "etl.transform",
		Kind:                  scheduler.KindDependency,
		TriggerAfterSuccessOf: []string{"etl.extract"},
		Handler: func(_ context.Context, exec scheduler.ExecutionContext) error {
			childDone <- exec
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Register etl.transform: %v", err)
	}

	// Cycle detection must reject etl.extract depending on etl.transform
	if cycleErr := app.RegisterSchedulerDependency("etl.transform", "etl.extract"); !errors.Is(cycleErr, scheduler.ErrScheduleDependencyCycle) {
		t.Fatalf("expected ErrScheduleDependencyCycle, got %v", cycleErr)
	}

	schedCtx, cancelSched := context.WithCancel(ctx)
	defer cancelSched()
	if err := app.Scheduler.Start(schedCtx); err != nil {
		t.Fatalf("Scheduler.Start: %v", err)
	}
	defer func() { _ = app.Scheduler.Shutdown(context.Background()) }()

	if _, err := app.Scheduler.Trigger(ctx, "etl.extract"); err != nil {
		t.Fatalf("Trigger(etl.extract): %v", err)
	}
	select {
	case childExec := <-childDone:
		if childExec.TriggerSource != scheduler.TriggerDependencyChain {
			t.Fatalf("child TriggerSource = %q, want %q", childExec.TriggerSource, scheduler.TriggerDependencyChain)
		}
		if childExec.ParentScheduleID != "etl.extract" || childExec.ParentIdempotencyKey == "" {
			t.Fatalf("expected ParentScheduleID=etl.extract & non-empty ParentIdempotencyKey, got %+v", childExec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dependent child schedule etl.transform")
	}
}
