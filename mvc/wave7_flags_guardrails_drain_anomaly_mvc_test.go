package mvc_test

import (
	"context"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/anomaly"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

func TestWave7AutonomousGovernanceComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave7MVC",
		"APP_SECRET": "wave7-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	flagsEng := feature.NewMemory()
	_ = flagsEng.Upsert(feature.Flag{
		Key:                "edge_fast_checkout",
		Enabled:            true,
		RolloutBasisPoints: 10000,
	})
	poolCoord := discovery.NewHostPoolCoordinator(discovery.PoolCircuitConfig{
		FailureThreshold: 2,
		OpenCooldown:     30 * time.Second,
	})
	now := time.Now().UTC()
	poolCoord.Cordon("srv_maint", "kernel patch", now)

	tsEng := tsdb.NewEngine()
	app.RegisterWave7AutonomousGovernance(flagsEng, poolCoord, tsEng)

	// 1. Feature Flags Batch Evaluation
	ffOut, err := app.ExecuteOperation(context.Background(), "feature_flags.evaluate_batch", map[string]any{
		"context": feature.EvalContext{SubjectKey: "usr_1"},
	})
	if err != nil {
		t.Fatalf("feature_flags.evaluate_batch: %v", err)
	}
	evals := ffOut.([]feature.EvaluationResult)
	if len(evals) != 1 || !evals[0].Enabled {
		t.Fatalf("expected enabled feature flag, got %+v", evals)
	}

	// 2. Guardrail Policy Evaluation
	gvOut, err := app.ExecuteOperation(context.Background(), "guardrail.evaluate_gate", map[string]any{
		"policy": policy.EnvironmentGuardrailPolicy{
			Enabled:             true,
			RequirePeerApproval: true,
			RequiredApprovals:   1,
		},
		"request": policy.GuardrailGateContext{
			Action:      "deploy.trigger",
			InitiatorID: "usr_1",
			Now:         now,
		},
	})
	if err != nil {
		t.Fatalf("guardrail.evaluate_gate: %v", err)
	}
	if gv := gvOut.(policy.GuardrailGateVerdict); gv.Allowed || gv.Status != "pending_peer_approval" {
		t.Fatalf("expected pending_peer_approval, got %+v", gv)
	}

	// 3. Host Pool Drain Selection
	poolOut, err := app.ExecuteOperation(context.Background(), "host_pool.select_eligible", map[string]any{
		"candidates": []string{"srv_maint", "srv_live"},
		"now":        now,
	})
	if err != nil {
		t.Fatalf("host_pool.select_eligible: %v", err)
	}
	if eligible := poolOut.(map[string]any)["eligible"].([]string); len(eligible) != 1 || eligible[0] != "srv_live" {
		t.Fatalf("expected [srv_live] eligible, got %v", eligible)
	}

	// 4. TSDB + Anomaly Scoring
	var samples []anomaly.MetricSamplePoint
	for i, v := range []float64{12.0, 12.5, 11.8, 12.2, 185.0} {
		samples = append(samples, anomaly.MetricSamplePoint{
			Timestamp: now.Add(time.Duration(i) * time.Minute),
			Value:     v,
		})
	}
	anomOut, err := app.ExecuteOperation(context.Background(), "telemetry.evaluate_anomaly", map[string]any{
		"metric":  "http_p95_ms",
		"samples": samples,
		"z_warn":  3.0,
		"z_crit":  5.0,
	})
	if err != nil {
		t.Fatalf("telemetry.evaluate_anomaly: %v", err)
	}
	if av := anomOut.(anomaly.MetricAnomalyVerdict); !av.IsAnomaly || av.Severity != "critical" {
		t.Fatalf("expected critical anomaly verdict, got %+v", av)
	}
	if tsEng.DetailedStats().SamplesIngested < 1 {
		t.Fatalf("expected TSDB sample ingestion")
	}
}
