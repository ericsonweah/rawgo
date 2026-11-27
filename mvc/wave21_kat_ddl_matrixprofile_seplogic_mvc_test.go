package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/ddl"
	"github.com/ericsonweah/rawgo/primitives/kat"
	"github.com/ericsonweah/rawgo/primitives/matrixprofile"
	"github.com/ericsonweah/rawgo/primitives/seplogic"
)

func TestWave21MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave21MVC",
		"APP_SECRET": "wave21-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave21KATDDLMatrixProfileAndSepLogicRuntime()

	katRep, err := bundle.VerifyNetKATPipeline(kat.NetKATPipelineSpec{
		PipelineName: "mvc-vlan-eq",
		Preset:       "equivalent_zero_trust_vlan_refactoring",
	})
	if err != nil || !katRep.GatePassed || !katRep.BisimilarEquivalent {
		t.Fatalf("VerifyNetKATPipeline failed: err=%v rep=%+v", err, katRep)
	}

	ddlRep, err := bundle.VerifyHybridSafetyDDL(ddl.HybridThermalSafetySpec{
		SystemName: "mvc-dvfs-node",
		Preset:     "certified_dvfs_thermal_envelope",
	})
	if err != nil || !ddlRep.GateAllowed || !ddlRep.DifferentialBarrierValid {
		t.Fatalf("VerifyHybridSafetyDDL failed: err=%v rep=%+v", err, ddlRep)
	}

	mpRep, err := bundle.DetectMatrixDiscord(matrixprofile.MatrixProfileAnomalySpec{
		StreamLabel: "mvc-gc-discord",
		Preset:      "amplitude_masked_gc_stall_discord",
	})
	if err != nil || !mpRep.DiscordDetected || !mpRep.ProfileExactVerified {
		t.Fatalf("DetectMatrixDiscord failed: err=%v rep=%+v", err, mpRep)
	}

	sepRep, err := bundle.VerifySeparationFrame(seplogic.WorkloadSeparationSpec{
		BundleName: "mvc-colocated",
		Preset:     "disjoint_co_located_tenant_frames",
	})
	if err != nil || !sepRep.GatePassed || !sepRep.FrameRulePreserved {
		t.Fatalf("VerifySeparationFrame failed: err=%v rep=%+v", err, sepRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave21.kat.verify_pipeline", map[string]any{
		"spec": kat.NetKATPipelineSpec{Preset: "equivalent_zero_trust_vlan_refactoring"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave21.kat.verify_pipeline: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/kat/verify?preset=equivalent_zero_trust_vlan_refactoring", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/kat/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}
