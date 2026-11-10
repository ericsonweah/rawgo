package main

import "testing"

func TestUkkonenShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	if rep["generalized_lcs"].(string) != "_consensus_raft" {
		t.Fatalf("unexpected generalized LCS: %v", rep["generalized_lcs"])
	}
	if rep["distinct_substrings"].(int) != 22 {
		t.Fatalf("expected 22 distinct substrings, got %v", rep["distinct_substrings"])
	}
}
