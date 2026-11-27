package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/hinfinity"
	"github.com/ericsonweah/rawgo/primitives/hyperprop"
	"github.com/ericsonweah/rawgo/primitives/linearlogic"
	"github.com/ericsonweah/rawgo/primitives/sheaf"
)

func TestWave24MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave24MVC",
		"APP_SECRET": "wave24-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave24LinearLogicHInfSheafAndHyperPropRuntime()

	llRep, err := bundle.VerifyProofNetLinearLogic(linearlogic.LinearLogicSpec{
		PolicyName:     "mvc-rotation-handoff",
		Preset:         "certified_linear_rotation_handoff",
		StrictLinear1X: true,
	})
	if err != nil || !llRep.GatePassed || !llRep.AllSwitchingsAcyclic {
		t.Fatalf("VerifyProofNetLinearLogic failed: err=%v rep=%+v", err, llRep)
	}

	hiRep, err := bundle.SynthesizeHInfinityGARE(hinfinity.HostHInfinitySpec{
		SynthesizerName: "mvc-hinf-shield",
		Preset:          "sub_gamma_minimax_burst_shield",
		GammaBudget:     1.35,
	})
	if err != nil || !hiRep.GateAllowed || !hiRep.GAREStabilizingVerified {
		t.Fatalf("SynthesizeHInfinityGARE failed: err=%v rep=%+v", err, hiRep)
	}

	shRep, err := bundle.VerifySheafCohomology(sheaf.SheafTopologySpec{
		MeshName: "mvc-anycast-sheaf",
		Preset:   "global_section_harmonic_consensus",
	})
	if err != nil || !shRep.GatePassed || !shRep.ZeroCoboundaryVerified {
		t.Fatalf("VerifySheafCohomology failed: err=%v rep=%+v", err, shRep)
	}

	hpRep, err := bundle.VerifyHyperLTLNonInterfere(hyperprop.HyperPropSpec{
		TargetHandlerName: "mvc-tenant-lookup",
		Preset:            "constant_time_blinded_tenant_isolation",
		EnforceConstTime:  true,
	})
	if err != nil || !hpRep.GatePassed || hpRep.MinEntropyLeakageBits != 0 {
		t.Fatalf("VerifyHyperLTLNonInterfere failed: err=%v rep=%+v", err, hpRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave24.linearlogic.verify_proof_net", map[string]any{
		"spec": linearlogic.LinearLogicSpec{Preset: "certified_linear_rotation_handoff"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave24.linearlogic.verify_proof_net: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/linearlogic/verify?preset=certified_linear_rotation_handoff", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/linearlogic/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}
