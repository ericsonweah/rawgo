package datalog

import "testing"

func TestComputeMinimalDiagnosisHittingSets(t *testing.T) {
	rep, err := ComputeMinimalDiagnosisHittingSets(5, [][]int{
		{0, 1},
		{1, 2},
		{0, 2, 3},
	})
	if err != nil {
		t.Fatalf("ComputeMinimalDiagnosisHittingSets failed: %v", err)
	}
	// Minimal hitting sets of {{0,1}, {1,2}, {0,2,3}}:
	// {0, 1}, {0, 2}, {1, 2}, {1, 3} -> min size 2
	if rep.MinDiagnosisSize != 2 || len(rep.MinimalDiagnoses) != 4 {
		t.Fatalf("expected 4 minimal diagnoses of size 2, got %+v", rep)
	}
}
