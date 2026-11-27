package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/repair"
)

func runSummary() (map[string]any, error) {
	fib, err := repair.Analyze(repair.BuildFibonacciAndThueMorseGrammarBenchmark())
	if err != nil {
		return nil, err
	}
	pan, err := repair.Analyze(repair.BuildPanGenomeHaplotypeRePairBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/repair",
		"fibonacci_thue_morse": map[string]any{
			"original_rune_length":              fib.OriginalRuneLength,
			"num_rules":                         fib.NumRules,
			"start_sequence_length":             fib.StartSequenceLength,
			"compression_ratio":                 fib.CompressionRatio,
			"lossless_round_trip_verified":      fib.LosslessRoundTripVerified,
			"digram_uniqueness_verified":        fib.DigramUniquenessVerified,
			"random_access_slices_verified":     fib.RandomAccessSlicesExactVerified,
			"grammar_pattern_count_verified":    fib.GrammarPatternCountVerified,
		},
		"pangenome_haplotypes": map[string]any{
			"compression_ratio":              pan.CompressionRatio,
			"pattern_counts":                 pan.PatternCounts,
			"grammar_pattern_count_verified": pan.GrammarPatternCountVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "repair-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
