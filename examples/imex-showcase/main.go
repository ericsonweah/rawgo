package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/imex"
)

func runSummary() (map[string]any, error) {
	burgers, err := imex.Integrate(imex.BuildAdvectionDiffusionBurgersIMEXBenchmark())
	if err != nil {
		return nil, err
	}
	reaction, err := imex.Integrate(imex.BuildStiffReactionTransportIMEXBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/imex",
		"viscous_burgers_cole_hopf": map[string]any{
			"method":                        burgers.Method,
			"accepted_steps":                burgers.AcceptedSteps,
			"explicit_evaluations":          burgers.ExplicitEvaluations,
			"real_lu_factorizations":        burgers.RealLUFactorizations,
			"analytical_linf_error":         burgers.AnalyticalLInfError,
			"mass_conservation_defect":      burgers.MassConservationDefect,
			"coupled_tableau_order_verified": burgers.CoupledTableauOrderVerified,
			"implicit_l_stability_verified": burgers.ImplicitLStabilityVerified,
			"shared_stage_lu_verified":      burgers.SharedStageLUVerified,
			"target_accuracy_verified":      burgers.TargetAccuracyVerified,
		},
		"stiff_reaction_transport": map[string]any{
			"accepted_steps":                 reaction.AcceptedSteps,
			"mean_step_to_explicit_cfl_ratio": reaction.MeanStepToExplicitCFLRatio,
			"analytical_linf_error":          reaction.AnalyticalLInfError,
			"target_accuracy_verified":       reaction.TargetAccuracyVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "imex-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
