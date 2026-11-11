package gametheory

import "testing"

func TestSearchZeroSumGameMCTSUCT(t *testing.T) {
	rep, err := SearchZeroSumGameMCTSUCT([]int{1, 2, 4}, 2500, 20261110)
	if err != nil {
		t.Fatalf("SearchZeroSumGameMCTSUCT failed: %v", err)
	}
	if !rep.VisitConservationVerified || !rep.SpragueGrundyMatchVerified || rep.BestAction != 201 {
		t.Fatalf("expected Sprague-Grundy winning move 201 (4 -> 3), got %+v", rep)
	}
}
