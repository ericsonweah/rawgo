package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/benders"
)

func runSummary() (map[string]any, error) {
	fac, err := benders.Solve(benders.BuildStochasticCapacitatedFacilityBenchmark())
	if err != nil {
		return nil, err
	}
	grid, err := benders.Solve(benders.BuildMultiScenarioGridDispatchBendersBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/benders",
		"stochastic_facility_milp": map[string]any{
			"iterations":                      fac.Iterations,
			"feasibility_cuts_generated":      fac.FeasibilityCutsGenerated,
			"optimality_cuts_generated":       fac.OptimalityCutsGenerated,
			"final_upper_bound":               fac.FinalUpperBound,
			"monolithic_extensive_objective":  fac.MonolithicExtensiveObjective,
			"monotone_lower_bounds_verified":  fac.MonotoneLowerBoundsVerified,
			"zero_optimality_gap_verified":    fac.ZeroOptimalityGapVerified,
			"monolithic_equivalence_verified": fac.MonolithicEquivalenceVerified,
		},
		"grid_dispatch_lp": map[string]any{
			"iterations":                      grid.Iterations,
			"optimality_cuts_generated":       grid.OptimalityCutsGenerated,
			"final_upper_bound":               grid.FinalUpperBound,
			"monolithic_equivalence_verified": grid.MonolithicEquivalenceVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "benders-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
