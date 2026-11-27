package main

import "testing"

func TestRePairShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	f := summary["fibonacci_thue_morse"].(map[string]any)
	if f["lossless_round_trip_verified"] != true || f["digram_uniqueness_verified"] != true ||
		f["grammar_pattern_count_verified"] != true {
		t.Fatalf("unexpected fibonacci_thue_morse summary: %+v", f)
	}
}
