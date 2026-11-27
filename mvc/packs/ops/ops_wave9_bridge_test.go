package ops_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestOpsPackWave9ACMEProvenanceComplianceTwoPCAndProcessMineEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 28 {
		t.Fatalf("len(ops.Primitives()) = %d, want 28", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave9-pack-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave9.acme_provenance_compliance_twopc_processmine", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave9.acme_provenance_compliance_twopc_processmine): %v", err)
	}
	opRep, ok := opRes.(*opspack.ACMEProvenanceComplianceTwoPCProcessMineReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ops/acme-provenance-compliance-twopc-processmine", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/acme-provenance-compliance-twopc-processmine status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep opspack.ACMEProvenanceComplianceTwoPCProcessMineReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.ACMEVersion != "v0.2.0" ||
		rep.ProvenanceVersion != "v0.2.0" ||
		rep.ComplianceVersion != "v0.2.0" ||
		rep.TwoPCVersion != "v0.2.0" ||
		rep.ProcessMineVersion != "v0.2.0" ||
		!rep.TLSALPN01DNSAndIPVerified ||
		!rep.ARICertIDAndHandlerVerified ||
		!rep.EABJWSVerified ||
		rep.SLSAHermeticLevelAchieved < 3 ||
		!rep.AuditEvidenceBundleVerified ||
		!rep.PresumedAbortRecoveryVerified ||
		!rep.ThreePCCommitted ||
		!rep.WoundWaitDeadlockFreeVerified ||
		!rep.WorkflowNetSoundnessVerified {
		t.Fatalf("unexpected Wave 9 Ops report: %+v", rep)
	}
}
