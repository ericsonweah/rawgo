package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/smt"
)

func TestWave18MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave18MVC",
		"APP_SECRET": "wave18-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave18SMTORAMSinkhornAndPetriRuntime(nil)

	// 1. SMT Firewall & IAM Prover
	smtOut, err := app.ExecuteOperation(ctx, "wave18.smt.prove_policy", map[string]any{
		"spec": smt.PolicyReachabilitySpec{PolicyName: "mvc-fw-iam", Preset: "zero_trust_hardened"},
	})
	if err != nil {
		t.Fatalf("wave18.smt.prove_policy: %v", err)
	}
	smtRep := smtOut.(*smt.PolicyReachabilityReport)
	if !smtRep.GatePassed || smtRep.ProvenCount != 4 {
		t.Fatalf("expected 4/4 proven SMT theorems, got %+v", smtRep)
	}

	// 2. Path-ORAM Secret Vault + HTTP route
	oramOut, err := app.ExecuteOperation(ctx, "wave18.oram.put_secret", map[string]any{
		"tenant_id": "org_mvc",
		"label":     "ROOT_HMAC_KEY",
		"secret":    []byte("super-secret-oram-value"),
	})
	if err != nil {
		t.Fatalf("wave18.oram.put_secret: %v", err)
	}
	oramRec := oramOut.(oram.ObliviousVaultAccessReceipt)
	if !oramRec.AccessPatternUniform || oramRec.BucketsReencryptedOnOp <= 0 {
		t.Fatalf("unexpected ORAM receipt: %+v", oramRec)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/oram/labels?tenant_id=org_mvc", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	var labels []string
	if err := json.Unmarshal(rec.Body.Bytes(), &labels); err != nil || len(labels) != 1 || labels[0] != "ROOT_HMAC_KEY" {
		t.Fatalf("unexpected /_rawgo/oram/labels response: %v err=%v", labels, err)
	}
	_ = bundle

	// 3. Sinkhorn Wasserstein Canary Drift Gate
	otOut, err := app.ExecuteOperation(ctx, "wave18.sinkhorn.canary_drift", map[string]any{
		"spec": sinkhorn.CanaryLatencyDriftSpec{ReleaseLabel: "mvc-canary", Preset: "healthy_canary_shift"},
	})
	if err != nil {
		t.Fatalf("wave18.sinkhorn.canary_drift: %v", err)
	}
	otRep := otOut.(*sinkhorn.CanaryWassersteinReport)
	if !otRep.GatePassed || otRep.Verdict != "PROMOTE_CANARY" {
		t.Fatalf("expected PROMOTE_CANARY, got %+v", otRep)
	}

	// 4. Petri-Net Runbook Deadlock Verifier
	ptOut, err := app.ExecuteOperation(ctx, "wave18.petri.verify_runbook", map[string]any{
		"spec": petri.RunbookTopologySpec{RunbookName: "mvc-cutover", Preset: "ordered_db_cache_app_cutover"},
	})
	if err != nil {
		t.Fatalf("wave18.petri.verify_runbook: %v", err)
	}
	ptRep := ptOut.(*petri.RunbookVerificationReport)
	if !ptRep.GateAllowed || ptRep.Verdict != "CERTIFIED_DEADLOCK_FREE" {
		t.Fatalf("expected CERTIFIED_DEADLOCK_FREE, got %+v", ptRep)
	}
}
