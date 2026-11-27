package main

import "testing"

func TestAhoShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if res.TotalMatches != 3 || res.RedactedText != "u***rs" {
		t.Fatalf("unexpected Aho-Corasick summary: %+v", res)
	}
}
