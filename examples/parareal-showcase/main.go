package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/parareal"
)

func runSummary() (map[string]any, error) {
	heat, err := parareal.Solve(parareal.BuildViscousHeatPararealBenchmark())
	if err != nil {
		return nil, err
	}
	osc, err := parareal.Solve(parareal.BuildNonlinearOscillatorFiniteTerminationBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                 "github.com/ericsonweah/rawgo/primitives/parareal",
		"tercentennial_primitive_id": 300,
		"viscous_heat_parareal": map[string]any{
			"num_slices_p":                                  heat.NumSlicesP,
			"converged_iterations":                          heat.ConvergedIterations,
			"ideal_parallel_speedup_factor":                 heat.IdealParallelSpeedupFactor,
			"final_defect_vs_fine_serial_linf":              heat.FinalDefectVsFineSerialLInf,
			"analytical_final_error_linf":                   heat.AnalyticalFinalErrorLInf,
			"superlinear_defect_contraction_verified":       heat.SuperlinearDefectContractionVerified,
			"exact_finite_step_termination_at_keq_p_verified": heat.ExactFiniteStepTerminationAtKeqPVerified,
			"parallel_fine_slice_determinism_verified":      heat.ParallelFineSliceDeterminismVerified,
			"analytical_reference_error_verified":           heat.AnalyticalReferenceErrorVerified,
		},
		"stuart_landau_oscillator": map[string]any{
			"num_slices_p":                                  osc.NumSlicesP,
			"converged_iterations":                          osc.ConvergedIterations,
			"termination_at_p_error_linf":                   osc.TerminationAtPErrorLInf,
			"analytical_final_error_linf":                   osc.AnalyticalFinalErrorLInf,
			"superlinear_defect_contraction_verified":       osc.SuperlinearDefectContractionVerified,
			"exact_finite_step_termination_at_keq_p_verified": osc.ExactFiniteStepTerminationAtKeqPVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "parareal-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
