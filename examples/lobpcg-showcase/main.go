package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/lobpcg"
)

func runSummary() (map[string]any, error) {
	fem, err := lobpcg.Solve(lobpcg.Build1DFEMVibrationGeneralizedEigenBenchmark())
	if err != nil {
		return nil, err
	}
	qm, err := lobpcg.Solve(lobpcg.Build2DSchrodingerHarmonicOscillatorBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/lobpcg",
		"fem_rod_generalized": map[string]any{
			"iterations":                     fem.Iterations,
			"unpreconditioned_iterations":    fem.UnpreconditionedIterations,
			"eigenvalues":                    fem.Eigenvalues,
			"max_relative_residual":          fem.MaxRelativeResidual,
			"b_orthogonality_defect":         fem.BOrthogonalityFrobeniusDefect,
			"preconditioned_faster_verified": fem.PreconditionedFasterVerified,
			"dense_oracle_verified":          fem.DenseGeneralizedOracleVerified,
		},
		"schrodinger_2d": map[string]any{
			"iterations":            qm.Iterations,
			"eigenvalues":           qm.Eigenvalues,
			"dense_oracle_verified": qm.DenseGeneralizedOracleVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lobpcg-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
