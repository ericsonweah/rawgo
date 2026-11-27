package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/tda"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

// Wave20RuntimeBundle composes standalone Equality Saturation E-Graph Optimizer,
// Timed Automata Lease/SLA Verifier, Topological Data Analysis Persistent Homology Detector,
// and Multiparty Session Type Cutover Fidelity Checker onto mvc.App.
type Wave20RuntimeBundle struct {
	OptimizeEdgeRouting   func(spec egraph.EdgeRoutingOptimizerSpec) (*egraph.EdgeRoutingOptimizationReport, error)
	VerifyLeaseTimers     func(spec timedauto.LeaseFencingProtocolSpec) (*timedauto.LeaseFencingVerificationReport, error)
	DetectPhaseShiftTDA   func(spec tda.TopologicalAnomalySpec) (*tda.TopologicalAnomalyReport, error)
	VerifySessionFidelity func(spec sessiontype.CutoverProtocolSpec) (*sessiontype.CutoverProtocolFidelityReport, error)
}

// RegisterWave20EGraphTimedAutoTDAAndSessionTypeRuntime wires the Wave 20 standalone primitives onto mvc.App.
func (a *App) RegisterWave20EGraphTimedAutoTDAAndSessionTypeRuntime() Wave20RuntimeBundle {
	bundle := Wave20RuntimeBundle{
		OptimizeEdgeRouting:   egraph.OptimizeEdgeRoutingAndWAFPlan,
		VerifyLeaseTimers:     timedauto.VerifyLeaseAndFencingTimers,
		DetectPhaseShiftTDA:   tda.DetectMetricPhaseShiftTDA,
		VerifySessionFidelity: sessiontype.VerifyCutoverProtocolFidelity,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/egraph/optimize", func(w http.ResponseWriter, r *http.Request) {
		preset := r.URL.Query().Get("preset")
		rep, err := egraph.OptimizeEdgeRoutingAndWAFPlan(egraph.EdgeRoutingOptimizerSpec{
			PlanName: "mvc-edge-plan",
			Preset:   preset,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave20.egraph.optimize_routing", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(egraph.EdgeRoutingOptimizerSpec)
		return egraph.OptimizeEdgeRoutingAndWAFPlan(spec)
	})

	a.RegisterOperation("wave20.timedauto.verify_lease", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(timedauto.LeaseFencingProtocolSpec)
		return timedauto.VerifyLeaseAndFencingTimers(spec)
	})

	a.RegisterOperation("wave20.tda.detect_phase_shift", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(tda.TopologicalAnomalySpec)
		return tda.DetectMetricPhaseShiftTDA(spec)
	})

	a.RegisterOperation("wave20.sessiontype.verify_cutover", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(sessiontype.CutoverProtocolSpec)
		return sessiontype.VerifyCutoverProtocolFidelity(spec)
	})

	return bundle
}
