package main

import "testing"

func TestBitapShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	c := summary["crispr_off_target"].(map[string]any)
	m := summary["multiword_84bp_seed"].(map[string]any)
	if c["bitap_matches_myers_verified"] != true || c["wagner_fischer_exact_verified"] != true ||
		m["bitap_matches_myers_verified"] != true || m["word_blocks_64"] != 2 {
		t.Fatalf("unexpected bitap showcase summary: %+v", summary)
	}
}
