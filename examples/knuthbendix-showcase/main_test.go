package main

import "testing"

func TestKnuthBendixShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["completed_rule_count"] != 10 {
		t.Fatalf("expected 10 completed group rules, got %v", summary["completed_rule_count"])
	}
	if summary["local_confluence_newman_verified"] != true || summary["word_queries_verified"] != true {
		t.Fatalf("expected Newman confluence and word queries verified, got %+v", summary)
	}
}
