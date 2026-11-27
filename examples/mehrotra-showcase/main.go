package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/mehrotra"
)

func buildSummary() (map[string]any, error) {
	lp, err := mehrotra.Solve(mehrotra.BuildKleeMintyAndResourceAllocationBenchmark())
	if err != nil {
		return nil, err
	}
	qp, err := mehrotra.Solve(mehrotra.BuildMarkowitzSimplexQPBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                "github.com/ericsonweah/rawgo/primitives/mehrotra",
		"lp_iterations":            lp.Iterations,
		"lp_primal_objective":      lp.PrimalObjective,
		"lp_duality_gap_abs":       lp.DualityGapAbs,
		"lp_strong_duality_ok":     lp.StrongDualityZeroGapVerified,
		"qp_iterations":            qp.Iterations,
		"qp_primal_objective":      qp.PrimalObjective,
		"qp_strong_duality_ok":     qp.StrongDualityZeroGapVerified,
		"complementary_slack_ok":   lp.ComplementarySlacknessVerified && qp.ComplementarySlacknessVerified,
	}, nil
}

func main() {
	out, err := buildSummary()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
