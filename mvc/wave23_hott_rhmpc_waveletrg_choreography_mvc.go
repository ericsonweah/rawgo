package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/choreography"
	"github.com/ericsonweah/rawgo/primitives/hott"
	"github.com/ericsonweah/rawgo/primitives/rhmpc"
	"github.com/ericsonweah/rawgo/primitives/waveletrg"
)

// Wave23RuntimeBundle composes standalone Cubical Homotopy Type Theory Pushout Verifier,
// Receding-Horizon Model Predictive Control (Riccati + ADMM) Optimizer,
// Daubechies-D4 Wavelet-RG Multifractal Cascade Analyzer, and Multiparty Session-Typed
// Choreographic Projection Compiler onto mvc.App.
type Wave23RuntimeBundle struct {
	VerifyPushoutMergeHoTT  func(spec hott.HoTTPushoutMergeSpec) (*hott.HoTTPushoutMergeReport, error)
	OptimizeHorizonRHMPC    func(spec rhmpc.HostMPCSpec) (*rhmpc.HostMPCReport, error)
	AnalyzeCascadeWaveletRG func(spec waveletrg.WaveletRGSpec) (*waveletrg.WaveletRGReport, error)
	CompileChoreographyMPST func(spec choreography.ChoreographySpec) (*choreography.ChoreographyReport, error)
}

// RegisterWave23HoTTRHMPCWaveletRGAndChoreographyRuntime wires Wave 23 standalone primitives onto mvc.App.
func (a *App) RegisterWave23HoTTRHMPCWaveletRGAndChoreographyRuntime() Wave23RuntimeBundle {
	bundle := Wave23RuntimeBundle{
		VerifyPushoutMergeHoTT:  hott.VerifyHigherInductivePushoutMerge,
		OptimizeHorizonRHMPC:    rhmpc.OptimizeRecedingHorizonMPC,
		AnalyzeCascadeWaveletRG: waveletrg.AnalyzeWaveletRGCascade,
		CompileChoreographyMPST: choreography.CompileAndVerifyChoreography,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/hott/verify", func(w http.ResponseWriter, r *http.Request) {
		preset := r.URL.Query().Get("preset")
		rep, err := hott.VerifyHigherInductivePushoutMerge(hott.HoTTPushoutMergeSpec{
			MergeName: "mvc-hott-pushout",
			Preset:    preset,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave23.hott.verify_pushout_merge", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(hott.HoTTPushoutMergeSpec)
		return hott.VerifyHigherInductivePushoutMerge(spec)
	})

	a.RegisterOperation("wave23.rhmpc.optimize_horizon", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(rhmpc.HostMPCSpec)
		return rhmpc.OptimizeRecedingHorizonMPC(spec)
	})

	a.RegisterOperation("wave23.waveletrg.analyze_cascade", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(waveletrg.WaveletRGSpec)
		return waveletrg.AnalyzeWaveletRGCascade(spec)
	})

	a.RegisterOperation("wave23.choreography.compile_mpst", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(choreography.ChoreographySpec)
		return choreography.CompileAndVerifyChoreography(spec)
	})

	return bundle
}
