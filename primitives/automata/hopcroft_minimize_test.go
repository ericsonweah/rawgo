package automata

import "testing"

func TestMinimizeDFAHopcroftCompanion(t *testing.T) {
	rep, err := MinimizeDFAHopcroft(
		6,
		0,
		[]int{3, 4},
		[]string{"0", "1"},
		[]HopcroftTransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 1},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 1},
			{From: 2, Symbol: "1", To: 4},
			{From: 3, Symbol: "0", To: 3},
			{From: 3, Symbol: "1", To: 3},
			{From: 4, Symbol: "0", To: 4},
			{From: 4, Symbol: "1", To: 4},
			{From: 5, Symbol: "0", To: 5},
			{From: 5, Symbol: "1", To: 3},
		},
	)
	if err != nil {
		t.Fatalf("MinimizeDFAHopcroft failed: %v", err)
	}
	if rep.MinimizedNumStates != 3 || !rep.PairwiseDistinguishableVerified || !rep.LanguageEquivalenceVerified {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
