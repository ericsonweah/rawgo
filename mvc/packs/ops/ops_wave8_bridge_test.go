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

func TestOpsPackWave8VaultCedarBDDSBOMAndPetri(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave8-pack-secret-0123456789")
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 41 {
		t.Fatalf("len(ops.Primitives()) = %d, want 41", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave8.vault_cedar_bdd_sbom_petri", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave8.vault_cedar_bdd_sbom_petri): %v", err)
	}
	opRep, ok := opRes.(*opspack.VaultCedarBDDSBOMPetriReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ops/vault-cedar-bdd-sbom-petri", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/vault-cedar-bdd-sbom-petri = %d: %s", rec.Code, rec.Body.String())
	}

	var rep opspack.VaultCedarBDDSBOMPetriReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.VaultVersion != "v0.2.0" ||
		rep.PolicyVersion != "v0.2.0" ||
		rep.BDDVersion != "v0.2.0" ||
		rep.SBOMVersion != "v0.2.0" ||
		rep.PetriVersion != "v0.2.0" ||
		!rep.TransitConvergentDeterministic ||
		!rep.TransitRewrapVerified ||
		!rep.TransitDualPQVerified ||
		!rep.VaultRekeyCompleted ||
		rep.LeaseCascadeRevokedCount != 2 ||
		!rep.CedarForbidOverridesVerified ||
		rep.CedarSymbolicEscalationCount == 0 ||
		!rep.CedarSymbolicCrossVerified ||
		rep.ZDDMinimalHittingSetsCount != 3 ||
		!rep.CTLAGAFHolds ||
		rep.CTLSatisfyingStates != 4 ||
		rep.BDDSiftFinalNodes > rep.BDDSiftInitialNodes ||
		rep.TransparencyLogTreeSize != 3 ||
		!rep.TransparencyInclusionVerified ||
		!rep.TransparencyConsistencyVerified ||
		!rep.VEXGateAdmitted ||
		!rep.PetriAtomicSettlementCertified ||
		!rep.PetriOmegaCoverabilityVerified {
		t.Fatalf("unexpected Wave 8 ops report: %+v", rep)
	}
}
