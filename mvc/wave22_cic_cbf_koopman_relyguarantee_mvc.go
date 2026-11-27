package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/cbf"
	"github.com/ericsonweah/rawgo/primitives/cic"
	"github.com/ericsonweah/rawgo/primitives/koopman"
	"github.com/ericsonweah/rawgo/primitives/relyguarantee"
)

// Wave22RuntimeBundle composes standalone Calculus of Inductive Constructions Proof Kernel,
// Control Barrier Functions (CBF-CLF-QP) Safety Filter, Koopman EDMD Spectral Predictor,
// and Jones Rely-Guarantee Interference Verifier onto mvc.App.
type Wave22RuntimeBundle struct {
	VerifyDependentProofCIC func(spec cic.DependentGovernanceSpec) (*cic.DependentProofReport, error)
	FilterSafetyCBFQP       func(spec cbf.HostCBFSafetySpec) (*cbf.HostCBFSafetyReport, error)
	ForecastKoopmanSpectrum func(spec koopman.KoopmanSpectralSpec) (*koopman.KoopmanSpectralReport, error)
	VerifyRelyGuarantee     func(spec relyguarantee.RelyGuaranteeSpec) (*relyguarantee.RelyGuaranteeReport, error)
}

// RegisterWave22CICCBFKoopmanAndRelyGuaranteeRuntime wires the Wave 22 standalone primitives onto mvc.App.
func (a *App) RegisterWave22CICCBFKoopmanAndRelyGuaranteeRuntime() Wave22RuntimeBundle {
	bundle := Wave22RuntimeBundle{
		VerifyDependentProofCIC: cic.VerifyDependentGovernanceProof,
		FilterSafetyCBFQP:       cbf.EvaluateHostCBFSafetyFilter,
		ForecastKoopmanSpectrum: koopman.ForecastTelemetryKoopmanSpectrum,
		VerifyRelyGuarantee:     relyguarantee.VerifyConcurrentMigrationInterference,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/cic/verify", func(w http.ResponseWriter, r *http.Request) {
		preset := r.URL.Query().Get("preset")
		rep, err := cic.VerifyDependentGovernanceProof(cic.DependentGovernanceSpec{
			CertificateLabel: "mvc-cic-certificate",
			Preset:           preset,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave22.cic.verify_dependent_proof", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(cic.DependentGovernanceSpec)
		return cic.VerifyDependentGovernanceProof(spec)
	})

	a.RegisterOperation("wave22.cbf.evaluate_safety_filter", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(cbf.HostCBFSafetySpec)
		return cbf.EvaluateHostCBFSafetyFilter(spec)
	})

	a.RegisterOperation("wave22.koopman.forecast_spectrum", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(koopman.KoopmanSpectralSpec)
		return koopman.ForecastTelemetryKoopmanSpectrum(spec)
	})

	a.RegisterOperation("wave22.relyguarantee.verify_interference", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(relyguarantee.RelyGuaranteeSpec)
		return relyguarantee.VerifyConcurrentMigrationInterference(spec)
	})

	return bundle
}
