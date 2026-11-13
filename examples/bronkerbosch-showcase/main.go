package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bronkerbosch"
)

func runSummary() (map[string]any, error) {
	mm, err := bronkerbosch.Solve(bronkerbosch.BuildMoonMoser3n3Benchmark())
	if err != nil {
		return nil, err
	}
	mwis, err := bronkerbosch.Solve(bronkerbosch.BuildWeightedComplementIndependentSetBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/bronkerbosch",
		"moon_moser_k333": map[string]any{
			"num_vertices":                      mm.NumVertices,
			"degeneracy":                        mm.Degeneracy,
			"maximal_clique_count":              mm.MaximalCliqueCount,
			"clique_number_omega":               mm.CliqueNumberOmega,
			"dsatur_chromatic_bound":            mm.DSATURChromaticBound,
			"all_cliques_complete_verified":     mm.AllCliquesCompleteVerified,
			"all_cliques_maximal_verified":      mm.AllCliquesMaximalVerified,
			"degeneracy_bound_verified":         mm.DegeneracyBoundVerified,
			"max_weight_global_optimum_verified": mm.MaxWeightGlobalOptimumVerified,
			"chromatic_upper_bound_verified":    mm.ChromaticUpperBoundVerified,
		},
		"weighted_complement_mwis": map[string]any{
			"clique_number_omega":               mwis.CliqueNumberOmega,
			"max_weight_clique":                 mwis.MaxWeightClique,
			"color_bound_prunes":                mwis.ColorBoundPrunes,
			"all_cliques_complete_verified":     mwis.AllCliquesCompleteVerified,
			"all_cliques_maximal_verified":      mwis.AllCliquesMaximalVerified,
			"max_weight_global_optimum_verified": mwis.MaxWeightGlobalOptimumVerified,
			"chromatic_upper_bound_verified":    mwis.ChromaticUpperBoundVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bronkerbosch-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
