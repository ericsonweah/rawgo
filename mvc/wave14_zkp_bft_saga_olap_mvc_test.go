package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/workflow"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

func TestWave14MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave14MVC",
		"APP_SECRET": "wave14-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	b := app.RegisterWave14ZKPBFTCeremonySagaAndOLAPLakehouseRuntime(nil, nil, nil, nil)

	// 1. ZKP Solvency + Quota Compliance via MVC operation
	resZKP, err := app.ExecuteOperation(ctx, "wave14.zkp.audit", map[string]any{
		"scope_id":          "org_mvc",
		"audit_id":          "zk_mvc_1",
		"quotas":            []zkp.QuotaMetricWitness{{MetricName: "servers", SecretUsed: 2, PublicCap: 5}},
		"assets_minor":      []int64{100_000},
		"liabilities_minor": []int64{40_000},
		"min_buffer_minor":  int64(10_000),
	})
	if err != nil {
		t.Fatalf("wave14.zkp.audit: %v", err)
	}
	if rep := resZKP.(zkp.SolvencyAndQuotaVerificationReport); !rep.Verified || !rep.SchnorrAnchorVerified {
		t.Fatalf("unexpected ZKP verification report: %+v", rep)
	}

	// 2. BFT + MPC Threshold Key Ceremony composition
	st, shares, err := b.ThresholdMPC.StartCeremony("cer_mvc", 2, []string{"c1", "c2", "c3"}, "mvc-epoch-1")
	if err != nil {
		t.Fatalf("StartCeremony: %v", err)
	}
	for _, idx := range []int{0, 1} {
		p, _ := mpc.ProducePartialEvaluation(shares[idx], st.ChallengeTag)
		st, _, err = b.ThresholdMPC.SubmitPartial(p)
		if err != nil {
			t.Fatalf("SubmitPartial: %v", err)
		}
	}
	seal, _, err := b.BFTLedger.FinalizeCeremonyTranscript("org_mvc", "cer_mvc", nil, nil, "", map[string]any{"fp": st.DerivedKeyFingerprint})
	if err != nil || !seal.Finalized || !st.QuorumReached {
		t.Fatalf("BFT+MPC ceremony failed: err=%v st=%+v seal=%+v", err, st, seal)
	}

	// 3. Temporal Workflow Saga via MVC operation
	resSaga, err := app.ExecuteOperation(ctx, "wave14.saga.execute", map[string]any{
		"run_id":       "saga_mvc_1",
		"saga_name":    "mvc-cutover",
		"tenant_id":    "org_mvc",
		"fail_step_id": "warm_canary",
	})
	if err != nil {
		t.Fatalf("wave14.saga.execute: %v", err)
	}
	if sg := resSaga.(workflow.SagaExecutionSummary); sg.Outcome != "compensated" || sg.CompensatedSteps != 2 {
		t.Fatalf("expected compensated saga, got %+v", sg)
	}

	// 4. Columnar OLAP Lakehouse via MVC HTTP endpoint
	_, _ = b.Lakehouse.IngestBatch("org_mvc", olap.SyntheticTelemetryBatch("srv_mvc", 80))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/olap/rollup?scope_id=org_mvc&group_by=region", nil)
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"matched_rows":80`) {
		t.Fatalf("unexpected /_rawgo/olap/rollup response: %d %s", rec.Code, rec.Body.String())
	}
}
