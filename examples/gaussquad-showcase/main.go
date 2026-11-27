package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/gaussquad"
)

func runSummary() (map[string]any, error) {
	families, err := gaussquad.BuildGolubWelschOrthogonalFamiliesBenchmark()
	if err != nil {
		return nil, err
	}
	adaptive, err := gaussquad.BuildAdaptiveGaussKronrodOscillatoryCuspsBenchmark()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/gaussquad",
		"golub_welsch_families": map[string]any{
			"num_families":                              len(families.Rules),
			"legendre_exp_abs_error":                    families.LegendreExpIntegralAbsError,
			"hermite_gaussian_cos_abs_error":            families.HermiteGaussianCosIntegralAbsError,
			"laguerre_decay_abs_error":                  families.LaguerreDecayIntegralAbsError,
			"positive_weights_and_sorted_nodes_verified": families.PositiveWeightsAndSortedNodesVerified,
			"exact_polynomial_degree_2n_minus_1_verified": families.ExactPolynomialDegree2NMinus1Verified,
			"orthogonality_gram_identity_verified":       families.OrthogonalityGramIdentityVerified,
		},
		"adaptive_gauss_kronrod_g7_k15": map[string]any{
			"num_cases":                             len(adaptive.Cases),
			"g7_k15_degree_23_exact_error":          adaptive.G7K15Degree23ExactError,
			"cusp_lorentzian_abs_error":             adaptive.Cases[0].ActualAbsError,
			"kronrod_adaptive_tolerance_verified":   adaptive.KronrodAdaptiveToleranceVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gaussquad-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
