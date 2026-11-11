package pgm

import "testing"

func TestLearnChowLiuTreeAndInfer(t *testing.T) {
	samples := [][]int{
		{0, 0, 0}, {0, 0, 0}, {0, 0, 0}, {0, 0, 1},
		{1, 1, 1}, {1, 1, 1}, {1, 1, 1}, {1, 0, 0},
	}
	rep, err := LearnChowLiuTreeAndInfer(
		[]string{"Disease", "Fever", "Cough"},
		[]int{2, 2, 2},
		samples,
		0.5,
		map[string]int{"Cough": 1},
	)
	if err != nil {
		t.Fatalf("LearnChowLiuTreeAndInfer failed: %v", err)
	}
	if !rep.ChowLiuKLDecompositionVerified || !rep.VariableEliminationVerified || len(rep.Edges) != 2 {
		t.Fatalf("expected Chow-Liu KL decomposition & Variable Elimination verified: %+v", rep)
	}
}
