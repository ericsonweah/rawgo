package automata

import "testing"

func TestSearchApproximateBitapAndMyers(t *testing.T) {
	rep := SearchApproximateBitapAndMyers(
		"ATGCGATCGAGTCCGAGCAGAAGAAGAAGGGCTAGCTGATCGTCCGAGCAGAAAGAAGAGGCTAGCTA",
		"GAGTCCGAGCAGAAGAAGAAGGG",
		3,
	)
	if !rep.BitapMatchesMyersVerified || len(rep.EndOffsets) < 2 {
		t.Fatalf("unexpected Bitap+Myers companion report: %+v", rep)
	}
}
