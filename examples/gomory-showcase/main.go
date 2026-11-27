package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/gomory"
)

func runSummary() (map[string]any, error) {
	poly, err := gomory.Solve(gomory.BuildChvatalGomoryPolytopeBenchmark())
	if err != nil {
		return nil, err
	}
	milp, err := gomory.Solve(gomory.BuildMixedIntegerFacilityLotSizingBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/gomory",
		"chvatal_gomory_polytope": map[string]any{
			"initial_lp_objective":              poly.InitialLPObjective,
			"optimal_integer_objective":         poly.OptimalIntegerObjective,
			"integrality_gap_closed_ratio":      poly.IntegralityGapClosedRatio,
			"solved_purely_by_root_cuts":        poly.SolvedPurelyByRootCuts,
			"total_cuts_generated":              poly.TotalCutsGenerated,
			"all_cuts_valid_for_optimum_verified": poly.AllCutsValidForOptimumVerified,
			"global_integer_optimum_verified":   poly.GlobalIntegerOptimumVerified,
		},
		"mixed_integer_facility_lot_sizing": map[string]any{
			"initial_lp_objective":              milp.InitialLPObjective,
			"root_cut_bound_objective":          milp.RootCutBoundObjective,
			"optimal_integer_objective":         milp.OptimalIntegerObjective,
			"total_cuts_generated":              milp.TotalCutsGenerated,
			"all_cuts_valid_for_optimum_verified": milp.AllCutsValidForOptimumVerified,
			"global_integer_optimum_verified":   milp.GlobalIntegerOptimumVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gomory-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
