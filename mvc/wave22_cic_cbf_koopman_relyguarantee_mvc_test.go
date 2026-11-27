package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/cbf"
	"github.com/ericsonweah/rawgo/primitives/cic"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/koopman"
	"github.com/ericsonweah/rawgo/primitives/relyguarantee"
)

func TestWave22MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave22MVC",
		"APP_SECRET": "wave22-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave22CICCBFKoopmanAndRelyGuaranteeRuntime()

	cicRep, err := bundle.VerifyDependentProofCIC(cic.DependentGovernanceSpec{
		CertificateLabel: "mvc-quorum-pcc",
		Preset:           "certified_dependent_quorum_witness",
	})
	if err != nil || !cicRep.GatePassed || !cicRep.BidirectionalTypeValid {
		t.Fatalf("VerifyDependentProofCIC failed: err=%v rep=%+v", err, cicRep)
	}

	cbfRep, err := bundle.FilterSafetyCBFQP(cbf.HostCBFSafetySpec{
		FilterName: "mvc-cbf-oom",
		Preset:     "boundary_oom_minimally_invasive_clamp",
	})
	if err != nil || !cbfRep.GateAllowed || !cbfRep.KKTOptimalVerified {
		t.Fatalf("FilterSafetyCBFQP failed: err=%v rep=%+v", err, cbfRep)
	}

	kpRep, err := bundle.ForecastKoopmanSpectrum(koopman.KoopmanSpectralSpec{
		ObservableWindow: "mvc-koopman-runaway",
		Preset:           "supercritical_hopf_queue_runaway",
	})
	if err != nil || !kpRep.InstabilityDetected || !kpRep.TraceConservationVerified {
		t.Fatalf("ForecastKoopmanSpectrum failed: err=%v rep=%+v", err, kpRep)
	}

	rgRep, err := bundle.VerifyRelyGuarantee(relyguarantee.RelyGuaranteeSpec{
		ChoreographyName: "mvc-expand-contract",
		Preset:           "expand_contract_fenced_non_interference",
	})
	if err != nil || !rgRep.GatePassed || !rgRep.AllPairsNonInterfering {
		t.Fatalf("VerifyRelyGuarantee failed: err=%v rep=%+v", err, rgRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave22.cic.verify_dependent_proof", map[string]any{
		"spec": cic.DependentGovernanceSpec{Preset: "certified_dependent_quorum_witness"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave22.cic.verify_dependent_proof: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/cic/verify?preset=certified_dependent_quorum_witness", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/cic/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}
