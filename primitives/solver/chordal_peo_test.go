package solver

import "testing"

func TestAnalyzeConstraintGraphChordalityAndColoringInSolver(t *testing.T) {
	vars := []string{"R0", "R1", "R2", "R3", "R4"}
	conflicts := [][2]string{
		{"R0", "R1"}, {"R0", "R2"}, {"R0", "R3"},
		{"R1", "R2"}, {"R1", "R3"}, {"R2", "R3"},
		{"R4", "R1"}, {"R4", "R2"}, {"R4", "R3"},
	}
	rep, err := AnalyzeConstraintGraphChordalityAndColoring(vars, conflicts)
	if err != nil {
		t.Fatalf("AnalyzeConstraintGraphChordalityAndColoring failed: %v", err)
	}
	if !rep.IsChordal || rep.CliqueNumberOmega != 4 || rep.ChromaticNumberChi != 4 {
		t.Fatalf("expected chordal register graph with omega=4, chi=4, got %+v", rep)
	}
}
