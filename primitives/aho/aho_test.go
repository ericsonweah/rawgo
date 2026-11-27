package aho

import "testing"

func TestScanMultiPatternOverlappingAndRedaction(t *testing.T) {
	// Classic Aho-Corasick 1975 paper example: patterns {"he", "she", "his", "hers"} on "ushers"
	// Overlapping matches in "ushers":
	// - "she" at [1, 4)
	// - "he"  at [2, 4) (via failure link from "she")
	// - "hers" at [2, 6)
	res, err := ScanMultiPattern(ScanRequest{
		Patterns:          []string{"he", "she", "his", "hers"},
		Text:              "ushers",
		RedactReplacement: "***",
	})
	if err != nil {
		t.Fatalf("ScanMultiPattern failed: %v", err)
	}
	if res.TotalMatches != 3 {
		t.Fatalf("expected 3 overlapping matches in 'ushers', got %d (%+v)", res.TotalMatches, res.Matches)
	}
	if res.PatternCounts["she"] != 1 || res.PatternCounts["he"] != 1 || res.PatternCounts["hers"] != 1 || res.PatternCounts["his"] != 0 {
		t.Fatalf("unexpected pattern counts: %+v", res.PatternCounts)
	}
	if res.RedactedText != "u***rs" {
		t.Fatalf("expected longest-leftmost redacted text 'u***rs', got %q", res.RedactedText)
	}
}
