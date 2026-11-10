package automata

import "testing"

func TestLearnDFAWithAngluinLStarCompanion(t *testing.T) {
	rep, err := LearnDFAWithAngluinLStar(
		4,
		0,
		[]int{0},
		[]string{"0", "1"},
		[]AngluinTransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 0},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 3},
			{From: 2, Symbol: "1", To: 0},
			{From: 3, Symbol: "0", To: 2},
			{From: 3, Symbol: "1", To: 1},
		},
	)
	if err != nil {
		t.Fatalf("LearnDFAWithAngluinLStar failed: %v", err)
	}
	if rep.LearnedNumStates != 4 || !rep.TableClosedVerified || !rep.TableConsistentVerified || !rep.TargetEquivalenceVerified {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
