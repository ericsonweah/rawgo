package mvc_test

import (
	"context"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func TestWave8AutonomousRuntimeComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave8MVC",
		"APP_SECRET": "wave8-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	shadowReg := proxy.NewHostShadowDiffRegistry()
	defer func() { _ = shadowReg.Shutdown(context.Background()) }()
	_ = shadowReg.SetHostPolicy("api.wave8.local", proxy.ShadowDiffPolicy{
		Enabled:       true,
		TargetURL:     "http://127.0.0.1:19999",
		SampleRateBps: 2500,
	})
	cronDisp := scheduler.NewLeasedCronDispatcher(nil)
	app.RegisterWave8AutonomousRuntime(shadowReg, cronDisp)

	now := time.Date(2026, 11, 19, 16, 0, 0, 0, time.UTC)

	// 1. Shadow Mirror Metrics
	smOut, err := app.ExecuteOperation(context.Background(), "shadow_mirror.metrics", map[string]any{
		"host": "api.wave8.local",
	})
	if err != nil {
		t.Fatalf("shadow_mirror.metrics: %v", err)
	}
	if sm := smOut.(proxy.ShadowDiffMetrics); !sm.Enabled || sm.SampleRateBps != 2500 {
		t.Fatalf("unexpected ShadowDiffMetrics: %+v", sm)
	}

	// 2. Workload Cron Preview & Leased Slot Claim
	cronOut, err := app.ExecuteOperation(context.Background(), "workload_cron.preview_and_claim", map[string]any{
		"job_id":     "cron_cleanup",
		"expression": "0 * * * *",
		"time_zone":  "UTC",
		"after":      now,
	})
	if err != nil {
		t.Fatalf("workload_cron.preview_and_claim: %v", err)
	}
	cm := cronOut.(map[string]any)
	if !cm["claimed"].(bool) || cm["fencing_token"].(uint64) == 0 {
		t.Fatalf("expected fenced slot claimed, got %+v", cm)
	}

	// 3. Zero-Trust SPIFFE Workload SVID Issuance
	ca, err := servicemesh.NewMeshTrustCA("wave8.mesh.rawgo", 365*24*time.Hour, now)
	if err != nil {
		t.Fatalf("NewMeshTrustCA: %v", err)
	}
	svidOut, err := app.ExecuteOperation(context.Background(), "mesh_identity.issue_svid", map[string]any{
		"ca":           ca,
		"env_id":       "env_prod",
		"service_slug": "billing-worker",
		"ttl":          24 * time.Hour,
		"now":          now,
	})
	if err != nil {
		t.Fatalf("mesh_identity.issue_svid: %v", err)
	}
	if svid := svidOut.(servicemesh.WorkloadSVID); svid.SPIFFEID != "spiffe://wave8.mesh.rawgo/env/env_prod/svc/billing-worker" {
		t.Fatalf("unexpected SPIFFEID: %q", svid.SPIFFEID)
	}

	// 4. FinOps Showback & Burn Rate Evaluation
	finOut, err := app.ExecuteOperation(context.Background(), "finops.evaluate_burn", map[string]any{
		"budget": payment.FinOpsBudgetSpec{MonthlyBudgetMinor: 1000, AlertThresholdPct: 80},
		"rates":  payment.DefaultFinOpsRateCard(payment.USD),
		"usage": []payment.FinOpsUsageRecord{
			{ProjectID: "prj_1", ProjectName: "Platform", EnvID: "env_prod", EnvName: "Production", ComputeHours: 220},
		},
		"now": now,
	})
	if err != nil {
		t.Fatalf("finops.evaluate_burn: %v", err)
	}
	if rep := finOut.(payment.FinOpsBurnReport); !rep.AlertTriggered {
		t.Fatalf("expected FinOps burn alert triggered, got %+v", rep)
	}
}
