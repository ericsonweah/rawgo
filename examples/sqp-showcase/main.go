package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sqp"
)

func runSummary() (map[string]any, error) {
	hs71, err := sqp.Optimize(sqp.BuildHockSchittkowski71Benchmark())
	if err != nil {
		return nil, err
	}
	circle, err := sqp.Optimize(sqp.BuildCurvedManifoldRosenbrockSQPBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/sqp",
		"hs71": map[string]any{
			"iterations":                       hs71.Iterations,
			"final_objective":                  hs71.FinalObjective,
			"solution":                         hs71.Solution,
			"primal_feasibility_inf":           hs71.PrimalFeasibilityInf,
			"lagrangian_stationarity_inf":      hs71.LagrangianStationarityInf,
			"hessian_spd_verified":             hs71.HessianSPDVerified,
			"primal_dual_feasible_verified":    hs71.PrimalDualFeasibleVerified,
			"complementary_slackness_verified": hs71.ComplementarySlacknessVerified,
			"kkt_stationarity_verified":        hs71.KKTStationarityVerified,
			"licq_verified":                    hs71.LICQVerified,
		},
		"rosenbrock_circle": map[string]any{
			"iterations":                       circle.Iterations,
			"second_order_corrections_accepted": circle.SecondOrderCorrectionsAccepted,
			"final_objective":                  circle.FinalObjective,
			"kkt_stationarity_verified":        circle.KKTStationarityVerified,
			"licq_verified":                    circle.LICQVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sqp-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
