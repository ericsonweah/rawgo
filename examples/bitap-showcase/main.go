package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/bitap"
)

func runSummary() (map[string]any, error) {
	crispr, err := bitap.Search(bitap.BuildCRISPROffTargetGuideBitapBenchmark())
	if err != nil {
		return nil, err
	}
	longRead, err := bitap.Search(bitap.BuildMultiWordLongReadSeedBitapBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/bitap",
		"crispr_off_target": map[string]any{
			"hits_found":                              len(crispr.Hits),
			"min_semi_global_distance":                crispr.MinSemiGlobalDistance,
			"bitap_matches_myers_verified":            crispr.BitapMatchesMyersVerified,
			"wagner_fischer_exact_verified":           crispr.WagnerFischerExactVerified,
			"optimal_alignment_reconstructed_verified": crispr.OptimalAlignmentReconstructedVerified,
		},
		"multiword_84bp_seed": map[string]any{
			"word_blocks_64":                          longRead.WordBlocks64,
			"hits_found":                              len(longRead.Hits),
			"min_semi_global_distance":                longRead.MinSemiGlobalDistance,
			"bitap_matches_myers_verified":            longRead.BitapMatchesMyersVerified,
			"wagner_fischer_exact_verified":           longRead.WagnerFischerExactVerified,
			"optimal_alignment_reconstructed_verified": longRead.OptimalAlignmentReconstructedVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bitap-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
