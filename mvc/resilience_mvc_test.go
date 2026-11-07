package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/resilience"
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

	// 1. Verify IntegratedPrimitives includes rawgo.local/primitives/resilience
	found := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "resilience" && p.ModulePath == "rawgo.local/primitives/resilience" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected rawgo.local/primitives/resilience in IntegratedPrimitives()")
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
