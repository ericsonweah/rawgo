package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/rkc"
)

func runSummary() (map[string]any, error) {
	heat2d, err := rkc.Integrate(rkc.Build2DAnisotropicHeatDiffusionRKCBenchmark())
	if err != nil {
		return nil, err
	}
	kpp, err := rkc.Integrate(rkc.BuildFisherKPPReactionDiffusionRKCBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/rkc",
		"heat_2d_256_states": map[string]any{
			"dimension":                             heat2d.Dimension,
			"accepted_steps":                        heat2d.AcceptedSteps,
			"max_stages_used":                       heat2d.MaxStagesUsed,
			"matrix_factorizations":                 heat2d.MatrixFactorizations,
			"mean_step_to_euler_cfl_ratio":          heat2d.MeanStepToEulerCFLRatio,
			"analytical_linf_error":                 heat2d.AnalyticalLInfError,
			"mass_conservation_defect":              heat2d.MassConservationDefect,
			"zero_matrix_factorizations_verified":   heat2d.ZeroMatrixFactorizationsVerified,
			"chebyshev_order_and_damping_verified":  heat2d.ChebyshevOrderAndDampingVerified,
			"target_accuracy_verified":              heat2d.TargetAccuracyVerified,
		},
		"fisher_kpp_1d": map[string]any{
			"accepted_steps":               kpp.AcceptedSteps,
			"max_stages_used":              kpp.MaxStagesUsed,
			"mean_step_to_euler_cfl_ratio": kpp.MeanStepToEulerCFLRatio,
			"target_accuracy_verified":     kpp.TargetAccuracyVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "rkc-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
