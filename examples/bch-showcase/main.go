package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bch"
)

func runSummary() (map[string]any, error) {
	b15, err := bch.Solve(bch.BuildBCH15_7_2DoubleErrorBenchmark())
	if err != nil {
		return nil, err
	}
	b63, err := bch.Solve(bch.BuildBCH63_45_3TripleErrorBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/bch",
		"bch_15_7_2": map[string]any{
			"n":                                     b15.N,
			"k":                                     b15.K,
			"t":                                     b15.T,
			"hamming_ball_patterns_tested":          b15.HammingBallPatternsTested,
			"uncorrectable_probe_detected":          b15.UncorrectableProbeDetected,
			"generator_roots_zero_verified":         b15.GeneratorRootsZeroVerified,
			"systematic_codeword_divisible_verified": b15.SystematicCodewordDivisibleVerified,
			"berlekamp_massey_degree_bound_verified": b15.BerlekampMasseyDegreeBoundVerified,
			"chien_root_count_matches_locator_verified": b15.ChienRootCountMatchesLocatorVerified,
			"all_up_to_t_errors_corrected_verified": b15.AllUpToTErrorsCorrectedVerified,
		},
		"bch_63_45_3": map[string]any{
			"n":                                     b63.N,
			"k":                                     b63.K,
			"t":                                     b63.T,
			"uncorrectable_probe_detected":          b63.UncorrectableProbeDetected,
			"generator_roots_zero_verified":         b63.GeneratorRootsZeroVerified,
			"systematic_codeword_divisible_verified": b63.SystematicCodewordDivisibleVerified,
			"berlekamp_massey_degree_bound_verified": b63.BerlekampMasseyDegreeBoundVerified,
			"chien_root_count_matches_locator_verified": b63.ChienRootCountMatchesLocatorVerified,
			"all_up_to_t_errors_corrected_verified": b63.AllUpToTErrorsCorrectedVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bch-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
