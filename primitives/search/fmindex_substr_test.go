package search

import "testing"

func TestFMIndexSubstringAndMyersInSearch(t *testing.T) {
	fm := NewSearchFMSubstringIndex([]byte("service:payment|service:auth|service:payment"))
	locs := fm.LocateSubstring([]byte("service:payment"))
	if len(locs) != 2 || locs[0] != 0 || locs[1] != 29 {
		t.Fatalf("expected offsets [0, 29], got %v", locs)
	}
	if dist := MyersBitParallelDistance("postgresql", "postgersql"); dist != 2 {
		t.Fatalf("expected Myers edit distance 2, got %d", dist)
	}
}
