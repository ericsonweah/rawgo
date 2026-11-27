package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/ddl"
	"github.com/ericsonweah/rawgo/primitives/kat"
	"github.com/ericsonweah/rawgo/primitives/matrixprofile"
	"github.com/ericsonweah/rawgo/primitives/seplogic"
)

// Wave21RuntimeBundle composes standalone Kleene Algebra with Tests / NetKAT Packet Prover,
// Differential Dynamic Logic (dL) Hybrid Safety Prover, STOMP Matrix Profile Discord Detector,
// and Concurrent Separation Logic Heap-Frame Verifier onto mvc.App.
type Wave21RuntimeBundle struct {
	VerifyNetKATPipeline  func(spec kat.NetKATPipelineSpec) (*kat.NetKATVerificationReport, error)
	VerifyHybridSafetyDDL func(spec ddl.HybridThermalSafetySpec) (*ddl.HybridSafetyProofReport, error)
	DetectMatrixDiscord   func(spec matrixprofile.MatrixProfileAnomalySpec) (*matrixprofile.MatrixProfileAnomalyReport, error)
	VerifySeparationFrame func(spec seplogic.WorkloadSeparationSpec) (*seplogic.SeparationProofReport, error)
}

// RegisterWave21KATDDLMatrixProfileAndSepLogicRuntime wires the Wave 21 standalone primitives onto mvc.App.
func (a *App) RegisterWave21KATDDLMatrixProfileAndSepLogicRuntime() Wave21RuntimeBundle {
	bundle := Wave21RuntimeBundle{
		VerifyNetKATPipeline:  kat.VerifyPacketPipelineNetKAT,
		VerifyHybridSafetyDDL: ddl.VerifyHybridThermalPowerSafety,
		DetectMatrixDiscord:   matrixprofile.AnalyzeLatencyWaveformMatrixProfile,
		VerifySeparationFrame: seplogic.VerifyWorkloadResourceSeparation,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/kat/verify", func(w http.ResponseWriter, r *http.Request) {
		preset := r.URL.Query().Get("preset")
		rep, err := kat.VerifyPacketPipelineNetKAT(kat.NetKATPipelineSpec{
			PipelineName: "mvc-netkat-pipeline",
			Preset:       preset,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave21.kat.verify_pipeline", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(kat.NetKATPipelineSpec)
		return kat.VerifyPacketPipelineNetKAT(spec)
	})

	a.RegisterOperation("wave21.ddl.verify_hybrid_safety", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(ddl.HybridThermalSafetySpec)
		return ddl.VerifyHybridThermalPowerSafety(spec)
	})

	a.RegisterOperation("wave21.matrixprofile.detect_discord", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(matrixprofile.MatrixProfileAnomalySpec)
		return matrixprofile.AnalyzeLatencyWaveformMatrixProfile(spec)
	})

	a.RegisterOperation("wave21.seplogic.verify_frame", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(seplogic.WorkloadSeparationSpec)
		return seplogic.VerifyWorkloadResourceSeparation(spec)
	})

	return bundle
}
