package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/hinfinity"
	"github.com/ericsonweah/rawgo/primitives/hyperprop"
	"github.com/ericsonweah/rawgo/primitives/linearlogic"
	"github.com/ericsonweah/rawgo/primitives/sheaf"
)

// Wave24RuntimeBundle composes standalone Girard Linear Logic Proof-Net Verifier,
// H-Infinity Minimax GARE Controller, Cellular Sheaf Cohomology Detector, and
// Clarkson-Schneider HyperLTL 2-Safety Non-Interference Verifier onto mvc.App.
type Wave24RuntimeBundle struct {
	VerifyProofNetLinearLogic  func(spec linearlogic.LinearLogicSpec) (*linearlogic.LinearLogicReport, error)
	SynthesizeHInfinityGARE    func(spec hinfinity.HostHInfinitySpec) (*hinfinity.HostHInfinityReport, error)
	VerifySheafCohomology      func(spec sheaf.SheafTopologySpec) (*sheaf.SheafCohomologyReport, error)
	VerifyHyperLTLNonInterfere func(spec hyperprop.HyperPropSpec) (*hyperprop.HyperPropReport, error)
}

// RegisterWave24LinearLogicHInfSheafAndHyperPropRuntime wires Wave 24 standalone primitives onto mvc.App.
func (a *App) RegisterWave24LinearLogicHInfSheafAndHyperPropRuntime() Wave24RuntimeBundle {
	bundle := Wave24RuntimeBundle{
		VerifyProofNetLinearLogic:  linearlogic.VerifyLinearResourceProofNet,
		SynthesizeHInfinityGARE:    hinfinity.SynthesizeHostHInfinityController,
		VerifySheafCohomology:      sheaf.VerifyNetworkSheafCohomology,
		VerifyHyperLTLNonInterfere: hyperprop.VerifyHyperLTLNonInterference,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/linearlogic/verify", func(w http.ResponseWriter, r *http.Request) {
		preset := r.URL.Query().Get("preset")
		rep, err := linearlogic.VerifyLinearResourceProofNet(linearlogic.LinearLogicSpec{
			PolicyName:     "mvc-linear-proofnet",
			Preset:         preset,
			StrictLinear1X: true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave24.linearlogic.verify_proof_net", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(linearlogic.LinearLogicSpec)
		return linearlogic.VerifyLinearResourceProofNet(spec)
	})

	a.RegisterOperation("wave24.hinfinity.synthesize_gare", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(hinfinity.HostHInfinitySpec)
		return hinfinity.SynthesizeHostHInfinityController(spec)
	})

	a.RegisterOperation("wave24.sheaf.verify_cohomology", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(sheaf.SheafTopologySpec)
		return sheaf.VerifyNetworkSheafCohomology(spec)
	})

	a.RegisterOperation("wave24.hyperprop.verify_hyperltl", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(hyperprop.HyperPropSpec)
		return hyperprop.VerifyHyperLTLNonInterference(spec)
	})

	return bundle
}
