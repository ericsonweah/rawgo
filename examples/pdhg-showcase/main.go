package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/pdhg"
)

func runSummary() (map[string]any, error) {
	rof, err := pdhg.Solve(pdhg.Build2DRudinOsherFatemiTVBenchmark())
	if err != nil {
		return nil, err
	}
	l1tv, err := pdhg.Solve(pdhg.BuildL1TVOutlierDenoisingBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/pdhg",
		"rof_2d_tv": map[string]any{
			"iterations":                        rof.Iterations,
			"operator_norm_k":                   rof.OperatorNormK,
			"tau_sigma_norm_sq_product":         rof.TauSigmaNormSqProduct,
			"final_primal_dual_gap":             rof.FinalPrimalDualGap,
			"step_size_stability_verified":      rof.StepSizeStabilityVerified,
			"primal_dual_gap_verified":          rof.PrimalDualGapVerified,
			"ergodic_monotone_sublinear_verified": rof.ErgodicMonotoneSublinearVerified,
			"kkt_saddle_point_verified":         rof.KKTSaddlePointVerified,
		},
		"l1_tv_2d_outlier": map[string]any{
			"iterations":                        l1tv.Iterations,
			"input_mae":                         l1tv.InputMAE,
			"output_mae":                        l1tv.OutputMAE,
			"final_primal_dual_gap":             l1tv.FinalPrimalDualGap,
			"step_size_stability_verified":      l1tv.StepSizeStabilityVerified,
			"primal_dual_gap_verified":          l1tv.PrimalDualGapVerified,
			"ergodic_monotone_sublinear_verified": l1tv.ErgodicMonotoneSublinearVerified,
			"kkt_saddle_point_verified":         l1tv.KKTSaddlePointVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pdhg-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
