package ops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

func TestOpsPackControlPlaneDrainCanaryAndDriftSelfHeal(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "OpsControlPlaneTest")
	cfg.Set("APP_SECRET", "ops-control-plane-secret-0123456789")

	pack := opspack.New(opspack.Options{
		GracefulDrainTimeout: 2 * time.Second,
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. /_packs/ops/livez & /_packs/ops/readyz + graceful drain transitions
	liveRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/_packs/ops/livez", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("expected /_packs/ops/livez 200, got %d: %s", liveRec.Code, liveRec.Body.String())
	}
	readyRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/_packs/ops/readyz", nil))
	if readyRec.Code != http.StatusOK {
		t.Fatalf("expected /_packs/ops/readyz 200, got %d: %s", readyRec.Code, readyRec.Body.String())
	}

	if _, err := app.ExecuteOperation(ctx, "ops.health.drain", map[string]any{"reason": "canary_rollover"}); err != nil {
		t.Fatalf("ops.health.drain: %v", err)
	}
	readyDrainRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(readyDrainRec, httptest.NewRequest(http.MethodGet, "/_packs/ops/readyz", nil))
	if readyDrainRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /_packs/ops/readyz 503 during drain, got %d", readyDrainRec.Code)
	}
	var drainRep pm.HealthProbeReport
	if err := json.Unmarshal(readyDrainRec.Body.Bytes(), &drainRep); err != nil || !drainRep.Draining {
		t.Fatalf("unexpected drain probe report: %+v err=%v", drainRep, err)
	}
	if _, err := app.ExecuteOperation(ctx, "ops.health.drain", map[string]any{"resume": true}); err != nil {
		t.Fatalf("ops.health.drain resume: %v", err)
	}

	// 2. Multi-Window Burn-Rate Canary Rollout -> fast-burn automatic rollback & SlotTracker sync
	pol := deploy.DefaultMultiWindowBurnRatePolicy()
	pol.MinSamplesPerStep = 10
	pol.MinBurnRateSamples = 10
	startBody, _ := json.Marshal(opspack.CanaryStartRequest{
		ServiceName:   "payments-edge",
		StableSlot:    "blue",
		CandidateSlot: "green",
		Policy:        &pol,
	})
	startRec := httptest.NewRecorder()
	startReq := httptest.NewRequest(http.MethodPost, "/_packs/ops/canary/start", bytes.NewReader(startBody))
	startReq.Header.Set("Content-Type", "application/json")
	requesttest.AddCSRF(t, app.CSRF, startReq)
	app.Handler().ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("POST /_packs/ops/canary/start = %d: %s", startRec.Code, startRec.Body.String())
	}

	// Record healthy baseline + failing canary batch -> Evaluate triggers ROLLED_BACK_FAST_BURN
	if _, err := app.ExecuteOperation(ctx, "ops.canary.record", map[string]any{
		"service_name": "payments-edge",
		"cohort":       "baseline",
		"count":        20,
		"error_count":  0,
		"latency_ms":   9.0,
	}); err != nil {
		t.Fatalf("ops.canary.record baseline: %v", err)
	}
	recOut, err := app.ExecuteOperation(ctx, "ops.canary.record", map[string]any{
		"service_name": "payments-edge",
		"cohort":       "canary",
		"count":        20,
		"error_count":  6,
		"latency_ms":   14.0,
		"evaluate":     true,
	})
	if err != nil {
		t.Fatalf("ops.canary.record canary: %v", err)
	}
	canaryStatus, ok := recOut.(opspack.CanaryServiceStatus)
	if !ok || canaryStatus.Snapshot.State != deploy.CanarySplitStateRolledBackFastBurn || canaryStatus.Snapshot.CanaryWeightBps != 0 {
		t.Fatalf("expected ROLLED_BACK_FAST_BURN at 0 bps, got %+v", recOut)
	}
	slotSt, hasSlot := pack.SlotTracker.GetSlotStatus("payments-edge")
	if !hasSlot || slotSt.CanaryWeight != 0 || slotSt.StableWeight != 100 {
		t.Fatalf("expected SlotTracker synced to 100/0 rollback, got has=%v slot=%+v", hasSlot, slotSt)
	}

	// 3. Desired-State Drift Evaluation + EffectLedger-audited Self-Heal
	var healedReleases atomic.Int32
	pack.RegisterSelfHealer("release", func(_ context.Context, _ reconcile.DriftFinding) error {
		healedReleases.Add(1)
		return nil
	})
	driftPayload, _ := json.Marshal(map[string]any{
		"heal": true,
		"specs": []reconcile.ResourceSpec{
			{Kind: "release", ResourceID: "payments-edge", EnvID: "prod", DesiredHash: "rel-v9", ObservedHash: "rel-v8", Healthy: true},
			{Kind: "waf_policy", ResourceID: "edge-crs", EnvID: "prod", DesiredHash: "crs-40", ObservedHash: "crs-40", Healthy: true},
		},
	})
	driftRec := httptest.NewRecorder()
	driftReq := httptest.NewRequest(http.MethodPost, "/_packs/ops/reconcile/drift", bytes.NewReader(driftPayload))
	driftReq.Header.Set("Content-Type", "application/json")
	requesttest.AddCSRF(t, app.CSRF, driftReq)
	app.Handler().ServeHTTP(driftRec, driftReq)
	if driftRec.Code != http.StatusOK {
		t.Fatalf("POST /_packs/ops/reconcile/drift = %d: %s", driftRec.Code, driftRec.Body.String())
	}
	var driftResp struct {
		Drift    reconcile.DriftEvaluationReport   `json:"drift"`
		SelfHeal *reconcile.SelfHealExecutionReport `json:"self_heal"`
	}
	if err := json.Unmarshal(driftRec.Body.Bytes(), &driftResp); err != nil {
		t.Fatalf("decode drift response: %v", err)
	}
	if driftResp.Drift.DriftedCount != 1 || driftResp.SelfHeal == nil || driftResp.SelfHeal.HealedCount != 1 || healedReleases.Load() != 1 {
		t.Fatalf("unexpected drift/self-heal result: %+v healedReleases=%d", driftResp, healedReleases.Load())
	}
}
