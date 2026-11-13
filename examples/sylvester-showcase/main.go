package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sylvester"
)

func runSummary() (map[string]any, error) {
	cont, err := sylvester.Solve(sylvester.BuildComplexConjugateObserverSylvesterBenchmark())
	if err != nil {
		return nil, err
	}
	disc, err := sylvester.Solve(sylvester.BuildDiscreteSylvesterObserverBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/sylvester",
		"continuous_observer_sylvester": map[string]any{
			"rows_m":                          cont.RowsM,
			"cols_n":                          cont.ColsN,
			"num_2x2_blocks_a":                cont.Num2x2BlocksA,
			"num_2x2_blocks_b":                cont.Num2x2BlocksB,
			"sylvester_relative_residual":     cont.SylvesterRelativeResidual,
			"separation_sigma_min":            cont.SeparationSigmaMin,
			"schur_orthogonality_verified":    cont.SchurOrthogonalityVerified,
			"schur_quasi_triangular_verified": cont.SchurQuasiTriangularVerified,
			"sylvester_residual_verified":     cont.SylvesterResidualVerified,
			"kronecker_cross_check_verified":  cont.KroneckerCrossCheckVerified,
			"positive_separation_verified":    cont.PositiveSeparationVerified,
		},
		"discrete_stein_sylvester": map[string]any{
			"rows_m":                          disc.RowsM,
			"cols_n":                          disc.ColsN,
			"sylvester_relative_residual":     disc.SylvesterRelativeResidual,
			"separation_sigma_min":            disc.SeparationSigmaMin,
			"schur_orthogonality_verified":    disc.SchurOrthogonalityVerified,
			"schur_quasi_triangular_verified": disc.SchurQuasiTriangularVerified,
			"sylvester_residual_verified":     disc.SylvesterResidualVerified,
			"kronecker_cross_check_verified":  disc.KroneckerCrossCheckVerified,
			"positive_separation_verified":    disc.PositiveSeparationVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sylvester-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
